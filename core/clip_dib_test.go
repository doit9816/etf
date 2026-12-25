//go:build windows

package core

import (
	"encoding/binary"
	"testing"
)

// makeDIB: 构造一个最小合法 DIB（BI_RGB，32bpp），像素区长度 = w*h*4。
func makeDIB(w, h int, bpp uint16, compress uint32) []byte {
	const hdr = 40
	rowBytes := w * 4
	if bpp == 24 {
		rowBytes = (w*3 + 3) / 4 * 4
	}
	buf := make([]byte, hdr+rowBytes*absInt(h))
	binary.LittleEndian.PutUint32(buf[0:], hdr)
	binary.LittleEndian.PutUint32(buf[4:], uint32(w))
	binary.LittleEndian.PutUint32(buf[8:], uint32(h))
	binary.LittleEndian.PutUint16(buf[12:], 1)
	binary.LittleEndian.PutUint16(buf[14:], bpp)
	binary.LittleEndian.PutUint32(buf[16:], compress)
	binary.LittleEndian.PutUint32(buf[20:], uint32(rowBytes*absInt(h)))
	return buf
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// TestParseDIBRejectsMalicious: 逐项验证恶意/畸形 DIB 会被拒绝而不是越界。
// 这些都是外部进程能放进剪贴板的数据，长度字段完全不可信。
func TestParseDIBRejectsMalicious(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
	}{
		{"空数据", nil},
		{"短于最小头", make([]byte, 39)},
		{"头长度大于数据", func() []byte {
			b := makeDIB(4, 4, 32, 0)
			binary.LittleEndian.PutUint32(b[0:], 99999)
			return b
		}()},
		{"头长度为 0", func() []byte {
			b := makeDIB(4, 4, 32, 0)
			binary.LittleEndian.PutUint32(b[0:], 0)
			return b
		}()},
		{"头长度小于 40", func() []byte {
			b := makeDIB(4, 4, 32, 0)
			binary.LittleEndian.PutUint32(b[0:], 12)
			return b
		}()},
		{"宽度为 0", func() []byte {
			b := makeDIB(4, 4, 32, 0)
			binary.LittleEndian.PutUint32(b[4:], 0)
			return b
		}()},
		{"宽度为负", func() []byte {
			b := makeDIB(4, 4, 32, 0)
			binary.LittleEndian.PutUint32(b[4:], 0xFFFFFFFC) // -4
			return b
		}()},
		{"高度为 0", func() []byte {
			b := makeDIB(4, 4, 32, 0)
			binary.LittleEndian.PutUint32(b[8:], 0)
			return b
		}()},
		// 宽高乘积溢出：单独看都合法，乘起来超过上限，必须拒绝
		{"宽高乘积超大", func() []byte {
			b := makeDIB(4, 4, 32, 0)
			binary.LittleEndian.PutUint32(b[4:], 1<<20)
			binary.LittleEndian.PutUint32(b[8:], 1<<20)
			return b
		}()},
		{"宽度极大导致乘法溢出", func() []byte {
			b := makeDIB(4, 4, 32, 0)
			binary.LittleEndian.PutUint32(b[4:], 0x7FFFFFFF)
			binary.LittleEndian.PutUint32(b[8:], 0x7FFFFFFF)
			return b
		}()},
		// 声明的像素区远大于实际数据：必须拒绝，不能越界读
		{"像素区不足", func() []byte {
			b := makeDIB(4, 4, 32, 0)
			binary.LittleEndian.PutUint32(b[4:], 2000)
			binary.LittleEndian.PutUint32(b[8:], 2000)
			return b
		}()},
		{"不支持的位深", func() []byte {
			b := makeDIB(4, 4, 32, 0)
			binary.LittleEndian.PutUint16(b[14:], 8)
			return b
		}()},
		{"不支持的压缩方式", func() []byte {
			b := makeDIB(4, 4, 32, 0)
			binary.LittleEndian.PutUint32(b[16:], 1) // BI_RLE8
			return b
		}()},
		// BI_BITFIELDS 但掩码区越界
		{"BITFIELDS 掩码区越界", func() []byte {
			b := makeDIB(4, 4, 32, 3)
			binary.LittleEndian.PutUint32(b[0:], uint32(len(b)-4))
			return b
		}()},
		// BI_BITFIELDS 掩码全 0：会让 maskShift 死循环
		{"BITFIELDS 掩码全 0", func() []byte {
			b := makeDIB(4, 4, 32, 3)
			// 掩码区紧跟 40 字节头之后，补足 12 字节
			b = append(b[:40], make([]byte, 12)...)
			b = append(b, make([]byte, 4*4*4)...)
			binary.LittleEndian.PutUint32(b[40:], 0)
			binary.LittleEndian.PutUint32(b[44:], 0)
			binary.LittleEndian.PutUint32(b[48:], 0)
			return b
		}()},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bgra, w, h, ok := parseDIB(c.raw)
			if ok {
				t.Fatalf("恶意输入被接受！返回 %d×%d，%d 字节", w, h, len(bgra))
			}
		})
	}
}

