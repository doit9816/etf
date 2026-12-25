//go:build windows

// 截屏贴图模块：全局热键（message-only 窗口独立线程）+ 截图/贴图动作分发。
// 热键注册、截图 overlay、贴图窗口全部在专用线程创建运行，避免干扰 walk 主线程；
// 回 UI 更新一律走 g.mw.Synchronize。
package main

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/lxn/walk"
	"github.com/lxn/win"
)

// 全局热键 id
const (
	hkShot     = 1 // 截屏（保存文件）
	hkShotCopy = 2 // 截屏并自动复制到剪贴板
	hkPin      = 3 // 贴图（剪贴板图片或最近截图）
	hkPinsHide = 4 // 隐藏/显示所有贴图
)

var hkNames = map[int]string{
	hkShot:     "截屏",
	hkShotCopy: "截屏并复制",
	hkPin:      "贴图",
	hkPinsHide: "显示/隐藏贴图",
}

// 默认快捷键（参考 Snipaste）
var hkDefaults = map[int]string{
	hkShot:     "F4",
	hkShotCopy: "Ctrl+F1",
	hkPin:      "F3",
	hkPinsHide: "Shift+F3",
}

// hotApplyReq: 主线程 → 热键线程 的热键注册请求（指针经消息传递）
type hotApplyReq struct {
	id     int    // 0=全部重注册；否则设置单个热键
	val    string // 新的快捷键串；空串=仅重注册（禁用/启用开关用）
	result chan error
}

// shotSel: 截图结果
type shotSel struct {
	bgra   []byte
	w, h   int
	sx, sy int32 // 选区在屏幕上的绝对左上角，标注窗口据此贴近选区定位
	hasPos bool  // sx/sy 是否有效（副屏原点可能为负/零，不能用 0 判断）
}

// shotMgr: 模块管理器（全局单例 gShot）
type shotMgr struct {
	g      *etfGUI
	hwnd   win.HWND // message-only 窗口，热键目标
	ready  chan struct{}
	exited chan struct{}

	hotkeys     map[int]string // id -> "F4" / "Ctrl+F1"
	hotDisabled bool

	// mapMu: 保护 hotkeys / pins / pinReqs。
	// 这三张 map 同时被 UI 线程（读配置、设置页）与热键线程（重注册、贴图）访问，
	// Go 的 map 并发读写是运行时致命错误——recover 抓不到、windowsgui 下无任何输出，
	// 表现就是程序"无故退出"。统一加锁。
	mapMu sync.Mutex

	// 最近一次截图（贴图兜底用）
	mu       sync.Mutex
	lastBGRA []byte
	lastW    int
	lastH    int

	ov         *overlayState
	mark       *markEditor
	pins       map[win.HWND]*pinWindow
	pinsHidden bool

	lastBeat  atomic.Int64 // 最近一次心跳的 UnixNano
	shotBusy  atomic.Bool  // 截图选择和后续处理尚未完成
	hotReqMu  sync.Mutex
	hotReqSeq uintptr
	hotReqs   map[uintptr]*hotApplyReq

	// 主线程 → 热键线程 的 pin/清空请求
	pinReqs   map[int]string
	pinReqSeq int

	shotDir   string
	saveFiles bool // 截图是否落盘（默认 false：只复制到剪贴板）
}

var gShot *shotMgr

// saveEnabled / setSaveFiles: 落盘开关在 UI 线程改、在热键线程读，用 mu 保护
func (m *shotMgr) saveEnabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saveFiles
}

func (m *shotMgr) setSaveFiles(v bool) {
	m.mu.Lock()
	m.saveFiles = v
	m.mu.Unlock()
}

// ---- map 访问一律走这些带锁的辅助方法（见 mapMu 注释） ----

func (m *shotMgr) hotkeyOf(id int) string {
	m.mapMu.Lock()
	defer m.mapMu.Unlock()
	return m.hotkeys[id]
}

func (m *shotMgr) hotkeysAll() map[int]string {
	m.mapMu.Lock()
	defer m.mapMu.Unlock()
	out := make(map[int]string, len(m.hotkeys))
	for k, v := range m.hotkeys {
		out[k] = v
	}
	return out
}

