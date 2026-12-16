//go:build windows

// 「设置」Tab 页：截图落盘开关与保存目录、全局快捷键、通用行为。
// 截图默认不落盘（只复制到剪贴板），需要留档时在「设置」里打开开关。
package main

import (
	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
)

// buildSettingsTab: 构造「设置」页（mw.Create 前调用）
func (g *etfGUI) buildSettingsTab(cfg guiConfig) TabPage {
	g.hotLabels = map[int]*walk.Label{}
	g.hotPtrs = map[int]**walk.Label{}

	hotChildren := []Widget{}
	for _, id := range []int{hkShot, hkShotCopy, hkPin, hkPinsHide} {
		// 用「指向指针的指针」接住 walk 创建的 Label：Create 之后 *p 才有值，
		// 直接接局部变量会拿到 nil，改完快捷键刷新标签时必崩
		p := new(*walk.Label)
		g.hotPtrs[id] = p
		id := id
		hotChildren = append(hotChildren,
			Label{Text: hkNames[id] + ":"},
			Label{AssignTo: p, Text: g.sm.hotkeyOf(id)},
			PushButton{Text: "修改", OnClicked: func() { g.onEditHotkey(id) }},
			PushButton{Text: "恢复默认", OnClicked: func() { g.onResetHotkey(id) }},
		)
	}

	return TabPage{
		Title: "设置",
		Content: Composite{
			Layout: VBox{Margins: Margins{Left: 8, Top: 10, Right: 8, Bottom: 8}, Spacing: 10},
			Children: []Widget{
				GroupBox{
					Title:  "截图",
					Layout: VBox{Margins: Margins{Left: 10, Top: 8, Right: 10, Bottom: 8}, Spacing: 6},
					Children: []Widget{
						CheckBox{
							AssignTo:  &g.shotSaveCB,
							Text:      "截图后保存到本地文件（关闭时只复制到剪贴板，不写盘）",
							Checked:   cfg.ShotSave,
							OnClicked: g.onShotSaveToggle,
						},
						Composite{
							Layout: Grid{Columns: 2, Spacing: 8, Margins: Margins{Left: 0, Right: 0}},
							Children: []Widget{
								Label{Text: "保存目录:"},
								LineEdit{AssignTo: &g.shotDirLE, Text: cfg.ShotDir, CueBanner: shotDirDefault()},
								Label{Text: ""},
								Composite{
									Layout: HBox{Margins: Margins{}, Spacing: 6},
									Children: []Widget{
										PushButton{Text: "浏览…", OnClicked: g.onBrowseShotDir},
										PushButton{Text: "打开文件夹", OnClicked: g.onOpenShotDir},
										PushButton{Text: "恢复默认", OnClicked: g.onResetShotDir},
									},
								},
							},
						},
						Label{Text: "默认不落盘：截屏 → 标注 → 点「复制到剪贴板」即可。"},
						Label{Text: "打开开关后，截图会写入上面的目录，并出现在「截屏贴图」页的截图记录里。"},
					},
				},
				GroupBox{
					Title:  "全局快捷键（在其他程序界面也能按）",
					Layout: VBox{Margins: Margins{Left: 10, Top: 8, Right: 10, Bottom: 8}, Spacing: 6},
					Children: []Widget{
						Composite{
							Layout:   Grid{Columns: 4, Spacing: 6, Margins: Margins{Left: 0, Right: 0}},
							Children: hotChildren,
						},
						CheckBox{AssignTo: &g.hotDisableCB, Text: "禁用所有快捷键", Checked: cfg.HotDisabled, OnClicked: g.onHotDisabledToggle},
					},
				},
				GroupBox{
					Title:  "通用",
					Layout: VBox{Margins: Margins{Left: 10, Top: 8, Right: 10, Bottom: 8}, Spacing: 6},
					Children: []Widget{
						CheckBox{
							AssignTo:  &g.exitCloseCB,
							Text:      "关闭窗口时直接退出程序（不驻留系统托盘）",
							Checked:   cfg.ExitOnClose,
							OnClicked: g.onExitOnCloseToggle,
						},
					},
				},
				VSpacer{},
			},
		},
	}
}

// onShotSaveToggle: 切换「截图是否落盘」，立即生效并写入配置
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
