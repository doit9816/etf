//go:build windows

// 截图 overlay：全屏抓屏 → 顶置窗口显示暗化背景 → 拖拽画选区
// 松手后进入「调整态」：显示 8 个控制点 + 选区下方的工具栏（微信式），
// 可拖控制点改大小、拖选区整体移动、点选区外重新框选；
// 工具栏直接就地标注（画笔/直线/矩形/椭圆/箭头/文字/马赛克 + 颜色 + 撤销），
// 「复制」一键出图，「取消」作废；不再弹二次标注窗口。
package main

import (
	"syscall"
	"time"
	"unsafe"

	"github.com/lxn/win"
)

// 控制点索引（顺时针，从左上角开始）
const (
	hNW = iota
	hN
	hNE
	hE
	hSE
	hS
	hSW
	hW
	hNone = -1
)

// 调整态下的拖拽模式
const (
	omNone   = iota // 无
	omMove          // 整体移动选区
	omResize        // 拖控制点改大小
)

// 控制点命中半径（客户区像素）与最小选区边长
const (
	ovHandleTol = 7
	ovMinSel    = 8
)

// 缩放光标（IDC_SIZENWSE 起连续 5 个）
const (
	hfIDC_SIZENWSE = 32642
	hfIDC_SIZENESW = 32643
	hfIDC_SIZEWE   = 32644
	hfIDC_SIZENS   = 32645
	hfIDC_SIZEALL  = 32646
)

// 按钮条动作
const (
	ovActNone   = iota
	ovActCopy   // 完成：复制到剪贴板（按设置决定是否同时落盘）
	ovActCancel // 取消
)

// 工具栏几何（两行：工具+撤销 / 颜色+取消+复制）
const (
	ovBtnW   int32 = 46
	ovBtnH   int32 = 26
	ovClrW   int32 = 22
	ovBarPad int32 = 6
	ovBarGap int32 = 4
	ovBarRow int32 = 6  // 两行之间的间距
	ovBarOff int32 = 10 // 工具栏与选区上/下边的间距
)

// DrawText 排版标志（win 包未导出，这里补齐）
const (
	ovDT_CENTER  = 0x0001
	ovDT_VCENTER = 0x0004
)

type ovBtn struct {
	id    int
	x, y  int32
	w, h  int32
	label string
	color int // >=0 表示色块索引
}

