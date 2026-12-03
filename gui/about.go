//go:build windows

// 关于窗口：版本号 + 项目介绍 + 引导关注项目。
package main

import (
	"os/exec"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
	"etf/core"
)

const (
	aboutProjectURL = "https://github.com/doit9816/etf"
	aboutReleaseURL = "https://github.com/doit9816/etf/releases"
)

// openURL: 用系统默认浏览器打开链接（explorer 打开 URL 不弹黑窗口）
func openURL(url string) {
	_ = exec.Command("explorer", url).Start()
}

// onAbout: 弹出「关于」对话框，展示版本号、功能介绍并引导关注项目
func (g *etfGUI) onAbout() {
	ver := core.AppVersion
	if ver == "" || ver == "0.0.0" {
		ver = "开发版"
	}

	var dlg *walk.Dialog
	var closeBtn *walk.PushButton
	var projectLink *walk.LinkLabel
	var releaseLink *walk.LinkLabel

	d := Dialog{
		AssignTo: &dlg,
		Title:    "关于 etf 快传",
		MinSize:  Size{Width: 420, Height: 340},
		Layout:   VBox{Margins: Margins{Left: 18, Top: 16, Right: 18, Bottom: 14}, Spacing: 10},
		Children: []Widget{
			Label{
				Text: "etf 快传",
				Font: Font{Family: "Microsoft YaHei", PointSize: 16, Bold: true},
			},
			Label{Text: "跨网络文件互传 · 屏幕截图贴图 · 磁盘共享"},
			GroupBox{
				Title:  "版本信息",
				Layout: VBox{Margins: Margins{Left: 10, Top: 8, Right: 10, Bottom: 8}, Spacing: 4},
				Children: []Widget{
					Label{Text: "当前版本: v" + ver},
					Label{Text: "运行平台: Windows"},
				},
			},
			GroupBox{
				Title:  "关于本项目",
				Layout: VBox{Margins: Margins{Left: 10, Top: 8, Right: 10, Bottom: 8}, Spacing: 4},
				Children: []Widget{
					Label{Text: "etf 快传是一款免费好用的跨网文件传输工具，\n支持异地设备间互传文件、截图贴图与磁盘共享，\n简单、快速、安全可靠。"},
				},
			},
			LinkLabel{
				AssignTo: &projectLink,
				Text:     "<a href=\"project\">查看项目源码 / 关注更新</a>",
			},
			LinkLabel{
				AssignTo: &releaseLink,
				Text:     "<a href=\"releases\">查看历史版本与发布说明</a>",
			},
			VSpacer{},
			PushButton{
				AssignTo: &closeBtn,
				Text:     "关闭",
				MaxSize:  Size{Width: 90},
				OnClicked: func() {
					dlg.Close(0)
				},
			},
		},
	}

	if err := d.Create(g.mw); err != nil {
		g.logf("[关于] 窗口创建失败: %v", err)
		return
	}
	// LinkLabel 的点击事件需在 Create 后用原生事件绑定
	projectLink.LinkActivated().Attach(func(link *walk.LinkLabelLink) { openURL(aboutProjectURL) })
	releaseLink.LinkActivated().Attach(func(link *walk.LinkLabelLink) { openURL(aboutReleaseURL) })
	dlg.SetDefaultButton(closeBtn)
	dlg.Run()
	dlg.Dispose()
}
