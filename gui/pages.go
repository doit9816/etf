//go:build windows

package main

import "github.com/lxn/walk"
import . "github.com/lxn/walk/declarative"

func (g *etfGUI) buildTransferTab(cfg guiConfig) Composite {
	drop := column(10, VSpacer{}, row(HSpacer{}, g.artwork("send", 220, 122, dropTint), HSpacer{}),
		row(HSpacer{}, title("拖入文件即可发送"), HSpacer{}),
		row(HSpacer{}, hint("支持一次发送多个文件"), HSpacer{}), VSpacer{Size: 4},
		row(HSpacer{}, g.button(nil, "选择文件发送", 158, sendAction, "", g.onBrowse), HSpacer{}), VSpacer{})
	drop = outline(drop, 24, dropTint, walk.RGB(205, 222, 250))
	drop.StretchFactor = 100

	return column(18,
		row(field("发送给"), ComboBox{StretchFactor: 100, AssignTo: &g.peerCB}, g.action("刷新设备", 94, g.onRefresh)),
		drop,
		row(field("接收目录"), LineEdit{AssignTo: &g.saveLE, CueBanner: "默认接收目录", Text: cfg.SaveDir}, g.action("浏览", 94, g.onBrowseDir)))
}

func (g *etfGUI) buildShareTab(cfg guiConfig) Composite {
	return column(10, card(
		title("共享本机文件夹"),
		row(field("共享目录"), LineEdit{AssignTo: &g.shareLE, CueBanner: "默认使用接收目录", Text: cfg.ShareDir}, g.action("浏览", 104, g.onBrowseShareDir)),
		row(field("端口"), LineEdit{AssignTo: &g.sharePortLE, Text: cfg.SharePort, CueBanner: "9323", MinSize: Size{Width: 74}, MaxSize: Size{Width: 74}},
			CheckBox{AssignTo: &g.shareROCB, Text: "只读访问", Checked: cfg.ShareRO}, HSpacer{}, g.button(&g.shareBtn, "开始共享", 104, primary, "", g.onShareToggle))), card(title("挂载远端磁盘"),
		row(field("远端设备"), ComboBox{StretchFactor: 100, AssignTo: &g.mountCB}, g.action("刷新设备", 104, g.onRefresh)),
		row(field("本机盘符"), LineEdit{MaxLength: 1, AssignTo: &g.mountDriveLE, CueBanner: "Z", Text: cfg.MountDrive, MinSize: Size{Width: 52}, MaxSize: Size{Width: 52}}, HSpacer{},
			g.button(&g.mountBtn, "挂载", 104, primary, "", g.onMount))), card(row(title("已挂载的磁盘"), HSpacer{}, g.action("刷新磁盘", 104, g.syncMountBtns)),
		row(ComboBox{StretchFactor: 100, AssignTo: &g.mountedList, OnCurrentIndexChanged: g.updateDriveSelection}, g.button(&g.unmountBtn, "卸载选中盘", 104, normal, "", g.onUnmount)),
		row(field("远端容量"), Label{StretchFactor: 100, AssignTo: &g.mountCapacity, Text: "挂载后查询", TextColor: muted, EllipsisMode: EllipsisEnd})), VSpacer{})
}

func (g *etfGUI) buildClipboardTab(cfg guiConfig) Composite {
	return column(14, card(title("文字与图片"),
		CheckBox{AssignTo: &g.clipSyncCB, Text: "开启剪贴板同步", Checked: cfg.ClipSync, OnClicked: g.onClipSyncToggle},
		hint("连接后，复制的文字和图片会同步给所有在线设备，可在另一台设备直接粘贴。")), card(title("文件与文件夹"),
		CheckBox{AssignTo: &g.clipFilesCB, Text: "同步文件和文件夹（仅本次运行）", OnClicked: func() {
			if g.clipSync != nil {
				g.clipSync.EnableFiles(g.clipFilesCB.Checked())
			}
		}},
		hint("双方都需开启剪贴板和文件同步，且只有一台对端在线。"),
		hint("复制后会立即传输，接收完成后即可在资源管理器或 Finder 中粘贴。"),
		hint("中断后重新复制同一批文件即可续传，每批最多 4096 项。")), VSpacer{})
}
