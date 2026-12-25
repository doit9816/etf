//go:build windows

package core

import (
	"syscall"
	"unsafe"
)

var diskFreeSpaceEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

func GetDiskCapacity(path string) (DiskCapacity, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return DiskCapacity{}, err
	}
	var available, total, free uint64
	r, _, err := diskFreeSpaceEx.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&available)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&free)))
	if r == 0 {
		return DiskCapacity{}, err
	}
	return DiskCapacity{Total: total, Available: available}, nil
}
