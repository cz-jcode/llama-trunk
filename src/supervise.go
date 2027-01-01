package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Supervisor owns the process lifecycle of nodes that declare `exec`. It is
// process supervision only — it never loads/unloads models (that stays in the
// backends). At start it spawns each `exec`; at shutdown it kills the whole
// process tree so no orphan is left behind.
type Supervisor struct {
	logger  *CondLogger
	mu      sync.Mutex
	procs   []*managedProc
	stopped bool

	ringMu sync.Mutex
	ring   []string
	subs   map[int]chan []string
	subN   int
}

// ringCap bounds the in-memory exec output buffer served by /trunk/v1/logs.
const ringCap = 500

type managedProc struct {
	label   string
	cmd     *exec.Cmd
	stop    func(force bool)
	release func()
	done    chan struct{} // closed after the process is reaped
}

func NewSupervisor(logger *CondLogger) *Supervisor {
	return &Supervisor{logger: logger, subs: map[int]chan []string{}}
}

// Start spawns every node that declares `exec` and tracks its process tree.
// stdout/stderr are relayed to
// the router log prefixed with the node label; stdin is closed. A node that
// exits is restarted up to its `retries` times (shutdown ends the loop).
func (s *Supervisor) Start(cfg *Config) {
	for _, t := range execTargets(cfg) {
		go s.run(t)
	}
}

// retryDelay is the pause between an exec crash and its restart.
var retryDelay = 2 * time.Second

// run owns one exec target: spawn, wait, restart on exit while retries remain.
func (s *Supervisor) run(t execTarget) {
	prefix := "[" + t.label + "] "
	if killStaleExec(t) {
		s.logger.Printf("%skilled leftover exec from a previous run", prefix)
	}
	for {
		s.mu.Lock()
		if s.stopped {
			s.mu.Unlock()
			return
		}
		output := &logWriter{logger: s.logger, prefix: prefix, sup: s}
		p, err := startExec(t, output)
		if err == nil {
			p.label = t.label
			p.done = make(chan struct{})
			s.procs = append(s.procs, p)
			writeExecPid(t.label, p.cmd.Process.Pid)
		}
		s.mu.Unlock()
		if err == nil {
			s.logger.Printf("%sstarted pid=%d", prefix, p.cmd.Process.Pid)
			err = p.cmd.Wait()
			removeExecPid(t.label)
			if p.release != nil {
				p.release()
			}
			s.mu.Lock()
			for i, q := range s.procs {
				if q == p {
					s.procs = append(s.procs[:i], s.procs[i+1:]...)
					break
				}
			}
			stopped := s.stopped
			s.mu.Unlock()
			close(p.done)
			if stopped {
				return
			}
			if err != nil {
				s.logger.Printf("%sexited: %v", prefix, err)
			}
		} else {
			s.logger.Printf("%sexec failed to start: %v", prefix, err)
		}
		if t.retries <= 0 || s.isStopped() {
			return
		}
		t.retries--
		s.logger.Printf("%sexec died, restart in %s (%d retries left)", prefix, retryDelay, t.retries)
		time.Sleep(retryDelay)
	}
}

func (s *Supervisor) isStopped() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

// pidFor returns the live pid of a label's exec process tree, 0 if none.
func (s *Supervisor) pidFor(label string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.procs {
		if p.label == label {
			return p.cmd.Process.Pid
		}
	}
	return 0
}

// Stop terminates every managed process tree and waits for it to be reaped.
func (s *Supervisor) Stop() {
	s.mu.Lock()
	s.stopped = true
	procs := s.procs
	s.procs = nil
	s.mu.Unlock()

	for _, p := range procs {
		p.stop(false)
	}
	grace := time.NewTimer(5 * time.Second)
	defer grace.Stop()
	for _, p := range procs {
		select {
		case <-p.done:
		case <-grace.C:
			for _, q := range procs {
				select {
				case <-q.done:
				default:
					q.stop(true)
				}
			}
			return
		}
	}
}

// execTarget is one node that declares `exec`, with a label for logging.
type execTarget struct {
	label   string
	args    []string
	shell   bool
	retries int
}

func execTargets(cfg *Config) []execTarget {
	var out []execTarget
	add := func(label string, e ExecSpec, retries int) {
		if e.set() {
			out = append(out, execTarget{label, e.Args, e.Shell, retries})
		}
	}
	if cfg.Default != nil {
		label := cfg.Default.Name
		if label == "" {
			label = "default"
		}
		add(label, cfg.Default.Exec, cfg.Default.Retries)
	}
	for _, n := range cfg.Nodes {
		add(n.Name, n.Exec, n.Retries)
	}
	return out
}

// logWriter relays a child's output to the router log (prefixed) and into the
// exec log ring streamed by /trunk/v1/logs.
type logWriter struct {
	logger *CondLogger
	prefix string
	sup    *Supervisor
}

func (w *logWriter) Write(p []byte) (int, error) {
	text := strings.TrimRight(string(p), "\n")
	w.logger.Printf("%s%s", w.prefix, text)
	if w.sup != nil && text != "" {
		var lines []string
		for _, l := range strings.Split(text, "\n") {
			lines = append(lines, w.prefix+l)
		}
		w.sup.pushRing(lines)
	}
	return len(p), nil
}

func (s *Supervisor) pushRing(lines []string) {
	s.ringMu.Lock()
	s.ring = append(s.ring, lines...)
	if len(s.ring) > ringCap {
		s.ring = s.ring[len(s.ring)-ringCap:]
	}
	for _, ch := range s.subs {
		select {
		case ch <- lines:
		default: // slow consumer: drop, the UI reopens on toggle
		}
	}
	s.ringMu.Unlock()
}

// StreamLogs replays the ring and then follows new exec output as SSE,
// one `data: "<line>"` event per line (the shape the chat UI parses).
func (s *Supervisor) StreamLogs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	flusher, _ := w.(http.Flusher)
	send := func(lines []string) {
		for _, l := range lines {
			b, _ := json.Marshal(l)
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		if flusher != nil {
			flusher.Flush()
		}
	}
	s.ringMu.Lock()
	old := append([]string(nil), s.ring...)
	id := s.subN
	s.subN++
	ch := make(chan []string, 256)
	s.subs[id] = ch
	s.ringMu.Unlock()
	defer func() {
		s.ringMu.Lock()
		delete(s.subs, id)
		s.ringMu.Unlock()
	}()
	send(old)
	for {
		select {
		case <-r.Context().Done():
			return
		case lines := <-ch:
			send(lines)
		}
	}
}

// execPidFile is the path tracking one label's exec process. It lets a later
// router run kill a backend orphaned by a run that died without stopping it.
func execPidFile(label string) string {
	safe := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, label)
	return filepath.Join(".run", "exec-"+safe+".pid")
}

func writeExecPid(label string, pid int) {
	if err := os.MkdirAll(".run", 0o755); err != nil {
		return
	}
	_ = os.WriteFile(execPidFile(label), []byte(strconv.Itoa(pid)), 0o644)
}

func removeExecPid(label string) {
	_ = os.Remove(execPidFile(label))
}
