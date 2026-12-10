//go:build !windows

// core/unmount_other.go - 非 Windows 平台强制卸载（占位实现）
package core

import "fmt"

// forceUnmountDrive 仅在 Windows 使用 WNetCancelConnection2W 强制断开；
// 其它平台走 UnmountRemote 各自的原生命令分支。
func forceUnmountDrive(name string) error {
	return fmt.Errorf("当前平台不支持强制卸载网络盘 %s", name)
}

// hadMapping 仅 Windows 需要（用于挂载前判断是否清理旧映射）。
func hadMapping(name string) bool { return false }
