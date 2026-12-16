//go:build windows

// 截图 overlay 的就地标注：工具栏直接在选区下方，标注直接画进抓屏位图，
// 「复制」一键出图——不再弹独立的标注编辑器窗口。
package main

import (
	"math"
	"unicode/utf16"

	"github.com/lxn/win"
)

// 未选工具：拖动选区=移动，控制点=缩放
const ovToolNone = -1

// 撤销栈上限（每项只存笔画包围盒像素，内存可控）
const ovUndoMax = 20

// ovUndo: 一次笔画前的像素快照（只存包围盒区域）
type ovUndo struct {
	l, t, r, b int32
	px         []byte // 宽 = r-l，高 = b-t，BGRA 行优先
}

/* ---------------- 像素读写（整屏 DIB，屏幕坐标） ---------------- */

// selClip: 选区矩形（屏幕坐标），标注像素只允许落在选区内。
// 选区可能被拖出虚拟屏（鼠标捕获后坐标能跑到屏幕外），这里统一夹回屏幕，
// 否则按选区算出的像素下标会越界——越界读野指针会直接带崩进程（recover 抓不到）。
func (o *overlayState) selClip() (l, t, r, b int32) {
	l, t, r, b = o.selRect()
	if l < o.vx {
		l = o.vx
	}
	if t < o.vy {
		t = o.vy
	}
	if r > o.vx+o.vw {
		r = o.vx + o.vw
	}
	if b > o.vy+o.vh {
		b = o.vy + o.vh
	}
	return l, t, r, b
}

// pxIndex: 屏幕坐标 → o.bits 下标；越界（超出虚拟屏或缓冲已释放）返回 -1
func (o *overlayState) pxIndex(x, y int32) int {
	if o.bits == nil {
		return -1
	}
	if x < o.vx || y < o.vy || x >= o.vx+o.vw || y >= o.vy+o.vh {
		return -1
	}
	i := (int(y-o.vy)*int(o.vw) + int(x-o.vx)) * 4
	if i < 0 || i+4 > len(o.bits) {
		return -1
	}
	return i
}

func (o *overlayState) setPx(x, y int32, cr, cg, cb byte) {
	l, t, r, b := o.selClip()
	if x < l || y < t || x >= r || y >= b {
		return
	}
	i := o.pxIndex(x, y)
	if i < 0 {
		return
	}
	o.bits[i] = cb
	o.bits[i+1] = cg
	o.bits[i+2] = cr
	o.bits[i+3] = 255
}

func (o *overlayState) curRGB() (byte, byte, byte) {
	c := mkColors[o.colorIndex]
	return c[0], c[1], c[2]
}

func (o *overlayState) drawDot(x, y int32) {
	cr, cg, cb := o.curRGB()
	rad := o.thick / 2
	if rad < 1 {
		rad = 1
	}
	for dy := -rad; dy <= rad; dy++ {
		for dx := -rad; dx <= rad; dx++ {
			if dx*dx+dy*dy <= rad*rad {
				o.setPx(x+dx, y+dy, cr, cg, cb)
			}
		}
	}
}

func (o *overlayState) drawLine(x0, y0, x1, y1 int32) {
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
		o.drawDot(x0, y0)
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

func (o *overlayState) drawRectC(x0, y0, x1, y1 int32) {
	l, r := x0, x1
	if l > r {
		l, r = r, l
	}
	t, b := y0, y1
	if t > b {
		t, b = b, t
	}
	o.drawLine(l, t, r, t)
	o.drawLine(r, t, r, b)
	o.drawLine(r, b, l, b)
	o.drawLine(l, b, l, t)
}

func (o *overlayState) drawEllipseC(x0, y0, x1, y1 int32) {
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
			o.drawLine(px, py, x, y)
		}
		px, py = x, y
		first = false
	}
}

func (o *overlayState) drawArrow(x0, y0, x1, y1 int32) {
	o.drawLine(x0, y0, x1, y1)
	ang := math.Atan2(float64(y1-y0), float64(x1-x0))
	head := float64(12) + float64(o.thick)*3
	for _, d := range []float64{math.Pi / 7, -math.Pi / 7} {
		hx := x1 - int32(head*math.Cos(ang+d))
		hy := y1 - int32(head*math.Sin(ang+d))
		o.drawLine(x1, y1, hx, hy)
	}
}

