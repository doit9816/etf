//go:build windows

// core/unmount_windows.go - Windows 网络盘卸载
package core

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	modMpr                     = syscall.NewLazyDLL("mpr.dll")
	procWNetCancelConnection2W = modMpr.NewProc("WNetCancelConnection2W")
	procWNetGetConnectionW     = modMpr.NewProc("WNetGetConnectionW")
)

const (
	wnetOK           = 0    // NO_ERROR
	wnetNotConnected = 2250 // ERROR_NOT_CONNECTED：本来就没挂载，幂等视为成功
)

// 不强制关闭其他程序正在使用的文件。
func unmountDrive(name string) error {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	// 必须先校验 proc 可用：Proc.Call 在 proc 找不到时返回值不可信，
	// 不校验可能把「API 不可用」误判成「卸载成功」。
	if err := procWNetCancelConnection2W.Find(); err != nil {
		return fmt.Errorf("mpr.dll WNetCancelConnection2W 不可用: %v", err)
	}
	// DWORD WNetCancelConnection2W(LPCWSTR lpName, DWORD dwFlags, BOOL fForce)
	// dwFlags=0（不更新持久连接记录），fForce=0（保留已打开的文件）
	r, _, _ := procWNetCancelConnection2W.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(0),
		uintptr(0),
	)
	rc := uint32(r)
	if rc == wnetOK || rc == wnetNotConnected {
		return nil
	}
	return fmt.Errorf("WNetCancelConnection2W 错误码 %d (%w)", rc, syscall.Errno(rc))
}

func mappingTarget(name string) string {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return ""
	}
	if err := procWNetGetConnectionW.Find(); err != nil {
		return ""
	}
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	// DWORD WNetGetConnectionW(LPCWSTR lpLocalName, LPWSTR lpRemoteName, LPDWORD lpnLength)
	r, _, _ := procWNetGetConnectionW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&n)),
	)
	if uint32(r) != wnetOK {
		return ""
	}
	return syscall.UTF16ToString(buf)
}
