//go:build unix

package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &managedProc{cmd: cmd, stop: func(force bool) {
		sig := syscall.SIGTERM
		if force {
			sig = syscall.SIGKILL
		}
		// A negative PID addresses the process group created by Setpgid.
		_ = syscall.Kill(-cmd.Process.Pid, sig)
	}}, nil
}

// killStaleExec terminates a backend left behind by a router run that died
// without a graceful stop. It only kills when the recorded PID still belongs
// to the same executable, so PID reuse cannot take down an unrelated process.
func killStaleExec(t execTarget) bool {
	raw, err := os.ReadFile(execPidFile(t.label))
	if err != nil {
		return false
	}
	removeExecPid(t.label)
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		return false
	}
	cmdline, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return false // the process is already gone
	}
	if argv0 := strings.SplitN(string(cmdline), "\x00", 2)[0]; argv0 == "" ||
		filepath.Base(argv0) != filepath.Base(t.args[0]) {
		return false
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if syscall.Kill(pid, 0) != nil {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	return true
}
