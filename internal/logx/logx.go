// Package logx 提供带时间戳的日志输出：同时写控制台与日志文件。
package logx

import (
	"fmt"
	"os"
	"time"
)

var file *os.File

// Init 打开（不存在则创建）日志文件；打开失败时只保留控制台输出。
func Init(path string) {
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644); err == nil {
		file = f
	}
}

// Close 关闭日志文件
func Close() {
	if file != nil {
		file.Close()
		file = nil
	}
}

// Printf 输出一行日志
func Printf(format string, args ...interface{}) {
	line := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05.000"), fmt.Sprintf(format, args...))
	fmt.Println(line)
	if file != nil {
		file.WriteString(line + "\r\n")
		file.Sync()
	}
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
