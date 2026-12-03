// core/autoupdate.go - 检查 GitHub Release 新版本并自动升级。
// 启动时静默检测 + GUI 手动检查，发现新版后下载对应平台的双击安装包，
// Windows 以延迟方式启动安装器并退出自身（避免 exe 被锁），
// macOS root 直接 installer、普通用户 open 图形安装器。
package core

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// AppVersion: 程序版本号（如 "1.0.14"），构建时通过
// -ldflags "-X core.AppVersion=x.y.z" 注入；开发版默认 0.0.0（不参与静默提示）
var AppVersion = "0.0.0"

const (
	repoAPI     = "https://api.github.com/repos/doit9816/etf/releases/latest"
	assetAPI    = "https://api.github.com/repos/doit9816/etf/releases/assets/%d"
	repoPageURL = "https://github.com/doit9816/etf/releases/latest"
)

// ReleaseInfo: GitHub latest release 的关键信息
type ReleaseInfo struct {
	Tag      string // 如 v1.0.15
	Ver      string // 如 1.0.15
	URL      string // Release 页面
	Asset    string // 匹配当前平台的安装包名（空=该平台无自动升级）
	AssetURL string // 安装包下载地址（browser_download_url，走 github.com，国内常被墙）
	AssetID  int64  // GitHub asset id，用于走 api.github.com 拿 CDN 直链（国内可达）
	Size     int64  // 安装包字节数
}

// CheckUpdate: 查询 GitHub 最新 Release，返回 (信息, 是否可升级, 错误)。
// Linux 无自动升级安装包时也返回信息（Asset 为空，GUI 引导去网页下载）。
func CheckUpdate(logf func(string, ...any)) (*ReleaseInfo, bool, error) {
	say := func(f string, a ...any) {
		if logf != nil {
			logf(f, a...)
		}
	}
	client := &http.Client{Timeout: 20 * time.Second}
	req, err := http.NewRequest("GET", repoAPI, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "etf-updater")
	say("[更新] 正在检查最新版本…")
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("无法访问 GitHub: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("GitHub 返回 %d", resp.StatusCode)
	}
	var rel struct {
		TagName    string `json:"tag_name"`
		HTMLURL    string `json:"html_url"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
			Size int64  `json:"size"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, false, err
	}
	ver := strings.TrimPrefix(rel.TagName, "v")
	info := &ReleaseInfo{Tag: rel.TagName, Ver: ver, URL: repoPageURL}

	// 按当前平台挑安装包
	want := ""
	switch runtime.GOOS {
	case "windows":
		want = "etf-windows-setup.exe"
	case "darwin":
		if runtime.GOARCH == "arm64" {
			want = "etf-darwin-arm64.pkg"
		} else {
			want = "etf-darwin-amd64.pkg"
		}
	}
	for _, a := range rel.Assets {
		if want != "" && a.Name == want {
			info.Asset, info.AssetURL, info.Size, info.AssetID = a.Name, a.URL, a.Size, a.ID
			break
		}
	}

	hasNew := false
	// 开发构建（版本非 x.y.z 格式，如 0.0.0 / main）不提示升级，避免误报
	if cur, _ := regexp.MatchString(`^\d+\.\d+\.\d+$`, AppVersion); cur {
		hasNew = compareVersions(ver, AppVersion) > 0
	}
	if hasNew {
		say("[更新] 发现新版本 %s（当前 %s）", rel.TagName, AppVersion)
	} else {
		say("[更新] 已是最新版本 %s", AppVersion)
	}
	return info, hasNew, nil
}

// compareVersions: 语义化版本比较（按 "." 分段转数字，段数不齐补 0）。
// 返回 a>b:1, a<b:-1, 相等:0；非数字段按 0 处理。
func compareVersions(a, b string) int {
	as := strings.Split(strings.TrimPrefix(a, "v"), ".")
	bs := strings.Split(strings.TrimPrefix(b, "v"), ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		ai, bi := 0, 0
		if i < len(as) {
			ai, _ = strconv.Atoi(strings.TrimSpace(as[i]))
		}
		if i < len(bs) {
			bi, _ = strconv.Atoi(strings.TrimSpace(bs[i]))
		}
		if ai != bi {
			if ai > bi {
				return 1
			}
			return -1
		}
	}
	return 0
}

