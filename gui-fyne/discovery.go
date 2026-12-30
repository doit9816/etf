package main

import (
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"

	"fyne.io/fyne/v2"

	"etf/core"
)

// refreshPeers: 发现网段内的可发送节点，填入下拉框
// refreshPeersAsync: 后台扫描设备（不占用 busy）。
// 扫描耗时可长达数十秒（网段探测），放在 busy 里会导致扫描期间
// 点共享/挂载全部提示「程序正忙」。独立 scanning 标志只防止并发扫描。
func (g *fyneGUI) refreshPeersAsync() {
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

func (g *fyneGUI) refreshPeers() {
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

	var items []string
	for _, p := range peers {
		items = append(items, displayOf(p))
	}
	g.ui(func() {
		g.peerSel.Options = items
		g.mountSel.Options = items
		g.peerSel.Refresh()
		g.mountSel.Refresh()
		g.peerSel.ClearSelected()
		g.mountSel.ClearSelected()
		// 只有一台设备时才自动选中，多台留空避免误发给别人
		if len(items) == 1 {
			g.peerSel.SetSelected(items[0])
			g.mountSel.SetSelected(items[0])
		}
	})

	if len(peers) == 0 {
		g.setStatus("未发现设备，请核对双方连接码、虚拟网段和接收端口 9321")
		g.logf("[发现] 未发现设备。仅扫描本机 %s 所在的 /24 网段，请核对双方连接码、虚拟地址及 9321 监听", vip)
	} else if len(peers) == 1 {
		g.setStatus("已发现 1 台设备，默认选中，可直接发送或挂载")
		g.logf("[发现] 已发现 1 台设备，自动选中: %s", displayOf(peers[0]))
	} else {
		g.setStatus(fmt.Sprintf("发现 %d 台设备，请在「发送给 / 挂载设备」里选择目标", len(peers)))
		g.logf("[发现] 发现 %d 台设备，请手动选择目标", len(peers))
	}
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
func (g *fyneGUI) startPolling() {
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
func (g *fyneGUI) stopPolling() {
	g.mu.Lock()
	if g.pollStart && g.pollDone != nil {
		close(g.pollDone)
	}
	g.pollStart = false
	g.mu.Unlock()
}

// pollOnce: 一轮轻量发现 + 差异更新。列表没变就不动 UI，
// 变了也保留用户当前选中的目标（除非那台设备已下线）。
func (g *fyneGUI) pollOnce() {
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
	var prevSel string
	fyne.DoAndWait(func() { prevSel = g.peerSel.Selected })
	if vip == "" {
		g.mu.Lock()
		g.scanning = false
		g.mu.Unlock()
		return
	}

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

	g.ui(func() {
		g.peerSel.Options = items
		g.mountSel.Options = items
		g.peerSel.Refresh()
		g.mountSel.Refresh()
		valid := false
		for _, item := range items {
			if item == g.mountSel.Selected {
				valid = true
			}
		}
		if !valid {
			g.mountSel.ClearSelected()
		}
		if prevSelValid {
			g.peerSel.SetSelected(prevSel)

		} else {
			g.peerSel.ClearSelected()
			if len(items) == 1 {
				g.peerSel.SetSelected(items[0])
				g.mountSel.SetSelected(items[0])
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

// peerAddr: 从下拉框选中项解析 IP:端口
func (g *fyneGUI) peerAddr(sel string) string {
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
func (g *fyneGUI) peerIP(sel string) string {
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

// onRefresh: 刷新设备列表（未连接则先连接）
func (g *fyneGUI) onRefresh() {
	g.mu.Lock()
	busy, vip := g.busy, g.localVIP
	g.mu.Unlock()
	if busy {
		g.setStatus("当前任务尚未完成，请稍后重试")
		return
	}
	if vip == "" {
		name, ok := g.validateSoft()
		if !ok {
			return
		}
		g.mu.Lock()
		g.busy = true
		g.mu.Unlock()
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
		return
	}
	g.refreshPeersAsync()
}

/* ---------------- 磁盘共享 ---------------- */
