//go:build windows

// 截图标注编辑器：选区完成后弹出，底部一排标记工具
// （画笔/直线/矩形/椭圆/箭头/文字/马赛克/颜色/撤销/保存/保存并复制/取消）。
// 画布为 32bpp top-down DIB，绘制直接改像素，导出即所见。
package main

import (
	"math"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"github.com/lxn/win"
)

// 标注工具
const (
	mkPen = iota // 画笔
	mkLine
	mkRect
	mkEllipse
	mkArrow
	mkText
	mkMosaic
)

// 工具栏按钮 id
const (
	mkBtnPen      = 100
	mkBtnColor0   = 120 // 120..125
	mkBtnUndo     = 110
	mkBtnCancel   = 130
	mkBtnSave     = 131
	mkBtnSaveCopy = 132
)

// 标注颜色（RGB）
var mkColors = [][3]byte{
	{235, 72, 72},   // 红
	{255, 196, 0},   // 黄
	{72, 200, 120},  // 绿
	{72, 140, 255},  // 蓝
	{255, 255, 255}, // 白
	{24, 24, 24},    // 黑
}

var mkToolLabels = []string{"画笔", "直线", "矩形", "椭圆", "箭头", "文字", "马赛克"}

type mkButton struct {
	id    int
	x, y  int32
	w, h  int32
	label string
	color int // >=0 表示色块索引
	hot   bool
}

type markEditor struct {
	m    *shotMgr
	hwnd win.HWND

	memDC  win.HDC
	dib    win.HBITMAP
	oldBmp win.HGDIOBJ
	bgra   []byte

	// 后台缓冲：整帧（背景+图片+工具栏）先画在它上面，再一次 BitBlt 贴到窗口，
	// 拖动标注时不会把多步 GDI 绘制的中间态暴露给 DWM（闪烁根因）
	backDC  win.HDC
	backBmp win.HBITMAP
	oldBack win.HGDIOBJ

	w, h         int
	scale        float64
	dispW, dispH int32
	winW, winH   int32
	imgOffX      int32
	barH         int32
	selX, selY   int32 // 选区屏幕绝对位置，用于标注窗口贴近截图定位
	hasSel       bool  // 选区坐标是否有效

	tool       int
	colorIndex int
	thick      int32

	drawing        bool
	sx, sy         int32 // 起点（图片坐标）
	cx, cy         int32 // 上一个点（图片坐标）
	snapshot       []byte
	mouseX, mouseY int32 // 当前鼠标客户区坐标，用于切换光标形状

	undo [][]byte

	textMode bool
	textBuf  []rune
	textX    int32
	textY    int32
	cursorOn bool

	btns []mkButton

	finished bool
	save     bool
	copyNext bool

	// saveFiles=false（默认）：不落盘，按钮只有「取消 / 复制到剪贴板」
	saveFiles bool
}

var markWndProcPtr uintptr