type overlayState struct {
	hwnd   win.HWND
	vx, vy int32 // 虚拟屏左上（窗口原点）
	vw, vh int32
	memDC  win.HDC // 原始抓屏（32bpp DIB，可直接改像素做标注）
	memBmp win.HBITMAP
	oldBmp win.HGDIOBJ
	bits   []byte // 抓屏位图像素（BGRA，行优先，整屏）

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

	// 缓存画刷：控制点/提示底色每帧都要用，预先建好复用。
	// 每帧临时 CreateBrushIndirect 偶发会失败，失败时 Rectangle_ 会用上一个画刷，
	// 表现为控制点只剩白底、没有绿芯。
	brushGreen  win.HBRUSH
	brushWhite  win.HBRUSH
	brushHint   win.HBRUSH
	brushBar    win.HBRUSH // 按钮条底色
	brushHover  win.HBRUSH // 按钮悬停底色
	brushActive win.HBRUSH // 当前选中的工具
	brushCancel win.HBRUSH // 取消按钮

	dragging bool
	sx, sy   int32 // 起点（屏幕坐标）
	cx, cy   int32 // 当前点（屏幕坐标）
	hasSel   bool
	// 上一次绘制的选区（屏幕坐标），拖动时只失效旧+新选区包围盒，避免全屏重绘闪烁
	psx, psy, pcx, pcy int32
	hadPaint           bool

	// 调整态：松手后不立刻完成，允许像微信那样继续调整选区
	adjusting bool
	mode      int   // omNone / omMove / omResize
	handle    int   // omResize 时正在拖的控制点
	offX      int32 // omMove 时鼠标相对选区左上的偏移
	offY      int32
	hover     int   // 当前悬停的控制点（决定光标形状与高亮）
	mx, my    int32 // 当前鼠标（客户区坐标）

	// 微信式工具栏：松手后贴在选区下方（放不下则贴上方）
	btns                   []ovBtn
	hoverBtn               int // 当前悬停按钮索引，-1=无
	act                    int // 结束时的动作：ovActCopy / ovActCancel
	barX, barY, barW, barH int32
	// 上一次绘制的按钮条矩形（脏区合并用）
	pbarX, pbarY, pbarW, pbarH int32

	// 就地标注状态
	tool       int // ovToolNone=不标注（拖动=移动选区）；否则 mkPen..mkMosaic
	colorIndex int
	thick      int32
	drawing    bool
	asx, asy   int32 // 笔画起点（屏幕坐标）
	acx, acy   int32 // 笔画当前点（屏幕坐标）
	snap       []byte
	snapL      int32
	snapT      int32
	snapR      int32
	snapB      int32
	dirtyL     int32
	dirtyT     int32
	dirtyR     int32
	dirtyB     int32
	undo       []ovUndo
	textMode   bool
	textBuf    []rune
	textX      int32
	textY      int32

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

// runOverlay: 抓屏、显示选区窗口并进入模态循环，返回截图结果与结束动作（热键线程内调用）
func (m *shotMgr) runOverlay() (*shotSel, bool, int) {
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
		return nil, false, ovActNone
	}

	o := &overlayState{vx: vx, vy: vy, vw: vw, vh: vh, hover: hNone, hoverBtn: -1,
		act: ovActNone, tool: ovToolNone, colorIndex: 0, thick: 3}
	m.ov = o
	defer func() { m.ov = nil }()

	// 抓全屏（窗口显示前）。
	// 不用 CAPTUREBLT（分层窗口在远程桌面/硬件加速场景会抓黑）；纯 SRCCOPY。
	// 双屏关键：副屏在左侧/上方时 vx/vy 为负，GetDC(0)+负坐标 BitBlt 会抓黑。
	// 改走 grabVirtualScreen：整屏抓底图 + 逐显示器 CreateDC 覆盖修正。
	// 底图用 32bpp DIBSection：就地标注要直接改像素，DDB 拿不到可写缓冲。
	screenDC := win.GetDC(0)
	o.memDC = win.CreateCompatibleDC(screenDC)
	{
		var bi win.BITMAPINFOHEADER
		bi.BiSize = uint32(unsafe.Sizeof(bi))
		bi.BiWidth = vw
		bi.BiHeight = -vh // top-down
		bi.BiPlanes = 1
		bi.BiBitCount = 32
		bi.BiCompression = win.BI_RGB
		var info win.BITMAPINFO
		info.BmiHeader = bi
		var bitsPtr unsafe.Pointer
		o.memBmp = win.CreateDIBSection(o.memDC, &info.BmiHeader, win.DIB_RGB_COLORS, &bitsPtr, 0, 0)
		if o.memBmp == 0 || bitsPtr == nil {
			win.ReleaseDC(0, screenDC)
			win.DeleteDC(o.memDC)
			o.memDC = 0
			return nil, false, ovActNone
		}
		o.bits = unsafe.Slice((*byte)(bitsPtr), int(vw)*int(vh)*4)
	}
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

	o.brushGreen = win.CreateBrushIndirect(&win.LOGBRUSH{LbStyle: win.BS_SOLID, LbColor: win.RGB(7, 193, 96)})
	o.brushWhite = win.CreateBrushIndirect(&win.LOGBRUSH{LbStyle: win.BS_SOLID, LbColor: win.RGB(255, 255, 255)})
	o.brushHint = win.CreateBrushIndirect(&win.LOGBRUSH{LbStyle: win.BS_SOLID, LbColor: win.RGB(24, 24, 28)})
	o.brushBar = win.CreateBrushIndirect(&win.LOGBRUSH{LbStyle: win.BS_SOLID, LbColor: win.RGB(38, 38, 44)})
	o.brushHover = win.CreateBrushIndirect(&win.LOGBRUSH{LbStyle: win.BS_SOLID, LbColor: win.RGB(66, 66, 74)})
	o.brushActive = win.CreateBrushIndirect(&win.LOGBRUSH{LbStyle: win.BS_SOLID, LbColor: win.RGB(64, 132, 240)})
	o.brushCancel = win.CreateBrushIndirect(&win.LOGBRUSH{LbStyle: win.BS_SOLID, LbColor: win.RGB(120, 72, 72)})

	win.ReleaseDC(0, screenDC)

	cls, _ := syscall.UTF16PtrFromString("etf-shot-overlay")
	// 不再用 WS_EX_COMPOSITED：它会让 DWM 每帧整窗重新合成，
	// 配合局部 InvalidateRect 在部分显卡上反而出现整屏闪动。
	// 现在自己做后台缓冲（每帧一次 BitBlt 贴图），整帧原子呈现。
	hwnd := win.CreateWindowEx(hfWS_EX_TOPMOST|hfWS_EX_TOOLWINDOW, cls, cls,
		hfWS_POPUP, vx, vy, vw, vh, 0, 0, hInst, nil)
	if hwnd == 0 {
		o.cleanupDC()
		return nil, false, ovActNone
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
		return o.res, o.ok, o.act
	}
	return nil, false, o.act
}

