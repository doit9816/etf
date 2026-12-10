//go:build !windows

// shot.go - 「截屏贴图」功能（Fyne 版，macOS / Linux 共用外壳，平台相关部分见 shot_mac.go）
package main

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
)

// 热键 id
const (
	hkShot = iota
	hkShotCopy
	hkPin
	hkPinsHide
)

var hkNames = map[int]string{
	hkShot:     "截屏",
	hkShotCopy: "截屏并复制",
	hkPin:      "贴图",
	hkPinsHide: "显示/隐藏贴图",
}

// macOS 上 F3/F4 被系统占用（调度中心/启动台），⌘⇧3/4/5 是系统截图，
// 所以默认用 Alt+Shift 组合，避开冲突。
var hkDefaults = map[int]string{
	hkShot:     "Alt+Shift+A",
	hkShotCopy: "Alt+Shift+C",
	hkPin:      "Alt+Shift+P",
	hkPinsHide: "Alt+Shift+H",
}

type shotMgr struct {
	g       *fyneGUI
	dir     string
	hotkeys map[int]string

	mu       sync.Mutex
	busy     bool
	hidden   bool
	disabled bool
}

func newShotMgr(g *fyneGUI, cfg guiConfig) *shotMgr {
	s := &shotMgr{g: g, hotkeys: map[int]string{}, disabled: cfg.HotDisabled}
	s.dir = strings.TrimSpace(cfg.ShotDir)
	if s.dir == "" {
		s.dir = shotDirDefault()
	}
	for id, def := range hkDefaults {
		v := ""
		switch id {
		case hkShot:
			v = cfg.HotShot
		case hkShotCopy:
			v = cfg.HotShotCopy
		case hkPin:
			v = cfg.HotPin
		case hkPinsHide:
			v = cfg.HotPinsHide
		}
		if strings.TrimSpace(v) == "" {
			v = def
		}
		s.hotkeys[id] = v
	}
	os.MkdirAll(s.dir, 0o755)
	return s
}

func shotDirDefault() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "etf-shots"
	}
	return filepath.Join(home, "Pictures", "etf-shots")
}

// shotDir: 当前保存目录（输入框优先）
func (s *shotMgr) shotDir() string {
	if s.g.shotDirLE != nil {
		if d := strings.TrimSpace(s.g.shotDirLE.Text); d != "" {
			return d
		}
	}
	return s.dir
}

/* ---------------- Tab 页 ---------------- */

func (g *fyneGUI) buildShotTab(cfg guiConfig) fyne.CanvasObject {
	g.hotLBs = map[int]*widget.Label{}

	// 保存目录
	g.shotDirLE = widget.NewEntry()
	g.shotDirLE.SetText(cfg.ShotDir)
	g.shotDirLE.SetPlaceHolder(g.sm.dir)
	dirRow := container.NewBorder(nil, nil, widget.NewLabel("保存到:"),
		widget.NewButton("浏览…", g.onBrowseShotDir), g.shotDirLE)

	// 按钮行
	btns := container.NewGridWithColumns(3,
		widget.NewButton("截屏", func() { g.sm.captureMode(modeAnnotate) }),
		widget.NewButton("截屏并复制", func() { g.sm.captureMode(modeCopy) }),
		widget.NewButton("贴图", func() { g.sm.pinFromClipboardOrLatest() }),
		widget.NewButton("显示/隐藏贴图", func() { g.sm.togglePins() }),
		widget.NewButton("关闭全部贴图", func() { g.sm.closeAllPins() }),
		widget.NewButton("打开文件夹", g.onOpenShotDir),
	)

	// 全局快捷键
	hotRows := container.NewVBox()
	for _, id := range []int{hkShot, hkShotCopy, hkPin, hkPinsHide} {
		lbl := widget.NewLabel(g.sm.hotkeys[id])
		g.hotLBs[id] = lbl
		id := id
		hotRows.Add(container.NewBorder(nil, nil,
			container.NewHBox(widget.NewLabel(hkNames[id]+":"), minWidth(lbl, 110)),
			container.NewHBox(
				widget.NewButton("修改", func() { g.onEditHotkey(id) }),
				widget.NewButton("恢复默认", func() { g.onResetHotkey(id) }),
			),
		))
	}
	g.hotDisable = widget.NewCheck("禁用所有快捷键", func(on bool) { g.onHotDisableToggle(on) })
	g.hotDisable.SetChecked(cfg.HotDisabled)
	hotBox := widget.NewCard("全局快捷键（在其他程序里也能按）", "修改后立即生效，存进配置", container.NewVBox(hotRows, g.hotDisable))

	// 截图记录
	g.shotList = widget.NewList(
		func() int { return len(g.shotItems) },
		func() fyne.CanvasObject { return widget.NewLabel("") },
		func(i widget.ListItemID, o fyne.CanvasObject) {
			if i < len(g.shotItems) {
				o.(*widget.Label).SetText(filepath.Base(g.shotItems[i]))
			}
		},
	)
	g.shotList.OnSelected = func(i widget.ListItemID) {
		if i >= 0 && i < len(g.shotItems) {
			g.sm.pinFile(g.shotItems[i])
		}
		g.shotList.UnselectAll()
	}
	g.reloadShotList()
	listBox := widget.NewCard("截图记录（点一项即贴到屏幕）", "最近的在前", g.shotList)

	clearBtn := widget.NewButton("清空记录（删除截图文件）", g.onClearShots)

	return container.NewBorder(
		container.NewVBox(dirRow, btns, hotBox),
		container.NewVBox(clearBtn),
		nil, nil, listBox,
	)
}

