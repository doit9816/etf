//go:build windows

package core

import (
	"runtime"
	"sync"
	"syscall"

	"github.com/lxn/win"
)

// One process-wide owner for screenshot, pin and sync operations. Windows
// messages only wake the thread. All closures and buffers stay in Go memory.
var clipWorker = struct {
	sync.Once
	hwnd      win.HWND
	jobs      chan func()
	stopped   chan struct{}
	changed   chan struct{}
	listening bool
}{
	jobs:    make(chan func(), 1),
	stopped: make(chan struct{}),
	changed: make(chan struct{}, 1),
}

const (
	clipRun     = win.WM_APP + 42
	clipUpdated = 0x031D
)

var clipSequenceProc = u32.NewProc("GetClipboardSequenceNumber")

func clipSequence() uint32 {
	v, _, _ := clipSequenceProc.Call()
	return uint32(v)
}

func startClipWorker() {
	clipWorker.Do(func() {
		ready := make(chan struct{})
		go func() {
			runtime.LockOSThread()
			defer close(clipWorker.stopped)
			class, _ := syscall.UTF16PtrFromString("STATIC")
			hwnd := win.CreateWindowEx(0, class, nil, 0, 0, 0, 0, 0, win.HWND_MESSAGE, 0, win.GetModuleHandle(nil), nil)
			clipWorker.hwnd = hwnd
			if hwnd == 0 {
				close(ready)
				return
			}
			defer win.DestroyWindow(hwnd)
			add := u32.NewProc("AddClipboardFormatListener")
			if add.Find() == nil {
				ok, _, _ := add.Call(uintptr(hwnd))
				clipWorker.listening = ok != 0
			}
			close(ready)
			var msg win.MSG
			for win.GetMessage(&msg, 0, 0, 0) > 0 {
				switch msg.Message {
				case clipRun:
					select {
					case job := <-clipWorker.jobs:
						job()
					default:
					}
				case clipUpdated:
					select {
					case clipWorker.changed <- struct{}{}:
					default:
					}
				default:
					win.DispatchMessage(&msg)
				}
			}
		}()
		<-ready
	})
}

func runClipboard(fn func()) bool {
	startClipWorker()
	ClipboardMu.Lock()
	defer ClipboardMu.Unlock()
	if clipWorker.hwnd == 0 {
		return false
	}
	done := make(chan struct{})
	success := false
	job := func() {
		defer close(done)
		defer RecoverPanic("clipboardWorker")
		fn()
		success = true
	}
	select {
	case <-clipWorker.stopped:
		return false
	case clipWorker.jobs <- job:
	}
	if win.PostMessage(clipWorker.hwnd, clipRun, 0, 0) == 0 {
		select {
		case <-clipWorker.jobs:
			return false
		default:
		}
	}
	select {
	case <-done:
		return success
	case <-clipWorker.stopped:
		return false
	}
}

// NewWindowsClipSync uses native change notifications with a sequence-number
// fallback. The baseline never needs to read the user's existing clipboard.
func NewWindowsClipSync(peers func() []PeerInfo, logf func(string)) *ClipSync {
	startClipWorker()
	cs := NewClipSync("", ClipboardRead, ClipboardWrite, peers, logf)
	cs.sequence = clipSequence
	cs.confirmEmpty = func() bool {
		empty := false
		return runClipboard(func() {
			if !openClipboardRetry() {
				return
			}
			defer win.CloseClipboard()
			n, _, _ := u32.NewProc("CountClipboardFormats").Call()
			owner, _, _ := u32.NewProc("GetClipboardOwner").Call()
			empty = n == 0 && owner == uintptr(clipWorker.hwnd)
		}) && empty
	}
	if clipWorker.listening {
		cs.changed = clipWorker.changed
		cs.say("[剪贴板] 已启用 Windows 变更通知")
	} else {
		cs.say("[剪贴板] 变更通知不可用，使用序号检查")
	}
	return cs
}
