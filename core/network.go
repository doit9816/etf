package core

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// 内置免费共享节点（社区维护，来自 EasyTier 官方 Discussion #1848 等来源），
// 启动时自动测速筛选，也可用 --nodes / GUI 中追加
var BuiltinNodes = []string{
	"tcp://39.108.52.138:11010",          // 社区共享（阿里云）
	"tcp://8.148.29.206:11010",           // 社区共享（阿里云）
	"tcp://et-hk.clickor.click:11010",    // 香港中转
	"tcp://us01.225284.xyz:11010",        // 美国大带宽
	"tcp://easytier-us.slarker.me:11010", // slarker 自建
	"tcp://sh.vomiku.com:7910",           // qt-easy-tier 项目收集
	"tcp://boi.de5.net:11010",            // qt-easy-tier 项目收集
	"tcp://c.oee.icu:60006",              // qt-easy-tier 项目收集
	"tcp://easytier.weiai.org.cn:11010",  // qt-easy-tier 项目收集
	"tcp://154.9.255.133:11010",          // qt-easy-tier 项目收集
}

type nodeLat struct {
	Addr string
	Ms   float64 // -1 表示不通
}

// exeDir: 主程序所在目录（内置核心查找位置）
func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(exe)
}

// findBundledBin: 查找程序目录下的内置核心（优先中性名 etfnet-*，兼容原名）
func findBundledBin(names ...string) (string, bool) {
	dir := exeDir()
	if dir == "" {
		return "", false
	}
	for _, n := range names {
		p := filepath.Join(dir, n)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, true
		}
	}
	return "", false
}

func easytierCoreBin() string {
	if runtime.GOOS == "windows" {
		if p, ok := findBundledBin("etfnet-core.exe", "easytier-core.exe"); ok {
			return p
		}
		return "easytier-core.exe"
	}
	if p, ok := findBundledBin("etfnet-core", "easytier-core"); ok {
		return p
	}
	return "easytier-core"
}

func easytierCliBin() string {
	if runtime.GOOS == "windows" {
		if p, ok := findBundledBin("etfnet-cli.exe", "easytier-cli.exe"); ok {
			return p
		}
		return "easytier-cli.exe"
	}
	if p, ok := findBundledBin("etfnet-cli", "easytier-cli"); ok {
		return p
	}
	return "easytier-cli"
}

/* ---------------- 节点测速 ---------------- */

func probeNode(addr string, timeout time.Duration) nodeLat {
	host, port, err := parseNodeAddr(addr)
	if err != nil {
		return nodeLat{addr, -1}
	}
	start := time.Now()
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), timeout)
	if err != nil {
		return nodeLat{addr, -1}
	}
	conn.Close()
	return nodeLat{addr, float64(time.Since(start).Microseconds()) / 1000.0}
}

func parseNodeAddr(addr string) (host, port string, err error) {
	addr = strings.TrimPrefix(addr, "tcp://")
	addr = strings.TrimPrefix(addr, "udp://")
	return net.SplitHostPort(addr)
}

// 并发探测所有候选节点，按延迟排序（不通的排最后）
func probeNodes(nodes []string) []nodeLat {
	results := make([]nodeLat, len(nodes))
	var wg sync.WaitGroup
	for i, n := range nodes {
		wg.Add(1)
		go func(i int, n string) {
			defer wg.Done()
			results[i] = probeNode(n, 3*time.Second)
		}(i, n)
	}
	wg.Wait()
	sort.Slice(results, func(a, b int) bool {
		if results[a].Ms < 0 {
			return false
		}
		if results[b].Ms < 0 {
			return true
		}
		return results[a].Ms < results[b].Ms
	})
	return results
}

// ProbeNodes: 对外暴露的节点测速（CLI probe / GUI 均可用）
func ProbeNodes(nodes []string) []NodeLat {
	r := probeNodes(nodes)
	out := make([]NodeLat, len(r))
	for i, n := range r {
		out[i] = NodeLat(n)
	}
	return out
}

// NodeLat: 节点测速结果
type NodeLat struct {
	Addr string
	Ms   float64
}