// runMarkEditor: 弹出标注编辑器并进入模态循环。
// saveFiles=false 时不落盘：工具栏只有「取消 / 复制到剪贴板」。
// 返回值：导出像素 / nil, 宽, 高, 是否保存, 保存后是否复制到剪贴板
func (m *shotMgr) runMarkEditor(src *shotSel, copyAfter, saveFiles bool) ([]byte, int, int, bool, bool) {
	hInst := win.GetModuleHandle(nil)
	if markWndProcPtr == 0 {
		markWndProcPtr = syscall.NewCallback(markWndProc)
	}
	cn, _ := syscall.UTF16PtrFromString("etf-mark-editor")
	var wc win.WNDCLASSEX
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	wc.Style = win.CS_DBLCLKS | win.CS_DROPSHADOW
	wc.LpfnWndProc = markWndProcPtr
	wc.HInstance = hInst
	wc.HCursor = win.LoadCursor(0, win.MAKEINTRESOURCE(hfIDC_ARROW))
	wc.LpszClassName = cn
	win.RegisterClassEx(&wc)

	ed := &markEditor{m: m, w: src.w, h: src.h, tool: mkPen, colorIndex: 0, barH: 76, saveFiles: saveFiles}
	if src.hasPos {
		ed.selX, ed.selY = src.sx, src.sy
		ed.hasSel = true
	}

	// 缩放：图片过大时缩进屏幕
	vx := win.GetSystemMetrics(win.SM_XVIRTUALSCREEN)
	vy := win.GetSystemMetrics(win.SM_YVIRTUALSCREEN)
	vw := win.GetSystemMetrics(win.SM_CXVIRTUALSCREEN)
	vh := win.GetSystemMetrics(win.SM_CYVIRTUALSCREEN)
	availW := float64(vw) - 80
	availH := float64(vh) - 120 - float64(ed.barH)
	ed.scale = 1
	if float64(ed.w) > availW || float64(ed.h) > availH {
		ed.scale = math.Min(availW/float64(ed.w), availH/float64(ed.h))
	}
	if ed.scale < 0.1 {
		ed.scale = 0.1
	}
	ed.dispW = int32(float64(ed.w) * ed.scale)
	ed.dispH = int32(float64(ed.h) * ed.scale)
	if ed.dispW < 8 {
		ed.dispW = 8
	}
	if ed.dispH < 8 {
		ed.dispH = 8
	}
	// 笔宽按缩放补偿，保证视觉粗细一致
	ed.thick = int32(math.Max(2, math.Round(3/ed.scale)))

	const barMinW = int32(470)
	ed.imgOffX = 6 // 图片贴左，右侧留白给工具栏；不再水平居中导致“偏右”
	ed.winW = ed.dispW + ed.imgOffX*2
	if ed.winW < barMinW {
		ed.winW = barMinW
	}
	ed.winH = ed.dispH + ed.barH

	// 画布 DIB
	screenDC := win.GetDC(0)
	ed.memDC = win.CreateCompatibleDC(screenDC)
	win.ReleaseDC(0, screenDC)
	var bi win.BITMAPINFOHEADER
	bi.BiSize = uint32(unsafe.Sizeof(bi))
	bi.BiWidth = int32(ed.w)
	bi.BiHeight = int32(-ed.h) // top-down
	bi.BiPlanes = 1
	bi.BiBitCount = 32
	bi.BiCompression = win.BI_RGB
	var info win.BITMAPINFO
	info.BmiHeader = bi
	var bits unsafe.Pointer
	ed.dib = win.CreateDIBSection(ed.memDC, &info.BmiHeader, win.DIB_RGB_COLORS, &bits, 0, 0)
	if ed.dib == 0 || bits == nil {
		if ed.memDC != 0 {
			win.DeleteDC(ed.memDC)
		}
		return nil, 0, 0, false, false
	}
	ed.oldBmp = win.SelectObject(ed.memDC, win.HGDIOBJ(ed.dib))
	ed.bgra = unsafe.Slice((*byte)(bits), ed.w*ed.h*4)
	copy(ed.bgra, src.bgra)

	ed.layoutButtons()

	// 后台缓冲（窗口尺寸已确定）
	{
		sdc := win.GetDC(0)
		ed.backDC = win.CreateCompatibleDC(sdc)
		ed.backBmp = win.CreateCompatibleBitmap(sdc, ed.winW, ed.winH)
		win.ReleaseDC(0, sdc)
		if ed.backBmp == 0 {
			// 申请失败就退回直接绘制，不影响功能
			win.DeleteDC(ed.backDC)
			ed.backDC = 0
		} else {
			ed.oldBack = win.SelectObject(ed.backDC, win.HGDIOBJ(ed.backBmp))
		}
	}

	// 定位：直接在截图原位置显示——窗口左上角对齐选区左上角，
	// 不弹到右侧/下方/左侧。仅在会跑出屏幕时做最小夹取。
	x, y := ed.selX, ed.selY
	if !ed.hasSel {
		// 没有选区坐标（兼容旧调用）：居中
		x = vx + (vw-ed.winW)/2
		y = vy + (vh-ed.winH)/2
	}
	if x < vx {
		x = vx
	}
	if y < vy {
		y = vy
	}
	if x+ed.winW > vx+vw {
		x = vx + vw - ed.winW
	}
	if y+ed.winH > vy+vh {
		y = vy + vh - ed.winH
	}
	// 不再用 WS_EX_COMPOSITED（DWM 整窗重合成在部分显卡上会闪），
	// 改为自己做后台缓冲：整帧合成后一次 BitBlt 贴到窗口。
	hwnd := win.CreateWindowEx(hfWS_EX_TOPMOST|hfWS_EX_TOOLWINDOW, cn, cn,
		hfWS_POPUP, x, y, ed.winW, ed.winH, 0, 0, hInst, nil)
	if hwnd == 0 {
		ed.release()
		return nil, 0, 0, false, false
	}
	ed.hwnd = hwnd
	m.mark = ed
	defer func() { m.mark = nil }()

	// 显示后立即强制画首帧（后台缓冲已就绪，贴图是原子的一步）
	win.SetWindowPos(hwnd, win.HWND_TOPMOST, x, y, ed.winW, ed.winH, win.SWP_SHOWWINDOW)
	win.InvalidateRect(hwnd, nil, false)
	win.UpdateWindow(hwnd)
	win.SetForegroundWindow(hwnd)
	win.SetFocus(hwnd)

	win.SetTimer(hwnd, 1, 500, 0) // 文字光标闪烁
	defer win.KillTimer(hwnd, 1)

	var msg win.MSG
	for {
		r := win.GetMessage(&msg, 0, 0, 0) // 不过滤窗口：心跳等消息继续处理
		if r <= 0 || ed.finished {
			break
		}
		win.TranslateMessage(&msg)
		win.DispatchMessage(&msg)
	}
	defer ed.release()

	if !ed.save {
		return nil, 0, 0, false, false
	}
	out := make([]byte, len(ed.bgra))
	copy(out, ed.bgra)
	// GDI TextOut 在 32bpp DIB 上会把文字像素 alpha 写成 0，
	// 导出为 PNG 时会变半透明，这里统一补回不透明
	for i := 3; i < len(out); i += 4 {
		out[i] = 255
	}
	return out, ed.w, ed.h, true, ed.copyNext
}