func (m *shotMgr) setHotkeyVal(id int, v string) {
	m.mapMu.Lock()
	m.hotkeys[id] = v
	m.mapMu.Unlock()
}

func (m *shotMgr) pinOf(hwnd win.HWND) *pinWindow {
	m.mapMu.Lock()
	defer m.mapMu.Unlock()
	return m.pins[hwnd]
}

func (m *shotMgr) pinAdd(hwnd win.HWND, p *pinWindow) {
	m.mapMu.Lock()
	m.pins[hwnd] = p
	m.mapMu.Unlock()
}

// pinDel: 删除贴图记录，返回剩余数量
func (m *shotMgr) pinDel(hwnd win.HWND) int {
	m.mapMu.Lock()
	delete(m.pins, hwnd)
	n := len(m.pins)
	m.mapMu.Unlock()
	return n
}

func (m *shotMgr) pinList() []*pinWindow {
	m.mapMu.Lock()
	defer m.mapMu.Unlock()
	out := make([]*pinWindow, 0, len(m.pins))
	for _, p := range m.pins {
		out = append(out, p)
	}
	return out
}

func (m *shotMgr) pinCount() int {
	m.mapMu.Lock()
	defer m.mapMu.Unlock()
	return len(m.pins)
}

// shotRecover: 截屏模块兜底——任何窗口过程/动作里的 panic 都降级为日志，
// 不让整个程序退出（windowsgui 下 panic 无输出、直接闪退）
func shotRecover(where string) {
	if r := recover(); r != nil {
		writeLog(fmt.Sprintf("[截屏] 内部错误(%s): %v\n%s", where, r, debug.Stack()))
	}
}

func shotDirDefault() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "./etf-shots"
	}
	return filepath.Join(home, "Pictures", "etf截图")
}

// newShotMgr: 从配置构造（窗口创建前调用，供 declarative 读取）
func newShotMgr(cfg guiConfig) *shotMgr {
	dir := cfg.ShotDir
	if strings.TrimSpace(dir) == "" {
		dir = shotDirDefault()
	}
	m := &shotMgr{
		shotDir:     dir,
		saveFiles:   cfg.ShotSave,
		hotkeys:     map[int]string{},
		hotDisabled: cfg.HotDisabled,
		pins:        map[win.HWND]*pinWindow{},
		exited:      make(chan struct{}),
	}
	for id, def := range hkDefaults {
		v := def
		switch id {
		case hkShot:
			if cfg.HotShot != "" {
				v = cfg.HotShot
			}
		case hkShotCopy:
			if cfg.HotShotCopy != "" {
				v = cfg.HotShotCopy
			}
		case hkPin:
			if cfg.HotPin != "" {
				v = cfg.HotPin
			}
		case hkPinsHide:
			if cfg.HotPinsHide != "" {
				v = cfg.HotPinsHide
			}
		}
		m.hotkeys[id] = v
	}
	m.pinReqs = map[int]string{}
	return m
}

// triggerPin: 请求在热键线程贴指定截图文件（跨线程）
func (m *shotMgr) triggerPin(path string) {
	if m.hwnd == 0 {
		return
	}
	m.mu.Lock()
	m.pinReqSeq++
	id := m.pinReqSeq
	m.pinReqs[id] = path
	m.mu.Unlock()
	win.PostMessage(m.hwnd, hfWM_APP_TRIGGER_PIN, uintptr(id), 0)
}

// triggerClear: 请求清空截图记录（热键线程内执行）
func (m *shotMgr) triggerClear() {
	if m.hwnd != 0 {
		win.PostMessage(m.hwnd, hfWM_APP_TRIGGER_CLEAR, 0, 0)
	}
}

func (m *shotMgr) trigger(id int) {
	if m.hwnd != 0 {
		win.PostMessage(m.hwnd, hfWM_APP_TRIGGER, uintptr(id), 0)
	}
}

