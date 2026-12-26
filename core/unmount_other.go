//go:build !windows

// core/unmount_other.go - 非 Windows 平台卸载（占位实现）
package core

import "fmt"

// 不强制关闭其他程序正在使用的文件。
func unmountDrive(name string) error {
	return fmt.Errorf("当前平台不支持卸载网络盘 %s", name)
}

func mappingTarget(name string) string { return "" }
