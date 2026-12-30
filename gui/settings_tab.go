//go:build windows

// 「设置」Tab 页：截图落盘开关与保存目录、全局快捷键、通用行为。
// 截图默认不落盘（只复制到剪贴板），需要留档时在「设置」里打开开关。
package main

import (
	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
)

// buildSettingsTab: 构造「设置」页（mw.Create 前调用）
func (g *etfGUI) buildSettingsTab(cfg guiConfig) Composite {
	g.hotLabels = map[int]*walk.Label{}
	g.hotPtrs = map[int]**walk.Label{}

	hotChildren := []Widget{}
	for _, id := range []int{hkShot, hkShotCopy, hkPin, hkPinsHide} {
		// 用「指向指针的指针」接住 walk 创建的 Label：Create 之后 *p 才有值，
		// 直接接局部变量会拿到 nil，改完快捷键刷新标签时必崩
		p := new(*walk.Label)
		g.hotPtrs[id] = p
		id := id
		hotChildren = append(hotChildren, row(
			Label{Text: hkNames[id], MinSize: Size{Width: 130}}, Label{AssignTo: p, Text: g.sm.hotkeyOf(id), TextColor: blue}, HSpacer{},
			g.action("修改", 66, func() { g.onEditHotkey(id) }), g.action("恢复默认", 92, func() { g.onResetHotkey(id) })))
	}
	return column(8, title("截图保存"),
		CheckBox{AssignTo: &g.shotSaveCB, Text: "截图后保存到本地文件，关闭时仅复制到剪贴板", Checked: cfg.ShotSave, OnClicked: g.onShotSaveToggle},
		row(LineEdit{AssignTo: &g.shotDirLE, Text: cfg.ShotDir, CueBanner: shotDirDefault()}, g.action("浏览", 62, g.onBrowseShotDir), g.action("打开文件夹", 100, g.onOpenShotDir), g.action("恢复默认", 92, g.onResetShotDir)),
		VSeparator{}, row(title("全局快捷键"), HSpacer{}, CheckBox{AssignTo: &g.hotDisableCB, Text: "禁用所有快捷键", Checked: cfg.HotDisabled, OnClicked: g.onHotDisabledToggle}),
		column(5, hotChildren...), VSeparator{}, title("窗口行为"),
		CheckBox{AssignTo: &g.exitCloseCB, Text: "关闭窗口时直接退出程序，不驻留系统托盘", Checked: cfg.ExitOnClose, OnClicked: g.onExitOnCloseToggle}, VSpacer{})
}

func (g *etfGUI) onShotSaveToggle() {
	on := g.shotSaveCB.Checked()
	g.sm.setSaveFiles(on)
	c := g.currentCfg()
	c.ShotSave = on
	saveCfg(c)
	if on {
		g.logf("[设置] 截图将保存到本地文件: %s", g.sm.shotDir)
	} else {
		g.logf("[设置] 截图不再保存文件，仅复制到剪贴板")
	}
}

// onExitOnCloseToggle: 关闭窗口的行为（与托盘菜单里的同名开关保持一致）
func (g *etfGUI) onExitOnCloseToggle() {
	g.exitOnClose = g.exitCloseCB.Checked()
	saveCfg(g.currentCfg())
	if g.exitOnClose {
		g.logf("[设置] 点关闭按钮直接退出（不再驻留托盘）")
	} else {
		g.logf("[设置] 点关闭按钮最小化到托盘")
	}
}