func minWidth(o fyne.CanvasObject, w float32) fyne.CanvasObject {
	return container.NewGridWrap(fyne.NewSize(w, o.MinSize().Height), o)
}

func (g *fyneGUI) onBrowseShotDir() {
	d := dialog.NewFolderOpen(func(u fyne.ListableURI, err error) {
		if err != nil || u == nil {
			return
		}
		g.shotDirLE.SetText(u.Path())
		g.sm.dir = u.Path()
		os.MkdirAll(u.Path(), 0o755)
		c := g.currentCfg()
		c.ShotDir = u.Path()
		saveCfg(c)
		g.reloadShotList()
		g.logf("[截图] 保存目录: %s", u.Path())
	}, g.w)
	d.Resize(fyne.NewSize(700, 500))
	d.Show()
}

func (g *fyneGUI) onOpenShotDir() {
	dir := g.sm.shotDir()
	os.MkdirAll(dir, 0o755)
	exec.Command("open", dir).Start()
}

func (g *fyneGUI) onClearShots() {
	dialog.ShowConfirm("确认", fmt.Sprintf("删除「%s」下的全部截图文件？此操作不可恢复。", g.sm.shotDir()), func(ok bool) {
		if !ok {
			return
		}
		ents, _ := os.ReadDir(g.sm.shotDir())
		n := 0
		for _, e := range ents {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".png") {
				if os.Remove(filepath.Join(g.sm.shotDir(), e.Name())) == nil {
					n++
				}
			}
		}
		g.reloadShotList()
		g.logf("[截图] 已删除 %d 个截图文件", n)
	}, g.w)
}

// reloadShotList: 刷新截图记录（按修改时间倒序）
func (g *fyneGUI) reloadShotList() {
	dir := g.sm.shotDir()
	ents, _ := os.ReadDir(dir)
	type item struct {
		path string
		mod  time.Time
	}
	var files []item
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".png") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, item{filepath.Join(dir, e.Name()), info.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.path)
	}
	g.shotItems = out
	if g.shotList != nil {
		g.shotList.Refresh()
	}
}

/* ---------------- 截屏动作 ---------------- */

type shotMode int

const (
	modeAnnotate shotMode = iota // 截屏 → 标注 → 保存
	modeCopy                     // 截屏 → 标注 → 保存并复制
	modePin                      // 截屏 → 标注 → 贴图
)

func (s *shotMgr) trigger(id int) {
	switch id {
	case hkShot:
		s.captureMode(modeAnnotate)
	case hkShotCopy:
		s.captureMode(modeCopy)
	case hkPin:
		s.pinFromClipboardOrLatest()
	case hkPinsHide:
		s.togglePins()
	}
}

