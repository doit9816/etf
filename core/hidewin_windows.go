//go:build windows

package core

import "syscall"

func hideWindowAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: 0x08000000, // CREATE_NO_WINDOW
	}
}

// HideWindowAttr: 隐藏子进程控制台窗口（导出给上层使用）
func HideWindowAttr() *syscall.SysProcAttr { return hideWindowAttr() }
