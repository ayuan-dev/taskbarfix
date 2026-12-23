// Package logx 提供带时间戳的日志输出：同时写控制台与日志文件。
// 日志文件超过 maxSize 时自动轮转，备份为同名 .1（只保留一份）。
package logx

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// maxSize 单份日志上限，超过后轮转；声明为变量便于测试里调小
var maxSize int64 = 10 << 20 // 10 MB

var (
	mu   sync.Mutex
	file *os.File
	path string
	size int64
)

// Init 打开（不存在则创建）日志文件；打开失败时只保留控制台输出。
func Init(p string) {
	mu.Lock()
	defer mu.Unlock()
	path = p
	if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644); err == nil {
		file = f
		if info, err := f.Stat(); err == nil {
			size = info.Size()
		}
	}
}

// Path 返回当前日志文件路径
func Path() string {
	mu.Lock()
	defer mu.Unlock()
	return path
}

// Close 关闭日志文件
func Close() {
	mu.Lock()
	defer mu.Unlock()
	if file != nil {
		file.Close()
		file = nil
	}
}

// Printf 输出一行日志；写满 maxSize 后自动轮转
func Printf(format string, args ...interface{}) {
	line := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, args...))
	fmt.Println(line)

	mu.Lock()
	defer mu.Unlock()
	if file == nil {
		return
	}
	if n, err := file.WriteString(line + "\r\n"); err == nil {
		size += int64(n)
	}
	file.Sync()
	if size >= maxSize {
		rotateLocked()
	}
}

// rotateLocked 把当前日志改名为 .1 并重开新文件；调用方必须持有 mu
func rotateLocked() {
	file.Close()
	file = nil

	backup := path + ".1"
	os.Remove(backup) // Windows 上目标存在时 Rename 会失败，先删旧备份
	if err := os.Rename(path, backup); err != nil {
		// 改名失败就继续写原文件，宁可日志偏大也不要中断记录
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644); err == nil {
			file = f
		}
		return
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return
	}
	file = f
	size = 0
}

// Fatalf 记录后关闭日志并退出进程
func Fatalf(format string, args ...interface{}) {
	Printf(format, args...)
	Close()
	os.Exit(1)
}

// DefaultPath 返回默认日志路径（%LOCALAPPDATA%\TaskbarFix.log）
func DefaultPath() string {
	dir := os.Getenv("LOCALAPPDATA")
	if dir == "" {
		dir = os.TempDir()
	}
	return dir + `\TaskbarFix.log`
}