func (o *overlayState) cleanupDC() {
	for _, b := range []*win.HBRUSH{&o.brushGreen, &o.brushWhite, &o.brushHint, &o.brushBar, &o.brushHover, &o.brushActive, &o.brushCancel} {
		if *b != 0 {
			win.DeleteObject(win.HGDIOBJ(*b))
			*b = 0
		}
	}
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
	// DIB 已释放：bits 变成野指针，必须置空，否则后续任何像素读写都是 use-after-free
	o.bits = nil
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
	if o.act == ovActNone {
		o.act = ovActCancel
	}
	if o.hwnd != 0 {
		h := o.hwnd
		o.hwnd = 0 // 防止重复 DestroyWindow
		win.DestroyWindow(h)
	}
	o.cleanupDC()
}

// onBtn: 工具栏点击（工具/颜色/撤销/取消/复制）
func (o *overlayState) onBtn(id int) {
	switch {
	case id >= mkBtnPen && id < mkBtnPen+len(mkToolLabels):
		o.commitText()
		t := id - mkBtnPen
		if o.tool == t {
			o.tool = ovToolNone // 再点一次当前工具 = 退出标注，回到移动选区
		} else {
			o.tool = t
		}
		o.invalidateSel()
	case id >= mkBtnColor0 && id < mkBtnColor0+len(mkColors):
		o.colorIndex = id - mkBtnColor0
		o.invalidateSel()
	case id == mkBtnUndo:
		o.doUndo()
	case id == ovActCancel:
		o.act = ovActCancel
		o.cancel()
	case id == ovActCopy:
		o.commitText()
		o.act = ovActCopy
		o.finish()
	}
}

// finish: 完成截图——从抓屏位图裁出选区
func (o *overlayState) finish() {
	defer func() {
		o.finished = true
		if o.hwnd != 0 {
			h := o.hwnd
			o.hwnd = 0 // 防止重复 DestroyWindow（对已销毁句柄再销毁会直接崩进程）
			win.DestroyWindow(h)
		}
		o.cleanupDC()
	}()
	if !o.hasSel {
		o.ok = false
		return
	}
	if o.act == ovActNone {
		o.act = ovActCopy
	}
	// 选区可能被拖出屏幕：裁剪时统一夹回虚拟屏，并逐行校验下标，
	// 越界就放弃本次截图（野指针读会带崩进程，recover 抓不到）
	l, t, r, b := o.clampRect(o.selRect())
	rw, rh := r-l, b-t
	if rw < 2 || rh < 2 || o.bits == nil {
		o.ok = false
		return
	}
	// 直接从抓屏 DIB 像素裁出选区（标注已画在这张位图里）
	buf := make([]byte, int(rw)*int(rh)*4)
	for y := 0; y < int(rh); y++ {
		si := ((int(t-o.vy)+y)*int(o.vw) + int(l-o.vx)) * 4
		if si < 0 || si+int(rw)*4 > len(o.bits) {
			o.ok = false
			return
		}
		copy(buf[y*int(rw)*4:(y+1)*int(rw)*4], o.bits[si:si+int(rw)*4])
	}
	// GDI TextOut 在 32bpp DIB 上会把文字像素 alpha 写成 0，导出 PNG 会变半透明
	for i := 3; i < len(buf); i += 4 {
		buf[i] = 255
	}
	o.res = &shotSel{bgra: buf, w: int(rw), h: int(rh), sx: l, sy: t, hasPos: true}
	o.ok = true
}

// selRect: 归一化选区（屏幕坐标）
func (o *overlayState) selRect() (l, t, r, b int32) {
	return normSel(o.sx, o.sy, o.cx, o.cy)
}

// handles: 8 个控制点的客户区坐标（顺时针：NW N NE E SE S SW W）
func (o *overlayState) handles() [8][2]int32 {
	l, t, r, b := o.selRect()
	l -= o.vx
	t -= o.vy
	r -= o.vx
	b -= o.vy
	mx, my := (l+r)/2, (t+b)/2
	return [8][2]int32{
		{l, t}, {mx, t}, {r, t}, {r, my},
		{r, b}, {mx, b}, {l, b}, {l, my},
	}
}

// hitHandle: 客户区坐标命中的控制点，未命中返回 hNone
func (o *overlayState) hitHandle(x, y int32) int {
	for i, p := range o.handles() {
		if absI32(x-p[0]) <= ovHandleTol && absI32(y-p[1]) <= ovHandleTol {
			return i
		}
	}
	return hNone
}

