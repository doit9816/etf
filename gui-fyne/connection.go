package main

import (
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/widget"

	"etf/core"
	views "etf/core/desktop"
)

// ensureNet: 确保已组网，并顺带开启接收监听。
// 连接码没变时只组一次；码变了必须重新组网，否则会继续待在旧网络里。
func (g *fyneGUI) ensureNet(name string) error {
	// 整个「检查是否已连 → 组网 → 启接收监听」必须串行：自动连接、共享恢复、
	// 剪贴板恢复、发送前校验都会调到这里，并发进来会各自跑一遍组网并抢 9321 端口。
	g.netMu.Lock()
	defer g.netMu.Unlock()

	// 用 localVIP 判是否已连接（而非 receiver）：接收端口被占时 receiver 可能为 nil，
	// 若据此判未连接会反复重跑组网、刷屏「已连接/端口占用」日志
	g.mu.Lock()
	already := g.localVIP != ""
	prev := g.netName
	g.mu.Unlock()
	if already && prev == name {
		return nil
	}
	if already {
		g.logf("[网络] 连接码已变更（%s → %s），重新组网…", prev, name)
		// 共享与剪贴板同步都绑在旧网络的虚拟 IP 上，必须先停掉
		g.stopShare()
		fyne.DoAndWait(func() { g.shareOn = false; g.shareBtn.SetText(shareStartTx); g.stopClipSync(); saveCfg(g.currentCfg()) })
		g.stopPolling()
		g.mu.Lock()
		old := g.receiver
		g.receiver = nil
		g.localVIP = ""
		g.netName = ""
		g.netEpoch++
		g.peers = nil
		g.mu.Unlock()
		if old != nil {
			old.Stop()
		}
		g.syncConnectBtn()
	}
	vip, err := core.EnsureNetwork(name, core.DefaultSecret, nil, 3, "", func(s string) { g.logf("%s", s) })
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.netEpoch++
	g.localVIP = vip
	g.netName = name
	g.mu.Unlock()

	var recvDir string
	fyne.DoAndWait(func() { recvDir = g.recvDir() })
	rl, err := core.StartReceiver(defaultPort, recvDir, func(msg string) {
		g.logf("%s", msg)
		// 单个文件落盘完成（"[接收] 名字（大小）← 路径"）：缩在托盘时弹系统通知
		if strings.HasPrefix(msg, "[接收] ") && strings.Contains(msg, "←") {
			g.notifyIfHidden("收到文件", msg)
		}
	})
	if err != nil {
		g.logf("[接收] 监听 %s 端口失败（不影响发送）: %v", defaultPort, err)
	}
	g.mu.Lock()
	g.receiver = rl
	g.mu.Unlock()
	g.logf("[网络] 已连接，本机地址: %s（接收目录: %s）", vip, recvDir)
	g.syncConnectBtn()
	return nil
}

// isConnected: 是否已成功组网（拿到虚拟 IP 即视为已连接）
func (g *fyneGUI) isConnected() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.localVIP != ""
}

// syncConnectBtn: 按当前连接状态刷新顶部按钮文字（连接 / 断开 / 重连）
func (g *fyneGUI) syncConnectBtn() {
	g.ui(func() {
		g.mu.Lock()
		ip := g.localVIP
		label := views.ConnectLabel(ip, g.code, g.netName)
		g.mu.Unlock()
		if g.connectBtn != nil {
			g.connectBtn.SetText(label)
			if ip == "" {
				g.network.Importance = widget.MediumImportance
				g.network.SetText("●  未连接")
			} else {
				g.network.Importance = widget.SuccessImportance
				g.network.SetText("●  " + ip)
			}
		}
	})
}

// onConnectToggle: 未连接则连接，已连接则断开
func (g *fyneGUI) onConnectToggle() {
	if g.isConnected() {
		g.mu.Lock()
		cur := g.netName
		g.mu.Unlock()
		if code := g.codeText(); code != "" && code != cur {
			g.logf("[网络] 连接码已改为 %s，按新码重新连接…", code)
			g.onConnectOnly()
			return
		}
		g.onDisconnect()
		return
	}
	g.onConnectOnly()
}

// onDisconnect: 断开网络（停核心 + 接收监听），清空设备列表，按钮回到「连接」
func (g *fyneGUI) onDisconnect() {
	g.mu.Lock()
	if g.busy {
		g.mu.Unlock()
		g.setStatus("当前任务尚未完成，请稍后重试")
		return
	}
	g.busy = true
	g.mu.Unlock()
	g.setStatus("正在断开网络…")
	go func() {
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
		}()

		g.netMu.Lock()
		defer g.netMu.Unlock()
		g.mu.Lock()
		rl := g.receiver
		g.netEpoch++
		g.resumeNetwork = g.netName
		g.receiver = nil
		g.localVIP = ""
		g.netName = ""
		g.peers = nil
		g.mu.Unlock()

		g.stopPolling()
		g.stopShare()
		fyne.DoAndWait(func() { g.shareBtn.SetText(shareStartTx); g.stopClipSync() }) // 断开网络时停止剪贴板同步（勾选状态保留，重连后自动恢复）

		if rl != nil {
			rl.Stop()
		}
		core.StopNetwork(func(s string) { g.logf("%s", s) })

		g.ui(func() {
			g.peerSel.Options = nil
			g.mountSel.Options = nil
			g.peerSel.ClearSelected()
			g.mountSel.ClearSelected()
			g.peerSel.Refresh()
			g.mountSel.Refresh()
		})
		g.setStatus("已断开网络，可重新连接")
		g.logf("[网络] 已手动断开")
		g.syncConnectBtn()
	}()
}

// onConnectOnly: 连接网络 + 自动发现节点
func (g *fyneGUI) resumeServices() {
	g.ui(func() {
		g.mu.Lock()
		if g.localVIP == "" || g.resumeNetwork == "" {
			g.mu.Unlock()
			return
		}
		same := g.resumeNetwork == g.netName
		g.resumeNetwork = ""
		active := g.shareSrv != nil
		g.mu.Unlock()
		if !same {
			g.shareOn = false
			saveCfg(g.currentCfg())
			return
		}
		if g.clipSyncCB.Checked {
			g.applyClipSync(true)
		}
		if g.shareOn && !active {
			g.onShareToggle()
		}
	})
}

func (g *fyneGUI) onConnectOnly() {
	name, ok := g.validateSoft()
	if !ok {
		return
	}
	g.mu.Lock()
	if g.busy {
		g.mu.Unlock()
		g.setStatus("当前任务尚未完成，请稍后重试")
		return
	}
	g.busy = true
	g.mu.Unlock()
	g.setStatus("正在连接网络…")
	go func() {
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
			g.resumeServices()
		}()
		if err := g.ensureNet(name); err != nil {
			g.setStatus("连接失败: " + err.Error())
			g.logf("[网络] 连接失败: %v", err)
			return
		}
		g.refreshPeersAsync()
		g.startPolling()
	}()
}
