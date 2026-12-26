// etf-fyne - etf 跨平台图形界面（macOS / Linux / Windows 通用）。
// 功能与 Windows 的 walk 版一致：填连接码 → 连接网络 → 拖文件/选文件发送，
// 同时开启接收监听。macOS/Linux 运行需 sudo/root（创建虚拟网卡）。
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"

	"etf/core"
)

const (
	defaultPort  = "9321"
	shareStartTx = "开始共享（把本机目录发布给远端）"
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

type fyneGUI struct {
	w            fyne.Window
	nameLE       *widget.Entry
	connectBtn   *widget.Button
	saveLE       *widget.Entry
	peerSel      *widget.Select
	logTE        *widget.Entry
	bar          *widget.ProgressBar
	statusLB     *widget.Label
	shareLE      *widget.Entry
	sharePortLE  *widget.Entry
	shareROCB    *widget.Check
	shareBtn     *widget.Button
	mountSel     *widget.Select
	mountDriveLE *widget.Entry
	mountBtn     *widget.Button
	unmountBtn   *widget.Button
	shareSrv     *core.ShareServer

	// 剪贴板同步
	clipSyncCB  *widget.Check
	clipSync    *core.ClipSync
	clipUIReady bool // 界面初始化完成后才响应勾选回调

	// 截屏贴图
	sm         *shotMgr
	shotDirLE  *widget.Entry
	shotSaveCB *widget.Check
	shotList   *widget.List
	shotItems  []string
	hotLBs     map[int]*widget.Label
	hotDisable *widget.Check

	// 设置页
	exitCloseCB *widget.Check

	// 托盘
	app           fyne.App
	desk          desktop.App
	trayReady     bool
	trayHintShown bool
	hidden        bool
	exitOnClose   bool
	shareOn       bool

	mu            sync.Mutex
	netMu         sync.Mutex // 串行化 ensureNet（组网+启接收），避免多入口并发重复组网/重复监听
	busy          bool
	scanning      bool
	peers         []core.PeerInfo
	receiver      *core.ReceiveListener
	netEpoch      uint64
	resumeNetwork string
	scanEpoch     uint64
	localVIP      string
	code          string        // 连接码快照：输入框变化时在主线程更新，供后台协程安全读取
	netName       string        // 当前已组网所用的连接码（用于判断改码后是否需要重新组网）
	cfgReady      bool          // 控件全部创建完成（此前不把改动写回配置，避免清空未赋值字段）
	pollDone      chan struct{} // 关闭即停止设备自动刷新轮询
	pollStart     bool          // 防止重复启动轮询协程
}

// codeText: 当前连接码快照。
// 后台协程不能直接读 Fyne 控件（跨线程读会拿到脏值/中间态，正是
// 「连接码莫名其妙被换成别的」的来源），统一读这份快照。
func (g *fyneGUI) codeText() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.code
}

// ui: 把 UI 更新调度到主线程（后台协程也安全）
func (g *fyneGUI) ui(fn func()) { fyne.Do(fn) }

func (g *fyneGUI) logf(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	writeLog(msg)
	now := time.Now().Format("15:04:05")
	g.ui(func() {
		g.logTE.Text += fmt.Sprintf("[%s] %s\n", now, msg)
		g.logTE.CursorRow = len(g.logTE.Text)
		g.logTE.Refresh()
	})
}

func (g *fyneGUI) setStatus(s string) { g.ui(func() { g.statusLB.SetText(s) }) }
func (g *fyneGUI) setBar(v float64)   { g.ui(func() { g.bar.SetValue(v) }) }
func (g *fyneGUI) recvDir() string {
	if d := strings.TrimSpace(g.saveLE.Text); d != "" {
		return d
	}
	return dlDirOf()
}