// 请求由 Go 持有，窗口消息只传递编号。
func (m *shotMgr) postHotRequest(req *hotApplyReq) bool {
	m.hotReqMu.Lock()
	if m.hotReqs == nil {
		m.hotReqs = make(map[uintptr]*hotApplyReq)
	}
	m.hotReqSeq++
	id := m.hotReqSeq
	m.hotReqs[id] = req
	m.hotReqMu.Unlock()
	if win.PostMessage(m.hwnd, hfWM_APP_APPLY_HOT, 0, id) == 0 {
		m.removeHotRequest(id)
		return false
	}
	return true
}

func (m *shotMgr) removeHotRequest(id uintptr) *hotApplyReq {
	m.hotReqMu.Lock()
	defer m.hotReqMu.Unlock()
	req := m.hotReqs[id]
	delete(m.hotReqs, id)
	return req
}

func (m *shotMgr) setHotkey(id int, val string) error {
	if m.hwnd == 0 {
		return fmt.Errorf("热键线程未就绪")
	}
	req := &hotApplyReq{id: id, val: val, result: make(chan error, 1)}
	if !m.postHotRequest(req) {
		return fmt.Errorf("热键请求发送失败")
	}
	select {
	case err := <-req.result:
		return err
	case <-time.After(2 * time.Second):
		return fmt.Errorf("热键设置超时")
	case <-m.exited:
		return fmt.Errorf("热键线程已退出")
	}
}

func (m *shotMgr) applyAllAsync() {
	if m.hwnd == 0 {
		return
	}
	req := &hotApplyReq{result: make(chan error, 1)}
	if !m.postHotRequest(req) {
		return
	}
	go func() {
		defer shotRecover("hotApplyWait")
		select {
		case err := <-req.result:
			if err != nil && m.g != nil {
				m.g.logf("[热键] %v", err)
			}
		case <-time.After(2 * time.Second):
		case <-m.exited:
		}
	}()
}

func (m *shotMgr) stop() {
	if m.hwnd != 0 {
		win.PostMessage(m.hwnd, hfWM_APP_QUIT, 0, 0)
	}
	select {
	case <-m.exited:
	case <-time.After(2 * time.Second):
	}
}

/* ---------------- 热键线程 ---------------- */

var (
	shotWndProcPtr  uintptr
	mouseHookProcP  uintptr
	mouseHookHandle uintptr
	wheelSeen       int32 // 调试：钩子见到的 wheel 事件计数
)

// mouseHookProc: 低级鼠标钩子——滚轮时光标下若为贴图窗口则执行缩放并吞掉事件
func mouseHookProc(nCode int32, wp, lp uintptr) (ret uintptr) {
	defer func() {
		// 钩子回调里绝不能 panic：会导致钩子被系统移除甚至进程异常退出
		if r := recover(); r != nil {
			writeLog(fmt.Sprintf("[热键] 鼠标钩子内部错误: %v\n%s", r, debug.Stack()))
			ret = hfCallNextHookEx(mouseHookHandle, nCode, wp, lp)
		}
	}()
	if nCode == hfHC_ACTION && wp == hfWM_MOUSEWHEEL {
		m := gShot
		if m != nil {
			ms := (*hfMSLLHOOKSTRUCT)(unsafePtr(lp))
			hwnd := win.WindowFromPoint(ms.Pt)
			if hwnd != 0 {
				var cls [64]uint16
				n, _ := win.GetClassName(hwnd, &cls[0], 64)
				if syscall.UTF16ToString(cls[:n]) == "etf-pin" {
					if pin := m.pinOf(hwnd); pin != nil {
						delta := int32(int16(uint16(ms.MouseData >> 16)))
						if delta > 0 {
							pin.scale *= 1.1
						} else {
							pin.scale /= 1.1
						}
						if pin.scale > 4 {
							pin.scale = 4
						}
						if pin.scale < 0.15 {
							pin.scale = 0.15
						}
						pin.redraw(false)
						return 1 // 已处理
					}
				}
			}
		}
	}
	return hfCallNextHookEx(mouseHookHandle, nCode, wp, lp)
}
func (m *shotMgr) start(g *etfGUI) {
	m.g = g
	m.ready = make(chan struct{})
	gShot = m
	go m.loop()
	<-m.ready
}

