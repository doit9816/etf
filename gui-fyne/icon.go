// 托盘图标：运行时用代码画，避免依赖外部图片文件。
// · macOS 菜单栏图标用「模板图」（透明底 + 黑色字形，系统按深浅色自动反色）
// · 其他平台用彩色图标（蓝底渐变 + 白色双箭头），与 Windows 版一致
package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

type pt2 struct{ x, y float64 }

// trayIconTemplatePNG: macOS 菜单栏模板图标（32x32，透明底 + 黑色 ⇅）
func trayIconTemplatePNG() []byte {
	const size = 32
	const ss = 4
	n := size * ss
	img := image.NewRGBA(image.Rect(0, 0, n, n))

	black := color.RGBA{0x00, 0x00, 0x00, 0xFF}
	drawGlyphArrow(img, black, float64(ss), 10.5, true)
	drawGlyphArrow(img, black, float64(ss), 21.5, false)

	return encodePNG(downsample(img, ss))
}

// trayIconColorPNG: 彩色托盘图标（32x32，蓝底圆角 + 白色 ⇅）
func trayIconColorPNG() []byte {
	const size = 32
	const ss = 4
	n := size * ss
	img := image.NewRGBA(image.Rect(0, 0, n, n))

	top := color.RGBA{0x4F, 0x8D, 0xFF, 0xFF}
	bottom := color.RGBA{0x1D, 0x4E, 0xD8, 0xFF}
	radius := 7 * ss
	for y := 0; y < n; y++ {
		t := float64(y) / float64(n-1)
		c := lerpColor(top, bottom, t)
		for x := 0; x < n; x++ {
			if inRoundRect(x, y, n, radius) {
				img.SetRGBA(x, y, c)
			}
		}
	}

	white := color.RGBA{0xFF, 0xFF, 0xFF, 0xFF}
	drawGlyphArrow(img, white, float64(ss), 10.5, true)
	drawGlyphArrow(img, white, float64(ss), 21.5, false)

	return encodePNG(downsample(img, ss))
}

// drawGlyphArrow: 32x32 坐标系下画一支箭头（竖杆 + 三角头），up 决定朝向
func drawGlyphArrow(img *image.RGBA, c color.RGBA, s, cx float64, up bool) {
	const shaftW = 3.5
	const headW = 10.0
	const headH = 8.0

	if up {
		apexY := 4.5
		baseY := apexY + headH
		fillTriangle(img, c, s, pt2{cx, apexY}, pt2{cx - headW/2, baseY}, pt2{cx + headW/2, baseY})
		fillRect(img, c, s, cx-shaftW/2, baseY-1, cx+shaftW/2, 27.0)
		return
	}
	apexY := 27.5
	baseY := apexY - headH
	fillTriangle(img, c, s, pt2{cx - headW/2, baseY}, pt2{cx + headW/2, baseY}, pt2{cx, apexY})
	fillRect(img, c, s, cx-shaftW/2, 4.5, cx+shaftW/2, baseY+1)
}

func fillRect(img *image.RGBA, c color.RGBA, s, x0, y0, x1, y1 float64) {
	b := img.Bounds()
	for py := int(y0 * s); py < int(y1*s); py++ {
		if py < 0 || py >= b.Dy() {
			continue
		}
		for px := int(x0 * s); px < int(x1*s); px++ {
			if px < 0 || px >= b.Dx() {
				continue
			}
			img.SetRGBA(px, py, c)
		}
	}
}

func fillTriangle(img *image.RGBA, c color.RGBA, s float64, p1, p2, p3 pt2) {
	area := (p2.x-p1.x)*(p3.y-p1.y) - (p3.x-p1.x)*(p2.y-p1.y)
	if area == 0 {
		return
	}
	b := img.Bounds()
	minX := int(math.Floor(math.Min(p1.x, math.Min(p2.x, p3.x))) * s)
	maxX := int(math.Ceil(math.Max(p1.x, math.Max(p2.x, p3.x))) * s)
	minY := int(math.Floor(math.Min(p1.y, math.Min(p2.y, p3.y))) * s)
	maxY := int(math.Ceil(math.Max(p1.y, math.Max(p2.y, p3.y))) * s)
	for py := minY; py < maxY; py++ {
		if py < 0 || py >= b.Dy() {
			continue
		}
		y := (float64(py) + 0.5) / s
		for px := minX; px < maxX; px++ {
			if px < 0 || px >= b.Dx() {
				continue
			}
			x := (float64(px) + 0.5) / s
			w1 := ((p2.x-x)*(p3.y-y) - (p3.x-x)*(p2.y-y)) / area
			w2 := ((p3.x-x)*(p1.y-y) - (p1.x-x)*(p3.y-y)) / area
			w3 := 1 - w1 - w2
			if w1 >= 0 && w2 >= 0 && w3 >= 0 {
				img.SetRGBA(px, py, c)
			}
		}
	}
}

// inRoundRect: 圆角矩形判定（四角按圆处理）
func inRoundRect(x, y, n, r int) bool {
	if x < 0 || y < 0 || x >= n || y >= n {
		return false
	}
	var cx, cy int
	switch {
	case x < r && y < r:
		cx, cy = r, r
	case x >= n-r && y < r:
		cx, cy = n-r-1, r
	case x < r && y >= n-r:
		cx, cy = r, n-r-1
	case x >= n-r && y >= n-r:
		cx, cy = n-r-1, n-r-1
	default:
		return true
	}
	dx, dy := x-cx, y-cy
	return dx*dx+dy*dy <= r*r
}

func lerpColor(a, b color.RGBA, t float64) color.RGBA {
	mix := func(x, y uint8) uint8 {
		return uint8(float64(x) + (float64(y)-float64(x))*t)
	}
	return color.RGBA{mix(a.R, b.R), mix(a.G, b.G), mix(a.B, b.B), 0xFF}
}

// downsample: 盒式平均缩小（顺带得到边缘抗锯齿）
func downsample(src *image.RGBA, k int) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx()/k, b.Dy()/k
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, bl, a uint32
			for dy := 0; dy < k; dy++ {
				for dx := 0; dx < k; dx++ {
					c := src.RGBAAt(x*k+dx, y*k+dy)
					r += uint32(c.R)
					g += uint32(c.G)
					bl += uint32(c.B)
					a += uint32(c.A)
				}
			}
			cnt := uint32(k * k)
			dst.SetRGBA(x, y, color.RGBA{uint8(r / cnt), uint8(g / cnt), uint8(bl / cnt), uint8(a / cnt)})
		}
	}
	return dst
}

func encodePNG(img image.Image) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	return buf.Bytes()
}
