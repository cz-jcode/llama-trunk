//go:build linux

package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func startStaleSleep(t *testing.T, label string, owner int, marker string) *exec.Cmd {
	t.Helper()
	t.Chdir(t.TempDir())
	proc := exec.Command("/bin/sleep", "300")
	// The supervisor starts children in their own group; -pid kills need it.
	proc.Env = append(os.Environ(), execMarker+"test-marker")
	proc.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := proc.Start(); err != nil {
		t.Skip("/bin/sleep unavailable:", err)
	}
	// Start returns before the child's execve installs its environment; wait
	// for the marker to appear so killStaleExec does not race that window.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if hasExecMarker(proc.Process.Pid, "test-marker") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Cleanup(func() {
		if proc.ProcessState == nil {
			_ = proc.Process.Kill()
			_ = proc.Wait()
		}
	})
	writeExecPid(label, proc.Process.Pid, owner, marker)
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

// Linux reserves at most 2^22 PIDs. Simulate an owner that no longer exists.
const absentOwnerPID = 1 << 23

func TestKillStaleExec(t *testing.T) {
	proc := startStaleSleep(t, "stale-node", absentOwnerPID, "test-marker")
	if !killStaleExec(execTarget{label: "stale-node", args: []string{"/bin/sleep", "300"}}) {
		t.Fatal("stale exec was not killed")
	}
	reapOrDie(t, proc)
	if _, err := os.Stat(execPidFile("stale-node")); !os.IsNotExist(err) {
		t.Fatal("pid file was not removed")
	}
}

func TestKillStaleExecKeepsUnrelated(t *testing.T) {
	proc := startStaleSleep(t, "other-node", absentOwnerPID, "different-marker")
	if killStaleExec(execTarget{label: "other-node", args: []string{"/bin/sleep", "300"}}) {
		t.Fatal("unrelated process was killed")
	}
	if syscall.Kill(proc.Process.Pid, 0) != nil {
		t.Fatal("unrelated process died")
	}
}

func TestKillStaleExecKeepsLiveOwner(t *testing.T) {
	startStaleSleep(t, "live-node", os.Getpid(), "test-marker")
	if killStaleExec(execTarget{label: "live-node"}) {
		t.Fatal("killed a backend owned by a running router")
	}
}

func TestKillStaleExecNoFile(t *testing.T) {
	t.Chdir(t.TempDir())
	if killStaleExec(execTarget{label: "missing-node", args: []string{"/bin/sleep", "300"}}) {
		t.Fatal("killStaleExec reported a kill without a pid file")
	}
}

// Simulate a router exiting without running Supervisor.Stop. The direct
// backend must exit even if the router never gets a chance to send signals.
func TestExecParentExit(t *testing.T) {
	if os.Getenv("TRUNK_TEST_EXEC_PARENT") == "1" {
		_, err := startExec(execTarget{label: "speech", args: []string{"/bin/sleep", "30"}}, os.Stdout)
		if err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	}

	t.Chdir(t.TempDir())
	parent := exec.Command(os.Args[0], "-test.run=^TestExecParentExit$")
	parent.Env = append(os.Environ(), "TRUNK_TEST_EXEC_PARENT=1")
	if err := parent.Run(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(execPidFile("speech"))
	if err != nil {
		t.Fatal(err)
	}
	var pid, owner int
	var marker string
	if _, err := fmt.Sscan(string(data), &pid, &owner, &marker); err != nil || owner != parent.Process.Pid {
		t.Fatalf("invalid child record: %q", data)
	}
	deadline := time.Now().Add(2 * time.Second)
	for hasExecMarker(pid, marker) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatal("backend survived router exit")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
