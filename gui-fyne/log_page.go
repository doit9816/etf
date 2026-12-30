package main

import (
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"etf/core"
)

// Keep long diagnostics out of Fyne's word wrapping and cursor layout.
// Only visible rows are rendered. Selecting a row shows the full line.
func (g *fyneGUI) buildLogPage() fyne.CanvasObject {
	g.logList = widget.NewList(func() int { return len(g.logLines) }, func() fyne.CanvasObject {
		l := widget.NewLabel("")
		l.Truncation = fyne.TextTruncateEllipsis
		return l
	}, func(i widget.ListItemID, o fyne.CanvasObject) {
		if i >= 0 && i < len(g.logLines) {
			r := []rune(g.logLines[i])
			if len(r) > 160 {
				r = append(r[:160], '…')
			}
			o.(*widget.Label).SetText(string(r))
		}
	})
	g.logList.OnSelected = func(i widget.ListItemID) {
		g.logList.UnselectAll()
		if i < 0 || i >= len(g.logLines) {
			return
		}
		line := widget.NewLabel(g.logLines[i])
		line.Selectable = true
		view := container.NewScroll(line)
		view.SetMinSize(fyne.NewSize(480, 100))
		dialog.ShowCustom("日志详情", "关闭", view, g.w)
	}
	return container.NewBorder(widget.NewLabel("点击记录可查看和复制完整内容"), nil, nil, nil, pageCard(g.logList))
}
func (g *fyneGUI) appendLog(line string) {
	g.logText = core.RecentLog(g.logText + line)
	g.logLines = strings.Split(strings.TrimSuffix(g.logText, "\n"), "\n")
	if g.logList != nil {
		g.logList.Refresh()
		g.logList.ScrollToBottom()
	}
}
