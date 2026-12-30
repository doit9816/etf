//go:build windows

// 系统托盘：关闭窗口时缩到托盘继续后台运行（接收文件/共享不断），
// 左键单击托盘图标还原窗口，右键菜单可打开窗口 / 退出。
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/lxn/walk"
	"github.com/lxn/win"

	"etf/core"
)

// 单实例互斥体：托盘驻留后用户再次双击 exe，不再起第二份，而是唤出已有窗口
// instanceMutex: 单实例互斥体名跟随窗口标题（测试多实例时标题不同即互不干扰）
func instanceMutexName() string {
	return "Local\\etf-gui-single-instance-" + appTitle()
}

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	procCreateMutexW = kernel32.NewProc("CreateMutexW")
	instanceMutex    syscall.Handle
)

// acquireSingleInstance 返回 false 表示已有实例在运行（已尝试把它的窗口唤到前台）
func acquireSingleInstance() bool {
	name, err := syscall.UTF16PtrFromString(instanceMutexName())
	if err != nil {
		return true
	}
	h, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return true // 创建失败（权限等原因），不阻塞启动
	}
	const errAlreadyExists = syscall.Errno(183) // ERROR_ALREADY_EXISTS
	if callErr == errAlreadyExists {
		syscall.CloseHandle(syscall.Handle(h))
		activateWindowByTitle(appTitle())
		return false
	}
	instanceMutex = syscall.Handle(h)
	return true
}

// activateWindowByTitle: 把已运行实例的窗口还原并置前（它可能正缩在托盘里）
func activateWindowByTitle(title string) {
	p, err := syscall.UTF16PtrFromString(title)
	if err != nil {
		return
	}
	hwnd := win.FindWindow(nil, p)
	if hwnd == 0 {
		return
	}
	if win.IsIconic(hwnd) {
		win.ShowWindow(hwnd, win.SW_RESTORE)
	}
	win.ShowWindow(hwnd, win.SW_SHOW)
	win.SetForegroundWindow(hwnd)
}

// initTray: 创建托盘图标 + 右键菜单 + 接管关闭按钮
func (g *etfGUI) initTray() {
	dbg("initTray 开始")
	// Resource 1 is also used by Explorer and application shortcuts.
	if ic, err := walk.NewIconFromResourceId(1); err == nil {
		g.trayIcon = ic
		g.mw.SetIcon(ic)
	} else {
		g.logf("[界面] 加载应用图标失败: %v", err)
	}
	ni, err := walk.NewNotifyIcon(g.mw)
	if err != nil {
		dbg("NewNotifyIcon 失败: %v", err)
		g.logf("[托盘] 初始化失败，关闭窗口将直接退出: %v", err)
		return
	}
	dbg("NewNotifyIcon 成功")
	g.ni = ni

	if g.trayIcon != nil {
		if err := ni.SetIcon(g.trayIcon); err != nil {
			dbg("SetIcon 失败: %v", err)
		}
	}
	if err := ni.SetToolTip("etf 快传 · 正在运行"); err != nil {
		dbg("SetToolTip 失败: %v", err)
	}
	if err := ni.SetVisible(true); err != nil {
		dbg("SetVisible 失败: %v", err)
	}
	dbg("托盘图标已显示")

	// 左键单击图标 = 打开主界面（双击就是连点两次，同样生效）
	ni.MouseUp().Attach(func(x, y int, button walk.MouseButton) {
		if button == walk.LeftButton {
			g.showWindow()
		}
	})

	g.buildTrayMenu()
	dbg("托盘菜单就绪")

	g.mw.Closing().Attach(func(canceled *bool, reason walk.CloseReason) {
		dbg("Closing 触发 reason=%v exiting=%v exitOnClose=%v", reason, g.exiting, g.exitOnClose)
		if g.exiting {
			return
		}
		// 托盘图标没建起来就别拦关闭，否则窗口关了就没法再打开
		if !g.notes.Flush() {
			*canceled = true
			return
		}
		if g.ni == nil {
			g.exiting = true
			g.stopShare()
			return
		}
		// 用户点 X / Alt+F4：默认缩到托盘；设置里可改成直接退出
		if g.exitOnClose {
			g.exiting = true
			g.stopShare()
			return
		}
		*canceled = true
		g.hideToTray()
	})
}

