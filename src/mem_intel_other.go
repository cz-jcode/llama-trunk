//go:build !windows && (!linux || (!amd64 && !arm64))

package main

func intelMemory(string, string, *gpuMemory) {}
