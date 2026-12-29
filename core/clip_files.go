package core

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (cs *ClipSync) EnableFiles(on bool) { cs.files.Store(on) }
func clipPaths(paths []string) ClipReadResult {
	b, _ := json.Marshal(paths)
	return ClipReadResult{Kind: "files", Data: b, Ok: len(paths) > 0}
}
func decodeClipPaths(data []byte) ([]string, error) {
	var paths []string
	if json.Unmarshal(data, &paths) != nil || len(paths) == 0 || len(paths) > 4096 {
		return nil, errors.New("文件列表无效")
	}
	for _, p := range paths {
		if !filepath.IsAbs(p) || strings.ContainsRune(p, 0) {
			return nil, errors.New("文件路径无效")
		}
	}
	return paths, nil
}
func (cs *ClipSync) filePeer() (PeerInfo, bool) {
	if !cs.files.Load() || !cs.IsRunning() || cs.peers == nil {
		return PeerInfo{}, false
	}
	ps := cs.peers()
	if len(ps) != 1 {
		return PeerInfo{}, false
	}
	return ps[0], true
}
func validateClipList(files []fileInfo) (int64, error) {
	var total int64
	if len(files) == 0 || len(files) > 4096 {
		return 0, errors.New("单次最多 4096 项")
	}
	seen := map[string]bool{}
	for _, f := range files {
		n := f.Name
		if n == "" || len(n) > 4096 || strings.ContainsAny(n, "\\:\x00") || !filepath.IsLocal(filepath.FromSlash(n)) {
			return 0, errors.New("不支持的文件路径")
		}
		for _, part := range strings.Split(n, "/") {
			if part == "" || part == "." || part == ".." || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
				return 0, errors.New("不支持的文件名")
			}
		}
		key := strings.ToLower(n)
		if seen[key] {
			return 0, errors.New("存在重名文件，请分开复制")
		}
		seen[key] = true
		if f.Size < -1 || f.Size > math.MaxInt64-total {
			return 0, errors.New("文件大小无效或总大小溢出")
		}
		if f.Size > 0 {
			total += f.Size
		}
	}
	return total, nil
}
func clipManifest(paths []string) ([]fileInfo, []string, error) {
	var files []fileInfo
	var src []string
	for _, root := range paths {
		if strings.HasPrefix(filepath.Base(filepath.Dir(root)), "etf-clipboard-") {
			return nil, nil, errors.New("请先粘贴到本机目录再转发")
		}
		if strings.HasPrefix(root, "\\") || filepath.Dir(root) == root {
			return nil, nil, errors.New("不支持网络路径或整盘复制")
		}
		err := filepath.Walk(root, func(p string, info os.FileInfo, e error) error {
			if e != nil {
				return e
			}
			if len(files) >= 4096 {
				return errors.New("单次最多 4096 项")
			}
			if !info.Mode().IsRegular() && !info.IsDir() {
				return errors.New("不支持链接或特殊文件")
			}
			rel, e := filepath.Rel(filepath.Dir(root), p)
			if e != nil {
				return e
			}
			size := info.Size()
			if info.IsDir() {
				size = -1
			}
			files = append(files, fileInfo{Name: filepath.ToSlash(rel), Size: size})
			src = append(src, p)
			return nil
		})
		if err != nil {
			return nil, nil, err
		}
	}
	_, e := validateClipList(files)
	return files, src, e
}
func (cs *ClipSync) sendFilesClip(stop <-chan struct{}, data []byte) error {
	p, ok := cs.filePeer()
	if !ok {
		return errors.New("请只连接一台在线设备")
	}
	paths, e := decodeClipPaths(data)
	if e != nil {
		return e
	}
	files, src, e := clipManifest(paths)
	if e != nil {
		return e
	}
	hb, e := json.Marshal(header{Op: "clip-files-v2", Files: files})
	if e != nil || len(hb) > maxHeader {
		return errors.New("文件列表过大")
	}
	c, e := net.DialTimeout("tcp", net.JoinHostPort(p.IP, p.Port), 3*time.Second)
	if e != nil {
		return e
	}
	defer c.Close()
	defer cs.watchFiles(c, stop)()
	c.SetDeadline(time.Now().Add(15 * time.Second))
	if _, e = io.WriteString(c, magic); e != nil {
		return e
	}
	if e = binary.Write(c, binary.BigEndian, uint32(len(hb))); e != nil {
		return e
	}
	if _, e = c.Write(hb); e != nil {
		return e
	}
	var ack [4]byte
	if _, e = io.ReadFull(c, ack[:]); e != nil || string(ack[:]) != "RDY2" {
		return errors.New("对方未就绪，请检查两端版本、文件同步开关和磁盘空间")
	}
	c.SetDeadline(time.Now().Add(2 * time.Minute))
	offsets := make([]int64, len(files))
	if e = binary.Read(c, binary.BigEndian, offsets); e != nil {
		return e
	}
	total, _ := validateClipList(files)
	progress := newClipProgress(cs, "发送", total, offsets)
	buf := make([]byte, clipBlock)
	for i, f := range files {
		if f.Size < 0 {
			continue
		}
		peer, ok := cs.filePeer()
		if !ok || peer.IP != p.IP {
			return errors.New("同步已关闭或设备变化")
		}
		in, e := os.Open(src[i])
		if e != nil {
			return e
		}
		e = sendClipBlocks(c, in, f.Size, offsets[i], buf, progress)
		in.Close()
		if e != nil {
			return e
		}
	}
	if _, e = io.ReadFull(c, ack[:]); e != nil || string(ack[:]) != "ACK1" {
		return errors.New("对方未确认写入剪贴板")
	}
	cs.say("[剪贴板] 文件已送达，可在对端粘贴")
	return nil
}
func (cs *ClipSync) receiveFilesClip(c net.Conn, r io.Reader, files []fileInfo) error {
	p, ok := cs.filePeer()
	host, _, _ := net.SplitHostPort(c.RemoteAddr().String())
	if !ok || host != p.IP || !cs.receiving.CompareAndSwap(false, true) {
		return nil
	}
	defer cs.receiving.Store(false)
	total, e := validateClipList(files)
	if e != nil {
		return e
	}
	cache, e := openClipCache(host, files, total)
	if e != nil {
		return e
	}
	defer cache.close()
	cs.mu.Lock()
	stop := cs.stopCh
	cs.mu.Unlock()
	defer cs.watchFiles(c, stop)()
	before := cs.readClip()
	var seq uint32
	if cs.sequence != nil {
		seq = cs.sequence()
	}
	c.SetDeadline(time.Now().Add(2 * time.Minute))
	if _, e = io.WriteString(c, "RDY2"); e != nil {
		return e
	}
	if e = binary.Write(c, binary.BigEndian, cache.offsets); e != nil {
		return e
	}
	progress := newClipProgress(cs, "接收", total, cache.offsets)
	if e = cache.receive(c, r, files, progress); e != nil {
		return fmt.Errorf("重新复制同一批文件可续传：%w", e)
	}
	cs.transfer.Lock()
	defer cs.transfer.Unlock()
	now := cs.readClip()
	peer, ok := cs.filePeer()
	if !ok || peer.IP != host || cs != gClipSync.Load() || now.Revision != before.Revision || clipFingerprint(now.Kind, now.Data) != clipFingerprint(before.Kind, before.Data) || (cs.sequence != nil && seq != cs.sequence()) {
		return errors.New("设备或剪贴板已变化，取消写入")
	}
	dir, paths, e := cache.finish(files)
	if e != nil {
		return e
	}
	data := clipPaths(paths).Data
	if e = cs.writeClip("files", data); e != nil {
		os.RemoveAll(dir)
		return e
	}

	time.AfterFunc(24*time.Hour, func() { os.RemoveAll(dir) })
	actual := cs.readClip()
	cs.mu.Lock()
	cs.lastFileRevision = actual.Revision
	cs.lastLocalFP = clipFingerprint("files", data)
	cs.mu.Unlock()
	cs.say("[剪贴板] 文件已就绪，请在文件夹中粘贴（缓存保留 24 小时）")
	_, e = io.WriteString(c, "ACK1")
	return e
}

// Close blocked transfers promptly on disconnect or opt-out.
func (cs *ClipSync) watchFiles(c net.Conn, stop <-chan struct{}) func() {
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-stop:
				c.Close()
				return
			case <-ticker.C:
				if !cs.files.Load() {
					c.Close()
					return
				}
			}
		}
	}()
	return func() { close(done) }
}
