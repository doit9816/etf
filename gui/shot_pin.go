//go:build windows

// 贴图窗口：置顶无边框分层窗口显示截图（UpdateLayeredWindow 带透明通道）
// 左键拖动 / 滚轮缩放 / 右键菜单（关闭、复制图片、隐藏全部）/ 双击关闭
package main

import (
	"syscall"
	"unsafe"

	"github.com/lxn/win"
)

type pinWindow struct {
	hwnd win.HWND
	m    *shotMgr

	bgra  []byte // 原始预乘 BGRA
	w, h  int
	scale float64

	x, y       int32 // 当前位置
	curW, curH int32 // 当前显示尺寸

	dragging     bool
	dragX, dragY int32 // 拖动起点（客户区坐标）
}

var pinWndProcPtr uintptr

// createPin: 创建贴图窗口（热键线程内调用），位置放在光标附近
func (m *shotMgr) createPin(bgra []byte, w, h int) {
	hInst := win.GetModuleHandle(nil)
	if pinWndProcPtr == 0 {
		pinWndProcPtr = syscall.NewCallback(pinWndProcEntry)
	}
	cn, _ := syscall.UTF16PtrFromString("etf-pin")
	var wc win.WNDCLASSEX
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	wc.Style = win.CS_DBLCLKS
	wc.LpfnWndProc = pinWndProcPtr
	wc.HInstance = hInst
	wc.HCursor = win.LoadCursor(0, win.MAKEINTRESOURCE(hfIDC_ARROW))
	wc.LpszClassName = cn
	win.RegisterClassEx(&wc)

	var pt win.POINT
	win.GetCursorPos(&pt)
	x, y := pt.X-32, pt.Y-32

	cls, _ := syscall.UTF16PtrFromString("etf-pin")
	hwnd := win.CreateWindowEx(hfWS_EX_LAYERED|hfWS_EX_TOOLWINDOW|hfWS_EX_TOPMOST, cls, cls,
		hfWS_POPUP, x, y, int32(w), int32(h), 0, 0, hInst, nil)
	if hwnd == 0 {
		m.g.logf("[贴图] 创建贴图窗口失败 errno=%d", syscall.GetLastError())
		return
	}
	m.g.logf("[贴图] pin hwnd=%#x class=etf-pin", hwnd)
	p := &pinWindow{hwnd: hwnd, m: m, bgra: bgra, w: w, h: h, scale: 1, x: x, y: y}
	m.pins[hwnd] = p
	m.pinsHidden = false
	mouseHookEnsure() // 滚轮缩放需要低级鼠标钩子，有贴图才装
	p.redraw(true)
	// ULW 只更新内容不显示窗口，须显式显示（不抢焦点）
	win.SetWindowPos(hwnd, win.HWND_TOPMOST, 0, 0, 0, 0,
		win.SWP_NOMOVE|win.SWP_NOSIZE|win.SWP_SHOWWINDOW|win.SWP_NOACTIVATE)
}

func (p *pinWindow) redraw(move bool) {
	nw := int(float64(p.w) * p.scale)
	nh := int(float64(p.h) * p.scale)
	if nw < 8 {
		nw = 8
	}
	if nh < 8 {
		nh = 8
	}
	nb := resampleBGRA(p.bgra, p.w, p.h, nw, nh)
	if nb == nil {
		return
	}
	hdcWnd := win.GetDC(p.hwnd)
	mdc := win.CreateCompatibleDC(hdcWnd)
	var bi win.BITMAPINFOHEADER
	bi.BiSize = uint32(unsafe.Sizeof(bi))
	bi.BiWidth = int32(nw)
	bi.BiHeight = int32(-nh)
	bi.BiPlanes = 1
	bi.BiBitCount = 32
	bi.BiCompression = win.BI_RGB
	var bits unsafe.Pointer
	hbmp := win.CreateDIBSection(mdc, &bi, win.DIB_RGB_COLORS, &bits, 0, 0)
	if bits != nil {
		copy((*[1 << 30]byte)(unsafe.Pointer(bits))[:len(nb)], nb)
	}
	old := win.SelectObject(mdc, win.HGDIOBJ(hbmp))

	pblend := win.BLENDFUNCTION{
		BlendOp:             0, // AC_SRC_OVER
		SourceConstantAlpha: 255,
		AlphaFormat:         win.AC_SRC_ALPHA,
	}
	ptSrc := win.POINT{X: 0, Y: 0}
	size := win.SIZE{CX: int32(nw), CY: int32(nh)}
	var ptDst *win.POINT
	if move {
		ptDst = &win.POINT{X: p.x, Y: p.y}
	}
	hfUpdateLayeredWindow(p.hwnd, hdcWnd, ptDst, &size, mdc, &ptSrc, 0, &pblend, hfULW_ALPHA)

	win.SelectObject(mdc, old)
	win.DeleteObject(win.HGDIOBJ(hbmp))
	win.DeleteDC(mdc)
	win.ReleaseDC(p.hwnd, hdcWnd)
	p.curW, p.curH = int32(nw), int32(nh)
}

