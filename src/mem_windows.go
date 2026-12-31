package main

import "context"

// Windows does not provide the procfs accounting used by the router.
type memorySnapshot struct{ host map[string]any }

func readMemory(context.Context) memorySnapshot     { return memorySnapshot{} }
func (memorySnapshot) memInfo([]int) map[string]any { return nil }
func (memorySnapshot) treePIDs(int) []int           { return nil }
