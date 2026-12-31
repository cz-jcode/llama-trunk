//go:build !windows

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Share one device inventory and process listing across a topology response.
type memorySnapshot struct {
	totalKiB int
	host     map[string]any
	devices  []gpuMemory
	apps     map[int]map[string]int
	rss      map[int]int
	children map[int][]int
}

type gpuMemory struct {
	Index  int    `json:"index"`
	Vendor string `json:"vendor"`
	Name   string `json:"name"`
	Used   *int   `json:"vram_used_mib,omitempty"`
	Total  int    `json:"vram_total_mib,omitempty"`
	Shared bool   `json:"shared,omitempty"`
	uuid   string
	pci    string
}

func commandOutput(ctx context.Context, name string, args ...string) string {
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func readMemory(ctx context.Context) memorySnapshot {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if runtime.GOOS == "darwin" {
		return macMemory(ctx)
	}
	b, _ := os.ReadFile("/proc/meminfo")
	query := func(fields string) string {
		return commandOutput(ctx, "nvidia-smi", fields, "--format=csv,noheader,nounits")
	}
	devices := query("--query-gpu=index,uuid,memory.used,memory.total,name,pci.bus_id")
	var apps string
	if devices != "" {
		apps = query("--query-compute-apps=gpu_uuid,pid,used_memory")
	}
	m := parseMemory(string(b), devices, apps)
	if runtime.GOOS == "linux" {
		m.detectDRM("/sys/class/drm", commandOutput(ctx, "lspci", "-D", "-mm"))
	}
	addGPUs(m.host, m.devices)
	return m
}

func fieldKiB(data, key string) int {
	for line := range strings.SplitSeq(data, "\n") {
		if strings.HasPrefix(line, key) {
			f := strings.Fields(line)
			if len(f) >= 2 {
				if v, err := strconv.Atoi(f[1]); err == nil {
					return v
				}
			}
		}
	}
	return -1
}

func parseMemory(data, devices, apps string) memorySnapshot {
	m := memorySnapshot{totalKiB: fieldKiB(data, "MemTotal:"), host: map[string]any{}, apps: map[int]map[string]int{}}
	if avail := fieldKiB(data, "MemAvailable:"); avail >= 0 && m.totalKiB > 0 && avail <= m.totalKiB {
		m.host["ram_total_mib"] = m.totalKiB / 1024
		m.host["ram_used_mib"] = (m.totalKiB - avail) / 1024
	}
	for line := range strings.SplitSeq(devices, "\n") {
		f := strings.Split(line, ",")
		if len(f) != 6 {
			continue
		}
		index, e1 := strconv.Atoi(strings.TrimSpace(f[0]))
		uuid := strings.TrimSpace(f[1])
		used, e2 := strconv.Atoi(strings.TrimSpace(f[2]))
		total, e3 := strconv.Atoi(strings.TrimSpace(f[3]))
		if e1 != nil || index < 0 || uuid == "" {
			continue
		}
		d := gpuMemory{Index: index, Vendor: "NVIDIA", Name: strings.TrimSpace(f[4]), uuid: uuid, pci: pciAddress(f[5])}
		if e2 == nil && used >= 0 {
			d.Used = &used
		}
		if e3 == nil && total > 0 {
			d.Total = total
		}
		m.devices = append(m.devices, d)
	}
	for line := range strings.SplitSeq(apps, "\n") {
		f := strings.Split(line, ",")
		if len(f) != 3 {
			continue
		}
		uuid := strings.TrimSpace(f[0])
		pid, e1 := strconv.Atoi(strings.TrimSpace(f[1]))
		used, e2 := strconv.Atoi(strings.TrimSpace(f[2]))
		if e1 != nil || e2 != nil || used < 0 {
			continue
		}
		if m.apps[pid] == nil {
			m.apps[pid] = map[string]int{}
		}
		m.apps[pid][uuid] += used
	}
	return m
}

func addGPUs(out map[string]any, devices []gpuMemory) {
	if len(devices) == 0 {
		return
	}
	used, total := 0, 0
	complete, knownCapacity := true, true
	for _, d := range devices {
		if d.Shared {
			continue
		}
		if d.Total == 0 {
			knownCapacity = false
		}
		if d.Used == nil {
			complete = false
		} else {
			used += *d.Used
		}
		total += d.Total
	}
	out["gpus"] = devices
	if total > 0 && knownCapacity {
		out["vram_total_mib"] = total
		if complete {
			out["vram_used_mib"] = used
		}
	}
}

func (m memorySnapshot) memInfo(pids []int) map[string]any {
	if len(pids) == 0 {
		return nil
	}
	out := map[string]any{}
	ram := 0
	usage := map[string]int{}
	for _, pid := range pids {
		if m.rss != nil {
			ram += m.rss[pid]
		} else {
			ram += procRAM(pid)
		}
		for uuid, mib := range m.apps[pid] {
			usage[uuid] += mib
		}
	}
	if m.totalKiB > 0 && ram > 0 {
		out["ram_used_mib"] = ram / 1024
		out["ram_total_mib"] = m.totalKiB / 1024
	}
	m.drmUsage(pids, usage)
	var active []gpuMemory
	for _, d := range m.devices {
		if used, ok := usage[d.uuid]; ok {
			d.Used = &used
			active = append(active, d)
		}
	}
	addGPUs(out, active)
	return out
}

// PSS apportions shared pages across workers. Fall back to RSS on older kernels.
func procRAM(pid int) int {
	base := "/proc/" + strconv.Itoa(pid) + "/"
	if b, err := os.ReadFile(base + "smaps_rollup"); err == nil {
		if pss := fieldKiB(string(b), "Pss:"); pss >= 0 {
			return pss
		}
	}
	b, _ := os.ReadFile(base + "status")
	return max(0, fieldKiB(string(b), "VmRSS:"))
}

// Each thread has its own children list, including non-main Go threads.
func (m memorySnapshot) treePIDs(pid int) []int {
	out := []int{pid}
	seen := map[int]bool{pid: true}
	for i := 0; i < len(out); i++ {
		if m.children != nil {
			for _, child := range m.children[out[i]] {
				if !seen[child] {
					seen[child] = true
					out = append(out, child)
				}
			}
			continue
		}
		paths, _ := filepath.Glob("/proc/" + strconv.Itoa(out[i]) + "/task/*/children")
		for _, path := range paths {
			b, _ := os.ReadFile(path)
			for _, f := range strings.Fields(string(b)) {
				if child, err := strconv.Atoi(f); err == nil && !seen[child] {
					seen[child] = true
					out = append(out, child)
				}
			}
		}
	}
	return out
}
