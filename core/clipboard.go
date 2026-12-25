package core

// clipboard.go - 剪贴板同步引擎（平台无关）
//
// 复用 etf 的 ETF1 协议与 9321 接收端口：本机剪贴板变化时广播给所有在线设备，
// 收到对端 clip 消息则写入本机剪贴板，并通过指纹抑制回环（不会 A→B→A 反复同步）。
// 平台剪贴板读写由 GUI 层注入回调，图片统一走 PNG 字节，文本走 UTF-8。

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// ClipReadResult: 平台读剪贴板的返回。Kind: "text" | "image"；
// Data: 文本 UTF-8 字节或 PNG 字节；Ok=false 表示剪贴板无可用内容。
type ClipReadResult struct {
	Kind string
	Data []byte
	Ok   bool
}

// ClipSync: 剪贴板同步控制器。
type ClipSync struct {
	changed   <-chan struct{}
	sequence  func() uint32
	from      string
	readClip  func() ClipReadResult
	writeClip func(kind string, data []byte) error
	peers     func() []PeerInfo
	logf      func(string)

	mu            sync.Mutex
	running       bool
	lastLocalFP   string    // 上次本机读到的内容指纹
	suppressFP    string    // 收到远端内容写入后，下一次轮询应抑制的指纹（防回环）
	suppressUntil time.Time // 收到远端内容后的静默期截止；期间轮询不广播（兼容格式转换导致的指纹不一致）
	seq           int64
	stopCh        chan struct{}
}

// 全局引用：handleConn 收到 clip 消息时据此写入本机剪贴板。
var gClipSync atomic.Pointer[ClipSync]

// ClipboardMu 串行化所有对系统剪贴板的访问。
//
// Windows 剪贴板是进程间全局独占资源：同一时刻只有一个线程能 OpenClipboard。
// 截图复制走 GUI 线程、同步轮询走后台 goroutine，若并发访问：
//   - 轻则 OpenClipboard 返回 false（表现为"截图复制失败、粘贴没内容"）；
//   - 重则一个线程 GlobalLock 到的指针被另一个线程 EmptyClipboard/GlobalFree
//     释放，读的时候直接 fatal fault 崩溃。
//
// 因此所有剪贴板读写入口（core 的平台读写 + GUI 截图复制/贴图）都必须持有这把锁。
var ClipboardMu sync.Mutex

// NewClipSync: 创建同步控制器。readClip/writeClip/peers 由平台 GUI 注入。
func NewClipSync(from string,
	readClip func() ClipReadResult,
	writeClip func(kind string, data []byte) error,
	peers func() []PeerInfo,
	logf func(string)) *ClipSync {

	if from == "" {
		from, _ = os.Hostname()
	}
	return &ClipSync{from: CleanHostname(from), readClip: readClip, writeClip: writeClip, peers: peers, logf: logf}
}

func (cs *ClipSync) say(s string) {
	if cs.logf != nil {
		cs.logf(s)
	}
}

// Start: 开启同步（幂等）。
func (cs *ClipSync) Start() {
	cs.mu.Lock()
	if cs.running {
		cs.mu.Unlock()
		return
	}
	cs.running = true
	// 启动时把当前剪贴板作为基线，避免开启瞬间把已有内容广播出去
	var baseline uint32
	if cs.sequence != nil {
		baseline = cs.sequence()
	}
	if baseline == 0 && cs.readClip != nil {
		if r := cs.readClip(); r.Ok {
			cs.lastLocalFP = clipFingerprint(r.Kind, r.Data)
		}
	}
	cs.suppressFP = ""
	cs.suppressUntil = time.Time{}
	cs.stopCh = make(chan struct{})
	stopCh := cs.stopCh
	gClipSync.Store(cs)
	cs.mu.Unlock()
	go cs.pollLoop(stopCh, baseline)
	cs.say("[剪贴板] 同步已开启：本机复制的内容会自动发给所有在线设备")
}

// Stop: 关闭同步。
func (cs *ClipSync) Stop() {
	cs.mu.Lock()
	if !cs.running {
		cs.mu.Unlock()
		return
	}
	cs.running = false
	if cs.stopCh != nil {
		close(cs.stopCh)
	}
	gClipSync.CompareAndSwap(cs, nil)
	cs.mu.Unlock()
	cs.say("[剪贴板] 同步已关闭")
}

func (cs *ClipSync) IsRunning() bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.running
}

func (cs *ClipSync) pollLoop(stopCh chan struct{}, last uint32) {
	defer RecoverPanic("clipPollLoop")
	interval := 700 * time.Millisecond
	if cs.changed != nil {
		interval = 3 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-cs.changed:
		case <-t.C:
		}
		var seq uint32
		if cs.sequence != nil {
			seq = cs.sequence()
			if seq != 0 && seq == last {
				continue
			}
		}
		if cs.readClip == nil || cs.writeClip == nil || cs.peers == nil {
			continue
		}
		r := cs.readClip()
		if !r.Ok || len(r.Data) == 0 {
			continue
		}
		// A newer copy may have arrived during delayed rendering. Retry on
		// its notification or the next tick instead of sending stale data.
		if seq != 0 && cs.sequence() != seq {
			continue
		}
		last = seq
		cs.broadcastChange(stopCh, r)
	}
}

