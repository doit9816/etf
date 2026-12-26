//go:build darwin

// clip_darwin.go - macOS 平台剪贴板读写（供剪贴板同步使用）
// 文本走 pbpaste/pbcopy；图片走 osascript 的 «class PNGf» 读写临时文件。
package core

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func init() {
	platformClipboardEmpty = func() bool {
		out, err := exec.Command("osascript", "-e", "count of (clipboard info)").Output()
		return err == nil && strings.TrimSpace(string(out)) == "0"
	}
}

// ClipboardRead: 读本机剪贴板，图片优先，其次文本。
func ClipboardRead() ClipReadResult {
	// 图片优先
	if pngBytes, ok := readClipPNGMac(); ok {
		return ClipReadResult{Kind: "image", Data: pngBytes, Ok: true}
	}
	// 文本
	if out, err := exec.Command("pbpaste").Output(); err == nil {
		s := string(out)
		if s != "" {
			return ClipReadResult{Kind: "text", Data: []byte(s), Ok: true}
		}
	}
	return ClipReadResult{}
}

// ClipboardWrite: 写本机剪贴板。
func ClipboardWrite(kind string, data []byte) error {
	if kind == "image" {
		return writeClipPNGMac(data)
	}
	return writeClipTextMac(string(data))
}

func writeClipTextMac(s string) error {
	cmd := exec.Command("pbcopy")
	cmd.Stdin = strings.NewReader(s)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("pbcopy: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func writeClipPNGMac(pngBytes []byte) error {
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("etf-sync-clip-%d.png", time.Now().UnixNano()))
	if err := os.WriteFile(tmp, pngBytes, 0o600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	script := fmt.Sprintf(`set the clipboard to (read (POSIX file %q) as «class PNGf»)`, tmp)
	out, err := exec.Command("osascript", "-e", script).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func readClipPNGMac() ([]byte, bool) {
	tmp := filepath.Join(os.TempDir(), fmt.Sprintf("etf-sync-clip-%d.png", time.Now().UnixNano()))
	defer os.Remove(tmp)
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
		return nil, false
	}
	st, err := os.Stat(tmp)
	if err != nil || st.Size() == 0 {
		return nil, false
	}
	b, err := os.ReadFile(tmp)
	if err != nil {
		return nil, false
	}
	return b, true
}
