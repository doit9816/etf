package main

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"etf/core"
	"etf/core/desktop"
)

// Keep each page alive so selections, scroll positions and transfer state survive navigation.
func (g *fyneGUI) workspace(cfg guiConfig) fyne.CanvasObject {
	g.initControls(cfg)
	pages := []fyne.CanvasObject{g.buildTransferTab(), g.buildShareTab(), g.buildClipboardTab(cfg), g.buildShotTab(cfg), g.buildSettingsTab(cfg), g.buildLogPage()}
	g.heading = label("")
	g.heading.SizeName = theme.SizeNameHeadingText
	body := container.NewStack()
	g.nav = make([]*widget.Button, len(pages))
	brand := label("ETF 快传")
	brand.SizeName = theme.SizeNameSubHeadingText
	nav := container.NewVBox(inset(12, 4, container.NewHBox(illustration("brand", 36, 36), brand)))
	bottom := container.NewVBox(widget.NewSeparator())
	selectPage := func(idx int) {
		for i, b := range g.nav {
			icon := desktop.Pages[i].Icon
			b.Importance = widget.LowImportance
			if i == idx {
				b.Importance = widget.HighImportance
				icon += "_dark"
			} else if fyne.CurrentApp().Settings().ThemeVariant() != theme.VariantLight {
				icon += "_dark"
			}
			b.SetIcon(art(icon))
			b.Refresh()
		}
		g.heading.SetText(desktop.Pages[idx].Title)
		body.Objects = []fyne.CanvasObject{pages[idx]}
		body.Refresh()
	}
	for i, p := range desktop.Pages {
		b := widget.NewButton(p.Title, func() { selectPage(i) })
		b.Alignment = widget.ButtonAlignLeading
		g.nav[i] = b
		if i < 4 {
			nav.Add(b)
		} else {
			bottom.Add(b)
		}
	}
	selectPage(0)
	update := widget.NewButton("检查更新", g.onCheckUpdate)
	about := widget.NewButton("关于", g.onAbout)
	update.Importance = widget.LowImportance
	about.Importance = widget.LowImportance
	bottom.Add(widget.NewSeparator())
	bottom.Add(container.NewCenter(container.NewHBox(update, about)))
	bottom.Add(container.NewCenter(widget.NewLabel("v" + core.AppVersion)))
	tint := canvas.NewRectangle(color.NRGBA{90, 128, 206, 17})
	tint.SetMinSize(fyne.NewSize(184, 0))
	sidebar := container.NewStack(tint, inset(12, 14, container.NewBorder(nav, bottom, nil, nil)))
	header := container.NewBorder(nil, nil, g.heading, container.NewHBox(widget.NewLabel("连接码"), minWidth(g.nameLE, 176), minWidth(g.connectBtn, 76)))
	g.network = widget.NewLabel("●  未连接")
	footer := container.NewVBox(g.bar, widget.NewSeparator(), container.NewBorder(nil, nil, g.network, nil, g.statusLB))
	content := container.NewBorder(container.NewVBox(header, inset(6, 0, widget.NewSeparator())), footer, nil, nil, body)
	return container.NewBorder(nil, nil, sidebar, nil, inset(18, 26, content))
}
