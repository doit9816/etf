//go:build windows

// 目录选择 / 打开目录的底层封装。
// walk 自带的 FileDialog.ShowBrowseFolder 会把 InitialDirPath 设成 BROWSEINFO.PidlRoot，
// 导致对话框以「当前目录」为根，无法向上导航（只能看到当前文件夹）。
// 这里自己调 SHBrowseForFolder：根留空（桌面），改用 BFFM_INITIALIZED + BFFM_SETSELECTION
// 预选初始目录，既能往上/往下走，又能带「新建文件夹」和路径编辑框。
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"

	"github.com/lxn/win"
)

const (
	bifReturnOnlyFSDirs = 0x00000001
	bifEditBox          = 0x00000010
	bifNewDialogStyle   = 0x00000040

	bffmInitialized  = 1
	bffmSetSelection = win.WM_USER + 103
)

// browseInitPath: 回调里要用的初始目录，必须保持存活（全局数组，避免被 GC）
var browseInitPath [win.MAX_PATH]uint16

var (
	browseCBOnce sync.Once
	browseCBPtr  uintptr
)

func browseCallbackPtr() uintptr {
	browseCBOnce.Do(func() {
		browseCBPtr = syscall.NewCallback(func(hwnd win.HWND, msg uint32, lparam, wparam uintptr) uintptr {
			if msg == bffmInitialized && lparam != 0 {
				// wParam=FALSE：lParam 按路径字符串处理
				win.SendMessage(hwnd, bffmSetSelection, 0, lparam)
			}
			return 0
		})
	})
	return browseCBPtr
}

// pickFolder: 弹出系统「浏览文件夹」对话框，返回选中的目录；取消返回 "", false
func pickFolder(owner win.HWND, title, initial string) (string, bool) {
	// BIF_NEWDIALOGSTYLE 需要先初始化 OLE
	win.OleInitialize()
	defer win.OleUninitialize()

	browseInitPath = [win.MAX_PATH]uint16{}
	copy(browseInitPath[:], syscall.StringToUTF16(initial))

	var disp [win.MAX_PATH]uint16
	bi := win.BROWSEINFO{
		HwndOwner:      owner,
		PszDisplayName: &disp[0],
		LpszTitle:      syscall.StringToUTF16Ptr(title),
		UlFlags:        bifReturnOnlyFSDirs | bifNewDialogStyle | bifEditBox,
		Lpfn:           browseCallbackPtr(),
		LParam:         uintptr(unsafe.Pointer(&browseInitPath[0])),
	}

	pidl := win.SHBrowseForFolder(&bi)
	if pidl == 0 {
		return "", false
	}
	defer win.CoTaskMemFree(pidl)

	var p [win.MAX_PATH]uint16
	if !win.SHGetPathFromIDList(pidl, &p[0]) {
		return "", false
	}
	return syscall.UTF16ToString(p[:]), true
}

// openFolder: 用资源管理器打开目录（目录不存在先建），失败返回错误
func openFolder(dir string) error {
	if dir == "" {
		return os.ErrInvalid
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	sysRoot := os.Getenv("SystemRoot")
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	// 优先用绝对路径的 explorer.exe：进程 PATH 里没有 C:\Windows 时
	// exec.Command("explorer", ...) 会静默失败（原来「打开文件夹」没反应就是这个原因）
	if exe := filepath.Join(sysRoot, "explorer.exe"); fileExists(exe) {
		if err := exec.Command(exe, dir).Start(); err == nil {
			return nil
		}
	}
	if err := exec.Command("explorer.exe", dir).Start(); err == nil {
		return nil
	}
	return exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", dir).Start()
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