/* ---------------- 组网控制 ---------------- */

func easytierRunning() bool {
	return cliCmd("node").Run() == nil
}

// cliCmd: 调 etfnet-cli 且不弹控制台窗口（GUI 里调用时黑窗口会闪一下）
func cliCmd(args ...string) *exec.Cmd {
	cmd := exec.Command(easytierCliBin(), args...)
	cmd.SysProcAttr = hideWindowAttr()
	return cmd
}

var vipRe = regexp.MustCompile(`Virtual IP[^0-9]*([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+)`)

func getVirtualIP() string {
	out, err := cliCmd("node").Output()
	if err != nil {
		return ""
	}
	m := vipRe.FindStringSubmatch(string(out))
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// EnsureNetwork: 若 easytier 未运行，自动测速筛选节点并组网，返回本机虚拟 IP。
// 优先使用 easytier_ffi.dll 进程内组网（无需外部 exe），否则拉起 easytier-core 子进程。
// 组网/接收端口的进程内互斥：GUI 启动时自动恢复、点连接、点共享可能并发
// 调用，若不串行化，多个 goroutine 会同时通过"未运行"检查并各自启动实例，
// 造成 11010/9321 端口重复占用、重复组网（表现为卡住/"正忙"）。
var (
	netEnsureMu     sync.Mutex
	receiverStartMu sync.Mutex
	coreProc        *exec.Cmd // 备用核心子进程句柄，供 StopNetwork 断开
)

// currentNetName: 本进程最近一次组网用的连接码（进程内实例 / 备用子进程 / launchd 托管）。
// 改码后靠它判断"正在跑的核心是不是旧码"，决定是复用还是停掉重连。
var currentNetName string

var netNameArgRe = regexp.MustCompile(`--network-name[= ]+("[^"]*"|'[^']*'|\S+)`)

// parseNetworkNameArg: 从核心命令行里解析 --network-name 的值
func parseNetworkNameArg(s string) string {
	m := netNameArgRe.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	return strings.Trim(m[1], `"'`)
}

// scanCoreNetworkName: 扫描系统进程，找正在运行的组网核心用的连接码。
// 探测不到返回空串（调用方按"未知"处理，不误判为码变更）。
func scanCoreNetworkName() string {
	var out string
	var err error
	if runtime.GOOS == "windows" {
		out, err = runCmd("wmic", "process", "where",
			"name='etfnet-core.exe' or name='easytier-core.exe'", "get", "commandline")
		if err != nil || strings.TrimSpace(out) == "" {
			// 新版 Windows 已移除 wmic，退回 PowerShell
			out, err = runCmd("powershell", "-NoProfile", "-Command",
				"Get-CimInstance Win32_Process -Filter \"Name='etfnet-core.exe' or Name='easytier-core.exe'\" | Select-Object -ExpandProperty CommandLine")
		}
	} else {
		out, err = runCmd("ps", "-Ao", "args")
	}
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		if !strings.Contains(line, "etfnet-core") && !strings.Contains(line, "easytier-core") {
			continue
		}
		if v := parseNetworkNameArg(line); v != "" {
			return v
		}
	}
	return ""
}

// probeRunningNetworkName: 当前正在跑的组网核心用的连接码；探测不到返回空串
func probeRunningNetworkName() string {
	if currentNetName != "" {
		return currentNetName
	}
	return scanCoreNetworkName()
}

// killExternalCore: 结束外部启动的组网核心进程。
// 改连接码后必须停掉旧核心，否则会继续待在旧网络里——表现为
// 「界面码已改、实际还是旧码 / 看不到对方设备」。
func killExternalCore() {
	if runtime.GOOS == "windows" {
		_, _ = runCmd("taskkill", "/F", "/IM", "etfnet-core.exe")
		_, _ = runCmd("taskkill", "/F", "/IM", "easytier-core.exe")
		return
	}
	_, _ = runCmd("pkill", "-f", "etfnet-core")
	_, _ = runCmd("pkill", "-f", "easytier-core")
}

