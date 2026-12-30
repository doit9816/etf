//go:build windows

package main

import (
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"

	"github.com/lxn/walk"

	"etf/core"
)

// refreshPeersAsync: 后台扫描设备（不占用 busy）。
// 扫描耗时可长达数十秒（网段探测），放在 busy 里会导致扫描期间
// 点共享/挂载/发送全部提示「程序正忙」。独立 scanning 标志只防止并发扫描。
func (g *etfGUI) refreshPeersAsync() {
	g.mu.Lock()
	if g.scanning && g.scanEpoch == g.netEpoch {
		g.mu.Unlock()
		g.setStatus("正在扫描设备，请稍候…")
		return
	}
	epoch := g.netEpoch
	g.scanEpoch = epoch
	g.scanning = true
	g.mu.Unlock()
	go func() {
		defer core.RecoverPanic("refreshPeersAsync")
		defer func() {
			g.mu.Lock()
			if epoch == g.scanEpoch {
				g.scanning = false
			}
			g.mu.Unlock()
		}()
		g.refreshPeers()
	}()
}

// refreshPeers: 自动发现网段内的可发送节点，填入下拉框
func (g *etfGUI) refreshPeers() {
	g.mu.Lock()
	epoch := g.netEpoch
	vip := g.localVIP
	g.mu.Unlock()
	if vip == "" {
		g.setStatus("尚未连接网络")
		return
	}
	g.setStatus("正在搜索网络中的设备…")
	peers := core.DiscoverPeers(vip+"/24", vip, defaultPort, func(s string) { g.logf("%s", s) })

	g.mu.Lock()
	if g.localVIP != vip || g.netEpoch != epoch {
		g.mu.Unlock()
		return
	}
	g.peers = peers
	g.mu.Unlock()

	// 下拉框填充：主机名优先展示，附加 IP
	var items []string
	for _, p := range peers {
		if p.Host != "" {
			items = append(items, fmt.Sprintf("%s (%s)", p.Host, p.IP))
		} else {
			items = append(items, p.IP)
		}
	}
	g.uiSync(func() {
		g.peerCB.SetModel(items)
		g.mountCB.SetModel(items)
	})

	if len(peers) == 0 {
		g.uiSync(func() {
			clearCombo(g.peerCB)
			clearCombo(g.mountCB)
		})
		g.setStatus("未发现设备，请核对双方连接码、虚拟网段和接收端口 9321")
		g.logf("[发现] 未发现设备。仅扫描本机 %s 所在的 /24 网段，请核对双方连接码、虚拟地址及 9321 监听", vip)
	} else if len(peers) == 1 {
		// 只有一台设备：直接选中，不用手动挑
		sel := items[0]
		g.uiSync(func() {
			selectCombo(g.peerCB, 0, sel)
			selectCombo(g.mountCB, 0, sel)
		})
		g.setStatus("已发现 1 台设备，默认选中，可直接发送或挂载")
		g.logf("[发现] 已发现 1 台设备，自动选中: %s", sel)
	} else {
		// 多台设备：清空，避免误发给别人
		g.uiSync(func() {
			clearCombo(g.peerCB)
			clearCombo(g.mountCB)
		})
		g.setStatus(fmt.Sprintf("发现 %d 台设备，请在「发送给 / 挂载设备」里选择目标", len(peers)))
		g.logf("[发现] 发现 %d 台设备，请手动选择目标", len(peers))
	}
}

// selectCombo: 选中下拉框第 idx 项（可编辑 ComboBox 需要同时设索引和文本）
func selectCombo(cb *walk.ComboBox, idx int, text string) {
	if cb == nil {
		return
	}
	cb.SetCurrentIndex(idx)
	cb.SetText(text)
}

// clearCombo: 清空下拉框选择
func clearCombo(cb *walk.ComboBox) {
	if cb == nil {
		return
	}
	cb.SetCurrentIndex(-1)
	cb.SetText("")
}

func displayOf(p core.PeerInfo) string {
	if p.Host != "" {
		return fmt.Sprintf("%s (%s)", p.Host, p.IP)
	}
	return p.IP
}

/* ---------------- 设备自动刷新轮询 ---------------- */

// startPolling: 连接成功后启动设备自动刷新（每 30 秒一次轻量轮询）。
// 让后来上线的设备不用手动点「刷新」就自动出现在列表里。
func (g *etfGUI) startPolling() {
	g.mu.Lock()
	if g.pollStart || g.localVIP == "" {
		g.mu.Unlock()
		return
	}
	g.pollStart = true
	g.pollDone = make(chan struct{})
	done := g.pollDone
	g.mu.Unlock()
	go func() {
		defer core.RecoverPanic("startPolling")
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				g.pollOnce()
			}
		}
	}()
}