// DownloadInstaller: 下载安装包到临时目录，返回文件路径。
// 下载过程中按进度写日志（约每 10% 一次）。
func DownloadInstaller(info *ReleaseInfo, logf func(string, ...any)) (string, error) {
	if info.AssetURL == "" {
		return "", fmt.Errorf("当前平台(%s/%s)没有自动升级安装包", runtime.GOOS, runtime.GOARCH)
	}
	say := func(f string, a ...any) {
		if logf != nil {
			logf(f, a...)
		}
	}
	client := &http.Client{Timeout: 10 * time.Minute}
	say("[更新] 正在下载 %s（%.1f MB）…", info.Asset, float64(info.Size)/1024/1024)

	// browser_download_url 走 github.com，国内常被墙导致下载卡死。
	// 优先经 api.github.com 的 asset 接口（可达）拿 302 跳转后的 CDN 直链，
	// 该 CDN（release-assets.githubusercontent.com）国内通常可达。
	downloadURL := info.AssetURL
	if info.AssetID > 0 {
		apiURL := fmt.Sprintf(assetAPI, info.AssetID)
		if req, e := http.NewRequest("GET", apiURL, nil); e == nil {
			req.Header.Set("Accept", "application/octet-stream")
			req.Header.Set("User-Agent", "etf-updater")
			noRedirect := &http.Client{
				Timeout: 30 * time.Second,
				CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
			}
			if r, e := noRedirect.Do(req); e == nil {
				if loc := r.Header.Get("Location"); (r.StatusCode == http.StatusFound || r.StatusCode == http.StatusTemporaryRedirect) && loc != "" {
					downloadURL = loc
					say("[更新] 已切换到加速下载地址")
				}
				_ = r.Body.Close()
			}
		}
	}

	resp, err := client.Get(downloadURL)
	if err != nil && downloadURL != info.AssetURL {
		say("[更新] 加速地址不可用，回退默认地址: %v", err)
		resp, err = client.Get(info.AssetURL)
	}
	if err != nil {
		return "", fmt.Errorf("下载失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载失败: HTTP %d", resp.StatusCode)
	}
	tmp, err := os.MkdirTemp("", "etf-update-")
	if err != nil {
		return "", err
	}
	dst := filepath.Join(tmp, info.Asset)
	f, err := os.Create(dst)
	if err != nil {
		return "", err
	}
	defer f.Close()

	var got int64
	buf := make([]byte, 256*1024)
	nextMark := info.Size / 10
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return "", werr
			}
			got += int64(n)
			if info.Size > 0 && got >= nextMark && got < info.Size {
				say("[更新] 下载中… %d%%", got*100/info.Size)
				nextMark += info.Size / 10
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", rerr
		}
	}
	if info.Size > 0 && got != info.Size {
		return "", fmt.Errorf("下载不完整: %d/%d 字节", got, info.Size)
	}
	say("[更新] 下载完成: %s", dst)
	return dst, nil
}

// ApplyUpdate: 启动安装包升级。Windows 下会安排 2 秒后启动安装器，
// 调用方应在返回后立即退出程序，让安装器能覆盖被锁定的 exe。
func ApplyUpdate(instPath string, logf func(string, ...any)) error {
	say := func(f string, a ...any) {
		if logf != nil {
			logf(f, a...)
		}
	}
	switch runtime.GOOS {
	case "windows":
		// 延迟 2 秒启动安装器：给本程序退出时间，否则 exe 被锁覆盖失败
		cmd := exec.Command("cmd", "/c",
			fmt.Sprintf(`timeout /t 2 /nobreak >nul & start "" "%s"`, instPath))
		cmd.SysProcAttr = hideWindowAttr()
		if err := cmd.Start(); err != nil {
			return err
		}
		say("[更新] 安装包已启动，本程序即将退出并升级…")
		return nil
	case "darwin":
		if os.Geteuid() == 0 || os.Getuid() == 0 {
			// root（sudo 启动）直接静默安装
			out, err := runCmd("installer", "-pkg", instPath, "-target", "/")
			if err != nil {
				return fmt.Errorf("%v: %s", err, tailLine(out))
			}
			say("[更新] 升级完成，请重新启动 etf 快传")
			return nil
		}
		// 普通用户打开图形安装器（弹系统授权，用户点安装）
		if err := exec.Command("open", instPath).Start(); err != nil {
			return err
		}
		say("[更新] 已打开系统安装器，按提示安装后重新启动 etf 快传")
		return nil
	default:
		return fmt.Errorf("当前平台请到 %s 手动下载升级", repoPageURL)
	}
}