// inSel: 客户区坐标是否落在选区内
func (o *overlayState) inSel(x, y int32) bool {
	l, t, r, b := o.selRect()
	return x+o.vx >= l && x+o.vx <= r && y+o.vy >= t && y+o.vy <= b
}

// layoutBar: 计算工具栏位置（客户区坐标）。两行：
// 第 1 行 = 7 个标注工具 + 撤销；第 2 行 = 6 个色块 + 取消 + 复制。
// 右对齐到选区右边，优先贴选区下方；下方放不下贴上方；上下都放不下收进选区内底部。
func (o *overlayState) layoutBar() {
	o.btns = o.btns[:0]
	l, t, r, b := o.selRect()
	l -= o.vx
	t -= o.vy
	r -= o.vx
	b -= o.vy

	// 第 1 行：工具 + 撤销
	row1 := int32(len(mkToolLabels))*ovBtnW + int32(len(mkToolLabels))*ovBarGap + 6 + ovBtnW
	// 第 2 行：色块 + 取消 + 复制
	row2 := int32(len(mkColors))*(ovClrW+ovBarGap) + 12 + ovBtnW + ovBarGap + ovBtnW
	barW := row1 + 2*ovBarPad
	if row2+2*ovBarPad > barW {
		barW = row2 + 2*ovBarPad
	}
	barH := ovBtnH*2 + ovBarRow + 2*ovBarPad

	// 水平：右对齐选区右边，夹在屏幕内
	x := r - barW
	if x < 4 {
		x = 4
	}
	if x+barW > o.vw-4 {
		x = o.vw - 4 - barW
	}
	if x < 4 {
		x = 4
	}
	// 垂直：下方 → 上方 → 选区内底部
	y := b + ovBarOff
	if y+barH > o.vh-4 {
		y = t - ovBarOff - barH
	}
	if y < 4 {
		y = b - barH - ovBarOff
	}
	if y < 4 {
		y = 4
	}

	y1 := y + ovBarPad
	y2 := y1 + ovBtnH + ovBarRow
	bx := x + ovBarPad
	for i := 0; i < len(mkToolLabels); i++ {
		o.btns = append(o.btns, ovBtn{id: mkBtnPen + i, x: bx, y: y1, w: ovBtnW, h: ovBtnH, label: mkToolLabels[i], color: -1})
		bx += ovBtnW + ovBarGap
	}
	bx += 6
	o.btns = append(o.btns, ovBtn{id: mkBtnUndo, x: bx, y: y1, w: ovBtnW, h: ovBtnH, label: "撤销", color: -1})

	bx = x + ovBarPad
	for i := range mkColors {
		o.btns = append(o.btns, ovBtn{id: mkBtnColor0 + i, x: bx, y: y2 + 2, w: ovClrW, h: ovClrW, color: i})
		bx += ovClrW + ovBarGap
	}
	bx += 12
	o.btns = append(o.btns, ovBtn{id: ovActCancel, x: bx, y: y2, w: ovBtnW, h: ovBtnH, label: "取消", color: -1})
	bx += ovBtnW + ovBarGap
	o.btns = append(o.btns, ovBtn{id: ovActCopy, x: bx, y: y2, w: ovBtnW, h: ovBtnH, label: "复制", color: -1})

	o.barX, o.barY, o.barW, o.barH = x, y, barW, barH
}

// hitBtn: 客户区坐标命中的按钮，未命中返回 -1
func (o *overlayState) hitBtn(x, y int32) int {
	if !o.adjusting {
		return -1
	}
	for i := range o.btns {
		b := &o.btns[i]
		if x >= b.x && x < b.x+b.w && y >= b.y && y < b.y+b.h {
			return i
		}
	}
	return -1
}

// cursorFor: 按当前拖拽模式与鼠标实时位置选光标。
// 位置参数现取现算：WM_SETCURSOR 先于 WM_MOUSEMOVE 到达，
// 用 o.hover（上一帧的值）会让光标慢一拍。
func (o *overlayState) cursorFor(x, y int32) int {
	if o.adjusting && o.hitBtn(x, y) >= 0 {
		return hfIDC_HAND
	}
	h := hNone
	if o.mode == omResize {
		h = o.handle
	} else if o.adjusting {
		h = o.hitHandle(x, y)
	}
	switch h {
	case hNW, hSE:
		return hfIDC_SIZENWSE
	case hNE, hSW:
		return hfIDC_SIZENESW
	case hE, hW:
		return hfIDC_SIZEWE
	case hN, hS:
		return hfIDC_SIZENS
	}
	if o.mode == omMove {
		return hfIDC_SIZEALL
	}
	if o.adjusting && o.inSel(x, y) {
		if o.tool != ovToolNone || o.textMode {
			return hfIDC_CROSS // 标注中：十字
		}
		return hfIDC_SIZEALL // 未选工具：拖动=移动选区
	}
	return hfIDC_CROSS
}