func pinWndProcEntry(hwnd, msg, wp, lp uintptr) uintptr {
	m := gShot
	if m == nil {
		return win.DefWindowProc(win.HWND(hwnd), uint32(msg), wp, lp)
	}
	p := m.pins[win.HWND(hwnd)]
	if p == nil {
		return win.DefWindowProc(win.HWND(hwnd), uint32(msg), wp, lp)
	}
	if r, handled := p.wndProc(uint32(msg), wp, lp); handled {
		return r
	}
	return win.DefWindowProc(win.HWND(hwnd), uint32(msg), wp, lp)
}

func (p *pinWindow) wndProc(mid uint32, wp, lp uintptr) (uintptr, bool) {
	switch mid {
	case win.WM_LBUTTONDOWN: // 自行处理拖动（HTCAPTION 会把双击等变成非客户区消息）
		x, y := pinPt(lp)
		p.dragging = true
		p.dragX, p.dragY = x, y
		win.SetCapture(p.hwnd)
		return 0, true
	case win.WM_MOUSEMOVE:
		if p.dragging {
			x, y := pinPt(lp)
			p.x += x - p.dragX
			p.y += y - p.dragY
			p.dragX, p.dragY = x, y
			win.SetWindowPos(p.hwnd, 0, p.x, p.y, 0, 0,
				win.SWP_NOSIZE|win.SWP_NOZORDER|win.SWP_NOACTIVATE)
		}
		return 0, true
	case win.WM_LBUTTONUP:
		if p.dragging {
			p.dragging = false
			win.ReleaseCapture()
		}
		return 0, true
	case win.WM_MOUSEWHEEL:
		delta := int32(int16(uint16(uint(wp) >> 16)))
		if delta > 0 {
			p.scale *= 1.1
		} else {
			p.scale /= 1.1
		}
		if p.scale > 4 {
			p.scale = 4
		}
		if p.scale < 0.15 {
			p.scale = 0.15
		}
		p.redraw(false)
		return 0, true
	case win.WM_RBUTTONUP:
		p.popupMenu()
		return 0, true
	case win.WM_LBUTTONDBLCLK:
		p.destroy()
		return 0, true
	case win.WM_COMMAND:
		switch wp & 0xffff {
		case 1:
			p.destroy()
		case 2:
			setClipboardDIB(p.hwnd, p.bgra, p.w, p.h)
		case 3:
			p.m.togglePins()
		}
		return 0, true
	case win.WM_DESTROY:
		delete(p.m.pins, p.hwnd)
		if len(p.m.pins) == 0 {
			mouseHookRemove() // 没有贴图了，卸掉钩子，避免拖累热键线程
		}
		return 0, true
	}
	return 0, false
}

// pinPt: lParam 里的客户区坐标（相对窗口）
func pinPt(lp uintptr) (int32, int32) {
	x := int32(int16(uint16(uint(lp) & 0xffff)))
	y := int32(int16(uint16((uint(lp) >> 16) & 0xffff)))
	return x, y
}

func (p *pinWindow) popupMenu() {
	h := win.CreatePopupMenu()
	if h == 0 {
		return
	}
	hfAppendMenuW(h, hfMF_STRING, 1, utf16Str("关闭"))
	hfAppendMenuW(h, hfMF_STRING, 2, utf16Str("复制图片"))
	hfAppendMenuW(h, hfMF_STRING, 3, utf16Str("隐藏所有贴图"))
	var pt win.POINT
	win.GetCursorPos(&pt)
	cmd := win.TrackPopupMenu(h, win.TPM_RETURNCMD|win.TPM_RIGHTBUTTON, pt.X, pt.Y, 0, p.hwnd, nil)
	win.DestroyMenu(h)
	switch cmd {
	case 1:
		p.destroy()
	case 2:
		setClipboardDIB(p.hwnd, p.bgra, p.w, p.h)
	case 3:
		p.m.togglePins()
	}
}

func (p *pinWindow) destroy() {
	if p.hwnd != 0 {
		win.DestroyWindow(p.hwnd)
		p.hwnd = 0
	}
}
