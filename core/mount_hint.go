// core/mount_hint.go - 挂载失败的分类与友好提示
package core

import (
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"
)

// probeSharePort: 挂载前先探一下对方的 WebDAV 端口。
//
// 这是最关键的一步分类：端口不通时 net use 只会甩一句「找不到网络名」，
// 用户完全无法判断该做什么；提前探测就能把「对方没点『开始共享』」
// 和「凭据/权限问题」彻底分开。
func probeSharePort(host, port string) error {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), 3*time.Second)
	if err != nil {
		return err
	}
	_ = conn.Close()
	return nil
}

// noShareHint: 端口不通时的统一提示（Windows / macOS 共用）
func noShareHint(host, port string, err error) error {
	return fmt.Errorf("对方未开启共享：%s 连不上（%v）。请让对方在 etf 窗口点击「开始共享」，并确认双方连接码一致",
		net.JoinHostPort(host, port), err)
}

// sysErrRe: 匹配 net use 输出里的系统错误号。
// 中文系统形如「发生系统错误 67。」，英文系统形如 "System error 67 has occurred."
// 用错误号而不是中文文案判断，才能同时兼容两种语言。
var sysErrRe = regexp.MustCompile(`(?i)(?:系统错误|system error)\s*(\d+)`)

// netUseSysCode: 从 net use 输出里取系统错误号，取不到返回 0
func netUseSysCode(out string) int {
	m := sysErrRe.FindStringSubmatch(out)
	if len(m) != 2 {
		return 0
	}
	code := 0
	for _, c := range m[1] {
		code = code*10 + int(c-'0')
	}
	return code
}

// explainNetUse: 把 net use 的原始失败翻译成人话。
// out 必须是已 decodeConsole 解码过的文本。
func explainNetUse(out string, httpURL, drive string) string {
	switch netUseSysCode(out) {
	case 67: // ERROR_BAD_NET_NAME
		return "对方共享不可用（找不到网络名）。请确认对方已点击「开始共享」，且双方连接码一致"
	case 53: // ERROR_BAD_NETPATH
		return "找不到网络路径：虚拟网络未连通或对方已离线，请确认双方连接码一致且对方在线"
	case 64: // ERROR_NETNAME_DELETED
		return "网络名不再可用：连接被中断，请重试"
	case 59: // ERROR_UNEXP_NET_ERR
		return "意外的网络错误：可重启 WebClient 服务后重试"
	case 5: // ERROR_ACCESS_DENIED
		return "拒绝访问：请以管理员身份运行本程序（需放开 WebDAV 的 HTTP 认证），并确认对方共享已开启"
	case 1219: // ERROR_SESSION_CREDENTIAL_CONFLICT
		return "已存在到该共享的连接：同一共享不能用不同凭据映射多次，请先在「此电脑」里断开已有的网络盘再试"
	case 1326, 86: // ERROR_LOGON_FAILURE / ERROR_INVALID_PASSWORD
		return "用户名或密码不正确：两端「网络秘钥」不一致，请核对后重试"
	case 85: // ERROR_ALREADY_ASSIGNED
		return fmt.Sprintf("盘符 %s: 已被占用，请换一个盘符，或先关闭正在使用该盘符的程序", drive)
	case 3: // ERROR_PATH_NOT_FOUND
		return "系统找不到指定的路径：共享地址不完整，请重新选择设备后再挂载"
	}
	// 文本兜底：系统没给错误号时按关键词归类（兼容中英文系统）
	lower := strings.ToLower(out)
	switch {
	case strings.Contains(out, "找不到网络名"), strings.Contains(lower, "network name cannot be found"):
		return "对方共享不可用（找不到网络名）。请确认对方已点击「开始共享」，且双方连接码一致"
	case strings.Contains(out, "拒绝访问"), strings.Contains(lower, "access is denied"):
		return "拒绝访问：请以管理员身份运行本程序（需放开 WebDAV 的 HTTP 认证）"
	case strings.Contains(out, "密码"), strings.Contains(lower, "password"):
		return "密码不正确：两端「网络秘钥」不一致"
	case strings.Contains(out, "已被占用"), strings.Contains(lower, "already assigned"):
		return fmt.Sprintf("盘符 %s: 已被占用，请换一个盘符", drive)
	}
	detail := tailLine(out)
	if detail == "" {
		detail = out
	}
	if detail == "" {
		detail = "无错误输出"
	}
	return "挂载失败（" + httpURL + "）：" + detail
}

// explainDarwinMount: 把 osascript mount volume 的原始失败翻译成人话。
func explainDarwinMount(out, httpURL string) string {
	switch {
	case strings.Contains(out, "-5014"), strings.Contains(out, "已经挂载"), strings.Contains(out, "already mounted"):
		return "该共享已经挂载过：请先在 Finder 里推出旧卷后再试"
	case strings.Contains(out, "-128"), strings.Contains(out, "User canceled"), strings.Contains(out, "已取消"):
		return "已取消挂载"
	case strings.Contains(out, "-36"):
		return "系统拒绝挂载：请在「系统设置 → 隐私与安全性」中允许 etf 访问后重试"
	case strings.Contains(out, "超时"), strings.Contains(lowerASCII(out), "timed out"):
		return "挂载超时：对方共享无响应，请确认对方已点击「开始共享」"
	case strings.Contains(out, "认证"), strings.Contains(lowerASCII(out), "authentication"),
		strings.Contains(lowerASCII(out), "not authorized"):
		return "认证失败：两端「网络秘钥」不一致"
	}
	detail := tailLine(out)
	if detail == "" {
		detail = out
	}
	if detail == "" {
		detail = "无错误输出"
	}
	return "挂载失败（" + httpURL + "）：" + detail
}

// lowerASCII: 仅用于英文关键词匹配，避免引入 unicode 包
func lowerASCII(s string) string { return strings.ToLower(s) }