// 日志通过 logf 回调输出（可为 nil，等效打印到 stdout）。
func EnsureNetwork(name, secret string, customNodes []string, top int, staticVIP string, logf func(string)) (string, error) {
	return ensureNetwork(name, secret, customNodes, top, staticVIP, logf, nil, startViaDLL)
}

type dllStarter func(name, secret string, peers []string, vip string) (string, error)

func preferReachable(ranked []nodeLat, preferred []string) {
	if len(preferred) == 0 {
		return
	}
	priority := func(n nodeLat) bool { return n.Ms >= 0 && slices.Contains(preferred, n.Addr) }
	sort.SliceStable(ranked, func(i, j int) bool {
		return priority(ranked[i]) && !priority(ranked[j])
	})
}

func ensureNetwork(name, secret string, customNodes []string, top int, staticVIP string, logf func(string), preferred []string, startDLL dllStarter) (string, error) {
	netEnsureMu.Lock()
	defer netEnsureMu.Unlock()

	say := func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		if logf != nil {
			logf(msg)
		} else {
			fmt.Println(msg)
		}
	}

	// 已有核心在跑：连接码一致就直接复用；码变了必须停掉旧核心重新组网，
	// 否则会继续待在旧网络里——表现为「界面码已改、实际还是旧码」。
	if easytierRunning() || ffiInstanceAlive() {
		cur := probeRunningNetworkName()
		if cur == "" || cur == name {
			// 取地址要两条路都试：外部核心模式查 etfnet-cli node，
			// 纯进程内（FFI）模式安装目录里没有 cli，只能从实例信息里取。
			vip := getVirtualIP()
			if vip == "" {
				vip = ffiVirtualIP()
			}
			if vip != "" {
				say("[网络] 检测到连接服务已在运行，本机地址: %s", vip)
				currentNetName = name
				return vip, nil
			}
			// 取不到地址绝不能当成功返回：上层会以为已连接却拿不到 VIP，
			// 于是反复重跑组网，接收端口被自己重复监听（9321 占用刷屏）。
			// 实例可能只是还没分配到 IP，先等一小会儿，仍拿不到就停掉重来。
			say("[网络] 连接服务在运行但暂时取不到本机地址，等待中…")
			for i := 0; i < 10; i++ {
				time.Sleep(time.Second)
				if vip = getVirtualIP(); vip == "" {
					vip = ffiVirtualIP()
				}
				if vip != "" {
					say("[网络] 本机地址: %s", vip)
					currentNetName = name
					return vip, nil
				}
			}
			say("[网络] 仍取不到本机地址，正在重启组网服务…")
			stopNetworkLocked(say)
			killExternalCore()
			for i := 0; i < 20; i++ {
				if !easytierRunning() && !ffiInstanceAlive() {
					break
				}
				time.Sleep(500 * time.Millisecond)
			}
		} else {
			say("[网络] 连接码已变更（%s → %s），正在断开旧网络并重新组网…", cur, name)
			stopNetworkLocked(say)
			killExternalCore()
			// 等旧核心真正退出，避免新实例与旧实例抢端口/虚拟网卡
			for i := 0; i < 20; i++ {
				if !easytierRunning() && !ffiInstanceAlive() {
					break
				}
				time.Sleep(500 * time.Millisecond)
			}
		}
	}

	// 合并候选节点（自定义优先、去重）
	seen := map[string]bool{}
	var uniq []string
	for _, c := range append(append([]string{}, customNodes...), BuiltinNodes...) {
		if !seen[c] {
			seen[c] = true
			uniq = append(uniq, c)
		}
	}

	if len(preferred) > 0 {
		say("[网络] 正在检测优先线路和备用线路…")
	} else {
		say("[网络] 正在连接服务器（自动测速选取最优线路）...")
	}
	ranked := probeNodes(uniq)
	preferReachable(ranked, preferred)
	var best []string
	for _, r := range ranked {
		if r.Ms >= 0 {
			best = append(best, fmt.Sprintf("%.0fms", r.Ms))
		}
	}
	if len(best) > 0 && logf == nil {
		// CLI 模式保留明细输出，便于排查
		for _, r := range ranked {
			if r.Ms < 0 {
				say("  %-45s 不通", r.Addr)
			} else {
				say("  %-45s %.0f ms", r.Addr, r.Ms)
			}
		}
	}

	var picked []string
	for _, r := range ranked {
		if r.Ms >= 0 {
			picked = append(picked, r.Addr)
			if len(picked) >= top {
				break
			}
		}
	}
	if len(picked) == 0 {
		return "", fmt.Errorf("所有服务器均不可达，请检查本机网络后重试")
	}
	say("[网络] 已选用 %d 条线路（延迟: %s）", len(picked), strings.Join(best[:minInt(len(best), 3)], ", "))

	// macOS 非 root：GUI 必须以登录用户身份运行——TCC 权限（屏幕录制、读取
	// 受保护目录、Finder 显示）都按登录用户计算，root 进程会被系统静默拒绝，
	// 表现为录屏黑屏、共享目录读不到（PROPFIND 空响应、对端挂载报「找不到
	// 网络路径」）、挂载卷不进侧边栏。创建虚拟网卡需要 root，因此弹一次系统
	// 授权，由 root 常驻组网核心（launchd 托管），GUI 轮询等待就绪后直接复用。
	if runtime.GOOS == "darwin" && os.Geteuid() != 0 {
		if _, err := exec.LookPath(easytierCoreBin()); err != nil {
			return "", fmt.Errorf("未找到核心组件 etfnet-core，请确认程序文件完整")
		}
		vip, err := spawnPrivilegedCore(name, secret, picked, say)
		if err != nil {
			return "", err
		}
		currentNetName = name
		say("[网络] 连接成功，本机地址: %s", vip)
		return vip, nil
	}

	// 方式一：easytier_ffi.dll 进程内组网（优先）
	dllErr := loadFfi()
	if dllErr == nil {
		var vip string
		vip, dllErr = startDLL(name, secret, picked, staticVIP)
		if dllErr == nil {
			currentNetName = name
			say("[网络] 连接成功，本机地址: %s", vip)
			return vip, nil
		}
		if errors.Is(dllErr, context.Canceled) {
			return "", dllErr
		}
	}
	// The Windows installer normally ships just the DLL. Preserve its actual
	// failure instead of replacing it with an unrelated PATH lookup error.
	if _, err := exec.LookPath(easytierCoreBin()); err != nil {
		return "", fmt.Errorf("内置组网失败: %w", dllErr)
	}
	say("[网络] 内置连接方式失败，改用备用方式: %v", dllErr)

	args := []string{"-d", "--network-name", name, "--network-secret", secret}
	for _, p := range picked {
		args = append(args, "-p", p)
	}
	cmd := exec.Command(easytierCoreBin(), args...)
	cmd.SysProcAttr = hideWindowAttr()
	logfFile, err := os.Create("etf.log")
	if err == nil {
		cmd.Stdout, cmd.Stderr = logfFile, logfFile
		defer logfFile.Close()
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("启动连接服务失败: %v", err)
	}
	coreProc = cmd
	say("[网络] 连接服务已启动（pid %d）", cmd.Process.Pid)

	say("[网络] 等待网络就绪...")
	for i := 0; i < 30; i++ {
		if vip := getVirtualIP(); vip != "" {
			currentNetName = name
			say("[网络] 连接成功，本机地址: %s", vip)
			return vip, nil
		}
		time.Sleep(2 * time.Second)
	}
	return "", fmt.Errorf("连接超时，请查看 etf.log（常见原因：需管理员权限 / 账号冲突 / 防火墙拦截）")
}

