// Package core - etf 共享核心：文件传输协议 + 自动组网
// 被 CLI (etf.exe) 与 GUI (etf-gui.exe) 共同使用
package core

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const maxHeader = 32 << 20

var largeHeaders = make(chan struct{}, 2)

const magic = "ETF1"

type fileInfo struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type header struct {
	Op    string     `json:"op"`
	Files []fileInfo `json:"files"`
	Clip  *clipData  `json:"clip,omitempty"` // 剪贴板同步消息
}

// clipData: 剪贴板同步负载。Kind: "text" | "image"；Data 为文本 UTF-8 或 PNG 字节；
// From 为本机指纹，接收端据此抑制回环广播；Seq 为递增序号，用于识别同一份内容。
type clipData struct {
	Kind    string `json:"kind"`
	Data    []byte `json:"data"`
	From    string `json:"from"`
	Session int64  `json:"session,omitempty"`
	Seq     int64  `json:"seq"`
}

// SendProgress: 发送进度回调数据（DoneFile=true 表示该文件传完）
type SendProgress struct {
	Addr      string
	File      string
	FileIdx   int // 从 0 开始
	FileCount int
	Done      int64
	FileSize  int64
	DoneFile  bool
}

// SendFiles: 连接对端并按 etf 协议发送文件，进度通过 cb 回调（可为 nil）
func SendFiles(addr string, paths []string, cb func(SendProgress)) error {
	report := func(p SendProgress) {
		if cb != nil {
			cb(p)
		}
	}

	var files []fileInfo
	var valid []string
	for _, p := range paths {
		st, err := os.Stat(p)
		if err != nil {
			report(SendProgress{File: p, DoneFile: true, FileSize: -1}) // 不存在
			continue
		}
		if st.IsDir() {
			report(SendProgress{File: p, DoneFile: true, FileSize: -2}) // 目录
			continue
		}
		files = append(files, fileInfo{Name: filepath.Base(p), Size: st.Size()})
		valid = append(valid, p)
	}
	if len(files) == 0 {
		return fmt.Errorf("没有可发送的文件")
	}

	var required uint64
	for _, f := range files {
		required += uint64(f.Size)
	}
	// Older receivers may not support capacity queries. Their normal transfer remains available.
	if cap, err := QueryReceiveCapacity(addr); err == nil && required > cap.Available {
		return fmt.Errorf("对方空间不足：需要 %s，可用 %s", Human(int64(required)), Human(int64(cap.Available)))
	}

	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return fmt.Errorf("连接 %s 失败: %v（确认对方已连接网络且接收功能已开启、地址正确）", addr, err)
	}
	defer conn.Close()

	hb, _ := json.Marshal(header{Op: "send", Files: files})
	if len(hb) > maxHeader {
		return fmt.Errorf("文件列表过大，请分批发送")
	}
	w := bufio.NewWriterSize(conn, 1<<20)
	w.WriteString(magic)
	binary.Write(w, binary.BigEndian, uint32(len(hb)))
	w.Write(hb)

	for i, f := range files {
		src, err := os.Open(valid[i])
		if err != nil {
			return fmt.Errorf("打开失败 %s: %v", valid[i], err)
		}
		var done int64
		buf := make([]byte, 1<<20)
		for {
			n, rerr := src.Read(buf)
			if n > 0 {
				if _, werr := w.Write(buf[:n]); werr != nil {
					src.Close()
					return fmt.Errorf("发送失败 (%s): %v", f.Name, werr)
				}
				done += int64(n)
				report(SendProgress{Addr: addr, File: f.Name, FileIdx: i, FileCount: len(files), Done: done, FileSize: f.Size})
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				src.Close()
				return fmt.Errorf("读取失败 (%s): %v", f.Name, rerr)
			}
		}
		src.Close()
		report(SendProgress{Addr: addr, File: f.Name, FileIdx: i, FileCount: len(files), Done: f.Size, FileSize: f.Size, DoneFile: true})
	}
	if err := w.Flush(); err != nil {
		return fmt.Errorf("发送失败: %v", err)
	}
	// 等接收端 ACK：只有对方完整收到全部字节才算成功
	conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	ack := make([]byte, 4)
	if _, err := io.ReadFull(conn, ack); err != nil || string(ack) != "ACK1" {
		return fmt.Errorf("对端未确认完整接收（链路丢包或对端中途退出），请重试")
	}
	return nil
}

