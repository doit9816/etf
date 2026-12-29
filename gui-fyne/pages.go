package main

import (
	"image/color"
	"runtime"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// buildTransferTab owns the file-transfer page layout. Event handlers stay on
// fyneGUI so the view does not own network or transfer state.
func (g *fyneGUI) buildTransferTab() fyne.CanvasObject {
	browse := widget.NewButtonWithIcon("浏览", theme.FolderOpenIcon(), g.onBrowseDir)
	refresh := widget.NewButtonWithIcon("刷新", theme.ViewRefreshIcon(), g.onRefresh)
	refresh.Importance = widget.LowImportance
	browse.Importance = widget.LowImportance
	send := widget.NewButton("选择文件发送…", g.onBrowse)
	send.Importance = widget.HighImportance
	area := canvas.NewRectangle(color.NRGBA{R: 55, G: 135, B: 239, A: 18})
	area.CornerRadius = 14
	area.StrokeColor = color.NRGBA{R: 55, G: 135, B: 239, A: 85}
	area.StrokeWidth = 1
	area.SetMinSize(fyne.NewSize(0, 200))
	hint := widget.NewLabelWithStyle("将文件拖到这里发送", fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
	icon := container.NewGridWrap(fyne.NewSize(46, 46), widget.NewIcon(theme.UploadIcon()))
	drop := container.NewStack(area, container.NewCenter(container.NewVBox(container.NewCenter(icon), hint, inset(8, 0, container.NewCenter(send)))))
	target := container.NewBorder(nil, nil, widget.NewLabel("发送给"), refresh, g.peerSel)
	receive := container.NewBorder(nil, nil, container.NewHBox(widget.NewIcon(theme.DownloadIcon()), widget.NewLabel("接收目录")), browse, g.saveLE)
	return container.NewBorder(inset(10, 0, target), inset(10, 0, receive), nil, nil, drop)
}

// buildShareTab owns the share and mount page layout.
func (g *fyneGUI) buildShareTab() fyne.CanvasObject {
	shareDirRow := container.NewBorder(nil, nil, widget.NewLabel("共享目录:"), widget.NewButton("浏览…", g.onBrowseShareDir), g.shareLE)
	shareCfgRow := container.NewHBox(widget.NewLabel("端口:"), container.NewGridWrap(fyne.NewSize(70, 36), g.sharePortLE), g.shareROCB)
	mountDeviceRow := container.NewBorder(nil, nil, widget.NewLabel("挂载设备:"), widget.NewButton("刷新设备", g.onRefresh), g.mountSel)
	var mountActionRow fyne.CanvasObject
	if runtime.GOOS == "windows" {
		mountActionRow = container.NewBorder(nil, nil, widget.NewLabel("盘符:"), nil,
			container.NewHBox(container.NewGridWrap(fyne.NewSize(56, 36), g.mountDriveLE), g.mountBtn, g.unmountBtn))
	} else {
		where := "自动挂载到 Finder「位置」"
		if runtime.GOOS != "darwin" {
			where = "由系统自动选择挂载位置"
		}
		mountActionRow = container.NewBorder(nil, nil, widget.NewLabel("操作:"), nil,
			container.NewHBox(g.mountBtn, g.unmountBtn, widget.NewLabel(where)))
	}
	if runtime.GOOS == "darwin" {
		mountActionRow = container.NewVBox(container.NewBorder(nil, nil, widget.NewLabel("在 Finder 的「位置」中打开"), g.mountBtn), container.NewBorder(nil, nil, widget.NewLabel("已挂载"), container.NewHBox(widget.NewButton("刷新", func() { go g.syncMountBtns() }), g.unmountBtn), g.mountedList))
	}
	g.shareBtn.Importance = widget.HighImportance
	g.mountBtn.Importance = widget.HighImportance
	return container.NewVScroll(container.NewPadded(container.NewVBox(
		widget.NewCard("共享本机文件夹", "", container.NewVBox(shareDirRow, container.NewBorder(nil, nil, nil, g.shareBtn, shareCfgRow))),
		widget.NewCard("挂载远端磁盘", "", container.NewVBox(mountDeviceRow, mountActionRow)))))
}

// buildClipboardTab owns the clipboard page layout and platform availability.
func (g *fyneGUI) buildClipboardTab(cfg guiConfig) fyne.CanvasObject {
	clipSupported := runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	g.clipSyncCB = widget.NewCheck("开启剪贴板同步", func(bool) { g.onClipSyncToggle() })
	if clipSupported {
		g.clipSyncCB.SetChecked(cfg.ClipSync)
	} else {
		g.clipSyncCB.SetChecked(false)
		g.clipSyncCB.Disable()
	}
	g.clipFilesCB = widget.NewCheck("同步文件和文件夹（仅本次运行）", func(on bool) {
		if g.clipSync != nil {
			g.clipSync.EnableFiles(on)
		}
	})
	if !clipSupported {
		g.clipFilesCB.Disable()
	}
	g.clipUIReady = true
	desc := "复制的文字和图片会同步到所有在线设备，可在另一台设备直接粘贴。"
	if !clipSupported {
		desc = "当前平台暂不支持剪贴板同步（Windows / macOS 可用）。"
	}
	details := widget.NewLabel(desc)
	details.Wrapping = fyne.TextWrapWord
	note := widget.NewLabel("双方开启后，只连接一台设备时，复制即开始传输。收到完成提示后，在文件夹中粘贴。\n中断后重新复制同一批文件可续传。每批最多 4096 项，请预留足够的缓存空间。")
	note.Wrapping = fyne.TextWrapWord
	return container.NewVScroll(container.NewPadded(container.NewVBox(
		widget.NewCard("文字与图片", "", container.NewVBox(g.clipSyncCB, details)),
		widget.NewCard("文件与文件夹", "需先开启剪贴板同步", container.NewVBox(g.clipFilesCB, note)))))
}

func inset(y, x float32, obj fyne.CanvasObject) fyne.CanvasObject {
	return container.New(layout.NewCustomPaddedLayout(y, y, x, x), obj)
}

// Keep each page alive so selections, scroll positions and transfer state survive navigation.
func (g *fyneGUI) workspace(cfg guiConfig, connection, footer, update fyne.CanvasObject) fyne.CanvasObject {
	pages := []struct {
		name string
		icon fyne.Resource
		body fyne.CanvasObject
	}{
		{"文件互传", theme.MailSendIcon(), g.buildTransferTab()},
		{"磁盘共享", theme.StorageIcon(), g.buildShareTab()},
		{"剪贴板同步", theme.ContentPasteIcon(), g.buildClipboardTab(cfg)},
		{"截屏贴图", theme.MediaPhotoIcon(), g.buildShotTab(cfg)},
		{"设置", theme.SettingsIcon(), g.buildSettingsTab(cfg)},
	}
	heading := widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	heading.SizeName = theme.SizeNameHeadingText
	body := container.NewStack()
	buttons := make([]*widget.Button, len(pages))
	brand := widget.NewLabelWithStyle("etf 快传", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	brand.SizeName = theme.SizeNameSubHeadingText
	nav := container.NewVBox(inset(14, 4, container.NewHBox(widget.NewIcon(theme.ComputerIcon()), brand)))
	selectPage := func(index int) {
		for i, b := range buttons {
			b.Importance = widget.LowImportance
			if i == index {
				b.Importance = widget.HighImportance
			}
			b.Refresh()
		}
		heading.SetText(pages[index].name)
		body.Objects = []fyne.CanvasObject{pages[index].body}
		body.Refresh()
	}
	for i, page := range pages {
		idx := i
		btn := widget.NewButtonWithIcon(page.name, page.icon, func() { selectPage(idx) })
		btn.Alignment = widget.ButtonAlignLeading
		buttons[i] = btn
		if i == len(pages)-1 {
			nav.Add(inset(8, 0, widget.NewSeparator()))
		}
		nav.Add(inset(2, 0, btn))
	}
	selectPage(0)
	tint := canvas.NewRectangle(color.NRGBA{R: 99, G: 129, B: 170, A: 20})
	tint.SetMinSize(fyne.NewSize(168, 0))
	sidebar := container.NewStack(tint, inset(12, 12, container.NewBorder(nav, update, nil, nil)))
	top := container.NewVBox(connection, inset(6, 0, widget.NewSeparator()), heading)
	content := inset(14, 20, container.NewBorder(top, footer, nil, nil, body))
	return container.NewBorder(nil, nil, sidebar, nil, content)
}
