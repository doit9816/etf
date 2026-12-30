// Package desktop contains visual resources common to both desktop frontends.
package desktop

import (
	"embed"
	"strings"
)

//go:embed *.png
var images embed.FS

func Image(name string) []byte {
	b, err := images.ReadFile(name + ".png")
	if err != nil {
		panic(err)
	}
	return b
}

var Pages = [...]struct{ Title, Icon string }{
	{"文件互传", "transfer"}, {"磁盘共享", "disk"}, {"剪贴板同步", "clip"},
	{"截屏贴图", "shot"}, {"便签", "notes"}, {"设置", "settings"}, {"运行日志", "log"},
}

// ConnectLabel follows the same choice as the desktop connect handlers.
func ConnectLabel(ip, code, current string) string {
	if ip == "" {
		return "连接"
	}
	if code != "" && code != current {
		return "重连"
	}
	return "断开"
}

// Surface clipboard events and download progress even when the log page is closed.
func ShowInStatus(line string) bool {
	return strings.HasPrefix(line, "[剪贴板]") || strings.HasPrefix(line, "[更新] 下载")
}