func main() {
	// 扫描子进程分支：必须放在单实例检测之前——子进程不抢端口、扫描完立即退出
	if len(os.Args) > 1 && os.Args[1] == "__scanpeers" {
		core.RunScanPeersSub(os.Args[2:])
		return
	}
	// 单实例检测：重复启动直接提示并退出，避免多个实例抢 9321/9323 端口
	// 导致「程序正忙」「地址已被占用」刷屏（本进程存活期间哨兵端口独占）
	release := acquireSingleInstance()
	if release == nil {
		a := app.New()
		w := a.NewWindow("etf 快传")
		w.SetContent(widget.NewLabel("etf 快传已经在运行。\n请切换到已打开的窗口；若已缩到菜单栏，点菜单栏图标还原。"))
		w.Resize(fyne.NewSize(420, 110))
		w.SetOnClosed(func() { a.Quit() })
		w.Show()
		go func() { time.Sleep(4 * time.Second); a.Quit() }()
		w.ShowAndRun()
		return
	}
	defer release()

	// 非 root 是正常路径：GUI 以登录用户身份运行（TCC 权限正常的前提），
	// 创建虚拟网卡需要 root 时会由组网流程弹一次系统授权，无需 sudo

	g := &fyneGUI{}
	cfg := loadCfg()
	g.exitOnClose = cfg.ExitOnClose
	g.shareOn = cfg.ShareOn
	g.code = cfg.Name // 连接码快照初值；输入框变化时由 OnChanged 同步
	// 文件日志：按天滚动，保留 7 天
	openLogFile()
	writeLog("===== etf 快传启动 =====")
	os.MkdirAll(dlDirOf(), 0o755)
	if cfg.SaveDir != "" {
		os.MkdirAll(cfg.SaveDir, 0o755)
	}

	a := app.New()
	w := a.NewWindow("etf 快传 - 文件互传工具")
	w.Resize(fyne.NewSize(620, 640))
	g.w = w
	setupUpdateMenu(w, g)
	g.sm = newShotMgr(g, cfg)
	// 按实际挂载状态只显示「挂载」或「卸载」其中一个按钮（与 Windows 版一致）。
	// Fyne 的 DoAndWait 必须在独立 goroutine 里用，延后到主循环启动后执行。
	go func() {
		time.Sleep(500 * time.Millisecond)
		g.syncMountBtns()
	}()

	g.statusLB = widget.NewLabel("就绪。填好连接码 → 点「连接」→ 拖文件即发。")
	g.statusLB.Wrapping = fyne.TextWrapWord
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
	g.shareROCB = widget.NewCheck("只读（禁止远端写入）", nil)
	g.shareROCB.Checked = cfg.ShareRO
	g.mountSel = widget.NewSelect([]string{}, nil)
	g.mountDriveLE = widget.NewEntry()
	g.mountDriveLE.PlaceHolder = "Z"
	g.mountDriveLE.Text = cfg.MountDrive
	g.mountBtn = widget.NewButton("挂载", g.onMount)
	g.unmountBtn = widget.NewButton("卸载", g.onUnmount)
	g.logTE = widget.NewMultiLineEntry()
	g.logTE.PlaceHolder = "日志"
	g.bar = widget.NewProgressBar()
	g.shareBtn = widget.NewButton(shareStartTx, g.onShareToggle)

	// 顶部：连接码（两个功能共用）+ 一键连接/断开
	g.connectBtn = widget.NewButton("连接", g.onConnectToggle)
	codeRow := container.NewBorder(nil, nil, widget.NewLabel("连接码:"), g.connectBtn, g.nameLE)

	// Tab 1：文件互传
	dirRow := container.NewBorder(nil, nil, widget.NewLabel("接收目录:"), widget.NewButton("浏览…", g.onBrowseDir), g.saveLE)
	peerRow := container.NewBorder(nil, nil, widget.NewLabel("发送给:"), widget.NewButton("刷新设备", g.onRefresh), g.peerSel)

	// 拖拽区：固定一个不大的高度（默认会被撑满整个 tab，把其它内容挤出屏幕）
	dropHint := widget.NewLabel("⇩ 把文件拖进本窗口任意位置，松手即发送 ⇩")
	dropHint.TextStyle = fyne.TextStyle{Bold: true}
	dropHint.Alignment = fyne.TextAlignCenter
	dropSub := widget.NewLabel("（也可点击下方按钮选择文件）")
	dropSub.Alignment = fyne.TextAlignCenter
	dropRect := canvas.NewRectangle(color.NRGBA{R: 0, G: 0, B: 0, A: 12})
	dropRect.CornerRadius = 8
	dropRect.StrokeColor = color.NRGBA{R: 0, G: 0, B: 0, A: 45}
	dropRect.StrokeWidth = 2
	dropRect.SetMinSize(fyne.NewSize(0, 150)) // 拖拽区高度上限：不再吞掉整页空间
	dropInner := container.NewBorder(
		nil,
		container.NewPadded(widget.NewButton("选择文件发送…", g.onBrowse)),
		nil, nil,
		container.NewCenter(container.NewVBox(dropHint, dropSub)),
	)
	dropArea := container.NewStack(dropRect, container.NewPadded(dropInner))
	tabFile := container.NewVBox(
		dirRow, peerRow, widget.NewSeparator(), dropArea,
	)

	// Tab 2：磁盘共享
	shareDirRow := container.NewBorder(nil, nil, widget.NewLabel("共享目录:"), widget.NewButton("浏览…", g.onBrowseShareDir), g.shareLE)
	shareCfgRow := container.NewHBox(
		widget.NewLabel("端口:"),
		container.NewGridWrap(fyne.NewSize(70, 36), g.sharePortLE),
		g.shareROCB,
	)
	mountHint := widget.NewLabel("— 或挂载对方共享的目录为本机磁盘（选设备即可，IP 自动解析）—")
	mountDeviceRow := container.NewBorder(nil, nil, widget.NewLabel("挂载设备:"),
		widget.NewButton("刷新设备", g.onRefresh), g.mountSel)
	var mountActionRow fyne.CanvasObject
	if runtime.GOOS == "windows" {
		// Windows 才需要盘符；与 walk 版保持一致的两行布局，避免控件互相挤压。
		mountActionRow = container.NewBorder(nil, nil, widget.NewLabel("盘符:"), nil,
			container.NewHBox(container.NewGridWrap(fyne.NewSize(56, 36), g.mountDriveLE),
				g.mountBtn, g.unmountBtn))
	} else {
		// macOS 自动挂载到 /Volumes 并显示在 Finder「位置」；Linux 由系统决定挂载点。
		where := "自动挂载到 Finder「位置」"
		if runtime.GOOS != "darwin" {
			where = "由系统自动选择挂载位置"
		}
		mountActionRow = container.NewBorder(nil, nil, widget.NewLabel("操作:"), nil,
			container.NewHBox(g.mountBtn, g.unmountBtn, widget.NewLabel(where)))
	}
	tabShare := container.NewVBox(
		shareDirRow, shareCfgRow, g.shareBtn,
		widget.NewSeparator(),
		mountHint, mountDeviceRow, mountActionRow,
	)

	if cfg.Target != "" {
		g.peerSel.Selected = cfg.Target // 恢复上次的发送目标
	}
	if cfg.MountTarget != "" {
		g.mountSel.Selected = cfg.MountTarget // 恢复上次选择（刷新设备后会自动校正）
	}

	clipSupported := runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	g.clipSyncCB = widget.NewCheck("开启剪贴板同步（需先连接网络）", func(on bool) { g.onClipSyncToggle() })
	if clipSupported {
		g.clipSyncCB.SetChecked(cfg.ClipSync) // 触发回调，但 clipUIReady=false 时不处理
	} else {
		g.clipSyncCB.SetChecked(false)
		g.clipSyncCB.Disable() // Linux 等平台尚未接入剪贴板读写，禁用开关避免误开
	}
	g.clipUIReady = true
	clipDesc := "开启后：本机复制的文字或图片会自动发给所有在线设备；\n收到对方复制的内容会自动写入本机剪贴板，直接粘贴即可。"
	if !clipSupported {
		clipDesc = "当前平台暂不支持剪贴板同步（Windows / macOS 可用）。"
	}
	tabClip := container.NewVBox(
		g.clipSyncCB,
		widget.NewLabel(clipDesc),
		widget.NewSeparator(),
		widget.NewLabel("提示：只同步文字和图片，不转发文件。"),
	)

	tabs := container.NewAppTabs(
		container.NewTabItem("文件互传", tabFile),
		container.NewTabItem("磁盘共享", tabShare),
		container.NewTabItem("剪贴板同步", tabClip),
		container.NewTabItem("截屏贴图", g.buildShotTab(cfg)),
		container.NewTabItem("设置", g.buildSettingsTab(cfg)),
	)

	logScroll := container.NewScroll(g.logTE)
	logScroll.SetMinSize(fyne.NewSize(0, 130))

	// 状态行右侧放「检查更新」按钮：macOS 上主菜单在屏幕顶部菜单栏、窗口里看不到，
	// 这里留一个可见入口，与 Windows 版「帮助 → 检查更新」功能一致。
	updateBtn := widget.NewButton("检查更新", g.onCheckUpdate)
	statusRow := container.NewBorder(nil, nil, nil, updateBtn, g.statusLB)

	// Tab 区整体放进滚动容器：任何一个 Tab 的最小高度都不再把窗口撑到接近满屏
	// （此前窗口被撑到 620×935，拖拽区吃掉大半屏，底部状态栏/日志被挤出可视范围）。
	tabsScroll := container.NewScroll(tabs)

	w.SetContent(container.NewBorder(
		codeRow,
		container.NewVBox(statusRow, g.bar, widget.NewSeparator(), widget.NewLabel("日志:"), logScroll),
		nil, nil,
		tabsScroll,
	))

	// 整个窗口作为拖放区域
	w.SetOnDropped(func(_ fyne.Position, uris []fyne.URI) {
		var paths []string
		for _, u := range uris {
			if p := u.Path(); p != "" {
				paths = append(paths, p)
			}
		}
		if len(paths) > 0 {
			g.send(paths)
		}
	})

	// 不再提示 sudo：v1.0.17 起 GUI 一律以登录用户身份运行，
	// 需要 root 的组网步骤会自己弹一次系统授权（弹框里会要求输入密码）
	g.logf("提示: 首次连接网络时系统会请求授权（用于建立虚拟网卡）。接收目录: %s", dlDirOf())
	g.logf("提示: 点窗口关闭按钮会缩到%s，仍在后台接收文件；点%s图标可重新打开。", trayLabel, trayLabel)

	// 系统托盘（macOS 菜单栏）：关窗口不退出
	g.initTray(a)

	// 截屏贴图：注册全局热键（Carbon），失败不影响其它功能
	g.sm.startHotkeys()

	// 自测：ETF_SHOT_SELFTEST=1 时跑一遍「整屏截屏 → 标注 → 自动保存」
	if os.Getenv("ETF_SHOT_SELFTEST") != "" {
		go func() {
			time.Sleep(2 * time.Second)
			g.sm.selfTest()
		}()
	}

	// 启动自动连接：连接码已配置时，打开窗口即自动组网并搜索设备
	if cfg.Name != "" {
		go func() {
			time.Sleep(800 * time.Millisecond) // 等 Fyne 主循环起来再投递 UI 调用
			if err := g.ensureNet(cfg.Name); err != nil {
				g.setStatus("自动连接失败: " + err.Error())
				g.logf("[网络] 自动连接失败: %v", err)
				return
			}
			// 上次开着共享：先自动恢复共享，再扫描设备。
			// 顺序很关键——refreshPeers 要扫整个 /24 网段（最多几分钟），
			// 排在它后面会让共享迟迟不生效，对方挂载一路报"找不到网络路径"。
			if cfg.ShareOn && cfg.ShareDir != "" {
				g.logf("[共享] 检测到共享开关开启，自动恢复…")
				g.ui(func() {
					g.mu.Lock()
					ready := g.netName == cfg.Name && g.shareSrv == nil
					g.mu.Unlock()
					if g.shareOn && ready {
						g.onShareToggle()
					}
				})
			} else {
				g.logf("[共享] 未自动恢复 share_on=%v share_dir=%q", cfg.ShareOn, cfg.ShareDir)
			}
			// 上次开着剪贴板同步：自动恢复（此时已连网）
			if cfg.ClipSync && clipSupported {
				g.logf("[剪贴板] 检测到同步开关开启，自动恢复…")
				g.ui(func() {
					if g.isConnected() && g.clipSyncCB.Checked {
						g.applyClipSync(true)
					}
				})
			}
			// 扫描放最后、且延后 2 秒：避免它立刻用「正在搜索设备」覆盖共享状态提示
			go func() {
				time.Sleep(2 * time.Second)
				g.refreshPeersAsync()
				g.startPolling() // 之后转入 30 秒轻量轮询，新设备上线自动进列表
			}()
		}()
	}

	g.cfgReady = true // 控件全部就绪后才允许把连接码等改动写回配置
	w.ShowAndRun()
}