func (o *overlayState) drawShapePreview() {
	switch o.tool {
	case mkLine:
		o.drawLine(o.asx, o.asy, o.acx, o.acy)
	case mkRect:
		o.drawRectC(o.asx, o.asy, o.acx, o.acy)
	case mkEllipse:
		o.drawEllipseC(o.asx, o.asy, o.acx, o.acy)
	case mkArrow:
		o.drawArrow(o.asx, o.asy, o.acx, o.acy)
	case mkMosaic:
		o.drawRectC(o.asx, o.asy, o.acx, o.acy)
	}
}

// applyMosaic: 矩形区域像素化（块平均），直接改抓屏位图
func (o *overlayState) applyMosaic(x0, y0, x1, y1 int32) {
	l, r := x0, x1
	if l > r {
		l, r = r, l
	}
	t, b := y0, y1
	if t > b {
		t, b = b, t
	}
	sl, st, sr, sb := o.selClip()
	if l < sl {
		l = sl
	}
	if t < st {
		t = st
	}
	if r > sr {
		r = sr
	}
	if b > sb {
		b = sb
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
			var sumR, sumG, sumB, n int
			for yy := by; yy < ey; yy++ {
				for xx := bx; xx < ex; xx++ {
					i := o.pxIndex(xx, yy)
					if i < 0 {
						continue
					}
					sumB += int(o.bits[i])
					sumG += int(o.bits[i+1])
					sumR += int(o.bits[i+2])
					n++
				}
			}
			if n == 0 {
				continue
			}
			ar, ag, ab := byte(sumR/n), byte(sumG/n), byte(sumB/n)
			for yy := by; yy < ey; yy++ {
				for xx := bx; xx < ex; xx++ {
					o.setPx(xx, yy, ar, ag, ab)
				}
			}
		}
	}
}

// drawTextToCanvas: GDI 把文字直接画进抓屏 DIB
func (o *overlayState) drawTextToCanvas(x, y int32, s string) {
	if s == "" || o.memDC == 0 || o.bits == nil {
		return
	}
	const fs = int32(22)
	lf := win.LOGFONT{
		LfHeight:  -fs,
		LfWeight:  win.FW_BOLD,
		LfCharSet: win.DEFAULT_CHARSET,
	}
	face := utf16.Encode([]rune("Microsoft YaHei"))
	copy(lf.LfFaceName[:], face)

	hf := win.CreateFontIndirect(&lf)
	oldFont := win.SelectObject(o.memDC, win.HGDIOBJ(hf))
	win.SetBkMode(o.memDC, win.TRANSPARENT)
	cr, cg, cb := o.curRGB()
	win.SetTextColor(o.memDC, win.RGB(cr, cg, cb))

	u := utf16.Encode([]rune(s))
	win.TextOut(o.memDC, x-o.vx, y-o.vy, &u[0], int32(len(u)))

	win.SelectObject(o.memDC, oldFont)
	win.DeleteObject(win.HGDIOBJ(hf))
}

/* ---------------- 区域快照 / 恢复 ---------------- */

// copyRegion: 拷贝屏幕坐标矩形内的像素（BGRA 行优先）
func (o *overlayState) copyRegion(l, t, r, b int32) []byte {
	l, t, r, b = o.clampRect(l, t, r, b)
	if r <= l || b <= t || o.bits == nil {
		return nil
	}
	w, h := int(r-l), int(b-t)
	out := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		si := ((int(t-o.vy)+y)*int(o.vw) + int(l-o.vx)) * 4
		if si < 0 || si+w*4 > len(o.bits) {
			return nil
		}
		copy(out[y*w*4:(y+1)*w*4], o.bits[si:si+w*4])
	}
	return out
}

// clampRect: 把屏幕坐标矩形夹进虚拟屏（空矩形原样返回）
func (o *overlayState) clampRect(l, t, r, b int32) (int32, int32, int32, int32) {
	if l < o.vx {
		l = o.vx
	}
	if t < o.vy {
		t = o.vy
	}
	if r > o.vx+o.vw {
		r = o.vx + o.vw
	}
	if b > o.vy+o.vh {
		b = o.vy + o.vh
	}
	return l, t, r, b
}

