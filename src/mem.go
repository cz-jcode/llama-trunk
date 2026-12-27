//go:build !windows

package main

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// memInfo reports the host RAM footprint of a process tree and, when
// nvidia-smi can attribute GPU memory to those processes, its VRAM too.
// Used for exec nodes (the spawning router owns the processes) and for a
// router's own node. nil when there is nothing to report.
func memInfo(pids []int) map[string]any {
	if len(pids) == 0 {
		return nil
	}
	ram := 0
	for _, pid := range pids {
		ram += procRSS(pid)
	}
	out := map[string]any{"ram_used_mib": ram / 1024, "ram_total_mib": hostMemKiB() / 1024}
	if used, total, ok := gpuMemFor(pids); ok {
		out["vram_used_mib"] = used
		out["vram_total_mib"] = total
	}
	return out
}

func procRSS(pid int) int {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				v, _ := strconv.Atoi(f[1])
				return v
			}
		}
	}
	return 0
}

func hostMemKiB() int {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				v, _ := strconv.Atoi(f[1])
				return v
			}
		}
	}
	return 0
}

// treePIDs returns pid plus every descendant process.
func treePIDs(pid int) []int {
	out := []int{pid}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/task/" + strconv.Itoa(pid) + "/children")
	if err != nil {
		return out
	}
	for _, f := range strings.Fields(string(b)) {
		if child, err := strconv.Atoi(f); err == nil {
			out = append(out, treePIDs(child)...)
		}
	}
	return out
}

// gpuMemFor sums nvidia-smi per-process memory over the given pids; total is
// the first GPU's capacity. ok is false when nvidia-smi is missing or none of
// the processes hold GPU memory (CPU-only exec nodes).
func gpuMemFor(pids []int) (used, total int, ok bool) {
	out, err := exec.Command("nvidia-smi", "--query-compute-apps=pid,used_memory", "--format=csv,noheader,nounits").Output()
	if err != nil {
		return 0, 0, false
	}
	want := map[int]bool{}
	for _, p := range pids {
		want[p] = true
	}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Split(strings.TrimSpace(line), ",")
		if len(f) != 2 {
			continue
		}
		pid, err1 := strconv.Atoi(strings.TrimSpace(f[0]))
		mib, err2 := strconv.Atoi(strings.TrimSpace(f[1]))
		if err1 == nil && err2 == nil && want[pid] {
			used += mib
			ok = true
		}
	}
	if !ok {
		return 0, 0, false
	}
	if tot, err := exec.Command("nvidia-smi", "--query-gpu=memory.total", "--format=csv,noheader,nounits").Output(); err == nil {
		total, _ = strconv.Atoi(strings.TrimSpace(strings.Split(string(tot), "\n")[0]))
	}
	return used, total, true
}
