//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"etf/core"
)

type guiConfig struct {
	PreferredNodes []string `json:"preferred_nodes,omitempty"`
	Name           string   `json:"name"`
	Secret         string   `json:"secret"`
	Target         string   `json:"target"`
	SaveDir        string   `json:"save_dir,omitempty"`
	ShareDir       string   `json:"share_dir,omitempty"`
	SharePort      string   `json:"share_port,omitempty"`
	ShareRO        bool     `json:"share_ro,omitempty"`
	MountTarget    string   `json:"mount_target,omitempty"`
	MountDrive     string   `json:"mount_drive,omitempty"`
	ExitOnClose    bool     `json:"exit_on_close,omitempty"` // true=点关闭直接退出；false(默认)=缩到托盘
	ShareOn        bool     `json:"share_on,omitempty"`      // 共享开关状态：重启后自动恢复共享
	HotShot        string   `json:"hot_shot,omitempty"`      // 截屏快捷键（默认 F4）
	HotShotCopy    string   `json:"hot_shot_copy,omitempty"` // 截屏并复制（默认 Ctrl+F1）
	HotPin         string   `json:"hot_pin,omitempty"`       // 贴图（默认 F3）
	HotPinsHide    string   `json:"hot_pins_hide,omitempty"` // 显示/隐藏贴图（默认 Shift+F3）
	HotDisabled    bool     `json:"hot_disabled,omitempty"`  // 禁用全部热键
	ShotDir        string   `json:"shot_dir,omitempty"`      // 截图保存目录
	ShotSave       bool     `json:"shot_save,omitempty"`     // 截图是否落盘（默认 false=只复制到剪贴板）
	ClipSync       bool     `json:"clip_sync,omitempty"`     // 剪贴板同步开关：重启后自动恢复
}

func cfgPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "etf-gui.json"
	}
	return filepath.Join(filepath.Dir(exe), "etf-gui.json")
}

func loadCfg() guiConfig {
	var c guiConfig
	if b, err := os.ReadFile(cfgPath()); err == nil {
		// 兼容记事本等编辑器写入的 UTF-8 BOM，否则配置会被静默忽略
		b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
		json.Unmarshal(b, &c)
	}
	if c.Secret == "" {
		c.Secret = core.DefaultSecret // 未配置时用内置固定秘钥，用户只需填连接码
	}
	return c
}

func saveCfg(c guiConfig) {
	if b, err := json.MarshalIndent(c, "", "  "); err == nil {
		os.WriteFile(cfgPath(), b, 0o644)
	}
}

// codeText: 当前连接码快照。
// 后台 goroutine 不能直接读 walk 控件（跨线程读会拿到脏值/中间态，
// 正是「连接码莫名其妙被换成别的」的来源），统一读这份快照。
func (g *etfGUI) codeText() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.code
}

// onCodeChanged: 连接码输入框内容变化（UI 线程）。
// 立即更新快照并落盘——否则改了码不做其它操作就退出，重开会变回旧码。
func (g *etfGUI) onCodeChanged() {
	if g.nameLE == nil {
		return
	}
	s := strings.TrimSpace(g.nameLE.Text())
	g.mu.Lock()
	changed := g.code != s
	g.code = s
	if changed && g.connectCancel != nil {
		g.connectCancel()
	}
	ready := g.cfgReady
	g.mu.Unlock()
	// 控件还没全部创建完时不要写配置，否则会把尚未赋值的字段清空
	if !changed || !ready {
		return
	}
	g.syncConnectBtn()
	saveCfg(g.currentCfg())
}

// dlDirOf: 默认接收目录（exe 同目录下 etf-downloads）
func dlDirOf() string {
	exe, err := os.Executable()
	if err != nil {
		return "./etf-downloads"
	}
	return filepath.Join(filepath.Dir(exe), "etf-downloads")
}

// recvDir: 当前接收目录 = 用户选择的目录，未设置则用默认目录
func (g *etfGUI) recvDir() string {
	if g.saveLE != nil {
		if d := strings.TrimSpace(g.saveLE.Text()); d != "" {
			return d
		}
	}
	return dlDirOf()
}

// currentCfg: 汇总界面上所有配置项，避免各处只写局部字段而覆盖丢失其他项
func (g *etfGUI) currentCfg() guiConfig {
	c := guiConfig{Secret: core.DefaultSecret, PreferredNodes: g.preferredNodes}
	// 连接码读快照：currentCfg 会在后台 goroutine 里被调用，不能跨线程读控件
	c.Name = g.codeText()
	if g.saveLE != nil {
		c.SaveDir = g.recvDir()
	}
	if g.peerCB != nil {
		c.Target = safeComboText(g.peerCB)
	}
	if g.shareLE != nil {
		c.ShareDir = g.shareLE.Text()
	}
	if g.sharePortLE != nil {
		c.SharePort = g.sharePort()
	}
	if g.shareROCB != nil {
		c.ShareRO = g.shareROCB.Checked()
	}
	if g.mountCB != nil {
		c.MountTarget = safeComboText(g.mountCB)
	}
	if g.mountDriveLE != nil {
		c.MountDrive = g.mountDrive()
	}
	c.ExitOnClose = g.exitOnClose
	c.ShareOn = g.shareOn
	if g.clipSyncCB != nil {
		c.ClipSync = g.clipSyncCB.Checked()
	}
	if g.shotDirLE != nil {
		if d := strings.TrimSpace(g.shotDirLE.Text()); d != "" {
			c.ShotDir = d
		}
	}
	if g.sm != nil {
		c.HotShot = g.sm.hotkeyOf(hkShot)
		c.HotShotCopy = g.sm.hotkeyOf(hkShotCopy)
		c.HotPin = g.sm.hotkeyOf(hkPin)
		c.HotPinsHide = g.sm.hotkeyOf(hkPinsHide)
		c.HotDisabled = g.sm.hotDisabled
		c.ShotSave = g.sm.saveEnabled()
	}
	return c
}