func (ed *markEditor) release() {
	if ed.backDC != 0 {
		win.SelectObject(ed.backDC, ed.oldBack)
		win.DeleteObject(win.HGDIOBJ(ed.backBmp))
		win.DeleteDC(ed.backDC)
		ed.backDC, ed.backBmp = 0, 0
	}
	if ed.memDC != 0 && ed.dib != 0 {
		win.SelectObject(ed.memDC, ed.oldBmp)
		win.DeleteObject(win.HGDIOBJ(ed.dib))
		win.DeleteDC(ed.memDC)
		ed.memDC, ed.dib = 0, 0
	}
}

// layoutButtons: 两行工具栏
func (ed *markEditor) layoutButtons() {
	y1 := ed.dispH + 7
	y2 := ed.dispH + 41
	bw, bh := int32(44), int32(26)
	gap := int32(4)
	x := int32(8)
	for i := 0; i < len(mkToolLabels); i++ {
		ed.btns = append(ed.btns, mkButton{
			id: mkBtnPen + i, x: x, y: y1, w: bw, h: bh,
			label: mkToolLabels[i], color: -1,
		})
		x += bw + gap
	}
	ed.btns = append(ed.btns, mkButton{id: mkBtnUndo, x: x + 6, y: y1, w: 48, h: bh, label: "撤销", color: -1})

	x = 8
	for i := range mkColors {
		ed.btns = append(ed.btns, mkButton{
			id: mkBtnColor0 + i, x: x, y: y2 + 2, w: 22, h: 22, color: i,
		})
		x += 22 + gap
	}
	x += 12
	ed.btns = append(ed.btns,
		mkButton{id: mkBtnCancel, x: x, y: y2, w: 56, h: bh, label: "取消", color: -1})
	x += 56 + gap
	if !ed.saveFiles {
		// 不落盘模式：唯一输出是剪贴板
		ed.btns = append(ed.btns,
			mkButton{id: mkBtnSave, x: x, y: y2, w: 120, h: bh, label: "复制到剪贴板", color: -1})
		return
	}
	ed.btns = append(ed.btns,
		mkButton{id: mkBtnSave, x: x, y: y2, w: 56, h: bh, label: "保存", color: -1})
	x += 56 + gap
	if x+84 <= ed.winW-8 {
		ed.btns = append(ed.btns,
			mkButton{id: mkBtnSaveCopy, x: x, y: y2, w: 84, h: bh, label: "保存并复制", color: -1})
	}
}

func markWndProc(hwnd, msg, wp, lp uintptr) (ret uintptr) {
	defer shotRecover("markWndProc")
	m := gShot
	if m == nil || m.mark == nil {
		return win.DefWindowProc(win.HWND(hwnd), uint32(msg), wp, lp)
	}
	ed := m.mark
	mid := uint32(msg)
	switch mid {
	case win.WM_PAINT:
		ed.paint()
		return 0
	case win.WM_ERASEBKGND:
		return 1
	case win.WM_LBUTTONDOWN:
		ed.onDown(lp)
		return 0
	case win.WM_MOUSEMOVE:
		ed.onMove(lp)
		return 0
	case win.WM_LBUTTONUP:
		ed.onUp(lp)
		return 0
	case win.WM_CHAR:
		ed.onChar(rune(wp))
		return 0
	case win.WM_KEYDOWN:
		ed.onKey(int32(wp))
		return 0
	case win.WM_TIMER:
		if wp == 1 && ed.textMode {
			ed.cursorOn = !ed.cursorOn
			ed.invalidateImage()
		}
		return 0
	case win.WM_SETCURSOR:
		// 光标随位置变化：底部工具栏按钮=手型，图片区=十字，留白/拖动区=箭头
		var id uintptr = hfIDC_ARROW
		if ed.mouseY >= ed.dispH {
			if ed.hitButton(ed.mouseX, ed.mouseY) != nil {
				id = hfIDC_HAND
			}
		} else if ed.mouseX >= ed.imgOffX && ed.mouseX < ed.imgOffX+ed.dispW {
			id = hfIDC_CROSS
		}
		win.SetCursor(win.LoadCursor(0, win.MAKEINTRESOURCE(id)))
		return 1
	}
	return win.DefWindowProc(win.HWND(hwnd), mid, wp, lp)
}