// StopNetwork: 断开网络连接，停止进程内组网实例与备用核心子进程。
// 供界面「连接」按钮在已连接时切到「停止」后调用；可重复调用，内部幂等。
func StopNetwork(logf func(string)) {
	netEnsureMu.Lock()
	defer netEnsureMu.Unlock()
	say := func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		if logf != nil {
			logf(msg)
		} else {
			fmt.Println(msg)
		}
	}
	stopNetworkLocked(say)
}

// stopNetworkLocked: 实际停止逻辑。调用方必须已持有 netEnsureMu
// （EnsureNetwork 改码重连时会在锁内直接调用，避免重复加锁死锁）。
func stopNetworkLocked(say func(string, ...any)) {
	// 1) 进程内 DLL/DYLIB 实例
	StopDLLInstance()

	// 2) 备用核心子进程
	if coreProc != nil {
		if coreProc.Process != nil {
			say("[网络] 正在停止连接服务（pid %d）…", coreProc.Process.Pid)
			_ = coreProc.Process.Kill()
			_, _ = coreProc.Process.Wait()
		}
		coreProc = nil
	}

	// 3) launchd 托管的常驻核心（macOS 非 root 场景）：普通权限无法移除 root
	//    服务，静默尝试一次，核心仍在则如实提示（常驻不影响下次直接复用）
	if runtime.GOOS == "darwin" && os.Geteuid() != 0 {
		_, _ = runCmd("launchctl", "remove", "com.doit9816.etf.core")
		if easytierRunning() {
			say("[网络] 组网核心由系统托管仍常驻（普通权限无法停止），不影响下次连接")
		}
	}

	// 4) 清空实例名与连接码，避免下次连接误删旧实例 / 误判码一致
	currentInstName = ""
	currentNetName = ""
	say("[网络] 已断开连接")
}