// safeTrigger: 热键触发的统一入口，拦截 panic——否则任何一个
// 截图/贴图环节出错都会让整个进程退出（等同 Windows 的"点截屏退出"）
func (s *shotMgr) safeTrigger(id int) {
	defer func() {
		if r := recover(); r != nil {
			s.g.logf("[热键] %s 处理异常已拦截: %v", hkNames[id], r)
			s.mu.Lock()
			s.busy = false
			s.mu.Unlock()
		}
	}()
	s.trigger(id)
}

// captureMode: 选区截屏 → 标注编辑器 → 按 mode 落盘/复制/贴图
func (s *shotMgr) captureMode(mode shotMode) {
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		return
	}
	s.busy = true
	s.mu.Unlock()
	if !s.ensureScreenPermission() {
		// 无屏幕录制权限时直接返回，必须复位 busy——否则用户去系统设置
		// 授权后回来再点截图，会被 busy 挡住，表现为"点击截图没反应"。
		s.mu.Lock()
		s.busy = false
		s.mu.Unlock()
		return
	}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				s.g.logf("[截图] 内部错误已拦截: %v", r)
			}
			s.mu.Lock()
			s.busy = false
			s.mu.Unlock()
		}()

		tmp, err := platformCaptureInteractive()
		if err != nil {
			s.g.setStatus("截屏失败: " + err.Error())
			s.g.logf("[截图] 截屏失败: %v", err)
			return
		}
		if tmp == "" { // 用户按 Esc 取消
			s.g.setStatus("已取消截屏")
			return
		}
		defer os.Remove(tmp)

		img, err := loadPNG(tmp)
		if err != nil {
			s.g.setStatus("读取截图失败: " + err.Error())
			return
		}

		// 标注编辑器（阻塞到用户点保存/取消）
		marked, ok, copyNow := s.g.runShotEditor(img, mode)
		if !ok || marked == nil {
			return
		}
		if copyNow && mode == modeAnnotate {
			mode = modeCopy // 点了「保存并复制」
		}
		s.finish(marked, mode)
	}()
}

// finish: 保存并按 mode 复制 / 贴图
func (s *shotMgr) finish(img image.Image, mode shotMode) {
	path, err := s.save(img)
	if err != nil {
		s.g.setStatus("保存失败: " + err.Error())
		return
	}
	s.g.logf("[截图] 已保存 %s", path)
	if mode == modeCopy || mode == modePin {
		if err := platformCopyImage(path); err != nil {
			s.g.logf("[截图] 复制到剪贴板失败: %v", err)
		} else {
			s.g.logf("[截图] 已复制到剪贴板")
		}
	}
	s.g.reloadShotList()
	if mode == modePin {
		s.pinFile(path)
	}
	s.g.setStatus("截图完成: " + filepath.Base(path))
}

func (s *shotMgr) save(img image.Image) (string, error) {
	dir := s.shotDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := "shot-" + time.Now().Format("20060102-150405") + ".png"
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		// 保存目录不可写（典型原因：曾用 sudo 运行导致目录变 root 属主）。
		// 退回备用目录，保证截图不丢。
		alt := filepath.Join(fallbackLogDir(err), "shots")
		os.MkdirAll(alt, 0o755)
		path = filepath.Join(alt, name)
		if f, err = os.Create(path); err != nil {
			return "", err
		}
		s.g.logf("[截图] 目录不可写，已改存 %s", alt)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		return "", err
	}
	return path, nil
}

func loadPNG(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, err
	}
	return img, nil
}