func (cs *ClipSync) broadcastChange(stopCh chan struct{}, r ClipReadResult) {
	fp := clipFingerprint(r.Kind, r.Data)

	cs.mu.Lock()
	if !cs.running || cs.stopCh != stopCh {
		cs.mu.Unlock()
		return
	}
	// 静默期：刚收到远端内容后的一段时间内，任何变化都视为回显，不广播。
	// 大图经格式转换（PNG↔DIB↔NSImage）后指纹会变，纯指纹抑制不可靠，必须用时间兜底。
	if time.Now().Before(cs.suppressUntil) {
		cs.lastLocalFP = fp // 更新日期线，静默期结束后不会把这份内容当新变化
		cs.mu.Unlock()
		return
	}
	if fp == cs.lastLocalFP { // 没变化
		cs.mu.Unlock()
		return
	}
	if fp == cs.suppressFP { // 这是刚从远端同步来的内容，抑制回环
		cs.suppressFP = ""
		cs.lastLocalFP = fp
		cs.mu.Unlock()
		return
	}
	cs.lastLocalFP = fp
	cs.seq++
	seq := cs.seq
	from := cs.from
	cs.mu.Unlock()

	peers := cs.peers()
	if len(peers) == 0 {
		return
	}
	cs.say("[剪贴板] 本机复制了" + clipKindName(r.Kind) + "，广播到 " + itoa(len(peers)) + " 台设备")
	for _, p := range peers {
		go sendClip(p.IP+":"+p.Port, r.Kind, r.Data, from, seq)
	}
}

// sendClip: 向单个设备发送剪贴板内容（fire-and-forget，不阻塞主流程）。
func sendClip(addr, kind string, data []byte, from string, seq int64) {
	defer RecoverPanic("sendClip")
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return
	}
	defer conn.Close()
	cd := &clipData{Kind: kind, Data: data, From: from, Seq: seq}
	hb, err := json.Marshal(header{Op: "clip", Clip: cd})
	if err != nil {
		return
	}
	w := bufio.NewWriterSize(conn, 1<<20)
	w.WriteString(magic)
	binary.Write(w, binary.BigEndian, uint32(len(hb)))
	w.Write(hb)
	w.Flush()
}

// handleClipReceived: 由 handleConn 在收到 op=clip 时调用。
func handleClipReceived(cd *clipData) {
	if cd == nil || len(cd.Data) == 0 {
		return
	}
	cs := gClipSync.Load()
	if cs == nil || !cs.IsRunning() {
		return
	}

	// 写入前备份本机剪贴板。若写入过程异常导致剪贴板被清空，用它恢复，
	// 避免用户"复制的东西全没了、粘贴是空的"。
	var backup ClipReadResult
	if cs.readClip != nil {
		backup = cs.readClip()
	}

	// 关键：写入前后都必须设抑制指纹，防止 700ms 轮询在写入与回读之间
	// 抢先读到新内容并误当成「本机复制」广播回去（A→B→A 回环）。
	cs.mu.Lock()
	cs.suppressFP = clipFingerprint(cd.Kind, cd.Data)  // 先按收到内容设
	cs.lastLocalFP = cs.suppressFP                     // 同步基线，双保险
	cs.suppressUntil = time.Now().Add(3 * time.Second) // 静默期：大图格式转换后指纹会变，靠时间兜底抑制回环
	cs.mu.Unlock()

	writeErr := cs.writeClip(cd.Kind, cd.Data)
	if writeErr != nil {
		cs.say("[剪贴板] 写入本机失败: " + writeErr.Error())
		// 写入失败可能已清空剪贴板，尝试恢复备份
		if backup.Ok && len(backup.Data) > 0 {
			if err := cs.writeClip(backup.Kind, backup.Data); err != nil {
				cs.say("[剪贴板] 恢复本机剪贴板失败: " + err.Error())
			} else {
				cs.say("[剪贴板] 已恢复写入前的本机剪贴板")
			}
		}
		return
	}

	// 回读实际内容，修正抑制指纹（兼容各平台写入后的格式转换，如 UTF-8/UTF-16、PNG 重新编码）
	r := cs.readClip()
	if !r.Ok || len(r.Data) == 0 {
		// 写入"成功"但回读为空——剪贴板被异常清空，恢复备份。
		cs.say("[剪贴板] 警告：写入后剪贴板为空")
		if backup.Ok && len(backup.Data) > 0 {
			if err := cs.writeClip(backup.Kind, backup.Data); err != nil {
				cs.say("[剪贴板] 恢复本机剪贴板失败: " + err.Error())
			} else {
				cs.say("[剪贴板] 已恢复写入前的本机剪贴板")
				// 用恢复后的内容重设抑制基线
				if rr := cs.readClip(); rr.Ok {
					fp := clipFingerprint(rr.Kind, rr.Data)
					cs.mu.Lock()
					cs.suppressFP = fp
					cs.lastLocalFP = fp
					cs.suppressUntil = time.Now().Add(3 * time.Second)
					cs.mu.Unlock()
				}
			}
		}
		return
	}
	cs.say("[剪贴板] 已接收来自 " + cd.From + " 的" + clipKindName(cd.Kind))
	fp := clipFingerprint(r.Kind, r.Data)
	cs.mu.Lock()
	cs.suppressFP = fp
	cs.lastLocalFP = fp
	cs.suppressUntil = time.Now().Add(3 * time.Second) // 回读后重新计时
	cs.mu.Unlock()
}

// clipFingerprint: 内容指纹（平台无关）。
func clipFingerprint(kind string, data []byte) string {
	h := sha256.New()
	h.Write([]byte(kind))
	h.Write([]byte{0})
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func clipKindName(kind string) string {
	if kind == "image" {
		return "图片"
	}
	return "文本"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
