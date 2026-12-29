package core

import (
	"bytes"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClipFileValidation(t *testing.T) {
	for _, files := range [][]fileInfo{{{"../x", 2}}, {{"/x", 0}}, {{"x:y", 0}}, {{"a", -2}}, {{"a", math.MaxInt64}, {"b", 1}}, {{"a", 0}, {"A", 0}}} {
		if _, e := validateClipList(files); e == nil {
			t.Fatal(files)
		}
	}
	if n, e := validateClipList([]fileInfo{{"big", 5 << 30}, {"folder", -1}}); e != nil || n != 5<<30 {
		t.Fatal(n, e)
	}
}
func TestClipFilesRoundTrip(t *testing.T) {
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	host, port, _ := net.SplitHostPort(l.Addr().String())
	peers := func() []PeerInfo { return []PeerInfo{{IP: host, Port: port}} }
	src := t.TempDir()
	folder := filepath.Join(src, "中文 1")
	if e = os.MkdirAll(filepath.Join(folder, "empty"), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(folder, "hello"), []byte("hello"), 0600); e != nil {
		t.Fatal(e)
	}
	other := filepath.Join(src, "b")
	if e = os.WriteFile(other, nil, 0600); e != nil {
		t.Fatal(e)
	}
	out := make(chan []byte, 1)
	cs := NewClipSync("test", func() ClipReadResult { return ClipReadResult{} }, func(kind string, b []byte) error {
		if kind == "files" {
			out <- b
		}
		return nil
	}, peers, func(s string) { t.Log(s) })
	cs.Start()
	defer cs.Stop()
	if _, ok := cs.filePeer(); ok {
		t.Fatal("enabled by default")
	}
	cs.EnableFiles(true)
	go func() {
		c, e := l.Accept()
		if e == nil {
			handleConn(c, src, func(string, ...any) {})
		}
	}()
	if e = cs.sendFilesClip(cs.stopCh, clipPaths([]string{folder, other}).Data); e != nil {
		t.Fatal(e)
	}
	select {
	case b := <-out:
		paths, e := decodeClipPaths(b)
		if e != nil || len(paths) != 2 {
			t.Fatal(paths, e)
		}
		defer os.RemoveAll(filepath.Dir(paths[0]))
		data, e := os.ReadFile(filepath.Join(paths[0], "hello"))
		if e != nil || string(data) != "hello" {
			t.Fatal(e)
		}
		if _, e = os.Stat(filepath.Join(paths[0], "empty")); e != nil {
			t.Fatal(e)
		}
		if _, e = os.Stat(paths[1]); e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("clipboard not written")
	}
}

func TestClipFilesResume(t *testing.T) {
	f, e := os.CreateTemp(t.TempDir(), "partial")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	run := func(data string, size, cached int64, wantSkip int, interrupted bool) {
		t.Helper()
		a, b := net.Pipe()
		defer a.Close()
		defer b.Close()
		sent := make(chan error, 1)
		go func() {
			sent <- sendClipBlocks(a, bytes.NewBufferString(data), size, cached, make([]byte, 4), func(int, bool) {})
			a.Close()
		}()
		skipped := 0
		err := receiveClipBlocks(b, b, f, size, cached, make([]byte, 4), func(n int, skip bool) {
			if skip {
				skipped += n
			}
		})
		b.Close()
		sendErr := <-sent
		if interrupted {
			if err == nil || sendErr == nil {
				t.Fatal("expected interrupted stream")
			}
			return
		}
		if err != nil || sendErr != nil || skipped != wantSkip {
			t.Fatal(err, sendErr, skipped)
		}
		got, e := io.ReadAll(io.NewSectionReader(f, 0, size))
		if e != nil || string(got) != data {
			t.Fatal(e, string(got))
		}
	}
	run("abcdefgh", 11, 0, 0, true)
	st, e := f.Stat()
	if e != nil || st.Size() != 8 {
		t.Fatal("missing partial file")
	}
	run("abcdEFGHijk", 11, 8, 4, false)
	run("abcdEFGHijk", 11, 11, 11, false)
}

// Opt-in because this test writes more than 2 GiB.
type clipZeroReader struct{}

func (clipZeroReader) Read(b []byte) (int, error) { clear(b); return len(b), nil }
func TestClipFilesLargeStream(t *testing.T) {
	if os.Getenv("ETF_TEST_LARGE") != "1" {
		t.Skip("set ETF_TEST_LARGE=1 for disk test")
	}
	const size = int64(2<<30) + 12345
	f, e := os.CreateTemp(t.TempDir(), "big")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	result := make(chan error, 1)
	go func() {
		defer a.Close()
		result <- sendClipBlocks(a, clipZeroReader{}, size, 0, make([]byte, clipBlock), func(int, bool) {})
	}()
	if e = receiveClipBlocks(b, b, f, size, 0, make([]byte, clipBlock), func(int, bool) {}); e != nil {
		t.Fatal(e)
	}
	if e = <-result; e != nil {
		t.Fatal(e)
	}
	if st, e := f.Stat(); e != nil || st.Size() != size {
		t.Fatalf("size mismatch: %v %v", st, e)
	}
}