/* ---------------- 坐标 ---------------- */

func mkPt(lp uintptr) (int32, int32) {
	x := int32(int16(uint16(uint(lp) & 0xffff)))
	y := int32(int16(uint16((uint(lp) >> 16) & 0xffff)))
	return x, y
}

// toImage: 窗口客户区坐标 → 图片坐标
func (ed *markEditor) toImage(wx, wy int32) (int32, int32) {
	ix := int32(float64(wx-ed.imgOffX) / ed.scale)
	iy := int32(float64(wy) / ed.scale)
	if ix < 0 {
		ix = 0
	}
	if iy < 0 {
		iy = 0
	}
	if ix > int32(ed.w)-1 {
		ix = int32(ed.w) - 1
	}
	if iy > int32(ed.h)-1 {
		iy = int32(ed.h) - 1
	}
	return ix, iy
}

/* ---------------- 绘制 ---------------- */

func (ed *markEditor) invalidateImage() {
	if ed.hwnd == 0 {
		return
	}
	var rc win.RECT
	rc.Left = ed.imgOffX - 2
	rc.Top = 0
	rc.Right = ed.imgOffX + ed.dispW + 2
	rc.Bottom = ed.dispH + 2
	win.InvalidateRect(ed.hwnd, &rc, false)
}

func (ed *markEditor) paint() {
	var ps win.PAINTSTRUCT
	hdc := win.BeginPaint(ed.hwnd, &ps)
	defer win.EndPaint(ed.hwnd, &ps)

	// 整帧先画到后台缓冲（申请失败时退回直接画窗口 DC）
	target := hdc
	if ed.backDC != 0 {
		target = ed.backDC
	}

	mkFillRect(target, win.RECT{Left: 0, Top: 0, Right: ed.winW, Bottom: ed.winH}, 32, 32, 36)
	win.StretchBlt(target, ed.imgOffX, 0, ed.dispW, ed.dispH,
		ed.memDC, 0, 0, int32(ed.w), int32(ed.h), win.SRCCOPY)
	// 图片边框四边都要画出来：顶边用 0（原来 -1 落在客户区外被裁掉，顶部看着没边界）
	mkStrokeRect(target, win.RECT{Left: ed.imgOffX - 1, Top: 0, Right: ed.imgOffX + ed.dispW, Bottom: ed.dispH},
		70, 70, 78, 1)

	ed.paintBar(target)

	// 整个标注窗口外边框：深色背景贴着截图时边界不清，画一圈细线明确窗口范围
	mkStrokeRect(target, win.RECT{Left: 0, Top: 0, Right: ed.winW, Bottom: ed.winH},
		90, 90, 98, 1)

	// 一次性把脏区贴到窗口：整帧原子呈现
	if ed.backDC != 0 {
		rc := ps.RcPaint
		if rc.Right > rc.Left && rc.Bottom > rc.Top {
			win.BitBlt(hdc, rc.Left, rc.Top, rc.Right-rc.Left, rc.Bottom-rc.Top,
				ed.backDC, rc.Left, rc.Top, win.SRCCOPY)
		}
	}
}

