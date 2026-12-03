//go:build windows

// 多显示器抓屏：逐显示器 CreateDC 抓取，避开 GetDC(0) 对负坐标副屏抓成全黑。
// 双屏布局里副屏常位于主屏左侧/上方，虚拟屏原点 vx/vy 为负（如 -1920），
// 此时 BitBlt(GetDC(0), src=(vx,vy)) 的负源坐标在多数驱动上返回纯黑。
// 改为对每个显示器用其设备名 CreateDC（本地坐标从 0,0 起），抓到后按该屏
// 在虚拟屏中的偏移拼进整图，彻底绕开负坐标。
package main

import (
	"syscall"
	"unsafe"

	"github.com/lxn/win"
)

const hfCCHDEVICENAME = 32

// hfMonitorInfoEx: MONITORINFOEXW
type hfMonitorInfoEx struct {
	CbSize    uint32
	RcMonitor win.RECT
	RcWork    win.RECT
	DwFlags   uint32
	SzDevice  [hfCCHDEVICENAME]uint16
}

type hfMonCaptureCtx struct {
	memDC  win.HDC
	vx, vy int32
	count  int
}

var (
	libUser32Mon              = syscall.NewLazyDLL("user32.dll")
	libGdi32Mon               = syscall.NewLazyDLL("gdi32.dll")
	hfProcEnumDisplayMonitors = libUser32Mon.NewProc("EnumDisplayMonitors")
	hfProcGetMonitorInfoW     = libUser32Mon.NewProc("GetMonitorInfoW")
	hfProcCreateDCW           = libGdi32Mon.NewProc("CreateDCW")
	hfProcDeleteDC            = libGdi32Mon.NewProc("DeleteDC")

	hfDisplayDriver, _   = syscall.UTF16PtrFromString("DISPLAY")
	hfMonitorEnumProcPtr uintptr
)

// hfCreateDisplayDC: CreateDCW(L"DISPLAY", device, NULL, NULL)
func hfCreateDisplayDC(device *uint16) win.HDC {
	r, _, _ := hfProcCreateDCW.Call(
		uintptr(unsafe.Pointer(hfDisplayDriver)),
		uintptr(unsafe.Pointer(device)),
		0, 0)
	return win.HDC(r)
}

func hfDeleteDisplayDC(dc win.HDC) {
	if dc != 0 {
		hfProcDeleteDC.Call(uintptr(dc))
	}
}

func hfGetDisplayMonitorInfo(h uintptr, mi *hfMonitorInfoEx) bool {
	r, _, _ := hfProcGetMonitorInfoW.Call(h, uintptr(unsafe.Pointer(mi)))
	return r != 0
}

// hfMonitorEnumProc: EnumDisplayMonitors 回调，抓单个显示器到拼接大图。
func hfMonitorEnumProc(hMonitor, hdcMonitor, lprcMonitor, dwData uintptr) uintptr {
	ctx := (*hfMonCaptureCtx)(unsafe.Pointer(dwData))
	var mi hfMonitorInfoEx
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	if !hfGetDisplayMonitorInfo(hMonitor, &mi) {
		return 1 // TRUE：继续枚举
	}
	w := mi.RcMonitor.Right - mi.RcMonitor.Left
	h := mi.RcMonitor.Bottom - mi.RcMonitor.Top
	if w <= 0 || h <= 0 {
		return 1
	}
	dc := hfCreateDisplayDC(&mi.SzDevice[0])
	if dc == 0 {
		return 1
	}
	// RcMonitor 是虚拟屏绝对坐标；memDC 原点在虚拟屏左上 (vx,vy)
	dx := mi.RcMonitor.Left - ctx.vx
	dy := mi.RcMonitor.Top - ctx.vy
	win.BitBlt(ctx.memDC, dx, dy, w, h, dc, 0, 0, win.SRCCOPY)
	hfDeleteDisplayDC(dc)
	ctx.count++
	return 1
}

// grabVirtualScreen: 抓整个虚拟屏到 memDC（已选好 vw×vh 位图）。
// 先整屏抓底图（单屏/正坐标区），再逐显示器覆盖，修正副屏发黑。
func grabVirtualScreen(memDC win.HDC, vx, vy, vw, vh int32) {
	screenDC := win.GetDC(0)
	win.BitBlt(memDC, 0, 0, vw, vh, screenDC, vx, vy, win.SRCCOPY)
	win.ReleaseDC(0, screenDC)

	if hfMonitorEnumProcPtr == 0 {
		hfMonitorEnumProcPtr = syscall.NewCallback(hfMonitorEnumProc)
	}
	ctx := &hfMonCaptureCtx{memDC: memDC, vx: vx, vy: vy}
	hfProcEnumDisplayMonitors.Call(0, 0, hfMonitorEnumProcPtr, uintptr(unsafe.Pointer(ctx)))
}