// ReceiveListener: 接收端监听器
type ReceiveListener struct {
	ln   net.Listener
	port string
}

// PeerInfo: 发现的可发送对端节点
type PeerInfo struct {
	IP   string
	Host string
	Port string
}

// discoverReply: 节点发现应答
type discoverReply struct {
	Host string `json:"host"`
	Port string `json:"port"`
}

// CleanHostname: 清理实例 hostname 里 etf 附加的唯一化后缀（xxx-etf<pid>-<uid> → xxx）
func CleanHostname(h string) string {
	if i := strings.LastIndex(h, "-etf"); i > 0 {
		tail := h[i+4:]
		if len(tail) > 0 && isDigits(tail) {
			return h[:i]
		}
	}
	return h
}

func isDigits(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return len(s) > 0
}

// DiscoverPeers: 找出虚拟网络里运行 etf receive 的可发送节点。
// DLL 模式优先从实例路由表读取节点列表（组网后路由同步需数秒，会自动等待重试），
// 再逐个用发现握手确认对端 receive 在运行；非 DLL 模式回退为扫描 subnet /24。
func DiscoverPeers(subnet, selfIP, port string, logf func(string)) []PeerInfo {
	// 方式一：路由表（DLL 模式，瞬时且精确）
	if len(InstanceInfos()) > 0 {
		var cands []PeerInfo
		for i := 0; i < 6 && len(cands) == 0; i++ {
			if i > 0 {
				time.Sleep(2 * time.Second) // 等路由表同步
			}
			cands = peersFromRoutes(selfIP)
		}
		if len(cands) > 0 {
			if logf != nil {
				logf(fmt.Sprintf("[发现] 网络内共 %d 台设备，正在确认哪些可接收文件...", len(cands)))
			}
			var out []PeerInfo
			// 组网刚完成时转发路径可能未就绪，重试几轮
			for round := 0; round < 3 && len(out) == 0; round++ {
				if round > 0 {
					time.Sleep(3 * time.Second)
				}
				out = nil
				for _, c := range cands {
					if pi, ok := probeDiscoverHandshake(c.IP, port); ok {
						out = append(out, pi)
					}
				}
			}
			sortPeers(out)
			if logf != nil {
				logf(fmt.Sprintf("[发现] 确认完成，%d 台设备可接收文件", len(out)))
			}
			return out
		}
		if logf != nil {
			logf("[发现] 暂未发现其他在线设备")
		}
		return nil
	}

	// 方式二：外部核心模式（如 Mac 的 root core）—— 扫描隔离到子进程。
	// 大量并发 dial 不可达地址会冻结本进程的 Go 网络 runtime（实测 dial 卡死
	// → 扫描协程永久泄漏 → accept 全失效 → GUI 无法接收入站连接），
	// 子进程卡死由上层强杀重来，主进程不受影响。
	if logf != nil {
		logf("[发现] 正在扫描虚拟网内的设备...")
	}
	res := pollPeersExternal(selfIP, port)
	if logf != nil {
		logf(fmt.Sprintf("[发现] 扫描完成，%d 台设备可接收文件", len(res)))
	}
	return res
}

func sortPeers(p []PeerInfo) {
	sort.Slice(p, func(a, b int) bool { return p[a].IP < p[b].IP })
}