// fillRectWith: 用缓存画刷填充矩形（不创建新 GDI 对象）
func (o *overlayState) fillRectWith(hdc win.HDC, rc win.RECT, br win.HBRUSH) {
	if br == 0 {
		return
	}
	oldBr := win.SelectObject(hdc, win.HGDIOBJ(br))
	oldPen := win.SelectObject(hdc, win.GetStockObject(win.NULL_PEN))
	win.Rectangle_(hdc, rc.Left, rc.Top, rc.Right, rc.Bottom)
	win.SelectObject(hdc, oldPen)
	win.SelectObject(hdc, oldBr)
}

func absI32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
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

// clampToScreen: 把坐标夹在虚拟屏范围内
func (o *overlayState) clampToScreen(x, y int32) (int32, int32) {
	if x < o.vx {
		x = o.vx
	}
	if y < o.vy {
		y = o.vy
	}
	if x > o.vx+o.vw-1 {
		x = o.vx + o.vw - 1
	}
	if y > o.vy+o.vh-1 {
		y = o.vy + o.vh - 1
	}
	return x, y
}

// invalidateSel: 只失效「上一次绘制的选区 ∪ 当前选区」的包围盒（客户区坐标），
// 替代拖动时的全屏 InvalidateRect(nil)。暗化背景是静态的，选区外的像素无需重绘。
func (o *overlayState) invalidateSel() {
	// 按钮条跟随选区位置：先按当前选区重排，再算脏区
	if o.adjusting {
		o.layoutBar()
	} else {
		o.barW, o.barH = 0, 0
		o.btns = o.btns[:0]
	}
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
	const pad = int32(40) // 覆盖控制点、选区外的尺寸提示与操作提示
	var rc win.RECT
	rc.Left = l - o.vx - pad
	rc.Top = t - o.vy - pad
	rc.Right = r - o.vx + pad
	rc.Bottom = b - o.vy + pad
	// 按钮条可能比选区宽、也可能在选区上方：把「上一次 + 本次」的按钮条
	// 一并并入脏区，否则移动/缩放选区时旧按钮条会残留
	unionRect(&rc, o.pbarX, o.pbarY, o.pbarW, o.pbarH)
	unionRect(&rc, o.barX, o.barY, o.barW, o.barH)
	win.InvalidateRect(o.hwnd, &rc, false)
	o.psx, o.psy, o.pcx, o.pcy = o.sx, o.sy, o.cx, o.cy
	o.pbarX, o.pbarY, o.pbarW, o.pbarH = o.barX, o.barY, o.barW, o.barH
	o.hadPaint = true
}

