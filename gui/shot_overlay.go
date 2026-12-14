//go:build windows

// 截图 overlay：全屏抓屏 → 顶置窗口显示暗化背景 → 拖拽画选区
// 鼠标松手=完成；双击=全屏；Esc/右键=取消；Enter=确认
package main

import (
	"syscall"
	"time"
	"unsafe"

	"github.com/lxn/win"
)

type overlayState struct {
	hwnd   win.HWND
	vx, vy int32 // 虚拟屏左上（窗口原点）
	vw, vh int32
	memDC  win.HDC // 原始抓屏
	memBmp win.HBITMAP
	oldBmp win.HGDIOBJ

	// 预渲染的暗化背景（原图+暗化合成一次）。拖动时直接 BitBlt 这张，
	// 不再每帧新建 DIB + 全屏 AlphaBlend（那是拖动闪烁的主因）。
	dimDC  win.HDC
	dimBmp win.HBITMAP
	oldDim win.HGDIOBJ

	// 后台缓冲：每帧先在它上面合成（暗化背景 + 选区亮度 + 边框 + 尺寸提示），
	// 再用一次 BitBlt 贴到窗口。窗口 DC 上不再做多步 GDI 绘制，
	// 也就不会把中间态暴露给 DWM——这是拖动时"一闪一闪"的根因。
	backDC  win.HDC
	backBmp win.HBITMAP
	oldBack win.HGDIOBJ

	dragging bool
	sx, sy   int32 // 起点（屏幕坐标）
	cx, cy   int32 // 当前点（屏幕坐标）
	hasSel   bool
	// 上一次绘制的选区（屏幕坐标），拖动时只失效旧+新选区包围盒，避免全屏重绘闪烁
	psx, psy, pcx, pcy int32
	hadPaint           bool

	ok       bool
	finished bool
	res      *shotSel
}

var overlayWndProcPtr uintptr

var (
	libDwmapiOverlay = syscall.NewLazyDLL("dwmapi.dll")
	procDwmFlush     = libDwmapiOverlay.NewProc("DwmFlush")
)

// dwmFlush: 等待 DWM 完成当前帧合成。热键触发瞬间抓屏，若 DWM 尚未合成
// 完（硬件加速窗口/动画/刚切换窗口），GetDC(0) 可能返回黑帧或旧帧。
// 抓屏前 flush 一次可显著降低偶发全黑。
func dwmFlush() {
	if procDwmFlush.Find() == nil {
		procDwmFlush.Call()
	}
}

// grabScreenStable: 抓屏 + 黑帧检测重试。若这次抓到的几乎是纯黑（DWM 黑帧），
// 稍等后 flush 再抓，最多重试 2 次，避免偶发全黑图进入标注编辑器。
// 只对"几乎全黑"兜底，正常深色背景（有内容）不会被误判。
func grabScreenStable(memDC win.HDC, vx, vy, vw, vh int32) {
	for i := 0; i < 3; i++ {
		if i > 0 {
			dwmFlush()
			time.Sleep(60 * time.Millisecond)
		}
		grabVirtualScreen(memDC, vx, vy, vw, vh)
		if !isNearlyBlack(memDC, vw, vh) {
			return
		}
	}
}

