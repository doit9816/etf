//go:build windows

// etf-gui - etf 图形界面版：填连接码，连接后自动发现网络里的
// 可发送节点（运行 etf receive 的对端），下拉选择，文件拖进窗口即发送。
// 组网逻辑复用 core（etfnet.dll 进程内组网优先，外部核心兜底），
// 同时自动开启接收监听，本机也能接收对方发来的文件。
package main

import (
	"context"
	"fmt"
	"os"
	"runtime/debug"
	"sync"
	"time"

	"github.com/lxn/walk"

	"etf/core"
	"etf/core/notes"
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

type etfGUI struct {
	notes          notes.Board
	preferredNodes []string
	mw             *walk.MainWindow
	workspaceView
	nameLE        *walk.LineEdit
	connectBtn    *actionButton
	saveLE        *walk.LineEdit
	peerCB        *walk.ComboBox
	logTE         *walk.TextEdit
	bar           *walk.ProgressBar
	statusLB      *walk.Label
	shareLE       *walk.LineEdit
	sharePortLE   *walk.LineEdit
	shareROCB     *walk.CheckBox
	shareBtn      *actionButton
	mountCB       *walk.ComboBox
	mountedList   *walk.ComboBox
	driveGen      uint64
	driveCaps     map[string]string
	mountCapacity *walk.Label
	mountDriveLE  *walk.LineEdit
	mountBtn      *actionButton
	unmountBtn    *actionButton
	shareSrv      *core.ShareServer

	// 剪贴板同步
	clipFilesCB *walk.CheckBox
	clipSyncCB  *walk.CheckBox
	clipSync    *core.ClipSync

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
	connectCancel context.CancelFunc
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
	g.preferredNodes = cfg.PreferredNodes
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

	mw := g.workspace(cfg)
	defer g.releaseImages()
	if err := mw.Create(); err != nil {
		walk.MsgBox(nil, "错误", "窗口创建失败: "+err.Error(), walk.MsgBoxIconError)
		os.Exit(1)
	}
	g.bindActions()
	if g.notes.Refresh != nil {
		g.notes.Refresh()
	}
	g.cfgReady = true // 控件全部就绪后才允许把连接码等改动写回配置

	// 自测/直达：ETF_GUI_TAB=1 磁盘共享 / 2 剪贴板同步 / 3 截屏贴图 / 4 设置
	// 延迟到消息循环启动后再切换（创建后立即设置偶发被 walk 重置）
	if t := os.Getenv("ETF_GUI_TAB"); t != "" {
		idx := -1
		switch t {
		case "1":
			idx = 1
		case "2":
			idx = 2
		case "3":
			idx = 3
		case "4":
			idx = 5
		}
		if idx >= 0 {
			go func() {
				defer core.RecoverPanic("switchTab")
				time.Sleep(300 * time.Millisecond)
				g.uiSync(func() { g.selectPage(idx) })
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
				// A subsequent manual retry should restore services only for the same network.
				g.mu.Lock()
				if g.localVIP == "" {
					g.resumeNetwork = cfg.Name
				}
				g.mu.Unlock()
				g.connectionError(err)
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

	// 启动静默检测新版本（侧栏「检查更新」手动升级）
	setupUpdate(g)

	// 刷新可用盘符和已挂载磁盘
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
