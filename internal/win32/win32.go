// Package win32 集中声明本项目用到的 Win32 / COM 原生调用、常量与结构体。
//
// 这里只做声明与薄封装，不含业务逻辑：DLL 全部按需加载（LazyDLL），
// 其余包按需引用，避免各自 NewLazyDLL 重复声明。
package win32

import (
	"syscall"
	"unsafe"
)

// 系统 DLL
var (
	User32   = syscall.NewLazyDLL("user32.dll")
	Dwmapi   = syscall.NewLazyDLL("dwmapi.dll")
	Ole32    = syscall.NewLazyDLL("ole32.dll")
	Advapi32 = syscall.NewLazyDLL("advapi32.dll")
	Shell32  = syscall.NewLazyDLL("shell32.dll")
	Kernel32 = syscall.NewLazyDLL("kernel32.dll")
	Gdi32    = syscall.NewLazyDLL("gdi32.dll")
	Uxtheme  = syscall.NewLazyDLL("uxtheme.dll")
)

// 按用途分组的导出函数
var (
	// user32：窗口枚举与查询
	EnumWindows              = User32.NewProc("EnumWindows")
	IsWindowVisible          = User32.NewProc("IsWindowVisible")
	GetWindowTextLengthW     = User32.NewProc("GetWindowTextLengthW")
	GetWindowLongPtrW        = User32.NewProc("GetWindowLongPtrW")
	GetWindow                = User32.NewProc("GetWindow")
	GetWindowThreadProcessId = User32.NewProc("GetWindowThreadProcessId")
	GetForegroundWindow      = User32.NewProc("GetForegroundWindow")
	GetClassLongPtrW         = User32.NewProc("GetClassLongPtrW")
	GetClassNameW            = User32.NewProc("GetClassNameW")
	GetWindowTextW           = User32.NewProc("GetWindowTextW")
	SendMessageTimeoutW      = User32.NewProc("SendMessageTimeoutW")

	// user32：消息循环与 WinEvent 钩子
	SetWinEventHook  = User32.NewProc("SetWinEventHook")
	GetMessageW      = User32.NewProc("GetMessageW")
	TranslateMessage = User32.NewProc("TranslateMessage")
	DispatchMessageW = User32.NewProc("DispatchMessageW")
	PostQuitMessage  = User32.NewProc("PostQuitMessage")
	PostMessageW     = User32.NewProc("PostMessageW")

	// user32：窗口类与窗口
	RegisterClassExW = User32.NewProc("RegisterClassExW")
	CreateWindowExW  = User32.NewProc("CreateWindowExW")
	DefWindowProcW   = User32.NewProc("DefWindowProcW")
	DestroyWindow    = User32.NewProc("DestroyWindow")

	// user32：菜单与图标
	CreatePopupMenu        = User32.NewProc("CreatePopupMenu")
	AppendMenuW            = User32.NewProc("AppendMenuW")
	SetMenuDefaultItem     = User32.NewProc("SetMenuDefaultItem")
	TrackPopupMenu         = User32.NewProc("TrackPopupMenu")
	DestroyMenu            = User32.NewProc("DestroyMenu")
	GetCursorPos           = User32.NewProc("GetCursorPos")
	SetForegroundWindow    = User32.NewProc("SetForegroundWindow")
	LoadIconW              = User32.NewProc("LoadIconW")
	LoadImageW             = User32.NewProc("LoadImageW")
	DrawIconEx             = User32.NewProc("DrawIconEx")
	CreateIconIndirect     = User32.NewProc("CreateIconIndirect")
	MessageBoxW            = User32.NewProc("MessageBoxW")
	GetSystemMetrics       = User32.NewProc("GetSystemMetrics")
	RegisterWindowMessageW = User32.NewProc("RegisterWindowMessageW")

	// gdi32：暂停态图标绘制（离屏 DIB 去色）
	CreateDIBSection   = Gdi32.NewProc("CreateDIBSection")
	CreateCompatibleDC = Gdi32.NewProc("CreateCompatibleDC")
	CreateBitmap       = Gdi32.NewProc("CreateBitmap")
	SelectObject       = Gdi32.NewProc("SelectObject")
	DeleteObject       = Gdi32.NewProc("DeleteObject")
	DeleteDC           = Gdi32.NewProc("DeleteDC")

	// dwmapi：合成刷新与窗口状态查询
	DwmFlush              = Dwmapi.NewProc("DwmFlush")
	DwmGetWindowAttribute = Dwmapi.NewProc("DwmGetWindowAttribute")

	// ole32：COM 初始化与实例创建
	CoInitializeEx   = Ole32.NewProc("CoInitializeEx")
	CoCreateInstance = Ole32.NewProc("CoCreateInstance")

	// advapi32：注册表
	RegOpenKeyExW    = Advapi32.NewProc("RegOpenKeyExW")
	RegQueryValueExW = Advapi32.NewProc("RegQueryValueExW")
	RegSetValueExW   = Advapi32.NewProc("RegSetValueExW")
	RegDeleteValueW  = Advapi32.NewProc("RegDeleteValueW")
	RegCloseKey      = Advapi32.NewProc("RegCloseKey")

	// shell32：托盘图标与打开文件/目录
	ShellNotifyIconW       = Shell32.NewProc("Shell_NotifyIconW")
	ShellNotifyIconGetRect = Shell32.NewProc("Shell_NotifyIconGetRect")
	ShellExecuteW          = Shell32.NewProc("ShellExecuteW")

	// kernel32：进程、模块、事件与互斥体
	GetModuleHandleW           = Kernel32.NewProc("GetModuleHandleW")
	GetProcAddress             = Kernel32.NewProc("GetProcAddress")
	CreateMutexW               = Kernel32.NewProc("CreateMutexW")
	OpenProcess                = Kernel32.NewProc("OpenProcess")
	QueryFullProcessImageNameW = Kernel32.NewProc("QueryFullProcessImageNameW")
	CloseHandle                = Kernel32.NewProc("CloseHandle")
	CreateEventW               = Kernel32.NewProc("CreateEventW")
	SetEvent                   = Kernel32.NewProc("SetEvent")
	WaitForSingleObject        = Kernel32.NewProc("WaitForSingleObject")
)

