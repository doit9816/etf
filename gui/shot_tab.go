//go:build windows

// 「截屏贴图」Tab 页：按钮、快捷键自定义、截图记录
package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"

	"github.com/lxn/walk"
	. "github.com/lxn/walk/declarative"
	"github.com/lxn/win"
)

// 全局热键捕获（低级键盘钩子）
var (
	kbdHook       uintptr
	kbdProcPtr    uintptr
	captureResult string
	captureCancel bool
	captureDlg    win.HWND
)

// captureHotkey: 弹模态对话框捕获下一次按键组合，返回 "Ctrl+F1" 形式；取消返回 ""
func (g *etfGUI) captureHotkey() (string, bool) {
	captureResult = ""
	captureCancel = false

	var dlg *walk.Dialog
	var lb *walk.Label
	d := Dialog{
		AssignTo: &dlg,
		Title:    "设置快捷键",
		MinSize:  Size{Width: 360, Height: 140},
		Layout:   VBox{Margins: Margins{Left: 14, Top: 14, Right: 14, Bottom: 14}},
		Children: []Widget{
			Label{AssignTo: &lb, Text: "请按下新的快捷键组合\n\n支持 Ctrl/Alt/Shift/Win + 字母数字，或单独 F1~F12\n按 Esc 取消"},
		},
	}
	if err := d.Create(g.mw); err != nil {
		return "", false
	}
	captureDlg = dlg.Handle()

	hInst := win.GetModuleHandle(nil)
	if kbdProcPtr == 0 {
		kbdProcPtr = newKbdHookProc()
	}
	kbdHook = hfSetWindowsHookExW(hfWH_KEYBOARD_LL, kbdProcPtr, uintptr(hInst), 0)

	dlg.Run()

	if kbdHook != 0 {
		hfUnhookWindowsHookEx(kbdHook)
		kbdHook = 0
	}
	dlg.Dispose()

	if captureCancel || captureResult == "" {
		return "", false
	}
	return captureResult, true
}

func newKbdHookProc() uintptr {
	return syscall.NewCallback(func(nCode, wp, lp uintptr) (ret uintptr) {
		defer func() {
			if r := recover(); r != nil {
				writeLog(fmt.Sprintf("[热键] 键盘钩子内部错误: %v", r))
				ret = hfCallNextHookEx(kbdHook, int32(nCode), wp, lp)
			}
		}()
		return kbdProcImpl(int32(nCode), wp, lp)
	})
}

func unsafePtr(p uintptr) unsafe.Pointer {
	return unsafe.Pointer(p)
}

func kbdProcImpl(nCode int32, wp, lp uintptr) uintptr {
	if nCode == hfHC_ACTION {
		kst := (*hfKBDLLHOOKSTRUCT)(unsafePtr(lp))
		if wp == win.WM_KEYDOWN || wp == win.WM_SYSKEYDOWN {
			vk := kst.VkCode
			if vk == win.VK_ESCAPE {
				captureCancel = true
				win.PostMessage(captureDlg, win.WM_CLOSE, 0, 0)
				return 1
			}
			name := vkName(vk)
			if name != "" {
				var modStrs []string
				if uint16(hfGetAsyncKeyState(win.VK_CONTROL))&0x8000 != 0 {
					modStrs = append(modStrs, "Ctrl")
				}
				if uint16(hfGetAsyncKeyState(win.VK_MENU))&0x8000 != 0 {
					modStrs = append(modStrs, "Alt")
				}
				if uint16(hfGetAsyncKeyState(win.VK_SHIFT))&0x8000 != 0 {
					modStrs = append(modStrs, "Shift")
				}
				if uint16(hfGetAsyncKeyState(win.VK_LWIN))&0x8000 != 0 || uint16(hfGetAsyncKeyState(win.VK_RWIN))&0x8000 != 0 {
					modStrs = append(modStrs, "Win")
				}
				isFKey := name[0] == 'F'
				if len(modStrs) == 0 && !isFKey {
					// 纯字母数字不允许（太容易误触），继续传给原窗口
					return hfCallNextHookEx(kbdHook, nCode, wp, lp)
				}
				captureResult = strings.Join(append(modStrs, name), "+")
				win.PostMessage(captureDlg, win.WM_CLOSE, 0, 0)
				return 1
			}
		}
	}
	return hfCallNextHookEx(kbdHook, nCode, wp, lp)
}

