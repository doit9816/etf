package core

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestDownloadInstallerResume(t *testing.T) {
	root := t.TempDir()
	for _, k := range []string{"LOCALAPPDATA", "HOME", "XDG_CACHE_HOME"} {
		t.Setenv(k, root)
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Length", "6")
			w.Write([]byte("abc"))
			return
		}
		if r.Header.Get("Range") != "bytes=3-" {
			t.Errorf("range: %q", r.Header.Get("Range"))
		}
		w.Header().Set("Content-Range", "bytes 3-5/6")
		w.WriteHeader(206)
		w.Write([]byte("def"))
	}))
	defer srv.Close()
	i := &ReleaseInfo{Asset: "test.exe", AssetURL: srv.URL, Size: 6, Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("abcdef")))}
	for j := 0; j < 2; j++ {
		p, e := DownloadInstaller(i, nil)
		if e != nil {
			t.Fatal(e)
		}
		b, e := os.ReadFile(p)
		if e != nil || string(b) != "abcdef" {
			t.Fatal(e, string(b))
		}
	}
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}
func TestDownloadPartValidation(t *testing.T) {
	for _, tc := range []struct {
		name             string
		status           int
		span, body, want string
		ok               bool
	}{
		{"ignored", 200, "", "abcdef", "abcdef", true},
		{"wrong start", 206, "bytes 2-5/6", "cdef", "abc", false},
		{"bad digest", 206, "bytes 3-5/6", "xxx", "", false},
		{"temporary", 503, "", "", "abc", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Range", tc.span)
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			p := filepath.Join(t.TempDir(), "x.part")
			if e := os.WriteFile(p, []byte("abc"), 0600); e != nil {
				t.Fatal(e)
			}
			i := &ReleaseInfo{Size: 6, Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("abcdef")))}
			e := downloadPart(srv.Client(), srv.URL, p, i, func(string, ...any) {})
			got, _ := os.ReadFile(p)
			if (e == nil) != tc.ok || string(got) != tc.want {
				t.Fatalf("%v %q", e, got)
			}
		})
	}
}
