//go:build unix

package main

import (
	"io"
	"os/exec"
	"strings"
	"syscall"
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
