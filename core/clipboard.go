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
	Revision uint64
	Kind     string
	Data     []byte
	Ok       bool
}

// ClipSync: 剪贴板同步控制器。
type ClipSync struct {
	files        atomic.Bool
	receiving    atomic.Bool
	sending      atomic.Bool
	confirmEmpty func() bool
	transfer     sync.Mutex
	received     map[string][2]int64
	session      int64
	changed      <-chan struct{}
	sequence     func() uint32
	from         string
	readClip     func() ClipReadResult
	writeClip    func(kind string, data []byte) error
	peers        func() []PeerInfo
	logf         func(string)

	mu               sync.Mutex
	running          bool
	lastFileRevision uint64
	lastLocalFP      string // 上次本机读到的内容指纹
	seq              int64
	stopCh           chan struct{}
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
var platformClipboardEmpty func() bool

// NewClipSync: 创建同步控制器。readClip/writeClip/peers 由平台 GUI 注入。
func NewClipSync(from string,
	readClip func() ClipReadResult,
	writeClip func(kind string, data []byte) error,
	peers func() []PeerInfo,
	logf func(string)) *ClipSync {

	if from == "" {
		from, _ = os.Hostname()
	}
	return &ClipSync{confirmEmpty: platformClipboardEmpty, from: CleanHostname(from), readClip: readClip, writeClip: writeClip, peers: peers, logf: logf}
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
	cs.session = time.Now().UnixNano()
	// 启动时把当前剪贴板作为基线，避免开启瞬间把已有内容广播出去
	var baseline uint32
	if cs.sequence != nil {
		baseline = cs.sequence()
	}
	if baseline == 0 && cs.readClip != nil {
		if r := cs.readClip(); r.Ok {
			cs.lastLocalFP = clipFingerprint(r.Kind, r.Data)
			cs.lastFileRevision = r.Revision
		}
	}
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
		func() {
			cs.transfer.Lock()
			defer cs.transfer.Unlock()
			r := cs.readClip()
			if !r.Ok || len(r.Data) == 0 {
				return
			}
			if seq != 0 && cs.sequence() != seq {
				return
			}
			last = seq
			cs.broadcastChange(stopCh, r)
		}()
	}
}

func (cs *ClipSync) broadcastChange(stopCh chan struct{}, r ClipReadResult) {
	fp := clipFingerprint(r.Kind, r.Data)

	cs.mu.Lock()
	if !cs.running || cs.stopCh != stopCh {
		cs.mu.Unlock()
		return
	}
	if fp == cs.lastLocalFP && (r.Kind != "files" || r.Revision == cs.lastFileRevision) { // 没变化
		cs.mu.Unlock()
		return
	}

	cs.lastLocalFP = fp
	cs.lastFileRevision = r.Revision
	cs.seq++
	seq := cs.seq
	session := cs.session
	from := cs.from
	cs.mu.Unlock()

	if r.Kind == "files" {
		if cs.files.Load() && cs.sending.CompareAndSwap(false, true) {
			go func() {
				defer cs.sending.Store(false)
				defer RecoverPanic("sendClipFiles")
				if e := cs.sendFilesClip(stopCh, r.Data); e != nil {
					cs.say("[剪贴板] 文件未同步：" + e.Error())
				}
			}()
		} else if cs.files.Load() {
			cs.say("[剪贴板] 正在传输文件，请稍后重新复制")
		}
		return
	}
	if len(r.Data) > 23<<20 {
		cs.say("[剪贴板] 内容超过 23 MiB，仅保留在本机")
		return
	}
	peers := cs.peers()
	if len(peers) == 0 {
		return
	}
	cs.say("[剪贴板] 本机复制了" + clipKindName(r.Kind) + "，广播到 " + itoa(len(peers)) + " 台设备")
	for _, p := range peers {
		go sendClipSession(p.IP+":"+p.Port, r.Kind, r.Data, from, seq, session)
	}
}

// sendClip: 向单个设备发送剪贴板内容（fire-and-forget，不阻塞主流程）。
func sendClip(addr, kind string, data []byte, from string, seq int64) {
	sendClipSession(addr, kind, data, from, seq, 0)
}
func sendClipSession(addr, kind string, data []byte, from string, seq, session int64) {
	defer RecoverPanic("sendClip")
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return
	}
	defer conn.Close()
	cd := &clipData{Kind: kind, Data: data, From: from, Seq: seq, Session: session}
	hb, err := json.Marshal(header{Op: "clip", Clip: cd})
	if err != nil {
		return
	}
	if len(hb) > maxHeader {
		return
	}
	conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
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

	cs.transfer.Lock()
	defer cs.transfer.Unlock()
	if !cs.IsRunning() || cs != gClipSync.Load() {
		return
	}
	if cd.Kind != "text" && cd.Kind != "image" {
		return
	}
	if cd.Session > 0 && cd.Seq > 0 {
		if cs.received == nil {
			cs.received = make(map[string][2]int64)
		}
		prev, known := cs.received[cd.From]
		if cd.Session < prev[0] || (cd.Session == prev[0] && cd.Seq <= prev[1]) {
			return
		}
		if !known && len(cs.received) >= 256 {
			return
		}
		cs.received[cd.From] = [2]int64{cd.Session, cd.Seq}
	}
	// 写入前备份本机剪贴板。若写入过程异常导致剪贴板被清空，用它恢复，
	// 避免用户"复制的东西全没了、粘贴是空的"。
	var before uint32
	if cs.sequence != nil {
		before = cs.sequence()
	}
	var backup ClipReadResult
	if cs.readClip != nil {
		backup = cs.readClip()
	}

	if cs.sequence != nil && before != 0 && cs.sequence() != before {
		cs.say("[剪贴板] 本机刚复制了新内容，跳过本次远端写入")
		return
	}
	if backup.Ok && clipFingerprint(backup.Kind, backup.Data) == clipFingerprint(cd.Kind, cd.Data) {
		cs.mu.Lock()
		cs.lastLocalFP = clipFingerprint(cd.Kind, cd.Data)
		cs.mu.Unlock()
		return
	}
	err := cs.writeClip(cd.Kind, cd.Data)
	if err != nil {
		cs.say("[剪贴板] 写入本机失败: " + err.Error())
	}
	// 回读失败也可能是占用或不支持的格式，不能直接覆盖用户的新复制。
	r := cs.readClip()
	if !r.Ok || len(r.Data) == 0 {
		time.Sleep(50 * time.Millisecond)
		r = cs.readClip()
	}
	if !r.Ok || len(r.Data) == 0 {
		if cs.confirmEmpty != nil && !cs.confirmEmpty() {
			cs.say("[剪贴板] 无法确认剪贴板为空，保留当前内容")
			return
		}
		if !backup.Ok || len(backup.Data) == 0 {
			return
		}
		if e := cs.writeClip(backup.Kind, backup.Data); e != nil {
			cs.say("[剪贴板] 恢复本机剪贴板失败: " + e.Error())
			return
		}
		r = backup
		cs.say("[剪贴板] 已恢复写入前的本机剪贴板")
	} else if err != nil {
		return
	} else {
		cs.say("[剪贴板] 已接收来自 " + cd.From + " 的" + clipKindName(cd.Kind))
	}
	fp := clipFingerprint(r.Kind, r.Data)
	if r.Kind != cd.Kind || (r.Kind == "text" && fp != clipFingerprint(cd.Kind, cd.Data)) {
		return
	}
	cs.mu.Lock()
	cs.lastLocalFP = fp
	cs.mu.Unlock()
}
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
