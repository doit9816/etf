package core

// panic_guard.go - 后台 goroutine panic 兜底。
//
// windowsgui 编译下 panic 堆栈无处输出，任何裸 goroutine 的未捕获 panic
// 都会静默带崩整个进程（无 WER dump、无系统事件）。这里提供统一的
// RecoverPanic，供各 goroutine 入口 defer 调用；panic 时交给上层注入的
// Hook 写文件日志，便于定位反复出现的"应用无故退出"。

import (
	"fmt"
	"runtime/debug"
	"sync"
)

var (
	panicHookMu sync.RWMutex
	panicHook   func(where string, v any, stack []byte)
)

// SetPanicHook: 由 GUI/CLI 启动阶段注入日志回调。where 标记 goroutine 位置。
func SetPanicHook(fn func(where string, v any, stack []byte)) {
	panicHookMu.Lock()
	panicHook = fn
	panicHookMu.Unlock()
}

// RecoverPanic: 在 goroutine 入口 `defer RecoverPanic("名称")` 调用。
// 捕获到的 panic 交给 Hook 记录（GUI 场景写日志），不再向外传播。
func RecoverPanic(where string) {
	if v := recover(); v != nil {
		stack := debug.Stack()
		panicHookMu.RLock()
		fn := panicHook
		panicHookMu.RUnlock()
		if fn != nil {
			fn(where, v, stack)
		} else {
			// CLI/无 Hook 场景退回标准输出
			fmt.Printf("[致命] goroutine panic (%s): %v\n%s", where, v, stack)
		}
	}
}
