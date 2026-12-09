//go:build windows

// 剪贴板图片读写：CF_DIB/CF_DIBV5/PNG 格式
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"syscall"
	"time"
	"unsafe"

	"etf/core"
	"github.com/lxn/win"
)

// openClipboardRetry: 剪贴板被其他窗口短暂占用时重试，降低"复制失败"概率。
func openClipboardRetry(hwnd win.HWND) bool {
	for i := 0; i < 20; i++ {
		if win.OpenClipboard(hwnd) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

// setClipboardDIB: 把 BGRA 像素写入剪贴板（截图复制用）
//
// 关键：必须同时写 PNG 注册格式 + CF_DIB，与剪贴板同步路径保持一致。
// 只写 CF_DIB 时，微信/浏览器/多数办公软件粘贴会显示空白（它们优先读 PNG）。
// 这里把 BGRA 编码为 PNG 后交给 core.ClipboardWrite 统一处理——它内部持有
// core.ClipboardMu（串行化 GUI 与后台同步），并原子地写入 PNG + CF_DIB 双格式。
func setClipboardDIB(hwnd win.HWND, bgra []byte, w, h int) bool {
	img := bgraToRGBA(bgra, w, h)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return false
	}
	return core.ClipboardWrite("image", buf.Bytes()) == nil
}

// readClipboardImage: 从剪贴板读图片，返回 BGRA 像素
func readClipboardImage() (bgra []byte, w, h int, ok bool) {
	core.ClipboardMu.Lock()
	defer core.ClipboardMu.Unlock()
	if !openClipboardRetry(0) {
		return nil, 0, 0, false
	}
	defer win.CloseClipboard()

	// 1. PNG 格式（浏览器/聊天软件复制图片常见）
	pngFmt := hfRegisterClipboardFormat(utf16Str("PNG"))
	if pngFmt != 0 && win.IsClipboardFormatAvailable(pngFmt) {
		if data, got := clipboardBytes(pngFmt); got {
			if img, err := png.Decode(bytes.NewReader(data)); err == nil {
				return imageToBGRA(img)
			}
		}
	}
	// 2. CF_DIBV5 / CF_DIB
	for _, cf := range []uint32{hfCF_DIBV5, win.CF_DIB} {
		if !win.IsClipboardFormatAvailable(cf) {
			continue
		}
		if b, bw, bh, got := clipboardDIB(cf); got {
			return b, bw, bh, true
		}
	}
	return nil, 0, 0, false
}

func clipboardBytes(cf uint32) ([]byte, bool) {
	h := win.GetClipboardData(cf)
	if h == 0 {
		return nil, false
	}
	p := win.GlobalLock(win.HGLOBAL(h))
	if p == nil {
		return nil, false
	}
	defer win.GlobalUnlock(win.HGLOBAL(h))
	n := int(hfGlobalSize(win.HGLOBAL(h)))
	if n <= 0 {
		return nil, false
	}
	data := make([]byte, n)
	copy(data, (*[1 << 30]byte)(unsafe.Pointer(p))[:n])
	return data, true
}

// clipboardDIB: 解析 CF_DIB（32bpp BI_RGB / BI_BITFIELDS、24bpp BI_RGB）
func clipboardDIB(cf uint32) ([]byte, int, int, bool) {
	h := win.GetClipboardData(cf)
	if h == 0 {
		return nil, 0, 0, false
	}
	p := win.GlobalLock(win.HGLOBAL(h))
	if p == nil {
		return nil, 0, 0, false
	}
	defer win.GlobalUnlock(win.HGLOBAL(h))
	n := int(hfGlobalSize(win.HGLOBAL(h)))
	if n < 40 {
		return nil, 0, 0, false
	}
	buf := (*[1 << 30]byte)(unsafe.Pointer(p))[:n]

	biSize := int(binary.LittleEndian.Uint32(buf[0:]))
	bw := int(int32(binary.LittleEndian.Uint32(buf[4:])))
	bh := int(int32(binary.LittleEndian.Uint32(buf[8:])))
	bpp := binary.LittleEndian.Uint16(buf[14:])
	compress := binary.LittleEndian.Uint32(buf[16:])
	if bw <= 0 || bh == 0 || n <= biSize {
		return nil, 0, 0, false
	}
	height := bh
	topDown := false
	if bh < 0 {
		topDown = true
		height = -bh
	}

	var rMask, gMask, bMask uint32
	switch {
	case compress == 3 && len(buf) >= biSize+12: // BI_BITFIELDS
		rMask = binary.LittleEndian.Uint32(buf[biSize:])
		gMask = binary.LittleEndian.Uint32(buf[biSize+4:])
		bMask = binary.LittleEndian.Uint32(buf[biSize+8:])
	case compress == 0:
		rMask, gMask, bMask = 0x00FF0000, 0x0000FF00, 0x000000FF
	default:
		return nil, 0, 0, false
	}

	pixels := buf[biSize:]
	return dibPixelsToBGRA(pixels, bw, height, int(bpp), rMask, gMask, bMask, topDown)
}

func dibPixelsToBGRA(px []byte, w, h, bpp int, rMask, gMask, bMask uint32, topDown bool) ([]byte, int, int, bool) {
	if w <= 0 || h <= 0 || w*h > 1<<26 { // 防御超大图
		return nil, 0, 0, false
	}
	out := make([]byte, w*h*4)
	switch bpp {
	case 32:
		if len(px) < w*h*4 {
			return nil, 0, 0, false
		}
		for i := 0; i < w*h; i++ {
			v := binary.LittleEndian.Uint32(px[i*4:])
			r, g, b := unpackMask(v, rMask, gMask, bMask)
			o := i * 4
			out[o], out[o+1], out[o+2], out[o+3] = byte(b), byte(g), byte(r), 255
		}
	case 24:
		stride := (w*3 + 3) / 4 * 4
		if len(px) < stride*h {
			return nil, 0, 0, false
		}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				i := y*stride + x*3
				o := y*w*4 + x*4
				out[o], out[o+1], out[o+2], out[o+3] = px[i+2], px[i+1], px[i], 255
			}
		}
	default:
		return nil, 0, 0, false
	}
	// DIB 默认 bottom-up；biHeight 为负时是 top-down，无需翻转
	if !topDown {
		flipRowsBGRA(out, w, h)
	}
	return out, w, h, true
}