func instanceDeviceName() string { return fmt.Sprintf("etf%x", os.Getpid()%0xffffff) }

// buildInstanceToml: 生成进程内组网用的 TOML 配置
func buildInstanceToml(name, secret string, peers []string, vip string) string {
	host, _ := os.Hostname()
	uid := fmt.Sprintf("%d-%04x", os.Getpid(), time.Now().UnixNano()&0xffff)
	instName := "etf-" + uid
	currentInstName = instName
	var toml strings.Builder
	fmt.Fprintf(&toml, "instance_name = %q\n", instName)
	fmt.Fprintf(&toml, "hostname = %q\n", host+"-etf"+uid) // 唯一化，避免同机多实例 DHCP 身份冲突
	if vip != "" {
		if !strings.Contains(vip, "/") {
			vip += "/24" // 未带掩码时默认 /24
		}
		toml.WriteString("dhcp = false\n")
		fmt.Fprintf(&toml, "ipv4 = %q\n", vip)
	} else {
		toml.WriteString("dhcp = true\n")
	}
	toml.WriteString("listeners = []\n") // 避免与机器上其他实例端口冲突
	// 每个实例独立 TUN 网卡名，避免与同机其他 EasyTier 实例（官方 easytier-gui 等）的 et_1 冲突
	fmt.Fprintf(&toml, "\n[flags]\ndev_name = %q\n", instanceDeviceName())
	fmt.Fprintf(&toml, "\n[network_identity]\nnetwork_name = %q\nnetwork_secret = %q\n", name, secret)
	for _, p := range peers {
		fmt.Fprintf(&toml, "\n[[peer]]\nuri = %q\n", p)
	}
	return toml.String()
}

// currentInstName: 当前进程内实例名（供 stopViaDLL 使用）
var currentInstName string

