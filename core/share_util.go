// core/share_util.go - share/mount 辅助函数
package core

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// runCmd: 执行命令返回合并输出（不抛 panic，供 GUI/CLI 复用）
func runCmd(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = hideWindowAttr() // 避免弹出控制台黑窗口
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// runCmdTimeout: 带超时的命令执行。挂载类命令（osascript mount volume /
// open 网络卷）在服务不可达时会无限阻塞，必须限时以免整个挂载流程卡死。
func runCmdTimeout(d time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = hideWindowAttr()
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return strings.TrimSpace(string(out)), fmt.Errorf("执行超时（%s）", d)
	}
	return strings.TrimSpace(string(out)), err
}

func contains(s, sub string) bool {
	return strings.Contains(s, sub)
}

// tailLine: 取输出的最后一行（错误提示用）
func tailLine(s string) string {
	if s == "" {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// isExitCode: 精确判断命令退出码（如 net use 返回 5 = ERROR_ACCESS_DENIED）。
// 不能用 strings.Contains(err, "status 5")——会误配 exit status 50 / 512 等。
func isExitCode(err error, code int) bool {
	if err == nil {
		return false
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode() == code
	}
	// 兜底：非 ExitError 时按文本精确比对
	return err.Error() == fmt.Sprintf("exit status %d", code)
}

// splitHostPortDefault: "ip:port" 或 "ip" 拆分，端口缺省用 def
func splitHostPortDefault(hostPort, def string) (string, string) {
	hostPort = strings.TrimSpace(hostPort)
	if i := strings.LastIndex(hostPort, ":"); i > 0 {
		return hostPort[:i], hostPort[i+1:]
	}
	return hostPort, def
}

// stringsMapDrive: 盘符规范化为单个大写字母（"z" / "Z:" / "Z: " → "Z"）
func stringsMapDrive(drive string) string {
	drive = strings.TrimSpace(drive)
	drive = strings.TrimSuffix(drive, ":")
	if drive == "" {
		return "Z"
	}
	return strings.ToUpper(drive[:1])
}

// renameWebDAVMount: 把刚挂上的 WebDAV 卷改成可读名称（darwin）。
// macOS 默认用 URL host（IP）作挂载点名，直接 rename 挂载点目录即可，
// 实测 mount 表与 Finder 侧边栏都会跟随更新。失败不致命，只记日志。
// 返回改名后的挂载点（失败时返回原名）。
func renameWebDAVMount(old, name string, say func(string, ...any)) string {
	logf := func(f string, a ...any) {
		if say != nil {
			say(f, a...)
		}
	}

	if old == "" {
		logf("[挂载] 未找到新挂载的 WebDAV 卷，跳过改名")
		return ""
	}
	dst := filepath.Join("/Volumes", name)
	if old == dst {
		return dst
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		logf("[挂载] 同名目录已存在，保留原挂载名")
		return old
	}
	if err := os.Rename(old, dst); err != nil {
		// os.Rename 改 /Volumes 挂载点受 TCC「完全磁盘访问权限」限制，
		// 非授权进程会报 operation not permitted。回退用 Finder AppleScript 改名
		// （Finder 自身有该权限），成功后 mount 表与侧边栏都会跟随更新。
		oldBase := filepath.Base(old)
		script := fmt.Sprintf(`tell application "Finder" to set name of disk "%s" to "%s"`, oldBase, name)
		if out, e := runCmdTimeout(6*time.Second, "osascript", "-e", script); e == nil {
			logf("[挂载] 卷已通过 Finder 改名: %s → %s", oldBase, name)
			return dst
		} else {
			logf("[挂载] 卷改名失败（Finder 也拒绝，卷以 %s 显示，不影响使用）: %s", oldBase, tailLine(out))
		}
		return old
	}
	logf("[挂载] 卷已改名: %s → %s", filepath.Base(old), name)
	return dst
}

// ensureDesktopMountVisible: macOS 默认不在桌面显示网络服务器/WebDAV 卷
// （ShowMountedServersOnDesktop 未设置时 Finder 桌面看不到挂载盘），
// 用户容易误以为挂载失败。这里开启该偏好并刷新 Finder，使卷立即可见。
// 幂等：已开启则不重复操作。失败不致命，只记日志。
func ensureDesktopMountVisible(say func(string, ...any)) {
	logf := func(f string, a ...any) {
		if say != nil {
			say(f, a...)
		}
	}
	if out, err := runCmd("defaults", "read", "com.apple.finder", "ShowMountedServersOnDesktop"); err == nil && out == "1" {
		return
	}
	if out, err := runCmd("defaults", "write", "com.apple.finder", "ShowMountedServersOnDesktop", "-bool", "true"); err != nil {
		logf("[挂载] 开启桌面显示网络盘失败: %s", tailLine(out))
		return
	}
	if out, err := runCmd("killall", "Finder"); err != nil {
		logf("[挂载] Finder 刷新失败（挂载仍成功，注销重登后生效）: %s", tailLine(out))
		return
	}
	logf("[挂载] 已开启「桌面显示网络磁盘」并刷新 Finder")
}

// revealWebDAVMount: 让 Finder 真正把卷「摆到用户眼前」。
// 依次尝试三种方式，任一成功即返回：
//  1. open <挂载点>（最轻，通常直接开窗口）
//  2. open -a Finder <挂载点>
//  3. Finder AppleScript reveal（Finder 自己发起，不受后台进程上下文影响）
func revealWebDAVMount(mp string, say func(string, ...any)) bool {
	logf := func(f string, a ...any) {
		if say != nil {
			say(f, a...)
		}
	}
	if mp == "" {
		return false
	}
	if out, err := runCmdTimeout(10*time.Second, "open", mp); err == nil {
		logf("[挂载] 已在 Finder 中打开挂载卷 %s", mp)
		return true
	} else {
		logf("[挂载] open 打开卷失败: %s", tailLine(out))
	}
	if out, err := runCmdTimeout(10*time.Second, "open", "-a", "Finder", mp); err == nil {
		logf("[挂载] 已用 Finder 打开挂载卷 %s", mp)
		return true
	} else {
		logf("[挂载] Finder 打开卷失败: %s", tailLine(out))
	}
	script := fmt.Sprintf(`tell application "Finder" to reveal (POSIX file "%s")`, mp)
	if out, err := runCmdTimeout(10*time.Second, "osascript", "-e", script); err == nil {
		logf("[挂载] Finder 已定位到挂载卷 %s", mp)
		return true
	} else {
		logf("[挂载] 卷已挂载但 Finder 未响应（可在 Finder 侧边栏手动查看）: %s", tailLine(out))
	}
	return false
}

// webdavMountAlive: 挂载点是否真实可用。
// 只比对 mount 表输出不够：NetFS 断开后 mount 条目与 /Volumes 下的目录都还
// 在，但卷已经读不了（open 报 does not exist / readdir 报 Permission denied）。
// 这种「僵尸卷」会让程序误判为「已挂载」而跳过真实挂载 —— 用户点挂载后
// 界面提示成功，Finder 里却什么都没有。因此必须真的读一次目录。
func webdavMountAlive(mp string) bool {
	if mp == "" {
		return false
	}
	st, err := os.Stat(mp)
	if err != nil || !st.IsDir() {
		return false
	}
	f, err := os.Open(mp)
	if err != nil {
		return false
	}
	defer f.Close()
	_, err = f.Readdirnames(1)
	return err == nil || errors.Is(err, io.EOF)
}

// 每个 Windows 盘符或 Mac 上最后一次 ETF 挂载只保存目标，不保存凭据。
func mountRecord(key string) string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "etf", "mount-"+filepath.Base(key))
}
func rememberMount(key, target string) error {
	if target == "" {
		return errors.New("未能确认挂载目标")
	}
	p := mountRecord(key)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(target), 0600)
}
func recordedMount(key string) string { b, _ := os.ReadFile(mountRecord(key)); return string(b) }
func ownsDrive(drive string) bool {
	target := mappingTarget(drive + ":")
	return target != "" && strings.EqualFold(target, recordedMount(drive))
}
func findAliveWebdavMount(host string) string {
	for _, mp := range findAllWebdavMounts(host) {
		if webdavMountAlive(mp) {
			return mp
		}
	}
	return ""
}