// unionRect: 把 (x,y,w,h) 矩形并入 rc；w/h<=0 时忽略
func unionRect(rc *win.RECT, x, y, w, h int32) {
	if w <= 0 || h <= 0 {
		return
	}
	if x < rc.Left {
		rc.Left = x
	}
	if y < rc.Top {
		rc.Top = y
	}
	if x+w > rc.Right {
		rc.Right = x + w
	}
	if y+h > rc.Bottom {
		rc.Bottom = y + h
	}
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
		o.mx, o.my = x, y
		px, py := x+o.vx, y+o.vy
		if o.adjusting {
			// 0) 命中工具栏 → 工具/颜色/撤销/取消/复制
			if bi := o.hitBtn(x, y); bi >= 0 {
				o.onBtn(o.btns[bi].id)
				return 0
			}
			// 1) 命中控制点 → 改大小
			if h := o.hitHandle(x, y); h != hNone {
				o.commitText()
				o.mode = omResize
				o.handle = h
				win.SetCapture(o.hwnd)
				return 0
			}
			// 2) 落在选区内：选了工具 → 就地标注；没选工具 → 整体移动
			if o.inSel(x, y) {
				if o.tool != ovToolNone || o.textMode {
					o.beginStroke(px, py)
					if o.drawing {
						win.SetCapture(o.hwnd)
					}
					return 0
				}
				o.commitText()
				l, t, _, _ := o.selRect()
				o.mode = omMove
				o.offX, o.offY = px-l, py-t
				win.SetCapture(o.hwnd)
				return 0
			}
			// 3) 点在选区外 → 放弃当前选区，重新框选
			o.commitText()
			o.tool = ovToolNone
			o.adjusting = false
			o.hover = hNone
			o.hoverBtn = -1
		}
		o.dragging = true
		o.hasSel = true
		o.sx, o.sy = px, py
		o.cx, o.cy = px, py
		win.SetCapture(o.hwnd)
		o.invalidateSel()
		return 0
	case win.WM_MOUSEMOVE:
		x, y := overlayPt(lp)
		o.mx, o.my = x, y
		nx, ny := x+o.vx, y+o.vy
		switch {
		case o.mode == omMove:
			l, t, r, b := o.selRect()
			w, h := r-l, b-t
			nl, nt := o.clampToScreen(nx-o.offX, ny-o.offY)
			// 保持尺寸不越界
			if nl+w > o.vx+o.vw {
				nl = o.vx + o.vw - w
			}
			if nt+h > o.vy+o.vh {
				nt = o.vy + o.vh - h
			}
			if nl != l || nt != t {
				o.sx, o.sy, o.cx, o.cy = nl, nt, nl+w, nt+h
				o.invalidateSel()
			}
		case o.mode == omResize:
			l, t, r, b := o.selRect()
			nx, ny = o.clampToScreen(nx, ny)
			switch o.handle {
			case hNW:
				l, t = nx, ny
			case hN:
				t = ny
			case hNE:
				r, t = nx, ny
			case hE:
				r = nx
			case hSE:
				r, b = nx, ny
			case hS:
				b = ny
			case hSW:
				l, b = nx, ny
			case hW:
				l = nx
			}
			// 不允许翻转：被拖的那一侧最多拖到最小边长
			switch o.handle {
			case hNW, hW, hSW:
				if r-l < ovMinSel {
					l = r - ovMinSel
				}
			case hNE, hE, hSE:
				if r-l < ovMinSel {
					r = l + ovMinSel
				}
			}
			switch o.handle {
			case hNW, hN, hNE:
				if b-t < ovMinSel {
					t = b - ovMinSel
				}
			case hSW, hS, hSE:
				if b-t < ovMinSel {
					b = t + ovMinSel
				}
			}
			if l != o.sx || t != o.sy || r != o.cx || b != o.cy {
				o.sx, o.sy, o.cx, o.cy = l, t, r, b
				o.invalidateSel()
			}
		case o.dragging:
			if nx != o.cx || ny != o.cy {
				o.cx, o.cy = nx, ny
				o.invalidateSel() // 局部失效，消除全屏重绘闪烁
			}
		case o.drawing:
			o.moveStroke(nx, ny)
		default:
			if o.adjusting {
				h := o.hitHandle(x, y)
				bi := o.hitBtn(x, y)
				if bi >= 0 {
					h = hNone // 按钮上不显示缩放光标
				}
				if h != o.hover || bi != o.hoverBtn {
					o.hover, o.hoverBtn = h, bi
					o.invalidateSel() // 控制点/按钮高亮变化
				}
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
				// 松手不直接完成：进入调整态，可继续拖控制点/移动选区，
				// 并在选区下方弹出工具栏（工具/颜色/撤销/取消/复制）。
				// 首次进入整屏重绘一次：控制点分布在选区四角与边中点，
				// 只靠局部脏区容易漏掉边角（实测左上/左下控制点没画出来）。
				o.adjusting = true
				o.hoverBtn = -1
				o.layoutBar()
				o.hover = o.hitHandle(x, y)
				win.InvalidateRect(o.hwnd, nil, false)
				o.psx, o.psy, o.pcx, o.pcy = o.sx, o.sy, o.cx, o.cy
				o.pbarX, o.pbarY, o.pbarW, o.pbarH = o.barX, o.barY, o.barW, o.barH
				o.hadPaint = true
			} else {
				o.hasSel = false // 选区无效：擦掉已画的框
				o.invalidateSel()
			}
		} else if o.drawing {
			x, y := overlayPt(lp)
			win.ReleaseCapture()
			o.endStroke(x+o.vx, y+o.vy)
		} else if o.mode != omNone {
			o.mode = omNone
			win.ReleaseCapture()
			o.hover = o.hitHandle(o.mx, o.my)
			o.hoverBtn = o.hitBtn(o.mx, o.my)
			o.invalidateSel()
		}
		return 0
	case win.WM_LBUTTONDBLCLK:
		if o.adjusting {
			// 选了标注工具时双击不结束（避免标注时误触）；未选工具时双击=复制
			if o.tool != ovToolNone || o.textMode {
				return 0
			}
			o.commitText()
			o.act = ovActCopy
			o.finish()
			return 0
		}
		// 未框选时双击 = 全屏
		o.hasSel = true
		o.sx, o.sy = o.vx, o.vy
		o.cx, o.cy = o.vx+o.vw-1, o.vy+o.vh-1
		o.act = ovActCopy
		o.finish()
		return 0
	case win.WM_CHAR:
		o.onChar(rune(wp))
		return 0
	case win.WM_RBUTTONDOWN: // 右键=取消
		o.act = ovActCancel
		o.cancel()
		return 0
	case win.WM_KEYDOWN:
		switch wp {
		case win.VK_ESCAPE:
			if o.textMode {
				o.cancelText()
				return 0
			}
			o.act = ovActCancel
			o.cancel()
			return 0
		case win.VK_RETURN:
			if o.textMode {
				o.commitText()
				return 0
			}
			o.act = ovActCopy
			o.finish()
			return 0
		case 'Z':
			if uint16(hfGetAsyncKeyState(win.VK_CONTROL))&0x8000 != 0 {
				o.doUndo()
				return 0
			}
		}
	case win.WM_SETCURSOR:
		var pt win.POINT
		win.GetCursorPos(&pt)
		win.ScreenToClient(o.hwnd, &pt)
		win.SetCursor(win.LoadCursor(0, win.MAKEINTRESOURCE(uintptr(o.cursorFor(pt.X, pt.Y)))))
		return 1
	case win.WM_DESTROY:
		o.finished = true
		o.hwnd = 0 // 句柄已失效，置零避免后续重复销毁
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
	if rc.Right-rc.Left <= 0 || rc.Bottom-rc.Top <= 0 || o.backDC == 0 {
		return
	}
	bk := o.backDC

	// 重绘范围 = 系统脏区 ∪ 选区包围盒（外扩 pad + 提示条）。
	// 只贴系统脏区是不够的：控制点/提示画在后台缓冲的全范围，Windows 把整屏脏区
	// 分批送 WM_PAINT 时，边角控制点会画进缓冲却没贴上屏（实测左上/左下时有时无）。
	bl, bt, br, bb := rc.Left, rc.Top, rc.Right, rc.Bottom
	if o.hasSel {
		l, t, r, b := o.selRect()
		l -= o.vx
		t -= o.vy
		r -= o.vx
		b -= o.vy
		const pad = int32(40)
		if l-pad < bl {
			bl = l - pad
		}
		if t-pad < bt {
			bt = t - pad
		}
		if r+pad > br {
			br = r + pad
		}
		if b+pad > bb {
			bb = b + pad
		}
	}
	// 按钮条：本次 + 上一次的位置都要重绘/擦除
	urc := win.RECT{Left: bl, Top: bt, Right: br, Bottom: bb}
	unionRect(&urc, o.barX, o.barY, o.barW, o.barH)
	unionRect(&urc, o.pbarX, o.pbarY, o.pbarW, o.pbarH)
	bl, bt, br, bb = urc.Left, urc.Top, urc.Right, urc.Bottom
	if bl < 0 {
		bl = 0
	}
	if bt < 0 {
		bt = 0
	}
	if br > o.vw {
		br = o.vw
	}
	if bb > o.vh {
		bb = o.vh
	}
	if br <= bl || bb <= bt {
		return
	}
	rc = win.RECT{Left: bl, Top: bt, Right: br, Bottom: bb}
	w, h := br-bl, bb-bt

	// 1) 重绘范围铺暗化背景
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
			// 3) 边框：框选中用红色，进入调整态后换成微信绿，提示"可以继续调"
			border := win.RGB(255, 96, 96)
			if o.adjusting {
				border = win.RGB(7, 193, 96)
			}
			pen := hfCreatePen(0 /*PS_SOLID*/, 2, border)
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

			win.SelectObject(bk, win.GetStockObject(win.DEFAULT_GUI_FONT))
			win.SetBkMode(bk, win.TRANSPARENT)

			// 4) 尺寸提示：调整态放到选区上方外侧（微信风格），框选中放选区内侧；
			//    按钮条被挤到选区上方时，尺寸提示改放内侧，避免互相遮挡
			label := utf16Str(itoa(int(r-l)) + " × " + itoa(int(b-t)))
			var tr win.RECT
			barAbove := o.adjusting && o.barW > 0 && o.barY+int32(o.barH) <= t
			outside := o.adjusting && t >= 26 && !barAbove
			if outside {
				tr = win.RECT{Left: l, Top: t - 24, Right: l + 200, Bottom: t - 4}
			} else {
				tr = win.RECT{Left: l + 6, Top: t + 6, Right: l + 200, Bottom: t + 26}
			}
			mrc := tr
			win.DrawTextEx(bk, label, -1, &mrc, hfDT_CALCRECT|hfDT_SINGLELINE|hfDT_NOPREFIX, nil)
			if outside {
				// 深色底：文字压在亮背景上也清楚
				o.fillRectWith(bk, win.RECT{Left: tr.Left - 4, Top: tr.Top, Right: tr.Left + (mrc.Right - mrc.Left) + 4, Bottom: tr.Bottom}, o.brushHint)
			}
			win.SetTextColor(bk, win.RGB(255, 255, 255))
			win.DrawTextEx(bk, label, -1, &tr, hfDT_NOCLIP|hfDT_SINGLELINE|hfDT_NOPREFIX, nil)

			if o.adjusting {
				// 5) 按钮条：微信式「取消 / 标注 / 复制」，点一下即完成
				o.paintBar(bk)

				// 6) 8 个控制点：白底绿芯，悬停/拖动中的那个放大
				hs := o.handles()
				for i, p := range hs {
					half := int32(4)
					if i == o.hover || (o.mode == omResize && i == o.handle) {
						half = 6
					}
					outer := win.RECT{Left: p[0] - half, Top: p[1] - half, Right: p[0] + half + 1, Bottom: p[1] + half + 1}
					o.fillRectWith(bk, outer, o.brushWhite)
					o.fillRectWith(bk, win.RECT{Left: outer.Left + 1, Top: outer.Top + 1, Right: outer.Right - 1, Bottom: outer.Bottom - 1}, o.brushGreen)
				}
			}
		}
	}

	// 5) 一次性贴到窗口：整帧原子呈现
	win.BitBlt(hdc, rc.Left, rc.Top, w, h, bk, rc.Left, rc.Top, win.SRCCOPY)
}