// COM 初始化与上下文常量（ole32）
const (
	CoInitApartment = 0x2  // COINIT_APARTMENTTHREADED
	ClsctxInproc    = 0x1  // CLSCTX_INPROC_SERVER
	ClsctxAll       = 0x17 // CLSCTX_ALL
)

// GUID 是 COM 的全局唯一标识符
type GUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// MSG 是 GetMessageW 使用的消息结构
type MSG struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	PtX     int32
	PtY     int32
}

// CallVt 调用 COM 虚表中带 1 个参数的方法
func CallVt(obj uintptr, index int, arg uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(index)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, obj, arg)
	return r
}

// CallVt2 调用 COM 虚表中带 2 个参数的方法
func CallVt2(obj uintptr, index int, a1, a2 uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(index)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, obj, a1, a2)
	return r
}

// Release 调用 IUnknown::Release（虚表索引 2）
func Release(obj uintptr) {
	if obj != 0 {
		CallVt(obj, 2, 0)
	}
}

// ProcByOrdinal 按导出序号取函数地址。
//
// GetProcAddress 识别序号要求传入 MAKEINTRESOURCE（直接把序号当指针），
// 传字符串 "#135" 会被当成函数名查找从而失败。取不到时返回 0。
func ProcByOrdinal(dllName string, ordinal uintptr) uintptr {
	h, err := syscall.LoadLibrary(dllName)
	if err != nil {
		return 0
	}
	fn, _, _ := GetProcAddress.Call(uintptr(h), ordinal)
	return fn
}
