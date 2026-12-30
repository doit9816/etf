//go:build windows

package main

import (
	"etf/core/notes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/lxn/walk"
	"github.com/lxn/win"
)

// Only opt in on an interactive desktop. No network, saved configuration,
// hotkeys, clipboard hooks, or real screenshot folder are used.
func TestWorkspace(t *testing.T) {
	out := os.Getenv("ETF_UI_PREVIEW")
	if out == "" {
		t.Skip("set ETF_UI_PREVIEW to an output directory")
	}
	t.Setenv("AppData", t.TempDir())
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cfg := guiConfig{SaveDir: "D:\\Downloads", ShareDir: "D:\\Shared", SharePort: "9323", MountDrive: "Z", ShotDir: t.TempDir()}
	g := new(etfGUI)
	g.sm = newShotMgr(cfg)
	mw := g.workspace(cfg)
	defer g.releaseImages()
	if err := mw.Create(); err != nil {
		t.Fatal(err)
	}
	g.bindActions()
	g.notes.Refresh()
	g.mw.SetTitle("ETF 快传 · 界面预览")
	g.peerCB.SetModel([]string{"Mac mini  (10.126.126.1)", "MacBook Pro"})
	g.peerCB.SetCurrentIndex(0)
	g.mountedList.SetModel([]string{"Z:  Mac mini", "Y:  MacBook Pro"})
	g.mountedList.SetCurrentIndex(1)
	g.logTE.SetText(strings.Repeat("长日志 abcdef1234567890 ", 500))
	g.mw.Show()
	note, field := g.editNote(notes.Note{Todo: true, Pinned: true})
	if note == nil {
		t.Fatal("note window")
	}
	field.SetText("发布前检查\r\n确认 Windows 和 Mac 安装包")
	if err := note.Close(); err != nil {
		t.Fatal(err)
	}
	if len(g.notes.Book.List("Mac", false, true)) != 1 {
		t.Error("note failed to save on close")
	}
	g.notes.Pane.Select(0)
	g.mw.Activate()
	go func() {
		time.Sleep(400 * time.Millisecond)
		var initial walk.Size
		for i := range g.pages {
			i := i
			g.mw.Synchronize(func() {
				if i == 0 {
					initial = g.mw.Size()
				}
				nav := g.nav[i]
				nav.SendMessage(win.WM_LBUTTONDOWN, win.MK_LBUTTON, 0)
				nav.SendMessage(win.WM_LBUTTONUP, 0, 0)
			})
			time.Sleep(220 * time.Millisecond)
			g.mw.Synchronize(func() {
				if !g.pages[i].Visible() || !g.nav[i].selected {
					t.Errorf("failed navigation %d", i)
				}
				t.Log(i, g.mw.Size(), g.pages[i].Bounds(), g.nav[i].Bounds())
				if g.mw.Size() != initial {
					t.Errorf("page %d changed window size", i)
				}
				im := renderWindow(t, g.mw)
				if im == nil {
					return
				}
				f, err := os.Create(filepath.Join(out, fmt.Sprintf("page%d.png", i)))
				if err != nil {
					t.Error(err)
					return
				}
				defer f.Close()
				if err = png.Encode(f, im); err != nil {
					t.Error(err)
				}
			})
		}
		for _, btn := range []*actionButton{g.connectBtn, g.shareBtn, g.mountBtn} {
			g.mw.Synchronize(func() {
				g.selectPage(1)
				g.statusLB.SetText("")
				btn.SendMessage(win.WM_LBUTTONDOWN, win.MK_LBUTTON, 0)
				btn.SendMessage(win.WM_LBUTTONUP, 0, 0)
			})
			time.Sleep(100 * time.Millisecond)
			g.mw.Synchronize(func() {
				if got := g.statusLB.Text(); got != "请先填写连接码" {
					t.Errorf("%s failed empty code check: %s", btn.text, got)
				}
			})
		}
		for _, size := range []walk.Size{{Width: 816, Height: 590}, {Width: 1180, Height: 760}} {
			g.mw.Synchronize(func() {
				g.mw.SetSize(size)
				g.showStatusLine(strings.Repeat("网络超时 abcdefghij ", 150))
			})
			for i := range g.pages {
				g.mw.Synchronize(func() {
					nav := g.nav[i]
					nav.SendMessage(win.WM_KEYDOWN, win.VK_SPACE, 0)
					nav.SendMessage(win.WM_KEYUP, win.VK_SPACE, 0)
				})
				time.Sleep(125 * time.Millisecond)
				g.mw.Synchronize(func() {
					if !g.pages[i].Visible() || !g.nav[i].selected {
						t.Errorf("keyboard navigation %d failed", i)
					}
					if got := g.mw.Size(); got != size {
						t.Errorf("page %d changed size from %v to %v", i, size, got)
					}
				})
			}
		}
		g.mw.Synchronize(func() {
			g.selectPage(0)
			if g.peerCB.CurrentIndex() != 0 || g.mountedList.CurrentIndex() != 1 || g.saveLE.Text() != cfg.SaveDir {
				t.Error("input or selection lost")
			}
			g.mw.Close()
		})
	}()
	g.mw.Run()
}

func renderWindow(t *testing.T, m *walk.MainWindow) *image.RGBA {
	r := m.SizePixels()
	dc := win.CreateCompatibleDC(0)
	defer win.DeleteDC(dc)
	var bits unsafe.Pointer
	h := win.BITMAPINFOHEADER{BiWidth: int32(r.Width), BiHeight: -int32(r.Height), BiPlanes: 1, BiBitCount: 32}
	h.BiSize = uint32(unsafe.Sizeof(h))
	bm := win.CreateDIBSection(dc, &h, win.DIB_RGB_COLORS, &bits, 0, 0)
	if bm == 0 {
		t.Error("cannot create preview bitmap")
		return nil
	}
	defer win.DeleteObject(win.HGDIOBJ(bm))
	old := win.SelectObject(dc, win.HGDIOBJ(bm))
	m.SendMessage(win.WM_PRINT, uintptr(dc), win.PRF_CLIENT|win.PRF_ERASEBKGND|win.PRF_CHILDREN|win.PRF_NONCLIENT)
	win.SelectObject(dc, old)
	im := image.NewRGBA(image.Rect(0, 0, r.Width, r.Height))
	copy(im.Pix, unsafe.Slice((*byte)(bits), len(im.Pix)))
	for i := 0; i < len(im.Pix); i += 4 {
		im.Pix[i], im.Pix[i+2], im.Pix[i+3] = im.Pix[i+2], im.Pix[i], 255
	}
	return im
}

func TestApplicationIcon(t *testing.T) {
	for _, size := range []int{16, 32, 48, 256} {
		icon, err := walk.NewIconFromResourceIdWithSize(1, walk.Size{Width: size, Height: size})
		if err != nil {
			t.Fatalf("load icon %d: %v", size, err)
		}
		icon.Dispose()
	}
}
