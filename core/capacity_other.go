//go:build !windows && !darwin && !linux

package core

import "errors"

func GetDiskCapacity(path string) (DiskCapacity, error) {
	return DiskCapacity{}, errors.New("unsupported filesystem")
}
