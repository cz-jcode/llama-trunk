//go:build linux && (amd64 || arm64)

package main

import (
	"encoding/binary"
	"testing"
)

func TestIntelRegions(t *testing.T) {
	for driver, offset := range map[string]int{"xe": 8, "i915": 16} {
		data := make([]byte, offset+176)
		binary.NativeEndian.PutUint32(data, 2)
		var d gpuMemory
		intelRegions(data, driver, &d)
		if !d.Shared {
			t.Fatal("missing shared memory")
		}
		region := data[offset+88:]
		binary.NativeEndian.PutUint16(region, 1)
		binary.NativeEndian.PutUint64(region[8:], 8192<<20)
		value := uint64(2048 << 20)
		if driver == "i915" {
			value = 6144 << 20
		}
		binary.NativeEndian.PutUint64(region[16:], value)
		intelRegions(data, driver, &d)
		if d.Shared || d.Total != 8192 || d.Used == nil || *d.Used != 2048 {
			t.Fatalf("%s: %+v", driver, d)
		}
	}
}