// ensureScreenPermission: macOS 需要「屏幕录制」权限，否则只能截到壁纸
func (s *shotMgr) ensureScreenPermission() bool {
	if platformHasScreenPermission() {
		return true
	}
	platformRequestScreenPermission()
	// 系统授权框是异步的：用户点「允许」后 TCC 记录要过一小会儿才对本进程生效。
	// 这里轮询等一下，授权成功就直接继续截屏，不再弹下面的说明框（避免
	// 「明明已经点了允许，却还提示需要授权」的二次打扰）。
	for i := 0; i < 12; i++ {
		time.Sleep(250 * time.Millisecond)
		if platformHasScreenPermission() {
			s.g.logf("[截屏] 已获得屏幕录制权限")
			return true
		}
	}
	dialog.ShowConfirm("需要「屏幕录制」权限",
		"macOS 不允许程序自动开启此权限，必须由您手动允许一次（所有软件都一样）：\n\n"+
			"1. 若刚弹出系统授权框，点「允许」即可；\n"+
			"2. 若没弹框，点击下方「打开设置」，在「屏幕录制」里找到「etf 快传」并打开开关；\n"+
			"3. 若列表里没有「etf 快传」，点「+」，从「应用程序」里选择「etf 快传.app」添加。\n\n"+
			"授权后回到本程序重新截屏即可，一般无需重启。现在打开设置面板？",
		func(ok bool) {
			if ok {
				exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture").Start()
			}
		}, s.g.w)
	return false
}

// selfTest: 自测（ETF_SHOT_SELFTEST=1 时启动后自动跑一遍
// 整屏截屏 → 标注窗口 → 自动保存），用于无人工点击时验证链路
func (s *shotMgr) selfTest() {
	s.g.logf("[自测] 屏幕录制权限: %v", platformHasScreenPermission())
	tmp, err := platformCaptureFull()
	if err != nil {
		s.g.logf("[自测] 截屏失败: %v", err)
		return
	}
	defer os.Remove(tmp)
	img, err := loadPNG(tmp)
	if err != nil {
		s.g.logf("[自测] 读取截图失败: %v", err)
		return
	}
	s.g.logf("[自测] 已截屏 %v，打开标注窗口…", img.Bounds().Size())
	autoSaveDelay = 1500 * time.Millisecond
	marked, ok, _ := s.g.runShotEditor(img, modeAnnotate)
	if !ok || marked == nil {
		s.g.logf("[自测] 标注窗口取消/无结果")
		return
	}
	path, err := s.save(marked)
	if err != nil {
		s.g.logf("[自测] 保存失败: %v", err)
		return
	}
	s.g.logf("[自测] 已保存 %s", path)
	s.g.reloadShotList()

	// 顺带验证贴图浮窗（不依赖人工点击）
	if err := platformPin(path, s.g.w.Canvas().Size()); err != nil {
		s.g.logf("[自测] 贴图失败: %v", err)
	} else {
		s.g.logf("[自测] 已贴图 %s", path)
	}
}

/* ---------------- 贴图 ---------------- */

func (s *shotMgr) pinFile(path string) {
	if err := platformPin(path, s.g.w.Canvas().Size()); err != nil {
		s.g.logf("[贴图] 失败: %v", err)
		s.g.setStatus("贴图失败: " + err.Error())
		return
	}
	s.g.logf("[贴图] 已贴出 %s", filepath.Base(path))
}

// pinFromClipboardOrLatest: 没有剪贴板图片时，退回最近一张截图
func (s *shotMgr) pinFromClipboardOrLatest() {
	if path := platformClipboardImage(); path != "" {
		s.pinFile(path)
		return
	}
	s.g.reloadShotList()
	if len(s.g.shotItems) > 0 {
		s.pinFile(s.g.shotItems[0])
		return
	}
	s.g.setStatus("剪贴板里没有图片，也没有历史截图")
}

func (s *shotMgr) togglePins() {
	s.hidden = !s.hidden
	platformHidePins(s.hidden)
	if s.hidden {
		s.g.setStatus("已隐藏全部贴图（再按一次恢复）")
	} else {
		s.g.setStatus("已恢复显示贴图")
	}
}

// closeAllPins: 彻底销毁全部贴图窗口，重置隐藏状态
func (s *shotMgr) closeAllPins() {
	platformClosePins()
	s.hidden = false
	s.g.setStatus("已关闭全部贴图")
}

/* ---------------- 热键 ---------------- */

func (s *shotMgr) startHotkeys() {
	if s.disabled {
		s.g.logf("[热键] 已在配置中禁用，跳过注册")
		return
	}
	for id, spec := range s.hotkeys {
		id, spec := id, spec
		if err := platformRegisterHotkey(id, spec, func() { s.safeTrigger(id) }); err != nil {
			s.g.logf("[热键] %s(%s) 注册失败: %v", hkNames[id], spec, err)
			continue
		}
		s.g.logf("[热键] %s = %s", hkNames[id], spec)
	}
}

