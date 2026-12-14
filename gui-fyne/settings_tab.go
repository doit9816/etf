//go:build !windows

// settings_tab.go - 「设置」Tab 页：截图落盘开关与保存目录、全局快捷键、通用行为。
// 截图默认不落盘（只复制到剪贴板），需要留档时在「设置」里打开开关。
package main

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
)

func (g *fyneGUI) buildSettingsTab(cfg guiConfig) fyne.CanvasObject {
	g.hotLBs = map[int]*widget.Label{}

	// 截图：落盘开关 + 保存目录
	g.shotSaveCB = widget.NewCheck("截图后保存到本地文件（关闭时只复制到剪贴板，不写盘）", nil)
	g.shotSaveCB.SetChecked(cfg.ShotSave)
	g.shotSaveCB.OnChanged = func(on bool) { g.onShotSaveToggle(on) }

	g.shotDirLE = widget.NewEntry()
	g.shotDirLE.SetText(cfg.ShotDir)
	g.shotDirLE.SetPlaceHolder(g.sm.dir)
	// 输入框独占一行，按钮单独一行（窗口窄时不会被裁掉）
	dirRow := container.NewVBox(
		container.NewBorder(nil, nil, widget.NewLabel("保存目录:"), nil, g.shotDirLE),
		container.NewHBox(
			widget.NewButton("浏览…", g.onBrowseShotDir),
			widget.NewButton("打开文件夹", g.onOpenShotDir),
			widget.NewButton("恢复默认", g.onResetShotDir),
		),
	)

	shotHint := widget.NewLabel("默认不落盘：截屏 → 标注 → 点「复制到剪贴板」即可。打开开关后，截图会写入上面的目录，并出现在「截屏贴图」页的截图记录里。")
	shotHint.Wrapping = fyne.TextWrapWord
	shotCard := widget.NewCard("截图", "", container.NewVBox(g.shotSaveCB, dirRow, shotHint))

	// 全局快捷键
	hotRows := container.NewVBox()
	for _, id := range []int{hkShot, hkShotCopy, hkPin, hkPinsHide} {
		lbl := widget.NewLabel(g.sm.hotkeys[id])
		g.hotLBs[id] = lbl
		id := id
		hotRows.Add(container.NewBorder(nil, nil,
			container.NewHBox(widget.NewLabel(hkNames[id]+":"), minWidth(lbl, 110)),
			container.NewHBox(
				widget.NewButton("修改", func() { g.onEditHotkey(id) }),
				widget.NewButton("恢复默认", func() { g.onResetHotkey(id) }),
			),
		))
	}
	g.hotDisable = widget.NewCheck("禁用所有快捷键", nil)
	g.hotDisable.SetChecked(cfg.HotDisabled)
	g.hotDisable.OnChanged = func(on bool) { g.onHotDisableToggle(on) }
	hotBox := widget.NewCard("全局快捷键（在其他程序里也能按）", "修改后立即生效，存进配置", container.NewVBox(hotRows, g.hotDisable))

	// 通用
	g.exitCloseCB = widget.NewCheck("关闭窗口时直接退出程序（不驻留"+trayLabel+"）", nil)
	g.exitCloseCB.SetChecked(cfg.ExitOnClose)
	g.exitCloseCB.OnChanged = func(on bool) { g.onExitOnCloseToggle(on) }
	generalCard := widget.NewCard("通用", "", container.NewVBox(g.exitCloseCB))

	return container.NewVScroll(container.NewVBox(shotCard, hotBox, generalCard))
}

// onShotSaveToggle: 切换「截图是否落盘」，立即生效并写入配置
func (g *fyneGUI) onShotSaveToggle(on bool) {
	g.sm.setSaveFiles(on)
	c := g.currentCfg()
	c.ShotSave = on
	saveCfg(c)
	if on {
		g.logf("[设置] 截图将保存到本地文件: %s", g.sm.shotDir())
	} else {
		g.logf("[设置] 截图不再保存文件，仅复制到剪贴板")
	}
}

// onExitOnCloseToggle: 关闭窗口的行为（与托盘菜单里的同名开关保持一致）
func (g *fyneGUI) onExitOnCloseToggle(on bool) {
	g.exitOnClose = on
	saveCfg(g.currentCfg())
	if on {
		g.logf("[设置] 点关闭按钮直接退出（不再驻留%s）", trayLabel)
	} else {
		g.logf("[设置] 点关闭按钮缩到%s", trayLabel)
	}
}
