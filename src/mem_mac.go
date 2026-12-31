//go:build !windows

package main

import (
	"context"
	"regexp"
	"strconv"
	"strings"
)

// Use the built-in tools so macOS releases can still be cross-compiled without cgo.
func macMemory(ctx context.Context) memorySnapshot {
	total, _ := strconv.Atoi(strings.TrimSpace(commandOutput(ctx, "/usr/sbin/sysctl", "-n", "hw.memsize")))
	vm := commandOutput(ctx, "/usr/bin/vm_stat")
	ps := commandOutput(ctx, "/bin/ps", "-axo", "pid=,ppid=,rss=")
	gpu := commandOutput(ctx, "/usr/sbin/ioreg", "-r", "-c", "IOGPU", "-l", "-d", "1", "-w", "0")
	m := parseMacMemory(total, vm, ps, gpu)
	if len(m.devices) == 0 {
		name := strings.TrimSpace(commandOutput(ctx, "/usr/sbin/sysctl", "-n", "machdep.cpu.brand_string"))
		if strings.HasPrefix(name, "Apple ") {
			m.devices = []gpuMemory{appleGPU(name, gpu)}
			addGPUs(m.host, m.devices)
		}
	}
	return m
}

func parseMacMemory(total int, vm, ps, gpu string) memorySnapshot {
	m := memorySnapshot{host: map[string]any{}, totalKiB: total / 1024, rss: map[int]int{}, children: map[int][]int{}}
	_, size, _ := strings.Cut(vm, "page size of ")
	size, _, _ = strings.Cut(size, " ")
	page, _ := strconv.Atoi(size)
	pages := map[string]int{}
	for line := range strings.SplitSeq(vm, "\n") {
		k, v, _ := strings.Cut(line, ":")
		if n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(v), ".")); err == nil {
			pages[k] = n
		}
	}
	// Estimate available RAM from free, inactive and speculative pages.
	available := (pages["Pages free"] + pages["Pages inactive"] + pages["Pages speculative"]) * page
	if _, ok := pages["Pages free"]; ok && page > 0 && total > 0 && available <= total {
		m.host["ram_total_mib"] = total >> 20
		m.host["ram_used_mib"] = (total - available) >> 20
	}
	for line := range strings.SplitSeq(ps, "\n") {
		f := strings.Fields(line)
		if len(f) != 3 {
			continue
		}
		pid, a := strconv.Atoi(f[0])
		parent, b := strconv.Atoi(f[1])
		rss, c := strconv.Atoi(f[2])
		if a == nil && b == nil && c == nil {
			m.rss[pid] = rss
			m.children[parent] = append(m.children[parent], pid)
		}
	}
	// Apple Silicon reports allocations from the shared system memory pool.
	model := regexp.MustCompile(`"model"\s*=\s*<?"(Apple [^"]+)"`)
	for block := range strings.SplitSeq(gpu, "+-o ") {
		name := model.FindStringSubmatch(block)
		if name == nil {
			continue
		}
		d := appleGPU(name[1], block)
		d.Index = len(m.devices)
		m.devices = append(m.devices, d)
	}
	addGPUs(m.host, m.devices)
	return m
}

var appleAllocation = regexp.MustCompile(`"Alloc system memory"\s*=\s*([0-9]+)`)

func appleGPU(name, data string) gpuMemory {
	d := gpuMemory{Vendor: "Apple", Name: name, Shared: true}
	if match := appleAllocation.FindStringSubmatch(data); match != nil {
		if n, err := strconv.Atoi(match[1]); err == nil {
			mib := n >> 20
			d.Used = &mib
		}
	}
	return d
}
