//go:build windows

// core/unmount_windows.go - Windows 网络盘强制卸载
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

// forceUnmountDrive 用 WNetCancelConnection2W 强制断开网络驱动器映射。
// 关键点：fForce=TRUE 会关闭占用该盘符的打开文件与资源管理器句柄——
// 这正是 `net use X: /delete /y` 在盘符被占用时返回 access denied(5)
// 却不打印任何文本（exit status 5:）的根因。
// name 形如 "Z:"。已断开 / 未连接均视为成功（幂等）。
func forceUnmountDrive(name string) error {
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
	// dwFlags=0（不更新持久连接记录），fForce=1（强制关闭已打开的文件）
	r, _, _ := procWNetCancelConnection2W.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(0),
		uintptr(1),
	)
	rc := uint32(r)
	if rc == wnetOK || rc == wnetNotConnected {
		return nil
	}
	return fmt.Errorf("WNetCancelConnection2W 错误码 %d (%w)", rc, syscall.Errno(rc))
}

// hadMapping: 该盘符当前是否存在网络映射。
// 用于决定挂载前是否需要强制清理并提示用户（避免无谓的句柄关闭与日志噪音）。
// 本地盘/未映射时 WNetGetConnectionW 返回 ERROR_NOT_CONNECTED 等非 0 值。
func hadMapping(name string) bool {
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return false
	}
	if err := procWNetGetConnectionW.Find(); err != nil {
		return false
	}
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	// DWORD WNetGetConnectionW(LPCWSTR lpLocalName, LPWSTR lpRemoteName, LPDWORD lpnLength)
	r, _, _ := procWNetGetConnectionW.Call(
		uintptr(unsafe.Pointer(p)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&n)),
	)
	return uint32(r) == wnetOK
}
