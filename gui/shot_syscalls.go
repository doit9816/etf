//go:build windows

// 截屏贴图模块所需的补充 Win32 绑定（lxn/win 未覆盖的部分）
// 常量加 hf 前缀避免与 win 包冲突
package main

import (
	"syscall"
	"unsafe"

	"github.com/lxn/win"
)

const (
	hfWS_EX_TOPMOST    = 0x00000008
	hfWS_EX_TOOLWINDOW = 0x00000080
	hfWS_EX_LAYERED    = 0x00080000
	hfWS_EX_COMPOSITED = 0x02000000 // DWM 双缓冲合成：自绘窗口多步 GDI 绘制一次呈现，消除闪烁
	hfWS_POPUP         = 0x80000000

	hfMOD_ALT     = 0x1
	hfMOD_CONTROL = 0x2
	hfMOD_SHIFT   = 0x4
	hfMOD_WIN     = 0x8

	hfWH_KEYBOARD_LL = 13
	hfWH_MOUSE_LL    = 14
	hfHC_ACTION      = 0
	hfULW_ALPHA      = 2
	hfCF_DIBV5       = 17
	hfMF_STRING      = 0

	hfDT_SINGLELINE = 0x20
	hfDT_NOCLIP     = 0x100
	hfDT_NOPREFIX   = 0x800
	hfDT_CALCRECT   = 0x400 // 只计算文字矩形，不绘制（用于量宽度画底色）

	hfIDC_CROSS = 32515
	hfIDC_ARROW = 32512
	hfIDC_HAND  = 32649 // IDC_HAND：按钮悬停
	hfIDC_SIZE  = 32642 // IDC_SIZENWSE：拖动留白区

	hfWM_APP_TRIGGER       = win.WM_APP + 1 // wparam=动作id：执行截屏/贴图动作
	hfWM_APP_APPLY_HOT     = win.WM_APP + 2 // lparam=*hotApplyReq：注册/注销热键
	hfWM_APP_QUIT          = win.WM_APP + 3 // 退出热键线程
	hfWM_APP_TRIGGER_PIN   = win.WM_APP + 4 // wparam=请求序号：贴指定截图
	hfWM_APP_TRIGGER_CLEAR = win.WM_APP + 5 // 清空截图记录
	hfWM_APP_HEARTBEAT     = win.WM_APP + 6 // 心跳：主线程 watchdog 探测热键线程存活
)

// enableDPIAware: 声明进程 DPI 感知。截屏模块直接抓物理屏幕像素，
// 若进程 DPI unaware，选区坐标/虚拟屏尺寸是逻辑值（被系统缩放过），
// 与物理像素位图错位——表现为截图内容偏移、边缘发黑。必须早于任何
// 窗口/GDI 调用调用（main 最开头）。
func enableDPIAware() {
	shcore := syscall.NewLazyDLL("shcore.dll")
	if p := shcore.NewProc("SetProcessDpiAwareness"); p.Find() == nil {
		// PROCESS_PER_MONITOR_DPI_AWARE = 2
		if hr, _, _ := p.Call(uintptr(2)); hr == 0 {
			return
		}
	}
	// 老系统退回 user32
	user32 := syscall.NewLazyDLL("user32.dll")
	user32.NewProc("SetProcessDPIAware").Call()
}

var (
	libUser32                 = syscall.NewLazyDLL("user32.dll")
	libGdi32Hf                = syscall.NewLazyDLL("gdi32.dll")
	libKernel32Hf             = syscall.NewLazyDLL("kernel32.dll")
	hfProcRegisterHotKey      = libUser32.NewProc("RegisterHotKey")
	hfProcUnregisterHotKey    = libUser32.NewProc("UnregisterHotKey")
	hfProcUpdateLayeredWindow = libUser32.NewProc("UpdateLayeredWindow")
	hfProcAppendMenuW         = libUser32.NewProc("AppendMenuW")
	hfProcSetWindowsHookExW   = libUser32.NewProc("SetWindowsHookExW")
	hfProcCallNextHookEx      = libUser32.NewProc("CallNextHookEx")
	hfProcUnhookWindowsHookEx = libUser32.NewProc("UnhookWindowsHookEx")
	hfProcRegClipboardFormat  = libUser32.NewProc("RegisterClipboardFormatW")
	hfProcGetAsyncKeyState    = libUser32.NewProc("GetAsyncKeyState")
	hfProcCreatePen           = libGdi32Hf.NewProc("CreatePen")
	hfProcFrameRect           = libGdi32Hf.NewProc("FrameRect")
	hfProcGlobalSize          = libKernel32Hf.NewProc("GlobalSize")
)

