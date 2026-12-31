//go:build !windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestMemInfoSelf(t *testing.T) {
	m := readMemory(t.Context()).memInfo([]int{os.Getpid()})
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
	if (memorySnapshot{}).memInfo(nil) != nil {
		t.Fatal("empty pids must yield nil")
	}
}

func TestTreePIDsSelf(t *testing.T) {
	pids := readMemory(t.Context()).treePIDs(os.Getpid())
	if len(pids) == 0 || pids[0] != os.Getpid() {
		t.Fatalf("bad tree: %v", pids)
	}
}

func TestMemoryMultiGPU(t *testing.T) {
	m := parseMemory("MemTotal: 8192 kB\nMemAvailable: 3072 kB\n",
		"0, GPU-A, 300, 8192, A, 00000000:01:00.0\n1, GPU-B, 500, 24576, B, 00000000:02:00.0\n2, GPU-C, 0, 4096, C, 00000000:03:00.0\n3, GPU-D, [N/A], 4096",
		"GPU-B, 42, 100\nGPU-B, 43, 150\nGPU-A, 42, 200\nGPU-B, 44, 250\nGPU-C, 42, [N/A]")
	addGPUs(m.host, m.devices)
	if m.host["ram_used_mib"] != 5 || m.host["ram_total_mib"] != 8 || m.host["vram_used_mib"] != 800 || m.host["vram_total_mib"] != 36864 {
		t.Fatalf("host: %v", m.host)
	}
	backend := m.memInfo([]int{42, 43})
	if backend["vram_used_mib"] != 450 || backend["vram_total_mib"] != 32768 {
		t.Fatalf("backend: %v", backend)
	}
	gpus := backend["gpus"].([]gpuMemory)
	if len(gpus) != 2 || gpus[1].Index != 1 || *gpus[1].Used != 250 {
		t.Fatalf("devices: %v", gpus)
	}
	if single := m.memInfo([]int{43}); single["vram_total_mib"] != 24576 || single["vram_used_mib"] != 150 {
		t.Fatalf("second GPU: %v", single)
	}
}

func TestMixedGPU(t *testing.T) {
	root := t.TempDir()
	for i, vendor := range []string{"0x10de", "0x1002", "0x8086"} {
		dir := filepath.Join(root, fmt.Sprintf("card%d/device", i))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{"vendor": vendor, "uevent": fmt.Sprintf("PCI_SLOT_NAME=0000:0%d:00.0\n", i+1)}
		if i == 1 {
			files["mem_info_vram_used"] = "536870912"
			files["mem_info_vram_total"] = "8589934592"
		}
		for name, value := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	m := parseMemory("", "0, GPU-A, 128, 4096, NVIDIA Test, 00000000:01:00.0", "")
	m.detectDRM(root, "0000:02:00.0 \"VGA\" \"AMD\" \"Radeon\"\n0000:03:00.0 \"VGA\" \"Intel\" \"Arc\"")
	if len(m.devices) != 3 || m.devices[1].Name != "Radeon" || m.devices[2].Name != "Arc" {
		t.Fatalf("inventory: %+v", m.devices)
	}
	addGPUs(m.host, m.devices)
	if m.host["vram_used_mib"] != nil || m.host["vram_total_mib"] != nil {
		t.Fatal("incomplete counters reported as complete")
	}
	m.devices[2].Shared = true
	addGPUs(m.host, m.devices)
	if m.host["vram_used_mib"] != 640 || m.host["vram_total_mib"] != 12288 {
		t.Fatalf("totals: %v", m.host)
	}
}

func TestDRMClient(t *testing.T) {
	for _, test := range []struct {
		shared bool
		key    string
	}{
		{false, "vram"}, {false, "local0"}, {true, "system0"},
	} {
		pci, id, used := drmClient("drm-pdev: 0000:01:00.0\ndrm-client-id: 7\ndrm-memory-"+test.key+": 3072 KiB\ndrm-memory-other: 4 MiB", map[string]gpuMemory{"0000:01:00.0": {Shared: test.shared}})
		if pci != "0000:01:00.0" || id != "0000:01:00.0/7" || used != 3 {
			t.Fatalf("%s: %s %s %d", test.key, pci, id, used)
		}
	}
}

func TestAppleMemory(t *testing.T) {
	m := parseMacMemory(8192<<20, "Mach Virtual Memory Statistics: (page size of 16384 bytes)\nPages free: 65536.\nPages inactive: 65536.\n", "1 0 1024\n2 1 2048", `+-o AGXAccelerator
 "PerformanceStatistics" = {"Alloc system memory"=2147483648}
 "model" = "Apple M2 Max"`)
	if m.host["ram_used_mib"] != 6144 || m.host["vram_total_mib"] != nil || len(m.devices) != 1 || !m.devices[0].Shared || *m.devices[0].Used != 2048 {
		t.Fatalf("Apple: %+v", m)
	}
	if m.memInfo(m.treePIDs(1))["ram_used_mib"] != 3 {
		t.Fatal("wrong process RAM")
	}
}
