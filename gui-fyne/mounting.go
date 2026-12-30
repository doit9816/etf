package main

import (
	"runtime"
	"strings"

	"fyne.io/fyne/v2"

	"etf/core"
)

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
	if runtime.GOOS == "darwin" {
		hosts := core.MountedMacHosts()
		g.ui(func() {
			prev := g.mountedList.Selected
			g.mountedList.Options = hosts
			g.mountedList.ClearSelected()
			if len(hosts) > 0 {
				selected := hosts[0]
				for _, h := range hosts {
					if h == prev {
						selected = h
						break
					}
				}
				g.mountedList.SetSelected(selected)
				g.unmountBtn.Show()
			} else {
				g.unmountBtn.Hide()
				g.updateCapacity()
			}
			g.mountedList.Refresh()
			g.mountBtn.Show()
		})
		return
	}
	drive := ""
	fyne.DoAndWait(func() { drive = g.mountDrive() })
	mounted := core.IsMounted(drive)
	g.ui(func() { g.setMountBtns(mounted) })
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
		fyne.DoAndWait(func() {
			drive = g.mountDrive()
			if runtime.GOOS == "darwin" {
				drive = g.mountedList.Selected
			}
		})
		if runtime.GOOS == "darwin" && drive == "" {
			g.setStatus("请选择已挂载的设备")
			return
		}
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
