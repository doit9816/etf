//go:build darwin

// shot_mac.go - macOS 平台实现：选区截屏（系统 screencapture）、剪贴板、
// 贴图浮窗与全局热键（走 Objective-C / Carbon，见 pin_darwin.m）
package main

import (
	"fmt"
	"image"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"fyne.io/fyne/v2"
)

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa -framework Carbon

#include <stdlib.h>
#include "pin_darwin.h"
*/
import "C"

/* ---------------- 截屏 ---------------- */

// platformCaptureInteractive: 调系统选区截屏（Esc 取消返回空路径）
func platformCaptureInteractive() (string, error) {
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("etf-shot-%d.png", time.Now().UnixNano()))
	cmd := exec.Command("screencapture", "-i", "-x", tmp)
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("screencapture 调用失败: %v", err)
	}
	st, err := os.Stat(tmp)
	if err != nil || st.Size() == 0 {
		os.Remove(tmp)
		return "", nil // 用户取消
	}
	return tmp, nil
}

// platformCaptureFull: 整屏截屏（不弹选区，自测/兜底用）
func platformCaptureFull() (string, error) {
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("etf-full-%d.png", time.Now().UnixNano()))
	if err := exec.Command("screencapture", "-x", tmp).Run(); err != nil {
		return "", err
	}
	if st, err := os.Stat(tmp); err != nil || st.Size() == 0 {
		return "", fmt.Errorf("截屏文件为空（可能缺少「屏幕录制」权限）")
	}
	return tmp, nil
}

/* ---------------- 剪贴板 ---------------- */

func platformCopyImage(path string) error {
	script := fmt.Sprintf(`set the clipboard to (read (POSIX file %q) as «class PNGf»)`, path)
	out, err := exec.Command("osascript", "-e", script).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// platformClipboardImage: 剪贴板里若有图片，落到临时文件并返回路径
func platformClipboardImage() string {
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("etf-clip-%d.png", time.Now().UnixNano()))
	script := fmt.Sprintf(`try
  set d to the clipboard as «class PNGf»
on error
  return
end try
set f to (open for access (POSIX file %q) with write permission)
try
  set eof f to 0
  write d to f
end try
close access f`, tmp)
	if _, err := exec.Command("osascript", "-e", script).CombinedOutput(); err != nil {
		return ""
	}
	if st, err := os.Stat(tmp); err == nil && st.Size() > 0 {
		return tmp
	}
	return ""
}

/* ---------------- 屏幕录制权限 ---------------- */

func platformHasScreenPermission() bool { return C.etfHasScreenPermission() == 1 }

func platformRequestScreenPermission() { C.etfRequestScreenPermission() }

/* ---------------- 贴图浮窗 ---------------- */

var pinSeq int

func platformPin(path string, size fyne.Size) error {
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("图片不存在: %s", path)
	}
	pinSeq++
	// 每张贴图错开 24px，避免完全重叠
	off := 24 * ((pinSeq - 1) % 6)

	// 太大就缩到屏幕的 2/3，免得整屏铺满
	scale := 1.0
	if f, err := os.Open(path); err == nil {
		if cfg, _, err := image.DecodeConfig(f); err == nil {
			if cw, ch := float64(cfg.Width), float64(cfg.Height); cw > 0 && ch > 0 {
				maxW, maxH := float64(size.Width)*0.75, float64(size.Height)*0.75
				if maxW > 0 && maxH > 0 {
					if k := maxW / cw; k < scale {
						scale = k
					}
					if k := maxH / ch; k < scale {
						scale = k
					}
				}
			}
		}
		f.Close()
	}

	cs := C.CString(path)
	defer C.free(unsafePointer(cs))
	C.etfPinCreate(cs, C.int(120+off), C.int(140+off), C.double(scale))
	return nil
}

func platformHidePins(hide bool) {
	v := C.int(0)
	if hide {
		v = 1
	}
	C.etfPinHideAll(v)
}

/* ---------------- 全局热键 ---------------- */

var hotkeyFns = map[int]func(){}

func init() {
	C.etfHotkeyInstallHandler()
}

func platformRegisterHotkey(id int, spec string, fn func()) error {
	code, mods, err := parseHotkeySpec(spec)
	if err != nil {
		return err
	}
	if rc := C.etfHotkeyRegister(C.int(id), C.uint(code), C.uint(mods)); rc != 0 {
		return fmt.Errorf("注册失败（错误码 %d），可能被其它程序占用", int(rc))
	}
	hotkeyFns[id] = fn
	return nil
}

func platformUnregisterAll() {
	C.etfHotkeyUnregisterAll()
}

func unsafePointer(p *C.char) unsafe.Pointer { return unsafe.Pointer(p) }

/* ---------------- 热键字符串 → Carbon 键码 ---------------- */

// Carbon 虚拟键码（与布局无关的 ANSI 位置）
var carbonKeys = map[string]uint32{
	"A": 0, "S": 1, "D": 2, "F": 3, "H": 4, "G": 5, "Z": 6, "X": 7, "C": 8, "V": 9,
	"B": 11, "Q": 12, "W": 13, "E": 14, "R": 15, "Y": 16, "T": 17,
	"1": 18, "2": 19, "3": 20, "4": 21, "6": 22, "5": 23, "9": 25, "7": 26, "8": 28, "0": 29,
	"O": 31, "U": 32, "I": 34, "P": 35, "L": 37, "J": 38, "K": 40, "N": 45, "M": 46,
	"F1": 122, "F2": 120, "F3": 99, "F4": 118, "F5": 96, "F6": 97,
	"F7": 98, "F8": 100, "F9": 101, "F10": 109, "F11": 103, "F12": 111,
}

const (
	carbonCmd     uint32 = 0x0100
	carbonShift   uint32 = 0x0200
	carbonOption  uint32 = 0x0800
	carbonControl uint32 = 0x1000
)

// parseHotkeySpec: "Alt+Shift+A" → 键码 + 修饰键掩码
func parseHotkeySpec(spec string) (uint32, uint32, error) {
	var mods uint32
	key := ""
	for _, part := range strings.Split(spec, "+") {
		p := strings.TrimSpace(part)
		switch strings.ToLower(p) {
		case "ctrl", "control":
			mods |= carbonControl
		case "alt", "option", "opt":
			mods |= carbonOption
		case "shift":
			mods |= carbonShift
		case "cmd", "command", "super", "win":
			mods |= carbonCmd
		case "":
			continue
		default:
			key = strings.ToUpper(p)
		}
	}
	if key == "" {
		return 0, 0, fmt.Errorf("快捷键无效: %q", spec)
	}
	code, ok := carbonKeys[key]
	if !ok {
		if n, err := strconv.Atoi(key); err == nil && n >= 0 && n <= 9 {
			code, ok = carbonKeys[key], true
		}
	}
	if !ok {
		return 0, 0, fmt.Errorf("不支持的按键: %s（可用 A-Z / 0-9 / F1-F12）", key)
	}
	return code, mods, nil
}
