//go:build !windows

// core/console_other.go - 非 Windows 平台控制台输出解码
package core

// decodeConsole: macOS / Linux 的命令输出本就是 UTF-8，原样返回。
func decodeConsole(s string) string { return s }
