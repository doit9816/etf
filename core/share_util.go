// core/share_util.go - share/mount 辅助函数
package core

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// runCmd: 执行命令返回合并输出（不抛 panic，供 GUI/CLI 复用）
func runCmd(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = hideWindowAttr() // 避免弹出控制台黑窗口
	out, err := cmd.CombinedOutput()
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
func renameWebDAVMount(name string, say func(string, ...any)) {
	logf := func(f string, a ...any) {
		if say != nil {
			say(f, a...)
		}
	}
	old, err := findWebdavMount()
	if err != nil || old == "" {
		logf("[挂载] 未找到新挂载的 WebDAV 卷，跳过改名")
		return
	}
	dst := filepath.Join("/Volumes", name)
	if old == dst {
		return
	}
	// 目标名已被上一次的 WebDAV 卷占用时，先卸载它再改名，
	// 否则重复挂载会永远停在 IP 名
	if _, err := os.Stat(dst); err == nil {
		for _, mp := range findAllWebdavMounts() {
			if mp == dst {
				if out, e := runCmd("umount", dst); e != nil {
					logf("[挂载] 旧同名卷卸载失败，跳过改名: %s", tailLine(out))
					return
				}
				logf("[挂载] 已卸载旧同名卷，准备改名")
				break
			}
		}
		if _, err := os.Stat(dst); err == nil {
			// 卸载后 /Volumes 下常残留空目录，尝试清掉再改名
			if e := os.Remove(dst); e != nil {
				logf("[挂载] 目标名 %s 被占用且非空，跳过改名: %v", name, e)
				return
			}
		}
	}
	if err := os.Rename(old, dst); err != nil {
		// os.Rename 改 /Volumes 挂载点受 TCC「完全磁盘访问权限」限制，
		// 非授权进程会报 operation not permitted。回退用 Finder AppleScript 改名
		// （Finder 自身有该权限），成功后 mount 表与侧边栏都会跟随更新。
		oldBase := filepath.Base(old)
		script := fmt.Sprintf(`tell application "Finder" to set name of disk "%s" to "%s"`, oldBase, name)
		if out, e := runCmd("osascript", "-e", script); e == nil {
			logf("[挂载] 卷已通过 Finder 改名: %s → %s", oldBase, name)
			return
		} else {
			logf("[挂载] 卷改名失败（Finder 也拒绝，卷以 IP 名显示不影响使用）: %s", tailLine(out))
		}
		return
	}
	logf("[挂载] 卷已改名: %s → %s", filepath.Base(old), name)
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

// revealWebDAVMount: 用 Finder 打开挂载卷，强制它出现在侧边栏「位置」和桌面。
// macOS 通过 osascript mount volume 挂载的 WebDAV 卷，Finder 有时不会自动
// 刷进侧边栏（尤其卷名是裸 IP 时）；open 挂载点是系统认可的「用户访问」动作，
// 不需要完全磁盘访问权限，能可靠唤醒 Finder 显示该卷。
func revealWebDAVMount(mp string, say func(string, ...any)) {
	logf := func(f string, a ...any) {
		if say != nil {
			say(f, a...)
		}
	}
	if mp == "" {
		return
	}
	if out, err := runCmd("open", mp); err != nil {
		logf("[挂载] Finder 显示卷失败（卷已挂载，可手动打开）: %s", tailLine(out))
		return
	}
	logf("[挂载] 已在 Finder 中打开挂载卷（侧边栏/桌面应可见）")
}

// findWebdavMount: 查找本机第一个 WebDAV 挂载点（darwin 卸载用）
func findWebdavMount() (string, error) {
	all := findAllWebdavMounts()
	if len(all) > 0 {
		return all[0], nil
	}
	return "", nil
}

// findAllWebdavMounts: 列出本机所有 WebDAV 挂载点（darwin）
func findAllWebdavMounts() []string {
	out, err := runCmd("mount")
	if err != nil {
		return nil
	}
	var res []string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "webdavfs") || strings.Contains(line, "(webdav,") {
			// 格式: http://host:port/ on /Volumes/xxx (webdavfs)
			if i := strings.Index(line, " on "); i >= 0 {
				rest := line[i+4:]
				if j := strings.Index(rest, " ("); j >= 0 {
					res = append(res, rest[:j])
				}
			}
		}
	}
	return res
}
