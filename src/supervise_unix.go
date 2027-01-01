//go:build unix

package main

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func runExecChild() {}

func startExec(t execTarget, output io.Writer) (*managedProc, error) {
	var cmd *exec.Cmd
	if t.shell {
		cmd = exec.Command("sh", "-c", strings.Join(t.args, " "))
	} else {
		cmd = exec.Command(t.args[0], t.args[1:]...)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdout, cmd.Stderr = output, output
	var marker string
	if runtime.GOOS == "linux" {
		marker = rand.Text()
		cmd.Env = append(os.Environ(), execMarker+marker)
	}
	release, err := startExecProcess(cmd)
	if err != nil {
		return nil, err
	}
	if marker != "" {
		writeExecPid(t.label, cmd.Process.Pid, os.Getpid(), marker)
	}
	return &managedProc{cmd: cmd, release: release, stop: func(force bool) {
		sig := syscall.SIGTERM
		if force {
			sig = syscall.SIGKILL
		}
		// A negative PID addresses the process group created by Setpgid.
		_ = syscall.Kill(-cmd.Process.Pid, sig)
	}}, nil
}

// A per-launch marker survives exec wrappers such as env and distinguishes
// processes even when the kernel reuses a PID for the same executable.
const execMarker = "LLAMA_TRUNK_EXEC_ID="

func writeExecPid(label string, pid, owner int, marker string) {
	if err := os.MkdirAll(".run", 0o755); err != nil {
		return
	}
	data := fmt.Sprintf("%d %d %s", pid, owner, marker)
	_ = os.WriteFile(execPidFile(label), []byte(data), 0o600)
}

func hasExecMarker(pid int, marker string) bool {
	env, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	return err == nil && bytes.Contains(append([]byte{0}, env...), []byte("\x00"+execMarker+marker+"\x00"))
}

func killStaleExec(t execTarget) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	raw, err := os.ReadFile(execPidFile(t.label))
	if err != nil {
		return false
	}
	var pid, owner int
	var marker string
	if _, err := fmt.Sscan(string(raw), &pid, &owner, &marker); err != nil || pid <= 1 || owner <= 0 {
		return false
	}
	if syscall.Kill(owner, 0) != syscall.ESRCH {
		return false
	}
	if !hasExecMarker(pid, marker) {
		return false
	}
	removeExecPid(t.label)
	if syscall.Kill(-pid, syscall.SIGTERM) != nil {
		return false
	}
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if !hasExecMarker(pid, marker) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return !hasExecMarker(pid, marker) || syscall.Kill(-pid, syscall.SIGKILL) == nil
}