// TestParseDIBAcceptsValid: 合法 DIB 必须仍能正常解析，不能误伤正常路径。
func TestParseDIBAcceptsValid(t *testing.T) {
	t.Run("32bpp BI_RGB", func(t *testing.T) {
		raw := makeDIB(8, 6, 32, 0)
		bgra, w, h, ok := parseDIB(raw)
		if !ok {
			t.Fatal("合法 32bpp DIB 被拒绝")
		}
		if w != 8 || h != 6 || len(bgra) != 8*6*4 {
			t.Fatalf("解析结果不符: %d×%d, %d 字节", w, h, len(bgra))
		}
	})

	t.Run("24bpp BI_RGB", func(t *testing.T) {
		raw := makeDIB(8, 6, 24, 0)
		bgra, w, h, ok := parseDIB(raw)
		if !ok {
			t.Fatal("合法 24bpp DIB 被拒绝")
		}
		if w != 8 || h != 6 || len(bgra) != 8*6*4 {
			t.Fatalf("解析结果不符: %d×%d, %d 字节", w, h, len(bgra))
		}
	})

	t.Run("top-down（负高度）", func(t *testing.T) {
		raw := makeDIB(8, 6, 32, 0)
		binary.LittleEndian.PutUint32(raw[8:], 0xFFFFFFFA) // -6
		_, w, h, ok := parseDIB(raw)
		if !ok || w != 8 || h != 6 {
			t.Fatalf("top-down DIB 解析失败: ok=%v %d×%d", ok, w, h)
		}
	})

	t.Run("BITFIELDS 合法掩码", func(t *testing.T) {
		const hdr = 40
		buf := make([]byte, hdr+12+8*6*4)
		binary.LittleEndian.PutUint32(buf[0:], hdr)
		binary.LittleEndian.PutUint32(buf[4:], 8)
		binary.LittleEndian.PutUint32(buf[8:], 6)
		binary.LittleEndian.PutUint16(buf[12:], 1)
		binary.LittleEndian.PutUint16(buf[14:], 32)
		binary.LittleEndian.PutUint32(buf[16:], 3) // BI_BITFIELDS
		binary.LittleEndian.PutUint32(buf[hdr:], 0x00FF0000)
		binary.LittleEndian.PutUint32(buf[hdr+4:], 0x0000FF00)
		binary.LittleEndian.PutUint32(buf[hdr+8:], 0x000000FF)
		if _, _, _, ok := parseDIB(buf); !ok {
			t.Fatal("合法 BITFIELDS DIB 被拒绝")
		}
	})
}

// TestParseDIBPixelValues: 只判 ok 不够——偏移或通道顺序算错时解析"成功"但颜色是错的。
// 逐像素断言通道顺序与数值。
func TestParseDIBPixelValues(t *testing.T) {
	// 32bpp BI_RGB，输入按 B,G,R,A 顺序摆放。
	// 用 top-down（负高度）避免上下翻转干扰，单测通道顺序。
	t.Run("32bpp BI_RGB 通道顺序", func(t *testing.T) {
		raw := makeDIB(2, 2, 32, 0)
		binary.LittleEndian.PutUint32(raw[8:], 0xFFFFFFFE) // -2，top-down
		pix := raw[40:]
		// 像素 0: B=0x11 G=0x22 R=0x33 A=0xFF
		pix[0], pix[1], pix[2], pix[3] = 0x11, 0x22, 0x33, 0xFF
		bgra, w, h, ok := parseDIB(raw)
		if !ok {
			t.Fatal("合法 DIB 被拒绝")
		}
		if w != 2 || h != 2 {
			t.Fatalf("尺寸不符: %d×%d", w, h)
		}
		// 输出同样是 BGRA，A 恒为 255
		want := []byte{0x11, 0x22, 0x33, 0xFF}
		for i := 0; i < 4; i++ {
			if bgra[i] != want[i] {
				t.Fatalf("像素 0 第 %d 字节: 期望 %#x 实际 %#x（整体 % x）", i, want[i], bgra[i], bgra[:4])
			}
		}
	})

	// 24bpp：行按 4 字节对齐，且 bottom-up 需要翻转
	t.Run("24bpp 行对齐与上下翻转", func(t *testing.T) {
		// w=2 → stride = 8（2*3=6 补齐到 8）
		raw := makeDIB(2, 2, 24, 0)
		const stride = 8
		pix := raw[40:]
		// bottom-up：raw 的第 0 行是图像的最后一行
		// 图像第 0 行（上）：B=0x01 G=0x02 R=0x03
		binary.LittleEndian.PutUint32(pix[stride:], 0x00030201)
		// 图像最后一行：B=0x11 G=0x12 R=0x13
		binary.LittleEndian.PutUint32(pix[0:], 0x00131211)

		bgra, w, h, ok := parseDIB(raw)
		if !ok {
			t.Fatal("合法 24bpp DIB 被拒绝")
		}
		if w != 2 || h != 2 {
			t.Fatalf("尺寸不符: %d×%d", w, h)
		}
		// 翻转后图像第 0 行应来自 raw 第 1 行
		want := []byte{0x01, 0x02, 0x03, 0xFF}
		for i := 0; i < 4; i++ {
			if bgra[i] != want[i] {
				t.Fatalf("图像第 0 行第 %d 字节: 期望 %#x 实际 %#x（整体 % x）", i, want[i], bgra[i], bgra[:4])
			}
		}
	})
}

