//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func pciAddress(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	// NVIDIA prints eight domain digits, Linux normally prints four.
	if len(s) == 16 {
		s = strings.TrimPrefix(s, "0000")
	}
	return s
}

func readValue(path string) string {
	b, _ := os.ReadFile(path)
	return strings.TrimSpace(string(b))
}

func readMiB(path string) *int {
	v, err := strconv.ParseUint(readValue(path), 10, 64)
	if err != nil {
		return nil
	}
	mib := int(v >> 20)
	return &mib
}

func (m *memorySnapshot) detectDRM(root, pciList string) {
	names := map[string]string{}
	for line := range strings.SplitSeq(pciList, "\n") {
		fields := strings.Split(line, "\"")
		if len(fields) >= 6 {
			names[pciAddress(fields[0])] = fields[5]
		}
	}
	seen := map[string]bool{}
	next := 0
	for _, d := range m.devices {
		seen[d.pci] = true
		next = max(next, d.Index+1)
	}
	cards, _ := filepath.Glob(filepath.Join(root, "card[0-9]*"))
	for _, card := range cards {
		if _, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(card), "card")); err != nil {
			continue
		}
		dir := card + "/device/"
		var pci, driver string
		for line := range strings.SplitSeq(readValue(dir+"uevent"), "\n") {
			k, v, _ := strings.Cut(line, "=")
			switch k {
			case "PCI_SLOT_NAME":
				pci = pciAddress(v)
			case "DRIVER":
				driver = v
			}
		}
		if pci == "" || seen[pci] {
			continue
		}
		vendor := map[string]string{"0x1002": "AMD", "0x8086": "Intel", "0x10de": "NVIDIA"}[readValue(dir+"vendor")]
		if vendor == "" {
			continue
		}
		name := readValue(dir + "product_name")
		if name == "" {
			name = names[pci]
		}
		if name == "" {
			name = readValue(dir + "device")
		}
		d := gpuMemory{Index: next, Vendor: vendor, Name: name, uuid: pci, pci: pci}
		if total := readMiB(dir + "mem_info_vram_total"); total != nil && *total > 0 {
			d.Total = *total
			d.Used = readMiB(dir + "mem_info_vram_used")
		} else if vendor == "Intel" {
			nodes, _ := filepath.Glob(dir + "drm/renderD*")
			if len(nodes) > 0 {
				intelMemory("/dev/dri/"+filepath.Base(nodes[0]), driver, &d)
			}
		}
		seen[pci] = true
		next++
		m.devices = append(m.devices, d)
	}
}

// DRM clients may share a file description across several descriptors or PIDs.
func (m memorySnapshot) drmUsage(pids []int, usage map[string]int) {
	cards := map[string]gpuMemory{}
	for _, d := range m.devices {
		if d.Vendor == "AMD" || d.Vendor == "Intel" {
			cards[d.pci] = d
		}
	}
	if len(cards) == 0 {
		return
	}
	seen := map[string]bool{}
	for _, pid := range pids {
		files, _ := filepath.Glob("/proc/" + strconv.Itoa(pid) + "/fdinfo/*")
		for _, file := range files {
			target, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/fd/" + filepath.Base(file))
			if err == nil && !strings.HasPrefix(target, "/dev/dri/") {
				continue
			}
			data := readValue(file)
			if !strings.Contains(data, "drm-client-id:") {
				continue
			}
			pci, id, used := drmClient(data, cards)
			if id == "" || seen[id] || used < 0 {
				continue
			}
			seen[id] = true
			usage[pci] += used
		}
	}
}

func drmClient(data string, cards map[string]gpuMemory) (string, string, int) {
	fields := map[string]string{}
	for line := range strings.SplitSeq(data, "\n") {
		key, value, _ := strings.Cut(line, ":")
		fields[key] = strings.TrimSpace(value)
	}
	pci := pciAddress(fields["drm-pdev"])
	d, ok := cards[pci]
	id := fields["drm-client-id"]
	if !ok || id == "" {
		return "", "", -1
	}
	var bytes uint64
	found := false
	// Newer drivers report resident or total bytes instead of drm-memory.
	regions := map[string]string{}
	for _, prefix := range []string{"drm-total-", "drm-memory-", "drm-resident-"} {
		for key, value := range fields {
			if region, ok := strings.CutPrefix(key, prefix); ok {
				regions[region] = value
			}
		}
	}
	for region, value := range regions {
		region = strings.TrimRight(region, "0123456789")
		if d.Shared && region != "system" && region != "gtt" || !d.Shared && region != "vram" && region != "local" {
			continue
		}
		f := strings.Fields(value)
		if len(f) == 0 {
			continue
		}
		v, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			continue
		}
		if len(f) > 1 {
			switch f[1] {
			case "KiB":
				v <<= 10
			case "MiB":
				v <<= 20
			case "B":
			default:
				continue
			}
		}
		bytes += v
		found = true
	}
	if !found {
		return "", "", -1
	}
	return pci, pci + "/" + id, int(bytes >> 20)
}
