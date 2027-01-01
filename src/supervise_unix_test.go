//go:build unix

package main

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func startStaleSleep(t *testing.T, label string) *exec.Cmd {
	t.Helper()
	proc := exec.Command("/bin/sleep", "300")
	// The supervisor starts children in their own group; -pid kills need it.
	proc.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := proc.Start(); err != nil {
		t.Skip("/bin/sleep unavailable:", err)
	}
	writeExecPid(label, proc.Process.Pid)
	return proc
}

func reapOrDie(t *testing.T, proc *exec.Cmd) {
	t.Helper()
	done := make(chan struct{})
	go func() { _ = proc.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("process was not reaped")
	}
}

func TestKillStaleExec(t *testing.T) {
	proc := startStaleSleep(t, "stale-node")
	if !killStaleExec(execTarget{label: "stale-node", args: []string{"/bin/sleep", "300"}}) {
		t.Fatal("stale exec was not killed")
	}
	reapOrDie(t, proc)
	if _, err := os.Stat(execPidFile("stale-node")); !os.IsNotExist(err) {
		t.Fatal("pid file was not removed")
	}
}

func TestKillStaleExecKeepsUnrelated(t *testing.T) {
	proc := startStaleSleep(t, "other-node")
	defer func() { _ = proc.Process.Kill(); _ = proc.Wait() }()
	if killStaleExec(execTarget{label: "other-node", args: []string{"/bin/false"}}) {
		t.Fatal("unrelated process was killed")
	}
	if syscall.Kill(proc.Process.Pid, 0) != nil {
		t.Fatal("unrelated process died")
	}
}

func TestKillStaleExecNoFile(t *testing.T) {
	if killStaleExec(execTarget{label: "missing-node", args: []string{"/bin/sleep", "300"}}) {
		t.Fatal("killStaleExec reported a kill without a pid file")
	}
}