/* ---------------- Tab 页 ---------------- */

// buildShotTab: 构造「截屏贴图」页（mw.Create 前调用）
func (g *etfGUI) buildShotTab(cfg guiConfig) TabPage {
	g.hotLabels = map[int]*walk.Label{}
	g.hotPtrs = map[int]**walk.Label{}
	g.shotModel = &shotModel{}
	g.shotModel.items = listShotFiles(g.sm.shotDir)

	hotChildren := []Widget{}
	for _, id := range []int{hkShot, hkShotCopy, hkPin, hkPinsHide} {
		// 用「指向指针的指针」接住 walk 创建的 Label：Create 之后 *p 才有值，
		// 直接接局部变量会拿到 nil，改完快捷键刷新标签时必崩
		p := new(*walk.Label)
		g.hotPtrs[id] = p
		id := id
		hotChildren = append(hotChildren,
			Label{Text: hkNames[id] + ":"},
			Label{AssignTo: p, Text: g.sm.hotkeys[id]},
			PushButton{Text: "修改", OnClicked: func() { g.onEditHotkey(id) }},
			PushButton{Text: "恢复默认", OnClicked: func() { g.onResetHotkey(id) }},
		)
	}

	return TabPage{
		Title: "截屏贴图",
		Content: Composite{
			Layout: VBox{Margins: Margins{Left: 8, Top: 10, Right: 8, Bottom: 8}, Spacing: 8},
			Children: []Widget{
				Composite{
					Layout: Grid{Columns: 2, Spacing: 8, Margins: Margins{Left: 0, Right: 0}},
					Children: []Widget{
						Label{Text: "保存到:"},
						Composite{
							Layout: HBox{Margins: Margins{}, Spacing: 6},
							Children: []Widget{
								LineEdit{AssignTo: &g.shotDirLE, Text: cfg.ShotDir, CueBanner: shotDirDefault()},
								PushButton{Text: "浏览…", OnClicked: g.onBrowseShotDir},
							},
						},
					},
				},
				Composite{
					Layout: HBox{Margins: Margins{}, Spacing: 6},
					Children: []Widget{
						PushButton{Text: "截屏", OnClicked: func() { g.sm.trigger(hkShot) }},
						PushButton{Text: "截屏并复制", OnClicked: func() { g.sm.trigger(hkShotCopy) }},
						PushButton{Text: "贴图", OnClicked: func() { g.sm.trigger(hkPin) }},
						PushButton{Text: "显示/隐藏贴图", OnClicked: func() { g.sm.trigger(hkPinsHide) }},
						PushButton{Text: "打开文件夹", OnClicked: g.onOpenShotDir},
					},
				},
				GroupBox{
					Title:  "全局快捷键（在其他程序界面也能按）",
					Layout: VBox{Margins: Margins{Left: 10, Top: 8, Right: 10, Bottom: 8}, Spacing: 6},
					Children: []Widget{
						Composite{
							Layout:   Grid{Columns: 4, Spacing: 6, Margins: Margins{Left: 0, Right: 0}},
							Children: hotChildren,
						},
						CheckBox{AssignTo: &g.hotDisableCB, Text: "禁用所有快捷键", Checked: cfg.HotDisabled, OnClicked: g.onHotDisabledToggle},
					},
				},
				GroupBox{
					Title:  "截图记录（双击贴图）",
					Layout: VBox{Margins: Margins{Left: 10, Top: 8, Right: 10, Bottom: 8}, Spacing: 6},
					Children: []Widget{
						TableView{
							AssignTo: &g.shotTable,
							Columns:  []TableViewColumn{{Title: "时间"}, {Title: "尺寸"}, {Title: "大小"}, {Title: "文件名"}},
							Model:    g.shotModel,
							OnItemActivated: func() {
								i := g.shotTable.CurrentIndex()
								if i >= 0 && i < len(g.shotModel.items) {
									g.sm.triggerPin(g.shotModel.items[i].path)
								}
							},
						},
						Composite{
							Layout: HBox{Margins: Margins{}, Spacing: 6},
							Children: []Widget{
								PushButton{Text: "清空记录（删除截图文件）", OnClicked: g.onClearShots},
							},
						},
					},
				},
			},
		},
	}
}