// validateSoft: 校验连接码
func (g *fyneGUI) validateSoft() (name string, ok bool) {
	name = g.codeText()
	if name == "" {
		g.setStatus("请先填写连接码")
		return "", false
	}
	return name, true
}

// ensureNet: 确保已组网，并顺带开启接收监听。
// 连接码没变时只组一次；码变了必须重新组网，否则会继续待在旧网络里。
func (g *fyneGUI) ensureNet(name string) error {
	// 整个「检查是否已连 → 组网 → 启接收监听」必须串行：自动连接、共享恢复、
	// 剪贴板恢复、发送前校验都会调到这里，并发进来会各自跑一遍组网并抢 9321 端口。
	g.netMu.Lock()
	defer g.netMu.Unlock()

	// 用 localVIP 判是否已连接（而非 receiver）：接收端口被占时 receiver 可能为 nil，
	// 若据此判未连接会反复重跑组网、刷屏「已连接/端口占用」日志
	g.mu.Lock()
	already := g.localVIP != ""
	prev := g.netName
	g.mu.Unlock()
	if already && prev == name {
		return nil
	}
	if already {
		g.logf("[网络] 连接码已变更（%s → %s），重新组网…", prev, name)
		// 共享与剪贴板同步都绑在旧网络的虚拟 IP 上，必须先停掉
		g.stopShare()
		fyne.DoAndWait(func() { g.shareOn = false; g.shareBtn.SetText(shareStartTx); g.stopClipSync(); saveCfg(g.currentCfg()) })
		g.stopPolling()
		g.mu.Lock()
		old := g.receiver
		g.receiver = nil
		g.localVIP = ""
		g.netName = ""
		g.netEpoch++
		g.peers = nil
		g.mu.Unlock()
		if old != nil {
			old.Stop()
		}
		g.syncConnectBtn()
	}
	vip, err := core.EnsureNetwork(name, core.DefaultSecret, nil, 3, "", func(s string) { g.logf("%s", s) })
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.netEpoch++
	g.localVIP = vip
	g.netName = name
	g.mu.Unlock()

	var recvDir string
	fyne.DoAndWait(func() { recvDir = g.recvDir() })
	rl, err := core.StartReceiver(defaultPort, recvDir, func(msg string) {
		g.logf("%s", msg)
		// 单个文件落盘完成（"[接收] 名字（大小）← 路径"）：缩在托盘时弹系统通知
		if strings.HasPrefix(msg, "[接收] ") && strings.Contains(msg, "←") {
			g.notifyIfHidden("收到文件", msg)
		}
	})
	if err != nil {
		g.logf("[接收] 监听 %s 端口失败（不影响发送）: %v", defaultPort, err)
	}
	g.mu.Lock()
	g.receiver = rl
	g.mu.Unlock()
	g.logf("[网络] 已连接，本机地址: %s（接收目录: %s）", vip, recvDir)
	g.syncConnectBtn()
	return nil
}