func (ed *markEditor) paintBar(hdc win.HDC) {
	top := ed.dispH
	mkFillRect(hdc, win.RECT{Left: 0, Top: top, Right: ed.winW, Bottom: ed.winH}, 46, 46, 52)
	mkStrokeRect(hdc, win.RECT{Left: 0, Top: top, Right: ed.winW, Bottom: top + 1}, 70, 70, 80, 1)

	oldFont := win.SelectObject(hdc, win.GetStockObject(win.DEFAULT_GUI_FONT))
	win.SetBkMode(hdc, win.TRANSPARENT)
	defer win.SelectObject(hdc, oldFont)

	for i := range ed.btns {
		b := &ed.btns[i]
		if b.color >= 0 {
			c := mkColors[b.color]
			mkFillRect(hdc, win.RECT{Left: b.x, Top: b.y, Right: b.x + b.w, Bottom: b.y + b.h}, c[0], c[1], c[2])
			if ed.colorIndex == b.color {
				mkStrokeRect(hdc, win.RECT{Left: b.x - 2, Top: b.y - 2, Right: b.x + b.w + 2, Bottom: b.y + b.h + 2},
					255, 255, 255, 2)
			}
			continue
		}
		active := false
		if b.id >= mkBtnPen && b.id < mkBtnPen+len(mkToolLabels) {
			active = ed.tool == b.id-mkBtnPen
		}
		bg := [3]byte{64, 64, 72}
		switch {
		case active:
			bg = [3]byte{64, 132, 240}
		case b.id == mkBtnSave || b.id == mkBtnSaveCopy:
			bg = [3]byte{46, 140, 92}
		case b.id == mkBtnCancel:
			bg = [3]byte{96, 64, 64}
		}
		mkFillRect(hdc, win.RECT{Left: b.x, Top: b.y, Right: b.x + b.w, Bottom: b.y + b.h}, bg[0], bg[1], bg[2])
		if b.hot && !active {
			mkStrokeRect(hdc, win.RECT{Left: b.x, Top: b.y, Right: b.x + b.w, Bottom: b.y + b.h}, 130, 130, 140, 1)
		}
		var rc win.RECT
		rc.Left, rc.Top, rc.Right, rc.Bottom = b.x, b.y, b.x+b.w, b.y+b.h
		win.SetTextColor(hdc, win.RGB(235, 235, 240))
		win.DrawTextEx(hdc, utf16Str(b.label), -1, &rc,
			win.DT_CENTER|win.DT_VCENTER|win.DT_SINGLELINE|win.DT_NOPREFIX, nil)
	}

	// 第一行右侧空位显示快捷键提示（窄窗口不画，避免与按钮重叠）
	const row1Right = int32(398)
	if ed.winW-row1Right >= 190 {
		tip := "Esc 取消 · Enter 保存"
		var rc win.RECT
		rc.Left, rc.Top, rc.Right, rc.Bottom = row1Right+10, ed.dispH+7, ed.winW-8, ed.dispH+33
		win.SetTextColor(hdc, win.RGB(140, 140, 150))
		win.DrawTextEx(hdc, utf16Str(tip), -1, &rc,
			win.DT_RIGHT|win.DT_VCENTER|win.DT_SINGLELINE|win.DT_NOPREFIX, nil)
	}
}

/* ---------------- 窗口拖动 ---------------- */

// startDrag: 交给系统标题栏拖动逻辑（无边框窗口通用做法）
func (ed *markEditor) startDrag() {
	win.ReleaseCapture()
	win.SendMessage(ed.hwnd, win.WM_NCLBUTTONDOWN, win.HTCAPTION, 0)
}

/* ---------------- 交互 ---------------- */

func (ed *markEditor) hitButton(wx, wy int32) *mkButton {
	for i := range ed.btns {
		b := &ed.btns[i]
		if wx >= b.x && wx < b.x+b.w && wy >= b.y && wy < b.y+b.h {
			return b
		}
	}
	return nil
}

func (ed *markEditor) onDown(lp uintptr) {
	wx, wy := mkPt(lp)
	if wy >= ed.dispH {
		if b := ed.hitButton(wx, wy); b != nil {
			ed.onButton(b)
		} else {
			ed.startDrag() // 工具栏空白处拖动窗口
		}
		return
	}
	if wx < ed.imgOffX || wx >= ed.imgOffX+ed.dispW {
		ed.startDrag() // 图片两侧留白拖动窗口
		return
	}
	ix, iy := ed.toImage(wx, wy)

	ed.commitText()

	if ed.tool == mkText {
		ed.textMode = true
		ed.textBuf = nil
		ed.textX, ed.textY = ix, iy
		ed.cursorOn = true
		ed.snapshot = ed.copyCanvas()
		ed.invalidateImage()
		return
	}

	ed.snapshot = ed.copyCanvas()
	ed.drawing = true
	ed.sx, ed.sy = ix, iy
	ed.cx, ed.cy = ix, iy
	if ed.tool == mkPen {
		ed.drawDot(ix, iy)
	}
	win.SetCapture(ed.hwnd)
	ed.invalidateImage()
}

