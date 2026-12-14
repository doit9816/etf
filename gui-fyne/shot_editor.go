//go:build !windows

// shot_editor.go - 截屏标注编辑器（Fyne 版）：画笔 / 直线 / 矩形 / 椭圆 / 箭头 / 马赛克 / 文字
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"
)

const (
	toolPen = iota
	toolLine
	toolRect
	toolEllipse
	toolArrow
	toolMosaic
	toolText
)

var toolNames = []string{"画笔", "直线", "矩形", "椭圆", "箭头", "马赛克", "文字"}

var penColors = []color.NRGBA{
	{R: 235, G: 60, B: 60, A: 255},   // 红
	{R: 250, G: 170, B: 30, A: 255},  // 橙
	{R: 60, G: 170, B: 90, A: 255},   // 绿
	{R: 40, G: 130, B: 240, A: 255},  // 蓝
	{R: 255, G: 255, B: 255, A: 255}, // 白
	{R: 30, G: 30, B: 30, A: 255},    // 黑
}

// autoSaveDelay > 0 时，标注窗口打开后自动「保存」（自测用，正常为 0）
var autoSaveDelay time.Duration

type shotEditor struct {
	g    *fyneGUI
	win  fyne.Window
	work *image.RGBA // 当前画布（含已确认的标注）
	snap *image.RGBA // 拖拽起始快照
	undo []*image.RGBA

	src   image.Image
	scale float32

	imgCanvas *canvas.Image
	pad       *drawPad

	tool  int
	pen   color.NRGBA
	width float32

	startX, startY float32
	lastX, lastY   float32
	dragging       bool
	hasStart       bool

	saved   bool
	copyNow bool
	result  image.Image
}

// runShotEditor: 打开标注窗口并阻塞，返回标注后的图片；
// ok=false 表示用户取消；copyNow=true 表示用户点了「保存并复制」
func (g *fyneGUI) runShotEditor(src image.Image, mode shotMode) (image.Image, bool, bool) {
	done := make(chan struct{})
	e := &shotEditor{g: g, src: src, tool: toolPen, pen: penColors[0], width: 3}

	fyne.Do(func() { e.build(mode, done) })
	<-done
	return e.result, e.saved, e.copyNow
}

