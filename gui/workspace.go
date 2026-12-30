//go:build windows

package main

import (
	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"

	"etf/core"
	"etf/core/desktop"
)

var (
	paper    = walk.RGB(255, 255, 255)
	rail     = walk.RGB(245, 248, 253)
	dropTint = walk.RGB(240, 246, 255)
	ink      = walk.RGB(23, 39, 66)
	muted    = walk.RGB(83, 101, 128)
	blue     = walk.RGB(41, 95, 229)
)

type workspaceView struct {
	heading, network *walk.Label
	pages            []*walk.Composite
	nav              []*actionButton
	actions          []*actionButton
	pictures         map[string]*walk.Bitmap
}

func (g *workspaceView) selectPage(i int) {
	if i < 0 || i >= len(g.pages) {
		return
	}
	parent := g.pages[i].Parent()
	parent.SetSuspended(true)
	defer parent.SetSuspended(false)
	for n, p := range g.pages {
		active := n == i
		p.SetVisible(active)
		g.nav[n].selected = active
		g.nav[n].Invalidate()
	}
	g.heading.SetText(desktop.Pages[i].Title)
}

func row(items ...Widget) Composite {
	h := 34
	for i, w := range items {
		if box, ok := w.(ComboBox); ok {
			items[i] = dropdownFrame(box)
		}
		if e, ok := w.(LineEdit); ok {
			items[i] = inputFrame(e)
		}
		if cw, ok := w.(CustomWidget); ok && cw.MinSize.Height > h {
			h = cw.MinSize.Height
		}
	}
	return Composite{MaxSize: Size{Height: h}, Layout: HBox{MarginsZero: true, Spacing: 10}, Children: items}
}
func column(gap int, items ...Widget) Composite {
	for i, w := range items {
		if cb, ok := w.(CheckBox); ok {
			items[i] = row(cb, HSpacer{})
		}
	}
	return Composite{Layout: VBox{MarginsZero: true, Spacing: gap}, Children: items}
}
func title(s string) Label {
	return Label{Text: s, TextColor: ink, Font: Font{Family: "Microsoft YaHei UI", PointSize: 12, Bold: true}}
}
func hint(s string) Label { return Label{Text: s, TextColor: muted} }
func field(s string) Label {
	return Label{Text: s, TextColor: muted, MinSize: Size{Width: 68}, MaxSize: Size{Width: 68}}
}
func (g *etfGUI) workspace(cfg guiConfig) MainWindow {
	contents := []Composite{g.buildTransferTab(cfg), g.buildShareTab(cfg), g.buildClipboardTab(cfg), g.buildShotTab(cfg), g.buildNotes(), g.buildSettingsTab(cfg),
		card(borderless{TextEdit{AssignTo: &g.logTE, ReadOnly: true, VScroll: true}, func() walk.Widget { return g.logTE }})}
	g.pages = make([]*walk.Composite, len(contents))
	g.nav = make([]*actionButton, len(contents))
	nav := []Widget{row(g.artwork("brand", 38, 38, rail), Label{Text: "ETF 快传", TextColor: ink, Font: Font{Family: "Microsoft YaHei UI", PointSize: 14, Bold: true}}), VSpacer{Size: 16}}
	stack := Composite{StretchFactor: 100, Layout: VBox{MarginsZero: true, SpacingZero: true}}
	for i, page := range desktop.Pages {
		if i == 5 {
			nav = append(nav, VSpacer{StretchFactor: 100}, VSpacer{Size: 6})
		}
		nav = append(nav, g.button(&g.nav[i], page.Title, 156, navigation, page.Icon, func() { g.selectPage(i) }))
		g.nav[i].selected = i == 0
		body := contents[i]
		body.AssignTo = &g.pages[i]
		body.Visible = i == 0
		stack.Children = append(stack.Children, body)
	}
	nav = append(nav, VSpacer{Size: 6}, row(g.button(nil, "检查更新", 78, quiet, "", g.onCheckUpdate), g.button(nil, "关于", 64, quiet, "", g.onAbout)), Label{Text: "v" + core.AppVersion, TextColor: muted, Alignment: AlignHCenterVCenter})
	side := Composite{MinSize: Size{Width: 184}, MaxSize: Size{Width: 184}, Background: SolidColorBrush{Color: rail}, Layout: VBox{Margins: Margins{Left: 14, Right: 14, Top: 24, Bottom: 18}, Spacing: 7}, Children: nav}
	header := row(Label{AssignTo: &g.heading, Text: desktop.Pages[0].Title, TextColor: ink, Font: Font{Family: "Microsoft YaHei UI", PointSize: 16, Bold: true}}, HSpacer{},
		hint("连接码"), LineEdit{AssignTo: &g.nameLE, MinSize: Size{Width: 158}, MaxSize: Size{Width: 180}, CueBanner: "输入相同的连接码", Text: cfg.Name, OnTextChanged: g.onCodeChanged},
		g.button(&g.connectBtn, "连接", 76, primary, "", g.onConnectToggle))
	footer := row(Label{AssignTo: &g.network, Text: "●  未连接", TextColor: muted}, HSpacer{Size: 8}, Label{StretchFactor: 100, AssignTo: &g.statusLB, EllipsisMode: EllipsisEnd, TextColor: muted, Text: "使用相同的连接码，与其他设备连接"})
	header.MaxSize = Size{Height: 36}
	footer.MaxSize = Size{Height: 24}
	main := Composite{StretchFactor: 100, Layout: VBox{Margins: Margins{Left: 28, Right: 28, Top: 21, Bottom: 16}, Spacing: 10}, Children: []Widget{header, stack, ProgressBar{AssignTo: &g.bar, MinValue: 0, MaxValue: 100, MinSize: Size{Height: 5}, MaxSize: Size{Height: 5}}, footer}}
	return MainWindow{AssignTo: &g.mw, Title: appTitle(), Background: SolidColorBrush{Color: paper}, Font: Font{Family: "Microsoft YaHei UI", PointSize: 10}, MinSize: Size{Width: 816, Height: 590}, Size: Size{Width: 940, Height: 660}, Layout: HBox{MarginsZero: true, SpacingZero: true}, Children: []Widget{side, main}}
}
