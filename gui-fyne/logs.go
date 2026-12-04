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
	"time"
)

var (
	logFile     *os.File
	logDay      string
	logFileDir  string
	logFileName string // 当天日志文件名（可能是 etf-YYYYMMDD.log 或 -user 变体）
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
			if e.IsDir() || !strings.HasPrefix(e.Name(), "etf-") || !strings.HasSuffix(e.Name(), ".log") {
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
		// 当天日志文件被别的身份创建（典型：旧版 sudo/root 运行留下的 root:root 文件），
		// 同目录另起一个 -user 后缀的文件，保证日志仍落在「打开日志文件夹」能看到的位置。
		if f2, err2 := os.OpenFile(filepath.Join(logDirName(), "etf-"+day+"-user.log"),
			os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err2 == nil {
			logFile = f2
			logDay = day
			logFileName = "etf-" + day + "-user.log"
			return
		}
		logFile = nil
		// 日志目录整体不可写（典型原因：曾用 sudo 运行导致目录变 root 属主）。
		// 自愈：改用可写的回退目录，保证日志不静默丢失。
		if alt := fallbackLogDir(err); alt != "" {
			logFileDir = alt
			_ = os.MkdirAll(alt, 0o755)
			if f2, err2 := os.OpenFile(filepath.Join(alt, "etf-"+day+".log"),
				os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err2 == nil {
				logFile = f2
				logDay = day
				logFileName = "etf-" + day + ".log"
			}
		}
		return
	}
	logFile = f
	logDay = day
	logFileName = "etf-" + day + ".log"
}

// fallbackLogDir: 主日志目录不可写时，返回备用目录（含失败原因说明文件）
func fallbackLogDir(cause error) string {
	var dir string
	if home, err := os.UserHomeDir(); err == nil {
		dir = filepath.Join(home, "Library", "Logs", "etf-fallback")
	}
	if dir == "" {
		dir = "/tmp/etf-logs"
	}
	_ = os.WriteFile(filepath.Join(dir, "README.txt"), []byte(
		"主日志目录不可写，日志写到这里。\n原因: "+cause.Error()+
			"\n修复: 在终端执行  sudo chown -R $(whoami) ~/Library/Logs/etf\n"), 0o644)
	return dir
}

// writeLog: 追加一行到文件（并发安全度足够：单次 Write）
func writeLog(msg string) {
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
	if logFile == nil || logFileName == "" {
		return ""
	}
	return filepath.Join(logDirName(), logFileName)
}
