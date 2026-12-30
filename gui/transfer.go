//go:build windows

package main

import (
	"fmt"
	"time"

	"github.com/lxn/walk"

	"etf/core"
)

// validate: 读取并校验配置，保存供下次使用
func (g *etfGUI) validate() (name, secret, target string, ok bool) {
	name = g.codeText()
	secret = core.DefaultSecret // 界面不再暴露秘钥，固定内置值
	target = safeComboText(g.peerCB)
	if name == "" {
		g.uiSync(func() { g.statusLB.SetText("请先填写连接码") })
		return
	}
	if target == "" {
		g.uiSync(func() { g.statusLB.SetText("请先连接网络并选择要发送给的设备") })
		return
	}
	target = core.NormalizeTo(target)
	saveCfg(g.currentCfg())
	return name, secret, target, true
}

// send: 组网（若未连）+ 发送文件
func (g *etfGUI) send(paths []string) {
	g.mu.Lock()
	if g.busy || g.connectCancel != nil {
		g.mu.Unlock()
		g.logf("正在传输中，请等待当前任务完成")
		return
	}
	g.busy = true
	g.mu.Unlock()

	g.uiSync(func() {
		g.statusLB.SetText("正在连接网络…")
		g.bar.SetValue(0)
	})

	go func() {
		defer core.RecoverPanic("onSend")
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
		}()

		name, secret, ok := g.validateSoft()
		if !ok {
			return
		}
		if err := g.ensureNet(name, secret); err != nil {
			g.connectionError(err)
			return
		}

		// 还没发现过设备就先搜一轮
		g.mu.Lock()
		havePeers := len(g.peers) > 0
		g.mu.Unlock()
		if !havePeers {
			g.refreshPeers()
		}

		// 解析目标：下拉选择优先；只有一个节点时自动选中
		var sel string
		g.waitUI(func() { sel = safeComboText(g.peerCB) })
		g.mu.Lock()
		peers := g.peers
		g.mu.Unlock()
		if sel == "" && len(peers) == 1 {
			g.uiSync(func() { g.peerCB.SetText(displayOf(peers[0])) })
			sel = displayOf(peers[0])
		}
		target := g.peerAddr(sel)
		if target == "" {
			g.setStatus("请选择要发送给的设备（或点击刷新设备）")
			g.logf("[发送] 未选择目标设备，已取消")
			return
		}
		g.uiSync(func() { saveCfg(g.currentCfg()) })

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
				pct := int(p.Done * 100 / max64(p.FileSize, 1))
				g.uiSync(func() {
					g.bar.SetValue(int(pct))
					g.showStatusLine(fmt.Sprintf("发送中 (%d/%d): %s  %d%%",
						p.FileIdx+1, p.FileCount, p.File, pct))
				})
			}
		})
		if err != nil {
			g.setStatus("发送失败: " + err.Error())
			g.logf("✘ 发送失败: %v", err)
			return
		}
		g.uiSync(func() { g.bar.SetValue(100) })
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

// validateSoft: 只校验连接码（不校验目标节点）
func (g *etfGUI) validateSoft() (name, secret string, ok bool) {
	name = g.codeText()
	if name == "" {
		g.uiSync(func() { g.statusLB.SetText("请先填写连接码") })
		return "", "", false
	}
	return name, core.DefaultSecret, true
}

func (g *etfGUI) onBrowse() {
	if _, _, ok := g.validateSoft(); !ok {
		return
	}
	dlg := walk.FileDialog{
		Title:  "选择要发送的文件（可多选）",
		Filter: "所有文件 (*.*)|*.*",
	}
	if accepted, err := dlg.ShowOpenMultiple(g.mw); err != nil || !accepted || len(dlg.FilePaths) == 0 {
		return
	}
	g.send(dlg.FilePaths)
}

// onBrowseDir: 选择接收文件保存目录（对话框选目录，立即持久化）
func (g *etfGUI) onBrowseDir() {
	dlg := walk.FileDialog{
		Title: "选择接收文件保存目录",
	}
	if accepted, err := dlg.ShowBrowseFolder(g.mw); err != nil || !accepted || dlg.FilePath == "" {
		return
	}
	dir := dlg.FilePath
	g.saveLE.SetText(dir)
	saveCfg(g.currentCfg())
	g.logf("[接收] 保存目录已设置: %s（若已连接网络，下次连接后生效）", dir)
}
