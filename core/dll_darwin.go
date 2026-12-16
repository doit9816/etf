//go:build darwin && cgo

// dll_darwin.go - macOS 通过 easytier_ffi.dylib 进程内组网（cgo + dlopen）
package core

/*
#cgo LDFLAGS: -ldl
#include <dlfcn.h>
#include <stdlib.h>

static void *g_ffi = NULL;
static int (*p_run)(const char *) = NULL;
static int (*p_del)(const char **, unsigned long long) = NULL;
static long long (*p_collect)(void *, unsigned long long) = NULL;
static void (*p_geterr)(const char **) = NULL;
static void (*p_free)(const char *) = NULL;

int ffi_open(const char *path) {
    g_ffi = dlopen(path, RTLD_NOW | RTLD_LOCAL);
    if (!g_ffi) return -1;
    p_run     = (int (*)(const char *))dlsym(g_ffi, "run_network_instance");
    p_del     = (int (*)(const char **, unsigned long long))dlsym(g_ffi, "delete_network_instance");
    p_collect = (long long (*)(void *, unsigned long long))dlsym(g_ffi, "collect_network_infos");
    p_geterr  = (void (*)(const char **))dlsym(g_ffi, "get_error_msg");
    p_free    = (void (*)(const char *))dlsym(g_ffi, "free_string");
    return (p_run && p_del && p_collect && p_geterr && p_free) ? 0 : -1;
}
int ffi_run(const char *cfg) { return p_run ? p_run(cfg) : -1; }
long long ffi_collect(void *buf, unsigned long long n) { return p_collect ? p_collect(buf, n) : -1; }
const char *ffi_err() { const char *p = NULL; if (p_geterr) p_geterr(&p); return p; }
void ffi_freestr(const char *p) { if (p_free) p_free(p); }
int ffi_del(const char *name) {
    if (!p_del) return -1;
    const char *arr[1] = {name};
    return p_del(arr, 1);
}
*/
import "C"

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
	"unsafe"
)

var (
	ffiOnce sync.Once
	ffiOpen bool
	ffiErrD error
)

type kvPairC struct{ key, value *C.char }

func loadFfi() error {
	ffiOnce.Do(func() {
		// 优先中性名 libetfnet.dylib，兼容旧名 easytier_ffi.dylib
		var paths []string
		if exe, err := os.Executable(); err == nil {
			dir := filepath.Dir(exe)
			paths = append(paths, filepath.Join(dir, "libetfnet.dylib"), filepath.Join(dir, "easytier_ffi.dylib"))
		}
		paths = append(paths, "libetfnet.dylib", "easytier_ffi.dylib")
		for _, p := range paths {
			if _, err := os.Stat(p); err != nil {
				continue
			}
			cp := C.CString(p)
			defer C.free(unsafe.Pointer(cp))
			if C.ffi_open(cp) == 0 {
				ffiOpen = true
				return
			}
			ffiErrD = fmt.Errorf("加载 %s 失败", p)
			return
		}
		ffiErrD = fmt.Errorf("核心组件缺失（libetfnet.dylib），请将其放到程序同目录")
	})
	return ffiErrD
}

func getFfiErrStr() string {
	p := C.ffi_err()
	if p == nil {
		return ""
	}
	s := C.GoString(p)
	C.ffi_freestr(p)
	return s
}

func collectFfiInfos() map[string]string {
	const max = 16
	buf := make([]kvPairC, max)
	n := C.ffi_collect(unsafe.Pointer(&buf[0]), max)
	out := map[string]string{}
	for i := 0; i < int(n); i++ {
		k, v := C.GoString(buf[i].key), C.GoString(buf[i].value)
		if k != "" {
			out[k] = v
			if os.Getenv("ETF_DEBUG") != "" {
				fmt.Println("[debug]", k, v)
			}
		}
		if buf[i].key != nil {
			C.ffi_freestr(buf[i].key)
		}
		if buf[i].value != nil {
			C.ffi_freestr(buf[i].value)
		}
	}
	return out
}

// startViaDLL: 进程内启动组网实例，等待虚拟 IP
func startViaDLL(name, secret string, peers []string, vip string) (string, error) {
	if err := loadFfi(); err != nil {
		return "", err
	}
	cfg := C.CString(buildInstanceToml(name, secret, peers, vip))
	defer C.free(unsafe.Pointer(cfg))
	if C.ffi_run(cfg) != 0 {
		return "", fmt.Errorf("进程内启动失败: %s", getFfiErrStr())
	}
	for i := 0; i < 30; i++ {
		for _, info := range collectFfiInfos() {
			if vip := extractVIP(info); vip != "" {
				return vip, nil
			}
		}
		time.Sleep(2 * time.Second)
	}
	return "", fmt.Errorf("进程内组网 60s 内未获得虚拟 IP（macOS 需 sudo 运行以创建 utun 网卡）")
}

// StopDLLInstance: 停止本进程的进程内组网实例
func StopDLLInstance() {
	if err := loadFfi(); err != nil || currentInstName == "" {
		return
	}
	n := C.CString(currentInstName)
	defer C.free(unsafe.Pointer(n))
	C.ffi_del(n)
}

// ffiInstanceAlive: 本进程内是否有组网实例在跑（改连接码时判断是否需要先停旧实例）
func ffiInstanceAlive() bool {
	if err := loadFfi(); err != nil {
		return false
	}
	return len(collectFfiInfos()) > 0
}

// ffiVirtualIP: 从进程内实例信息里取本机虚拟 IP（纯 FFI 模式没有外部 cli 可查）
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
