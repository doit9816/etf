//go:build !windows

package main

import (
	"etf/core/notes"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"etf/core/desktop"
)

func TestWorkspaceNavigation(t *testing.T) {
	a := test.NewApp()
	defer a.Quit()
	t.Setenv("HOME", t.TempDir())
	cfg := guiConfig{Name: "", SaveDir: "/Users/demo/etf-downloads", ShotDir: t.TempDir(), SharePort: "9323"}
	w := a.NewWindow("ETF")
	g := &fyneGUI{w: w}
	g.applyAppearance(loadCfg().DarkMode)
	g.sm = newShotMgr(g, cfg)
	w.SetContent(g.workspace(cfg))
	w.Resize(fyne.NewSize(940, 660))
	w.Show()
	note, field := g.editNote(notes.Note{Todo: true, Pinned: true})
	field.SetText("发布前检查\n确认 Windows 和 Mac 安装包")
	if !g.notes.Flush() || len(g.notes.Book.List("Mac", false, true)) != 1 {
		t.Fatal("note not saved")
	}
	note.Close()
	g.notes.Pane.Select(0)
	if g.notes.Pane.Active.Note.ID == 0 {
		t.Fatal("inline selection failed")
	}
	g.peerSel.Options = []string{"Mac mini", "Windows"}
	g.peerSel.SetSelected("Windows")
	g.mountedList.Options = []string{"Mac mini", "MacBook Pro"}
	g.mountedList.SetSelected("MacBook Pro")
	long := strings.Repeat("长日志123456789", 500)
	g.appendLog(long + "\n")
	if len(g.logLines) != 1 || g.logLines[0] != long {
		t.Fatal("incomplete log detail")
	}
	g.statusLB.SetText("使用相同的连接码，与其他设备连接")
	for _, mode := range []string{"mac", "mac-dark"} {
		dark := mode == "mac-dark"
		if dark {
			test.Tap(g.nav[5])
			test.Tap(g.darkModeCB)
		}
		if loadCfg().DarkMode != dark || g.darkModeCB.Checked != dark {
			t.Fatal("appearance not persisted")
		}
		r, _, _, _ := a.Settings().Theme().Color(theme.ColorNameBackground, theme.VariantDark).RGBA()
		if (r < 32768) != dark {
			t.Fatal("wrong theme")
		}
		for i, b := range g.nav {
			test.Tap(b)
			if g.heading.Text != desktop.Pages[i].Title {
				t.Errorf("navigation %d failed", i)
			}
			if out := os.Getenv("ETF_UI_PREVIEW"); out != "" {
				f, err := os.Create(filepath.Join(out, fmt.Sprintf("%s%d.png", mode, i)))
				if err != nil {
					t.Fatal(err)
				}
				err = png.Encode(f, w.Canvas().Capture())
				f.Close()
				if err != nil {
					t.Fatal(err)
				}
			}
			g.statusLB.SetText(strings.Repeat("网络超时", 120))
			size := w.Content().MinSize()
			g.statusLB.SetText("使用相同的连接码，与其他设备连接")
			if size.Width > 940 || size.Height > 660 {
				t.Errorf("page %d needs %v", i, size)
			}
		}
	}
	test.Tap(g.nav[5])
	test.Tap(g.darkModeCB)
	if loadCfg().DarkMode {
		t.Fatal("light mode not restored")
	}
	test.Tap(g.nav[0])
	if g.peerSel.Selected != "Windows" || g.mountedList.Selected != "MacBook Pro" || g.saveLE.Text != cfg.SaveDir || g.nameLE.Text != cfg.Name {
		t.Error("selection lost")
	}
	for _, b := range []*widget.Button{g.connectBtn, g.shareBtn, g.mountBtn} {
		g.statusLB.SetText("")
		test.Tap(b)
		if g.statusLB.Text != "请先填写连接码" {
			t.Errorf("%s did not validate empty code: %s", b.Text, g.statusLB.Text)
		}
	}
	if g.clipFilesCB.Checked {
		t.Error("file sync should be opt-in")
	}
}