// isNearlyBlack: 网格抽样位图，非黑像素占比低于 0.5% 视为黑帧。
func isNearlyBlack(dc win.HDC, w, h int32) bool {
	if w <= 0 || h <= 0 {
		return false
	}
	const stepX, stepY = 32, 32
	nonBlack, total := 0, 0
	for y := int32(0); y < h; y += stepY {
		for x := int32(0); x < w; x += stepX {
			c := win.GetPixel(dc, x, y)
			total++
			if c&0xFFFFFF != 0 { // 任意 RGB 通道非 0
				nonBlack++
			}
		}
	}
	if total == 0 {
		return false
	}
	return float64(nonBlack)/float64(total) < 0.005
}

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

	// 抓全屏（窗口显示前）。
	// 不用 CAPTUREBLT（分层窗口在远程桌面/硬件加速场景会抓黑）；纯 SRCCOPY。
	// 双屏关键：副屏在左侧/上方时 vx/vy 为负，GetDC(0)+负坐标 BitBlt 会抓黑。
	// 改走 grabVirtualScreen：整屏抓底图 + 逐显示器 CreateDC 覆盖修正。
	screenDC := win.GetDC(0)
	o.memDC = win.CreateCompatibleDC(screenDC)
	o.memBmp = win.CreateCompatibleBitmap(screenDC, vw, vh)
	o.oldBmp = win.SelectObject(o.memDC, win.HGDIOBJ(o.memBmp))
	// 稳定抓屏：先 flush DWM，抓后黑帧检测+重试，避免偶发全黑
	dwmFlush()
	grabScreenStable(o.memDC, vx, vy, vw, vh)

	// 预渲染暗化背景到 dimDC：原图 + 一次暗化。之后每帧只 BitBlt 它，
	// 避免 WM_PAINT 里反复 CreateDIBSection + 全屏 AlphaBlend 导致拖动闪烁。
	o.dimDC = win.CreateCompatibleDC(screenDC)
	o.dimBmp = win.CreateCompatibleBitmap(screenDC, vw, vh)
	o.oldDim = win.SelectObject(o.dimDC, win.HGDIOBJ(o.dimBmp))
	win.BitBlt(o.dimDC, 0, 0, vw, vh, o.memDC, 0, 0, win.SRCCOPY)
	overlayDim(o.dimDC, vw, vh)

	// 后台缓冲：先装好首帧（纯暗化背景），窗口一显示就有完整内容
	o.backDC = win.CreateCompatibleDC(screenDC)
	o.backBmp = win.CreateCompatibleBitmap(screenDC, vw, vh)
	o.oldBack = win.SelectObject(o.backDC, win.HGDIOBJ(o.backBmp))
	win.BitBlt(o.backDC, 0, 0, vw, vh, o.dimDC, 0, 0, win.SRCCOPY)

	win.ReleaseDC(0, screenDC)

	cls, _ := syscall.UTF16PtrFromString("etf-shot-overlay")
	// 不再用 WS_EX_COMPOSITED：它会让 DWM 每帧整窗重新合成，
	// 配合局部 InvalidateRect 在部分显卡上反而出现整屏闪动。
	// 现在自己做后台缓冲（每帧一次 BitBlt 贴图），整帧原子呈现。
	hwnd := win.CreateWindowEx(hfWS_EX_TOPMOST|hfWS_EX_TOOLWINDOW, cls, cls,
		hfWS_POPUP, vx, vy, vw, vh, 0, 0, hInst, nil)
	if hwnd == 0 {
		o.cleanupDC()
		return nil, false
	}
	o.hwnd = hwnd
	// 先显示再同步绘制第一帧：WS_EX_COMPOSITED 窗口在隐藏状态下 UpdateWindow
	// 的绘制不会进入 DWM 合成缓冲，SWP_SHOWWINDOW 瞬间会露一帧空白（偶发闪烁根因）。
	// 改为窗口可见后立即 InvalidateRect+UpdateWindow 强制画首帧，
	// DWM 合成的就是已画好的暗化背景，消除空窗帧。
	o.hadPaint = false
	win.SetWindowPos(hwnd, win.HWND_TOPMOST, vx, vy, vw, vh, win.SWP_SHOWWINDOW)
	win.InvalidateRect(hwnd, nil, false)
	win.UpdateWindow(hwnd)
	win.SetForegroundWindow(hwnd)
	win.SetFocus(hwnd)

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
	if o.backDC != 0 {
		win.SelectObject(o.backDC, o.oldBack)
		win.DeleteObject(win.HGDIOBJ(o.backBmp))
		win.DeleteDC(o.backDC)
		o.backDC, o.backBmp = 0, 0
	}
	if o.dimDC != 0 {
		win.SelectObject(o.dimDC, o.oldDim)
		win.DeleteObject(win.HGDIOBJ(o.dimBmp))
		win.DeleteDC(o.dimDC)
		o.dimDC, o.dimBmp = 0, 0
	}
	if o.memDC != 0 {
		win.SelectObject(o.memDC, o.oldBmp)
		win.DeleteObject(win.HGDIOBJ(o.memBmp))
		win.DeleteDC(o.memDC)
		o.memDC, o.memBmp = 0, 0
	}
}

