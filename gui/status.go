//go:build windows

package main

import (
	"fmt"
	"time"

	"etf/core"
	views "etf/core/desktop"
)

// uiSync: 把 UI 更新投递到 walk UI 线程，并兜底闭包内的 panic。
//
// 必须所有 UI 回调都走这里：walk 的 UI 回调运行在 UI 线程（窗口消息循环）里，
// 不属于任何 goroutine 的 defer recover 覆盖范围——一旦回调里 panic（例如
// TableModel.PublishRowsReset、控件未就绪时的 nil 指针），会直接带崩整个进程，
// 且 windowsgui 编译下堆栈无处输出，表现为「静默退出、查不到原因」。
// waitUI 只供后台任务读取控件，Walk 的 Synchronize 仅投递回调。
func (g *etfGUI) waitUI(fn func()) {
	done := make(chan struct{})
	g.uiSync(func() { defer close(done); fn() })
	<-done
}
func (g *etfGUI) uiSync(fn func()) {
	g.mw.Synchronize(func() {
		defer core.RecoverPanic("uiSync")
		fn()
	})
}

func (g *etfGUI) logf(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	writeLog(msg)
	now := time.Now().Format("15:04:05")
	g.uiSync(func() {
		if views.ShowInStatus(msg) {
			g.showStatusLine(msg)
		}
		line := fmt.Sprintf("[%s] %s\r\n", now, msg)
		if g.logTE.TextLength()+len(line) > 24000 {
			g.logTE.SetText(core.RecentLog(g.logTE.Text() + line))
			n := g.logTE.TextLength()
			g.logTE.SetTextSelection(n, n)
			g.logTE.ScrollToCaret()
		} else {
			g.logTE.AppendText(line)
		}
	})
}

func (g *etfGUI) showStatusLine(s string) {
	line := core.StatusLine(s)
	g.statusLB.SetText(truncateRunes(line, 160))
	g.statusLB.SetToolTipText(truncateRunes(line, 512))
}

func (g *etfGUI) setStatus(s string) {
	g.uiSync(func() {
		g.showStatusLine(s)
		// 托盘菜单/悬浮提示同步状态，缩到托盘后也能看出在干什么
		if g.trayStatus != nil {
			_ = g.trayStatus.SetText("状态: " + truncateRunes(s, 50))
		}
		if g.ni != nil {
			_ = g.ni.SetToolTip(truncateRunes("etf 快传 · "+s, 100))
		}
	})
}
