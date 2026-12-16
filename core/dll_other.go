//go:build !windows && !(darwin && cgo)

package core

import "fmt"

func loadFfi() error {
	return fmt.Errorf("进程内 DLL 模式仅支持 Windows / macOS(cgo)")
}

func startViaDLL(name, secret string, peers []string, vip string) (string, error) {
	return "", fmt.Errorf("进程内 DLL 模式仅支持 Windows / macOS(cgo)")
}

// StopDLLInstance: 非 DLL 平台无操作
func StopDLLInstance() {}

// InstanceInfos: 非 DLL 平台无实例信息
func InstanceInfos() map[string]string { return nil }

// peersFromRoutes: 非 DLL 平台无路由表可读
func peersFromRoutes(selfIP string) []PeerInfo { return nil }

// ffiInstanceAlive: 非 DLL 平台恒为 false
func ffiInstanceAlive() bool { return false }

// ffiVirtualIP: 非 DLL 平台恒为空
func ffiVirtualIP() string { return "" }