func flipRowsBGRA(bgra []byte, w, h int) {
	row := w * 4
	tmp := make([]byte, row)
	for y := 0; y < h/2; y++ {
		a := y * row
		b := (h - 1 - y) * row
		copy(tmp, bgra[a:a+row])
		copy(bgra[a:a+row], bgra[b:b+row])
		copy(bgra[b:b+row], tmp)
	}
}

func unpackMask(v, rMask, gMask, bMask uint32) (r, g, b uint32) {
	r = maskShift(v, rMask)
	g = maskShift(v, gMask)
	b = maskShift(v, bMask)
	// 扩展到 8 位（如 565/555 格式）
	return expandBits(r, rMask), expandBits(g, gMask), expandBits(b, bMask)
}

func maskShift(v, mask uint32) uint32 {
	if mask == 0 {
		return 0
	}
	shift := uint32(0)
	for mask&1 == 0 {
		mask >>= 1
		shift++
	}
	return (v >> shift) & mask
}

func expandBits(v, mask uint32) uint32 {
	if mask == 0 {
		return 0
	}
	bits := 0
	for mask>>uint(bits)&1 == 1 {
		bits++
	}
	if bits == 0 || bits >= 8 {
		return v
	}
	return v << uint(8-bits)
}

// imageToBGRA: 任意 image.Image → 预乘 BGRA
func imageToBGRA(img image.Image) ([]byte, int, int, bool) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || w*h > 1<<26 {
		return nil, 0, 0, false
	}
	out := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bb, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA() // 0..65535 已预乘
			o := (y*w + x) * 4
			out[o] = byte(bb >> 8)
			out[o+1] = byte(g >> 8)
			out[o+2] = byte(r >> 8)
			out[o+3] = byte(a >> 8)
		}
	}
	return out, w, h, true
}

func utf16Str(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}
