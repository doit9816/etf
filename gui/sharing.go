//go:build windows

package main

import (
	"fmt"
	"strings"

	"github.com/lxn/walk"

	"etf/core"
)

// shareDir: 共享目录 = 用户填写的目录，未填则用接收目录
func (g *etfGUI) shareDir() string {
	if d := strings.TrimSpace(g.shareLE.Text()); d != "" {
		return d
	}
	return g.recvDir()
}

// sharePort: 共享端口（默认 9323）
func (g *etfGUI) sharePort() string {
	if p := strings.TrimSpace(g.sharePortLE.Text()); p != "" {
		return p
	}
	return "9323"
}

// persistShareCfg: 保存共享相关配置
func (g *etfGUI) persistShareCfg() {
	saveCfg(g.currentCfg())
}

// onBrowseShareDir: 选择要共享的目录
func (g *etfGUI) onBrowseShareDir() {
	dlg := walk.FileDialog{Title: "选择要共享给远端的目录"}
	if accepted, err := dlg.ShowBrowseFolder(g.mw); err != nil || !accepted || dlg.FilePath == "" {
		return
	}
	g.shareLE.SetText(dlg.FilePath)
	g.persistShareCfg()
}

// onShareToggle: 开始 / 停止共享
func (g *etfGUI) onShareToggle() {
	g.mu.Lock()
	cur := g.shareSrv
	g.mu.Unlock()
	if cur != nil {
		g.stopShare()
		g.shareOn = false
		saveCfg(g.currentCfg())
		g.shareBtn.SetText("开始共享")
		g.logf("[共享] 已停止")
		return
	}
	name, secret, ok := g.validateSoft()
	if !ok {
		return
	}
	g.mu.Lock()
	if g.busy || g.connectCancel != nil {
		g.mu.Unlock()
		g.setStatus("当前任务尚未完成，请稍后重试")
		return
	}
	g.busy = true
	g.mu.Unlock()
	g.shareBtn.SetEnabled(false)
	g.uiSync(func() { g.statusLB.SetText("正在连接网络…") })
	go func() {
		defer core.RecoverPanic("onShareToggle")
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
			g.uiSync(func() { g.shareBtn.SetEnabled(true) })
		}()
		if err := g.ensureNet(name, secret); err != nil {
			g.connectionError(err)
			return
		}
		g.mu.Lock()
		vip := g.localVIP
		g.mu.Unlock()

		var dir, port, drive string
		var ro bool
		g.waitUI(func() { dir, port, ro, drive = g.shareDir(), g.sharePort(), g.shareROCB.Checked(), g.mountDrive() })
		srv, err := core.StartShare(vip, port, dir, secret, ro, g.logf)
		if err != nil {
			g.logf("[共享] 失败: %v", err)
			g.setStatus("共享失败: " + err.Error())
			return
		}
		g.waitUI(func() {
			g.mu.Lock()
			g.shareSrv = srv
			g.mu.Unlock()
			g.shareOn = true
			g.shareLE.SetText(dir)
			g.persistShareCfg()
			g.shareBtn.SetText("停止共享")
		})
		g.setStatus(fmt.Sprintf("共享中: %s ← %s", dir, srv.Addr))
		g.logf("[共享] 对方挂载: Windows → net use %s: %s /user:etf；macOS → Finder ⌘K 输入 %s",
			drive, srv.Addr, srv.Addr)
	}()
}
