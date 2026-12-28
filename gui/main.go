//go:build windows

// etf-gui - etf 图形界面版：填连接码，连接后自动发现网络里的
// 可发送节点（运行 etf receive 的对端），下拉选择，文件拖进窗口即发送。
// 组网逻辑复用 core（etfnet.dll 进程内组网优先，外部核心兜底），
// 同时自动开启接收监听，本机也能接收对方发来的文件。
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
	"golang.org/x/sys/windows/registry"

	"etf/core"
)

const defaultPort = "9321"

// 窗口标题：单实例检测靠它找回已运行的窗口，改动时保持一致
const windowTitle = "etf 快传 - 文件互传工具"

// appTitle: 允许环境变量覆盖窗口标题（测试多实例用）
func appTitle() string {
	if t := os.Getenv("ETF_GUI_TITLE"); t != "" {
		return t
	}
	return windowTitle
}

// 固定秘钥统一放 core.DefaultSecret，各端共用

type guiConfig struct {
	Name        string `json:"name"`
	Secret      string `json:"secret"`
	Target      string `json:"target"`
	SaveDir     string `json:"save_dir,omitempty"`
	ShareDir    string `json:"share_dir,omitempty"`
	SharePort   string `json:"share_port,omitempty"`
	ShareRO     bool   `json:"share_ro,omitempty"`
	MountTarget string `json:"mount_target,omitempty"`
	MountDrive  string `json:"mount_drive,omitempty"`
	ExitOnClose bool   `json:"exit_on_close,omitempty"` // true=点关闭直接退出；false(默认)=缩到托盘
	ShareOn     bool   `json:"share_on,omitempty"`      // 共享开关状态：重启后自动恢复共享
	HotShot     string `json:"hot_shot,omitempty"`      // 截屏快捷键（默认 F4）
	HotShotCopy string `json:"hot_shot_copy,omitempty"` // 截屏并复制（默认 Ctrl+F1）
	HotPin      string `json:"hot_pin,omitempty"`       // 贴图（默认 F3）
	HotPinsHide string `json:"hot_pins_hide,omitempty"` // 显示/隐藏贴图（默认 Shift+F3）
	HotDisabled bool   `json:"hot_disabled,omitempty"`  // 禁用全部热键
	ShotDir     string `json:"shot_dir,omitempty"`      // 截图保存目录
	ShotSave    bool   `json:"shot_save,omitempty"`     // 截图是否落盘（默认 false=只复制到剪贴板）
	ClipSync    bool   `json:"clip_sync,omitempty"`     // 剪贴板同步开关：重启后自动恢复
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

type etfGUI struct {
	mw            *walk.MainWindow
	tabs          *walk.TabWidget
	nameLE        *walk.LineEdit
	connectBtn    *walk.PushButton
	saveLE        *walk.LineEdit
	peerCB        *walk.ComboBox
	logTE         *walk.TextEdit
	bar           *walk.ProgressBar
	statusLB      *walk.Label
	shareLE       *walk.LineEdit
	sharePortLE   *walk.LineEdit
	shareROCB     *walk.CheckBox
	shareBtn      *walk.PushButton
	mountCB       *walk.ComboBox
	mountCapacity *walk.Label
	mountDriveLE  *walk.LineEdit
	mountBtn      *walk.PushButton
	unmountBtn    *walk.PushButton
	shareSrv      *core.ShareServer

	// 剪贴板同步
	clipSyncCB *walk.CheckBox
	clipSync   *core.ClipSync

	// 截屏贴图
	sm           *shotMgr
	shotDirLE    *walk.LineEdit
	shotSaveCB   *walk.CheckBox
	shotTable    *walk.TableView
	shotModel    *shotModel
	hotLabels    map[int]*walk.Label
	hotPtrs      map[int]**walk.Label // Create 期间接控件，之后回填 hotLabels
	hotDisableCB *walk.CheckBox

	// 设置页
	exitCloseCB *walk.CheckBox

	// 托盘
	ni            *walk.NotifyIcon
	trayIcon      walk.Image
	trayStatus    *walk.Action
	exitOnClose   bool
	shareOn       bool
	exiting       bool
	trayHintShown bool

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
	code          string        // 连接码快照：输入框变化时在 UI 线程更新，供后台线程安全读取
	netName       string        // 当前已组网所用的连接码（用于判断改码后是否需要重新组网）
	cfgReady      bool          // 控件全部创建完成（此前不把改动写回配置，避免清空未赋值字段）
	pollDone      chan struct{} // 关闭即停止设备自动刷新轮询
	pollStart     bool          // 防止重复启动轮询协程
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
	ready := g.cfgReady
	g.mu.Unlock()
	// 控件还没全部创建完时不要写配置，否则会把尚未赋值的字段清空
	if !changed || !ready {
		return
	}
	saveCfg(g.currentCfg())
}

// uiSync: 把 UI 更新投递到 walk UI 线程，并兜底闭包内的 panic。
//
// 必须所有 UI 回调都走这里：walk 的 UI 回调运行在 UI 线程（窗口消息循环）里，
// 不属于任何 goroutine 的 defer recover 覆盖范围——一旦回调里 panic（例如
// TableModel.PublishRowsReset、控件未就绪时的 nil 指针），会直接带崩整个进程，
// 且 windowsgui 编译下堆栈无处输出，表现为「静默退出、查不到原因」。
// waitUI 只供后台任务读取控件，Walk 的 Synchronize 仅投递回调。
func (g *etfGUI) waitUI(fn func()) {
	done := make(chan struct{})
	g.uiSync(func() { defer close(done); fn() })
	<-done
}
func (g *etfGUI) uiSync(fn func()) {
	g.mw.Synchronize(func() {
		defer core.RecoverPanic("uiSync")
		fn()
	})
}

func (g *etfGUI) logf(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	writeLog(msg)
	now := time.Now().Format("15:04:05")
	g.uiSync(func() {
		g.logTE.AppendText(fmt.Sprintf("[%s] %s\r\n", now, msg))
	})
}

func (g *etfGUI) setStatus(s string) {
	g.uiSync(func() {
		g.statusLB.SetText(s)
		// 托盘菜单/悬浮提示同步状态，缩到托盘后也能看出在干什么
		if g.trayStatus != nil {
			_ = g.trayStatus.SetText("状态: " + truncateRunes(s, 50))
		}
		if g.ni != nil {
			_ = g.ni.SetToolTip(truncateRunes("etf 快传 · "+s, 100))
		}
	})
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

func main() {
	// 必须在任何窗口/GDI 调用之前：让截屏坐标与物理像素一致（否则
	// 高 DPI 缩放屏幕上截图内容错位、边缘发黑）
	enableDPIAware()

	// 已有实例在跑（可能缩在托盘里）就唤出它的窗口，不再起第二份
	if !acquireSingleInstance() {
		return
	}

	g := &etfGUI{}
	cfg := loadCfg()
	g.exitOnClose = cfg.ExitOnClose
	g.shareOn = cfg.ShareOn
	g.code = cfg.Name // 连接码快照初值；输入框变化时由 onCodeChanged 同步
	// 文件日志：按天滚动，保留 7 天
	openLogFile()
	// 崩溃留痕：把运行时致命错误（recover 抓不到的那类）导向 etf-crash.log
	redirectStderr()
	// 主线程（walk UI 消息循环）panic 兜底：UI 回调的 panic 不属于任何
	// goroutine 的 recover 范围，会一路传播到 main 并带崩进程。windowsgui 下
	// 堆栈无处输出，这里捕获后写文件日志，避免"应用无故退出"查不到原因。
	defer func() {
		if r := recover(); r != nil {
			writeLog(fmt.Sprintf("[致命] 主线程 panic: %v\n%s", r, debug.Stack()))
		}
		writeLog("===== etf 快传退出 =====")
	}()
	// 后台 goroutine panic 兜底：windowsgui 下 panic 堆栈无处输出，
	// 捕获后写文件日志，避免"应用无故退出"却查不到原因。
	core.SetPanicHook(func(where string, v any, stack []byte) {
		writeLog(fmt.Sprintf("[致命] goroutine panic (%s): %v\n%s", where, v, stack))
	})
	writeLog("===== etf 快传启动 =====")
	exe, _ := os.Executable()
	writeLog(fmt.Sprintf("[启动] 版本=%s PID=%d 路径=%s", core.AppVersion, os.Getpid(), exe))
	os.MkdirAll(dlDirOf(), 0o755)
	if cfg.SaveDir != "" {
		os.MkdirAll(cfg.SaveDir, 0o755)
	}

	g.sm = newShotMgr(cfg)

	mw := MainWindow{
		AssignTo: &g.mw,
		Title:    appTitle(),
		MinSize:  Size{Width: 540, Height: 550},
		Size:     Size{Width: 580, Height: 640},
		Layout:   VBox{Margins: Margins{Left: 14, Top: 10, Right: 14, Bottom: 10}, Spacing: 6},
		MenuItems: []MenuItem{
			Action{Text: "检查更新", OnTriggered: g.onCheckUpdate},
			Action{Text: "关于", OnTriggered: g.onAbout},
		},
		Children: []Widget{
			// 全局：连接码（两个功能共用）+ 一键连接
			Composite{
				Layout: Grid{Columns: 2, Spacing: 8, Margins: Margins{Left: 0, Right: 0}},
				Children: []Widget{
					Label{Text: "连接码:"},
					Composite{
						Layout: HBox{Margins: Margins{}, Spacing: 6},
						Children: []Widget{
							LineEdit{AssignTo: &g.nameLE, CueBanner: "与对方约定一致的连接码", Text: cfg.Name, OnTextChanged: g.onCodeChanged},
							PushButton{AssignTo: &g.connectBtn, Text: "连接", MinSize: Size{Width: 76}, MaxSize: Size{Width: 76}, OnClicked: g.onConnectToggle},
						},
					},
				},
			},
			// 两个功能分 Tab 页
			TabWidget{
				AssignTo: &g.tabs,
				Pages: []TabPage{
					{
						Title: "文件互传",
						Content: Composite{
							Layout: VBox{Margins: Margins{Left: 8, Top: 10, Right: 8, Bottom: 8}, Spacing: 10},
							Children: []Widget{
								Composite{
									Layout: Grid{Columns: 2, Spacing: 8, Margins: Margins{Left: 0, Right: 0}},
									Children: []Widget{
										Label{Text: "接收目录:"},
										Composite{
											Layout: HBox{Margins: Margins{}, Spacing: 6},
											Children: []Widget{
												LineEdit{AssignTo: &g.saveLE, CueBanner: "默认: 程序目录\\etf-downloads", Text: cfg.SaveDir},
												PushButton{Text: "浏览…", OnClicked: g.onBrowseDir},
											},
										},
										Label{Text: "发送给:"},
										Composite{
											Layout: HBox{Margins: Margins{}, Spacing: 6},
											Children: []Widget{
												ComboBox{AssignTo: &g.peerCB},
												PushButton{Text: "刷新设备", OnClicked: g.onRefresh},
											},
										},
									},
								},
								GroupBox{
									Title:   "发送文件",
									Layout:  VBox{Margins: Margins{Left: 10, Top: 10, Right: 10, Bottom: 10}, Spacing: 10},
									MinSize: Size{Height: 200}, // 兜底高度；内部带弹簧，窗口拉高时它会吃掉全部剩余空间
									Children: []Widget{
										VSpacer{},
										Label{
											Text:      "⇩  把文件拖进本窗口任意位置，松手即发送 ⇩",
											Font:      Font{PointSize: 13, Bold: true},
											Alignment: AlignHCenterVCenter,
										},
										Label{
											Text:      "（也可点击下方按钮选择文件）",
											Alignment: AlignHCenterVCenter,
										},
										VSpacer{},
										Composite{
											Layout: HBox{Margins: Margins{}, Spacing: 8},
											Children: []Widget{
												PushButton{Text: "选择文件发送…", OnClicked: g.onBrowse},
											},
										},
									},
								},
							},
						},
					},
					{
						Title: "磁盘共享",
						Content: Composite{
							Layout: VBox{Margins: Margins{Left: 8, Top: 10, Right: 8, Bottom: 8}, Spacing: 10},
							Children: []Widget{
								Composite{
									Layout: Grid{Columns: 2, Spacing: 8, Margins: Margins{Left: 0, Right: 0}},
									Children: []Widget{
										Label{Text: "共享目录:"},
										Composite{
											Layout: HBox{Margins: Margins{}, Spacing: 6},
											Children: []Widget{
												LineEdit{AssignTo: &g.shareLE, CueBanner: "默认: 接收目录", Text: cfg.ShareDir},
												PushButton{Text: "浏览…", OnClicked: g.onBrowseShareDir},
											},
										},
										Label{Text: "设置:"},
										Composite{
											Layout: HBox{Margins: Margins{}, Spacing: 6},
											Children: []Widget{
												Label{Text: "端口"},
												LineEdit{AssignTo: &g.sharePortLE, Text: cfg.SharePort, CueBanner: "9323", MinSize: Size{Width: 56}, MaxSize: Size{Width: 56}},
												CheckBox{AssignTo: &g.shareROCB, Text: "只读（禁止远端写入）", Checked: cfg.ShareRO},
											},
										},
									},
								},
								PushButton{AssignTo: &g.shareBtn, Text: "开始共享（把本机目录发布给远端）", OnClicked: g.onShareToggle},
								Label{Text: "— 或挂载对方共享的目录为本机磁盘 —"},
								Composite{
									Layout: Grid{Columns: 2, Spacing: 8, Margins: Margins{Left: 0, Right: 0}},
									Children: []Widget{
										Label{Text: "挂载设备:"},
										Composite{
											Layout: HBox{Margins: Margins{}, Spacing: 6},
											Children: []Widget{
												ComboBox{AssignTo: &g.mountCB},
												PushButton{Text: "刷新设备", OnClicked: g.onRefresh},
											},
										},
										Label{Text: "远端容量:"},
										Label{AssignTo: &g.mountCapacity, Text: "挂载后查询"},
										Label{Text: "盘符:"},
										Composite{
											Layout: HBox{Margins: Margins{}, Spacing: 6},
											Children: []Widget{
												LineEdit{AssignTo: &g.mountDriveLE, CueBanner: "Z", Text: cfg.MountDrive, MinSize: Size{Width: 40}, MaxSize: Size{Width: 40}},
												PushButton{AssignTo: &g.mountBtn, Text: "挂载", OnClicked: g.onMount},
												PushButton{AssignTo: &g.unmountBtn, Text: "卸载", OnClicked: g.onUnmount},
											},
										},
									},
								},
								VSpacer{},
							},
						},
					},
					{
						Title: "剪贴板同步",
						Content: Composite{
							Layout: VBox{Margins: Margins{Left: 10, Top: 12, Right: 10, Bottom: 10}, Spacing: 12},
							Children: []Widget{
								CheckBox{AssignTo: &g.clipSyncCB, Text: "开启剪贴板同步（需先连接网络）", Checked: cfg.ClipSync, OnClicked: g.onClipSyncToggle},
								Label{Text: "开启后：本机复制的文字或图片会自动发给所有在线设备；\n收到对方复制的内容会自动写入本机剪贴板，直接粘贴即可。"},
								Label{Text: "提示：只同步文字和图片；剪贴板同步不会转发文件，也不会覆盖本机已复制且未变化的内容。"},
								VSpacer{},
							},
						},
					},
					g.buildShotTab(cfg),
					g.buildSettingsTab(cfg),
				},
			},
			Label{AssignTo: &g.statusLB, Text: "就绪。填好连接码 → 点「连接」→ 拖文件即发。"},
			ProgressBar{AssignTo: &g.bar, MinValue: 0, MaxValue: 100, MinSize: Size{Height: 12}},
			GroupBox{
				Title:  "日志",
				Layout: VBox{},
				Children: []Widget{
					TextEdit{AssignTo: &g.logTE, ReadOnly: true, VScroll: true, MinSize: Size{Height: 130}},
				},
			},
		},
	}
	if err := mw.Create(); err != nil {
		walk.MsgBox(nil, "错误", "窗口创建失败: "+err.Error(), walk.MsgBoxIconError)
		os.Exit(1)
	}
	g.cfgReady = true // 控件全部就绪后才允许把连接码等改动写回配置

	// 自测/直达：ETF_GUI_TAB=1 磁盘共享 / 2 剪贴板同步 / 3 截屏贴图 / 4 设置
	// 延迟到消息循环启动后再切换（创建后立即设置偶发被 walk 重置）
	if t := os.Getenv("ETF_GUI_TAB"); t != "" && g.tabs != nil {
		idx := -1
		switch t {
		case "1":
			idx = 1
		case "2":
			idx = 2
		case "3":
			idx = 3
		case "4":
			idx = 4
		}
		if idx >= 0 {
			go func() {
				defer core.RecoverPanic("switchTab")
				time.Sleep(300 * time.Millisecond)
				g.uiSync(func() { g.tabs.SetCurrentIndex(idx) })
			}()
		}
	}

	// 整个窗口作为拖放区域
	g.mw.DropFiles().Attach(func(files []string) { g.send(files) })

	// 截屏贴图：热键线程启动 + 注册全局快捷键
	g.sm.start(g)
	g.sm.applyAllAsync()

	// 系统托盘：关闭按钮默认缩到托盘，后台继续接收
	g.initTray()

	g.logf("提示: 建议以管理员身份运行。接收的文件保存在: %s", g.recvDir())
	g.logf("提示: 点右上角关闭窗口会缩到系统托盘，仍在后台接收文件；右键托盘图标可退出。")
	if cfg.Target != "" {
		g.peerCB.SetText(cfg.Target)
	}
	if cfg.MountTarget != "" {
		g.mountCB.SetText(cfg.MountTarget)
	}

	// 启动自动连接：连接码已配置时，打开窗口即自动组网并搜索设备
	if cfg.Name != "" {
		go func() {
			defer core.RecoverPanic("startupAutoConnect")
			if err := g.ensureNet(cfg.Name, core.DefaultSecret); err != nil {
				g.setStatus("自动连接失败: " + err.Error())
				g.logf("[网络] 自动连接失败: %v", err)
				return
			}
			// 上次开着共享：先恢复共享，再扫描设备。
			// 顺序关键——refreshPeers 要扫整个 /24 网段（耗时数十秒到几分钟），
			// 排在它后面会让共享迟迟不生效，对方挂载一路报"找不到网络路径"。
			if cfg.ShareOn && cfg.ShareDir != "" {
				g.logf("[共享] 检测到共享开关开启，自动恢复…")
				g.uiSync(func() {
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
			// 上次开着剪贴板同步：自动恢复（此时已连网， peers 由轮询逐步补齐）
			if cfg.ClipSync {
				g.logf("[剪贴板] 检测到同步开关开启，自动恢复…")
				g.uiSync(func() {
					if g.clipSyncCB != nil {
						g.clipSyncCB.SetChecked(true)
					}
					g.applyClipSync(true)
				})
			}
			time.Sleep(2 * time.Second) // 让共享状态提示先落地，避免被「正在搜索设备」覆盖
			g.refreshPeers()
			g.startPolling() // 之后转入 30 秒轻量轮询，新设备上线自动进列表
		}()
	}

	// 启动静默检测新版本（菜单「检查更新」手动升级）
	setupUpdate(g)

	// 按盘符实际挂载状态，只显示「挂载」或「卸载」其中一个按钮
	go g.syncMountBtns()

	g.mw.Run()

	// 退出前收掉托盘图标（窗口已 Disposed 时 Dispose 是空操作）
	if g.ni != nil {
		_ = g.ni.Dispose()
		g.ni = nil
	}
	// 停止截屏贴图线程（注销热键、销毁贴图）
	if g.sm != nil {
		g.sm.stop()
	}
}

// validate: 读取并校验配置，保存供下次使用
func (g *etfGUI) validate() (name, secret, target string, ok bool) {
	name = g.codeText()
	secret = core.DefaultSecret // 界面不再暴露秘钥，固定内置值
	target = safeComboText(g.peerCB)
	if name == "" {
		g.uiSync(func() { g.statusLB.SetText("请先填写连接码") })
		return
	}
	if target == "" {
		g.uiSync(func() { g.statusLB.SetText("请先连接网络并选择要发送给的设备") })
		return
	}
	target = core.NormalizeTo(target)
	saveCfg(g.currentCfg())
	return name, secret, target, true
}

// ensureNet: 确保已组网，并顺带开启接收监听。
// 连接码没变时只组一次；码变了必须重新组网，否则会继续待在旧网络里。
func (g *etfGUI) ensureNet(name, secret string) error {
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
		g.waitUI(func() {
			g.shareOn = false
			g.shareBtn.SetText("开始共享（把本机目录发布给远端）")
			g.stopClipSync()
			saveCfg(g.currentCfg())
		})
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
	vip, err := core.EnsureNetwork(name, secret, nil, 3, "", func(s string) { g.logf("%s", s) })
	if err != nil {
		return err
	}
	g.mu.Lock()
	g.netEpoch++
	g.localVIP = vip
	g.netName = name
	g.mu.Unlock()

	var recvDir string
	g.waitUI(func() { recvDir = g.recvDir() })
	rl, err := core.StartReceiver(defaultPort, recvDir, func(msg string) {
		g.logf("%s", msg)
		// 单个文件落盘完成（"[接收] 名字（大小）← 路径"）：缩在托盘时弹气泡提示
		if strings.HasPrefix(msg, "[接收] ") && strings.Contains(msg, "←") {
			g.notify("收到文件", msg)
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
func (g *etfGUI) isConnected() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.localVIP != ""
}

// syncConnectBtn: 按当前连接状态刷新顶部按钮文字（连接 / 停止）
func (g *etfGUI) syncConnectBtn() {
	text := "连接"
	if g.isConnected() {
		text = "停止"
	}
	g.uiSync(func() {
		if g.connectBtn != nil {
			g.connectBtn.SetText(text)
		}
	})
}

// onConnectToggle: 未连接则连接；已连接但连接码改过则按新码重连；否则断开
func (g *etfGUI) onConnectToggle() {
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
func (g *etfGUI) onDisconnect() {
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
		defer core.RecoverPanic("onDisconnect")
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
		g.waitUI(func() { g.shareBtn.SetText("开始共享（把本机目录发布给远端）"); g.stopClipSync() }) // 断开网络时停止剪贴板同步（开关勾选状态保留，重连后自动恢复）

		if rl != nil {
			rl.Stop()
		}
		core.StopNetwork(func(s string) { g.logf("%s", s) })

		g.uiSync(func() {
			clearCombo(g.peerCB)
			clearCombo(g.mountCB)
			g.peerCB.SetModel([]string{})
			g.mountCB.SetModel([]string{})
		})
		g.setStatus("已断开网络，可重新连接")
		g.logf("[网络] 已手动断开")
		g.syncConnectBtn()
	}()
}

// refreshPeersAsync: 后台扫描设备（不占用 busy）。
// 扫描耗时可长达数十秒（网段探测），放在 busy 里会导致扫描期间
// 点共享/挂载/发送全部提示「程序正忙」。独立 scanning 标志只防止并发扫描。
func (g *etfGUI) refreshPeersAsync() {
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
		defer core.RecoverPanic("refreshPeersAsync")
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

// refreshPeers: 自动发现网段内的可发送节点，填入下拉框
func (g *etfGUI) refreshPeers() {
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

	// 下拉框填充：主机名优先展示，附加 IP
	var items []string
	for _, p := range peers {
		if p.Host != "" {
			items = append(items, fmt.Sprintf("%s (%s)", p.Host, p.IP))
		} else {
			items = append(items, p.IP)
		}
	}
	g.uiSync(func() {
		g.peerCB.SetModel(items)
		g.mountCB.SetModel(items)
	})

	if len(peers) == 0 {
		g.uiSync(func() {
			clearCombo(g.peerCB)
			clearCombo(g.mountCB)
		})
		g.setStatus("未发现设备，请核对双方连接码、虚拟网段和接收端口 9321")
		g.logf("[发现] 未发现设备。仅扫描本机 %s 所在的 /24 网段，请核对双方连接码、虚拟地址及 9321 监听", vip)
	} else if len(peers) == 1 {
		// 只有一台设备：直接选中，不用手动挑
		sel := items[0]
		g.uiSync(func() {
			selectCombo(g.peerCB, 0, sel)
			selectCombo(g.mountCB, 0, sel)
		})
		g.setStatus("已发现 1 台设备，默认选中，可直接发送或挂载")
		g.logf("[发现] 已发现 1 台设备，自动选中: %s", sel)
	} else {
		// 多台设备：清空，避免误发给别人
		g.uiSync(func() {
			clearCombo(g.peerCB)
			clearCombo(g.mountCB)
		})
		g.setStatus(fmt.Sprintf("发现 %d 台设备，请在「发送给 / 挂载设备」里选择目标", len(peers)))
		g.logf("[发现] 发现 %d 台设备，请手动选择目标", len(peers))
	}
}

// selectCombo: 选中下拉框第 idx 项（可编辑 ComboBox 需要同时设索引和文本）
func selectCombo(cb *walk.ComboBox, idx int, text string) {
	if cb == nil {
		return
	}
	cb.SetCurrentIndex(idx)
	cb.SetText(text)
}

// clearCombo: 清空下拉框选择
func clearCombo(cb *walk.ComboBox) {
	if cb == nil {
		return
	}
	cb.SetCurrentIndex(-1)
	cb.SetText("")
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
func (g *etfGUI) startPolling() {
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
		defer core.RecoverPanic("startPolling")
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
func (g *etfGUI) stopPolling() {
	g.mu.Lock()
	if g.pollStart && g.pollDone != nil {
		close(g.pollDone)
	}
	g.pollStart = false
	g.mu.Unlock()
}

// pollOnce: 一轮轻量发现 + 差异更新。列表没变就不动 UI，
// 变了也保留用户当前填写的目标（除非那台设备已下线）。
func (g *etfGUI) pollOnce() {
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
	if vip == "" {
		g.mu.Lock()
		g.scanning = false
		g.mu.Unlock()
		return
	}

	// 注意：Synchronize 是异步投递，要拿 UI 线程里的值必须经 channel 阻塞等待，
	// 否则读到的永远是零值（同 syncMountBtns 的修法）
	selCh := make(chan string, 1)
	g.uiSync(func() { selCh <- safeComboText(g.peerCB) })
	prevSel := <-selCh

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

	g.uiSync(func() {
		g.peerCB.SetModel(items)
		g.mountCB.SetModel(items)
		if prevSelValid {
			g.peerCB.SetText(prevSel)
			g.mountCB.SetText(prevSel)
		} else {
			clearCombo(g.peerCB)
			clearCombo(g.mountCB)
			if len(items) == 1 {
				selectCombo(g.peerCB, 0, items[0])
				selectCombo(g.mountCB, 0, items[0])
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

// peerAddr: 从下拉框选中的显示文本解析出 IP:端口
func (g *etfGUI) peerAddr(sel string) string {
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
func (g *etfGUI) peerIP(sel string) string {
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
func (g *etfGUI) send(paths []string) {
	g.mu.Lock()
	if g.busy {
		g.mu.Unlock()
		g.logf("正在传输中，请等待当前任务完成")
		return
	}
	g.busy = true
	g.mu.Unlock()

	g.uiSync(func() {
		g.statusLB.SetText("正在连接网络…")
		g.bar.SetValue(0)
	})

	go func() {
		defer core.RecoverPanic("onSend")
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
		}()

		name, secret, ok := g.validateSoft()
		if !ok {
			return
		}
		if err := g.ensureNet(name, secret); err != nil {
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

		// 解析目标：下拉选择优先；只有一个节点时自动选中
		var sel string
		g.waitUI(func() { sel = safeComboText(g.peerCB) })
		g.mu.Lock()
		peers := g.peers
		g.mu.Unlock()
		if sel == "" && len(peers) == 1 {
			g.uiSync(func() { g.peerCB.SetText(displayOf(peers[0])) })
			sel = displayOf(peers[0])
		}
		target := g.peerAddr(sel)
		if target == "" {
			g.setStatus("请选择要发送给的设备（或点击刷新设备）")
			g.logf("[发送] 未选择目标设备，已取消")
			return
		}
		g.uiSync(func() { saveCfg(g.currentCfg()) })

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
				pct := int(p.Done * 100 / max64(p.FileSize, 1))
				g.uiSync(func() {
					g.bar.SetValue(int(pct))
					g.statusLB.SetText(fmt.Sprintf("发送中 (%d/%d): %s  %d%%",
						p.FileIdx+1, p.FileCount, p.File, pct))
				})
			}
		})
		if err != nil {
			g.setStatus("发送失败: " + err.Error())
			g.logf("✘ 发送失败: %v", err)
			return
		}
		g.uiSync(func() { g.bar.SetValue(100) })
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

// validateSoft: 只校验连接码（不校验目标节点）
func (g *etfGUI) validateSoft() (name, secret string, ok bool) {
	name = g.codeText()
	if name == "" {
		g.uiSync(func() { g.statusLB.SetText("请先填写连接码") })
		return "", "", false
	}
	return name, core.DefaultSecret, true
}

func (g *etfGUI) onBrowse() {
	if _, _, ok := g.validateSoft(); !ok {
		return
	}
	dlg := walk.FileDialog{
		Title:  "选择要发送的文件（可多选）",
		Filter: "所有文件 (*.*)|*.*",
	}
	if accepted, err := dlg.ShowOpenMultiple(g.mw); err != nil || !accepted || len(dlg.FilePaths) == 0 {
		return
	}
	g.send(dlg.FilePaths)
}

// onBrowseDir: 选择接收文件保存目录（对话框选目录，立即持久化）
func (g *etfGUI) onBrowseDir() {
	dlg := walk.FileDialog{
		Title: "选择接收文件保存目录",
	}
	if accepted, err := dlg.ShowBrowseFolder(g.mw); err != nil || !accepted || dlg.FilePath == "" {
		return
	}
	dir := dlg.FilePath
	g.saveLE.SetText(dir)
	saveCfg(g.currentCfg())
	g.logf("[接收] 保存目录已设置: %s（若已连接网络，下次连接后生效）", dir)
}

// onConnectOnly: 连接网络 + 自动发现节点
func (g *etfGUI) resumeServices() {
	g.uiSync(func() {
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
		if g.clipSyncCB.Checked() {
			g.applyClipSync(true)
		}
		if g.shareOn && !active {
			g.onShareToggle()
		}
	})
}

func (g *etfGUI) onConnectOnly() {
	name, secret, ok := g.validateSoft()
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
	g.uiSync(func() { g.statusLB.SetText("正在连接网络…") })
	go func() {
		defer core.RecoverPanic("onConnect")
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
			g.resumeServices()
		}()
		if err := g.ensureNet(name, secret); err != nil {
			g.setStatus("连接失败: " + err.Error())
			return
		}
		g.refreshPeersAsync()
		g.startPolling()
	}()
}

// onRefresh: 刷新设备列表
func (g *etfGUI) onRefresh() {
	g.mu.Lock()
	busy, vip := g.busy, g.localVIP
	g.mu.Unlock()
	if busy {
		g.setStatus("当前任务尚未完成，请稍后重试")
		return
	}
	if vip == "" {
		// 未连接则先连接再扫
		name, secret, ok := g.validateSoft()
		if !ok {
			return
		}
		g.mu.Lock()
		g.busy = true
		g.mu.Unlock()
		go func() {
			defer core.RecoverPanic("onRefreshConnect")
			defer func() {
				g.mu.Lock()
				g.busy = false
				g.mu.Unlock()
				g.resumeServices()
			}()
			if err := g.ensureNet(name, secret); err != nil {
				g.setStatus("连接失败: " + err.Error())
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

// shareDir: 共享目录 = 用户填写的目录，未填则用接收目录
func (g *etfGUI) shareDir() string {
	if d := strings.TrimSpace(g.shareLE.Text()); d != "" {
		return d
	}
	return g.recvDir()
}

// sharePort: 共享端口（默认 9323）
func (g *etfGUI) sharePort() string {
	if p := strings.TrimSpace(g.sharePortLE.Text()); p != "" {
		return p
	}
	return "9323"
}

// mountDrive: 挂载盘符（默认 Z）
func (g *etfGUI) mountDrive() string {
	if d := strings.TrimSpace(g.mountDriveLE.Text()); d != "" {
		return d
	}
	return "Z"
}

// setMountBtns: 按挂载状态只显示一个按钮：已挂载→「卸载」，未挂载→「挂载」。
// 需在 UI 线程调用（或包在 Synchronize 内）。
func (g *etfGUI) setMountBtns(mounted bool) {
	if g.mountBtn != nil {
		g.mountBtn.SetVisible(!mounted)
	}
	if g.unmountBtn != nil {
		g.unmountBtn.SetVisible(mounted)
	}
}

// syncMountBtns: 后台检测盘符是否已挂载，再切到对应按钮。
// 控件读取在 UI 线程完成；本方法自身可在任意线程调用，不阻塞调用方。
func (g *etfGUI) syncMountBtns() {
	driveCh := make(chan string, 1)
	g.uiSync(func() { driveCh <- g.mountDrive() })
	go func() {
		defer core.RecoverPanic("syncMountBtns")
		drive := <-driveCh
		mounted := core.IsMounted(drive)
		g.uiSync(func() { g.setMountBtns(mounted) })
	}()
}

// Walk 在窗口句柄失效时可能在读取文本的内部缓冲区时 panic。
// 此函数仅在 UI 线程调用，失败时返回空文本。
func safeComboText(cb *walk.ComboBox) (value string) {
	if cb == nil {
		return ""
	}
	defer func() {
		if recover() != nil {
			value = ""
		}
	}()
	return cb.Text()
}

// currentCfg: 汇总界面上所有配置项，避免各处只写局部字段而覆盖丢失其他项
func (g *etfGUI) currentCfg() guiConfig {
	c := guiConfig{Secret: core.DefaultSecret}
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

// persistShareCfg: 保存共享相关配置
func (g *etfGUI) persistShareCfg() {
	saveCfg(g.currentCfg())
}

// onBrowseShareDir: 选择要共享的目录
func (g *etfGUI) onBrowseShareDir() {
	dlg := walk.FileDialog{Title: "选择要共享给远端的目录"}
	if accepted, err := dlg.ShowBrowseFolder(g.mw); err != nil || !accepted || dlg.FilePath == "" {
		return
	}
	g.shareLE.SetText(dlg.FilePath)
	g.persistShareCfg()
}

// onShareToggle: 开始 / 停止共享
func (g *etfGUI) onShareToggle() {
	g.mu.Lock()
	cur := g.shareSrv
	g.mu.Unlock()
	if cur != nil {
		g.stopShare()
		g.shareOn = false
		saveCfg(g.currentCfg())
		g.shareBtn.SetText("开始共享（把本机目录发布给远端）")
		g.logf("[共享] 已停止")
		return
	}
	name, secret, ok := g.validateSoft()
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
	g.shareBtn.SetEnabled(false)
	g.uiSync(func() { g.statusLB.SetText("正在连接网络…") })
	go func() {
		defer core.RecoverPanic("onShareToggle")
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
			g.uiSync(func() { g.shareBtn.SetEnabled(true) })
		}()
		if err := g.ensureNet(name, secret); err != nil {
			g.setStatus("连接失败: " + err.Error())
			return
		}
		g.mu.Lock()
		vip := g.localVIP
		g.mu.Unlock()

		var dir, port, drive string
		var ro bool
		g.waitUI(func() { dir, port, ro, drive = g.shareDir(), g.sharePort(), g.shareROCB.Checked(), g.mountDrive() })
		srv, err := core.StartShare(vip, port, dir, secret, ro, g.logf)
		if err != nil {
			g.logf("[共享] 失败: %v", err)
			g.setStatus("共享失败: " + err.Error())
			return
		}
		g.waitUI(func() {
			g.mu.Lock()
			g.shareSrv = srv
			g.mu.Unlock()
			g.shareOn = true
			g.shareLE.SetText(dir)
			g.persistShareCfg()
			g.shareBtn.SetText("停止共享")
		})
		g.setStatus(fmt.Sprintf("共享中: %s ← %s", dir, srv.Addr))
		g.logf("[共享] 对方挂载: Windows → net use %s: %s /user:etf；macOS → Finder ⌘K 输入 %s",
			drive, srv.Addr, srv.Addr)
	}()
}

// onMount: 把选中的远端设备共享挂载为本机磁盘（IP 由设备自动解析）
func (g *etfGUI) onMount() {
	name, secret, ok := g.validateSoft()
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

	go func() {
		defer core.RecoverPanic("onMount")
		defer func() {
			g.mu.Lock()
			g.busy = false
			g.mu.Unlock()
		}()
		if vip == "" {
			g.setStatus("正在连接网络…")
			if err := g.ensureNet(name, secret); err != nil {
				g.setStatus("连接失败: " + err.Error())
				return
			}
		}
		if !hasPeers {
			g.refreshPeers() // 顺带把两个下拉都填好并自动选中第一台
		}
		var sel, port, drive string
		g.waitUI(func() { sel, port, drive = safeComboText(g.mountCB), g.sharePort(), g.mountDrive() })
		ip := g.peerIP(sel)
		if ip == "" {
			g.logf("[挂载] 未找到可挂载设备: sel=%q", sel)
			g.setStatus("未找到可挂载的设备，请确认对方已开启「开始共享」")
			return
		}
		addr := ip + ":" + port
		g.setStatus("正在挂载 " + addr + "…")
		res, err := core.MountRemote(addr, secret, drive, g.logf)
		if err != nil {
			g.logf("[挂载] ✘ %v", err)
			g.setStatus("挂载失败: " + err.Error())
			return
		}
		g.logf("[挂载] %s", res)
		cap, capErr := core.RemoteShareCapacity(addr, secret)
		if capErr == nil {
			label := fmt.Sprintf("可用 %s / 总计 %s", core.Human(int64(cap.Available)), core.Human(int64(cap.Total)))
			g.uiSync(func() { g.mountCapacity.SetText(label) })
			g.logf("[挂载] %s", label)
		} else {
			g.uiSync(func() { g.mountCapacity.SetText("容量未知") })
			g.logf("[挂载] 容量查询失败: %v", capErr)
		}
		setDavNiceName(ip, port, g.logf)
		// 显示名是挂载成功后才写进 MountPoints2 的，MountRemote 内部那次
		// SHCNE_DRIVEADD 早于它，必须再通知一次 Explorer 才会换上「etf 快传」。
		core.RefreshMountedDrive(drive)
		g.setStatus(res)
		g.uiSync(func() { g.setMountBtns(true) })
	}()
}

// setDavNiceName: 给 WebDAV 映射盘写 Explorer 显示名和图标。
// WebClient 映射根路径时固定叫 DavWWWRoot、图标是通用网络盘；
// 通过 MountPoints2 的 _LabelFromReg/_IconFromReg 改成「etf 快传」+ 程序图标。
func setDavNiceName(ip, port string, logf func(string, ...any)) {
	const base = `Software\Microsoft\Windows\CurrentVersion\Explorer\MountPoints2\`
	key := base + `##` + ip + `@` + port + `#DavWWWRoot`
	k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	if err != nil {
		logf("[挂载] 设置盘符显示名失败: %v", err)
		return
	}
	defer k.Close()
	k.SetStringValue("_LabelFromReg", "etf 快传")
	if exe, err := os.Executable(); err == nil {
		k.SetStringValue("_IconFromReg", exe+",0")
	}
	logf("[挂载] 盘符显示名已设为「etf 快传」")
}

// onUnmount: 卸载挂载的磁盘
func (g *etfGUI) onUnmount() {
	g.mu.Lock()
	if g.busy {
		g.mu.Unlock()
		g.setStatus("当前任务尚未完成，请稍后再卸载")
		return
	}
	g.busy = true
	g.mu.Unlock()
	drive := g.mountDrive()
	go func() {
		defer func() { g.mu.Lock(); g.busy = false; g.mu.Unlock() }()
		defer core.RecoverPanic("onUnmount")
		res, err := core.UnmountRemote(drive, g.logf)
		if err != nil {
			g.logf("[卸载] ✘ %v", err)
			g.setStatus("卸载失败: " + err.Error())
			return
		}
		g.logf("[卸载] %s", res)
		g.setStatus(res)
		g.uiSync(func() { g.setMountBtns(false); g.mountCapacity.SetText("挂载后查询") })
	}()
}