func (g *fyneGUI) onEditHotkey(id int) {
	g.captureHotkey(func(spec string, ok bool) {
		if !ok {
			return
		}
		if err := g.sm.setHotkey(id, spec); err != nil {
			dialog.ShowError(err, g.w)
			return
		}
		g.logf("[热键] %s 已设为 %s", hkNames[id], spec)
	})
}

func (g *fyneGUI) onResetHotkey(id int) {
	def := hkDefaults[id]
	if err := g.sm.setHotkey(id, def); err != nil {
		dialog.ShowError(err, g.w)
		return
	}
	g.logf("[热键] %s 恢复默认 %s", hkNames[id], def)
}

func (g *fyneGUI) onHotDisableToggle(on bool) {
	g.sm.mu.Lock()
	g.sm.disabled = on
	g.sm.mu.Unlock()
	if on {
		platformUnregisterAll()
		g.logf("[热键] 已禁用全部快捷键")
	} else {
		g.sm.startHotkeys()
		g.logf("[热键] 已启用全部快捷键")
	}
	c := g.currentCfg()
	c.HotDisabled = on
	saveCfg(c)
}

// setHotkey: 更新并持久化单个热键
func (s *shotMgr) setHotkey(id int, spec string) error {
	if err := platformRegisterHotkey(id, spec, func() { s.safeTrigger(id) }); err != nil {
		return err
	}
	s.hotkeys[id] = spec
	if lb := s.g.hotLBs[id]; lb != nil {
		lb.SetText(spec)
	}
	c := s.g.currentCfg()
	c.HotShot, c.HotShotCopy, c.HotPin, c.HotPinsHide =
		s.hotkeys[hkShot], s.hotkeys[hkShotCopy], s.hotkeys[hkPin], s.hotkeys[hkPinsHide]
	saveCfg(c)
	return nil
}

// captureHotkey: 弹窗选修饰键 + 主键。
// Fyne 的 KeyEvent 不带修饰键信息，所以不用"按键捕获"，直接选，反而更稳。
func (g *fyneGUI) captureHotkey(done func(spec string, ok bool)) {
	ctrl := widget.NewCheck("Ctrl", nil)
	alt := widget.NewCheck("Alt", nil)
	shift := widget.NewCheck("Shift", nil)
	cmd := widget.NewCheck("Cmd", nil)
	alt.SetChecked(true)
	shift.SetChecked(true)

	keys := []string{}
	for c := 'A'; c <= 'Z'; c++ {
		keys = append(keys, string(c))
	}
	for i := 1; i <= 12; i++ {
		keys = append(keys, fmt.Sprintf("F%d", i))
	}
	keySel := widget.NewSelect(keys, nil)
	keySel.SetSelected("A")

	body := container.NewVBox(
		widget.NewLabel("修饰键（可多选）："),
		container.NewGridWithColumns(4, ctrl, alt, shift, cmd),
		widget.NewLabel("主键："),
		keySel,
		widget.NewLabel("提示：单独 F1~F12 也可，字母数字必须搭配修饰键"),
	)
	d := dialog.NewCustomConfirm("设置快捷键", "确定", "取消", body, func(ok bool) {
		if !ok {
			done("", false)
			return
		}
		var parts []string
		for _, m := range []struct {
			on bool
			n  string
		}{{ctrl.Checked, "Ctrl"}, {alt.Checked, "Alt"}, {shift.Checked, "Shift"}, {cmd.Checked, "Cmd"}} {
			if m.on {
				parts = append(parts, m.n)
			}
		}
		key := keySel.Selected
		if len(parts) == 0 && !strings.HasPrefix(key, "F") {
			dialog.ShowInformation("快捷键无效", "字母/数字必须搭配至少一个修饰键", g.w)
			return
		}
		done(strings.Join(append(parts, key), "+"), true)
	}, g.w)
	d.Resize(fyne.NewSize(440, 300))
	d.Show()
}