// overlayDim: 用一张 1x1 半透明黑位图把 DC 整幅叠暗（仅在预渲染时调用一次）
func overlayDim(dc win.HDC, w, h int32) {
	dimDC := win.CreateCompatibleDC(dc)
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
	if dbmp == 0 {
		win.DeleteDC(dimDC)
		return
	}
	if bits != nil {
		p := (*[4]byte)(bits)
		p[0], p[1], p[2], p[3] = 0, 0, 0, 255
	}
	oldBmp := win.SelectObject(dimDC, win.HGDIOBJ(dbmp))
	bl := win.BLENDFUNCTION{BlendOp: 0 /*AC_SRC_OVER*/, SourceConstantAlpha: 110}
	win.AlphaBlend(dc, 0, 0, w, h, dimDC, 0, 0, 1, 1, bl)
	win.SelectObject(dimDC, oldBmp)
	win.DeleteObject(win.HGDIOBJ(dbmp))
	win.DeleteDC(dimDC)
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
	bi.BiHeight = int32(-rh) // top-down：与标注编辑器 bgra 布局一致
	bi.BiPlanes = 1
	bi.BiBitCount = 32
	bi.BiCompression = win.BI_RGB
	var info win.BITMAPINFO
	info.BmiHeader = bi
	// 用 CreateDIBSection 直接拿像素缓冲，绕开 GetDIBits。
	// GetDIBits 在 CreateCompatibleBitmap(DDB) 上于部分驱动/色深组合会返回 0，
	// buffer 保持全黑 → 截出来的选区全黑（本机实测复现：DDB ret=0，DIBSection 正常）。
	var bits unsafe.Pointer
	dib := win.CreateDIBSection(cDC, &info.BmiHeader, win.DIB_RGB_COLORS, &bits, 0, 0)
	if dib == 0 || bits == nil {
		win.DeleteDC(cDC)
		o.ok = false
		return
	}
	old := win.SelectObject(cDC, win.HGDIOBJ(dib))
	// 选区是屏幕绝对坐标，memDC 从虚拟屏原点(vx,vy)抓的，必须换算成相对坐标
	win.BitBlt(cDC, 0, 0, int32(rw), int32(rh), o.memDC, l-o.vx, t-o.vy, win.SRCCOPY)
	buf := make([]byte, rw*rh*4)
	copy(buf, unsafe.Slice((*byte)(bits), rw*rh*4))
	win.SelectObject(cDC, old)
	win.DeleteObject(win.HGDIOBJ(dib))
	win.DeleteDC(cDC)
	o.res = &shotSel{bgra: buf, w: int(rw), h: int(rh), sx: l, sy: t, hasPos: true}
	o.ok = true
}

// selRect: 归一化选区（屏幕坐标）
func (o *overlayState) selRect() (l, t, r, b int32) {
	return normSel(o.sx, o.sy, o.cx, o.cy)
}

func normSel(sx, sy, cx, cy int32) (l, t, r, b int32) {
	l, r = sx, cx
	if l > r {
		l, r = r, l
	}
	t, b = sy, cy
	if t > b {
		t, b = b, t
	}
	return l, t, r, b
}

