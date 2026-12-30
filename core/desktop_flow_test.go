package core

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Use the real protocol and handlers, but bind only to loopback.
func TestDesktopFileTransfer(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go handleConn(conn, dst, func(string, ...any) {})
		}
	}()
	addr := l.Addr().String()
	remote, err := QueryReceiveCapacity(addr)
	if err != nil {
		t.Fatal(err)
	}
	local, err := GetDiskCapacity(dst)
	if err != nil || remote.Total == 0 || remote.Total != local.Total {
		t.Fatalf("receive capacity %v local %v: %v", remote, local, err)
	}
	data := [][]byte{[]byte("你好"), bytes.Repeat([]byte("etf"), 400000)}
	paths := []string{filepath.Join(src, "传输 1.txt"), filepath.Join(src, "data.bin")}
	for i, path := range paths {
		if err := os.WriteFile(path, data[i], 0600); err != nil {
			t.Fatal(err)
		}
	}
	completed := 0
	err = SendFiles(addr, paths, func(p SendProgress) {
		if p.DoneFile {
			completed++
		}
	})
	if err != nil || completed != len(paths) {
		t.Fatalf("%d files sent: %v", completed, err)
	}
	for i, path := range paths {
		got, err := os.ReadFile(filepath.Join(dst, filepath.Base(path)))
		if err != nil || !bytes.Equal(got, data[i]) {
			t.Fatalf("file %d mismatch: %v", i, err)
		}
	}
}

func TestDesktopShare(t *testing.T) {
	dir := t.TempDir()
	const code = "test-local"
	client := http.Client{Timeout: 5 * time.Second}
	for _, ro := range []bool{false, true} {
		share, err := StartShare("127.0.0.1", "0", dir, code, ro, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer share.Stop()
		remote, err := RemoteShareCapacity(share.listener.Addr().String(), code)
		if err != nil {
			t.Fatal(err)
		}
		local, err := GetDiskCapacity(dir)
		if err != nil || remote.Total == 0 || remote.Total != local.Total {
			t.Fatalf("share capacity %v local %v: %v", remote, local, err)
		}
		request := func(method, body string, status int) string {
			t.Helper()
			req, err := http.NewRequest(method, share.Addr+"/sample.txt", bytes.NewBufferString(body))
			if err != nil {
				t.Fatal(err)
			}
			req.SetBasicAuth("etf", code)
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			got, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != status {
				t.Fatalf("%s %v: %v", method, resp.Status, err)
			}
			return string(got)
		}
		if ro {
			request("PUT", "changed", 403)
		} else {
			request("PUT", "shared", 201)
		}
		if request("GET", "", 200) != "shared" {
			t.Fatal("unexpected shared file contents")
		}
	}
}

func TestDesktopPreferredNodes(t *testing.T) {
	ranked := []nodeLat{{"fast", 1}, {"second", 2}, {"common", 5}, {"common2", 8}, {"down", -1}}
	original := slices.Clone(ranked)
	preferReachable(ranked, nil)
	if !slices.Equal(ranked, original) {
		t.Fatal("changed automatic selection")
	}
	preferReachable(ranked, []string{"down", "common2", "unlisted", "common"})
	if !slices.Equal(ranked, []nodeLat{{"common", 5}, {"common2", 8}, {"fast", 1}, {"second", 2}, {"down", -1}}) {
		t.Fatalf("unexpected preference/fallback order %v", ranked)
	}
}
