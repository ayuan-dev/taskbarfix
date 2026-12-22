// Package autostart 通过 HKCU\...\Run 注册表项管理开机自启。
//
// 选择 Run 键而不是服务/计划任务：它以当前用户身份在登录时启动，
// 与任务栏处于同一会话，且不需要管理员权限。
package autostart

import (
	"os"
	"strings"
	"syscall"
	"unsafe"

	"taskbarfix/internal/win32"
)

const (
	runKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	valueName  = "TaskbarFix"

	keyRead  = 0x20019 // KEY_READ
	keyWrite = 0x20006 // KEY_WRITE

	regSZ       = 1 // REG_SZ
	errNotFound = 2 // ERROR_FILE_NOT_FOUND
)

// Command 返回写入注册表的启动命令（exe 路径带引号，防止路径含空格）
func Command() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return `"` + exe + `"`, nil
}

func openRunKey(access uintptr) (syscall.Handle, error) {
	var h syscall.Handle
	pathPtr, _ := syscall.UTF16PtrFromString(runKeyPath)
	r, _, _ := win32.RegOpenKeyExW.Call(
		uintptr(syscall.HKEY_CURRENT_USER),
		uintptr(unsafe.Pointer(pathPtr)),
		0,
		access,
		uintptr(unsafe.Pointer(&h)),
	)
	if r != 0 {
		return 0, syscall.Errno(r)
	}
	return h, nil
}

// StoredCommand 读取已登记的启动命令；未登记时返回空串
func StoredCommand() (string, error) {
	h, err := openRunKey(keyRead)
	if err != nil {
		return "", err
	}
	defer win32.RegCloseKey.Call(uintptr(h))

	namePtr, _ := syscall.UTF16PtrFromString(valueName)
	buf := make([]uint16, 512)
	size := uint32(len(buf) * 2)
	var typ uint32
	r, _, _ := win32.RegQueryValueExW.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(unsafe.Pointer(&typ)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if r != 0 {
		return "", syscall.Errno(r)
	}
	if size == 0 {
		return "", nil
	}
	return syscall.UTF16ToString(buf[:size/2]), nil
}

// Enabled 报告是否已登记开机自启
func Enabled() bool {
	cmd, err := StoredCommand()
	return err == nil && cmd != ""
}

// Enable 把当前 exe 路径写入 Run 键
func Enable() error {
	cmd, err := Command()
	if err != nil {
		return err
	}
	h, err := openRunKey(keyWrite)
	if err != nil {
		return err
	}
	defer win32.RegCloseKey.Call(uintptr(h))

	namePtr, _ := syscall.UTF16PtrFromString(valueName)
	data, _ := syscall.UTF16FromString(cmd)
	r, _, _ := win32.RegSetValueExW.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(namePtr)),
		0,
		regSZ,
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)*2),
	)
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

// Disable 删除 Run 键中的自启项（本来不存在也算成功）
func Disable() error {
	h, err := openRunKey(keyWrite)
	if err != nil {
		return err
	}
	defer win32.RegCloseKey.Call(uintptr(h))

	namePtr, _ := syscall.UTF16PtrFromString(valueName)
	r, _, _ := win32.RegDeleteValueW.Call(uintptr(h), uintptr(unsafe.Pointer(namePtr)))
	if r != 0 && r != errNotFound {
		return syscall.Errno(r)
	}
	return nil
}

// Toggle 切换自启状态，返回切换后的状态
func Toggle() (bool, error) {
	if Enabled() {
		return false, Disable()
	}
	return true, Enable()
}

// Refresh 已开启自启但登记路径与当前 exe 不一致时（例如程序被移动），改写为当前路径
func Refresh() bool {
	stored, err := StoredCommand()
	if err != nil || stored == "" {
		return false
	}
	cmd, err := Command()
	if err != nil || strings.EqualFold(stored, cmd) {
		return false
	}
	return Enable() == nil
}
