//go:build windows

package core

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"sync"
	"testing"
)

// TestClipboardConcurrentAccess 复现"截图复制(GUI线程) 与 剪贴板同步(后台goroutine)
// 并发访问全局剪贴板"的场景。修复前会 fatal fault（读到被释放的 GlobalLock 内存），
// 修复后通过 ClipboardMu 串行化，应稳定无崩溃、无 data race。
//
// 无桌面会话的 CI 环境下剪贴板不可用，此时跳过。
func TestClipboardConcurrentAccess(t *testing.T) {
	// 探测剪贴板是否可用
	probePng := makeTestPNG(64, 48)
	if err := ClipboardWrite("image", probePng); err != nil {
		t.Skipf("剪贴板不可用（无桌面会话？）: %v", err)
	}
	backup := ClipboardRead() // 恢复用（此时是 probe，测试末尾再写回用户原值意义不大，写个基线即可）
	_ = backup

	var wg sync.WaitGroup
	// 4 个写 goroutine（模拟后台同步写入 + 多个广播来源）
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 30; j++ {
				_ = ClipboardWrite("image", probePng)
				_ = ClipboardWrite("text", []byte("concurrent-clip-test"))
			}
		}()
	}
	// 4 个读 goroutine（截图复制/贴图读 + 后台轮询读）
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 30; j++ {
				_ = ClipboardRead()
			}
		}()
	}
	wg.Wait()

	// 收尾：写回一份有效内容，确保剪贴板不留空
	if err := ClipboardWrite("text", []byte("etf-clipboard-test-done")); err != nil {
		t.Logf("收尾写入失败: %v", err)
	}
}

func makeTestPNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 4), uint8(y * 5), 128, 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}
