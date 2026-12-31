//go:build linux && (amd64 || arm64)

package main

import (
	"encoding/binary"
	"os"
	"syscall"
	"unsafe"
)

// Match the Linux DRM UAPI for DRM_IOCTL_XE_DEVICE_QUERY and DRM_IOCTL_I915_QUERY.
// Query the size first, then let the driver populate the memory region list.
func intelMemory(path, driver string, d *gpuMemory) {
	if driver != "xe" && driver != "i915" {
		return
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return
	}
	defer f.Close()
	query := func(data *byte, size uint32) uint32 {
		if driver == "xe" {
			q := struct {
				Extensions  uint64
				Query, Size uint32
				Data        *byte
				Reserved    [2]uint64
			}{Query: 1, Size: size, Data: data}
			_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), 0xc0286440, uintptr(unsafe.Pointer(&q)))
			if errno != 0 {
				return 0
			}
			return q.Size
		}
		type item struct {
			ID            uint64
			Length, Flags uint32
			Data          *byte
		}
		i := item{ID: 4, Length: size, Data: data}
		q := struct {
			Count, Flags uint32
			Items        *item
		}{Count: 1, Items: &i}
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), 0xc0106479, uintptr(unsafe.Pointer(&q)))
		if errno != 0 {
			return 0
		}
		return i.Length
	}
	size := query(nil, 0)
	if size == 0 || size > 1<<20 {
		return
	}
	data := make([]byte, size)
	if query(&data[0], size) == size {
		intelRegions(data, driver, d)
	}
}

func intelRegions(data []byte, driver string, d *gpuMemory) {
	// Both region records are 88 bytes. Only class 1 is device-local.
	offset := 8
	if driver == "i915" {
		offset = 16
	}
	if len(data) < offset {
		return
	}
	count := int(binary.NativeEndian.Uint32(data))
	if count == 0 || count > (len(data)-offset)/88 {
		return
	}
	var total, used uint64
	for i := 0; i < count; i++ {
		region := data[offset+i*88:]
		if binary.NativeEndian.Uint16(region) != 1 {
			continue
		}
		capacity := binary.NativeEndian.Uint64(region[8:])
		value := binary.NativeEndian.Uint64(region[16:])
		if value > capacity {
			return
		}
		if driver == "i915" {
			value = capacity - value
		}
		total += capacity
		used += value
	}
	d.Shared = total == 0
	d.Total = int(total >> 20)
	// Without performance permissions both drivers can mask usage as zero.
	if used != 0 {
		mib := int(used >> 20)
		d.Used = &mib
	}
}
