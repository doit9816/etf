package core

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const clipBlock = 4 << 20
const clipIdle = 2 * time.Minute

type clipProgress func(int, bool)

func newClipProgress(cs *ClipSync, action string, total int64, offsets []int64) clipProgress {
	var done, reused int64
	var last time.Time
	for _, n := range offsets {
		if n > 0 {
			cs.say("[剪贴板] 文件续传，正在校验已有内容")
			break
		}
	}
	return func(n int, skip bool) {
		done += int64(n)
		if skip {
			reused += int64(n)
		}
		if total > 0 && (done == total || time.Since(last) > 2*time.Second) {
			cs.say(fmt.Sprintf("[剪贴板] 文件%s %.1f%% · %s / %s · 已复用 %s", action, 100*float64(done)/float64(total), Human(done), Human(total), Human(reused)))
			last = time.Now()
		}
	}
}

// Only cached blocks need a round trip. New blocks stream without waiting for ACKs.
func sendClipBlocks(c net.Conn, in io.Reader, size, cached int64, buf []byte, progress clipProgress) error {
	if cached < 0 || cached > size {
		return errors.New("无效的续传位置")
	}
	for pos := int64(0); pos < size; {
		block := buf[:min(int64(len(buf)), size-pos)]
		if _, e := io.ReadFull(in, block); e != nil {
			return e
		}
		sum := sha256.Sum256(block)
		c.SetDeadline(time.Now().Add(clipIdle))
		if _, e := c.Write(sum[:]); e != nil {
			return e
		}
		length := len(block)
		pos += int64(length)
		var reply [1]byte
		if pos <= cached {
			if _, e := io.ReadFull(c, reply[:]); e != nil {
				return e
			}
			if reply[0] > 1 {
				return errors.New("无效的续传响应")
			}
		}
		if reply[0] == 0 {
			for len(block) > 0 {
				c.SetWriteDeadline(time.Now().Add(clipIdle))
				n := min(len(block), 64<<10)
				if _, e := c.Write(block[:n]); e != nil {
					return e
				}
				block = block[n:]
			}
		}
		progress(length, reply[0] == 1)
	}
	return nil
}
func receiveClipBlocks(c net.Conn, r io.Reader, out *os.File, size, cached int64, buf []byte, progress clipProgress) error {
	for pos := int64(0); pos < size; {
		c.SetDeadline(time.Now().Add(clipIdle))
		var want [32]byte
		if _, e := io.ReadFull(r, want[:]); e != nil {
			return e
		}
		block := buf[:min(int64(len(buf)), size-pos)]
		skip := false
		if pos+int64(len(block)) <= cached {
			if _, e := out.ReadAt(block, pos); e != nil {
				return e
			}
			skip = sha256.Sum256(block) == want
			var reply [1]byte
			if skip {
				reply[0] = 1
			}
			if _, e := c.Write(reply[:]); e != nil {
				return e
			}
		}
		if !skip {
			for remaining := block; len(remaining) > 0; {
				c.SetReadDeadline(time.Now().Add(clipIdle))
				n, e := r.Read(remaining)
				remaining = remaining[n:]
				if e != nil && len(remaining) > 0 {
					return e
				}
			}
			if sha256.Sum256(block) != want {
				return errors.New("文件分块校验失败")
			}
			if _, e := out.WriteAt(block, pos); e != nil {
				return e
			}
		}
		pos += int64(len(block))
		progress(len(block), skip)
	}
	return out.Truncate(size)
}

// Staging uses numbered files only. Peer-supplied names are used solely in
// the fresh output directory after the entire batch is verified.
type clipCache struct {
	dir     string
	offsets []int64
}

var clipCacheLock sync.Mutex

func (b *clipCache) path(i int) string { return filepath.Join(b.dir, fmt.Sprintf("%d.part", i)) }
func (b *clipCache) close()            { os.Chtimes(b.dir, time.Now(), time.Now()); clipCacheLock.Unlock() }
func openClipCache(host string, files []fileInfo, total int64) (*clipCache, error) {
	if !clipCacheLock.TryLock() {
		return nil, errors.New("正在接收其他文件")
	}
	ok := false
	defer func() {
		if !ok {
			clipCacheLock.Unlock()
		}
	}()
	root, e := os.UserCacheDir()
	if e != nil {
		return nil, e
	}
	root = filepath.Join(root, "etf", "clipboard-v2")
	if e = os.MkdirAll(root, 0700); e != nil {
		return nil, e
	}
	entries, _ := os.ReadDir(root)
	for _, d := range entries {
		if !d.IsDir() || (!strings.HasPrefix(d.Name(), "partial-") && !strings.HasPrefix(d.Name(), "etf-clipboard-")) {
			continue
		}
		if st, e := d.Info(); e == nil && time.Since(st.ModTime()) > 24*time.Hour {
			os.RemoveAll(filepath.Join(root, d.Name()))
		}
	}
	data, _ := json.Marshal(files)
	b := &clipCache{dir: filepath.Join(root, fmt.Sprintf("partial-%x", sha256.Sum256(append(data, host...)))), offsets: make([]int64, len(files))}
	if e = os.Mkdir(b.dir, 0700); e != nil && !os.IsExist(e) {
		return nil, e
	}
	if st, e := os.Lstat(b.dir); e != nil || !st.IsDir() {
		return nil, errors.New("缓存目录不可用")
	}
	for i, f := range files {
		if f.Size < 0 {
			continue
		}
		st, e := os.Lstat(b.path(i))
		if os.IsNotExist(e) {
			continue
		}
		if e != nil || !st.Mode().IsRegular() || st.Size() > f.Size {
			return nil, errors.New("缓存文件异常")
		}
		b.offsets[i] = st.Size()
		total -= st.Size()
	}
	if cap, e := GetDiskCapacity(root); e == nil && uint64(total) > cap.Available {
		return nil, fmt.Errorf("缓存盘空间不足，还需 %s，可用 %s", Human(total), Human(int64(cap.Available)))
	}
	ok = true
	return b, nil
}
func (b *clipCache) receive(c net.Conn, r io.Reader, files []fileInfo, progress clipProgress) error {
	buf := make([]byte, clipBlock)
	for i, f := range files {
		if f.Size < 0 {
			continue
		}
		out, e := os.OpenFile(b.path(i), os.O_CREATE|os.O_RDWR, 0600)
		if e != nil {
			return e
		}
		e = receiveClipBlocks(c, r, out, f.Size, b.offsets[i], buf, progress)
		ce := out.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return ce
		}
	}
	return nil
}
func (b *clipCache) finish(files []fileInfo) (string, []string, error) {
	dir, e := os.MkdirTemp(filepath.Dir(b.dir), "etf-clipboard-")
	if e != nil {
		return "", nil, e
	}
	var roots []string
	for i, f := range files {
		dst := filepath.Join(dir, filepath.FromSlash(f.Name))
		if !strings.Contains(f.Name, "/") {
			roots = append(roots, dst)
		}
		if f.Size < 0 {
			e = os.Mkdir(dst, 0700)
		} else if _, err := os.Lstat(dst); !os.IsNotExist(err) {
			e = errors.New("目标文件冲突")
		} else {
			e = os.Rename(b.path(i), dst)
		}
		if e != nil {
			os.RemoveAll(dir)
			return "", nil, e
		}
	}
	os.Remove(b.dir)
	return dir, roots, nil
}
