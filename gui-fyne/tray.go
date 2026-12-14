// 系统托盘（macOS 菜单栏 / Linux 托盘 / Windows 通知区）。
// 逻辑与 Windows walk 版一致：点关闭按钮缩到托盘，进程继续后台接收文件与共享，
// 点托盘图标或菜单「打开主界面」还原窗口，菜单里可退出。
package main

import (
	"os"
	"os/exec"
	"runtime"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/driver/desktop"
	"fyne.io/fyne/v2/theme"
)

// trayLabel: 各平台对托盘位置的称呼（用于文案）
var trayLabel = func() string {
	if runtime.GOOS == "darwin" {
		return "菜单栏"
	}
	return "系统托盘"
}()

// initTray: 建托盘图标 + 菜单，并在 macOS 接管关闭按钮
func (g *fyneGUI) initTray(a fyne.App) {
	desk, ok := a.(desktop.App)
	if !ok {
		return
	}
	g.app = a
	g.desk = desk

	var res fyne.Resource
	if runtime.GOOS == "darwin" {
		// macOS 菜单栏：模板图由系统按浅色/深色自动反色
		if b := trayIconTemplatePNG(); len(b) > 0 {
			res = theme.NewThemedResource(fyne.NewStaticResource("etf-tray.png", b))
		}
	} else if b := trayIconColorPNG(); len(b) > 0 {
		res = fyne.NewStaticResource("etf-tray.png", b)
	}
	if res != nil {
		desk.SetSystemTrayIcon(res)
	}
	desk.SetSystemTrayMenu(g.buildTrayMenu())
	g.trayReady = true

	// 只在 macOS 拦关闭：菜单栏图标一定在，窗口关了不会失联；
	// Linux 托盘依赖 appindicator，不一定存在，保持默认关闭=退出更安全。
	if runtime.GOOS == "darwin" {
		g.w.SetCloseIntercept(func() {
			if g.exitOnClose {
				g.exitApp()
				return
			}
			g.hideToTray()
		})
	}
}

// buildTrayMenu: 托盘菜单（每次改勾选状态后重建一份，Fyne 靠重新 Set 菜单刷新）
func (g *fyneGUI) buildTrayMenu() *fyne.Menu {
	openIt := fyne.NewMenuItem("打开主界面", func() { g.showWindow() })
	refreshIt := fyne.NewMenuItem("连接网络并刷新设备", func() { g.onRefresh() })

	quitDirectIt := fyne.NewMenuItem("关闭窗口时直接退出程序", nil)
	quitDirectIt.Checked = g.exitOnClose
	quitDirectIt.Action = func() {
		g.exitOnClose = !g.exitOnClose
		saveCfg(g.currentCfg())
		if g.exitCloseCB != nil {
			g.exitCloseCB.SetChecked(g.exitOnClose) // 与「设置」页的同名开关保持一致
		}
		if g.exitOnClose {
			g.logf("[托盘] 已设置：点关闭按钮直接退出（不再驻留%s）", trayLabel)
		} else {
			g.logf("[托盘] 已设置：点关闭按钮缩到%s", trayLabel)
		}
		if g.desk != nil {
			g.desk.SetSystemTrayMenu(g.buildTrayMenu())
		}
	}

	exitIt := fyne.NewMenuItem("退出 etf 快传", func() { g.exitApp() })
	exitIt.IsQuit = true // 告诉 Fyne 这就是退出项，避免再追加一个英文 Quit

	logsIt := fyne.NewMenuItem("打开日志文件夹", func() {
		dir := logDirName()
		os.MkdirAll(dir, 0o755)
		var cmd *exec.Cmd
		if runtime.GOOS == "darwin" {
			cmd = exec.Command("open", dir)
		} else {
			cmd = exec.Command("xdg-open", dir)
		}
		_ = cmd.Start()
	})

	return fyne.NewMenu("etf 快传",
		openIt,
		refreshIt,
		logsIt,
		fyne.NewMenuItemSeparator(),
		quitDirectIt,
		fyne.NewMenuItemSeparator(),
		exitIt,
	)
}

// showWindow: 还原主窗口（托盘菜单 / 关闭后再打开都走这里）
func (g *fyneGUI) showWindow() {
	g.ui(func() {
		g.w.Show()
		g.w.RequestFocus()
	})
	g.setHidden(false)
}

// hideToTray: 隐藏窗口，进程继续跑（接收监听 / 共享服务不受影响）
func (g *fyneGUI) hideToTray() {
	g.ui(func() { g.w.Hide() })
	g.setHidden(true)

	g.mu.Lock()
	first := !g.trayHintShown
	g.trayHintShown = true
	g.mu.Unlock()
	if first && g.app != nil {
		g.app.SendNotification(fyne.NewNotification(
			"etf 快传仍在后台运行",
			"已缩到"+trayLabel+"：点"+trayLabel+"图标可重新打开，菜单里可退出。",
		))
	}
	g.logf("[托盘] 已缩到%s（后台继续接收文件）", trayLabel)
}

// exitApp: 停共享 → 退出进程
//
// 这里不用 fyne.App.Quit()：macOS 上从托盘菜单触发 Quit 会卡在托盘 teardown
// （NSMenu 跟踪循环里等主线程），实测窗口和菜单栏图标都消失了、进程却一直挂着。
// 直接 OS 级退出最干脆：进程一死，in-process 的组网实例、共享服务、托盘图标全都随之释放。
func (g *fyneGUI) exitApp() {
	saveCfg(g.currentCfg()) // 退出前把界面上的配置（含连接码）落盘
	g.stopShare()
	// 留一点时间让日志/配置落盘，再退出
	time.AfterFunc(150*time.Millisecond, func() { os.Exit(0) })
}

// stopShare: 退出前停掉共享服务，避免端口残留
func (g *fyneGUI) stopShare() {
	g.mu.Lock()
	srv := g.shareSrv
	g.shareSrv = nil
	g.mu.Unlock()
	if srv != nil {
		srv.Stop()
	}
}

func (g *fyneGUI) setHidden(v bool) {
	g.mu.Lock()
	g.hidden = v
	g.mu.Unlock()
}

func (g *fyneGUI) isHidden() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.hidden
}

// notifyIfHidden: 缩在托盘时弹系统通知（收到文件等）
func (g *fyneGUI) notifyIfHidden(title, body string) {
	if g.app == nil || !g.isHidden() {
		return
	}
	g.app.SendNotification(fyne.NewNotification(title, body))
}