// mouseHookEnsure/Remove: 低级鼠标钩子懒加载——只在有贴图窗口时安装
// （用途仅滚轮缩放贴图；常驻钩子在部分环境会拖垮热键线程消息循环）
func mouseHookEnsure() {
	if mouseHookProcP == 0 {
		mouseHookProcP = syscall.NewCallback(mouseHookProc)
	}
	if mouseHookHandle != 0 {
		return
	}
	mouseHookHandle = hfSetWindowsHookExW(hfWH_MOUSE_LL, mouseHookProcP, 0, 0)
	if m := gShot; m != nil && m.g != nil {
		m.g.logf("[热键] 鼠标钩子安装: handle=0x%x", mouseHookHandle)
	}
}

func mouseHookRemove() {
	if mouseHookHandle == 0 {
		return
	}
	hfUnhookWindowsHookEx(mouseHookHandle)
	mouseHookHandle = 0
	if m := gShot; m != nil && m.g != nil {
		m.g.logf("[热键] 鼠标钩子已卸载（无贴图）")
	}
}

func (m *shotMgr) loop() {
	defer shotRecover("shotLoop")
	runtime.LockOSThread()
	hInst := win.GetModuleHandle(nil)
	if shotWndProcPtr == 0 {
		shotWndProcPtr = syscall.NewCallback(shotWndProc)
	}
	cn, _ := syscall.UTF16PtrFromString("etf-shot-mgr")
	var wc win.WNDCLASSEX
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	wc.LpfnWndProc = shotWndProcPtr
	wc.HInstance = hInst
	wc.HCursor = win.LoadCursor(0, win.MAKEINTRESOURCE(hfIDC_ARROW))
	wc.LpszClassName = cn
	win.RegisterClassEx(&wc)
	m.hwnd = win.CreateWindowEx(0, cn, cn, 0, 0, 0, 0, 0,
		win.HWND_MESSAGE, 0, hInst, nil)
	if m.g != nil {
		m.g.logf("[热键] 热键窗口创建: hwnd=0x%x", m.hwnd)
	}
	close(m.ready)

	// 心跳监控：主线程每 3s 发一次心跳消息，若 8s 无应答说明消息循环卡死
	go m.watchdog()

	var msg win.MSG
	for {
		r := win.GetMessage(&msg, 0, 0, 0)
		if r == 0 {
			break
		}
		if r < 0 {
			if m.g != nil {
				m.g.logf("[热键] GetMessage 错误，消息循环退出")
			}
			break
		}
		win.TranslateMessage(&msg)
		win.DispatchMessage(&msg)
	}
	mouseHookRemove()
	close(m.exited)
	if m.g != nil {
		m.g.logf("[热键] 热键线程已退出")
	}
}

// watchdog: 心跳监测（主进程 goroutine，只记日志不自愈）
func (m *shotMgr) watchdog() {
	defer shotRecover("shotWatchdog")
	const beatInterval = 3 * time.Second
	const deadAfter = 8 * time.Second
	m.lastBeat.Store(time.Now().UnixNano())
	t := time.NewTicker(beatInterval)
	defer t.Stop()
	for range t.C {
		select {
		case <-m.exited:
			return
		default:
		}
		if m.hwnd == 0 {
			continue
		}
		win.PostMessage(m.hwnd, hfWM_APP_HEARTBEAT, 0, 0)
		if time.Since(time.Unix(0, m.lastBeat.Load())) > deadAfter {
			m.g.logf("[热键] 消息循环无响应（超过 %v 未处理心跳），热键/截屏按钮将失灵", deadAfter)
		}
	}
}