// isConnected: 是否已成功组网（拿到虚拟 IP 即视为已连接）
func (g *fyneGUI) isConnected() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.localVIP != ""
}

// syncConnectBtn: 按当前连接状态刷新顶部按钮文字（连接 / 停止）
func (g *fyneGUI) syncConnectBtn() {
	text := "连接"
	if g.isConnected() {
		text = "停止"
	}
	g.ui(func() {
		if g.connectBtn != nil {
			g.connectBtn.SetText(text)
		}
	})
}

// onConnectToggle: 未连接则连接，已连接则断开
func (g *fyneGUI) onConnectToggle() {
	if g.isConnected() {
		g.mu.Lock()
		cur := g.netName
		g.mu.Unlock()
		if code := g.codeText(); code != "" && code != cur {
			g.logf("[网络] 连接码已改为 %s，按新码重新连接…", code)
			g.onConnectOnly()
			return
		}
		g.onDisconnect()
		return
	}
	g.onConnectOnly()
}

// onDisconnect: 断开网络（停核心 + 接收监听），清空设备列表，按钮回到「连接」
func (g *fyneGUI) onDisconnect() {
	g.mu.Lock()
	if g.busy {
		g.mu.Unlock()
		g.setStatus("当前任务尚未完成，请稍后重试")
		return
	}
	g.busy = true
	g.mu.Unlock()
	g.setStatus("正在断开网络…")
	go func() {
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
		}()

		g.netMu.Lock()
		defer g.netMu.Unlock()
		g.mu.Lock()
		rl := g.receiver
		g.netEpoch++
		g.resumeNetwork = g.netName
		g.receiver = nil
		g.localVIP = ""
		g.netName = ""
		g.peers = nil
		g.mu.Unlock()

		g.stopPolling()
		g.stopShare()
		fyne.DoAndWait(func() { g.shareBtn.SetText(shareStartTx); g.stopClipSync() }) // 断开网络时停止剪贴板同步（勾选状态保留，重连后自动恢复）

		if rl != nil {
			rl.Stop()
		}
		core.StopNetwork(func(s string) { g.logf("%s", s) })

		g.ui(func() {
			g.peerSel.Options = nil
			g.mountSel.Options = nil
			g.peerSel.ClearSelected()
			g.mountSel.ClearSelected()
			g.peerSel.Refresh()
			g.mountSel.Refresh()
		})
		g.setStatus("已断开网络，可重新连接")
		g.logf("[网络] 已手动断开")
		g.syncConnectBtn()
	}()
}

