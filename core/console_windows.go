//go:build windows

// core/console_windows.go - Windows 控制台输出解码
package core

import "golang.org/x/text/encoding/simplifiedchinese"

// decodeConsole: net / sc / reg 这类 Windows 控制台命令的输出走 GBK（代码页 936），
// 直接当 UTF-8 用会变成乱码——日志读不出、关键词也匹配不上
// （例如 IsMounted 靠「断开」判断映射是否失效，乱码下永远匹配不到）。
// 仅用于确定是控制台命令的输出；powershell 等可能输出 UTF-8 的不要套用。
func decodeConsole(s string) string {
	if s == "" {
		return s
	}
	if b, err := simplifiedchinese.GBK.NewDecoder().Bytes([]byte(s)); err == nil {
		return string(b)
	}
	return s
}