func shotWndProc(hwnd, msg, wp, lp uintptr) (ret uintptr) {
	defer shotRecover("shotWndProc")
	m := gShot
	if m == nil {
		return win.DefWindowProc(win.HWND(hwnd), uint32(msg), wp, lp)
	}
	mid := uint32(msg)
	// 贴图窗口消息
	if p := m.pinOf(win.HWND(hwnd)); p != nil {
		if r, handled := p.wndProc(mid, wp, lp); handled {
			return r
		}
		return win.DefWindowProc(win.HWND(hwnd), mid, wp, lp)
	}
	// 截图 overlay 窗口消息
	if m.ov != nil && win.HWND(hwnd) == m.ov.hwnd {
		return overlayWndProc(hwnd, uintptr(mid), wp, lp)
	}
	switch mid {
	case win.WM_HOTKEY:
		m.doAction(int(wp))
		return 0
	case hfWM_APP_TRIGGER:
		m.doAction(int(wp))
		return 0
	case hfWM_APP_APPLY_HOT:
		req := m.removeHotRequest(lp)
		if req == nil {
			return 0
		}
		if req.id == 0 {
			req.result <- m.applyAll()
		} else {
			req.result <- m.applyOne(req.id, req.val)
		}
		return 0
	case hfWM_APP_TRIGGER_PIN:
		m.mu.Lock()
		path := m.pinReqs[int(wp)]
		delete(m.pinReqs, int(wp))
		m.mu.Unlock()
		if path != "" {
			m.pinFromFile(path)
		}
		return 0
	case hfWM_APP_TRIGGER_CLEAR:
		m.clearShots()
		return 0
	case hfWM_APP_HEARTBEAT:
		m.lastBeat.Store(time.Now().UnixNano())
		return 0
	case hfWM_APP_QUIT:
		m.cleanup()
		win.PostQuitMessage(0)
		return 0
	}
	return win.DefWindowProc(win.HWND(hwnd), mid, wp, lp)
}

func (m *shotMgr) doAction(id int) {
	if m.g != nil {
		m.g.logf("[热键] 收到动作 id=%d（%s）", id, hkNames[id])
	}
	// overlay/标注窗口打开期间（模态循环会继续派发 WM_HOTKEY），
	// 忽略再次触发的截屏/贴图，否则会嵌套出多层全屏窗口
	if m.ov != nil || m.mark != nil {
		if m.g != nil {
			m.g.logf("[热键] 截屏/标注进行中，忽略重复触发 id=%d", id)
		}
		return
	}
	switch id {
	case hkShot:
		m.doShot(false)
	case hkShotCopy:
		m.doShot(true)
	case hkPin:
		m.doPin()
	case hkPinsHide:
		m.togglePins()
	}
}

/* ---------------- 热键注册 ---------------- */

func parseHotkey(s string) (mod, vk uint32, ok bool) {
	parts := strings.Split(strings.ToUpper(strings.TrimSpace(s)), "+")
	var last string
	for i, p := range parts {
		p = strings.TrimSpace(p)
		switch p {
		case "CTRL", "CONTROL":
			mod |= hfMOD_CONTROL
			continue
		case "SHIFT":
			mod |= hfMOD_SHIFT
			continue
		case "ALT":
			mod |= hfMOD_ALT
			continue
		case "WIN":
			mod |= hfMOD_WIN
			continue
		}
		if i == len(parts)-1 {
			last = p
		} else {
			return 0, 0, false
		}
	}
	vk = vkFromName(last)
	return mod, vk, vk != 0
}

func vkFromName(s string) uint32 {
	if len(s) >= 2 && s[0] == 'F' {
		n := 0
		for _, c := range s[1:] {
			if c < '0' || c > '9' {
				return 0
			}
			n = n*10 + int(c-'0')
		}
		if n >= 1 && n <= 24 {
			return uint32(win.VK_F1 + n - 1)
		}
		return 0
	}
	if len(s) == 1 {
		c := s[0]
		if (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			return uint32(c)
		}
	}
	return 0
}

func vkName(vk uint32) string {
	if vk >= uint32(win.VK_F1) && vk <= uint32(win.VK_F1)+23 {
		return fmt.Sprintf("F%d", vk-uint32(win.VK_F1)+1)
	}
	if (vk >= 'A' && vk <= 'Z') || (vk >= '0' && vk <= '9') {
		return string(rune(vk))
	}
	return ""
}

