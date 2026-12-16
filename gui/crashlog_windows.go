//go:build windows

// 崩溃留痕：把 Windows 的 STD_ERROR_HANDLE 指向日志文件。
//
// Go 运行时的致命错误（并发读写 map、内存耗尽、非预期信号/野指针）直接写 fd 2，
// 不会被任何 recover 捕获；而 windowsgui 子系统没有控制台，这些输出全部丢失，
// 表现就是「程序无故退出、日志里什么都没有」。
// 这里在启动时把标准错误句柄换成 %LOCALAPPDATA%\etf\logs\etf-crash.log，
// 下次再出现无声退出即可从该文件看到运行时打印的 fatal error 与堆栈。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"syscall"
	"time"
)

var (
	procSetStdHandle = syscall.NewLazyDLL("kernel32.dll").NewProc("SetStdHandle")
	crashLogFile     *os.File // 保持引用，防止被 GC 关闭
)

// redirectStderr: 接管标准错误输出到崩溃日志文件（失败静默忽略）
func redirectStderr() {
	debug.SetTraceback("all") // 致命错误时打印所有 goroutine 堆栈
	dir := logDirName()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "etf-crash.log"),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	crashLogFile = f
	// STD_ERROR_HANDLE = (DWORD)-12
	procSetStdHandle.Call(uintptr(^uint32(11)), f.Fd())
	os.Stderr = f
	fmt.Fprintf(f, "%s ===== 崩溃日志已接管（pid=%d）=====\n",
		time.Now().Format("2006-01-02 15:04:05"), os.Getpid())
}