// TestParseDIBBitfieldsOffset: BI_BITFIELDS 的掩码/像素偏移必须按头长度区分。
//
//   - BITMAPINFOHEADER（biSize == 40）：掩码紧跟头之后，像素从 biSize+12 开始。
//   - BITMAPV4/V5（biSize > 40）：掩码在头内部偏移 40/44/48，像素从 biSize 开始。
//
// 以前统一按 raw[biSize:] 取像素，CF_DIB 场景会把 12 字节掩码当像素读，
// 整张图错位 3 个像素且颜色发灰；这里用已知像素值把两种布局都钉死。
func TestParseDIBBitfieldsOffset(t *testing.T) {
	const (
		w    = 4
		h    = 2
		bpp  = 32
		rM   = 0x00FF0000
		gM   = 0x0000FF00
		bM   = 0x000000FF
		pxSz = w * h * 4
		// 负高度 = top-down。用常量直接写出，避免 uint32(-h) 在编译期溢出。
		negH = uint32(0xFFFFFFFE) // -2
	)

	// 期望像素：第 0 个像素为 B=0x10 G=0x20 R=0x30
	fillPixels := func(dst []byte) {
		for i := 0; i < w*h; i++ {
			o := i * 4
			dst[o], dst[o+1], dst[o+2], dst[o+3] = byte(0x10+i), byte(0x20+i), byte(0x30+i), 0xFF
		}
	}

	assertFirstPixel := func(t *testing.T, bgra []byte) {
		t.Helper()
		want := []byte{0x10, 0x20, 0x30, 0xFF}
		for i := 0; i < 4; i++ {
			if bgra[i] != want[i] {
				t.Fatalf("第 0 像素第 %d 字节: 期望 %#x 实际 %#x（前 8 字节 % x）", i, want[i], bgra[i], bgra[:8])
			}
		}
	}

	t.Run("CF_DIB：掩码紧跟 40 字节头", func(t *testing.T) {
		const hdr = 40
		buf := make([]byte, hdr+12+pxSz)
		binary.LittleEndian.PutUint32(buf[0:], hdr)
		binary.LittleEndian.PutUint32(buf[4:], w)
		binary.LittleEndian.PutUint32(buf[8:], negH) // top-down，避免翻转干扰
		binary.LittleEndian.PutUint16(buf[12:], 1)
		binary.LittleEndian.PutUint16(buf[14:], bpp)
		binary.LittleEndian.PutUint32(buf[16:], 3) // BI_BITFIELDS
		binary.LittleEndian.PutUint32(buf[hdr:], rM)
		binary.LittleEndian.PutUint32(buf[hdr+4:], gM)
		binary.LittleEndian.PutUint32(buf[hdr+8:], bM)
		fillPixels(buf[hdr+12:])

		bgra, bw, bh, ok := parseDIB(buf)
		if !ok {
			t.Fatal("CF_DIB BITFIELDS 被拒绝")
		}
		if bw != w || bh != h {
			t.Fatalf("尺寸不符: %d×%d", bw, bh)
		}
		assertFirstPixel(t, bgra)
	})

	t.Run("CF_DIBV5：掩码在头内部，像素紧跟头", func(t *testing.T) {
		const hdr = 124 // BITMAPV5HEADER
		buf := make([]byte, hdr+pxSz)
		binary.LittleEndian.PutUint32(buf[0:], hdr)
		binary.LittleEndian.PutUint32(buf[4:], w)
		binary.LittleEndian.PutUint32(buf[8:], negH) // top-down
		binary.LittleEndian.PutUint16(buf[12:], 1)
		binary.LittleEndian.PutUint16(buf[14:], bpp)
		binary.LittleEndian.PutUint32(buf[16:], 3) // BI_BITFIELDS
		// 掩码在头内偏移 40/44/48
		binary.LittleEndian.PutUint32(buf[40:], rM)
		binary.LittleEndian.PutUint32(buf[44:], gM)
		binary.LittleEndian.PutUint32(buf[48:], bM)
		fillPixels(buf[hdr:])

		bgra, bw, bh, ok := parseDIB(buf)
		if !ok {
			t.Fatal("CF_DIBV5 BITFIELDS 被拒绝")
		}
		if bw != w || bh != h {
			t.Fatalf("尺寸不符: %d×%d", bw, bh)
		}
		assertFirstPixel(t, bgra)
	})

	t.Run("V2 头（52）：掩码恰好占满头尾", func(t *testing.T) {
		const hdr = 52 // BITMAPV2INFOHEADER：头内含掩码，无其他字段
		buf := make([]byte, hdr+pxSz)
		binary.LittleEndian.PutUint32(buf[0:], hdr)
		binary.LittleEndian.PutUint32(buf[4:], w)
		binary.LittleEndian.PutUint32(buf[8:], negH)
		binary.LittleEndian.PutUint16(buf[12:], 1)
		binary.LittleEndian.PutUint16(buf[14:], bpp)
		binary.LittleEndian.PutUint32(buf[16:], 3)
		binary.LittleEndian.PutUint32(buf[40:], rM)
		binary.LittleEndian.PutUint32(buf[44:], gM)
		binary.LittleEndian.PutUint32(buf[48:], bM)
		fillPixels(buf[hdr:])

		bgra, _, _, ok := parseDIB(buf)
		if !ok {
			t.Fatal("V2 头 BITFIELDS 被拒绝")
		}
		assertFirstPixel(t, bgra)
	})

	t.Run("V4/V5 头过短放不下掩码：拒绝", func(t *testing.T) {
		// biSize = 44：既不是 40（掩码在外），又放不下头内 12 字节掩码
		const hdr = 44
		buf := make([]byte, hdr+pxSz)
		binary.LittleEndian.PutUint32(buf[0:], hdr)
		binary.LittleEndian.PutUint32(buf[4:], w)
		binary.LittleEndian.PutUint32(buf[8:], negH)
		binary.LittleEndian.PutUint16(buf[12:], 1)
		binary.LittleEndian.PutUint16(buf[14:], bpp)
		binary.LittleEndian.PutUint32(buf[16:], 3)
		if _, _, _, ok := parseDIB(buf); ok {
			t.Fatal("头长度无法容纳掩码的 BITFIELDS 被接受")
		}
	})

	t.Run("CF_DIB 掩码区越界：拒绝", func(t *testing.T) {
		// 头 40 字节 + 只有 8 字节掩码空间，掩码读不全
		buf := make([]byte, 48)
		binary.LittleEndian.PutUint32(buf[0:], 40)
		binary.LittleEndian.PutUint32(buf[4:], w)
		binary.LittleEndian.PutUint32(buf[8:], negH)
		binary.LittleEndian.PutUint16(buf[12:], 1)
		binary.LittleEndian.PutUint16(buf[14:], bpp)
		binary.LittleEndian.PutUint32(buf[16:], 3)
		if _, _, _, ok := parseDIB(buf); ok {
			t.Fatal("掩码区越界的 BITFIELDS 被接受")
		}
	})
}