// RunScanPeersSub: 子命令入口（__scanpeers）—— 在独立子进程里快扫 /24 并输出
// JSON 设备列表。GUI 主进程通过 pollPeersExternal 调起，扫描卡死时由上层强杀，
// 与 GUI 进程的网络 runtime 完全隔离。
func RunScanPeersSub(args []string) {
	fs := flag.NewFlagSet("__scanpeers", flag.ExitOnError)
	ip := fs.String("ip", "", "本机虚拟 IP")
	port := fs.String("port", "9321", "探测端口")
	_ = fs.Parse(args)
	if *ip == "" {
		os.Exit(2)
	}
	cands := subnetCandidates(*ip)
	var mu sync.Mutex
	var wg sync.WaitGroup
	// 并发与超时与全量扫描一致（实测安全）；大量不可达 dial 时子进程死了就死了，
	// 由上层杀掉重来，不影响 GUI
	sem := make(chan struct{}, 16)
	var out []PeerInfo
	for _, c := range cands {
		c := c
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if pi, ok := probeDiscoverHandshakeTO(c.IP, *port, 1500*time.Millisecond, 2*time.Second); ok {
				mu.Lock()
				out = append(out, pi)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	sortPeers(out)
	b, _ := json.Marshal(out)
	fmt.Println(string(b))
}

// subnetCandidates: 生成 /24 网段内除本机外的全部候选 IP（外部核心模式兜底）
func subnetCandidates(selfIP string) []PeerInfo {
	ip := net.ParseIP(selfIP).To4()
	if ip == nil {
		return nil
	}
	base := binary.BigEndian.Uint32(ip)
	base &^= 0xff
	self := binary.BigEndian.Uint32(ip)
	var out []PeerInfo
	for i := uint32(1); i <= 254; i++ {
		idx := base | i
		if idx == self {
			continue
		}
		ipb := make(net.IP, 4)
		binary.BigEndian.PutUint32(ipb, idx)
		out = append(out, PeerInfo{IP: ipb.String()})
	}
	return out
}

// PollPeers: 周期性轻量发现设备（GUI 定时刷新用，与全量扫描 DiscoverPeers 相比）。
//   - DLL 模式：直接读实例路由表拿候选（瞬时），不等待路由同步重试；
//   - 外部核心模式：经子进程快扫 /24 —— 大量并发 dial 不可达地址会冻结本进程的
//     Go 网络 runtime（实测：dial 卡死→扫描协程永久泄漏→accept 全部失效→
//     GUI 完全无法接收入站连接），因此扫描隔离在短命子进程里，卡死就杀。
//
// 返回确认在线的设备列表。适合每 30 秒调用一次。
func PollPeers(selfIP, port string) []PeerInfo {
	if len(InstanceInfos()) > 0 {
		// DLL 模式：候选来自路由表，通常只有几台，进程内握手无风险
		cands := peersFromRoutes(selfIP)
		var out []PeerInfo
		for _, c := range cands {
			if pi, ok := probeDiscoverHandshakeFast(c.IP, port); ok {
				out = append(out, pi)
			}
		}
		sortPeers(out)
		return out
	}
	return pollPeersExternal(selfIP, port)
}

// pollPeersExternal: 在子进程里跑 /24 快扫，主进程与扫描完全隔离。
// 子进程卡死（utun 写队列堵塞等原因）时强杀重来，GUI 不受影响。
func pollPeersExternal(selfIP, port string) []PeerInfo {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "__scanpeers", "--ip", selfIP, "--port", port)
	out, err := cmd.Output()
	if ctx.Err() == context.DeadlineExceeded {
		return nil
	}
	if err != nil {
		return nil
	}
	var res []PeerInfo
	if json.Unmarshal(out, &res) != nil {
		return nil
	}
	return res
}

// isLocalIP: 判断 IP 是否属于本机任一网卡（含所有虚拟网卡）。
// 本机可能同时存在多个 etf/easytier 虚拟网卡，各自拿到不同虚拟 IP；
// 若候选 IP 是本机地址，连它必然命中本机的 0.0.0.0 监听（即自己），需排除。
func isLocalIP(cand string) bool {
	target := net.ParseIP(cand)
	if target == nil {
		return false
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.Equal(target) {
			return true
		}
	}
	return false
}

// probeDiscoverHandshake: 对单个候选节点做发现握手，确认 etf receive 在运行
func probeDiscoverHandshake(cand, port string) (PeerInfo, bool) {
	return probeDiscoverHandshakeTO(cand, port, 3*time.Second, 2*time.Second)
}

// probeDiscoverHandshakeFast: 短超时版，供周期轮询使用。
// 虚拟网内在线设备握手往返通常 <100ms；离线候选越快跳过越好，
// 否则一轮轮询会被大量不存在的 IP 拖长数秒。
func probeDiscoverHandshakeFast(cand, port string) (PeerInfo, bool) {
	return probeDiscoverHandshakeTO(cand, port, 800*time.Millisecond, 1*time.Second)
}

func probeDiscoverHandshakeTO(cand, port string, dialTO, respTO time.Duration) (PeerInfo, bool) {
	// 候选是本机的某个虚拟 IP → 连它只会命中自己，直接跳过
	if isLocalIP(cand) {
		return PeerInfo{}, false
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(cand, port), dialTO)
	if err != nil {
		return PeerInfo{}, false
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(respTO))
	hb, _ := json.Marshal(header{Op: "discover"})
	w := bufio.NewWriter(conn)
	w.WriteString(magic)
	binary.Write(w, binary.BigEndian, uint32(len(hb)))
	w.Write(hb)
	if w.Flush() != nil {
		return PeerInfo{}, false
	}
	// 应答带 magic 前缀，先读 magic 再读长度
	m := make([]byte, 4)
	if _, err := io.ReadFull(conn, m); err != nil || string(m) != magic {
		return PeerInfo{}, false
	}
	var rlen uint32
	if err := binary.Read(conn, binary.BigEndian, &rlen); err != nil || rlen > 4096 {
		return PeerInfo{}, false
	}
	rb := make([]byte, rlen)
	if _, err := io.ReadFull(conn, rb); err != nil {
		return PeerInfo{}, false
	}
	var rep discoverReply
	if json.Unmarshal(rb, &rep) != nil {
		return PeerInfo{}, false
	}
	// 排除「自己」：本机可能有多个虚拟网卡（如另装了 EasyTier GUI 占用了 .1），
	// 或本机监听 0.0.0.0:port 导致连某个虚拟 IP 时命中自己。此时握手应答的主机名
	// 就是本机名，必须剔除，否则设备列表里会显示自己（IP 却是对端的，造成困惑）。
	selfHost, _ := os.Hostname()
	if rep.Host != "" && CleanHostname(rep.Host) == CleanHostname(selfHost) {
		return PeerInfo{}, false
	}
	return PeerInfo{IP: cand, Host: rep.Host, Port: rep.Port}, true
}

// 活动监听：StartReceiver 幂等——同端口已有监听时直接复用。
// 否则并发调用（自动连接、共享恢复、剪贴板恢复、发送前校验都会走 ensureNet）
// 会各自去 listen 同一个端口，后到的全部失败并刷屏「端口被占用」。
var (
	activeReceiver     *ReceiveListener
	activeReceiverPort string
)

// StartReceiver: 监听端口等待文件，收到后保存到 outDir（自动创建），事件通过 onEvent 输出（可为 nil）。
// 同端口已有监听时直接返回现有监听（幂等），不会重复 listen。
func StartReceiver(port, outDir string, onEvent func(msg string)) (*ReceiveListener, error) {
	receiverStartMu.Lock()
	defer receiverStartMu.Unlock()
	if activeReceiver != nil && activeReceiverPort == port {
		return activeReceiver, nil
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", ":"+port)
	if err != nil {
		// 端口被占（典型：升级前的残留实例尚未退出）时自动重试，
		// 避免本机接收"隐形"导致对方设备发现不到这台机器。
		lastErr := err
		for i := 0; i < 3; i++ {
			if onEvent != nil {
				onEvent(fmt.Sprintf("[接收] 端口 %s 被占用（%v），2 秒后重试…", port, lastErr))
			}
			time.Sleep(2 * time.Second)
			ln, err = net.Listen("tcp", ":"+port)
			if err == nil {
				lastErr = nil
				break
			}
			lastErr = err
		}
		if lastErr != nil {
			return nil, lastErr
		}
	}
	rl := &ReceiveListener{ln: ln, port: port}
	activeReceiver = rl
	activeReceiverPort = port
	say := func(format string, a ...any) {
		if onEvent != nil {
			onEvent(fmt.Sprintf(format, a...))
		}
	}
	go func() {
		defer RecoverPanic("acceptLoop")
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleConn(conn, outDir, say)
		}
	}()
	return rl, nil
}

// Stop: 关闭监听
func (rl *ReceiveListener) Stop() {
	if rl.ln != nil {
		rl.ln.Close()
	}
	receiverStartMu.Lock()
	if activeReceiver == rl {
		activeReceiver = nil
		activeReceiverPort = ""
	}
	receiverStartMu.Unlock()
}

// Addr: 监听地址
func (rl *ReceiveListener) Addr() string { return rl.ln.Addr().String() }

func handleConn(conn net.Conn, outDir string, say func(string, ...any)) {
	defer RecoverPanic("handleConn")
	defer conn.Close()
	remote := conn.RemoteAddr().String()
	conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	br := bufio.NewReader(conn)

	m := make([]byte, 4)
	if _, err := io.ReadFull(br, m); err != nil || string(m) != magic {
		return
	}
	var hlen uint32
	if err := binary.Read(br, binary.BigEndian, &hlen); err != nil {
		return
	}
	if hlen == 0 || hlen > maxHeader {
		return
	}
	if hlen > 1<<20 {
		select {
		case largeHeaders <- struct{}{}:
			defer func() { <-largeHeaders }()
		default:
			return
		}
	}
	hb := make([]byte, hlen)
	if _, err := io.ReadFull(br, hb); err != nil {
		return
	}
	conn.SetReadDeadline(time.Time{})
	var h header
	if err := json.Unmarshal(hb, &h); err != nil {
		return
	}

	// 剪贴板同步：收到后写入本机剪贴板并关闭（不回 ACK，fire-and-forget）
	if h.Op == "clip" && h.Clip != nil {
		handleClipReceived(h.Clip)
		return
	}

	if h.Op == "clip-files-v2" {
		if cs := gClipSync.Load(); cs != nil {
			if e := cs.receiveFilesClip(conn, br, h.Files); e != nil {
				cs.say("[剪贴板] 文件接收失败：" + e.Error())
			}
		}
		return
	}
	if h.Op == "capacity" {
		cap, err := GetDiskCapacity(outDir)
		if err != nil {
			return
		}
		rb, err := json.Marshal(cap)
		if err != nil {
			return
		}
		w := bufio.NewWriter(conn)
		w.WriteString(magic)
		binary.Write(w, binary.BigEndian, uint32(len(rb)))
		w.Write(rb)
		w.Flush()
		return
	}

	// 节点发现握手：应答主机名后关闭
	if h.Op == "discover" {
		host, _ := os.Hostname()
		port := "9321"
		if _, p, err := net.SplitHostPort(conn.LocalAddr().String()); err == nil {
			port = p
		}
		rb, _ := json.Marshal(discoverReply{Host: host, Port: port})
		w := bufio.NewWriter(conn)
		w.WriteString(magic)
		binary.Write(w, binary.BigEndian, uint32(len(rb)))
		w.Write(rb)
		w.Flush()
		return
	}

	var total int64
	for _, f := range h.Files {
		total += f.Size
	}
	if h.Op != "send" {
		return
	}
	if cap, err := GetDiskCapacity(outDir); err == nil && total >= 0 && uint64(total) > cap.Available {
		say("[接收] 空间不足：需要 %s，可用 %s", Human(total), Human(int64(cap.Available)))
		return
	}
	say("[接收] 来自 %s：共 %d 个文件，%s", remote, len(h.Files), Human(total))

	for _, f := range h.Files {
		if err := recvFile(br, outDir, f, say); err != nil {
			say("[接收] 失败: %s %v", f.Name, err)
			return
		}
	}
	// 回 ACK：发送端收到后才确认完成（保证端到端完整性）。
	// 虚拟链路可能丢包，连续多发几次，发送端收到第一份即成功。
	for i := 0; i < 5; i++ {
		if _, err := conn.Write([]byte("ACK1")); err != nil {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	say("[接收] 全部完成 ✔")
}

func recvFile(r io.Reader, outDir string, f fileInfo, say func(string, ...any)) error {
	name := filepath.Base(strings.ReplaceAll(f.Name, "\\", "/")) // 防路径穿越
	dst := uniquePath(filepath.Join(outDir, name))
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	var done int64
	buf := make([]byte, 1<<20)
	// All files share one stream. Leave bytes belonging to the next file
	// in the buffered reader, even if they arrived in the same TCP packet.
	for done < f.Size {
		n, err := r.Read(buf[:min(int64(len(buf)), f.Size-done)])
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				return werr
			}
			done += int64(n)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if done < f.Size {
		return fmt.Errorf("传输不完整: 实收 %d/%d 字节（链路丢包，请重试）", done, f.Size)
	}
	out.Sync()
	say("[接收] %s（%s）← %s", name, Human(f.Size), dst)
	return nil
}

func uniquePath(p string) string {
	if _, err := os.Stat(p); os.IsNotExist(err) {
		return p
	}
	for i := 1; ; i++ {
		ext := filepath.Ext(p)
		np := fmt.Sprintf("%s(%d)%s", strings.TrimSuffix(p, ext), i, ext)
		if _, err := os.Stat(np); os.IsNotExist(err) {
			return np
		}
	}
}

// NormalizeTo: 地址标准化，缺端口补默认 9321
func NormalizeTo(addr string) string {
	addr = strings.TrimPrefix(addr, "tcp://")
	if !strings.Contains(addr, ":") {
		return addr + ":9321"
	}
	return addr
}

// Human: 人类可读大小
func Human(n int64) string {
	const k = 1024
	switch {
	case n >= k*k*k:
		return fmt.Sprintf("%.2fGB", float64(n)/k/k/k)
	case n >= k*k:
		return fmt.Sprintf("%.2fMB", float64(n)/k/k)
	case n >= k:
		return fmt.Sprintf("%.1fKB", float64(n)/k)
	}
	return fmt.Sprintf("%dB", n)
}

// DebugProbe: 临时诊断入口（tmp-probe 用），返回握手应答原文
func DebugProbe(cand, port string) (PeerInfo, bool) {
	return probeDiscoverHandshakeTO(cand, port, 3*time.Second, 2*time.Second)
}

// QueryReceiveCapacity queries the destination of file transfers.
func QueryReceiveCapacity(addr string) (DiskCapacity, error) {
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return DiskCapacity{}, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(3 * time.Second))
	hb, _ := json.Marshal(header{Op: "capacity"})
	if _, err = io.WriteString(conn, magic); err != nil {
		return DiskCapacity{}, err
	}
	if err = binary.Write(conn, binary.BigEndian, uint32(len(hb))); err != nil {
		return DiskCapacity{}, err
	}
	if _, err = conn.Write(hb); err != nil {
		return DiskCapacity{}, err
	}
	var prefix [4]byte
	if _, err = io.ReadFull(conn, prefix[:]); err != nil {
		return DiskCapacity{}, err
	}
	if string(prefix[:]) != magic {
		return DiskCapacity{}, fmt.Errorf("invalid capacity response")
	}
	var n uint32
	if err = binary.Read(conn, binary.BigEndian, &n); err != nil {
		return DiskCapacity{}, err
	}
	if n > 4096 {
		return DiskCapacity{}, fmt.Errorf("capacity response too large")
	}
	b := make([]byte, n)
	if _, err = io.ReadFull(conn, b); err != nil {
		return DiskCapacity{}, err
	}
	var cap DiskCapacity
	err = json.Unmarshal(b, &cap)
	return cap, err
}
