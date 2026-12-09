//go:build windows

// clip_win.go - Windows 平台剪贴板读写（供剪贴板同步使用）
package core

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/lxn/win"
)

var (
	k32               = syscall.NewLazyDLL("kernel32.dll")
	u32               = syscall.NewLazyDLL("user32.dll")
	procGlobalSize    = k32.NewProc("GlobalSize")
	procRegClipFormat = u32.NewProc("RegisterClipboardFormatW")
)

// openClipboardRetry: 剪贴板被其他窗口短暂占用时重试，降低偶发"复制失败"。
// 调用方已持有 ClipboardMu，此处仅处理进程外其他程序的占用。
func openClipboardRetry() bool {
	for i := 0; i < 20; i++ {
		if win.OpenClipboard(0) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func globalSize(h win.HGLOBAL) uintptr {
	r, _, _ := procGlobalSize.Call(uintptr(h))
	return r
}

// ClipboardRead: 读本机剪贴板，图片优先，其次文本。
func ClipboardRead() ClipReadResult {
	ClipboardMu.Lock()
	defer ClipboardMu.Unlock()
	return clipboardReadLocked()
}

func clipboardReadLocked() ClipReadResult {
	// 先试图片（PNG / DIB）
	if pngBytes, ok := readClipPNG(); ok {
		return ClipReadResult{Kind: "image", Data: pngBytes, Ok: true}
	}
	// 再试文本
	if txt, ok := readClipText(); ok {
		return ClipReadResult{Kind: "text", Data: []byte(txt), Ok: true}
	}
	return ClipReadResult{}
}

// ClipboardWrite: 写本机剪贴板。
func ClipboardWrite(kind string, data []byte) error {
	ClipboardMu.Lock()
	defer ClipboardMu.Unlock()
	return clipboardWriteLocked(kind, data)
}

func clipboardWriteLocked(kind string, data []byte) error {
	if kind == "image" {
		return writeClipPNG(data)
	}
	return writeClipText(string(data))
}

/* ---------------- 文本 ---------------- */

func readClipText() (string, bool) {
	if !openClipboardRetry() {
		return "", false
	}
	defer win.CloseClipboard()
	if !win.IsClipboardFormatAvailable(win.CF_UNICODETEXT) {
		return "", false
	}
	h := win.GetClipboardData(win.CF_UNICODETEXT)
	if h == 0 {
		return "", false
	}
	p := win.GlobalLock(win.HGLOBAL(h))
	if p == nil {
		return "", false
	}
	defer win.GlobalUnlock(win.HGLOBAL(h))
	n := int(globalSize(win.HGLOBAL(h)))
	if n <= 0 || n%2 != 0 {
		return "", false
	}
	u := unsafe.Slice((*uint16)(p), n/2)
	// 去掉结尾 NUL
	if len(u) > 0 && u[len(u)-1] == 0 {
		u = u[:len(u)-1]
	}
	return string(utf16.Decode(u)), true
}

func writeClipText(s string) error {
	// 关键：先把数据完整准备好，确认分配/填充全部成功，再打开并清空剪贴板写入。
	// 绝不能先 EmptyClipboard 再分配——那样一旦中途失败，本机剪贴板就被留空，
	// 用户表现为"复制的东西全没了，粘贴是空的"。
	u := utf16.Encode([]rune(s))
	u = append(u, 0) // NUL 结尾
	n := len(u) * 2
	hg := win.GlobalAlloc(win.GMEM_MOVEABLE, uintptr(n))
	if hg == 0 {
		return errClipboardAlloc
	}
	p := win.GlobalLock(hg)
	if p == nil {
		win.GlobalFree(hg)
		return errClipboardAlloc
	}
	copy(unsafe.Slice((*uint16)(p), len(u)), u)
	win.GlobalUnlock(hg)

	if !openClipboardRetry() {
		win.GlobalFree(hg)
		return errClipboardOpen
	}
	defer win.CloseClipboard()
	win.EmptyClipboard()
	if win.SetClipboardData(win.CF_UNICODETEXT, win.HANDLE(hg)) == 0 {
		win.GlobalFree(hg)
		return errClipboardSet
	}
	return nil
}

/* ---------------- 图片 ---------------- */

func writeClipPNG(pngBytes []byte) error {
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		return err
	}

	// 同样先备好两种格式的数据句柄，全部就绪后才清空剪贴板写入。
	// 若解码或内存分配阶段就失败，绝不触碰本机剪贴板。
	pngFmt := registerClipFormat("PNG")
	var hPNG win.HGLOBAL
	if pngFmt != 0 {
		hPNG = globalFromBytes(pngBytes)
	}
	var hDIB win.HGLOBAL
	if bgra, w, h, ok := imageToBGRA(img); ok {
		hDIB = dibFromBGRA(bgra, w, h)
	}
	if hPNG == 0 && hDIB == 0 {
		return errClipboardAlloc
	}

	if !openClipboardRetry() {
		if hPNG != 0 {
			win.GlobalFree(hPNG)
		}
		if hDIB != 0 {
			win.GlobalFree(hDIB)
		}
		return errClipboardOpen
	}
	defer win.CloseClipboard()
	win.EmptyClipboard()

	// 检查写入结果：只要有一个格式成功即视为成功（保留兼容性）。
	// 不能像以前那样忽略返回值——否则全失败时空剪贴板还被记成"成功"。
	ok := false
	if hPNG != 0 {
		if win.SetClipboardData(pngFmt, win.HANDLE(hPNG)) != 0 {
			ok = true
		} else {
			win.GlobalFree(hPNG)
		}
	}
	if hDIB != 0 {
		if win.SetClipboardData(win.CF_DIB, win.HANDLE(hDIB)) != 0 {
			ok = true
		} else {
			win.GlobalFree(hDIB)
		}
	}
	if !ok {
		return errClipboardSet
	}
	return nil
}

// readClipPNG: 优先读 PNG 格式，其次 DIB 转 PNG。
func readClipPNG() ([]byte, bool) {
	if !openClipboardRetry() {
		return nil, false
	}
	defer win.CloseClipboard()

	pngFmt := registerClipFormat("PNG")
	if pngFmt != 0 && win.IsClipboardFormatAvailable(pngFmt) {
		if b, ok := clipboardBytes(pngFmt); ok {
			if _, err := png.Decode(bytes.NewReader(b)); err == nil {
				return b, true
			}
		}
	}
	for _, cf := range []uint32{win.CF_DIBV5, win.CF_DIB} {
		if !win.IsClipboardFormatAvailable(cf) {
			continue
		}
		if img, ok := clipDIBToImage(cf); ok {
			var buf bytes.Buffer
			if png.Encode(&buf, img) == nil {
				return buf.Bytes(), true
			}
		}
	}
	return nil, false
}

func globalFromBytes(b []byte) win.HGLOBAL {
	hg := win.GlobalAlloc(win.GMEM_MOVEABLE, uintptr(len(b)))
	if hg == 0 {
		return 0
	}
	p := win.GlobalLock(hg)
	if p == nil {
		win.GlobalFree(hg)
		return 0
	}
	copy(unsafe.Slice((*byte)(p), len(b)), b)
	win.GlobalUnlock(hg)
	return hg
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
	n := int(globalSize(win.HGLOBAL(h)))
	if n <= 0 {
		return nil, false
	}
	return append([]byte(nil), unsafe.Slice((*byte)(p), n)...), true
}

func dibFromBGRA(bgra []byte, w, h int) win.HGLOBAL {
	const headerSize = 40
	total := headerSize + len(bgra)
	hg := win.GlobalAlloc(win.GMEM_MOVEABLE, uintptr(total))
	if hg == 0 {
		return 0
	}
	p := win.GlobalLock(hg)
	if p == nil {
		win.GlobalFree(hg)
		return 0
	}
	defer win.GlobalUnlock(hg)
	buf := unsafe.Slice((*byte)(p), total)
	binary.LittleEndian.PutUint32(buf[0:], 40)
	binary.LittleEndian.PutUint32(buf[4:], uint32(w))
	binary.LittleEndian.PutUint32(buf[8:], uint32(-h)) // top-down
	binary.LittleEndian.PutUint16(buf[12:], 1)
	binary.LittleEndian.PutUint16(buf[14:], 32)
	binary.LittleEndian.PutUint32(buf[16:], 0) // BI_RGB
	binary.LittleEndian.PutUint32(buf[20:], uint32(len(bgra)))
	copy(buf[headerSize:], bgra)
	return hg
}

// clipDIBToImage: 解析剪贴板 DIB（32/24bpp BI_RGB 或 BI_BITFIELDS）为 image.Image。
func clipDIBToImage(cf uint32) (image.Image, bool) {
	h := win.GetClipboardData(cf)
	if h == 0 {
		return nil, false
	}
	p := win.GlobalLock(win.HGLOBAL(h))
	if p == nil {
		return nil, false
	}
	defer win.GlobalUnlock(win.HGLOBAL(h))
	n := int(globalSize(win.HGLOBAL(h)))
	if n < 40 {
		return nil, false
	}
	buf := unsafe.Slice((*byte)(p), n)

	biSize := int(binary.LittleEndian.Uint32(buf[0:]))
	bw := int(int32(binary.LittleEndian.Uint32(buf[4:])))
	bh := int(int32(binary.LittleEndian.Uint32(buf[8:])))
	bpp := binary.LittleEndian.Uint16(buf[14:])
	compress := binary.LittleEndian.Uint32(buf[16:])
	if bw <= 0 || bh == 0 || n <= biSize || bw*bh > 1<<26 {
		return nil, false
	}
	height := bh
	topDown := bh < 0
	if topDown {
		height = -bh
	}

	var rMask, gMask, bMask uint32
	switch {
	case compress == 3 && biSize+12 <= n: // BI_BITFIELDS
		rMask = binary.LittleEndian.Uint32(buf[biSize:])
		gMask = binary.LittleEndian.Uint32(buf[biSize+4:])
		bMask = binary.LittleEndian.Uint32(buf[biSize+8:])
	case compress == 0:
		rMask, gMask, bMask = 0x00FF0000, 0x0000FF00, 0x000000FF
	default:
		return nil, false
	}

	pixels := buf[biSize:]
	bgra, w, hh, ok := dibPixelsToBGRA(pixels, bw, height, int(bpp), rMask, gMask, bMask, topDown)
	if !ok {
		return nil, false
	}
	_ = w
	_ = hh
	// BGRA → NRGBA
	img := image.NewNRGBA(image.Rect(0, 0, bw, height))
	for i := 0; i < bw*height; i++ {
		o := i * 4
		img.Pix[i*4+0] = bgra[o+2] // R
		img.Pix[i*4+1] = bgra[o+1] // G
		img.Pix[i*4+2] = bgra[o+0] // B
		img.Pix[i*4+3] = bgra[o+3] // A
	}
	return img, true
}

func dibPixelsToBGRA(px []byte, w, h, bpp int, rMask, gMask, bMask uint32, topDown bool) ([]byte, int, int, bool) {
	if w <= 0 || h <= 0 || w*h > 1<<26 {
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
			r := maskShift(v, rMask)
			g := maskShift(v, gMask)
			b := maskShift(v, bMask)
			o := i * 4
			out[o], out[o+1], out[o+2], out[o+3] = uint8(expandBits(b, bMask)), uint8(expandBits(g, gMask)), uint8(expandBits(r, rMask)), 255
		}
	case 24:
		stride := (w*3 + 3) / 4 * 4
		if len(px) < stride*h {
			return nil, 0, 0, false
		}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				i := y*stride + x*3
				o := (y*w + x) * 4
				out[o], out[o+1], out[o+2], out[o+3] = px[i+2], px[i+1], px[i], 255
			}
		}
	default:
		return nil, 0, 0, false
	}
	if !topDown {
		row := w * 4
		tmp := make([]byte, row)
		for y := 0; y < h/2; y++ {
			a := y * row
			b := (h - 1 - y) * row
			copy(tmp, out[a:a+row])
			copy(out[a:a+row], out[b:b+row])
			copy(out[b:b+row], tmp)
		}
	}
	return out, w, h, true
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

func imageToBGRA(img image.Image) ([]byte, int, int, bool) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || w*h > 1<<26 {
		return nil, 0, 0, false
	}
	out := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bb, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			o := (y*w + x) * 4
			out[o] = uint8(bb >> 8)
			out[o+1] = uint8(g >> 8)
			out[o+2] = uint8(r >> 8)
			out[o+3] = uint8(a >> 8)
		}
	}
	return out, w, h, true
}

func registerClipFormat(name string) uint32 {
	u, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	r, _, _ := procRegClipFormat.Call(uintptr(unsafe.Pointer(u)))
	return uint32(r)
}

var (
	errClipboardOpen  = &clipErr{"无法打开剪贴板"}
	errClipboardAlloc = &clipErr{"剪贴板内存分配失败"}
	errClipboardSet   = &clipErr{"写入剪贴板失败"}
)

type clipErr struct{ s string }

func (e *clipErr) Error() string { return e.s }
