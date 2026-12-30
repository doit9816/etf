// core/autoupdate.go - 检查 GitHub Release 新版本并自动升级。
// 启动时静默检测 + GUI 手动检查，发现新版后下载对应平台的双击安装包，
// Windows 以延迟方式启动安装器并退出自身（避免 exe 被锁），
// macOS root 直接 installer、普通用户 open 图形安装器。
package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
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
	Digest   string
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
	say("[更新] 正在检查最新版本…")
	info, err := checkRelease(client, say)
	if err != nil {
		return nil, false, err
	}
	hasNew := newerRelease(info.Ver, AppVersion)
	if hasNew {
		say("[更新] 发现新版本 %s（当前 %s）", info.Tag, AppVersion)
	} else {
		say("[更新] 已是最新版本 %s", AppVersion)
	}
	return info, hasNew, nil
}

func installerName() string {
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
	return want
}

func apiRelease(client *http.Client) (*ReleaseInfo, error) {
	req, err := http.NewRequest("GET", repoAPI, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "etf-updater")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法访问 GitHub: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub 返回 %d", resp.StatusCode)
	}
	var rel struct {
		TagName    string `json:"tag_name"`
		HTMLURL    string `json:"html_url"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Digest string `json:"digest"`
			ID     int64  `json:"id"`
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			URL    string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, err
	}
	ver := strings.TrimPrefix(rel.TagName, "v")
	info := &ReleaseInfo{Tag: rel.TagName, Ver: ver, URL: repoPageURL}

	want := installerName()
	for _, a := range rel.Assets {
		if want != "" && a.Name == want {
			info.Digest = a.Digest
			info.Asset, info.AssetURL, info.Size, info.AssetID = a.Name, a.URL, a.Size, a.ID
			break
		}
	}

	return info, nil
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

var updateLock sync.Mutex

// DownloadInstaller keeps partial downloads across restarts, scoped to one immutable release asset.
func DownloadInstaller(info *ReleaseInfo, logf func(string, ...any)) (string, error) {
	if info == nil || info.AssetURL == "" || info.Size <= 0 || info.Asset == "" || filepath.Base(info.Asset) != info.Asset || !filepath.IsLocal(info.Asset) {
		return "", fmt.Errorf("安装包信息无效")
	}
	if !updateLock.TryLock() {
		return "", fmt.Errorf("更新包正在下载中")
	}
	defer updateLock.Unlock()
	if logf == nil {
		logf = func(string, ...any) {}
	}
	root, e := os.UserCacheDir()
	if e != nil {
		return "", e
	}
	key := sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%s/%d/%s", info.Tag, info.AssetID, info.AssetURL, info.Size, info.Digest)))
	dir := filepath.Join(root, "etf", "updates", fmt.Sprintf("%x", key[:12]))
	if e = os.MkdirAll(dir, 0700); e != nil {
		return "", e
	}
	dst := filepath.Join(dir, info.Asset)
	if info.Digest == "" {
		return "", fmt.Errorf("发布页缺少安装包校验值，请检查更新后重试")
	}
	if verifyPackage(dst, info) == nil {
		return dst, nil
	}
	urls := []string{info.AssetURL}
	if info.AssetID > 0 {
		urls = []string{fmt.Sprintf(assetAPI, info.AssetID), info.AssetURL}
	}
	client := &http.Client{}
	for attempt := 0; attempt < 5; attempt++ {
		if attempt > 0 {
			logf("[更新] 下载中断，正在重试 %d/4", attempt)
			time.Sleep(time.Second << uint(attempt-1))
		}
		e = downloadPart(client, urls[attempt%len(urls)], dst+".part", info, logf)
		if e == nil {
			if e = os.Rename(dst+".part", dst); e != nil {
				return "", e
			}
			logf("[更新] 下载完成，SHA-256 校验通过")
			return dst, nil
		}
		logf("[更新] %v", e)
	}
	return "", fmt.Errorf("下载失败：%w。再次检查更新可继续下载", e)
}

func verifyPackage(path string, info *ReleaseInfo) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(h, f)
	if e != nil {
		return e
	}
	if n != info.Size || !strings.EqualFold(info.Digest, fmt.Sprintf("sha256:%x", h.Sum(nil))) {
		return fmt.Errorf("安装包校验失败")
	}
	return nil
}

func downloadPart(client *http.Client, url, path string, info *ReleaseInfo, say func(string, ...any)) error {
	var offset int64
	if st, e := os.Stat(path); e == nil {
		offset = st.Size()
	} else if !os.IsNotExist(e) {
		return e
	}
	if offset >= info.Size {
		if verifyPackage(path, info) == nil {
			return nil
		}
		if e := os.Remove(path); e != nil {
			return e
		}
		offset = 0
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	timer := time.AfterFunc(45*time.Second, cancel)
	defer timer.Stop()
	req, e := http.NewRequestWithContext(ctx, "GET", url, nil)
	if e != nil {
		return e
	}
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("User-Agent", "etf-updater")
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, e := client.Do(req)
	if e != nil {
		return fmt.Errorf("连接下载服务器失败")
	}
	defer resp.Body.Close()
	flags := os.O_CREATE | os.O_WRONLY
	switch resp.StatusCode {
	case http.StatusPartialContent:
		want := fmt.Sprintf("bytes %d-%d/%d", offset, info.Size-1, info.Size)
		if resp.Header.Get("Content-Range") != want {
			return fmt.Errorf("服务器返回的续传范围不匹配")
		}
		flags |= os.O_APPEND
		say("[更新] 从 %.1f%% 继续下载", 100*float64(offset)/float64(info.Size))
	case http.StatusOK:
		if offset > 0 {
			say("[更新] 此地址不支持续传，重新下载")
		}
		offset = 0
		flags |= os.O_TRUNC
	default:
		return fmt.Errorf("下载服务器返回 HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != info.Size-offset {
		return fmt.Errorf("安装包响应长度不匹配")
	}
	f, e := os.OpenFile(path, flags, 0600)
	if e != nil {
		return e
	}
	got := offset
	next := (got*10/info.Size + 1) * 10
	buf := make([]byte, 128<<10)
	for got < info.Size {
		timer.Reset(45 * time.Second)
		n, readErr := resp.Body.Read(buf[:min(int64(len(buf)), info.Size-got)])
		if n > 0 {
			if _, e = f.Write(buf[:n]); e != nil {
				f.Close()
				return e
			}
			got += int64(n)
			if pct := got * 100 / info.Size; pct >= next && pct < 100 {
				say("[更新] 下载中… %d%%", pct)
				next = (pct/10 + 1) * 10
			}
		}
		if readErr != nil {
			break
		}
	}
	if e = f.Close(); e != nil {
		return e
	}
	if got != info.Size {
		return fmt.Errorf("连接中断，已保留 %d/%d 字节", got, info.Size)
	}
	if e = verifyPackage(path, info); e != nil {
		os.Remove(path)
		return e
	}
	return nil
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
