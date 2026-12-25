//go:build windows

package main

import "testing"

// TestBgraToRGBARejectsMismatch: 尺寸与像素长度不一致时必须返回 error。
//
// 以前这里校验失败会悄悄返回一张 1×1 的空图，调用方照常编码成 PNG 落盘
// 或写进剪贴板并报"已保存/已复制"——用户拿到的是坏图，事后无从排查。
// 现在必须显式失败，让 savePNG / setClipboardDIB 把错误传到日志。
func TestBgraToRGBARejectsMismatch(t *testing.T) {
	cases := []struct {
		name string
		bgra []byte
		w, h int
	}{
		{"nil 数据", nil, 4, 4},
		{"长度不足", make([]byte, 4*4*4-1), 4, 4},
		{"长度过多", make([]byte, 4*4*4+1), 4, 4},
		{"宽为 0", make([]byte, 0), 0, 4},
		{"高为 0", make([]byte, 0), 4, 0},
		{"负宽", make([]byte, 16), -4, 4},
		{"负高", make([]byte, 16), 4, -4},
		{"宽超上限", make([]byte, 16), 1<<14 + 1, 1},
		{"高超上限", make([]byte, 16), 1, 1<<14 + 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			img, err := bgraToRGBA(c.bgra, c.w, c.h)
			if err == nil {
				t.Fatalf("不一致的输入被接受，返回 %v", img)
			}
			if img != nil {
				t.Fatalf("出错时不应返回图片，却得到 %v", img)
			}
		})
	}
}

// TestBgraToRGBAChannelOrder: 合法输入必须按 B↔R 互换、A 直通转换，
// 不能只验证"没报错"——通道顺序错了同样是坏图。
func TestBgraToRGBAChannelOrder(t *testing.T) {
	const w, h = 2, 2
	bgra := make([]byte, w*h*4)
	for i := 0; i < w*h; i++ {
		o := i * 4
		bgra[o], bgra[o+1], bgra[o+2], bgra[o+3] = byte(0x10+i), byte(0x20+i), byte(0x30+i), byte(0x40+i)
	}

	img, err := bgraToRGBA(bgra, w, h)
	if err != nil {
		t.Fatalf("合法输入被拒绝: %v", err)
	}
	if img.Rect.Dx() != w || img.Rect.Dy() != h {
		t.Fatalf("尺寸不符: %v", img.Rect)
	}
	if len(img.Pix) != w*h*4 {
		t.Fatalf("像素长度不符: %d", len(img.Pix))
	}
	for i := 0; i < w*h; i++ {
		o := i * 4
		wantR, wantG, wantB, wantA := bgra[o+2], bgra[o+1], bgra[o+0], bgra[o+3]
		if img.Pix[o] != wantR || img.Pix[o+1] != wantG || img.Pix[o+2] != wantB || img.Pix[o+3] != wantA {
			t.Fatalf("像素 %d 通道错误: 期望 R=%#x G=%#x B=%#x A=%#x，实际 % x",
				i, wantR, wantG, wantB, wantA, img.Pix[o:o+4])
		}
	}
}

// TestBgraToRGBAExactLength: 恰好等长是唯一的合法情况，必须成功。
func TestBgraToRGBAExactLength(t *testing.T) {
	for _, c := range []struct{ w, h int }{{1, 1}, {1, 7}, {7, 1}, {4, 4}, {64, 48}} {
		bgra := make([]byte, c.w*c.h*4)
		img, err := bgraToRGBA(bgra, c.w, c.h)
		if err != nil {
			t.Fatalf("%d×%d 等长输入被拒绝: %v", c.w, c.h, err)
		}
		if img.Rect.Dx() != c.w || img.Rect.Dy() != c.h {
			t.Fatalf("%d×%d 尺寸不符: %v", c.w, c.h, img.Rect)
		}
	}
}