func (ed *markEditor) onMove(lp uintptr) {
	wx, wy := mkPt(lp)
	ed.mouseX, ed.mouseY = wx, wy
	if wy >= ed.dispH {
		changed := false
		for i := range ed.btns {
			b := &ed.btns[i]
			h := wx >= b.x && wx < b.x+b.w && wy >= b.y && wy < b.y+b.h
			if h != b.hot {
				b.hot = h
				changed = true
			}
		}
		if changed {
			win.InvalidateRect(ed.hwnd, nil, false)
		}
	} else {
		anyHot := false
		for i := range ed.btns {
			if ed.btns[i].hot {
				ed.btns[i].hot = false
				anyHot = true
			}
		}
		if anyHot {
			win.InvalidateRect(ed.hwnd, nil, false)
		}
	}

	if !ed.drawing {
		return
	}
	ix, iy := ed.toImage(wx, wy)
	if ix == ed.cx && iy == ed.cy {
		return
	}
	if ed.tool == mkPen {
		ed.drawLine(ed.cx, ed.cy, ix, iy)
		ed.cx, ed.cy = ix, iy
		ed.invalidateImage()
		return
	}
	copy(ed.bgra, ed.snapshot)
	ed.cx, ed.cy = ix, iy
	ed.drawShapePreview()
	ed.invalidateImage()
}

func (ed *markEditor) onUp(lp uintptr) {
	if ed.textMode || !ed.drawing {
		return
	}
	ed.drawing = false
	win.ReleaseCapture()
	wx, wy := mkPt(lp)
	ix, iy := ed.toImage(wx, wy)

	if ed.tool == mkPen {
		// 画笔已累积在画布，补最后一段即可
		ed.drawLine(ed.cx, ed.cy, ix, iy)
		ed.cx, ed.cy = ix, iy
		ed.pushUndo()
		ed.invalidateImage()
		return
	}

	copy(ed.bgra, ed.snapshot)
	ed.cx, ed.cy = ix, iy
	switch ed.tool {
	case mkLine:
		ed.drawLine(ed.sx, ed.sy, ix, iy)
	case mkRect:
		ed.drawRectC(ed.sx, ed.sy, ix, iy)
	case mkEllipse:
		ed.drawEllipseC(ed.sx, ed.sy, ix, iy)
	case mkArrow:
		ed.drawArrow(ed.sx, ed.sy, ix, iy)
	case mkMosaic:
		ed.applyMosaic(ed.sx, ed.sy, ix, iy)
	}
	ed.pushUndo()
	ed.invalidateImage()
}

func (ed *markEditor) onButton(b *mkButton) {
	switch {
	case b.id >= mkBtnPen && b.id < mkBtnPen+len(mkToolLabels):
		ed.commitText()
		ed.tool = b.id - mkBtnPen
	case b.id == mkBtnUndo:
		ed.commitText()
		ed.doUndo()
	case b.id == mkBtnCancel:
		ed.finish(false, false)
	case b.id == mkBtnSave:
		ed.finish(true, false)
	case b.id == mkBtnSaveCopy:
		ed.finish(true, true)
	case b.id >= mkBtnColor0 && b.id < mkBtnColor0+len(mkColors):
		ed.colorIndex = b.id - mkBtnColor0
	}
	win.InvalidateRect(ed.hwnd, nil, false)
}

func (ed *markEditor) commitText() {
	if !ed.textMode {
		return
	}
	ed.textMode = false
	if len(ed.textBuf) > 0 {
		ed.pushUndo()
		ed.drawTextToCanvas(ed.textX, ed.textY, string(ed.textBuf))
	} else if ed.snapshot != nil {
		copy(ed.bgra, ed.snapshot)
	}
	ed.textBuf = nil
	ed.invalidateImage()
}

func (ed *markEditor) onChar(c rune) {
	if !ed.textMode {
		return
	}
	if c == 8 {
		if len(ed.textBuf) > 0 {
			ed.textBuf = ed.textBuf[:len(ed.textBuf)-1]
		}
	} else if c >= 32 {
		ed.textBuf = append(ed.textBuf, c)
	} else {
		return
	}
	copy(ed.bgra, ed.snapshot)
	if len(ed.textBuf) > 0 {
		ed.drawTextToCanvas(ed.textX, ed.textY, string(ed.textBuf))
	}
	ed.invalidateImage()
}

func (ed *markEditor) onKey(vk int32) {
	switch vk {
	case win.VK_ESCAPE:
		if ed.textMode {
			ed.textMode = false
			ed.textBuf = nil
			copy(ed.bgra, ed.snapshot)
			ed.invalidateImage()
			return
		}
		ed.finish(false, false)
	case win.VK_RETURN:
		if ed.textMode {
			ed.commitText()
			return
		}
		ed.finish(true, false)
	case 'Z':
		if uint16(hfGetAsyncKeyState(win.VK_CONTROL))&0x8000 != 0 {
			ed.commitText()
			ed.doUndo()
		}
	}
}

