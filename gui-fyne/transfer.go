package main

import (
	"fmt"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"

	"etf/core"
)

// validateSoft: 校验连接码
func (g *fyneGUI) validateSoft() (name string, ok bool) {
	name = g.codeText()
	if name == "" {
		g.setStatus("请先填写连接码")
		return "", false
	}
	return name, true
}

// send: 组网（若未连）+ 发送文件
func (g *fyneGUI) send(paths []string) {
	g.mu.Lock()
	if g.busy {
		g.mu.Unlock()
		g.logf("正在传输中，请等待当前任务完成")
		return
	}
	g.busy = true
	g.mu.Unlock()

	g.setStatus("正在连接网络…")
	g.setBar(0)

	go func() {
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
		}()

		name, ok := g.validateSoft()
		if !ok {
			return
		}
		if err := g.ensureNet(name); err != nil {
			g.setStatus("连接失败: " + err.Error())
			g.logf("[网络] 连接失败: %v", err)
			return
		}

		// 还没发现过设备就先搜一轮
		g.mu.Lock()
		havePeers := len(g.peers) > 0
		g.mu.Unlock()
		if !havePeers {
			g.refreshPeers()
		}

		var sel string
		fyne.DoAndWait(func() { sel = g.peerSel.Selected })
		g.mu.Lock()
		peers := g.peers
		g.mu.Unlock()
		if sel == "" && len(peers) == 1 {
			g.ui(func() { g.peerSel.SetSelected(displayOf(peers[0])) })
			sel = displayOf(peers[0])
		}
		target := g.peerAddr(sel)
		if target == "" {
			g.setStatus("请选择要发送给的设备（或点击刷新设备）")
			g.logf("[发送] 未选择目标设备，已取消")
			return
		}
		g.ui(func() { saveCfg(g.currentCfg()) })

		g.setStatus("发送中…")
		start := time.Now()
		err := core.SendFiles(target, paths, func(p core.SendProgress) {
			switch {
			case p.FileSize == -1:
				g.logf("跳过(不存在): %s", p.File)
			case p.FileSize == -2:
				g.logf("跳过(暂不支持目录): %s", p.File)
			case p.DoneFile:
				g.logf("✔ 完成: %s（%s）", p.File, core.Human(p.FileSize))
			default:
				pct := float64(p.Done) / float64(max64(p.FileSize, 1))
				g.setBar(pct)
				g.setStatus(fmt.Sprintf("发送中 (%d/%d): %s  %d%%",
					p.FileIdx+1, p.FileCount, p.File, int(pct*100)))
			}
		})
		if err != nil {
			g.setStatus("发送失败: " + err.Error())
			g.logf("✘ 发送失败: %v", err)
			return
		}
		g.setBar(1)
		g.setStatus(fmt.Sprintf("完成 ✔ 共 %d 个文件，耗时 %.1f 秒", len(paths), time.Since(start).Seconds()))
		g.logf("[发送] 全部完成 → %s（%.1f 秒）", target, time.Since(start).Seconds())
	}()
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func (g *fyneGUI) onBrowse() {
	if _, ok := g.validateSoft(); !ok {
		return
	}
	dlg := dialog.NewFileOpen(func(rc fyne.URIReadCloser, err error) {
		if err != nil || rc == nil {
			return
		}
		p := rc.URI().Path()
		rc.Close()
		g.send([]string{p})
	}, g.w)
	dlg.Resize(fyne.NewSize(700, 500))
	dlg.Show()
}

// onBrowseDir: 选择接收文件保存目录
func (g *fyneGUI) onBrowseDir() {
	dlg := dialog.NewFolderOpen(func(lu fyne.ListableURI, err error) {
		if err != nil || lu == nil {
			return
		}
		dir := lu.Path()
		g.saveLE.SetText(dir)
		saveCfg(g.currentCfg())
		g.logf("[接收] 保存目录已设置: %s（若已连接网络，下次连接后生效）", dir)
	}, g.w)
	dlg.Resize(fyne.NewSize(700, 500))
	dlg.Show()
}