// refreshPeers: 发现网段内的可发送节点，填入下拉框
// refreshPeersAsync: 后台扫描设备（不占用 busy）。
// 扫描耗时可长达数十秒（网段探测），放在 busy 里会导致扫描期间
// 点共享/挂载全部提示「程序正忙」。独立 scanning 标志只防止并发扫描。
func (g *fyneGUI) refreshPeersAsync() {
	g.mu.Lock()
	if g.scanning && g.scanEpoch == g.netEpoch {
		g.mu.Unlock()
		g.setStatus("正在扫描设备，请稍候…")
		return
	}
	epoch := g.netEpoch
	g.scanEpoch = epoch
	g.scanning = true
	g.mu.Unlock()
	go func() {
		defer func() {
			g.mu.Lock()
			if epoch == g.scanEpoch {
				g.scanning = false
			}
			g.mu.Unlock()
		}()
		g.refreshPeers()
	}()
}

func (g *fyneGUI) refreshPeers() {
	g.mu.Lock()
	epoch := g.netEpoch
	vip := g.localVIP
	g.mu.Unlock()
	if vip == "" {
		g.setStatus("尚未连接网络")
		return
	}
	g.setStatus("正在搜索网络中的设备…")
	peers := core.DiscoverPeers(vip+"/24", vip, defaultPort, func(s string) { g.logf("%s", s) })

	g.mu.Lock()
	if g.localVIP != vip || g.netEpoch != epoch {
		g.mu.Unlock()
		return
	}
	g.peers = peers
	g.mu.Unlock()

	var items []string
	for _, p := range peers {
		items = append(items, displayOf(p))
	}
	g.ui(func() {
		g.peerSel.Options = items
		g.mountSel.Options = items
		g.peerSel.Refresh()
		g.mountSel.Refresh()
		g.peerSel.ClearSelected()
		g.mountSel.ClearSelected()
		// 只有一台设备时才自动选中，多台留空避免误发给别人
		if len(items) == 1 {
			g.peerSel.SetSelected(items[0])
			g.mountSel.SetSelected(items[0])
		}
	})

	if len(peers) == 0 {
		g.setStatus("未发现设备，请核对双方连接码、虚拟网段和接收端口 9321")
		g.logf("[发现] 未发现设备。仅扫描本机 %s 所在的 /24 网段，请核对双方连接码、虚拟地址及 9321 监听", vip)
	} else if len(peers) == 1 {
		g.setStatus("已发现 1 台设备，默认选中，可直接发送或挂载")
		g.logf("[发现] 已发现 1 台设备，自动选中: %s", displayOf(peers[0]))
	} else {
		g.setStatus(fmt.Sprintf("发现 %d 台设备，请在「发送给 / 挂载设备」里选择目标", len(peers)))
		g.logf("[发现] 发现 %d 台设备，请手动选择目标", len(peers))
	}
}

func displayOf(p core.PeerInfo) string {
	if p.Host != "" {
		return fmt.Sprintf("%s (%s)", p.Host, p.IP)
	}
	return p.IP
}

/* ---------------- 设备自动刷新轮询 ---------------- */

// startPolling: 连接成功后启动设备自动刷新（每 30 秒一次轻量轮询）。
// 让后来上线的设备不用手动点「刷新」就自动出现在列表里。
func (g *fyneGUI) startPolling() {
	g.mu.Lock()
	if g.pollStart || g.localVIP == "" {
		g.mu.Unlock()
		return
	}
	g.pollStart = true
	g.pollDone = make(chan struct{})
	done := g.pollDone
	g.mu.Unlock()
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				g.pollOnce()
			}
		}
	}()
}

// stopPolling: 断开网络时停止轮询
func (g *fyneGUI) stopPolling() {
	g.mu.Lock()
	if g.pollStart && g.pollDone != nil {
		close(g.pollDone)
	}
	g.pollStart = false
	g.mu.Unlock()
}

// pollOnce: 一轮轻量发现 + 差异更新。列表没变就不动 UI，
// 变了也保留用户当前选中的目标（除非那台设备已下线）。
func (g *fyneGUI) pollOnce() {
	g.mu.Lock()
	if g.scanning && g.scanEpoch == g.netEpoch {
		g.mu.Unlock()
		return
	}
	g.scanning = true
	g.scanEpoch = g.netEpoch
	epoch := g.netEpoch
	vip := g.localVIP
	g.mu.Unlock()
	var prevSel string
	fyne.DoAndWait(func() { prevSel = g.peerSel.Selected })
	if vip == "" {
		g.mu.Lock()
		g.scanning = false
		g.mu.Unlock()
		return
	}

	peers := core.PollPeers(vip, defaultPort)

	g.mu.Lock()
	if g.scanEpoch == epoch {
		g.scanning = false
	}
	if g.localVIP != vip || g.netEpoch != epoch {
		g.mu.Unlock()
		return
	}
	if !peersEqual(g.peers, peers) {
		g.peers = peers
	} else {
		g.mu.Unlock()
		return
	}
	prevSelValid := false
	var items []string
	for _, p := range peers {
		items = append(items, displayOf(p))
		if displayOf(p) == prevSel {
			prevSelValid = true
		}
	}
	g.mu.Unlock()

	g.ui(func() {
		g.peerSel.Options = items
		g.mountSel.Options = items
		g.peerSel.Refresh()
		g.mountSel.Refresh()
		if prevSelValid {
			g.peerSel.SetSelected(prevSel)
			g.mountSel.SetSelected(prevSel)
		} else {
			g.peerSel.ClearSelected()
			g.mountSel.ClearSelected()
			if len(items) == 1 {
				g.peerSel.SetSelected(items[0])
				g.mountSel.SetSelected(items[0])
			} else if len(peers) > 1 {
				g.logf("[发现] 设备列表已更新，共 %d 台，请重新选择目标", len(peers))
			}
		}
	})
	if len(peers) > 0 {
		g.logf("[发现] 自动刷新: %d 台设备在线", len(peers))
	}
}