func (e *shotEditor) build(mode shotMode, done chan struct{}) {
	b := e.src.Bounds()
	w, h := b.Dx(), b.Dy()
	e.work = image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(e.work, e.work.Bounds(), e.src, b.Min, draw.Src)

	// 缩放到屏幕的 80% 以内，鼠标坐标按 scale 反算回图像坐标
	maxW, maxH := float32(1400), float32(900)
	if sc := e.g.w.Canvas().Scale(); sc > 0 {
		maxW, maxH = maxW/sc, maxH/sc
	}
	e.scale = 1
	if float32(w) > maxW || float32(h) > maxH {
		sx, sy := maxW/float32(w), maxH/float32(h)
		if sx < sy {
			e.scale = sx
		} else {
			e.scale = sy
		}
	}
	dispW, dispH := float32(w)*e.scale, float32(h)*e.scale

	e.imgCanvas = canvas.NewImageFromImage(e.work)
	e.imgCanvas.FillMode = canvas.ImageFillStretch
	e.imgCanvas.ScaleMode = canvas.ImageScaleSmooth
	e.imgCanvas.SetMinSize(fyne.NewSize(dispW, dispH))

	e.pad = &drawPad{e: e}
	e.pad.Resize(fyne.NewSize(dispW, dispH))
	area := container.NewStack(e.imgCanvas, e.pad)

	// 工具栏
	toolBtns := container.NewHBox()
	for i, name := range toolNames {
		i, name := i, name
		btn := widget.NewButton(name, func() {
			e.tool = i
			e.imgCanvas.Refresh()
		})
		if i == toolText {
			btn.OnTapped = func() {
				e.tool = toolText
				e.addTextDialog()
			}
		}
		toolBtns.Add(btn)
	}

	colorRow := container.NewHBox(widget.NewLabel("颜色:"))
	for _, c := range penColors {
		c := c
		tr := newTapRect(c, func() { e.pen = c })
		colorRow.Add(container.NewGridWrap(fyne.NewSize(24, 24), tr))
	}

	bar := container.NewHBox(
		toolBtns,
		widget.NewSeparator(),
		colorRow,
		widget.NewSeparator(),
		widget.NewButton("撤销", e.doUndo),
	)

	closeWith := func(ok bool, copyFirst bool) {
		if !e.saved {
			e.saved = ok
			e.copyNow = ok && copyFirst
			if ok {
				e.result = e.work
			}
		}
		e.win.Close()
	}

	saveFiles := e.g.sm != nil && e.g.sm.saveEnabled()
	var actions *fyne.Container
	if saveFiles {
		saveBtn := widget.NewButton("保存", func() { closeWith(true, false) })
		saveCopyBtn := widget.NewButton("保存并复制", func() { closeWith(true, true) })
		if mode == modeCopy {
			saveCopyBtn.Importance = widget.HighImportance
		} else {
			saveBtn.Importance = widget.HighImportance
		}
		actions = container.NewHBox(
			widget.NewButton("取消", func() { closeWith(false, false) }),
			saveBtn, saveCopyBtn,
		)
	} else {
		// 默认不落盘：唯一输出是剪贴板
		copyBtn := widget.NewButton("复制到剪贴板", func() { closeWith(true, false) })
		copyBtn.Importance = widget.HighImportance
		actions = container.NewHBox(
			widget.NewButton("取消", func() { closeWith(false, false) }),
			copyBtn,
		)
	}

	e.win = e.g.app.NewWindow("截图标注")
	e.win.SetContent(container.NewBorder(bar, container.NewHBox(actions), nil, nil, container.NewCenter(area)))
	e.win.Resize(fyne.NewSize(dispW+40, dispH+120))
	e.win.SetCloseIntercept(func() { e.win.Close() })
	e.win.SetOnClosed(func() {
		close(done)
	})
	e.win.Show()

	if autoSaveDelay > 0 {
		time.AfterFunc(autoSaveDelay, func() { fyne.Do(func() { closeWith(true, false) }) })
	}
}

func (e *shotEditor) pushUndo() {
	cp := image.NewRGBA(e.work.Bounds())
	copy(cp.Pix, e.work.Pix)
	e.undo = append(e.undo, cp)
	if len(e.undo) > 20 {
		e.undo = e.undo[1:]
	}
}

func (e *shotEditor) doUndo() {
	if len(e.undo) == 0 {
		return
	}
	e.work = e.undo[len(e.undo)-1]
	e.undo = e.undo[:len(e.undo)-1]
	e.imgCanvas.Image = e.work
	e.imgCanvas.Refresh()
}

func (e *shotEditor) snapshot() {
	e.snap = image.NewRGBA(e.work.Bounds())
	copy(e.snap.Pix, e.work.Pix)
}

func (e *shotEditor) restore() {
	copy(e.work.Pix, e.snap.Pix)
}

// toImg: 显示坐标 → 图像坐标
func (e *shotEditor) toImg(x, y float32) (int, int) {
	return int(x / e.scale), int(y / e.scale)
}

/* ---------------- 交互 widget ---------------- */

type drawPad struct {
	widget.BaseWidget
	e *shotEditor
}

func (p *drawPad) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(container.NewWithoutLayout())
}

func (p *drawPad) MouseDown(ev *desktop.MouseEvent) {
	e := p.e
	ix, iy := e.toImg(ev.Position.X, ev.Position.Y)
	e.pushUndo()
	e.snapshot()
	e.startX, e.startY = float32(ix), float32(iy)
	e.lastX, e.lastY = e.startX, e.startY
	e.dragging = true
	e.hasStart = true
	if e.tool == toolPen {
		drawDot(e.work, ix, iy, int(e.width), e.pen)
		e.imgCanvas.Refresh()
	}
}

func (p *drawPad) MouseUp(ev *desktop.MouseEvent) {
	e := p.e
	if !e.dragging {
		return
	}
	e.dragging = false
	ix, iy := e.toImg(ev.Position.X, ev.Position.Y)
	e.drawShape(float32(ix), float32(iy), true)
	e.imgCanvas.Refresh()
}