// restoreRegion: 用快照像素覆盖回抓屏位图
func (o *overlayState) restoreRegion(l, t, r, b int32, px []byte) {
	if px == nil || o.bits == nil {
		return
	}
	l, t, r, b = o.clampRect(l, t, r, b)
	if r <= l || b <= t {
		return
	}
	w, h := int(r-l), int(b-t)
	if len(px) < w*h*4 {
		return
	}
	for y := 0; y < h; y++ {
		di := ((int(t-o.vy)+y)*int(o.vw) + int(l-o.vx)) * 4
		if di < 0 || di+w*4 > len(o.bits) {
			return
		}
		copy(o.bits[di:di+w*4], px[y*w*4:(y+1)*w*4])
	}
}

// takeSnap: 落笔前对整个选区做一次快照（预览重绘与撤销都基于它）
func (o *overlayState) takeSnap() {
	l, t, r, b := o.selClip()
	o.snapL, o.snapT, o.snapR, o.snapB = l, t, r, b
	o.snap = o.copyRegion(l, t, r, b)
	o.dirtyL, o.dirtyT, o.dirtyR, o.dirtyB = 0, 0, 0, 0
}

// restoreDirty: 把本笔已污染的包围盒恢复成落笔前的样子
func (o *overlayState) restoreDirty() {
	if o.snap == nil || o.bits == nil || o.dirtyR <= o.dirtyL || o.dirtyB <= o.dirtyT {
		return
	}
	l, t, r, b := o.dirtyL, o.dirtyT, o.dirtyR, o.dirtyB
	if l < o.snapL {
		l = o.snapL
	}
	if t < o.snapT {
		t = o.snapT
	}
	if r > o.snapR {
		r = o.snapR
	}
	if b > o.snapB {
		b = o.snapB
	}
	w := int(o.snapR - o.snapL)
	n := int(r-l) * 4
	if w <= 0 || n <= 0 {
		return
	}
	for y := t; y < b; y++ {
		si := (int(y-o.snapT)*w + int(l-o.snapL)) * 4
		di := (int(y-o.vy)*int(o.vw) + int(l-o.vx)) * 4
		if si < 0 || si+n > len(o.snap) || di < 0 || di+n > len(o.bits) {
			return
		}
		copy(o.bits[di:di+n], o.snap[si:si+n])
	}
}

// growDirty: 扩张本笔污染包围盒
func (o *overlayState) growDirty(l, t, r, b int32) {
	// 必须先归一化：往左上拖时当前点会小于起点（t > b / l > r），
	// 不归一化算出来的包围盒是"夹在两点之间的一条窄带"，上半截永远恢复不到，
	// 于是每移动一次就留下一条完整的预览线（拖动时出现一堆线）。
	if l > r {
		l, r = r, l
	}
	if t > b {
		t, b = b, t
	}
	const pad = int32(24) // 覆盖笔宽与箭头头部
	l, t, r, b = l-pad, t-pad, r+pad, b+pad
	if o.dirtyR <= o.dirtyL || o.dirtyB <= o.dirtyT {
		o.dirtyL, o.dirtyT, o.dirtyR, o.dirtyB = l, t, r, b
		return
	}
	if l < o.dirtyL {
		o.dirtyL = l
	}
	if t < o.dirtyT {
		o.dirtyT = t
	}
	if r > o.dirtyR {
		o.dirtyR = r
	}
	if b > o.dirtyB {
		o.dirtyB = b
	}
}

// pushUndo: 笔画结束，把「落笔前」的包围盒像素压栈
func (o *overlayState) pushUndo() {
	if o.snap == nil {
		return
	}
	l, t, r, b := o.dirtyL, o.dirtyT, o.dirtyR, o.dirtyB
	if l < o.snapL {
		l = o.snapL
	}
	if t < o.snapT {
		t = o.snapT
	}
	if r > o.snapR {
		r = o.snapR
	}
	if b > o.snapB {
		b = o.snapB
	}
	if r <= l || b <= t {
		return
	}
	w := int(o.snapR - o.snapL)
	h := int(b - t)
	rowBytes := int(r-l) * 4
	if w <= 0 || h <= 0 || rowBytes <= 0 {
		return
	}
	px := make([]byte, rowBytes*h)
	for y := 0; y < h; y++ {
		si := ((int(t-o.snapT)+y)*w + int(l-o.snapL)) * 4
		if si < 0 || si+rowBytes > len(o.snap) {
			return
		}
		copy(px[y*rowBytes:(y+1)*rowBytes], o.snap[si:si+rowBytes])
	}
	o.undo = append(o.undo, ovUndo{l: l, t: t, r: r, b: b, px: px})
	if len(o.undo) > ovUndoMax {
		o.undo = o.undo[1:]
	}
}