// peersEqual: 判断两份设备列表是否一致（按 IP+Port 比对，主机名变化不触发刷新）
func peersEqual(a, b []core.PeerInfo) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].IP != b[i].IP || a[i].Port != b[i].Port {
			return false
		}
	}
	return true
}

// peerAddr: 从下拉框选中项解析 IP:端口
func (g *fyneGUI) peerAddr(sel string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, p := range g.peers {
		if displayOf(p) == sel {
			return core.NormalizeTo(p.IP + ":" + p.Port)
		}
	}
	// 手动输入：可能直接是 IP 或 IP:端口
	if sel != "" {
		return core.NormalizeTo(sel)
	}
	return ""
}

// peerIP: 从下拉框选中项解析出设备虚拟 IP（挂载时端口另配）
func (g *fyneGUI) peerIP(sel string) string {
	// 优先从显示文本解析：「主机名 (10.x.x.x)」或纯 IP，不依赖下拉内部状态
	if sel != "" {
		if m := ipInTextRe.FindStringSubmatch(sel); m != nil {
			return m[1]
		}
		if h, _, err := net.SplitHostPort(sel); err == nil {
			return h
		}
		return strings.TrimSpace(sel)
	}
	// 下拉没有选中文本时兜底：只有一台设备就默认它
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.peers) == 1 {
		return g.peers[0].IP
	}
	return ""
}

var ipInTextRe = regexp.MustCompile(`\((\d{1,3}(?:\.\d{1,3}){3})\)`)

// send: 组网（若未连）+ 发送文件
func (g *fyneGUI) send(paths []string) {
	g.mu.Lock()
	if g.busy {
		g.mu.Unlock()
		g.logf("正在传输中，请等待当前任务完成")
		return
	}
	g.busy = true
	g.mu.Unlock()

	g.setStatus("正在连接网络…")
	g.setBar(0)

	go func() {
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
		}()

		name, ok := g.validateSoft()
		if !ok {
			return
		}
		if err := g.ensureNet(name); err != nil {
			g.setStatus("连接失败: " + err.Error())
			g.logf("[网络] 连接失败: %v", err)
			return
		}

		// 还没发现过设备就先搜一轮
		g.mu.Lock()
		havePeers := len(g.peers) > 0
		g.mu.Unlock()
		if !havePeers {
			g.refreshPeers()
		}

		var sel string
		fyne.DoAndWait(func() { sel = g.peerSel.Selected })
		g.mu.Lock()
		peers := g.peers
		g.mu.Unlock()
		if sel == "" && len(peers) == 1 {
			g.ui(func() { g.peerSel.SetSelected(displayOf(peers[0])) })
			sel = displayOf(peers[0])
		}
		target := g.peerAddr(sel)
		if target == "" {
			g.setStatus("请选择要发送给的设备（或点击刷新设备）")
			g.logf("[发送] 未选择目标设备，已取消")
			return
		}
		g.ui(func() { saveCfg(g.currentCfg()) })

		g.setStatus("发送中…")
		start := time.Now()
		err := core.SendFiles(target, paths, func(p core.SendProgress) {
			switch {
			case p.FileSize == -1:
				g.logf("跳过(不存在): %s", p.File)
			case p.FileSize == -2:
				g.logf("跳过(暂不支持目录): %s", p.File)
			case p.DoneFile:
				g.logf("✔ 完成: %s（%s）", p.File, core.Human(p.FileSize))
			default:
				pct := float64(p.Done) / float64(max64(p.FileSize, 1))
				g.setBar(pct)
				g.setStatus(fmt.Sprintf("发送中 (%d/%d): %s  %d%%",
					p.FileIdx+1, p.FileCount, p.File, int(pct*100)))
			}
		})
		if err != nil {
			g.setStatus("发送失败: " + err.Error())
			g.logf("✘ 发送失败: %v", err)
			return
		}
		g.setBar(1)
		g.setStatus(fmt.Sprintf("完成 ✔ 共 %d 个文件，耗时 %.1f 秒", len(paths), time.Since(start).Seconds()))
		g.logf("[发送] 全部完成 → %s（%.1f 秒）", target, time.Since(start).Seconds())
	}()
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func (g *fyneGUI) onBrowse() {
	if _, ok := g.validateSoft(); !ok {
		return
	}
	dlg := dialog.NewFileOpen(func(rc fyne.URIReadCloser, err error) {
		if err != nil || rc == nil {
			return
		}
		p := rc.URI().Path()
		rc.Close()
		g.send([]string{p})
	}, g.w)
	dlg.Resize(fyne.NewSize(700, 500))
	dlg.Show()
}