func (ed *markEditor) finish(save, copyNext bool) {
	ed.save = save
	ed.copyNext = copyNext
	ed.finished = true
	if ed.hwnd != 0 {
		win.DestroyWindow(ed.hwnd)
	}
}

/* ---------------- 撤销 ---------------- */

func (ed *markEditor) copyCanvas() []byte {
	b := make([]byte, len(ed.bgra))
	copy(b, ed.bgra)
	return b
}

func (ed *markEditor) pushUndo() {
	if ed.snapshot == nil {
		return
	}
	ed.undo = append(ed.undo, ed.snapshot)
	if len(ed.undo) > 20 {
		ed.undo = ed.undo[1:]
	}
	ed.snapshot = nil
}

func (ed *markEditor) doUndo() {
	if len(ed.undo) == 0 {
		return
	}
	last := ed.undo[len(ed.undo)-1]
	ed.undo = ed.undo[:len(ed.undo)-1]
	copy(ed.bgra, last)
	ed.invalidateImage()
}

/* ---------------- 像素绘制 ---------------- */

func (ed *markEditor) curRGB() (byte, byte, byte) {
	c := mkColors[ed.colorIndex]
	return c[0], c[1], c[2]
}

func (ed *markEditor) setPx(x, y int32, r, g, b byte) {
	if x < 0 || y < 0 || x >= int32(ed.w) || y >= int32(ed.h) {
		return
	}
	i := (int(y)*ed.w + int(x)) * 4
	ed.bgra[i] = b
	ed.bgra[i+1] = g
	ed.bgra[i+2] = r
	ed.bgra[i+3] = 255
}

func (ed *markEditor) drawDot(x, y int32) {
	r, g, b := ed.curRGB()
	rad := ed.thick / 2
	if rad < 1 {
		rad = 1
	}
	for dy := -rad; dy <= rad; dy++ {
		for dx := -rad; dx <= rad; dx++ {
			if dx*dx+dy*dy <= rad*rad {
				ed.setPx(x+dx, y+dy, r, g, b)
			}
		}
	}
}

func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func (ed *markEditor) drawLine(x0, y0, x1, y1 int32) {
	dx := abs32(x1 - x0)
	dy := abs32(y1 - y0)
	sx := int32(1)
	if x0 > x1 {
		sx = -1
	}
	sy := int32(1)
	if y0 > y1 {
		sy = -1
	}
	err := dx - dy
	for {
		ed.drawDot(x0, y0)
		if x0 == x1 && y0 == y1 {
			break
		}
		e2 := 2 * err
		if e2 > -dy {
			err -= dy
			x0 += sx
		}
		if e2 < dx {
			err += dx
			y0 += sy
		}
	}
}

func (ed *markEditor) drawRectC(x0, y0, x1, y1 int32) {
	l, r := x0, x1
	if l > r {
		l, r = r, l
	}
	t, b := y0, y1
	if t > b {
		t, b = b, t
	}
	ed.drawLine(l, t, r, t)
	ed.drawLine(r, t, r, b)
	ed.drawLine(r, b, l, b)
	ed.drawLine(l, b, l, t)
}

func (ed *markEditor) drawEllipseC(x0, y0, x1, y1 int32) {
	cx := float64(x0+x1) / 2
	cy := float64(y0+y1) / 2
	rx := math.Abs(float64(x1-x0)) / 2
	ry := math.Abs(float64(y1-y0)) / 2
	if rx < 1 || ry < 1 {
		return
	}
	steps := int32(math.Max(rx, ry) * 8)
	if steps < 24 {
		steps = 24
	}
	var px, py int32
	first := true
	for i := int32(0); i <= steps; i++ {
		a := 2 * math.Pi * float64(i) / float64(steps)
		x := int32(cx + rx*math.Cos(a))
		y := int32(cy + ry*math.Sin(a))
		if !first {
			ed.drawLine(px, py, x, y)
		}
		px, py = x, y
		first = false
	}
}

func (ed *markEditor) drawArrow(x0, y0, x1, y1 int32) {
	ed.drawLine(x0, y0, x1, y1)
	ang := math.Atan2(float64(y1-y0), float64(x1-x0))
	head := float64(12) + float64(ed.thick)*3
	for _, d := range []float64{math.Pi / 7, -math.Pi / 7} {
		hx := x1 - int32(head*math.Cos(ang+d))
		hy := y1 - int32(head*math.Sin(ang+d))
		ed.drawLine(x1, y1, hx, hy)
	}
}

