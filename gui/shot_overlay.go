//go:build windows

// 截图 overlay：全屏抓屏 → 顶置窗口显示暗化背景 → 拖拽画选区
// 鼠标松手=完成；双击=全屏；Esc/右键=取消；Enter=确认
package main

import (
	"syscall"
	"unsafe"

	"github.com/lxn/win"
)

type overlayState struct {
	hwnd   win.HWND
	vx, vy int32 // 虚拟屏左上（窗口原点）
	vw, vh int32
	memDC  win.HDC
	memBmp win.HBITMAP
	oldBmp win.HGDIOBJ

	dragging bool
	sx, sy   int32 // 起点（屏幕坐标）
	cx, cy   int32 // 当前点（屏幕坐标）
	hasSel   bool

	ok       bool
	finished bool
	res      *shotSel
}

var overlayWndProcPtr uintptr

// runOverlay: 抓屏、显示选区窗口并进入模态循环，返回截图结果（热键线程内调用）
func (m *shotMgr) runOverlay() (*shotSel, bool) {
	hInst := win.GetModuleHandle(nil)
	if overlayWndProcPtr == 0 {
		overlayWndProcPtr = syscall.NewCallback(overlayWndProc)
	}
	cn, _ := syscall.UTF16PtrFromString("etf-shot-overlay")
	var wc win.WNDCLASSEX
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	wc.Style = win.CS_DBLCLKS
	wc.LpfnWndProc = overlayWndProcPtr
	wc.HInstance = hInst
	wc.HCursor = win.LoadCursor(0, win.MAKEINTRESOURCE(hfIDC_CROSS))
	wc.LpszClassName = cn
	win.RegisterClassEx(&wc)

	vx := win.GetSystemMetrics(win.SM_XVIRTUALSCREEN)
	vy := win.GetSystemMetrics(win.SM_YVIRTUALSCREEN)
	vw := win.GetSystemMetrics(win.SM_CXVIRTUALSCREEN)
	vh := win.GetSystemMetrics(win.SM_CYVIRTUALSCREEN)
	if vw <= 0 || vh <= 0 {
		return nil, false
	}

	o := &overlayState{vx: vx, vy: vy, vw: vw, vh: vh}
	m.ov = o
	defer func() { m.ov = nil }()

	// 抓全屏（窗口显示前）
	screenDC := win.GetDC(0)
	o.memDC = win.CreateCompatibleDC(screenDC)
	o.memBmp = win.CreateCompatibleBitmap(screenDC, vw, vh)
	o.oldBmp = win.SelectObject(o.memDC, win.HGDIOBJ(o.memBmp))
	win.BitBlt(o.memDC, 0, 0, vw, vh, screenDC, vx, vy, win.SRCCOPY|win.CAPTUREBLT)
	win.ReleaseDC(0, screenDC)

	cls, _ := syscall.UTF16PtrFromString("etf-shot-overlay")
	hwnd := win.CreateWindowEx(hfWS_EX_TOPMOST|hfWS_EX_TOOLWINDOW, cls, cls,
		hfWS_POPUP, vx, vy, vw, vh, 0, 0, hInst, nil)
	if hwnd == 0 {
		o.cleanupDC()
		return nil, false
	}
	o.hwnd = hwnd
	win.SetWindowPos(hwnd, win.HWND_TOPMOST, vx, vy, vw, vh, win.SWP_SHOWWINDOW)
	win.SetForegroundWindow(hwnd)
	win.SetFocus(hwnd)
	win.InvalidateRect(hwnd, nil, false)

	// 模态消息循环（不过滤窗口：overlay 打开期间热键线程的心跳等
	// 消息也要继续处理，否则 watchdog 会误报消息循环无响应）
	var msg win.MSG
	for {
		r := win.GetMessage(&msg, 0, 0, 0)
		if r <= 0 || o.finished {
			break
		}
		win.TranslateMessage(&msg)
		win.DispatchMessage(&msg)
	}
	if o.res != nil {
		return o.res, o.ok
	}
	return nil, false
}

func (o *overlayState) cleanupDC() {
	if o.memDC != 0 {
		win.SelectObject(o.memDC, o.oldBmp)
		win.DeleteObject(win.HGDIOBJ(o.memBmp))
		win.DeleteDC(o.memDC)
		o.memDC, o.memBmp = 0, 0
	}
}

