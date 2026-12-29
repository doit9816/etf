//go:build windows

package main

import . "github.com/lxn/walk/declarative"

// buildTransferTab composes the file-transfer page. Actions remain on etfGUI,
// while the page layout stays independent from window startup and lifecycle.
func (g *etfGUI) buildTransferTab(cfg guiConfig) TabPage {
	return TabPage{
		Title: "文件互传",
		Content: Composite{
			Layout: VBox{Margins: Margins{Left: 8, Top: 10, Right: 8, Bottom: 8}, Spacing: 10},
			Children: []Widget{
				Composite{
					Layout: Grid{Columns: 2, Spacing: 8, Margins: Margins{Left: 0, Right: 0}},
					Children: []Widget{
						Label{Text: "接收目录:"},
						Composite{Layout: HBox{Margins: Margins{}, Spacing: 6}, Children: []Widget{
							LineEdit{AssignTo: &g.saveLE, CueBanner: "默认: 程序目录\\etf-downloads", Text: cfg.SaveDir},
							PushButton{Text: "浏览…", OnClicked: g.onBrowseDir},
						}},
						Label{Text: "发送给:"},
						Composite{Layout: HBox{Margins: Margins{}, Spacing: 6}, Children: []Widget{
							ComboBox{AssignTo: &g.peerCB},
							PushButton{Text: "刷新设备", OnClicked: g.onRefresh},
						}},
					},
				},
				GroupBox{
					Title: "发送文件", Layout: VBox{Margins: Margins{Left: 10, Top: 10, Right: 10, Bottom: 10}, Spacing: 10},
					MinSize: Size{Height: 200},
					Children: []Widget{
						VSpacer{},
						Label{Text: "⇩  把文件拖进本窗口任意位置，松手即发送 ⇩", Font: Font{PointSize: 13, Bold: true}, Alignment: AlignHCenterVCenter},
						Label{Text: "（也可点击下方按钮选择文件）", Alignment: AlignHCenterVCenter},
						VSpacer{},
						Composite{Layout: HBox{Margins: Margins{}, Spacing: 8}, Children: []Widget{
							PushButton{Text: "选择文件发送…", OnClicked: g.onBrowse},
						}},
					},
				},
			},
		},
	}
}

// buildShareTab composes the share and mount page.
func (g *etfGUI) buildShareTab(cfg guiConfig) TabPage {
	return TabPage{
		Title: "磁盘共享",
		Content: Composite{
			Layout: VBox{Margins: Margins{Left: 8, Top: 10, Right: 8, Bottom: 8}, Spacing: 10},
			Children: []Widget{
				Composite{Layout: Grid{Columns: 2, Spacing: 8, Margins: Margins{Left: 0, Right: 0}}, Children: []Widget{
					Label{Text: "共享目录:"},
					Composite{Layout: HBox{Margins: Margins{}, Spacing: 6}, Children: []Widget{
						LineEdit{AssignTo: &g.shareLE, CueBanner: "默认: 接收目录", Text: cfg.ShareDir},
						PushButton{Text: "浏览…", OnClicked: g.onBrowseShareDir},
					}},
					Label{Text: "设置:"},
					Composite{Layout: HBox{Margins: Margins{}, Spacing: 6}, Children: []Widget{
						Label{Text: "端口"},
						LineEdit{AssignTo: &g.sharePortLE, Text: cfg.SharePort, CueBanner: "9323", MinSize: Size{Width: 56}, MaxSize: Size{Width: 56}},
						CheckBox{AssignTo: &g.shareROCB, Text: "只读（禁止远端写入）", Checked: cfg.ShareRO},
					}},
				}},
				PushButton{AssignTo: &g.shareBtn, Text: "开始共享（把本机目录发布给远端）", OnClicked: g.onShareToggle},
				Label{Text: "— 或挂载对方共享的目录为本机磁盘 —"},
				Composite{Layout: Grid{Columns: 2, Spacing: 8, Margins: Margins{Left: 0, Right: 0}}, Children: []Widget{
					Label{Text: "挂载设备:"},
					Composite{Layout: HBox{Margins: Margins{}, Spacing: 6}, Children: []Widget{
						ComboBox{AssignTo: &g.mountCB},
						PushButton{Text: "刷新设备", OnClicked: g.onRefresh},
					}},
					Label{Text: "远端容量:"}, Label{AssignTo: &g.mountCapacity, Text: "挂载后查询"},
					Label{Text: "盘符:"},
					Composite{Layout: HBox{Margins: Margins{}, Spacing: 6}, Children: []Widget{
						LineEdit{MaxLength: 1, AssignTo: &g.mountDriveLE, CueBanner: "Z", Text: cfg.MountDrive, MinSize: Size{Width: 40}, MaxSize: Size{Width: 40}},
						PushButton{AssignTo: &g.mountBtn, Text: "挂载", OnClicked: g.onMount},
						PushButton{Text: "刷新磁盘", OnClicked: g.syncMountBtns},
					}},
					Label{Text: "已挂载:"},
					Composite{Layout: HBox{Margins: Margins{}, Spacing: 6}, Children: []Widget{
						ComboBox{AssignTo: &g.mountedList, OnCurrentIndexChanged: g.updateDriveSelection},
						PushButton{AssignTo: &g.unmountBtn, Text: "卸载选中盘", OnClicked: g.onUnmount},
					}},
				}},
				VSpacer{},
			},
		},
	}
}

// buildClipboardTab composes the clipboard synchronization page.
func (g *etfGUI) buildClipboardTab(cfg guiConfig) TabPage {
	return TabPage{
		Title: "剪贴板同步",
		Content: Composite{
			Layout: VBox{Margins: Margins{Left: 10, Top: 12, Right: 10, Bottom: 10}, Spacing: 12},
			Children: []Widget{
				CheckBox{AssignTo: &g.clipSyncCB, Text: "开启剪贴板同步（需先连接网络）", Checked: cfg.ClipSync, OnClicked: g.onClipSyncToggle},
				Label{Text: "开启后：本机复制的文字或图片会自动发给所有在线设备；\n收到对方复制的内容会自动写入本机剪贴板，直接粘贴即可。"},
				CheckBox{AssignTo: &g.clipFilesCB, Text: "同步文件和文件夹（仅本次运行，双方开启且只有一台对端时，复制即传输）", OnClicked: func() {
					if g.clipSync != nil {
						g.clipSync.EnableFiles(g.clipFilesCB.Checked())
					}
				}},
				Label{Text: "等待接收完成后，在资源管理器或 Finder 中粘贴。中断后重新复制可续传，每批最多 4096 项。"},
				VSpacer{},
			},
		},
	}
}
