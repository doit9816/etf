//go:build windows

// core/refresh_windows.go - 通知 Explorer 刷新网络盘
package core

import (
	"syscall"
	"time"
	"unsafe"
)

var (
	modShell32         = syscall.NewLazyDLL("shell32.dll")
	procSHChangeNotify = modShell32.NewProc("SHChangeNotify")
)

const (
	shcneDriveAdd     = 0x00000100 // 驱动器已添加
	shcneDriveRemoved = 0x00000080 // 驱动器已移除
	shcneAssocChanged = 0x08000000 // 文件关联/显示名变化
	shcnfPathW        = 0x0005     // dwItem1 为 UTF-16 路径
	shcnfIdList       = 0x0000
	shcnfFlush        = 0x1000
)

// notifyDriveAdded: net use 建好映射后 Explorer 不会立刻把盘显示在「此电脑」里，
// 用户会以为挂载失败。发一条 SHCNE_DRIVEADD 让资源管理器立即刷新。
//
// 实测只在 net use 返回后立刻发一次是不够的：WebDAV 重定向器（WebClient）
// 把盘注册进 shell 命名空间有延迟，通知到得太早会被 Explorer 丢掉，
// 表现就是「必须重启 explorer.exe 才看得到盘」。所以这里立即发一次，
// 之后在 400ms / 1.2s / 2.5s 再补发，覆盖重定向器的注册窗口。
// 失败不影响挂载结果，静默忽略。
func notifyDriveAdded(drive string) {
	sendDriveAdd(drive)
	notifyNetworkVolume(drive, true)
	for _, d := range []time.Duration{400 * time.Millisecond, 1200 * time.Millisecond, 2500 * time.Millisecond} {
		delay := d
		go func() {
			time.Sleep(delay)
			if ownsDrive(drive) {
				sendDriveAdd(drive)
			}
		}()
	}
}

func sendDriveAdd(drive string) {
	p, err := syscall.UTF16PtrFromString(drive + ":\\")
	if err != nil {
		return
	}
	if err := procSHChangeNotify.Find(); err != nil {
		return
	}
	procSHChangeNotify.Call(
		uintptr(shcneDriveAdd),
		uintptr(shcnfPathW),
		uintptr(unsafe.Pointer(p)),
		0,
	)
	// 顺带刷一次关联，MountPoints2 里写的显示名/图标才会生效
	procSHChangeNotify.Call(uintptr(shcneAssocChanged), uintptr(shcnfIdList|shcnfFlush), 0, 0)
}

// notifyDriveChanged: 仅刷新显示名/图标。挂载后写 MountPoints2 标签是在
// MountRemote 返回之后才做的，此时必须再通知一次，否则 Explorer 仍按
// DavWWWRoot + 通用网络盘图标显示。
func notifyDriveChanged(drive string) {
	if err := procSHChangeNotify.Find(); err != nil {
		return
	}
	p, err := syscall.UTF16PtrFromString(drive + ":\\")
	if err == nil {
		procSHChangeNotify.Call(uintptr(shcneDriveAdd), uintptr(shcnfPathW), uintptr(unsafe.Pointer(p)), 0)
	}
	procSHChangeNotify.Call(uintptr(shcneAssocChanged), uintptr(shcnfIdList|shcnfFlush), 0, 0)
}

// RefreshMountedDrive: 供 GUI 在写完 MountPoints2 显示名/图标后调用，
// 让 Explorer 立刻按新标签刷新，否则盘会一直显示成 DavWWWRoot。
func RefreshMountedDrive(drive string) {
	drive = stringsMapDrive(drive)
	notifyDriveChanged(drive)
	notifyNetworkVolume(drive, true)
}

// notifyDriveRemoved: 卸载后同样通知，避免「此电脑」里留一个点不开的僵尸盘。
func notifyDriveRemoved(drive string) {
	notifyNetworkVolume(drive, false)
	p, err := syscall.UTF16PtrFromString(drive + ":\\")
	if err != nil {
		return
	}
	if err := procSHChangeNotify.Find(); err != nil {
		return
	}
	procSHChangeNotify.Call(
		uintptr(shcneDriveRemoved),
		uintptr(shcnfPathW),
		uintptr(unsafe.Pointer(p)),
		0,
	)
}

// Explorer maintains a per-process drive list. Notify open folder windows of
// network volume changes as well as sending the shell namespace event.
func notifyNetworkVolume(drive string, added bool) {
	if len(drive) != 1 || drive[0] < 'A' || drive[0] > 'Z' {
		return
	}
	type volume struct {
		Size, DeviceType, Reserved, Mask uint32
		Flags                            uint16
	}
	v := volume{DeviceType: 2, Mask: 1 << (drive[0] - 'A'), Flags: 2}
	v.Size = uint32(unsafe.Sizeof(v))
	event := uintptr(0x8000)
	if !added {
		event = 0x8004
	}
	syscall.NewLazyDLL("user32.dll").NewProc("SendMessageTimeoutW").Call(0xffff, 0x219, event, uintptr(unsafe.Pointer(&v)), 2, 150, 0)
}