func (o *overlayState) cancel() {
	o.ok = false
	o.finished = true
	if o.hwnd != 0 {
		win.DestroyWindow(o.hwnd)
	}
	o.cleanupDC()
}

// finish: 完成截图——从抓屏位图裁出选区
func (o *overlayState) finish() {
	defer func() {
		o.finished = true
		if o.hwnd != 0 {
			win.DestroyWindow(o.hwnd)
		}
		o.cleanupDC()
	}()
	if !o.hasSel {
		o.ok = false
		return
	}
	l, t, r, b := o.selRect()
	rw, rh := r-l, b-t
	if rw < 2 || rh < 2 {
		o.ok = false
		return
	}
	cDC := win.CreateCompatibleDC(o.memDC)
	var bi win.BITMAPINFOHEADER
	bi.BiSize = uint32(unsafe.Sizeof(bi))
	bi.BiWidth = int32(rw)
	bi.BiHeight = int32(-rh)
	bi.BiPlanes = 1
	bi.BiBitCount = 32
	bi.BiCompression = win.BI_RGB
	var info win.BITMAPINFO
	info.BmiHeader = bi
	buf := make([]byte, rw*rh*4)
	cbmp := win.CreateCompatibleBitmap(o.memDC, int32(rw), int32(rh))
	old := win.SelectObject(cDC, win.HGDIOBJ(cbmp))
	// 选区是屏幕绝对坐标，memDC 从虚拟屏原点(vx,vy)抓的，必须换算成相对坐标
	win.BitBlt(cDC, 0, 0, int32(rw), int32(rh), o.memDC, l-o.vx, t-o.vy, win.SRCCOPY)
	win.GetDIBits(cDC, cbmp, 0, uint32(rh), &buf[0], &info, win.DIB_RGB_COLORS)
	win.SelectObject(cDC, old)
	win.DeleteObject(win.HGDIOBJ(cbmp))
	win.DeleteDC(cDC)
	o.res = &shotSel{bgra: buf, w: int(rw), h: int(rh), sx: l, sy: t, hasPos: true}
	o.ok = true
}

// selRect: 归一化选区（屏幕坐标）
func (o *overlayState) selRect() (l, t, r, b int32) {
	l, r = o.sx, o.cx
	if l > r {
		l, r = r, l
	}
	t, b = o.sy, o.cy
	if t > b {
		t, b = b, t
	}
	return l, t, r, b
}

func overlayPt(lp uintptr) (int32, int32) {
	x := int32(int16(uint16(uint(lp) & 0xffff)))
	y := int32(int16(uint16((uint(lp) >> 16) & 0xffff)))
	return x, y
}

func overlayWndProc(hwnd, msg, wp, lp uintptr) (ret uintptr) {
	defer shotRecover("overlayWndProc")
	m := gShot
	if m == nil || m.ov == nil {
		return win.DefWindowProc(win.HWND(hwnd), uint32(msg), wp, lp)
	}
	o := m.ov
	mid := uint32(msg)
	switch mid {
	case win.WM_PAINT:
		o.paint(win.HWND(hwnd))
		return 0
	case win.WM_ERASEBKGND:
		return 1
	case win.WM_LBUTTONDOWN:
		x, y := overlayPt(lp)
		o.dragging = true
		o.hasSel = true
		o.sx, o.sy = x+o.vx, y+o.vy
		o.cx, o.cy = o.sx, o.sy
		win.SetCapture(o.hwnd)
		win.InvalidateRect(o.hwnd, nil, false)
		return 0
	case win.WM_MOUSEMOVE:
		if o.dragging {
			x, y := overlayPt(lp)
			o.cx, o.cy = x+o.vx, y+o.vy
			win.InvalidateRect(o.hwnd, nil, false)
		}
		return 0
	case win.WM_LBUTTONUP:
		if o.dragging {
			x, y := overlayPt(lp)
			o.cx, o.cy = x+o.vx, y+o.vy
			o.dragging = false
			win.ReleaseCapture()
			win.InvalidateRect(o.hwnd, nil, false)
			l, t, r, b := o.selRect()
			if r-l >= 2 && b-t >= 2 {
				o.finish()
			}
		}
		return 0
	case win.WM_LBUTTONDBLCLK: // 双击=全屏
		o.hasSel = true
		o.sx, o.sy = o.vx, o.vy
		o.cx, o.cy = o.vx+o.vw-1, o.vy+o.vh-1
		o.finish()
		return 0
	case win.WM_RBUTTONDOWN: // 右键=取消
		o.cancel()
		return 0
	case win.WM_KEYDOWN:
		switch wp {
		case win.VK_ESCAPE:
			o.cancel()
			return 0
		case win.VK_RETURN:
			o.finish()
			return 0
		}
	case win.WM_SETCURSOR:
		win.SetCursor(win.LoadCursor(0, win.MAKEINTRESOURCE(hfIDC_CROSS)))
		return 1
	case win.WM_DESTROY:
		o.finished = true
		o.cleanupDC()
		return 0
	}
	return win.DefWindowProc(win.HWND(hwnd), mid, wp, lp)
}