// buildTrayMenu: 托盘右键菜单
func (g *etfGUI) buildTrayMenu() {
	menu := g.ni.ContextMenu()

	g.trayStatus = walk.NewAction()
	g.trayStatus.SetText("状态: 正在启动…")
	g.trayStatus.SetEnabled(false)
	menu.Actions().Add(g.trayStatus)
	menu.Actions().Add(walk.NewSeparatorAction())

	open := walk.NewAction()
	open.SetText("打开主界面")
	open.Triggered().Attach(func() { g.showWindow() })
	menu.Actions().Add(open)
	if g.notes.New != nil {
		add := walk.NewAction()
		add.SetText("新建便签")
		add.Triggered().Attach(g.notes.New)
		menu.Actions().Add(add)
	}

	logs := walk.NewAction()
	logs.SetText("打开日志文件夹")
	logs.Triggered().Attach(func() {
		dir := logDirName()
		os.MkdirAll(dir, 0o755)
		exec.Command("explorer", dir).Start()
	})
	menu.Actions().Add(logs)
	menu.Actions().Add(walk.NewSeparatorAction())

	quit := walk.NewAction()
	quit.SetText("关闭窗口时直接退出程序")
	quit.SetCheckable(true)
	quit.SetChecked(g.exitOnClose)
	quit.Triggered().Attach(func() {
		g.exitOnClose = quit.Checked()
		saveCfg(g.currentCfg())
		if g.exitCloseCB != nil {
			g.exitCloseCB.SetChecked(g.exitOnClose) // 与「设置」页的同名开关保持一致
		}
		if g.exitOnClose {
			g.logf("[托盘] 已设置：点关闭按钮直接退出（不再驻留托盘）")
		} else {
			g.logf("[托盘] 已设置：点关闭按钮最小化到托盘")
		}
	})
	menu.Actions().Add(quit)
	menu.Actions().Add(walk.NewSeparatorAction())

	exit := walk.NewAction()
	exit.SetText("退出 etf 快传")
	exit.Triggered().Attach(func() { g.exitApp() })
	menu.Actions().Add(exit)
}

// showWindow: 还原并激活主窗口（托盘点击 / 二次启动都走这里）
func (g *etfGUI) showWindow() {
	g.uiSync(func() {
		hwnd := g.mw.Handle()
		if win.IsIconic(hwnd) {
			win.ShowWindow(hwnd, win.SW_RESTORE)
		}
		g.mw.SetVisible(true)
		win.ShowWindow(hwnd, win.SW_SHOW)
		win.SetForegroundWindow(hwnd)
		_ = g.mw.Activate()
	})
}

// hideToTray: 隐藏窗口但进程继续跑（接收监听 / 共享服务不受影响）
func (g *etfGUI) hideToTray() {
	g.mw.SetVisible(false)
	if g.ni != nil && !g.trayHintShown {
		g.trayHintShown = true
		go func() {
			defer core.RecoverPanic("trayHint")
			time.Sleep(400 * time.Millisecond)
			g.notify("etf 快传仍在后台运行", "已缩到系统托盘：左键单击图标可重新打开，右键可退出。")
		}()
	}
	g.logf("[托盘] 已最小化到系统托盘（后台继续接收文件）")
}

// exitApp: 真正退出（存配置 → 停共享 → 收托盘图标 → 关窗口 → Run 返回）
func (g *etfGUI) exitApp() {
	if !g.notes.Flush() {
		return
	}
	g.exiting = true
	saveCfg(g.currentCfg()) // 退出前把界面上的配置（含连接码）落盘
	g.stopShare()
	g.uiSync(func() {
		if g.ni != nil {
			g.ni.SetVisible(false)
			g.ni.Dispose()
			g.ni = nil
		}
		g.trayStatus = nil
	})
	g.uiSync(func() { _ = g.mw.Close() })
}

// stopShare: 退出前停掉共享服务，避免端口残留
func (g *etfGUI) stopShare() {
	g.mu.Lock()
	srv := g.shareSrv
	g.shareSrv = nil
	g.mu.Unlock()
	if srv != nil {
		srv.Stop()
	}
}

// notify: 仅在窗口不可见时弹气泡，避免前台时打扰
func (g *etfGUI) notify(title, body string) {
	g.uiSync(func() {
		if g.ni == nil {
			return
		}
		if g.mw.Visible() && !win.IsIconic(g.mw.Handle()) {
			return
		}
		_ = g.ni.ShowInfo(truncateRunes(title, 60), truncateRunes(body, 240))
	})
}

func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n-1]) + "…"
}

// dbg: 排查托盘问题用。默认不写；设置环境变量 ETF_GUI_DEBUG=1 后
// 输出到 %TEMP%\etf-tray-debug.log（GUI 无控制台，只能落文件）。
func dbg(format string, a ...any) {
	if os.Getenv("ETF_GUI_DEBUG") == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(os.TempDir(), "etf-tray-debug.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, a...))
}
