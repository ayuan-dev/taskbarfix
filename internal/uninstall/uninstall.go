// Package uninstall 负责卸载清理：移除开机自启、删除日志，并在进程退出后
// 删除程序自身（exe 与同目录图标）。绿色单文件工具没有安装器，卸载只能自删。
package uninstall

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"taskbarfix/internal/autostart"
	"taskbarfix/internal/win32"
)

const (
	swHide  = 0
	shellOK = 32 // ShellExecuteW 返回值大于 32 才表示成功
)

// Run 执行清理，并安排在本进程退出后删除 exe 与同目录的 taskbarfix.ico。
//
// 日志文件必须在调用前关闭：Windows 上删除被打开的文件会失败。
// 自删除失败时返回错误，调用方可据此提示用户手动删除。
func Run(logPath, exePath string) error {
	// 自启失败也要继续清理，避免因为一个残留条目卡住整个卸载
	_ = autostart.Disable()

	deleteLogs(logPath)

	if !filepath.IsAbs(exePath) {
		return fmt.Errorf("程序路径不是绝对路径，已取消自删除: %s", exePath)
	}
	targets := []string{exePath}
	icoPath := filepath.Join(filepath.Dir(exePath), "taskbarfix.ico")
	if info, err := os.Stat(icoPath); err == nil && info.Mode().IsRegular() {
		targets = append(targets, icoPath)
	}
	return scheduleSelfDelete(targets...)
}

// deleteLogs 只删程序自己的日志（TaskbarFix.log / TaskbarFix.log.1）。
// 用户用 -log 指到别处的文件一律不碰——宁可留个文件，也不能误删别的东西。
func deleteLogs(logPath string) {
	if logPath == "" || !strings.EqualFold(filepath.Base(logPath), "TaskbarFix.log") {
		return
	}
	os.Remove(logPath)
	os.Remove(logPath + ".1")
}

// scheduleSelfDelete 启动一个隐藏 cmd，等本进程退出后再删文件。
// 直接删自己会失败（镜像被占用），所以交给 shell 延迟执行。
func scheduleSelfDelete(paths ...string) error {
	script := "ping -n 3 127.0.0.1 >nul" // 约 2 秒，等本进程完全退出
	for _, p := range paths {
		script += fmt.Sprintf(` & del /f /q "%s"`, p)
	}

	verb, _ := syscall.UTF16PtrFromString("open")
	file, _ := syscall.UTF16PtrFromString("cmd.exe")
	params, _ := syscall.UTF16PtrFromString("/c " + script)
	h, _, err := win32.ShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(params)),
		0,
		swHide,
	)
	if h <= shellOK {
		return fmt.Errorf("启动删除命令失败: %v", err)
	}
	return nil
}
