//go:build !windows

package main

import (
	"os"
	"testing"
)

func TestMemInfoSelf(t *testing.T) {
	m := memInfo([]int{os.Getpid()})
	if m == nil {
		t.Fatal("nil memory for self")
	}
	if m["ram_total_mib"].(int) <= 0 {
		t.Fatal("no host total")
	}
	if _, ok := m["ram_used_mib"]; !ok {
		t.Fatal("no ram used")
	}
}

func TestMemInfoEmpty(t *testing.T) {
	if memInfo(nil) != nil {
		t.Fatal("empty pids must yield nil")
	}
}

func TestTreePIDsSelf(t *testing.T) {
	pids := treePIDs(os.Getpid())
	if len(pids) == 0 || pids[0] != os.Getpid() {
		t.Fatalf("bad tree: %v", pids)
	}
}