// paint: 原图 → 暗化 → 选区恢复亮度 → 边框 + 尺寸提示
func (o *overlayState) paint(hwnd win.HWND) {
	var ps win.PAINTSTRUCT
	hdc := win.BeginPaint(hwnd, &ps)
	defer win.EndPaint(hwnd, &ps)

	win.BitBlt(hdc, 0, 0, o.vw, o.vh, o.memDC, 0, 0, win.SRCCOPY)

	// 整屏暗化（1x1 黑色源拉伸）
	dimDC := win.CreateCompatibleDC(hdc)
	var bi win.BITMAPINFOHEADER
	bi.BiSize = uint32(unsafe.Sizeof(bi))
	bi.BiWidth = 1
	bi.BiHeight = 1
	bi.BiPlanes = 1
	bi.BiBitCount = 32
	bi.BiCompression = win.BI_RGB
	var info win.BITMAPINFO
	info.BmiHeader = bi
	var bits unsafe.Pointer
	dbmp := win.CreateDIBSection(dimDC, &info.BmiHeader, win.DIB_RGB_COLORS, &bits, 0, 0)
	if bits != nil {
		p := (*[4]byte)(bits)
		p[0], p[1], p[2], p[3] = 0, 0, 0, 255
	}
	oldBmp := win.SelectObject(dimDC, win.HGDIOBJ(dbmp))
	bl := win.BLENDFUNCTION{BlendOp: 0 /*AC_SRC_OVER*/, SourceConstantAlpha: 110}
	win.AlphaBlend(hdc, 0, 0, o.vw, o.vh, dimDC, 0, 0, 1, 1, bl)
	win.SelectObject(dimDC, oldBmp)
	win.DeleteObject(win.HGDIOBJ(dbmp))
	win.DeleteDC(dimDC)

	if o.hasSel {
		l, t, r, b := o.selRect()
		l -= o.vx
		t -= o.vy
		r -= o.vx
		b -= o.vy
		if r > l && b > t {
			// 选区恢复亮度
			win.BitBlt(hdc, l, t, r-l, b-t, o.memDC, l, t, win.SRCCOPY)
			// 边框
			pen := hfCreatePen(0 /*PS_SOLID*/, 2, win.RGB(255, 96, 96))
			oldPen := win.SelectObject(hdc, win.HGDIOBJ(pen))
			oldBrush := win.SelectObject(hdc, win.GetStockObject(win.NULL_BRUSH))
			win.MoveToEx(hdc, int(l)+1, int(t)+1, nil)
			win.LineTo(hdc, int32(r)-1, int32(t)+1)
			win.LineTo(hdc, int32(r)-1, int32(b)-1)
			win.LineTo(hdc, int32(l)+1, int32(b)-1)
			win.LineTo(hdc, int32(l)+1, int32(t)+1)
			win.SelectObject(hdc, oldPen)
			win.SelectObject(hdc, oldBrush)
			win.DeleteObject(win.HGDIOBJ(pen))
			// 尺寸提示
			label := utf16Str(itoa(int(r-l)) + " × " + itoa(int(b-t)))
			var rc win.RECT
			rc.Left = l + 6
			rc.Top = t + 6
			rc.Right = l + 200
			rc.Bottom = t + 26
			if t < 30 { // 贴顶时提示放到选区内侧
				rc.Top = t + 8
				rc.Bottom = rc.Top + 20
			}
			win.SetTextColor(hdc, win.RGB(255, 255, 255))
			win.SetBkMode(hdc, win.TRANSPARENT)
			win.SelectObject(hdc, win.GetStockObject(win.DEFAULT_GUI_FONT))
			win.DrawTextEx(hdc, label, -1, &rc, hfDT_NOCLIP|hfDT_SINGLELINE|hfDT_NOPREFIX, nil)
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
