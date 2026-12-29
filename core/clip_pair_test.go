package core

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Opt-in two-host integration test; never touches the desktop clipboard.
func TestClipPair(t *testing.T) {
	self, other := os.Getenv("ETF_PAIR_LOCAL"), os.Getenv("ETF_PAIR_REMOTE")
	if self == "" || other == "" {
		t.Skip("two test hosts required")
	}
	root := t.TempDir()
	for _, k := range []string{"HOME", "LOCALAPPDATA", "XDG_CACHE_HOME"} {
		t.Setenv(k, root)
	}
	const port = "39426"
	l, e := net.Listen("tcp4", net.JoinHostPort(self, port))
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	payload := bytes.Repeat([]byte("ETF-跨平台测试-123456789"), 410000)
	dir := filepath.Join(root, "测试 目录")
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	check(os.MkdirAll(filepath.Join(dir, "空目录"), 0700))
	file := filepath.Join(dir, "内容.bin")
	check(os.WriteFile(file, payload, 0600))
	empty := filepath.Join(root, "empty.txt")
	check(os.WriteFile(empty, nil, 0600))
	var written []byte
	reused := false
	cs := NewClipSync("pair", func() ClipReadResult { return ClipReadResult{} }, func(k string, d []byte) error {
		if k != "files" {
			return fmt.Errorf("unexpected %s", k)
		}
		written = d
		return nil
	}, func() []PeerInfo { return []PeerInfo{{IP: other, Port: port}} }, func(s string) {
		t.Log(s)
		if strings.Contains(s, "已复用 4.00MB") {
			reused = true
		}
	})
	cs.EnableFiles(true)
	cs.Start()
	defer cs.Stop()
	send := func() {
		data := clipPaths([]string{dir, empty}).Data
		for i := 0; i < 25; i++ {
			err := cs.sendFilesClip(cs.stopCh, data)
			if _, ok := err.(*net.OpError); ok && strings.Contains(err.Error(), "dial") {
				time.Sleep(time.Second)
				continue
			}
			if err == nil {
				t.Fatal("expected interruption")
			}
			t.Log("interrupted", err)
			time.Sleep(500 * time.Millisecond)
			check(cs.sendFilesClip(cs.stopCh, data))
			return
		}
		t.Fatal("connection unavailable")
	}
	receive := func() {
		for i := 0; i < 2; i++ {
			l.(*net.TCPListener).SetDeadline(time.Now().Add(90 * time.Second))
			c, e := l.Accept()
			check(e)
			if c.RemoteAddr().(*net.TCPAddr).IP.String() != other {
				c.Close()
				t.Fatal("wrong peer")
			}
			if i == 0 {
				c = &pairCut{c, 5 << 20}
			}
			handleConn(c, root, func(string, ...any) {})
			if i == 0 && written != nil {
				t.Fatal("published partial file")
			}
		}
		paths, e := decodeClipPaths(written)
		check(e)
		if len(paths) != 2 || !reused {
			t.Fatal("missing roots or resume")
		}
		got, e := os.ReadFile(filepath.Join(paths[0], "内容.bin"))
		check(e)
		if !bytes.Equal(got, payload) {
			t.Fatal("payload mismatch")
		}
		st, e := os.Stat(filepath.Join(paths[0], "空目录"))
		check(e)
		if !st.IsDir() {
			t.Fatal("folder")
		}
		st, e = os.Stat(paths[1])
		check(e)
		if st.Size() != 0 {
			t.Fatal("empty file")
		}
		t.Logf("verified %d bytes SHA256 %x", len(got), sha256.Sum256(got))
	}
	t.Log("ready", self)
	if self < other {
		receive()
		send()
	} else {
		send()
		receive()
	}
}

type pairCut struct {
	net.Conn
	left int
}

func (c *pairCut) Read(b []byte) (int, error) {
	if c.left == 0 {
		c.Close()
		return 0, io.ErrUnexpectedEOF
	}
	n, e := c.Conn.Read(b[:min(len(b), c.left)])
	c.left -= n
	return n, e
}

func TestClipFilesPeerSelection(t *testing.T) {
	var peers []PeerInfo
	cs := NewClipSync("test", nil, nil, func() []PeerInfo { return peers }, nil)
	cs.Start()
	defer cs.Stop()
	cs.EnableFiles(true)
	for _, n := range []int{0, 1, 2, 3} {
		peers = make([]PeerInfo, n)
		if _, ok := cs.filePeer(); ok != (n == 1) {
			t.Fatalf("unexpected selection for %d peers", n)
		}
	}
}