func (m *shotMgr) registerOne(id int, s string) error {
	mod, vk, ok := parseHotkey(s)
	if !ok {
		return fmt.Errorf("%s: 无法识别快捷键 %q", hkNames[id], s)
	}
	if hfRegisterHotKey(m.hwnd, int32(id), mod, vk) {
		return nil
	}
	return fmt.Errorf("%s（%s）注册失败，可能被其他程序占用", hkNames[id], s)
}

// applyAll: 热键线程内重注册全部
func (m *shotMgr) applyAll() error {
	hks := m.hotkeysAll()
	for hid := range hks {
		hfUnregisterHotKey(m.hwnd, int32(hid))
	}
	if m.hotDisabled {
		m.g.logf("[热键] 已禁用全部快捷键")
		return nil
	}
	var errs []string
	for hid, s := range hks {
		if s == "" {
			continue
		}
		if err := m.registerOne(hid, s); err != nil {
			errs = append(errs, err.Error())
		} else {
			m.g.logf("[热键] %s（%s）注册成功", hkNames[hid], s)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "；"))
	}
	return nil
}

// applyOne: 热键线程内设置单个热键（失败回退旧值）
func (m *shotMgr) applyOne(id int, val string) error {
	old := m.hotkeyOf(id)
	hfUnregisterHotKey(m.hwnd, int32(id))
	if err := m.registerOne(id, val); err != nil {
		if old != "" && old != val {
			if e2 := m.registerOne(id, old); e2 == nil {
				return fmt.Errorf("%w（已恢复为 %s）", err, old)
			}
		}
		return err
	}
	m.setHotkeyVal(id, val)
	return nil
}

/* ---------------- 动作 ---------------- */

func (m *shotMgr) doShot(copyToClip bool) {
	if !m.shotBusy.CompareAndSwap(false, true) {
		return
	}
	handedOff := false
	defer func() {
		if !handedOff {
			m.shotBusy.Store(false)
		}
	}()
	sel, ok, _ := m.runOverlay()
	if !ok || sel == nil {
		m.g.logf("[截屏] 已取消")
		return
	}
	// 图片编码、写盘和剪贴板操作不占用热键窗口的消息循环。
	handedOff = true
	go func() {
		defer m.shotBusy.Store(false)
		defer shotRecover("finishShot")
		m.finishShot(sel, copyToClip)
	}()
}

func (m *shotMgr) finishShot(sel *shotSel, copyToClip bool) {
	saveFiles := m.saveEnabled()
	// 标注已就地画进抓屏位图，overlay 一结束即出图；
	// 工具栏「复制」/ Enter / 双击都走复制，不再有独立的标注窗口
	copyToClip = true

	// 贴图兜底：无论落不落盘都记下最近一张
	m.mu.Lock()
	m.lastBGRA = sel.bgra
	m.lastW, m.lastH = sel.w, sel.h
	m.mu.Unlock()

	if !saveFiles {
		// 默认不落盘：剪贴板是唯一输出，强制复制（标注窗口的按钮即「复制到剪贴板」）
		if setClipboardDIB(m.hwnd, sel.bgra, sel.w, sel.h) {
			m.g.logf("[截屏] 已复制到剪贴板（%d×%d，未保存文件）", sel.w, sel.h)
		} else {
			m.g.logf("[截屏] 复制到剪贴板失败（未保存文件，截图已丢弃）")
		}
		return
	}

	path, err := m.savePNG(sel.bgra, sel.w, sel.h)
	if err != nil {
		m.g.logf("[截屏] 保存失败: %v", err)
		return
	}
	msg := fmt.Sprintf("[截屏] 已保存 %s（%d×%d）", filepath.Base(path), sel.w, sel.h)
	if copyToClip {
		if setClipboardDIB(m.hwnd, sel.bgra, sel.w, sel.h) {
			msg += "，已复制到剪贴板"
		} else {
			msg += "，复制失败"
		}
	}
	m.g.logf("%s", msg)
	m.g.uiSync(func() { m.refreshList() })
}

