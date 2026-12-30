package main

// 检查更新：启动后台静默检测 + 菜单「检查更新」手动升级。
// 版本号由构建时 -ldflags "-X core.AppVersion=x.y.z" 注入。

import (
	"fmt"
	"os"

	"github.com/lxn/walk"

	"etf/core"
)

// checkUpdateSilent: 启动后后台检查一次（开发版 0.0.0 不提示，避免打扰）
func (g *etfGUI) checkUpdateSilent() {
	defer core.RecoverPanic("checkUpdateSilent")
	if core.AppVersion == "0.0.0" {
		return
	}
	info, hasNew, err := core.CheckUpdate(g.logf)
	if err != nil {
		g.logf("[更新] 检查失败: %v", err)
		return
	}
	if hasNew {
		g.setStatus("发现新版本 " + info.Tag + "，侧栏「检查更新」可一键升级")
	}
}

// msgBox: 线程安全弹窗（walk.MsgBox 必须在 UI 线程调用）
// 注意：walk 的 Synchronize 是「投递后返回」的异步调用，不会等待闭包执行完。
// 若像原来那样用外部变量 ret 接收返回值，函数会立刻返回 0（弹窗还没弹出），
// 导致「点『是』也被当成取消」。这里用 channel 阻塞等待 UI 线程真正执行完。
func (g *etfGUI) msgBox(title, text string, style walk.MsgBoxStyle) int {
	retCh := make(chan int, 1)
	g.uiSync(func() {
		retCh <- walk.MsgBox(g.mw, title, text, style)
	})
	return <-retCh
}

// onCheckUpdate: 手动检查更新并引导升级
func (g *etfGUI) onCheckUpdate() {
	g.setStatus("正在检查更新…")
	go func() {
		defer core.RecoverPanic("onCheckUpdate")
		info, hasNew, err := core.CheckUpdate(g.logf)
		if err != nil {
			g.logf("[更新] 检查失败: %v", err)
			g.setStatus("检查更新失败: " + err.Error())
			g.msgBox("检查更新", "检查更新失败: "+err.Error(), walk.MsgBoxIconWarning)
			return
		}
		if !hasNew {
			g.setStatus("已是最新版本 v" + core.AppVersion)
			g.msgBox("检查更新", "已是最新版本 v"+core.AppVersion, walk.MsgBoxIconInformation)
			return
		}
		if info.Asset == "" {
			g.setStatus("发现新版本 " + info.Tag)
			if g.msgBox("检查更新", "发现新版本 "+info.Tag+"，暂时无法自动下载。是否打开 GitHub 发布页手动下载？", walk.MsgBoxYesNo|walk.MsgBoxIconQuestion) == walk.DlgCmdYes {
				openURL(info.URL)
			}
			return
		}
		g.logf("[更新] 已确认有新版，等待用户选择（资源: %s, 大小: %d）", info.Asset, info.Size)
		ret := g.msgBox("发现新版本 "+info.Tag,
			fmt.Sprintf("发现新版本 %s（当前 v%s），安装包 %.1f MB。\n\n是否立即下载并升级？\n升级过程中程序会自动退出。",
				info.Tag, core.AppVersion, float64(info.Size)/1024/1024),
			walk.MsgBoxIconQuestion|walk.MsgBoxYesNo)
		g.logf("[更新] 用户选择 ret=%d（是=%d）", ret, walk.DlgCmdYes)
		if ret != walk.DlgCmdYes {
			g.setStatus("已取消升级")
			return
		}
		g.setStatus("正在下载更新，请稍候…")
		g.logf("[更新] 开始下载安装包…")
		path, err := core.DownloadInstaller(info, g.logf)
		if err != nil {
			g.logf("[更新] 下载失败: %v", err)
			g.setStatus("下载失败: " + err.Error())
			g.msgBox("检查更新", "下载失败: "+err.Error(), walk.MsgBoxIconWarning)
			return
		}
		saved := make(chan bool, 1)
		g.uiSync(func() { saved <- g.notes.Flush() })
		if !<-saved {
			g.setStatus("有便签未保存，已暂停升级")
			return
		}
		if err := core.ApplyUpdate(path, g.logf); err != nil {
			g.setStatus("升级失败: " + err.Error())
			g.msgBox("检查更新", "启动安装失败: "+err.Error(), walk.MsgBoxIconWarning)
			return
		}
		// 安装器 2 秒后启动，现在退出自身释放 exe
		g.logf("[更新] 程序即将退出以完成升级")
		g.uiSync(func() { g.mw.Close() })
		os.Exit(0)
	}()
}

// setupUpdate: 启动静默检测（手动入口在侧栏）
func setupUpdate(g *etfGUI) {
	go g.checkUpdateSilent()
}
