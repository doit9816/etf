package main

// 文件日志：按天一个文件，自动清理 7 天前的旧日志。
// Windows 写 %LOCALAPPDATA%\etf\logs\，macOS 写 ~/Library/Logs/etf/。
// 供托盘菜单「打开日志文件夹」定位。

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

var (
	logMu      sync.Mutex
	logFile    *os.File
	logDay     string
	logFileDir string
)

// logDirName: 返回日志目录（并记录到包变量）
func logDirName() string {
	if logFileDir != "" {
		return logFileDir
	}
	var dir string
	if runtime.GOOS == "darwin" {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, "Library", "Logs", "etf")
		}
	}
	if dir == "" {
		if ad := os.Getenv("LOCALAPPDATA"); ad != "" {
			dir = filepath.Join(ad, "etf", "logs")
		}
	}
	if dir == "" {
		if cd, err := os.UserCacheDir(); err == nil {
			dir = filepath.Join(cd, "etf", "logs")
		}
	}
	if dir == "" {
		dir = "."
	}
	logFileDir = dir
	return dir
}

// openLogFile: 打开当天日志文件并清理 7 天前的旧文件
func openLogFile() {
	dir := logDirName()
	_ = os.MkdirAll(dir, 0o755)
	cutoff := time.Now().AddDate(0, 0, -7)
	if ents, err := os.ReadDir(dir); err == nil {
		for _, e := range ents {
			if e.Name() == "etf-crash.log" || e.IsDir() || !strings.HasPrefix(e.Name(), "etf-") || !strings.HasSuffix(e.Name(), ".log") {
				continue
			}
			if fi, err := e.Info(); err == nil && fi.ModTime().Before(cutoff) {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	rotateLog()
}

// rotateLog: 跨天时切换到新文件
func rotateLog() {
	day := time.Now().Format("20060102")
	if logFile != nil && day == logDay {
		return
	}
	if logFile != nil {
		_ = logFile.Close()
	}
	f, err := os.OpenFile(filepath.Join(logDirName(), "etf-"+day+".log"),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		logFile = nil
		return
	}
	logFile = f
	logDay = day
}

// writeLog: 追加一行到文件（并发安全度足够：单次 Write）
func writeLog(msg string) {
	logMu.Lock()
	defer logMu.Unlock()
	if logFile == nil {
		return
	}
	rotateLog()
	if logFile == nil {
		return
	}
	fmt.Fprintf(logFile, "%s %s\n", time.Now().Format("2006-01-02 15:04:05"), msg)
}

// logFilePathOf: 当天日志文件完整路径（可能为空）
func logFilePathOf() string {
	logMu.Lock()
	defer logMu.Unlock()
	if logFile == nil {
		return ""
	}
	return filepath.Join(logDirName(), "etf-"+logDay+".log")
}
