package main

import (
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/widget"
)

// initControls only constructs widgets. The preview and the application share
// these bindings without starting network, hotkey or clipboard workers.
func (g *fyneGUI) initControls(cfg guiConfig) {
	g.statusLB = widget.NewLabel("输入连接码，与另一台设备连接")
	g.statusLB.Truncation = fyne.TextTruncateEllipsis
	g.nameLE = widget.NewEntry()
	g.nameLE.PlaceHolder = "与对方约定一致的连接码"
	g.nameLE.Text = cfg.Name
	// 连接码一改就更新快照并落盘——否则改了码不做其它操作就退出，重开会变回旧码
	g.nameLE.OnChanged = func(s string) {
		code := strings.TrimSpace(s)
		g.mu.Lock()
		changed := g.code != code
		g.code = code
		ready := g.cfgReady
		g.mu.Unlock()
		// 控件还没全部创建完时不要写配置，否则会把尚未赋值的字段清空
		if changed && ready {
			g.syncConnectBtn()
			saveCfg(g.currentCfg())
		}
	}
	g.saveLE = widget.NewEntry()
	g.saveLE.PlaceHolder = "默认: ~/" + filepath.Base(dlDirOf())
	g.saveLE.Text = cfg.SaveDir
	if strings.TrimSpace(cfg.SaveDir) == "" {
		g.saveLE.Text = dlDirOf()
	}
	g.peerSel = widget.NewSelect([]string{}, nil)
	g.shareLE = widget.NewEntry()
	g.shareLE.PlaceHolder = "默认: 接收目录"
	g.shareLE.Text = cfg.ShareDir
	g.sharePortLE = widget.NewEntry()
	g.sharePortLE.PlaceHolder = "9323"
	g.sharePortLE.Text = cfg.SharePort
	g.shareROCB = widget.NewCheck("只读", nil)
	g.shareROCB.Checked = cfg.ShareRO
	g.mountedList = widget.NewSelect(nil, nil)
	g.mountedList.PlaceHolder = "暂无挂载"
	g.mountSel = widget.NewSelect([]string{}, nil)
	g.mountDriveLE = widget.NewEntry()
	g.mountDriveLE.PlaceHolder = "Z"
	g.mountDriveLE.Text = cfg.MountDrive
	g.mountBtn = widget.NewButton("挂载", g.onMount)
	g.unmountBtn = widget.NewButton("卸载", g.onUnmount)
	g.bar = widget.NewProgressBar()
	g.bar.Hide()
	g.shareBtn = widget.NewButton(shareStartTx, g.onShareToggle)

	// 顶部：连接码（两个功能共用）+ 一键连接/断开
	g.connectBtn = widget.NewButton("连接", g.onConnectToggle)
	g.connectBtn.Importance = widget.HighImportance
	g.peerSel.PlaceHolder = "请选择接收设备"
	g.mountSel.PlaceHolder = "请选择共享设备"
	if cfg.Target != "" {
		g.peerSel.Selected = cfg.Target // 恢复上次的发送目标
	}
	if cfg.MountTarget != "" {
		g.mountSel.Selected = cfg.MountTarget // 恢复上次选择（刷新设备后会自动校正）
	}

}