func (p *drawPad) Dragged(ev *fyne.DragEvent) {
	e := p.e
	if !e.dragging {
		return
	}
	ix, iy := e.toImg(ev.Position.X, ev.Position.Y)
	if e.tool == toolPen {
		drawLine(e.work, int(e.lastX), int(e.lastY), ix, iy, int(e.width), e.pen)
		e.lastX, e.lastY = float32(ix), float32(iy)
	} else {
		e.restore()
		e.drawShape(float32(ix), float32(iy), false)
	}
	e.imgCanvas.Refresh()
}

func (p *drawPad) DragEnd() {}

// drawShape: 直线/矩形/椭圆/箭头/马赛克（final=true 时马赛克真正生效）
func (e *shotEditor) drawShape(cx, cy float32, final bool) {
	x0, y0 := int(e.startX), int(e.startY)
	x1, y1 := int(cx), int(cy)
	switch e.tool {
	case toolLine:
		drawLine(e.work, x0, y0, x1, y1, int(e.width), e.pen)
	case toolRect:
		drawRect(e.work, x0, y0, x1, y1, int(e.width), e.pen)
	case toolEllipse:
		drawEllipse(e.work, x0, y0, x1, y1, int(e.width), e.pen)
	case toolArrow:
		drawArrow(e.work, x0, y0, x1, y1, int(e.width), e.pen)
	case toolMosaic:
		if final {
			mosaic(e.work, x0, y0, x1, y1, 10)
		} else {
			drawRect(e.work, x0, y0, x1, y1, 1, color.NRGBA{120, 120, 120, 255})
		}
	}
}

/* ---------------- 绘制原语 ---------------- */

func blendPixel(img *image.RGBA, x, y int, c color.NRGBA) {
	if !(image.Point{x, y}).In(img.Bounds()) {
		return
	}
	i := img.PixOffset(x, y)
	if c.A == 255 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, 255
		return
	}
	a := float32(c.A) / 255
	img.Pix[i] = uint8(float32(c.R)*a + float32(img.Pix[i])*(1-a))
	img.Pix[i+1] = uint8(float32(c.G)*a + float32(img.Pix[i+1])*(1-a))
	img.Pix[i+2] = uint8(float32(c.B)*a + float32(img.Pix[i+2])*(1-a))
	img.Pix[i+3] = 255
}

func drawDot(img *image.RGBA, x, y, r int, c color.NRGBA) {
	rr := float32(r) / 2
	for dy := -r; dy <= r; dy++ {
		for dx := -r; dx <= r; dx++ {
			if float32(dx*dx+dy*dy) <= rr*rr {
				blendPixel(img, x+dx, y+dy, c)
			}
		}
	}
}

func drawThick(img *image.RGBA, x, y, r int, c color.NRGBA) {
	for dy := -r; dy <= r; dy++ {
		for dx := -r; dx <= r; dx++ {
			if dx*dx+dy*dy <= r*r {
				blendPixel(img, x+dx, y+dy, c)
			}
		}
	}
}

func drawLine(img *image.RGBA, x0, y0, x1, y1, w int, c color.NRGBA) {
	if w < 1 {
		w = 1
	}
	dx, dy := x1-x0, y1-y0
	steps := int(math.Abs(float64(dx)))
	if s := int(math.Abs(float64(dy))); s > steps {
		steps = s
	}
	if steps == 0 {
		drawThick(img, x0, y0, w/2+1, c)
		return
	}
	for i := 0; i <= steps; i++ {
		t := float32(i) / float32(steps)
		drawThick(img, int(float32(x0)+t*float32(dx)), int(float32(y0)+t*float32(dy)), w/2+1, c)
	}
}

func drawRect(img *image.RGBA, x0, y0, x1, y1, w int, c color.NRGBA) {
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	drawLine(img, x0, y0, x1, y0, w, c)
	drawLine(img, x0, y1, x1, y1, w, c)
	drawLine(img, x0, y0, x0, y1, w, c)
	drawLine(img, x1, y0, x1, y1, w, c)
}