// onBrowseDir: 选择接收文件保存目录
func (g *fyneGUI) onBrowseDir() {
	dlg := dialog.NewFolderOpen(func(lu fyne.ListableURI, err error) {
		if err != nil || lu == nil {
			return
		}
		dir := lu.Path()
		g.saveLE.SetText(dir)
		saveCfg(g.currentCfg())
		g.logf("[接收] 保存目录已设置: %s（若已连接网络，下次连接后生效）", dir)
	}, g.w)
	dlg.Resize(fyne.NewSize(700, 500))
	dlg.Show()
}

// onConnectOnly: 连接网络 + 自动发现节点
func (g *fyneGUI) resumeServices() {
	g.ui(func() {
		g.mu.Lock()
		if g.localVIP == "" || g.resumeNetwork == "" {
			g.mu.Unlock()
			return
		}
		same := g.resumeNetwork == g.netName
		g.resumeNetwork = ""
		active := g.shareSrv != nil
		g.mu.Unlock()
		if !same {
			g.shareOn = false
			saveCfg(g.currentCfg())
			return
		}
		if g.clipSyncCB.Checked {
			g.applyClipSync(true)
		}
		if g.shareOn && !active {
			g.onShareToggle()
		}
	})
}

func (g *fyneGUI) onConnectOnly() {
	name, ok := g.validateSoft()
	if !ok {
		return
	}
	g.mu.Lock()
	if g.busy {
		g.mu.Unlock()
		g.setStatus("当前任务尚未完成，请稍后重试")
		return
	}
	g.busy = true
	g.mu.Unlock()
	g.setStatus("正在连接网络…")
	go func() {
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
			g.resumeServices()
		}()
		if err := g.ensureNet(name); err != nil {
			g.setStatus("连接失败: " + err.Error())
			g.logf("[网络] 连接失败: %v", err)
			return
		}
		g.refreshPeersAsync()
		g.startPolling()
	}()
}

// onRefresh: 刷新设备列表（未连接则先连接）
func (g *fyneGUI) onRefresh() {
	g.mu.Lock()
	busy, vip := g.busy, g.localVIP
	g.mu.Unlock()
	if busy {
		g.setStatus("当前任务尚未完成，请稍后重试")
		return
	}
	if vip == "" {
		name, ok := g.validateSoft()
		if !ok {
			return
		}
		g.mu.Lock()
		g.busy = true
		g.mu.Unlock()
		go func() {
			defer func() {
				g.mu.Lock()
				g.busy = false
				g.mu.Unlock()
				g.resumeServices()
			}()
			if err := g.ensureNet(name); err != nil {
				g.setStatus("连接失败: " + err.Error())
				g.logf("[网络] 连接失败: %v", err)
				return
			}
			g.refreshPeersAsync()
			g.startPolling()
		}()
		return
	}
	g.refreshPeersAsync()
}

/* ---------------- 磁盘共享 ---------------- */

func (g *fyneGUI) shareDir() string {
	if d := strings.TrimSpace(g.shareLE.Text); d != "" {
		return d
	}
	return g.recvDir()
}

func (g *fyneGUI) sharePort() string {
	if p := strings.TrimSpace(g.sharePortLE.Text); p != "" {
		return p
	}
	return "9323"
}

func (g *fyneGUI) mountDrive() string {
	if d := strings.TrimSpace(g.mountDriveLE.Text); d != "" {
		return d
	}
	return "Z"
}

// setMountBtns: 按挂载状态只显示一个按钮：已挂载→「卸载」，未挂载→「挂载」。
// 需在 UI 线程调用。
func (g *fyneGUI) setMountBtns(mounted bool) {
	if g.mountBtn != nil {
		if mounted {
			g.mountBtn.Hide()
		} else {
			g.mountBtn.Show()
		}
	}
	if g.unmountBtn != nil {
		if mounted {
			g.unmountBtn.Show()
		} else {
			g.unmountBtn.Hide()
		}
	}
}

// syncMountBtns: 后台检测是否已挂载，再切到对应按钮。控件读取放到 Fyne 主线程，避免竞态。
func (g *fyneGUI) syncMountBtns() {
	drive := ""
	fyne.DoAndWait(func() { drive = g.mountDrive() })
	mounted := core.IsMounted(drive)
	g.ui(func() { g.setMountBtns(mounted) })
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
	c.ExitOnClose = g.exitOnClose
	c.ShareOn = g.shareOn
	if g.clipSyncCB != nil {
		c.ClipSync = g.clipSyncCB.Checked
	}
	return c
}

func (g *fyneGUI) persistShareCfg() {
	saveCfg(g.currentCfg())
}

// onBrowseShareDir: 选择要共享的目录
func (g *fyneGUI) onBrowseShareDir() {
	if runtime.GOOS == "darwin" {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			out, err := exec.CommandContext(ctx, "osascript", "-e", `POSIX path of (choose folder with prompt "选择要共享给远端的文件夹")`).Output()
			if err != nil {
				return // 用户取消选择
			}
			dir := strings.TrimSuffix(strings.TrimSpace(string(out)), "/")
			if dir == "" {
				return
			}
			g.ui(func() {
				g.shareLE.SetText(dir)
				g.persistShareCfg()
			})
			g.logf("[共享] 已通过 macOS 系统文件夹选择器选择目录: %s", dir)
		}()
		return
	}
	dlg := dialog.NewFolderOpen(func(lu fyne.ListableURI, err error) {
		if err != nil || lu == nil {
			return
		}
		dir := lu.Path()
		g.ui(func() {
			g.shareLE.Text = dir
			g.shareLE.Refresh()
		})
		g.persistShareCfg()
		g.logf("[共享] 共享目录已设置: %s", dir)
	}, g.w)
	dlg.Resize(fyne.NewSize(700, 500))
	dlg.Show()
}