// stopPolling: 断开网络时停止轮询
func (g *etfGUI) stopPolling() {
	g.mu.Lock()
	if g.pollStart && g.pollDone != nil {
		close(g.pollDone)
	}
	g.pollStart = false
	g.mu.Unlock()
}

// pollOnce: 一轮轻量发现 + 差异更新。列表没变就不动 UI，
// 变了也保留用户当前填写的目标（除非那台设备已下线）。
func (g *etfGUI) pollOnce() {
	g.mu.Lock()
	if g.scanning && g.scanEpoch == g.netEpoch {
		g.mu.Unlock()
		return
	}
	g.scanning = true
	g.scanEpoch = g.netEpoch
	epoch := g.netEpoch
	vip := g.localVIP
	g.mu.Unlock()
	if vip == "" {
		g.mu.Lock()
		g.scanning = false
		g.mu.Unlock()
		return
	}

	// 注意：Synchronize 是异步投递，要拿 UI 线程里的值必须经 channel 阻塞等待，
	// 否则读到的永远是零值（同 syncMountBtns 的修法）
	selCh := make(chan string, 1)
	g.uiSync(func() { selCh <- safeComboText(g.peerCB) })
	prevSel := <-selCh

	peers := core.PollPeers(vip, defaultPort)

	g.mu.Lock()
	if g.scanEpoch == epoch {
		g.scanning = false
	}
	if g.localVIP != vip || g.netEpoch != epoch {
		g.mu.Unlock()
		return
	}
	if !peersEqual(g.peers, peers) {
		g.peers = peers
	} else {
		g.mu.Unlock()
		return
	}
	prevSelValid := false
	var items []string
	for _, p := range peers {
		items = append(items, displayOf(p))
		if displayOf(p) == prevSel {
			prevSelValid = true
		}
	}
	g.mu.Unlock()

	g.uiSync(func() {
		prevMount := safeComboText(g.mountCB)
		g.peerCB.SetModel(items)
		g.mountCB.SetModel(items)
		clearCombo(g.mountCB)
		for i, item := range items {
			if item == prevMount || len(items) == 1 {
				selectCombo(g.mountCB, i, item)
			}
		}
		if prevSelValid {
			g.peerCB.SetText(prevSel)

		} else {
			clearCombo(g.peerCB)
			if len(items) == 1 {
				selectCombo(g.peerCB, 0, items[0])
				selectCombo(g.mountCB, 0, items[0])
			} else if len(peers) > 1 {
				g.logf("[发现] 设备列表已更新，共 %d 台，请重新选择目标", len(peers))
			}
		}
	})
	if len(peers) > 0 {
		g.logf("[发现] 自动刷新: %d 台设备在线", len(peers))
	}
}

// peersEqual: 判断两份设备列表是否一致（按 IP+Port 比对，主机名变化不触发刷新）
func peersEqual(a, b []core.PeerInfo) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].IP != b[i].IP || a[i].Port != b[i].Port {
			return false
		}
	}
	return true
}

// peerAddr: 从下拉框选中的显示文本解析出 IP:端口
func (g *etfGUI) peerAddr(sel string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, p := range g.peers {
		if displayOf(p) == sel {
			return core.NormalizeTo(p.IP + ":" + p.Port)
		}
	}
	// 手动输入：可能直接是 IP 或 IP:端口
	if sel != "" {
		return core.NormalizeTo(sel)
	}
	return ""
}

// peerIP: 从下拉框选中项解析出设备虚拟 IP（挂载时端口另配）
func (g *etfGUI) peerIP(sel string) string {
	// 优先从显示文本解析：「主机名 (10.x.x.x)」或纯 IP，不依赖下拉内部状态
	if sel != "" {
		if m := ipInTextRe.FindStringSubmatch(sel); m != nil {
			return m[1]
		}
		if h, _, err := net.SplitHostPort(sel); err == nil {
			return h
		}
		return strings.TrimSpace(sel)
	}
	// 下拉没有选中文本时兜底：只有一台设备就默认它
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.peers) == 1 {
		return g.peers[0].IP
	}
	return ""
}

var ipInTextRe = regexp.MustCompile(`\((\d{1,3}(?:\.\d{1,3}){3})\)`)

// onRefresh: 刷新设备列表
func (g *etfGUI) onRefresh() {
	g.mu.Lock()
	busy, vip := g.busy || g.connectCancel != nil, g.localVIP
	g.mu.Unlock()
	if busy {
		g.setStatus("当前任务尚未完成，请稍后重试")
		return
	}
	if vip == "" {
		// 未连接则先连接再扫
		name, secret, ok := g.validateSoft()
		if !ok {
			return
		}
		g.mu.Lock()
		g.busy = true
		g.mu.Unlock()
		go func() {
			defer core.RecoverPanic("onRefreshConnect")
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
		return
	}
	g.refreshPeersAsync()
}

/* ---------------- 磁盘共享 ---------------- */