func (m *shotMgr) savePNG(bgra []byte, w, h int) (string, error) {
	// 先完成解码校验，再创建文件：校验失败时不该留下一个 0 字节的坏 PNG。
	img, err := bgraToRGBA(bgra, w, h)
	if err != nil {
		return "", err
	}
	os.MkdirAll(m.shotDir, 0o755)
	path := filepath.Join(m.shotDir, time.Now().Format("20060102_150405")+".png")
	f, err := os.Create(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		return "", err
	}
	return path, nil
}

// bgraToRGBA: 预乘 BGRA → image.RGBA。
// 尺寸与数据长度必须严格一致——这里以前只按 w*h 循环，一旦 len(bgra) 不足
// 就是越界读；截屏选区尺寸来自 overlay，贴图尺寸来自剪贴板，都不能默认可信。
//
// 校验不过必须返回 error，不能再像以前那样悄悄返回 1×1 的空图：
// 调用方（savePNG / setClipboardDIB）会把空图编码成 PNG 落盘或写进剪贴板，
// 报"已保存/已复制"，用户拿到的却是一张坏图，事后无从排查。
func bgraToRGBA(bgra []byte, w, h int) (*image.RGBA, error) {
	if w <= 0 || h <= 0 || w > 1<<14 || h > 1<<14 {
		return nil, fmt.Errorf("尺寸非法: %d×%d", w, h)
	}
	if len(bgra) != w*h*4 {
		return nil, fmt.Errorf("像素长度与尺寸不符: %d×%d 需要 %d 字节，实际 %d 字节", w, h, w*h*4, len(bgra))
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		img.Pix[i*4+0] = bgra[i*4+2]
		img.Pix[i*4+1] = bgra[i*4+1]
		img.Pix[i*4+2] = bgra[i*4+0]
		img.Pix[i*4+3] = bgra[i*4+3]
	}
	return img, nil
}

func (m *shotMgr) doPin() {
	var bgra []byte
	var w, h int
	if b, bw, bh, ok := readClipboardImage(); ok {
		bgra, w, h = b, bw, bh
	} else {
		m.mu.Lock()
		bgra, w, h = m.lastBGRA, m.lastW, m.lastH
		m.mu.Unlock()
		if bgra == nil {
			m.g.logf("[贴图] 剪贴板里没有图片，也没有最近截图")
			return
		}
	}
	m.createPin(bgra, w, h)
	m.g.logf("[贴图] 已贴图 %d×%d（拖动移动，滚轮缩放，右键菜单，双击关闭）", w, h)
}

func (m *shotMgr) togglePins() {
	pins := m.pinList()
	if len(pins) == 0 {
		m.g.logf("[贴图] 当前没有贴图")
		return
	}
	m.pinsHidden = !m.pinsHidden
	show := int32(win.SW_HIDE)
	if !m.pinsHidden {
		show = win.SW_SHOW
	}
	for _, p := range pins {
		win.ShowWindow(p.hwnd, show)
	}
	if m.pinsHidden {
		m.g.logf("[贴图] 已隐藏全部贴图")
	} else {
		m.g.logf("[贴图] 已显示全部贴图")
	}
}

func (m *shotMgr) cleanup() {
	mouseHookRemove()
	for _, p := range m.pinList() {
		win.DestroyWindow(p.hwnd)
	}
	m.mapMu.Lock()
	m.pins = map[win.HWND]*pinWindow{}
	m.mapMu.Unlock()
	if m.ov != nil {
		m.ov.cancel()
	}
	for hid := range m.hotkeysAll() {
		hfUnregisterHotKey(m.hwnd, int32(hid))
	}
}

/* ---------------- 截图记录列表 ---------------- */

type shotRecord struct {
	name string
	path string
	w, h int
	size int64
	t    time.Time
}

type shotModel struct {
	walk.TableModelBase
	items []shotRecord
}

func (m *shotModel) RowCount() int { return len(m.items) }

