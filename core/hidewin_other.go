//go:build !windows

package core

import "syscall"

func hideWindowAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

// HideWindowAttr: 导出给上层使用
func HideWindowAttr() *syscall.SysProcAttr { return hideWindowAttr() }
