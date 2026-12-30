package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

type guiConfig struct {
	Name        string `json:"name"`
	Target      string `json:"target,omitempty"`
	SaveDir     string `json:"save_dir,omitempty"`
	ShareDir    string `json:"share_dir,omitempty"`
	SharePort   string `json:"share_port,omitempty"`
	ShareRO     bool   `json:"share_ro,omitempty"`
	MountTarget string `json:"mount_target,omitempty"`
	MountDrive  string `json:"mount_drive,omitempty"`
	DarkMode    bool   `json:"dark_mode,omitempty"`
	ExitOnClose bool   `json:"exit_on_close,omitempty"` // true=点关闭直接退出；false(默认)=缩到托盘
	ShareOn     bool   `json:"share_on,omitempty"`      // 共享开关状态：重启后自动恢复共享

	// 截屏贴图
	ShotDir     string `json:"shot_dir,omitempty"`
	ShotSave    bool   `json:"shot_save,omitempty"` // 截图是否落盘（默认 false=只复制到剪贴板）
	HotShot     string `json:"hot_shot,omitempty"`
	HotShotCopy string `json:"hot_shot_copy,omitempty"`
	HotPin      string `json:"hot_pin,omitempty"`
	HotPinsHide string `json:"hot_pins_hide,omitempty"`
	HotDisabled bool   `json:"hot_disabled,omitempty"`

	ClipSync bool `json:"clip_sync,omitempty"` // 剪贴板同步开关：重启后自动恢复
}

func cfgPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".etf-gui.json"
	}
	return filepath.Join(home, ".etf-gui.json")
}

func loadCfg() guiConfig {
	var c guiConfig
	if b, err := os.ReadFile(cfgPath()); err == nil {
		json.Unmarshal(b, &c)
	}
	return c
}

func saveCfg(c guiConfig) {
	if b, err := json.MarshalIndent(c, "", "  "); err == nil {
		os.WriteFile(cfgPath(), b, 0o644)
	}
}

func dlDirOf() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "etf-downloads"
	}
	return filepath.Join(home, "etf-downloads")
}

// codeText: 当前连接码快照。
// 后台协程不能直接读 Fyne 控件（跨线程读会拿到脏值/中间态，正是
// 「连接码莫名其妙被换成别的」的来源），统一读这份快照。
func (g *fyneGUI) codeText() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.code
}

func (g *fyneGUI) recvDir() string {
	if d := strings.TrimSpace(g.saveLE.Text); d != "" {
		return d
	}
	return dlDirOf()
}

// currentCfg: 汇总界面上所有配置项，避免各处只写局部字段而覆盖丢失其他项
func (g *fyneGUI) currentCfg() guiConfig {
	c := guiConfig{}
	// 连接码读快照：currentCfg 会在后台协程里被调用，不能跨线程读控件
	c.Name = g.codeText()
	if g.peerSel != nil {
		c.Target = g.peerSel.Selected
	}
	if g.saveLE != nil {
		c.SaveDir = g.recvDir()
	}
	if g.shareLE != nil {
		c.ShareDir = g.shareLE.Text
	}
	if g.sharePortLE != nil {
		c.SharePort = g.sharePort()
	}
	if g.shareROCB != nil {
		c.ShareRO = g.shareROCB.Checked
	}
	if g.mountSel != nil {
		c.MountTarget = g.mountSel.Selected
	}
	if g.mountDriveLE != nil {
		c.MountDrive = g.mountDrive()
	}
	if g.shotDirLE != nil {
		if d := strings.TrimSpace(g.shotDirLE.Text); d != "" {
			c.ShotDir = d
		}
	}
	if g.sm != nil {
		c.HotShot = g.sm.hotkeys[hkShot]
		c.HotShotCopy = g.sm.hotkeys[hkShotCopy]
		c.HotPin = g.sm.hotkeys[hkPin]
		c.HotPinsHide = g.sm.hotkeys[hkPinsHide]
		c.HotDisabled = g.sm.disabled
		c.ShotSave = g.sm.saveEnabled()
	}
	c.DarkMode = g.darkMode.Load()
	c.ExitOnClose = g.exitOnClose
	c.ShareOn = g.shareOn
	if g.clipSyncCB != nil {
		c.ClipSync = g.clipSyncCB.Checked
	}
	return c
}
