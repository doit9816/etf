//go:build darwin || linux

// clip_sync.go - macOS GUI 剪贴板同步开关与调度
package main

import (
	"etf/core"
)

// onClipSyncToggle: 勾选/取消剪贴板同步开关。
func (g *fyneGUI) onClipSyncToggle() {
	if !g.clipUIReady {
		return // 界面初始化阶段的 SetChecked 回调，忽略
	}
	on := g.clipSyncCB != nil && g.clipSyncCB.Checked
	if on && !g.isConnected() {
		g.logf("[剪贴板] 请先点「连接」组网，再开启剪贴板同步")
		if g.clipSyncCB != nil {
			g.ui(func() { g.clipSyncCB.SetChecked(false) })
		}
		return
	}
	g.applyClipSync(on)
	saveCfg(g.currentCfg())
}

// applyClipSync: 按开关启动/停止同步控制器。
func (g *fyneGUI) applyClipSync(on bool) {
	if on {
		if g.clipSync != nil && g.clipSync.IsRunning() {
			return
		}
		g.clipSync = core.NewClipSync(
			"",
			core.ClipboardRead,
			core.ClipboardWrite,
			g.clipPeers,
			func(s string) { g.logf("%s", s) },
		)
		g.clipSync.EnableFiles(g.clipFilesCB.Checked)
		g.clipSync.Start()
	} else {
		if g.clipSync != nil {
			g.clipSync.Stop()
			g.clipSync = nil
		}
	}
}

// clipPeers: 返回当前在线设备列表快照。
func (g *fyneGUI) clipPeers() []core.PeerInfo {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]core.PeerInfo, len(g.peers))
	copy(out, g.peers)
	return out
}

// stopClipSync: 断开网络时停止同步（不改动勾选状态与配置）。
func (g *fyneGUI) stopClipSync() {
	if g.clipSync != nil {
		g.clipSync.Stop()
		g.clipSync = nil
	}
}
