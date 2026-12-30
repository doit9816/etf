//go:build windows

package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/lxn/walk"
	"golang.org/x/sys/windows/registry"

	"etf/core"
)

// mountDrive: 挂载盘符（默认 Z）
func (g *etfGUI) mountDrive() string {
	if d := strings.TrimSpace(g.mountDriveLE.Text()); d != "" {
		return d
	}
	return "Z"
}

func (g *etfGUI) updateDriveSelection() {
	if g.unmountBtn == nil || g.mountedList == nil {
		return
	}
	row := safeComboText(g.mountedList)
	g.unmountBtn.SetEnabled(len(row) > 1 && !strings.Contains(row, "仅查看"))
	label := g.driveCaps[row]
	if label == "" {
		label = "容量未知"
	}
	if row == "" {
		label = "暂无挂载"
	}
	g.mountCapacity.SetText(label)
}
func (g *etfGUI) syncMountBtns() {
	g.uiSync(func() {
		g.driveGen++
		gen := g.driveGen
		go func() {
			defer core.RecoverPanic("syncMountBtns")
			rows, free := core.DesktopDrives()
			g.uiSync(func() {
				if gen != g.driveGen {
					return
				}
				prev := safeComboText(g.mountedList)
				g.mountedList.SetModel(rows)
				idx := -1
				for i, row := range rows {
					if idx < 0 || row == prev {
						idx = i
					}
				}
				g.mountedList.SetCurrentIndex(idx)
				g.mountDriveLE.SetText(free)
				g.mountBtn.SetEnabled(free != "")
				g.updateDriveSelection()
			})
			for _, row := range rows {
				core.RefreshMountedDrive(row[:1])
			}
		}()
	})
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

// onMount: 把选中的远端设备共享挂载为本机磁盘（IP 由设备自动解析）
func (g *etfGUI) onMount() {
	name, secret, ok := g.validateSoft()
	if !ok {
		return
	}
	g.mu.Lock()
	vip := g.localVIP
	hasPeers := len(g.peers) > 0
	if g.busy || g.connectCancel != nil {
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
				g.connectionError(err)
				return
			}
		}
		if !hasPeers {
			g.refreshPeers() // 顺带把两个下拉都填好并自动选中第一台
		}
		var sel, port, drive string
		g.waitUI(func() { sel, port, drive = safeComboText(g.mountCB), g.sharePort(), g.mountDrive() })
		drive = strings.ToUpper(strings.TrimSpace(drive))
		if len(drive) != 1 || drive[0] < 'D' || drive[0] > 'Z' {
			g.setStatus("请选择 D 到 Z 之间的空闲盘符")
			return
		}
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
			g.uiSync(func() {
				if g.driveCaps == nil {
					g.driveCaps = map[string]string{}
				}
				g.driveCaps[strings.ToUpper(drive)+":  "+addr] = label
			})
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
		g.syncMountBtns()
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
	k.SetStringValue("_LabelFromReg", "etf 快传 "+ip+"："+port)
	if exe, err := os.Executable(); err == nil {
		k.SetStringValue("_IconFromReg", exe+",0")
	}
	logf("[挂载] 盘符显示名已设为「etf 快传 %s：%s」", ip, port)
}

// onUnmount: 卸载挂载的磁盘
func (g *etfGUI) onUnmount() {
	row := safeComboText(g.mountedList)
	if len(row) < 2 || strings.Contains(row, "仅查看") {
		return
	}
	g.mu.Lock()
	if g.busy || g.connectCancel != nil {
		g.mu.Unlock()
		g.setStatus("当前任务尚未完成，请稍后再卸载")
		return
	}
	g.busy = true
	g.mu.Unlock()
	drive := row[:1]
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
		g.uiSync(func() { delete(g.driveCaps, row) })
		g.syncMountBtns()
	}()
}
