package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	runExecChild()
	if len(os.Args) == 4 && os.Args[1] == "--test-exec-backend" {
		os.Exit(testExecBackend(os.Args[2], os.Args[3]))
	}
	os.Exit(m.Run())
}

func testExecBackend(mode, dir string) int {
	if mode != "root" {
		if err := os.WriteFile(filepath.Join(dir, mode+".pid"), []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		time.Sleep(time.Hour)
		return 0
	}

	crash := filepath.Join(dir, "crash")
	if _, err := os.Stat(crash); err == nil {
		return runTestBackendLeaf(dir, "second", "")
	}
	return runTestBackendLeaf(dir, "first", crash)
}

func runTestBackendLeaf(dir, name, crash string) int {
	child := exec.Command(os.Args[0], "--test-exec-backend", name, dir)
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	if err := child.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if crash == "" {
		_ = child.Wait()
		return 0
	}
	for {
		if _, err := os.Stat(crash); err == nil {
			return 25
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestWindowsExecRestartsAndStopsDescendants(t *testing.T) {
	dir := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Default: &UpstreamConfig{
		Exec:    ExecSpec{Args: []string{self, "--test-exec-backend", "root", dir}},
		Retries: 1,
	}}
	sup := NewSupervisor(NewLogger())
	t.Cleanup(sup.Stop)
	sup.Start(cfg)

	first := waitForTestBackend(t, filepath.Join(dir, "first.pid"))
	if err := os.WriteFile(filepath.Join(dir, "crash"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	assertTestBackendStopped(t, first)
	second := waitForTestBackend(t, filepath.Join(dir, "second.pid"))
	sup.Stop()
	assertTestBackendStopped(t, second)
}

func waitForTestBackend(t *testing.T, path string) syscall.Handle {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if raw, err := os.ReadFile(path); err == nil {
			if pid, err := strconv.Atoi(string(raw)); err == nil {
				handle, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(pid))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = syscall.CloseHandle(handle) })
				return handle
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("backend did not write %s", path)
	return 0
}

func assertTestBackendStopped(t *testing.T, handle syscall.Handle) {
	t.Helper()
	if status, err := syscall.WaitForSingleObject(handle, 5000); err != nil || status != syscall.WAIT_OBJECT_0 {
		t.Fatalf("backend descendant is still running: status %d, error %v", status, err)
	}
}

func TestWindowsExecShell(t *testing.T) {
	var output bytes.Buffer
	p, err := startExec(execTarget{shell: true, args: []string{`echo "first second" && echo done`}}, &output)
	if err != nil {
		t.Fatal(err)
	}
	defer p.release()
	if err := p.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(output.Bytes(), []byte(`"first second"`)) || !bytes.Contains(output.Bytes(), []byte("done")) {
		t.Fatalf("unexpected shell output: %q", output.String())
	}
}
