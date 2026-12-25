//go:build windows

// 剪贴板图片读写：CF_DIB/CF_DIBV5/PNG 格式
//
// 解析逻辑统一放在 core（clip_win.go 的 parseDIB / clipLockedBytes），
// 这里只做转发。以前 gui 与 core 各有一份 DIB 解析，gui 那份少了长度上限与
// 掩码校验，两边校验强度不一致——外部进程放进剪贴板的数据只要构造得够刁钻，
// 就能让 gui 这条路径越界读写。
package main

import (
	"bytes"
	"image"
	"image/png"
	"syscall"

	"etf/core"
	"github.com/lxn/win"
)

// setClipboardDIB: 把 BGRA 像素写入剪贴板（截图复制用）
//
// 关键：必须同时写 PNG 注册格式 + CF_DIB，与剪贴板同步路径保持一致。
// 只写 CF_DIB 时，微信/浏览器/多数办公软件粘贴会显示空白（它们优先读 PNG）。
// 这里把 BGRA 编码为 PNG 后交给 core.ClipboardWrite 统一处理——它内部持有
// core.ClipboardMu（串行化 GUI 与后台同步），并原子地写入 PNG + CF_DIB 双格式。
func setClipboardDIB(hwnd win.HWND, bgra []byte, w, h int) bool {
	// 尺寸与数据长度必须严格一致，否则 bgraToRGBA 会越界读。
	// 校验失败直接返回 false：宁可提示"复制失败"，也不能把一张 1×1 的坏图
	// 悄悄写进剪贴板冒充成功。
	img, err := bgraToRGBA(bgra, w, h)
	if err != nil {
		return false
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return false
	}
	return core.ClipboardWrite("image", buf.Bytes()) == nil
}

// readClipboardImage: 从剪贴板读图片，返回 BGRA 像素。
// 直接转发 core：锁与解析都在 core 内部完成，GUI 不再自己碰 GlobalLock 内存。
func readClipboardImage() (bgra []byte, w, h int, ok bool) {
	return core.ClipboardReadImageBGRA()
}

// imageToBGRA: 任意 image.Image → 预乘 BGRA
func imageToBGRA(img image.Image) ([]byte, int, int, bool) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || w > 1<<14 || h > 1<<14 || w*h > 1<<26 {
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
