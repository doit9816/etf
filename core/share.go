// core/share.go - 网络磁盘共享（WebDAV）：把本地目录发布到虚拟网，
// 供远端挂载为本地磁盘。GUI 与 CLI 共用。
package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/net/webdav"
)

// ShareServer: 一个运行中的磁盘共享服务
type ShareServer struct {
	listener net.Listener
	srv      *http.Server
	Addr     string // 实际监听地址 http://vip:port
	Dir      string
}

// StartShare: 发布本地目录为 WebDAV 共享。
//
//	vip:      本机虚拟 IP（空则监听所有网卡，不推荐）
//	port:     监听端口，如 "9323"
//	dir:      要共享的本地目录
//	password: 访问密码（挂载端用户名固定 etf）
//	readonly: true 时禁止远端写入/删除
func StartShare(vip, port, dir, password string, readonly bool, logf func(string, ...any)) (*ShareServer, error) {
	say := func(f string, a ...any) {
		if logf != nil {
			logf(f, a...)
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		return nil, fmt.Errorf("共享目录不存在或不是目录: %s", abs)
	}
	// 预检目录可读：macOS 上进程无磁盘权限（TCC/完全磁盘访问拦截）时目录
	// 遍历会失败，WebDAV 对 PROPFIND 只能返回空响应，对端挂载报「找不到
	// 网络路径」且完全无从排查。启动时就发现并给出明确指引。
	if f, err := os.Open(abs); err == nil {
		_, rdErr := f.Readdirnames(1)
		f.Close()
		if rdErr != nil {
			hint := "请检查该目录的读取权限"
			if runtime.GOOS == "darwin" {
				hint = "本程序没有读取该目录的系统权限（macOS 安全机制）。建议：把共享目录改为 /Users/Shared，或在 系统设置→隐私与安全性→文件与文件夹/完全磁盘访问 中允许本程序"
			}
			return nil, fmt.Errorf("共享目录无法读取: %s（%s）", abs, hint)
		}
	}
	if password == "" {
		password = DefaultSecret
	}

	dav := &webdav.Handler{
		FileSystem: webdav.Dir(abs),
		LockSystem: webdav.NewMemLS(),
	}
	readonlyMethods := map[string]bool{
		"PUT": true, "MKCOL": true, "DELETE": true,
		"COPY": true, "MOVE": true, "PROPPATCH": true, "POST": true,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		user, pwd, ok := r.BasicAuth()
		if !ok || user != "etf" || pwd != password {
			w.Header().Set("WWW-Authenticate", `Basic realm="etf share"`)
			http.Error(w, "401 unauthorized", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/.etf-capacity" && r.Method == http.MethodGet {
			cap, err := GetDiskCapacity(abs)
			if err != nil {
				http.Error(w, "capacity unavailable", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(cap)
			return
		}
		if readonly && readonlyMethods[r.Method] {
			http.Error(w, "403 read-only share", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPut && r.ContentLength > 0 {
			if cap, err := GetDiskCapacity(abs); err == nil && uint64(r.ContentLength) > cap.Available {
				http.Error(w, "insufficient storage", http.StatusInsufficientStorage)
				return
			}
		}
		dav.ServeHTTP(w, r)
	})

	// 仅监听虚拟网卡，避免暴露到物理网/公网
	addr := net.JoinHostPort(vip, port)
	if vip == "" {
		addr = "0.0.0.0:" + port
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &ShareServer{
		listener: l,
		Addr:     "http://" + l.Addr().String(),
		Dir:      abs,
	}
	s.srv = &http.Server{Handler: mux}
	go func() {
		if err := s.srv.Serve(l); err != nil && err != http.ErrServerClosed {
			say("[共享] 服务异常退出: %v", err)
		}
	}()
	say("[共享] 目录已发布: %s%s", abs, roMark(readonly))
	say("[共享] 挂载地址: %s（用户 etf，密码=网络秘钥）", s.Addr)
	return s, nil
}

func roMark(ro bool) string {
	if ro {
		return "（只读）"
	}
	return ""
}

// Stop: 停止共享
func (s *ShareServer) Stop() {
	if s == nil || s.srv == nil {
		return
	}
	s.srv.Close()
}

// MountRemote: 把远端 etf 共享挂载为本机磁盘。
//
//	Windows: net use <drive>: http://host:port/（返回盘符）
//	darwin:  osascript mount volume（挂载到 /Volumes/）
//	其他平台: 返回说明文字
func MountRemote(hostPort, password, drive string, logf func(string, ...any)) (string, error) {
	say := func(f string, a ...any) {
		if logf != nil {
			logf(f, a...)
		}
	}
	host, port := splitHostPortDefault(hostPort, "9323")
	httpURL := fmt.Sprintf("http://%s:%s/", host, port)
	if password == "" {
		password = DefaultSecret
	}

	switch runtime.GOOS {
	case "windows":
		ensureWebClient(say)
		drive = stringsMapDrive(drive)
		// 先探端口：对方没点「开始共享」时 net use 只会甩一句「找不到网络名」，
		// 用户完全不知道该做什么。提前探测能把「没开共享」和「凭据/权限问题」分开。
		if perr := probeSharePort(host, port); perr != nil {
			say("[挂载] 对方共享端口不可达: %v", perr)
			return "", noShareHint(host, port, perr)
		}
		// 先清掉同盘符的旧映射，避免残留连接导致 ERROR_ACCESS_DENIED / 多个连接。
		// 必须强制清理：普通 net use /delete 在盘符被资源管理器窗口/打开文件占用时
		// 会失败（exit 5），残留映射会让随后的挂载也撞上 exit 5 拒绝访问。
		if hadMapping(drive + ":") {
			say("[挂载] 清理旧映射 %s（会关闭该盘上打开的文件句柄）", drive+":")
		}
		_ = forceUnmountDrive(drive + ":")
		out, err := runCmd("net", "use", drive+":", httpURL, "/user:etf", password, "/persistent:no")
		out = decodeConsole(out)
		// exit 5 且无输出：多为 WebDAV 重定向器尚未就绪或残留凭据，等一等再重试一次
		if isExitCode(err, 5) && tailLine(out) == "" {
			say("[挂载] 挂载被拒绝且无提示，等待 WebDAV 服务就绪后重试一次")
			waitWebClientReady()
			_ = forceUnmountDrive(drive + ":")
			out, err = runCmd("net", "use", drive+":", httpURL, "/user:etf", password, "/persistent:no")
			out = decodeConsole(out)
		}
		if err != nil {
			// 原始输出必须落日志，便于排查；给用户的是分类后的友好提示
			say("[挂载] net use 失败，原始输出: %s", out)
			// error 5 且完全无输出：WebDAV HTTP Basic 未放开 / 凭据残留 / 服务未就绪
			if isExitCode(err, 5) && tailLine(out) == "" {
				return "", errors.New("拒绝访问：请以管理员身份运行本程序（需放开 WebDAV 的 HTTP 认证），并确认对方共享已开启")
			}
			return "", errors.New(explainNetUse(out, httpURL, drive))
		}
		notifyDriveAdded(drive) // 让「此电脑」立刻出现这个盘
		return fmt.Sprintf("已挂载 %s ← %s", drive+":", httpURL), nil
	case "darwin":
		// 新版 macOS 不接受 webdav:// 协议头，须用 http://；
		// 密码经 net/url 转义，避免 # @ 等字符截断 URL
		u := &url.URL{
			Scheme: "http",
			User:   url.UserPassword("etf", password),
			Host:   net.JoinHostPort(host, port),
			Path:   "/",
		}
		// 0. 先探端口：对方没开共享时 mount volume 只会报一句含糊的错误
		if perr := probeSharePort(host, port); perr != nil {
			say("[挂载] 对方共享端口不可达: %v", perr)
			return "", noShareHint(host, port, perr)
		}
		// 1. 先清理 mount 表里残留的僵尸卷：它们对应的 /Volumes 目录已消失，
		//    只比对 mount 输出会误判「已挂载」而跳过真实挂载，用户看不到任何盘。
		cleanStaleWebdavMounts(say)
		// 2. 已有可用的卷则复用，避免重复挂载触发 -5014
		mp := findAliveWebdavMount()
		if mp != "" {
			say("[挂载] 检测到可用的 WebDAV 卷 %s，直接复用", mp)
		} else {
			// 用 osascript 的 Standard Additions 挂载：不需要「控制其他 App」的
			// 自动化授权，不会弹权限框；让 Finder 代挂虽然侧边栏更友好，但首次
			// 会弹「etf 想控制 Finder」，用户不点就永久卡住，代价太大。
			out, e := runCmdTimeout(25*time.Second, "osascript", "-e",
				fmt.Sprintf(`mount volume "%s"`, u.String()))
			if e != nil {
				say("[挂载] mount volume 失败，原始输出: %s", out)
				return "", errors.New(explainDarwinMount(out, httpURL))
			}
			mp = waitWebdavMount(12 * time.Second)
		}
		if mp == "" {
			return "", fmt.Errorf("挂载未生效：系统没有出现可用的网络卷。请确认对方共享已开启、端口可达，且两端「网络秘钥」一致")
		}
		// 4. 校验卷是否真能读（TCC 权限、服务端异常都会让卷「在但不空」）
		readable := true
		if f, err := os.Open(mp); err != nil {
			readable = false
		} else {
			if _, e := f.Readdirnames(1); e != nil && !errors.Is(e, io.EOF) {
				readable = false
			}
			f.Close()
		}
		// 5. 改成可读名称（失败保留 IP 名，不影响使用）
		if renamed := renameWebDAVMount("etf 快传", say); renamed != "" {
			mp = renamed
		}
		// 6. 开启桌面显示网络盘 + 让 Finder 真正把窗口/侧边栏摆出来
		ensureDesktopMountVisible(say)
		shown := revealWebDAVMount(mp, say)
		if !readable {
			return mp, fmt.Errorf("已挂载 %s，但当前用户读不到内容（macOS 安全权限拦截，请在 系统设置→隐私与安全性→完全磁盘访问 中允许本程序）", mp)
		}
		if shown {
			return fmt.Sprintf("已挂载 %s ← %s，已在 Finder 中打开", mp, httpURL), nil
		}
		return fmt.Sprintf("已挂载 %s ← %s（Finder 未响应，可在侧边栏「位置」查看）", mp, httpURL), nil
	default:
		return "", fmt.Errorf("当前系统请手动挂载: mkdir /mnt/etf && mount -t davfs %s /mnt/etf", httpURL)
	}
}

// UnmountRemote: 卸载挂载的共享磁盘
func UnmountRemote(drive string, logf func(string, ...any)) (string, error) {
	switch runtime.GOOS {
	case "windows":
		drive = stringsMapDrive(drive)
		// 优先用 WNetCancelConnection2W(fForce=TRUE) 强制断开：net use /delete
		// 在盘符被资源管理器窗口/打开文件占用时会返回 exit 5（access denied）
		// 且无任何输出，强制模式可关闭占用句柄；已断开时幂等成功。
		if ferr := forceUnmountDrive(drive + ":"); ferr == nil {
			notifyDriveRemoved(drive)
			return drive + ": 已卸载", nil
		}
		// 兜底：仍走 net use /delete，但把真实错误文本带出来便于诊断
		out, err := runCmd("net", "use", drive+":", "/delete", "/y")
		out = decodeConsole(out)
		if err != nil {
			detail := tailLine(out)
			if detail == "" {
				detail = "盘符被占用或连接异常（可关闭正在访问该盘的资源管理器窗口后重试）"
			}
			return "", fmt.Errorf("卸载 %s: 失败：%s", drive, detail)
		}
		notifyDriveRemoved(drive)
		return drive + ": 已卸载", nil
	case "darwin":
		mp, _ := findWebdavMount()
		if mp == "" {
			return "", fmt.Errorf("未发现 WebDAV 挂载")
		}
		if out, err := runCmd("umount", mp); err != nil {
			// 卷已失效时普通 umount 会失败，用强制卸载兜底
			if out2, err2 := runCmdTimeout(8*time.Second, "diskutil", "unmount", "force", mp); err2 != nil {
				return "", fmt.Errorf("%v: %s %s", err, tailLine(out), tailLine(out2))
			}
		}
		_ = os.Remove(mp)
		return mp + " 已卸载", nil
	default:
		return "", fmt.Errorf("请手动 umount")
	}
}

// IsMounted: 检测当前是否已有共享磁盘挂载（GUI 用它决定显示「挂载」还是「卸载」）。
// windows 查 net use 中盘符是否已连接；darwin 查是否存在 WebDAV 卷。
func IsMounted(drive string) bool {
	switch runtime.GOOS {
	case "windows":
		drive = stringsMapDrive(drive)
		out, err := runCmd("net", "use")
		if err != nil {
			return false
		}
		out = decodeConsole(out) // GBK → UTF-8，否则「断开」永远匹配不到
		for _, line := range strings.Split(out, "\n") {
			f := strings.Fields(line)
			// 已连接的行首列形如 "Z:"（本地盘符），"OK"/"已连接" 表示状态正常
			if len(f) >= 1 && strings.EqualFold(strings.TrimSuffix(f[0], ":"), drive) {
				// 排除表头/断开记录：行内出现 "Disconnected"/"断开" 视为未挂载
				if strings.Contains(line, "Disconnected") || strings.Contains(line, "断开") {
					continue
				}
				return true
			}
		}
		return false
	case "darwin":
		// 只有「目录真实存在」的卷才算已挂载，僵尸记录（mount 表残留、
		// /Volumes 下目录已消失）不能算，否则界面永远停在「卸载」状态。
		return findAliveWebdavMount() != ""
	default:
		return false
	}
}

// ensureWebClient: 确保 Windows 的 WebClient(WebDAV 重定向) 服务可用并解除默认限制
func ensureWebClient(say func(string, ...any)) {
	// 服务未启动则启动（GUI 以管理员运行时可用）
	if out, err := runCmd("sc", "query", "WebClient"); err != nil || !contains(decodeConsole(out), "RUNNING") {
		runCmd("sc", "config", "WebClient", "start=", "demand")
		if o, serr := runCmd("net", "start", "WebClient"); serr != nil {
			say("[挂载] 启动 WebClient 服务失败（可能需要管理员权限）: %s", tailLine(decodeConsole(o)))
		} else {
			waitWebClientReady()
			say("[挂载] 已启动 WebClient 服务")
		}
	}
	// 管理员进程挂载的盘对普通权限资源管理器也可见
	if out, err := runCmd("reg", "query",
		`HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`,
		"/v", "EnableLinkedConnections"); err != nil || !contains(out, "0x1") {
		if _, aerr := runCmd("reg", "add", `HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`,
			"/v", "EnableLinkedConnections", "/t", "REG_DWORD", "/d", "1", "/f"); aerr != nil {
			say("[挂载] 启用 EnableLinkedConnections 失败（需管理员权限，挂载盘可能对资源管理器不可见）")
		} else {
			say("[挂载] 已启用 EnableLinkedConnections（挂载盘资源管理器可见）")
		}
	}
	// 解除 BasicAuth 与大文件限制（管理员）。
	// 注意：注册表写入失败时绝不重启服务——重启会断开系统内其它 WebDAV 映射，
	// 且未写入成功时重启也毫无意义。
	if out, err := runCmd("reg", "query",
		`HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters`,
		"/v", "BasicAuthLevel"); err != nil || !contains(out, "0x2") {
		if _, aerr := runCmd("reg", "add", `HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters`,
			"/v", "BasicAuthLevel", "/t", "REG_DWORD", "/d", "2", "/f"); aerr != nil {
			say("[挂载] 解除 WebDAV 认证限制失败（需以管理员身份运行，HTTP 挂载可能被拒绝）")
			return
		}
		runCmd("reg", "add", `HKLM\SYSTEM\CurrentControlSet\Services\WebClient\Parameters`,
			"/v", "FileSizeLimitInBytes", "/t", "REG_DWORD", "/d", "4294967295", "/f")
		// 仅在确实需要生效时才重启服务，并等待重定向器就绪
		runCmd("net", "stop", "WebClient")
		runCmd("net", "start", "WebClient")
		waitWebClientReady()
		say("[挂载] 已解除 WebDAV 认证与文件大小限制")
	}
}

// waitWebClientReady: WebClient 服务重启后，WebDAV 重定向器(MRxDAV)需要一点时间
// 才能真正接受 net use 挂载。此时若立刻挂载，net use 会返回 exit 5（拒绝访问）
// 且无任何输出——表现就是「挂载失败: exit status 5:」。轮询等 RUNNING 后再稳一稳。
func waitWebClientReady() {
	for i := 0; i < 30; i++ { // 最多约 6 秒
		out, err := runCmd("sc", "query", "WebClient")
		if err == nil && contains(out, "RUNNING") {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	// 即便已 RUNNING，MRxDAV 初始化仍可能滞后，留额外缓冲
	time.Sleep(1200 * time.Millisecond)
}

// RemoteShareCapacity reads capacity from the sharing host.
func RemoteShareCapacity(hostPort, password string) (DiskCapacity, error) {
	if password == "" {
		password = DefaultSecret
	}
	req, err := http.NewRequest(http.MethodGet, "http://"+hostPort+"/.etf-capacity", nil)
	if err != nil {
		return DiskCapacity{}, err
	}
	req.SetBasicAuth("etf", password)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return DiskCapacity{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return DiskCapacity{}, fmt.Errorf("容量查询失败: HTTP %d", resp.StatusCode)
	}
	var cap DiskCapacity
	err = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&cap)
	return cap, err
}
