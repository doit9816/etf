package main

import (
	"image/color"
	"runtime"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

func (g *fyneGUI) buildTransferTab() fyne.CanvasObject {
	send := widget.NewButton("选择文件发送", g.onBrowse)
	send.Importance = widget.HighImportance
	area := canvas.NewRectangle(color.NRGBA{52, 124, 255, 20})
	area.CornerRadius = 14
	hint := label("拖入文件即可发送")
	hint.SizeName = theme.SizeNameSubHeadingText
	drop := container.NewStack(area, container.NewCenter(container.NewVBox(
		container.NewCenter(illustration("send", 220, 122)), container.NewCenter(hint),
		widget.NewLabel("支持一次发送多个文件"), inset(8, 0, container.NewCenter(minWidth(send, 156))))))
	target := container.NewBorder(nil, nil, minWidth(widget.NewLabel("发送给"), 82), widget.NewButtonWithIcon("刷新设备", theme.ViewRefreshIcon(), g.onRefresh), g.peerSel)
	receive := container.NewBorder(nil, nil, minWidth(widget.NewLabel("接收目录"), 82), widget.NewButtonWithIcon("浏览", theme.FolderOpenIcon(), g.onBrowseDir), g.saveLE)
	return container.NewBorder(inset(10, 0, target), inset(10, 0, receive), nil, nil, drop)
}

func (g *fyneGUI) buildShareTab() fyne.CanvasObject {
	g.shareBtn.Importance = widget.HighImportance
	g.mountBtn.Importance = widget.HighImportance
	dir := container.NewBorder(nil, nil, widget.NewLabel("共享目录"), widget.NewButton("浏览", g.onBrowseShareDir), g.shareLE)
	opts := container.NewBorder(nil, nil, container.NewHBox(widget.NewLabel("端口"), minWidth(g.sharePortLE, 86), g.shareROCB), g.shareBtn)
	peer := container.NewBorder(nil, nil, widget.NewLabel("远端设备"), widget.NewButton("刷新设备", g.onRefresh), g.mountSel)
	destination := fyne.CanvasObject(widget.NewLabel("由系统自动选择挂载位置"))
	actions := container.NewHBox(g.mountBtn, g.unmountBtn)
	if runtime.GOOS == "windows" {
		destination = container.NewHBox(widget.NewLabel("本机盘符"), minWidth(g.mountDriveLE, 58))
	}
	if runtime.GOOS == "darwin" {
		destination = widget.NewLabel("挂载后可在 Finder 的「位置」中打开")
		actions = container.NewHBox(g.mountBtn)
	}
	body := container.NewVBox(section("共享本机文件夹", dir, opts), widget.NewSeparator(),
		section("挂载远端磁盘", peer, container.NewBorder(nil, nil, destination, actions)))
	if runtime.GOOS == "darwin" {
		g.mountCapacity = widget.NewLabel("暂无挂载")
		g.mountCapacity.Truncation = fyne.TextTruncateEllipsis
		g.mountedList.OnChanged = func(host string) {
			if host != "" {
				g.updateCapacity()
			}
		}
		body.Add(widget.NewSeparator())
		body.Add(section("已挂载的磁盘", container.NewBorder(nil, nil, nil, container.NewHBox(widget.NewButton("刷新磁盘", func() { go g.syncMountBtns() }), g.unmountBtn), g.mountedList), g.mountCapacity))
	}
	return container.NewVScroll(body)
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
	return container.NewVScroll(container.NewVBox(section("文字与图片", g.clipSyncCB, details), widget.NewSeparator(), section("文件与文件夹", g.clipFilesCB, note)))
}
