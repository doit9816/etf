package core

import (
	"fmt"
	"net"
	"sync"
	"testing"
	"time"
)

// TestClipSyncReceiveAndLoopGuard: 完整验证收发链路 + 回环抑制。
func TestClipSyncReceiveAndLoopGuard(t *testing.T) {
	// 找一个空闲端口
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	// 启动接收端（用临时目录）
	say := func(s string) {}
	rl, err := StartReceiver("", t.TempDir(), say)
	if err != nil {
		// 用具体端口重试
		rl, err = startReceiverOn(addr, say)
		if err != nil {
			t.Fatal(err)
		}
	}
	defer rl.Stop()

	// 本机剪贴板状态（mock）
	var mu sync.Mutex
	local := ClipReadResult{}
	var writes []clipData
	broadcastCount := 0

	readClip := func() ClipReadResult {
		mu.Lock()
		defer mu.Unlock()
		return local
	}
	writeClip := func(kind string, data []byte) error {
		mu.Lock()
		defer mu.Unlock()
		local = ClipReadResult{Kind: kind, Data: append([]byte(nil), data...), Ok: true}
		writes = append(writes, clipData{Kind: kind, Data: data})
		return nil
	}
	peersFunc := func() []PeerInfo {
		mu.Lock()
		defer mu.Unlock()
		broadcastCount++
		return nil // 无对端，只验证接收与抑制
	}

	cs := NewClipSync("tester", readClip, writeClip, peersFunc, say)
	cs.Start()
	defer cs.Stop()

	// 模拟对端发来一条文本
	sendClip(rl.Addr(), "text", []byte("hello-from-peer"), "peerA", 1)
	time.Sleep(1500 * time.Millisecond) // 等接收 + 至少 2 个轮询周期

	mu.Lock()
	defer mu.Unlock()
	if len(writes) == 0 {
		t.Fatal("接收端未写入剪贴板")
	}
	if string(writes[0].Data) != "hello-from-peer" {
		t.Fatalf("写入内容不符: %q", writes[0].Data)
	}
	// 关键：轮询读到的是刚写入的远端内容，应被抑制，不应触发广播
	if broadcastCount > 0 {
		t.Fatalf("回环抑制失败：轮询触发了 %d 次广播（应为 0）", broadcastCount)
	}
	fmt.Printf("OK: 收到并写入 %q，回环广播次数=%d\n", writes[0].Data, broadcastCount)
}

// TestClipSyncLoopGuardWithFormatChange: 模拟大图格式转换——回读内容与收到内容不同，
// 验证静默期仍能抑制回环广播。
func TestClipSyncLoopGuardWithFormatChange(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	rl, err := startReceiverOn(addr, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	defer rl.Stop()

	var mu sync.Mutex
	// 关键：readClip 返回的字节与收到的不同（模拟 PNG 写入后被重新编码）
	local := ClipReadResult{}
	broadcastCount := 0
	readClip := func() ClipReadResult {
		mu.Lock()
		defer mu.Unlock()
		return local
	}
	writeClip := func(kind string, data []byte) error {
		mu.Lock()
		defer mu.Unlock()
		// 写入后回读到的是"重新编码"的版本
		local = ClipReadResult{Kind: kind, Data: []byte("reencoded-image-bytes"), Ok: true}
		return nil
	}
	peersFunc := func() []PeerInfo {
		mu.Lock()
		defer mu.Unlock()
		broadcastCount++
		return nil
	}

	cs := NewClipSync("tester", readClip, writeClip, peersFunc, func(string) {})
	cs.Start()
	defer cs.Stop()

	sendClip(rl.Addr(), "image", []byte("original-png-bytes"), "peerA", 1)
	time.Sleep(1500 * time.Millisecond) // 静默期(3s)内

	mu.Lock()
	defer mu.Unlock()
	if broadcastCount > 0 {
		t.Fatalf("格式转换场景回环抑制失败：广播了 %d 次（应为 0）", broadcastCount)
	}
	fmt.Printf("OK: 格式转换场景回环广播次数=%d\n", broadcastCount)
}

// startReceiverOn: 在指定地址启动接收端（测试用）。
func startReceiverOn(addr string, say func(string)) (*ReceiveListener, error) {
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	_ = h
	ln, err := net.Listen("tcp", ":"+p)
	if err != nil {
		return nil, err
	}
	rl := &ReceiveListener{ln: ln}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleConn(conn, "", func(f string, a ...any) {})
		}
	}()
	return rl, nil
}

// TestClipSyncRecoverWhenWriteLeavesEmpty: 收到远端内容后，若写入把剪贴板清空，
// 必须用写入前的备份恢复，避免用户"复制的东西全没了、粘贴是空的"。
func TestClipSyncRecoverWhenWriteLeavesEmpty(t *testing.T) {
	var mu sync.Mutex
	// 写入前本机已有内容
	local := ClipReadResult{Kind: "text", Data: []byte("my-original-copy"), Ok: true}
	writeCalled := 0
	readClip := func() ClipReadResult {
		mu.Lock()
		defer mu.Unlock()
		return local
	}
	writeClip := func(kind string, data []byte) error {
		mu.Lock()
		defer mu.Unlock()
		writeCalled++
		if writeCalled == 1 {
			// 第一次写入（远端内容）异常地把剪贴板清空了
			local = ClipReadResult{}
		} else {
			// 后续写入（恢复备份）正常
			local = ClipReadResult{Kind: kind, Data: append([]byte(nil), data...), Ok: true}
		}
		return nil
	}
	peersFunc := func() []PeerInfo { return nil }

	cs := NewClipSync("tester", readClip, writeClip, peersFunc, func(string) {})
	// 判空也必须读取模拟剪贴板，避免结果取决于运行测试的机器上复制了什么。
	cs.confirmEmpty = func() bool { return !readClip().Ok }
	cs.Start()
	defer cs.Stop()

	handleClipReceived(&clipData{Kind: "text", Data: []byte("peer-content"), From: "peerA", Seq: 1})

	mu.Lock()
	defer mu.Unlock()
	if !local.Ok || string(local.Data) != "my-original-copy" {
		t.Fatalf("剪贴板未被恢复，当前=%+v (data=%q)，写入次数=%d", local.Ok, local.Data, writeCalled)
	}
	if writeCalled < 2 {
		t.Fatalf("未触发恢复写入，writeCalled=%d", writeCalled)
	}
	fmt.Printf("OK: 写入清空后成功恢复备份 %q，写入次数=%d\n", local.Data, writeCalled)
}

func TestClipFingerprint(t *testing.T) {
	a := clipFingerprint("text", []byte("hello"))
	b := clipFingerprint("text", []byte("hello"))
	c := clipFingerprint("text", []byte("world"))
	d := clipFingerprint("image", []byte("hello"))
	if a != b {
		t.Fatal("相同内容指纹不一致")
	}
	if a == c || a == d {
		t.Fatal("不同内容/类型指纹碰撞")
	}
}
