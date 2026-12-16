//go:build windows

// 「截屏贴图」Tab 页：按钮、快捷键自定义、截图记录
package main

import (
	"fmt"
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
// 保存目录、落盘开关、快捷键都挪到了「设置」页，这里只留动作按钮和截图记录。
func (g *etfGUI) buildShotTab(cfg guiConfig) TabPage {
	g.shotModel = &shotModel{}
	g.shotModel.items = listShotFiles(g.sm.shotDir)

	return TabPage{
		Title: "截屏贴图",
		Content: Composite{
			Layout: VBox{Margins: Margins{Left: 8, Top: 10, Right: 8, Bottom: 8}, Spacing: 8},
			Children: []Widget{
				Composite{
					Layout: HBox{Margins: Margins{}, Spacing: 6},
					Children: []Widget{
						PushButton{Text: "截屏", OnClicked: func() { g.sm.trigger(hkShot) }},
						PushButton{Text: "截屏并复制", OnClicked: func() { g.sm.trigger(hkShotCopy) }},
						PushButton{Text: "贴图", OnClicked: func() { g.sm.trigger(hkPin) }},
						PushButton{Text: "显示/隐藏贴图", OnClicked: func() { g.sm.trigger(hkPinsHide) }},
					},
				},
				Label{Text: "截图默认只复制到剪贴板、不保存文件；需要留档请到「设置」页打开「截图后保存到本地文件」。"},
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

// applyShotDir: 把输入框里的目录落到运行态与配置（手动输入/浏览后都要调）
func (g *etfGUI) applyShotDir(d string) {
	g.sm.shotDir = d
	c := g.currentCfg()
	c.ShotDir = d
	saveCfg(c)
	g.sm.refreshList()
}

func (g *etfGUI) onBrowseShotDir() {
	d, ok := pickFolder(g.mw.Handle(), "选择截图保存目录", g.shotDir())
	if !ok || d == "" {
		return
	}
	g.shotDirLE.SetText(d)
	g.applyShotDir(d)
	g.logf("[设置] 截图保存目录已改为 %s", d)
}

func (g *etfGUI) onOpenShotDir() {
	d := g.shotDir()
	if d != g.sm.shotDir {
		g.applyShotDir(d) // 输入框里手改了目录，先落配置再打开
	}
	if err := openFolder(d); err != nil {
		g.logf("[设置] 打开截图目录失败: %v", err)
		walk.MsgBox(g.mw, "打开文件夹失败", err.Error(), walk.MsgBoxIconWarning)
		return
	}
	g.logf("[设置] 已打开截图目录 %s", d)
}

func (g *etfGUI) onResetShotDir() {
	d := shotDirDefault()
	g.shotDirLE.SetText(d)
	g.applyShotDir(d)
	g.logf("[设置] 截图保存目录已恢复默认 %s", d)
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
		g.sm.hotkeyOf(hkShot), g.sm.hotkeyOf(hkShotCopy), g.sm.hotkeyOf(hkPin), g.sm.hotkeyOf(hkPinsHide)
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
		g.sm.hotkeyOf(hkShot), g.sm.hotkeyOf(hkShotCopy), g.sm.hotkeyOf(hkPin), g.sm.hotkeyOf(hkPinsHide)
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