// waitWebdavMount: 等待新挂载卷出现并可用（NetFS 挂载是异步的）
func waitWebdavMount(host string, timeout time.Duration) string {
	deadline := time.Now().Add(timeout)
	for {
		if mp := findAliveWebdavMount(host); mp != "" {
			return mp
		}
		if time.Now().After(deadline) {
			return ""
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func findAllWebdavMounts(host string) []string {
	if host == "" {
		return nil
	}
	out, err := runCmd("mount")
	if err != nil {
		return nil
	}
	var res []string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "webdavfs") || strings.Contains(line, "(webdav,") {
			// 格式: http://host:port/ on /Volumes/xxx (webdavfs)
			if i := strings.Index(line, " on "); i >= 0 {
				u, e := url.Parse(strings.TrimSpace(line[:i]))
				if e != nil || u.Scheme != "http" || !strings.EqualFold(u.Host, host) || (u.Path != "" && u.Path != "/") {
					continue
				}
				rest := line[i+4:]
				if j := strings.Index(rest, " ("); j >= 0 {
					res = append(res, rest[:j])
				}
			}
		}
	}
	return res
}

func macKey(host string) string { return "mac-" + hex.EncodeToString([]byte(host)) }
func knownMacHost(host string) bool {
	return host != "" && (recordedMount("mac") == host || recordedMount(macKey(host)) == host)
}

// MountedMacHosts returns only recorded endpoints still present in the mount table.
func MountedMacHosts() []string {
	entries, _ := os.ReadDir(filepath.Dir(mountRecord("mac")))
	var hosts []string
	seen := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if name != "mount-mac" && !strings.HasPrefix(name, "mount-mac-") {
			continue
		}
		host := recordedMount(strings.TrimPrefix(name, "mount-"))
		if host != "" && !seen[host] && knownMacHost(host) && len(findAllWebdavMounts(host)) > 0 {
			hosts = append(hosts, host)
			seen[host] = true
		}
	}
	sort.Strings(hosts)
	return hosts
}
