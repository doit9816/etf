//go:build darwin || linux

package core

import "syscall"

func GetDiskCapacity(path string) (DiskCapacity, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return DiskCapacity{}, err
	}
	return DiskCapacity{Total: uint64(st.Blocks) * uint64(st.Bsize), Available: uint64(st.Bavail) * uint64(st.Bsize)}, nil
}
