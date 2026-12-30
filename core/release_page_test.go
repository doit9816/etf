package core

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type releaseTransport func(*http.Request) *http.Response

func (f releaseTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }

func TestReleaseFallback(t *testing.T) {
	if !newerRelease("1.0.45", "1.0.44-ui") || newerRelease("1.0.45", "1.0.45-ui") || newerRelease("1.0.45", "main") {
		t.Fatal("version comparison")
	}
	client := &http.Client{Transport: releaseTransport(func(r *http.Request) *http.Response {
		resp := &http.Response{StatusCode: 403, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("")), Request: r}
		switch r.URL.String() {
		case repoPageURL:
			resp.StatusCode = 302
			resp.Header.Set("Location", "/doit9816/etf/releases/tag/v1.0.45")
		case repoAPI:
		default:
			resp.StatusCode = 200
			resp.Body = io.NopCloser(strings.NewReader(`<clipboard-copy aria-label="Copy to clipboard digest for other.exe" value="sha256:` + strings.Repeat("a", 64) + `">`))
		}
		return resp
	})}
	info, err := checkRelease(client, t.Logf)
	if err != nil || info.Tag != "v1.0.45" {
		t.Fatal(info, err)
	}
	if pageInstaller(client, info, "setup.exe") == nil || info.AssetURL != "" || info.Digest != "" {
		t.Fatal("must reject a different asset's digest")
	}
}
