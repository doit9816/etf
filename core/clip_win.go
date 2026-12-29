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
		if win.OpenClipboard(clipWorker.hwnd) {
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

const (
	// maxClipBytes: 剪贴板单块数据的硬上限。
	// GlobalSize 的返回值不可信——它只反映句柄声称的大小，可能远大于真实分配，
	// 也可能因为句柄不是标准 HGLOBAL 而返回无意义的值。不设上限就等于把
	// 一个外部进程提供的数字直接喂给 unsafe.Slice / make，越界读随之发生。
	// 256MB 足以容纳 8K 截图的未压缩数据。
	maxClipBytes = 256 << 20

	// maxDIBPixels: 单张 DIB 的像素数上限（8192×8192）。
	// 配合 maxClipBytes 一起限幅：w*h*4 在 int64 上不会溢出，make 也最多 256MB。
	maxDIBPixels = 1 << 26

	// minDIBHeader: BITMAPINFOHEADER 长度
	minDIBHeader = 40
)

// clipLockedBytes: 把剪贴板某个格式的数据整块拷成 Go 自有内存。
//
// 这是本文件里唯一允许触碰外部内存的地方，且只做「按 GlobalSize 声明的长度
// 整块拷贝」这一件事。所有解析（DIB 头、像素、UTF-16）都在返回的 Go 切片上进行，
// 不再出现指向 GlobalLock 内存的 slice——那样一旦长度不可信就是越界读，
// 而且解锁后切片仍然悬垂。
//
// 调用方必须已持有 ClipboardMu 且已 OpenClipboard。
func clipLockedBytes(cf uint32) ([]byte, bool) {
	h := win.GetClipboardData(cf)
	if h == 0 {
		return nil, false
	}
	p := win.GlobalLock(win.HGLOBAL(h))
	if p == nil {
		return nil, false
	}
	defer win.GlobalUnlock(win.HGLOBAL(h))

	sz := globalSize(win.HGLOBAL(h))
	// 0 = GlobalSize 失败；超限 = 声明值不可信。两种情况都放弃，绝不猜。
	if sz == 0 || sz > maxClipBytes {
		return nil, false
	}
	n := int(sz)
	out := make([]byte, n)
	copy(out, unsafe.Slice((*byte)(p), n))
	return out, true
}

// ClipboardReadImageBGRA: 读本机剪贴板里的图片，返回预乘 BGRA 像素。
// 供 GUI（截图/贴图）使用，与剪贴板同步共用同一份解析与同一把锁，
// 避免两套 DIB 解析逻辑各自演进、校验不一致。
func ClipboardReadImageBGRA() (pixels []byte, width, height int, ok bool) {
	runClipboard(func() { pixels, width, height, ok = readImageLocked() })
	return
}

func readImageLocked() ([]byte, int, int, bool) {
	if !openClipboardRetry() {
		return nil, 0, 0, false
	}
	defer win.CloseClipboard()

	// 1. PNG 格式（浏览器/聊天软件复制图片常见）
	pngFmt := registerClipFormat("PNG")
	if pngFmt != 0 && win.IsClipboardFormatAvailable(pngFmt) {
		if b, ok := clipLockedBytes(pngFmt); ok {
			if img, err := png.Decode(bytes.NewReader(b)); err == nil {
				return imageToBGRA(img)
			}
		}
	}
	// 2. CF_DIBV5 / CF_DIB
	for _, cf := range []uint32{win.CF_DIBV5, win.CF_DIB} {
		if !win.IsClipboardFormatAvailable(cf) {
			continue
		}
		if raw, ok := clipLockedBytes(cf); ok {
			if bgra, w, h, ok := parseDIB(raw); ok {
				return bgra, w, h, true
			}
		}
	}
	return nil, 0, 0, false
}

// ClipboardRead: 读本机剪贴板，图片优先，其次文本。
func ClipboardRead() (result ClipReadResult) {
	runClipboard(func() { result = clipboardReadLocked() })
	return
}

func clipboardReadLocked() ClipReadResult {
	if win.IsClipboardFormatAvailable(win.CF_HDROP) {
		if !openClipboardRetry() {
			return ClipReadResult{}
		}
		defer win.CloseClipboard()
		h := win.HDROP(win.GetClipboardData(win.CF_HDROP))
		n := win.DragQueryFile(h, 0xffffffff, nil, 0)
		if n == 0 || n > 4096 {
			return ClipReadResult{}
		}
		var paths []string
		for i := uint(0); i < n; i++ {
			size := win.DragQueryFile(h, i, nil, 0)
			if size == 0 || size > 32767 {
				return ClipReadResult{}
			}
			buf := make([]uint16, size+1)
			if win.DragQueryFile(h, i, &buf[0], size+1) != size {
				return ClipReadResult{}
			}
			paths = append(paths, syscall.UTF16ToString(buf))
		}
		r := clipPaths(paths)
		r.Revision = uint64(clipSequence())
		return r
	}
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
	var err error
	if !runClipboard(func() { err = clipboardWriteLocked(kind, data) }) {
		return errClipboardOpen
	}
	return err
}

func clipboardWriteLocked(kind string, data []byte) error {
	if kind == "files" {
		paths, e := decodeClipPaths(data)
		if e != nil {
			return e
		}
		// DROPFILES, pFiles=20 and fWide=TRUE, followed by a double-NUL terminated list.
		u := []uint16{20, 0, 0, 0, 0, 0, 0, 0, 1, 0}
		for _, path := range paths {
			u = append(u, utf16.Encode([]rune(path))...)
			u = append(u, 0)
		}
		return setClipWords(win.CF_HDROP, append(u, 0))
	}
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
	raw, ok := clipLockedBytes(win.CF_UNICODETEXT)
	if !ok || len(raw) < 2 || len(raw)%2 != 0 {
		return "", false
	}
	u := make([]uint16, len(raw)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(raw[i*2:])
	}
	// 按 NUL 截断，而不是信任 GlobalSize 声明的长度恰好等于字符串长度。
	for i, v := range u {
		if v == 0 {
			u = u[:i]
			break
		}
	}
	return string(utf16.Decode(u)), true
}

func writeClipText(s string) error {
	// 关键：先把数据完整准备好，确认分配/填充全部成功，再打开并清空剪贴板写入。
	// 绝不能先 EmptyClipboard 再分配——那样一旦中途失败，本机剪贴板就被留空，
	// 用户表现为"复制的东西全没了，粘贴是空的"。
	u := utf16.Encode([]rune(s))
	u = append(u, 0) // NUL 结尾
	return setClipWords(win.CF_UNICODETEXT, u)
}
func setClipWords(format uint32, u []uint16) error {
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
	if !win.EmptyClipboard() {
		win.GlobalFree(hg)
		return errClipboardSet
	}
	if win.SetClipboardData(format, win.HANDLE(hg)) == 0 {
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
	if !win.EmptyClipboard() {
		if hPNG != 0 {
			win.GlobalFree(hPNG)
		}
		if hDIB != 0 {
			win.GlobalFree(hDIB)
		}
		return errClipboardSet
	}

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
	// 仅在复制原始字节时占用系统剪贴板，解码和压缩期间允许其他程序复制。
	readFormat := func(cf uint32) ([]byte, bool) {
		if !win.IsClipboardFormatAvailable(cf) || !openClipboardRetry() {
			return nil, false
		}
		defer win.CloseClipboard()
		return clipLockedBytes(cf)
	}
	pngFmt := registerClipFormat("PNG")
	if pngFmt != 0 && win.IsClipboardFormatAvailable(pngFmt) {
		if b, ok := readFormat(pngFmt); ok {
			if _, err := png.Decode(bytes.NewReader(b)); err == nil {
				return b, true
			}
		}
	}
	for _, cf := range []uint32{win.CF_DIBV5, win.CF_DIB} {
		raw, ok := readFormat(cf)
		if !ok {
			continue
		}
		if img, ok := clipDIBToImage(raw); ok {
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

// dibFromBGRA: 把 BGRA 像素打包成 CF_DIB 句柄（40 字节头 + 像素）。
func dibFromBGRA(bgra []byte, w, h int) win.HGLOBAL {
	const headerSize = 40
	// 像素数必须与实际数据长度严格一致，否则 copy 会越界或留下未初始化尾部。
	if w <= 0 || h <= 0 || len(bgra) != w*h*4 {
		return 0
	}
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

// parseDIB: 从 CF_DIB / CF_DIBV5 原始字节解析出 BGRA 像素。
//
// 入参必须是已经拷成 Go 自有内存的切片（见 clipLockedBytes）。这里所有字段
// 都当作不可信输入逐项校验：头长度、宽高、位深、压缩方式、像素区实际长度。
// 任何一项不满足就放弃返回 false，绝不用「大概够」的长度去索引。
func parseDIB(raw []byte) (bgra []byte, w, h int, ok bool) {
	if len(raw) < minDIBHeader {
		return nil, 0, 0, false
	}
	biSize := int(binary.LittleEndian.Uint32(raw[0:]))
	// biSize 必须落在 [40, len(raw))：小于 40 不是合法头，大于等于长度则没有像素区。
	// 注意不能用 biSize 直接切片——它是外部给的数。
	if biSize < minDIBHeader || biSize >= len(raw) {
		return nil, 0, 0, false
	}
	bw := int(int32(binary.LittleEndian.Uint32(raw[4:])))
	bh := int(int32(binary.LittleEndian.Uint32(raw[8:])))
	bpp := int(binary.LittleEndian.Uint16(raw[14:]))
	compress := binary.LittleEndian.Uint32(raw[16:])
	if bw <= 0 || bh == 0 {
		return nil, 0, 0, false
	}
	height := bh
	topDown := bh < 0
	if topDown {
		height = -bh
	}
	// 宽高各自先限幅，避免后面 w*h*4 溢出成负数绕过所有长度检查。
	if bw > maxDIBPixels || height > maxDIBPixels || bw*height > maxDIBPixels {
		return nil, 0, 0, false
	}
	if bpp != 24 && bpp != 32 {
		return nil, 0, 0, false
	}

	var rMask, gMask, bMask uint32
	// 掩码与像素区的位置取决于头长度，不能一律当作"紧跟头之后是掩码"：
	//   - BITMAPINFOHEADER（biSize == 40）：头里没有掩码字段，3 个 uint32 掩码
	//     紧跟在头之后，像素从 biSize+12 开始（CF_DIB 的常见布局）。
	//   - BITMAPV2/V4/V5（biSize > 40）：掩码就在头内部偏移 40/44/48 处，
	//     像素紧跟头，从 biSize 开始（CF_DIBV5 的布局）。
	// 以前统一用 raw[biSize:] 当像素区，BI_BITFIELDS 的 CF_DIB 会把掩码当像素读，
	// 颜色错乱；统一用 raw[biSize+12:] 则会让 CF_DIBV5 丢掉前 12 字节像素。
	pixOff := biSize
	switch compress {
	case 3: // BI_BITFIELDS
		maskOff := biSize
		if biSize == minDIBHeader {
			maskOff = biSize
			pixOff = biSize + 12
			if pixOff > len(raw) {
				return nil, 0, 0, false
			}
		} else {
			// 掩码在头内部，必须保证头确实足够长（V2=52，V4=108，V5=124）
			maskOff = minDIBHeader
			if biSize < minDIBHeader+12 {
				return nil, 0, 0, false
			}
		}
		rMask = binary.LittleEndian.Uint32(raw[maskOff:])
		gMask = binary.LittleEndian.Uint32(raw[maskOff+4:])
		bMask = binary.LittleEndian.Uint32(raw[maskOff+8:])
		// 掩码全 0 时 maskShift 会死循环，必须拒绝。
		if rMask == 0 || gMask == 0 || bMask == 0 {
			return nil, 0, 0, false
		}
	case 0: // BI_RGB
		rMask, gMask, bMask = 0x00FF0000, 0x0000FF00, 0x000000FF
	default: // RLE 等压缩格式不支持
		return nil, 0, 0, false
	}

	return dibPixelsToBGRA(raw[pixOff:], bw, height, bpp, rMask, gMask, bMask, topDown)
}

// clipDIBToImage 将已复制的 DIB 转成 image.Image。
func clipDIBToImage(raw []byte) (image.Image, bool) {
	bgra, bw, height, ok := parseDIB(raw)
	if !ok {
		return nil, false
	}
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
	// 单边限幅 + 乘积限幅：只判 w*h 时，w*h*4 / stride*h 仍可能溢出成负数，
	// 负数会让下面的 len(px) < need 校验恒为假，于是直接越界读。
	if w <= 0 || h <= 0 || w > maxDIBPixels || h > maxDIBPixels || w*h > maxDIBPixels {
		return nil, 0, 0, false
	}
	need := w * h * 4
	if need <= 0 || need > maxClipBytes {
		return nil, 0, 0, false
	}
	out := make([]byte, need)
	switch bpp {
	case 32:
		if len(px) < need {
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
		if stride <= 0 || stride*h <= 0 || len(px) < stride*h {
			return nil, 0, 0, false
		}
		// 24bpp DIB 每像素 3 字节，内存顺序就是 B,G,R（MSDN 规定）。
		// 输出是 BGRA，所以必须原样搬：out[o]=B、out[o+1]=G、out[o+2]=R。
		// 以前这里写成 px[i+2], px[i+1], px[i]，等于把 B 和 R 对调，
		// 读 24bpp 剪贴板图片会红蓝互换（32bpp 分支走掩码，没这个问题）。
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				i := y*stride + x*3
				o := (y*w + x) * 4
				out[o], out[o+1], out[o+2], out[o+3] = px[i], px[i+1], px[i+2], 255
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

// maskShift: 取出 mask 覆盖的位段。mask 来自剪贴板数据，必须防死循环。
func maskShift(v, mask uint32) uint32 {
	if mask == 0 {
		return 0
	}
	shift := uint32(0)
	for shift < 32 && mask&1 == 0 {
		mask >>= 1
		shift++
	}
	if shift >= 32 {
		return 0
	}
	return (v >> shift) & mask
}

// expandBits: 把不足 8 位的通道（如 565/555）左移扩展到 8 位。
func expandBits(v, mask uint32) uint32 {
	if mask == 0 {
		return 0
	}
	bits := 0
	for bits < 32 && mask>>uint(bits)&1 == 1 {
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
	// 单边也要限幅：只靠 w*h 判断的话，极端的宽高组合仍可能让后续乘法溢出。
	if w <= 0 || h <= 0 || w > 1<<14 || h > 1<<14 || w*h > 1<<26 {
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
