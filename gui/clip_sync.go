//go:build windows

// clip_sync.go - Windows GUI 剪贴板同步开关与调度
package main

import (
	"etf/core"
)

// onClipSyncToggle: 勾选/取消剪贴板同步开关。
func (g *etfGUI) onClipSyncToggle() {
	on := g.clipSyncCB != nil && g.clipSyncCB.Checked()
	if on && !g.isConnected() {
		g.logf("[剪贴板] 请先点「连接」组网，再开启剪贴板同步")
		if g.clipSyncCB != nil {
			g.clipSyncCB.SetChecked(false)
		}
		return
	}
	g.applyClipSync(on)
	saveCfg(g.currentCfg())
}

// applyClipSync: 按开关启动/停止同步控制器。
func (g *etfGUI) applyClipSync(on bool) {
	if on {
		if g.clipSync != nil && g.clipSync.IsRunning() {
			return
		}
		g.clipSync = core.NewClipSync(
			"", // 用本机 hostname
			core.ClipboardRead,
			core.ClipboardWrite,
			g.clipPeers,
			func(s string) { g.logf("%s", s) },
		)
		g.clipSync.Start()
	} else {
		if g.clipSync != nil {
			g.clipSync.Stop()
			g.clipSync = nil
		}
	}
}

// clipPeers: 返回当前在线设备列表快照（供同步广播用）。
func (g *etfGUI) clipPeers() []core.PeerInfo {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := make([]core.PeerInfo, len(g.peers))
	copy(out, g.peers)
	return out
}

// stopClipSync: 断开网络时停止同步（不改动开关勾选状态与配置，重连后由 startAuto 恢复）。
func (g *etfGUI) stopClipSync() {
	if g.clipSync != nil {
		g.clipSync.Stop()
		g.clipSync = nil
	}
}
