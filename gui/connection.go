//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lxn/walk"

	"etf/core"
	views "etf/core/desktop"
)

// ensureNet: 确保已组网，并顺带开启接收监听。
// 连接码没变时只组一次；码变了必须重新组网，否则会继续待在旧网络里。
func (g *etfGUI) ensureNet(name, secret string) error {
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
		g.logf("[网络] 连接码已变更，重新组网…")
		// 共享与剪贴板同步都绑在旧网络的虚拟 IP 上，必须先停掉
		g.stopShare()
		g.waitUI(func() {
			g.shareOn = false
			g.shareBtn.SetText("开始共享")
			g.stopClipSync()
			saveCfg(g.currentCfg())
		})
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
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g.mu.Lock()
	g.connectCancel = cancel
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		g.connectCancel = nil
		g.mu.Unlock()
		g.syncConnectBtn()
	}()
	g.syncConnectBtn()
	g.setStatus("正在选择连接线路…")
	vip, err := core.EnsureDesktopNetwork(ctx, name, secret, g.preferredNodes, func(s string) { g.logf("%s", s) }, func(elapsed time.Duration) {
		secs := int(elapsed.Seconds())
		if secs > 0 && secs%30 == 0 {
			g.logf("[网络] 等待虚拟地址 %d 秒，仍在连接，可点「取消」停止", secs)
		}
		g.setStatus(fmt.Sprintf("正在等待虚拟地址，已等待 %d 秒，可点「取消」停止", secs))
	})
	if err != nil {
		return err
	}
	g.mu.Lock()
	if ctx.Err() != nil {
		g.mu.Unlock()
		core.StopNetwork(func(s string) { g.logf("%s", s) })
		return ctx.Err()
	}
	g.connectCancel = nil
	g.netEpoch++
	g.localVIP = vip
	g.netName = name
	g.mu.Unlock()

	var recvDir string
	g.waitUI(func() { recvDir = g.recvDir() })
	rl, err := core.StartReceiver(defaultPort, recvDir, func(msg string) {
		g.logf("%s", msg)
		// 单个文件落盘完成（"[接收] 名字（大小）← 路径"）：缩在托盘时弹气泡提示
		if strings.HasPrefix(msg, "[接收] ") && strings.Contains(msg, "←") {
			g.notify("收到文件", msg)
		}
	})
	if err != nil {
		g.logf("[接收] 监听 %s 端口失败（不影响发送）: %v", defaultPort, err)
	}
	g.mu.Lock()
	g.receiver = rl
	g.mu.Unlock()
	g.logf("[网络] 已连接，本机地址: %s（接收目录: %s）", vip, recvDir)
	g.setStatus("连接成功，正在查找设备…")
	return nil
}

func (g *etfGUI) connectionError(err error) {
	msg := "连接失败: " + err.Error()
	if errors.Is(err, context.Canceled) {
		msg = "已取消连接"
	}
	g.logf("[网络] %s", msg)
	g.setStatus(msg)
}

// isConnected: 是否已成功组网（拿到虚拟 IP 即视为已连接）
func (g *etfGUI) isConnected() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.localVIP != ""
}

// syncConnectBtn: 按当前连接状态刷新顶部按钮文字（连接 / 断开 / 重连）
func (g *etfGUI) syncConnectBtn() {
	g.uiSync(func() {
		g.mu.Lock()
		ip := g.localVIP
		label := views.ConnectLabel(ip, g.code, g.netName)
		connecting := g.connectCancel != nil
		if connecting {
			label = "取消"
		}
		g.mu.Unlock()
		if g.connectBtn != nil {
			g.connectBtn.SetText(label)
			if connecting {
				g.network.SetText("●  连接中")
				g.network.SetTextColor(blue)
			} else if ip == "" {
				g.network.SetText("●  未连接")
				g.network.SetTextColor(muted)
			} else {
				g.network.SetText("●  " + ip)
				g.network.SetTextColor(walk.RGB(9, 137, 103))
			}
		}
	})
}

// onConnectToggle: 未连接则连接；已连接但连接码改过则按新码重连；否则断开
func (g *etfGUI) onConnectToggle() {
	g.mu.Lock()
	cancel := g.connectCancel
	g.mu.Unlock()
	if cancel != nil {
		cancel()
		return
	}
	if g.isConnected() {
		g.mu.Lock()
		cur := g.netName
		g.mu.Unlock()
		if code := g.codeText(); code != "" && code != cur {
			g.logf("[网络] 按新连接码重新连接…")
			g.onConnectOnly()
			return
		}
		g.onDisconnect()
		return
	}
	g.onConnectOnly()
}

// onDisconnect: 断开网络（停核心 + 接收监听），清空设备列表，按钮回到「连接」
func (g *etfGUI) onDisconnect() {
	g.mu.Lock()
	if g.busy || g.connectCancel != nil {
		g.mu.Unlock()
		g.setStatus("当前任务尚未完成，请稍后重试")
		return
	}
	g.busy = true
	g.mu.Unlock()
	g.setStatus("正在断开网络…")
	go func() {
		defer core.RecoverPanic("onDisconnect")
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
		g.waitUI(func() { g.shareBtn.SetText("开始共享"); g.stopClipSync() }) // 断开网络时停止剪贴板同步（开关勾选状态保留，重连后自动恢复）

		if rl != nil {
			rl.Stop()
		}
		core.StopNetwork(func(s string) { g.logf("%s", s) })

		g.uiSync(func() {
			clearCombo(g.peerCB)
			clearCombo(g.mountCB)
			g.peerCB.SetModel([]string{})
			g.mountCB.SetModel([]string{})
		})
		g.setStatus("已断开网络，可重新连接")
		g.logf("[网络] 已手动断开")
		g.syncConnectBtn()
	}()
}

// onConnectOnly: 连接网络 + 自动发现节点
func (g *etfGUI) resumeServices() {
	g.uiSync(func() {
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
		if g.clipSyncCB.Checked() {
			g.applyClipSync(true)
		}
		if g.shareOn && !active {
			g.onShareToggle()
		}
	})
}

func (g *etfGUI) onConnectOnly() {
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
	g.uiSync(func() { g.statusLB.SetText("正在连接网络…") })
	go func() {
		defer core.RecoverPanic("onConnect")
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
			g.resumeServices()
		}()
		if err := g.ensureNet(name, secret); err != nil {
			g.connectionError(err)
			return
		}
		g.refreshPeersAsync()
		g.startPolling()
	}()
}
