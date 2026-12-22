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