/* ---------------- 交互回调 ---------------- */

// hotLabel: 取热键显示标签。walk 在 Create 之后才把控件写回 AssignTo 指针，
// 所以第一次取值时从 hotPtrs 回填，取不到就返回 nil（调用方判空）
func (g *etfGUI) hotLabel(id int) *walk.Label {
	if l := g.hotLabels[id]; l != nil {
		return l
	}
	if p := g.hotPtrs[id]; p != nil && *p != nil {
		g.hotLabels[id] = *p
		return *p
	}
	return nil
}

func (g *etfGUI) shotDir() string {
	if d := strings.TrimSpace(g.shotDirLE.Text()); d != "" {
		return d
	}
	return shotDirDefault()
}

func (g *etfGUI) onBrowseShotDir() {
	fd := walk.FileDialog{Title: "选择截图保存目录", InitialDirPath: g.shotDir()}
	accepted, err := fd.ShowBrowseFolder(g.mw)
	if err != nil || !accepted || fd.FilePath == "" {
		return
	}
	d := fd.FilePath
	g.shotDirLE.SetText(d)
	g.sm.shotDir = d
	c := g.currentCfg()
	c.ShotDir = d
	saveCfg(c)
	g.sm.refreshList()
}

func (g *etfGUI) onOpenShotDir() {
	os.MkdirAll(g.sm.shotDir, 0o755)
	exec.Command("explorer", g.sm.shotDir).Start()
}

func (g *etfGUI) onHotDisabledToggle() {
	g.sm.hotDisabled = g.hotDisableCB.Checked()
	c := g.currentCfg()
	c.HotDisabled = g.sm.hotDisabled
	saveCfg(c)
	g.sm.applyAllAsync()
	if !g.sm.hotDisabled {
		g.logf("[热键] 快捷键已启用")
	}
}

func (g *etfGUI) onEditHotkey(id int) {
	s, ok := g.captureHotkey()
	if !ok {
		return
	}
	if err := g.sm.setHotkey(id, s); err != nil {
		walk.MsgBox(g.mw, "快捷键设置失败", err.Error(), walk.MsgBoxIconWarning)
		return
	}
	if l := g.hotLabel(id); l != nil {
		l.SetText(s)
	}
	c := g.currentCfg()
	c.HotShot, c.HotShotCopy, c.HotPin, c.HotPinsHide =
		g.sm.hotkeys[hkShot], g.sm.hotkeys[hkShotCopy], g.sm.hotkeys[hkPin], g.sm.hotkeys[hkPinsHide]
	saveCfg(c)
	g.logf("[热键] %s 已设为 %s", hkNames[id], s)
}

func (g *etfGUI) onResetHotkey(id int) {
	def := hkDefaults[id]
	if err := g.sm.setHotkey(id, def); err != nil {
		walk.MsgBox(g.mw, "快捷键设置失败", err.Error(), walk.MsgBoxIconWarning)
		return
	}
	if l := g.hotLabel(id); l != nil {
		l.SetText(def)
	}
	c := g.currentCfg()
	c.HotShot, c.HotShotCopy, c.HotPin, c.HotPinsHide =
		g.sm.hotkeys[hkShot], g.sm.hotkeys[hkShotCopy], g.sm.hotkeys[hkPin], g.sm.hotkeys[hkPinsHide]
	saveCfg(c)
	g.logf("[热键] %s 已恢复默认 %s", hkNames[id], def)
}

func (g *etfGUI) onClearShots() {
	if walk.MsgBox(g.mw, "确认",
		fmt.Sprintf("确定删除「%s」下的全部截图文件吗？此操作不可恢复。", g.sm.shotDir),
		walk.MsgBoxYesNo|walk.MsgBoxIconQuestion) != walk.DlgCmdYes {
		return
	}
	g.sm.triggerClear()
}

func (g *etfGUI) onShotActivate() {
	i := g.shotTable.CurrentIndex()
	if i >= 0 && i < len(g.shotModel.items) {
		g.sm.triggerPin(g.shotModel.items[i].path)
	}
}