// paintBar: 画工具栏（深色底 + 工具/撤销 + 色块/取消/复制，悬停与选中高亮）
func (o *overlayState) paintBar(bk win.HDC) {
	if len(o.btns) == 0 || o.barW <= 0 {
		return
	}
	bar := win.RECT{Left: o.barX, Top: o.barY, Right: o.barX + o.barW, Bottom: o.barY + o.barH}
	o.fillRectWith(bk, bar, o.brushBar)

	win.SelectObject(bk, win.GetStockObject(win.DEFAULT_GUI_FONT))
	win.SetBkMode(bk, win.TRANSPARENT)
	for i := range o.btns {
		b := &o.btns[i]
		rc := win.RECT{Left: b.x, Top: b.y, Right: b.x + b.w, Bottom: b.y + b.h}

		// 色块：直接填色，选中的加白框
		if b.color >= 0 {
			c := mkColors[b.color]
			br := win.CreateBrushIndirect(&win.LOGBRUSH{LbStyle: win.BS_SOLID, LbColor: win.RGB(c[0], c[1], c[2])})
			if br != 0 {
				o.fillRectWith(bk, rc, br)
				win.DeleteObject(win.HGDIOBJ(br))
			}
			if o.colorIndex == b.color {
				o.strokeRect(bk, win.RECT{Left: b.x - 2, Top: b.y - 2, Right: b.x + b.w + 2, Bottom: b.y + b.h + 2}, win.RGB(255, 255, 255), 2)
			}
			continue
		}

		active := b.id >= mkBtnPen && b.id < mkBtnPen+len(mkToolLabels) && o.tool == b.id-mkBtnPen
		switch {
		case active:
			o.fillRectWith(bk, rc, o.brushActive)
		case i == o.hoverBtn:
			o.fillRectWith(bk, rc, o.brushHover)
		case b.id == ovActCopy:
			o.fillRectWith(bk, rc, o.brushGreen)
		case b.id == ovActCancel:
			o.fillRectWith(bk, rc, o.brushCancel)
		}
		if b.id == ovActCopy || b.id == ovActCancel {
			win.SetTextColor(bk, win.RGB(255, 255, 255))
		} else {
			win.SetTextColor(bk, win.RGB(235, 235, 240))
		}
		tr := rc
		win.DrawTextEx(bk, utf16Str(b.label), -1, &tr,
			ovDT_CENTER|ovDT_VCENTER|hfDT_SINGLELINE|hfDT_NOPREFIX, nil)
	}
}

// strokeRect: 画矩形边框（用完即释放画笔）
func (o *overlayState) strokeRect(hdc win.HDC, rc win.RECT, color win.COLORREF, w uint32) {
	pen := hfCreatePen(0 /*PS_SOLID*/, w, color)
	if pen == 0 {
		return
	}
	oldPen := win.SelectObject(hdc, win.HGDIOBJ(pen))
	oldBr := win.SelectObject(hdc, win.GetStockObject(win.NULL_BRUSH))
	win.Rectangle_(hdc, rc.Left, rc.Top, rc.Right, rc.Bottom)
	win.SelectObject(hdc, oldBr)
	win.SelectObject(hdc, oldPen)
	win.DeleteObject(win.HGDIOBJ(pen))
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
