package main

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"etf/core"
)

func (g *fyneGUI) shareDir() string {
	if d := strings.TrimSpace(g.shareLE.Text); d != "" {
		return d
	}
	return g.recvDir()
}

func (g *fyneGUI) sharePort() string {
	if p := strings.TrimSpace(g.sharePortLE.Text); p != "" {
		return p
	}
	return "9323"
}

func (g *fyneGUI) persistShareCfg() {
	saveCfg(g.currentCfg())
}

// onBrowseShareDir: 选择要共享的目录
func (g *fyneGUI) onBrowseShareDir() {
	if runtime.GOOS == "darwin" {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			out, err := exec.CommandContext(ctx, "osascript", "-e", `POSIX path of (choose folder with prompt "选择要共享给远端的文件夹")`).Output()
			if err != nil {
				return // 用户取消选择
			}
			dir := strings.TrimSuffix(strings.TrimSpace(string(out)), "/")
			if dir == "" {
				return
			}
			g.ui(func() {
				g.shareLE.SetText(dir)
				g.persistShareCfg()
			})
			g.logf("[共享] 已通过 macOS 系统文件夹选择器选择目录: %s", dir)
		}()
		return
	}
	dlg := dialog.NewFolderOpen(func(lu fyne.ListableURI, err error) {
		if err != nil || lu == nil {
			return
		}
		dir := lu.Path()
		g.ui(func() {
			g.shareLE.Text = dir
			g.shareLE.Refresh()
		})
		g.persistShareCfg()
		g.logf("[共享] 共享目录已设置: %s", dir)
	}, g.w)
	dlg.Resize(fyne.NewSize(700, 500))
	dlg.Show()
}

// onShareToggle: 开始 / 停止共享
func (g *fyneGUI) onShareToggle() {
	g.mu.Lock()
	active := g.shareSrv != nil
	g.mu.Unlock()
	if active {
		g.stopShare()
		g.shareOn = false
		saveCfg(g.currentCfg())
		g.ui(func() { g.shareBtn.SetText(shareStartTx) })
		g.logf("[共享] 已停止")
		return
	}
	name, ok := g.validateSoft()
	if !ok {
		return
	}
	g.mu.Lock()
	if g.busy {
		g.mu.Unlock()
		g.logf("[共享] 未开始：程序正忙")
		return
	}
	g.busy = true
	g.mu.Unlock()
	g.ui(func() { g.shareBtn.Disable() })
	g.setStatus("正在连接网络…")
	go func() {
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
			g.ui(func() { g.shareBtn.Enable() })
		}()
		if err := g.ensureNet(name); err != nil {
			g.setStatus("连接失败: " + err.Error())
			g.logf("[网络] 连接失败: %v", err)
			return
		}
		g.mu.Lock()
		vip := g.localVIP
		g.mu.Unlock()

		var dir, port string
		var ro bool
		fyne.DoAndWait(func() { dir, port, ro = g.shareDir(), g.sharePort(), g.shareROCB.Checked })
		srv, err := core.StartShare(vip, port, dir, core.DefaultSecret, ro, g.logf)
		if err != nil {
			g.logf("[共享] 失败: %v", err)
			g.setStatus("共享失败: " + err.Error())
			if runtime.GOOS == "darwin" && strings.Contains(err.Error(), "本程序没有读取该目录的系统权限") {
				g.ui(func() {
					dialog.ShowCustomConfirm("需要允许访问共享目录", "打开隐私设置", "稍后", widget.NewLabel("macOS 已阻止读取所选目录。\n请在「文件与文件夹」中允许访问对应目录，\n然后重试共享，或浏览选择其他目录。"), func(openSettings bool) {
						if openSettings {
							if e := exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Privacy_FilesAndFolders").Start(); e != nil {
								g.logf("[共享] 打开隐私设置失败: %v", e)
							}
						}
					}, g.w)
				})
			}
			return
		}
		fyne.DoAndWait(func() {
			g.mu.Lock()
			g.shareSrv = srv
			g.mu.Unlock()
			g.shareOn = true
			g.shareLE.SetText(dir)
			g.persistShareCfg()
			g.shareBtn.SetText("停止共享")
		})
		g.setStatus(fmt.Sprintf("共享中: %s ← %s", dir, srv.Addr))
		g.logf("[共享] 对方挂载: Finder ⌘K 输入 %s（用户 etf）", srv.Addr)
	}()
}
