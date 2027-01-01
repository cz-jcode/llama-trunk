//go:build unix && !linux

package main

import "os/exec"

func startExecProcess(cmd *exec.Cmd) (func(), error) {
	return nil, cmd.Start()
}