// invalidateSel: 只失效「上一次绘制的选区 ∪ 当前选区」的包围盒（客户区坐标），
// 替代拖动时的全屏 InvalidateRect(nil)。暗化背景是静态的，选区外的像素无需重绘。
func (o *overlayState) invalidateSel() {
	cl, ct, cr, cb := normSel(o.sx, o.sy, o.cx, o.cy)
	l, t, r, b := cl, ct, cr, cb
	if o.hadPaint {
		pl, pt, pr, pb := normSel(o.psx, o.psy, o.pcx, o.pcy)
		if pl < l {
			l = pl
		}
		if pt < t {
			t = pt
		}
		if pr > r {
			r = pr
		}
		if pb > b {
			b = pb
		}
	}
	const pad = int32(8) // 给边框和尺寸提示留外扩
	var rc win.RECT
	rc.Left = l - o.vx - pad
	rc.Top = t - o.vy - pad
	rc.Right = r - o.vx + pad
	rc.Bottom = b - o.vy + pad
	win.InvalidateRect(o.hwnd, &rc, false)
	o.psx, o.psy, o.pcx, o.pcy = o.sx, o.sy, o.cx, o.cy
	o.hadPaint = true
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
		o.invalidateSel()
		return 0
	case win.WM_MOUSEMOVE:
		if o.dragging {
			x, y := overlayPt(lp)
			nx, ny := x+o.vx, y+o.vy
			if nx != o.cx || ny != o.cy {
				o.cx, o.cy = nx, ny
				o.invalidateSel() // 局部失效，消除全屏重绘闪烁
			}
		}
		return 0
	case win.WM_LBUTTONUP:
		if o.dragging {
			x, y := overlayPt(lp)
			o.cx, o.cy = x+o.vx, y+o.vy
			o.dragging = false
			win.ReleaseCapture()
			l, t, r, b := o.selRect()
			if r-l >= 2 && b-t >= 2 {
				o.finish()
			} else {
				o.invalidateSel() // 选区无效：擦掉已画的框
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

// paint: 整帧先在后台缓冲里合成（暗化背景 → 选区恢复亮度 → 边框 + 尺寸提示），
// 再用一次 BitBlt 贴到窗口。窗口 DC 上永远只有"一步"绘制，
// 所以拖动时不会把中间态暴露出来（闪烁根因）；同时只处理脏区，
// 避免每帧整屏 BitBlt 造成的掉帧/抖动。
func (o *overlayState) paint(hwnd win.HWND) {
	var ps win.PAINTSTRUCT
	hdc := win.BeginPaint(hwnd, &ps)
	defer win.EndPaint(hwnd, &ps)

	rc := ps.RcPaint
	w, h := rc.Right-rc.Left, rc.Bottom-rc.Top
	if w <= 0 || h <= 0 || o.backDC == 0 {
		return
	}
	bk := o.backDC

	// 1) 脏区铺暗化背景
	win.BitBlt(bk, rc.Left, rc.Top, w, h, o.dimDC, rc.Left, rc.Top, win.SRCCOPY)

	if o.hasSel {
		l, t, r, b := o.selRect()
		l -= o.vx
		t -= o.vy
		r -= o.vx
		b -= o.vy
		if r > l && b > t {
			// 2) 选区恢复亮度
			win.BitBlt(bk, l, t, r-l, b-t, o.memDC, l, t, win.SRCCOPY)
			// 3) 边框
			pen := hfCreatePen(0 /*PS_SOLID*/, 2, win.RGB(255, 96, 96))
			oldPen := win.SelectObject(bk, win.HGDIOBJ(pen))
			oldBrush := win.SelectObject(bk, win.GetStockObject(win.NULL_BRUSH))
			win.MoveToEx(bk, int(l)+1, int(t)+1, nil)
			win.LineTo(bk, int32(r)-1, int32(t)+1)
			win.LineTo(bk, int32(r)-1, int32(b)-1)
			win.LineTo(bk, int32(l)+1, int32(b)-1)
			win.LineTo(bk, int32(l)+1, int32(t)+1)
			win.SelectObject(bk, oldPen)
			win.SelectObject(bk, oldBrush)
			win.DeleteObject(win.HGDIOBJ(pen))
			// 4) 尺寸提示
			label := utf16Str(itoa(int(r-l)) + " × " + itoa(int(b-t)))
			var tr win.RECT
			tr.Left = l + 6
			tr.Top = t + 6
			tr.Right = l + 200
			tr.Bottom = t + 26
			if t < 30 { // 贴顶时提示放到选区内侧
				tr.Top = t + 8
				tr.Bottom = tr.Top + 20
			}
			win.SetTextColor(bk, win.RGB(255, 255, 255))
			win.SetBkMode(bk, win.TRANSPARENT)
			win.SelectObject(bk, win.GetStockObject(win.DEFAULT_GUI_FONT))
			win.DrawTextEx(bk, label, -1, &tr, hfDT_NOCLIP|hfDT_SINGLELINE|hfDT_NOPREFIX, nil)
		}
	}

	// 5) 一次性贴到窗口：整帧原子呈现
	win.BitBlt(hdc, rc.Left, rc.Top, w, h, bk, rc.Left, rc.Top, win.SRCCOPY)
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