const hfWM_MOUSEWHEEL = 0x020A

// hfMSLLHOOKSTRUCT: 低级鼠标钩子事件结构（与 C 布局一致）
type hfMSLLHOOKSTRUCT struct {
	Pt          win.POINT
	MouseData   uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

// hfKBDLLHOOKSTRUCT: 低级键盘钩子事件结构（与 C 布局一致）
type hfKBDLLHOOKSTRUCT struct {
	VkCode      uint32
	ScanCode    uint32
	Flags       uint32
	Time        uint32
	DwExtraInfo uintptr
}

func hfRegisterHotKey(hwnd win.HWND, id int32, mod, vk uint32) bool {
	r, _, _ := hfProcRegisterHotKey.Call(uintptr(hwnd), uintptr(id), uintptr(mod), uintptr(vk))
	return r != 0
}

func hfUnregisterHotKey(hwnd win.HWND, id int32) bool {
	r, _, _ := hfProcUnregisterHotKey.Call(uintptr(hwnd), uintptr(id))
	return r != 0
}

func hfUpdateLayeredWindow(hwnd win.HWND, hdcDst win.HDC, pptDst *win.POINT, psize *win.SIZE,
	hdcSrc win.HDC, pptSrc *win.POINT, crKey win.COLORREF, pblend *win.BLENDFUNCTION, dwFlags uint32) bool {
	r, _, _ := hfProcUpdateLayeredWindow.Call(
		uintptr(hwnd), uintptr(hdcDst), uintptr(unsafe.Pointer(pptDst)), uintptr(unsafe.Pointer(psize)),
		uintptr(hdcSrc), uintptr(unsafe.Pointer(pptSrc)), uintptr(crKey),
		uintptr(unsafe.Pointer(pblend)), uintptr(dwFlags))
	return r != 0
}

func hfAppendMenuW(hMenu win.HMENU, flags uint32, id uintptr, text *uint16) bool {
	r, _, _ := hfProcAppendMenuW.Call(uintptr(hMenu), uintptr(flags), id, uintptr(unsafe.Pointer(text)))
	return r != 0
}

func hfSetWindowsHookExW(idHook int32, lpfn uintptr, hMod uintptr, tid uint32) uintptr {
	r, _, _ := hfProcSetWindowsHookExW.Call(uintptr(idHook), lpfn, hMod, uintptr(tid))
	return r
}

func hfCallNextHookEx(hhk uintptr, nCode int32, wp, lp uintptr) uintptr {
	r, _, _ := hfProcCallNextHookEx.Call(uintptr(hhk), uintptr(nCode), wp, lp)
	return r
}

func hfUnhookWindowsHookEx(hhk uintptr) bool {
	r, _, _ := hfProcUnhookWindowsHookEx.Call(uintptr(hhk))
	return r != 0
}

func hfRegisterClipboardFormat(name *uint16) uint32 {
	r, _, _ := hfProcRegClipboardFormat.Call(uintptr(unsafe.Pointer(name)))
	return uint32(r)
}

func hfGetAsyncKeyState(vk int32) int16 {
	r, _, _ := hfProcGetAsyncKeyState.Call(uintptr(vk))
	return int16(r)
}

func hfGlobalSize(h win.HGLOBAL) uintptr {
	r, _, _ := hfProcGlobalSize.Call(uintptr(h))
	return r
}

func hfCreatePen(style, width uint32, color win.COLORREF) win.HPEN {
	r, _, _ := hfProcCreatePen.Call(uintptr(style), uintptr(width), uintptr(color))
	return win.HPEN(r)
}

func hfFrameRect(hdc win.HDC, rect *win.RECT, brush win.HBRUSH) int32 {
	r, _, _ := hfProcFrameRect.Call(uintptr(hdc), uintptr(unsafe.Pointer(rect)), uintptr(brush))
	return int32(r)
}
