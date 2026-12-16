//go:build windows

// dll_windows.go - 通过 easytier_ffi.dll 进程内组网（无需外部 easytier-core.exe）
// DLL 为官方 EasyTier 仓库 easytier-contrib/easytier-ffi 编译产物，放到 exe 同目录即可自动启用。
package core

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	ffiOnce     sync.Once
	ffiDLL      *syscall.DLL
	ffiErr      error
	procRun     *syscall.Proc
	procDel     *syscall.Proc
	procList    *syscall.Proc
	procCollect *syscall.Proc
	procGetErr  *syscall.Proc
	procFree    *syscall.Proc
)

func loadFfi() error {
	ffiOnce.Do(func() {
		// 优先中性名 etfnet.dll，兼容旧名 easytier_ffi.dll
		var base []string
		if exe, err := os.Executable(); err == nil {
			dir := filepath.Dir(exe)
			base = append(base, filepath.Join(dir, "etfnet.dll"), filepath.Join(dir, "easytier_ffi.dll"))
		}
		names := append(base, "etfnet.dll", "easytier_ffi.dll")
		for _, n := range names {
			if _, err := os.Stat(n); err != nil {
				continue
			}
			dll, err := syscall.LoadDLL(n)
			if err != nil {
				ffiErr = fmt.Errorf("加载 %s 失败: %v", n, err)
				return
			}
			ffiDLL = dll
			procRun = dll.MustFindProc("run_network_instance")
			procDel = dll.MustFindProc("delete_network_instance")
			procList = dll.MustFindProc("list_instance")
			procCollect = dll.MustFindProc("collect_network_infos")
			procGetErr = dll.MustFindProc("get_error_msg")
			procFree = dll.MustFindProc("free_string")
			return
		}
		ffiErr = errFfiNotFound
	})
	return ffiErr
}

var errFfiNotFound = fmt.Errorf("核心组件缺失（etfnet.dll），请将其放到程序同目录")

// cStr: 生成 NUL 结尾的 C 字符串指针
func cStr(s string) uintptr {
	b := append([]byte(s), 0)
	return uintptr(unsafe.Pointer(&b[0]))
}

var modKernel32 = syscall.NewLazyDLL("kernel32.dll")
var procLstrlenA = modKernel32.NewProc("lstrlenA")

func ptrToStr(p uintptr) string {
	if p == 0 {
		return ""
	}
	// CString 长度未知，用 lstrlenA 量长（实例信息 JSON 可达数百 KB，不能定长读）
	n, _, _ := procLstrlenA.Call(p)
	if n == 0 || n > 16<<20 {
		return ""
	}
	buf := unsafe.Slice((*byte)(unsafe.Pointer(p)), n)
	return string(buf)
}

// getFfiErr: 读取线程本地错误信息（须紧随失败调用、锁线程调用）
func getFfiErr() string {
	var p uintptr
	procGetErr.Call(uintptr(unsafe.Pointer(&p)))
	msg := ptrToStr(p)
	if p != 0 {
		procFree.Call(p)
	}
	return msg
}

func mustUintptr(a uintptr, _ uintptr, _ error) uintptr { return a }

// 锁线程执行 FFI 调用，避免 goroutine 迁移导致线程本地错误信息丢失
func ffiCall(fn func() uintptr) uintptr {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	return fn()
}

// collectFfiInfos: 列出运行中实例 {实例名: 运行信息JSON}
func collectFfiInfos() map[string]string {
	const max = 16
	buf := make([]kvPairC, max)
	n, _, _ := procCollect.Call(uintptr(unsafe.Pointer(&buf[0])), max)
	out := map[string]string{}
	for i := 0; i < int(n); i++ {
		k := ptrToStr(buf[i].key)
		v := ptrToStr(buf[i].value)
		if k != "" {
			out[k] = v
			if os.Getenv("ETF_DEBUG") != "" {
				fmt.Println("[debug]", k, v)
			}
		}
		if buf[i].key != 0 {
			procFree.Call(buf[i].key)
		}
		if buf[i].value != 0 {
			procFree.Call(buf[i].value)
		}
	}
	return out
}

type kvPairC struct{ key, value uintptr }

// startViaDLL: 进程内启动组网实例，等待虚拟 IP，失败返回错误
func startViaDLL(name, secret string, peers []string, vip string) (string, error) {
	if err := loadFfi(); err != nil {
		return "", err
	}
	rc := ffiCall(func() uintptr { return mustUintptr(procRun.Call(cStr(buildInstanceToml(name, secret, peers, vip)))) })
	if rc != 0 {
		return "", fmt.Errorf("进程内启动失败: %s", getFfiErr())
	}

	for i := 0; i < 30; i++ {
		for _, info := range collectFfiInfos() {
			if v := extractVIP(info); v != "" {
				return v, nil
			}
		}
		time.Sleep(2 * time.Second)
	}
	return "", fmt.Errorf("进程内组网 60s 内未获得虚拟 IP（检查网络名/密码/节点可达性）")
}

// StopDLLInstance: 停止本进程的进程内组网实例
func StopDLLInstance() {
	if err := loadFfi(); err != nil || currentInstName == "" {
		return
	}
	name := cStr(currentInstName)
	arr := []uintptr{name}
	ffiCall(func() uintptr {
		procDel.Call(uintptr(unsafe.Pointer(&arr[0])), 1)
		return 0
	})
}

// ffiInstanceAlive: 本进程内是否有组网实例在跑（改连接码时判断是否需要先停旧实例）
func ffiInstanceAlive() bool {
	if err := loadFfi(); err != nil {
		return false
	}
	return len(collectFfiInfos()) > 0
}

// ffiVirtualIP: 从进程内实例信息里取本机虚拟 IP。
// 纯进程内（FFI）模式下安装目录没有 etfnet-cli.exe，getVirtualIP() 恒为空，
// 必须走这里，否则上层会拿到空地址却以为已连接。
func ffiVirtualIP() string {
	if err := loadFfi(); err != nil {
		return ""
	}
	for _, info := range collectFfiInfos() {
		if v := extractVIP(info); v != "" {
			return v
		}
	}
	return ""
}
