//go:build !windows

// core/refresh_other.go - 非 Windows 平台无 Explorer 刷新需求
package core

func notifyDriveAdded(drive string)   {}
func notifyDriveRemoved(drive string) {}
func notifyDriveChanged(drive string) {}

// RefreshMountedDrive: 非 Windows 平台空实现，保持调用方无需判断平台。
func RefreshMountedDrive(drive string) {}
