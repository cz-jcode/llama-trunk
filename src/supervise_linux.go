package main

import (
	"os/exec"
	"runtime"
	"syscall"
)

// Linux ties Pdeathsig to the thread that started the child. Keep that
// thread alive until Wait returns so retiring a Go worker thread cannot
// accidentally kill a healthy backend.
func startExecProcess(cmd *exec.Cmd) (release func(), err error) {
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
	runtime.LockOSThread()
	if err := cmd.Start(); err != nil {
		runtime.UnlockOSThread()
		return nil, err
	}
	return runtime.UnlockOSThread, nil
}
