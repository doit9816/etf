package core

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var releaseVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

func newerRelease(latest, current string) bool {
	current = strings.TrimSuffix(current, "-ui")
	return releaseVersion.MatchString(current) && compareVersions(latest, current) > 0
}

func checkRelease(client *http.Client, say func(string, ...any)) (*ReleaseInfo, error) {
	info, err := apiRelease(client)
	if err == nil && releaseVersion.MatchString(info.Ver) {
		return info, nil
	}
	if err == nil {
		err = fmt.Errorf("版本号无效")
	}
	say("[更新] 版本接口不可用 (%v)，改查 GitHub 发布页", err)
	fallback := *client
	fallback.Timeout = 10 * time.Second
	fallback.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, pageErr := fallback.Head(repoPageURL)
	if pageErr != nil {
		return nil, fmt.Errorf("%v，发布页访问失败: %w", err, pageErr)
	}
	resp.Body.Close()
	loc, pageErr := resp.Location()
	prefix := strings.TrimSuffix(repoPageURL, "latest") + "tag/"
	if resp.StatusCode/100 != 3 || pageErr != nil || !strings.HasPrefix(loc.String(), prefix) {
		return nil, fmt.Errorf("%v，无法读取发布页版本 (HTTP %d)", err, resp.StatusCode)
	}
	tag := strings.TrimPrefix(loc.String(), prefix)
	ver := strings.TrimPrefix(tag, "v")
	if !releaseVersion.MatchString(ver) {
		return nil, fmt.Errorf("发布页版本号无效")
	}
	info = &ReleaseInfo{Tag: tag, Ver: ver, URL: loc.String()}
	if name := installerName(); name != "" && newerRelease(ver, AppVersion) {
		if err := pageInstaller(client, info, name); err != nil {
			say("[更新] %v，可从发布页手动下载", err)
		}
	}
	return info, nil
}

// Only enable automatic installation with a digest bound to the exact asset.
func pageInstaller(client *http.Client, info *ReleaseInfo, name string) error {
	base := strings.TrimSuffix(repoPageURL, "latest")
	resp, err := client.Get(base + "expanded_assets/" + info.Tag)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil || resp.StatusCode != 200 {
		return fmt.Errorf("无法读取安装包列表")
	}
	pattern := regexp.MustCompile(`<clipboard-copy\b[^>]*aria-label="Copy to clipboard digest for ` + regexp.QuoteMeta(name) + `"[^>]*\bvalue="(sha256:[a-fA-F0-9]{64})"`)
	digest := pattern.FindSubmatch(data)
	if digest == nil {
		return fmt.Errorf("未找到 %s 的校验值", name)
	}
	url := base + "download/" + info.Tag + "/" + name
	head, err := client.Head(url)
	if err != nil {
		return err
	}
	head.Body.Close()
	if head.StatusCode != 200 || head.ContentLength <= 0 {
		return fmt.Errorf("无法确认安装包大小")
	}
	info.Asset, info.AssetURL, info.Digest, info.Size = name, url, string(digest[1]), head.ContentLength
	return nil
}