func (o *overlayState) doUndo() {
	o.commitText()
	if len(o.undo) == 0 {
		return
	}
	u := o.undo[len(o.undo)-1]
	o.undo = o.undo[:len(o.undo)-1]
	o.restoreRegion(u.l, u.t, u.r, u.b, u.px)
	o.invalidateSel()
}

/* ---------------- 笔画生命周期 ---------------- */

// clampSel: 把屏幕坐标夹进选区
func (o *overlayState) clampSel(x, y int32) (int32, int32) {
	l, t, r, b := o.selClip()
	if x < l {
		x = l
	}
	if y < t {
		y = t
	}
	if x > r-1 {
		x = r - 1
	}
	if y > b-1 {
		y = b - 1
	}
	return x, y
}

func (o *overlayState) beginStroke(px, py int32) {
	o.commitText()
	o.takeSnap()
	px, py = o.clampSel(px, py)
	if o.tool == mkText {
		o.textMode = true
		o.textBuf = nil
		o.textX, o.textY = px, py
		o.invalidateSel()
		return
	}
	o.drawing = true
	o.asx, o.asy = px, py
	o.acx, o.acy = px, py
	if o.tool == mkPen {
		o.drawDot(px, py)
		o.growDirty(px, py, px, py)
	}
	o.invalidateSel()
}

func (o *overlayState) moveStroke(px, py int32) {
	if !o.drawing {
		return
	}
	px, py = o.clampSel(px, py)
	if px == o.acx && py == o.acy {
		return
	}
	if o.tool == mkPen {
		o.drawLine(o.acx, o.acy, px, py)
		o.growDirty(o.acx, o.acy, px, py)
		o.acx, o.acy = px, py
		o.invalidateSel()
		return
	}
	o.restoreDirty()
	o.acx, o.acy = px, py
	o.drawShapePreview()
	o.growDirty(o.asx, o.asy, px, py)
	o.invalidateSel()
}

func (o *overlayState) endStroke(px, py int32) {
	if !o.drawing {
		return
	}
	o.drawing = false
	px, py = o.clampSel(px, py)
	if o.tool == mkPen {
		o.drawLine(o.acx, o.acy, px, py)
		o.growDirty(o.acx, o.acy, px, py)
	} else {
		o.restoreDirty()
		o.acx, o.acy = px, py
		switch o.tool {
		case mkLine:
			o.drawLine(o.asx, o.asy, px, py)
		case mkRect:
			o.drawRectC(o.asx, o.asy, px, py)
		case mkEllipse:
			o.drawEllipseC(o.asx, o.asy, px, py)
		case mkArrow:
			o.drawArrow(o.asx, o.asy, px, py)
		case mkMosaic:
			o.applyMosaic(o.asx, o.asy, px, py)
		}
		o.growDirty(o.asx, o.asy, px, py)
	}
	o.pushUndo()
	o.invalidateSel()
}

/* ---------------- 文字 ---------------- */

func (o *overlayState) commitText() {
	if !o.textMode {
		return
	}
	o.textMode = false
	if len(o.textBuf) > 0 {
		o.pushUndo()
	} else if o.snap != nil {
		o.restoreDirty()
	}
	o.textBuf = nil
	o.invalidateSel()
}

func (o *overlayState) onChar(c rune) {
	if !o.textMode {
		return
	}
	if c == 8 {
		if len(o.textBuf) > 0 {
			o.textBuf = o.textBuf[:len(o.textBuf)-1]
		}
	} else if c >= 32 {
		o.textBuf = append(o.textBuf, c)
	} else {
		return
	}
	o.restoreDirty()
	if len(o.textBuf) > 0 {
		o.drawTextToCanvas(o.textX, o.textY, string(o.textBuf))
		// 文字宽度按字符数估算，足以覆盖重绘范围
		w := int32(len(o.textBuf))*26 + 40
		o.growDirty(o.textX, o.textY, o.textX+w, o.textY+34)
	}
	o.invalidateSel()
}

func (o *overlayState) cancelText() {
	if !o.textMode {
		return
	}
	o.textMode = false
	o.textBuf = nil
	o.restoreDirty()
	o.invalidateSel()
}