func drawEllipse(img *image.RGBA, x0, y0, x1, y1, w int, c color.NRGBA) {
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	cx := float64(x0+x1) / 2
	cy := float64(y0+y1) / 2
	rx := float64(x1-x0) / 2
	ry := float64(y1-y0) / 2
	if rx < 1 || ry < 1 {
		return
	}
	steps := int(2 * math.Pi * math.Max(rx, ry))
	if steps < 64 {
		steps = 64
	}
	for i := 0; i < steps; i++ {
		a := 2 * math.Pi * float64(i) / float64(steps)
		x := int(cx + rx*math.Cos(a))
		y := int(cy + ry*math.Sin(a))
		drawThick(img, x, y, w/2+1, c)
	}
}

func drawArrow(img *image.RGBA, x0, y0, x1, y1, w int, c color.NRGBA) {
	drawLine(img, x0, y0, x1, y1, w, c)
	// 箭头头部
	ang := math.Atan2(float64(y1-y0), float64(x1-x0))
	head := float64(w)*5 + 12
	for _, d := range []float64{math.Pi / 6, -math.Pi / 6} {
		hx := int(float64(x1) - head*math.Cos(ang+d))
		hy := int(float64(y1) - head*math.Sin(ang+d))
		drawLine(img, x1, y1, hx, hy, w, c)
	}
}

// mosaic: 把矩形区域按 block 像素取平均，做成马赛克
func mosaic(img *image.RGBA, x0, y0, x1, y1, block int) {
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	b := img.Bounds()
	x0, y0 = clamp(x0, b.Min.X, b.Max.X), clamp(y0, b.Min.Y, b.Max.Y)
	x1, y1 = clamp(x1, b.Min.X, b.Max.X), clamp(y1, b.Min.Y, b.Max.Y)
	for y := y0; y < y1; y += block {
		for x := x0; x < x1; x += block {
			var r, g, bl, n int
			for dy := 0; dy < block; dy++ {
				for dx := 0; dx < block; dx++ {
					px, py := x+dx, y+dy
					if px >= x1 || py >= y1 || !(image.Point{px, py}).In(b) {
						continue
					}
					i := img.PixOffset(px, py)
					r += int(img.Pix[i])
					g += int(img.Pix[i+1])
					bl += int(img.Pix[i+2])
					n++
				}
			}
			if n == 0 {
				continue
			}
			avg := color.NRGBA{uint8(r / n), uint8(g / n), uint8(bl / n), 255}
			for dy := 0; dy < block; dy++ {
				for dx := 0; dx < block; dx++ {
					px, py := x+dx, y+dy
					if px >= x1 || py >= y1 {
						continue
					}
					blendPixel(img, px, py, avg)
				}
			}
		}
	}
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

/* ---------------- 文字 ---------------- */

func (e *shotEditor) addTextDialog() {
	entry := widget.NewEntry()
	entry.SetPlaceHolder("要标注的文字")
	dialog.ShowCustomConfirm("添加文字", "确定", "取消", entry, func(ok bool) {
		if !ok || entry.Text == "" {
			return
		}
		tx, ty := int(e.lastX), int(e.lastY)
		if err := drawText(e.work, tx, ty, entry.Text, e.pen, 28*e.scale); err != nil {
			e.g.logf("[标注] 文字绘制失败: %v", err)
			return
		}
		e.imgCanvas.Refresh()
	}, e.win)
}

var _ = fmt.Sprintf

// tapRect: 色块（可点击的纯色矩形）
type tapRect struct {
	widget.BaseWidget
	rect  *canvas.Rectangle
	onTap func()
}

func newTapRect(c color.Color, onTap func()) *tapRect {
	t := &tapRect{rect: canvas.NewRectangle(c), onTap: onTap}
	t.ExtendBaseWidget(t)
	return t
}

func (t *tapRect) CreateRenderer() fyne.WidgetRenderer {
	return widget.NewSimpleRenderer(t.rect)
}

func (t *tapRect) Tapped(*fyne.PointEvent) {
	if t.onTap != nil {
		t.onTap()
	}
}

func (t *tapRect) MinSize() fyne.Size {
	return fyne.NewSize(24, 24)
}