// onShareToggle: 开始 / 停止共享
func (g *fyneGUI) onShareToggle() {
	g.mu.Lock()
	active := g.shareSrv != nil
	g.mu.Unlock()
	if active {
		g.stopShare()
		g.shareOn = false
		saveCfg(g.currentCfg())
		g.ui(func() { g.shareBtn.SetText(shareStartTx) })
		g.logf("[共享] 已停止")
		return
	}
	name, ok := g.validateSoft()
	if !ok {
		return
	}
	g.mu.Lock()
	if g.busy {
		g.mu.Unlock()
		g.logf("[共享] 未开始：程序正忙")
		return
	}
	g.busy = true
	g.mu.Unlock()
	g.ui(func() { g.shareBtn.Disable() })
	g.setStatus("正在连接网络…")
	go func() {
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
			g.ui(func() { g.shareBtn.Enable() })
		}()
		if err := g.ensureNet(name); err != nil {
			g.setStatus("连接失败: " + err.Error())
			g.logf("[网络] 连接失败: %v", err)
			return
		}
		g.mu.Lock()
		vip := g.localVIP
		g.mu.Unlock()

		var dir, port string
		var ro bool
		fyne.DoAndWait(func() { dir, port, ro = g.shareDir(), g.sharePort(), g.shareROCB.Checked })
		srv, err := core.StartShare(vip, port, dir, core.DefaultSecret, ro, g.logf)
		if err != nil {
			g.logf("[共享] 失败: %v", err)
			g.setStatus("共享失败: " + err.Error())
			if runtime.GOOS == "darwin" && strings.Contains(err.Error(), "本程序没有读取该目录的系统权限") {
				g.ui(func() {
					dialog.ShowCustomConfirm("需要允许访问共享目录", "打开隐私设置", "稍后", widget.NewLabel("macOS 已阻止读取所选目录。\n请在「文件与文件夹」中允许访问对应目录，\n然后重试共享，或浏览选择其他目录。"), func(openSettings bool) {
						if openSettings {
							if e := exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Privacy_FilesAndFolders").Start(); e != nil {
								g.logf("[共享] 打开隐私设置失败: %v", e)
							}
						}
					}, g.w)
				})
			}
			return
		}
		fyne.DoAndWait(func() {
			g.mu.Lock()
			g.shareSrv = srv
			g.mu.Unlock()
			g.shareOn = true
			g.shareLE.SetText(dir)
			g.persistShareCfg()
			g.shareBtn.SetText("停止共享")
		})
		g.setStatus(fmt.Sprintf("共享中: %s ← %s", dir, srv.Addr))
		g.logf("[共享] 对方挂载: Finder ⌘K 输入 %s（用户 etf）", srv.Addr)
	}()
}

// onMount: 把选中的远端设备共享挂载为本机磁盘（IP 由设备自动解析）
func (g *fyneGUI) onMount() {
	name, ok := g.validateSoft()
	if !ok {
		return
	}
	g.mu.Lock()
	vip := g.localVIP
	hasPeers := len(g.peers) > 0
	if g.busy {
		g.mu.Unlock()
		g.setStatus("当前任务尚未完成，请稍后重试")
		return
	}
	g.busy = true
	g.mu.Unlock()
	g.ui(func() { g.mountBtn.Disable(); g.unmountBtn.Disable() })

	go func() {
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
			g.ui(func() { g.mountBtn.Enable(); g.unmountBtn.Enable() })
			g.syncMountBtns()
		}()
		if vip == "" {
			g.setStatus("正在连接网络…")
			if err := g.ensureNet(name); err != nil {
				g.setStatus("连接失败: " + err.Error())
				g.logf("[网络] 连接失败: %v", err)
				return
			}
		}
		if !hasPeers {
			g.refreshPeers() // 顺带把两个下拉都填好并自动选中第一台
		}
		var sel, port, drive string
		fyne.DoAndWait(func() { sel, port, drive = g.mountSel.Selected, g.sharePort(), g.mountDrive() })
		ip := g.peerIP(sel)
		if ip == "" {
			g.logf("[挂载] 未找到可挂载设备: sel=%q", sel)
			g.setStatus("未找到可挂载的设备，请确认对方已开启「开始共享」")
			return
		}
		addr := ip + ":" + port
		g.setStatus("正在挂载 " + addr + "…")
		res, err := core.MountRemote(addr, core.DefaultSecret, drive, g.logf)
		if err != nil {
			g.logf("[挂载] ✘ %v", err)
			g.setStatus("挂载失败: " + err.Error())
			return
		}
		g.logf("[挂载] %s", res)
		g.setStatus(res)
	}()
}

// onUnmount: 卸载挂载的磁盘
func (g *fyneGUI) onUnmount() {
	g.mu.Lock()
	if g.busy {
		g.mu.Unlock()
		g.setStatus("当前任务尚未完成，请稍后重试")
		return
	}
	g.busy = true
	g.mu.Unlock()
	g.ui(func() { g.mountBtn.Disable(); g.unmountBtn.Disable() })
	go func() {
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
			g.ui(func() { g.mountBtn.Enable(); g.unmountBtn.Enable() })
			g.syncMountBtns()
		}()
		var drive string
		fyne.DoAndWait(func() { drive = g.mountDrive() })
		res, err := core.UnmountRemote(drive, g.logf)
		if err != nil {
			g.logf("[卸载] ✘ %v", err)
			g.setStatus("卸载失败: " + err.Error())
			return
		}
		g.logf("[卸载] %s", res)
		g.setStatus(res)
	}()
}