// TestMaskHelpersNoInfiniteLoop: 掩码辅助函数遇到极端值不能死循环。
func TestMaskHelpersNoInfiniteLoop(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, m := range []uint32{0, 1, 0x80000000, 0xFFFFFFFF, 0x00FF0000, 0x00000001} {
			_ = maskShift(0x12345678, m)
			_ = expandBits(0x12345678, m)
		}
	}()
	select {
	case <-done:
	case <-timeoutAfter2s():
		t.Fatal("掩码辅助函数死循环")
	}
}

func timeoutAfter2s() <-chan struct{} {
	ch := make(chan struct{})
	go func() {
		defer close(ch)
		for i := 0; i < 200; i++ {
			// 简单延时，避免引入 time 依赖差异
			for j := 0; j < 10_000_000; j++ {
			}
		}
	}()
	return ch
}

// TestDibFromBGRARejectsMismatch: 写入路径同样要防越界——
// 像素长度与声明尺寸不一致时必须拒绝，不能往 GlobalAlloc 的内存里多写。
func TestDibFromBGRARejectsMismatch(t *testing.T) {
	cases := []struct {
		name string
		bgra []byte
		w, h int
	}{
		{"长度不足", make([]byte, 4*4*4-1), 4, 4},
		{"长度过多", make([]byte, 4*4*4+1), 4, 4},
		{"宽为 0", make([]byte, 0), 0, 4},
		{"高为 0", make([]byte, 0), 4, 0},
		{"负宽", make([]byte, 16), -4, 4},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if hg := dibFromBGRA(c.bgra, c.w, c.h); hg != 0 {
				t.Fatalf("不一致的尺寸被接受，返回句柄 %v", hg)
			}
		})
	}
}