// spawnPrivilegedCore: macOS 非 root 场景下，弹一次系统授权，由 root 用
// launchctl 托管常驻 etfnet-core（创建虚拟网卡需要 root），GUI 轮询等待
// 核心就绪（etfnet-cli 查到 Virtual IP）后返回虚拟 IP。
// helper 走 /tmp + launchctl submit：osascript 的提权 shell 退出会杀掉它
// 创建的整个进程组，nohup 会报 "can't detach from console"，launchd 托管
// 可脱离该进程组稳定常驻（此前 GUI 冷启动已验证）。
func spawnPrivilegedCore(name, secret string, picked []string, say func(string, ...any)) (string, error) {
	coreBin := easytierCoreBin()
	helper := filepath.Join(os.TempDir(), "etf-core-helper.sh")
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	// 旧核心可能由系统域 launchd 托管（root 常驻），普通权限停不掉。
	// remove 只能清当前域，bootout system/ 兜底清系统域，两条都试。
	b.WriteString("launchctl remove com.doit9816.etf.core 2>/dev/null || true\n")
	b.WriteString("launchctl bootout system/com.doit9816.etf.core 2>/dev/null || true\n")
	b.WriteString("sleep 1\n")
	args := []string{"launchctl", "submit", "-l", "com.doit9816.etf.core", "--",
		shquote(coreBin), "-d",
		"--network-name", shquote(name),
		"--network-secret", shquote(secret)}
	for _, p := range picked {
		args = append(args, "-p", shquote(p))
	}
	// 核心日志落 /tmp（root 进程写用户目录会留下 root 属主文件）
	b.WriteString(strings.Join(args, " ") + " >/tmp/etfnet-core.log 2>&1\n")
	if err := os.WriteFile(helper, []byte(b.String()), 0755); err != nil {
		return "", fmt.Errorf("写入授权脚本失败: %v", err)
	}
	defer os.Remove(helper)

	// 旧核心还在跑（root 常驻，普通权限停不掉）时先说清楚，避免用户以为没生效
	if cur := scanCoreNetworkName(); cur != "" && cur != name {
		say("[网络] 检测到旧的组网核心（连接码 %s）由系统托管常驻，需在授权弹窗中输入管理员密码才能替换", cur)
	}
	say("[网络] 创建虚拟网卡需要管理员权限，请在弹窗中输入密码（仅此一次）…")
	out, err := runCmd("osascript", "-e",
		fmt.Sprintf("do shell script %s with administrator privileges", asquote(helper)))
	if err != nil {
		// 原始输出必须落日志：此前失败原因只进状态栏，排查时完全看不到
		say("[网络] 授权未通过，osascript 返回: %v；输出: %s", err, out)
		if strings.Contains(out, "-128") || strings.Contains(out, "User canceled") {
			return "", fmt.Errorf("已取消授权，无法创建虚拟网卡（弹窗中点了「取消」或未输入密码）")
		}
		return "", fmt.Errorf("未获授权，无法创建虚拟网卡: %s", tailLine(out))
	}
	say("[网络] 连接服务已交由系统托管启动，等待网络就绪…")
	for i := 0; i < 45; i++ {
		if vip := getVirtualIP(); vip != "" {
			// 必须确认跑的是新码：旧核心没被替换掉时 etfnet-cli 照样能查到它的 VIP，
			// 直接当成功会让界面显示新码、实际仍连在旧网络上。
			if cur := scanCoreNetworkName(); cur != "" && cur != name {
				say("[网络] 旧核心（连接码 %s）仍在运行，新核心未能接管", cur)
				return "", fmt.Errorf("旧连接码（%s）的核心仍在运行，未能被替换；请在授权弹窗中输入管理员密码", cur)
			}
			return vip, nil
		}
		time.Sleep(2 * time.Second)
	}
	return "", fmt.Errorf("连接超时（核心已启动但未就绪），请稍后重试；详情见 /tmp/etfnet-core.log")
}

// shquote: POSIX 单引号转义，防网络名/秘钥/节点里的空格与特殊字符截断命令
func shquote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// asquote: AppleScript 字符串字面量。
// AppleScript 只认双引号字符串，单引号会被当成裸标识符，
// 写成 do shell script '/path' 会直接 syntax error (-2741)，
// 授权弹窗根本不会弹出来（此前 Mac「点击连接失败」的真正原因）。
func asquote(s string) string {
	r := strings.ReplaceAll(s, `\`, `\\`)
	r = strings.ReplaceAll(r, `"`, `\"`)
	r = strings.ReplaceAll(r, "\n", " ")
	return `"` + r + `"`
}

// minInt: 取较小值
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// orDash: 空值占位
func orDash(s string) string {
	if s == "" {
		return "（未知）"
	}
	return s
}

// SplitNodeList: 解析节点列表参数 "host:port,host2:port"
func SplitNodeList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if !strings.Contains(p, "://") {
			if _, _, err := parseNodeAddr(p); err == nil {
				p = "tcp://" + p
			}
		}
		out = append(out, p)
	}
	return out
}
