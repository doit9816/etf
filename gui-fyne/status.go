package main

import (
	"fmt"
	"time"

	"fyne.io/fyne/v2"

	"etf/core"
	views "etf/core/desktop"
)

// ui: 把 UI 更新调度到主线程（后台协程也安全）
func (g *fyneGUI) ui(fn func()) { fyne.Do(fn) }

func (g *fyneGUI) logf(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	writeLog(msg)
	now := time.Now().Format("15:04:05")
	g.ui(func() {
		g.appendLog(fmt.Sprintf("[%s] %s\n", now, msg))
		if views.ShowInStatus(msg) {
			g.statusLB.SetText(core.StatusLine(msg))
		}

	})
}

func (g *fyneGUI) setStatus(s string) { g.ui(func() { g.statusLB.SetText(core.StatusLine(s)) }) }
func (g *fyneGUI) setBar(v float64) {
	g.ui(func() {
		g.bar.SetValue(v)
		if v > 0 && v < 1 {
			g.bar.Show()
		} else {
			g.bar.Hide()
		}
	})
}