func (ed *markEditor) drawShapePreview() {
	switch ed.tool {
	case mkLine:
		ed.drawLine(ed.sx, ed.sy, ed.cx, ed.cy)
	case mkRect:
		ed.drawRectC(ed.sx, ed.sy, ed.cx, ed.cy)
	case mkEllipse:
		ed.drawEllipseC(ed.sx, ed.sy, ed.cx, ed.cy)
	case mkArrow:
		ed.drawArrow(ed.sx, ed.sy, ed.cx, ed.cy)
	case mkMosaic:
		ed.drawRectC(ed.sx, ed.sy, ed.cx, ed.cy)
	}
}

// applyMosaic: 矩形区域像素化（块平均）
func (ed *markEditor) applyMosaic(x0, y0, x1, y1 int32) {
	l, r := x0, x1
	if l > r {
		l, r = r, l
	}
	t, b := y0, y1
	if t > b {
		t, b = b, t
	}
	if l < 0 {
		l = 0
	}
	if t < 0 {
		t = 0
	}
	if r > int32(ed.w) {
		r = int32(ed.w)
	}
	if b > int32(ed.h) {
		b = int32(ed.h)
	}
	const block = 10
	for by := t; by < b; by += block {
		for bx := l; bx < r; bx += block {
			ex := bx + block
			if ex > r {
				ex = r
			}
			ey := by + block
			if ey > b {
				ey = b
			}
			var sr, sg, sb, n int
			for yy := by; yy < ey; yy++ {
				for xx := bx; xx < ex; xx++ {
					i := (int(yy)*ed.w + int(xx)) * 4
					sb += int(ed.bgra[i])
					sg += int(ed.bgra[i+1])
					sr += int(ed.bgra[i+2])
					n++
				}
			}
			if n == 0 {
				continue
			}
			ar, ag, ab := byte(sr/n), byte(sg/n), byte(sb/n)
			for yy := by; yy < ey; yy++ {
				for xx := bx; xx < ex; xx++ {
					ed.setPx(xx, yy, ar, ag, ab)
				}
			}
		}
	}
}

// drawTextToCanvas: GDI 把文字画到 DIB（直接写回 bgra）
func (ed *markEditor) drawTextToCanvas(x, y int32, s string) {
	if s == "" {
		return
	}
	fs := int32(math.Max(18, 26*ed.scale))
	if fs < 18 {
		fs = 18
	}
	lf := win.LOGFONT{
		LfHeight:  -fs,
		LfWeight:  win.FW_BOLD,
		LfCharSet: win.DEFAULT_CHARSET,
	}
	face := utf16.Encode([]rune("Microsoft YaHei"))
	copy(lf.LfFaceName[:], face)

	hf := win.CreateFontIndirect(&lf)
	oldFont := win.SelectObject(ed.memDC, win.HGDIOBJ(hf))
	win.SetBkMode(ed.memDC, win.TRANSPARENT)
	r, g, b := ed.curRGB()
	win.SetTextColor(ed.memDC, win.RGB(r, g, b))

	u := utf16.Encode([]rune(s))
	win.TextOut(ed.memDC, x, y, &u[0], int32(len(u)))

	win.SelectObject(ed.memDC, oldFont)
	win.DeleteObject(win.HGDIOBJ(hf))
}

/* ---------------- GDI 辅助 ---------------- */

func mkFillRect(hdc win.HDC, rc win.RECT, r, g, b byte) {
	br := win.CreateBrushIndirect(&win.LOGBRUSH{LbStyle: win.BS_SOLID, LbColor: win.RGB(r, g, b)})
	oldBr := win.SelectObject(hdc, win.HGDIOBJ(br))
	oldPen := win.SelectObject(hdc, win.GetStockObject(win.NULL_PEN))
	win.Rectangle_(hdc, rc.Left, rc.Top, rc.Right, rc.Bottom)
	win.SelectObject(hdc, oldPen)
	win.SelectObject(hdc, oldBr)
	win.DeleteObject(win.HGDIOBJ(br))
}

func mkStrokeRect(hdc win.HDC, rc win.RECT, r, g, b byte, w int32) {
	pen := hfCreatePen(0 /*PS_SOLID*/, uint32(w), win.RGB(r, g, b))
	oldPen := win.SelectObject(hdc, win.HGDIOBJ(pen))
	oldBr := win.SelectObject(hdc, win.GetStockObject(win.NULL_BRUSH))
	win.Rectangle_(hdc, rc.Left, rc.Top, rc.Right, rc.Bottom)
	win.SelectObject(hdc, oldBr)
	win.SelectObject(hdc, oldPen)
	win.DeleteObject(win.HGDIOBJ(pen))
}
