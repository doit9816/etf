// etf-fyne - etf 跨平台图形界面（macOS / Linux / Windows 通用）。
// 功能与 Windows 的 walk 版一致：填连接码 → 连接网络 → 拖文件/选文件发送，
// 同时开启接收监听。macOS/Linux 运行需 sudo/root（创建虚拟网卡）。
package main

import (
	"os"
	"runtime"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/widget"
	"sync/atomic"

	"etf/core"
	"etf/core/notes"
)

const (
	defaultPort  = "9321"
	shareStartTx = "开始共享"
)

type fyneGUI struct {
	notes              notes.Board
	mountCapacity      *widget.Label
	capacityGeneration uint64
	w                  fyne.Window
	nameLE             *widget.Entry
	network            *widget.Label
	nav                []*widget.Button
	heading            *widget.Label
	connectBtn         *widget.Button
	saveLE             *widget.Entry
	peerSel            *widget.Select
	logList            *widget.List
	logText            string
	logLines           []string
	bar                *widget.ProgressBar
	statusLB           *widget.Label
	shareLE            *widget.Entry
	sharePortLE        *widget.Entry
	shareROCB          *widget.Check
	shareBtn           *widget.Button
	mountSel           *widget.Select
	mountedList        *widget.Select
	mountDriveLE       *widget.Entry
	mountBtn           *widget.Button
	unmountBtn         *widget.Button
	shareSrv           *core.ShareServer

	// 剪贴板同步
	clipFilesCB *widget.Check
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
	darkMode    atomic.Bool
	darkModeCB  *widget.Check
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
		a.SetIcon(art("brand"))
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
	a.SetIcon(art("brand"))
	g.applyAppearance(cfg.DarkMode)
	w := a.NewWindow("etf 快传 - 文件互传工具")
	w.Resize(fyne.NewSize(940, 660))
	g.w = w
	setupUpdateMenu(w, g)
	g.sm = newShotMgr(g, cfg)
	w.SetContent(g.workspace(cfg))
	// 刷新已挂载磁盘和可用操作。
	// Fyne 的 DoAndWait 必须在独立 goroutine 里用，延后到主循环启动后执行。
	go func() {
		time.Sleep(500 * time.Millisecond)
		g.syncMountBtns()
	}()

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
			if cfg.ClipSync && (runtime.GOOS == "darwin" || runtime.GOOS == "windows") {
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