func (m *shotModel) Value(row, col int) any {
	it := m.items[row]
	switch col {
	case 0:
		return it.t.Format("01-02 15:04:05")
	case 1:
		return fmt.Sprintf("%d×%d", it.w, it.h)
	case 2:
		return humanSizeShort(it.size)
	case 3:
		return it.name
	}
	return ""
}

func humanSizeShort(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func listShotFiles(dir string) []shotRecord {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var res []shotRecord
	for _, e := range ents {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".png") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		st, err := e.Info()
		if err != nil {
			continue
		}
		rec := shotRecord{name: e.Name(), path: full, size: st.Size(), t: st.ModTime()}
		if f, err := os.Open(full); err == nil {
			if cfg, _, err2 := image.DecodeConfig(f); err2 == nil {
				rec.w, rec.h = cfg.Width, cfg.Height
			}
			f.Close()
		}
		res = append(res, rec)
	}
	sort.Slice(res, func(i, j int) bool { return res[i].t.After(res[j].t) })
	return res
}

// refreshList: 必须在 walk UI 线程调用
func (m *shotMgr) refreshList() {
	g := m.g
	if g == nil || g.shotModel == nil || g.shotTable == nil {
		return
	}
	g.shotModel.items = listShotFiles(m.shotDir)
	g.shotModel.PublishRowsReset()
}

func (m *shotMgr) pinFromFile(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		m.g.logf("[贴图] 读取失败: %v", err)
		return
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		m.g.logf("[贴图] 解码失败: %v", err)
		return
	}
	bgra, w, h, ok := imageToBGRA(img)
	if !ok {
		m.g.logf("[贴图] 图片格式不支持")
		return
	}
	m.createPin(bgra, w, h)
	m.g.logf("[贴图] 已贴图 %s（%d×%d）", filepath.Base(path), w, h)
}

func (m *shotMgr) clearShots() {
	ents, err := os.ReadDir(m.shotDir)
	if err != nil {
		m.g.logf("[截图] 读取目录失败: %v", err)
		return
	}
	n := 0
	for _, e := range ents {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".png") {
			continue
		}
		if os.Remove(filepath.Join(m.shotDir, e.Name())) == nil {
			n++
		}
	}
	m.mu.Lock()
	m.lastBGRA = nil
	m.mu.Unlock()
	m.g.logf("[截图] 已清空 %d 条记录", n)
	m.g.uiSync(func() { m.refreshList() })
}

/* ---------------- 贴图缩放（双线性，BGRA 预乘） ---------------- */

func resampleBGRA(src []byte, sw, sh, dw, dh int) []byte {
	if dw <= 0 || dh <= 0 || sw <= 0 || sh <= 0 || src == nil {
		return nil
	}
	dst := make([]byte, dw*dh*4)
	for dy := 0; dy < dh; dy++ {
		sy := (float64(dy)+0.5)*float64(sh)/float64(dh) - 0.5
		if sy < 0 {
			sy = 0
		}
		if sy > float64(sh-1) {
			sy = float64(sh - 1)
		}
		y0 := int(sy)
		y1 := y0 + 1
		if y1 > sh-1 {
			y1 = sh - 1
		}
		fy := sy - float64(y0)
		for dx := 0; dx < dw; dx++ {
			sx := (float64(dx)+0.5)*float64(sw)/float64(dw) - 0.5
			if sx < 0 {
				sx = 0
			}
			if sx > float64(sw-1) {
				sx = float64(sw - 1)
			}
			x0 := int(sx)
			x1 := x0 + 1
			if x1 > sw-1 {
				x1 = sw - 1
			}
			fx := sx - float64(x0)
			base := (dy*dw + dx) * 4
			s00 := (y0*sw + x0) * 4
			s01 := (y0*sw + x1) * 4
			s10 := (y1*sw + x0) * 4
			s11 := (y1*sw + x1) * 4
			for c := 0; c < 4; c++ {
				v := float64(src[s00+c])*(1-fx)*(1-fy) +
					float64(src[s01+c])*fx*(1-fy) +
					float64(src[s10+c])*(1-fx)*fy +
					float64(src[s11+c])*fx*fy
				dst[base+c] = byte(v + 0.5)
			}
		}
	}
	return dst
}
