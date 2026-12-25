//go:build windows

package core

import (
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestClipWorkerThread(t *testing.T) {
	done := make(chan bool, 1)
	go func() {
		var first, second uint32
		ok := runClipboard(func() { first = windows.GetCurrentThreadId() }) &&
			runClipboard(func() { second = windows.GetCurrentThreadId() })
		done <- ok && first != 0 && first == second
	}()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("clipboard worker unavailable or changed OS thread")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("clipboard message loop stalled")
	}
}

func TestClipWorkerSequence(t *testing.T) {
	changed := make(chan struct{})
	read := make(chan struct{}, 3)
	var seq atomic.Uint32
	seq.Store(1)
	cs := NewClipSync("local", func() ClipReadResult {
		read <- struct{}{}
		return ClipReadResult{Kind: "text", Data: []byte("test"), Ok: true}
	}, func(string, []byte) error { return nil }, func() []PeerInfo { return nil }, nil)
	cs.changed = changed
	cs.sequence = func() uint32 { return seq.Load() }
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() { defer close(done); cs.pollLoop(stop, 1) }()
	defer close(stop)
	notify := func() {
		select {
		case changed <- struct{}{}:
		case <-done:
			t.Fatal("worker exited")
		case <-time.After(time.Second):
			t.Fatal("notification blocked")
		}
	}
	notify()
	notify()
	if len(read) != 0 {
		t.Fatal("baseline read")
	}
	seq.Store(2)
	notify()
	notify()
	notify()
	if len(read) != 1 {
		t.Fatal("unexpected number of reads", len(read))
	}
}
