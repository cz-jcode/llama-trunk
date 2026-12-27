package main

// Windows does not provide the procfs accounting used by the router.
func memInfo([]int) map[string]any { return nil }
func treePIDs(int) []int           { return nil }
