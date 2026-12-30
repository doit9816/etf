package main

// 检查更新：启动后台静默检测 + 主菜单「帮助 → 检查更新」手动升级。
// 版本号由构建时 -ldflags "-X core.AppVersion=x.y.z" 注入。

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"

	"etf/core"
)

// checkUpdateSilent: 启动后后台检查一次（开发版 0.0.0 不提示，避免打扰）
func (g *fyneGUI) checkUpdateSilent() {
	if core.AppVersion == "0.0.0" {
		return
	}
	info, hasNew, err := core.CheckUpdate(g.logf)
	if err != nil {
		g.logf("[更新] 检查失败: %v", err)
		return
	}
	if hasNew {
		g.setStatus("发现新版本 " + info.Tag + "，主菜单「帮助 → 检查更新」可一键升级")
	}
}

// onCheckUpdate: 手动检查更新并引导升级
func (g *fyneGUI) onCheckUpdate() {
	g.setStatus("正在检查更新…")
	go func() {
		info, hasNew, err := core.CheckUpdate(g.logf)
		if err != nil {
			g.logf("[更新] 检查失败: %v", err)
			g.setStatus("检查更新失败: " + err.Error())
			g.ui(func() { dialog.ShowError(fmt.Errorf("检查更新失败: %v", err), g.w) })
			return
		}
		if !hasNew {
			g.setStatus("已是最新版本 v" + core.AppVersion)
			g.ui(func() {
				dialog.ShowInformation("检查更新", "已是最新版本 v"+core.AppVersion, g.w)
			})
			return
		}
		if info.Asset == "" {
			// 无自动升级安装包，引导网页下载
			g.setStatus("发现新版本 " + info.Tag + "，请到 Release 页手动下载")
			g.ui(func() {
				dialog.ShowConfirm("发现新版本 "+info.Tag,
					"发现新版本 "+info.Tag+"（当前 v"+core.AppVersion+"）。\n"+
						"暂时无法自动下载，是否打开 Release 页面手动下载？",
					func(ok bool) {
						if ok {
							cmd := "xdg-open"
							if runtime.GOOS == "darwin" {
								cmd = "open"
							}
							exec.Command(cmd, info.URL).Start()
						}
					}, g.w)
			})
			return
		}
		g.ui(func() {
			dialog.ShowConfirm("发现新版本 "+info.Tag,
				fmt.Sprintf("发现新版本 %s（当前 v%s），安装包 %.1f MB。\n\n是否立即下载并升级？升级过程中程序会自动退出。",
					info.Tag, core.AppVersion, float64(info.Size)/1024/1024),
				func(ok bool) {
					if !ok {
						return
					}
					g.setStatus("正在下载更新，请稍候…")
					go func() {
						path, err := core.DownloadInstaller(info, g.logf)
						if err != nil {
							g.logf("[更新] 下载失败: %v", err)
							g.setStatus("下载失败: " + err.Error())
							g.ui(func() { dialog.ShowError(fmt.Errorf("下载失败: %v", err), g.w) })
							return
						}
						var saved bool
						fyne.DoAndWait(func() { saved = g.notes.Flush() })
						if !saved {
							g.setStatus("有便签未保存，已暂停升级")
							return
						}
						if err := core.ApplyUpdate(path, g.logf); err != nil {
							g.logf("[更新] 升级失败: %v", err)
							g.ui(func() { dialog.ShowError(fmt.Errorf("启动安装失败: %v", err), g.w) })
							return
						}
						if runtime.GOOS == "windows" {
							// 安装器 2 秒后启动，现在退出自身释放 exe
							os.Exit(0)
						}
						g.setStatus("升级进行中：按系统提示完成安装，然后重新启动程序")
					}()
				}, g.w)
		})
	}()
}

// onAbout: 展示版本与项目信息（与 Windows 版菜单项对齐）
func (g *fyneGUI) onAbout() {
	ver := core.AppVersion
	if ver == "" || ver == "0.0.0" {
		ver = "开发版"
	}
	platform := runtime.GOOS
	if platform == "darwin" {
		platform = "macOS"
	}
	g.ui(func() {
		dialog.ShowInformation("关于 etf 快传",
			fmt.Sprintf("etf 快传 v%s\n运行平台: %s\n\n跨网络文件互传 · 屏幕截图贴图 · 磁盘共享\n\n项目源码: https://github.com/doit9816/etf", ver, platform),
			g.w)
	})
}

// setupUpdateMenu: 挂主菜单「帮助 → 检查更新 / 关于」并启动静默检测
func setupUpdateMenu(w fyne.Window, g *fyneGUI) {
	w.SetMainMenu(fyne.NewMainMenu(
		fyne.NewMenu("帮助",
			fyne.NewMenuItem("检查更新", g.onCheckUpdate),
			fyne.NewMenuItem("关于 etf 快传", g.onAbout),
		),
	))
	go g.checkUpdateSilent()
}
