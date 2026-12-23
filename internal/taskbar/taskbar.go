// Package taskbar 负责识别应用窗口、判定窗口所属虚拟桌面，
// 并通过 ITaskbarList 重建任务栏按钮（或重发图标）来修复图标白方块。
package taskbar

import (
	"os"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"taskbarfix/internal/win32"
)

const (
	wsExToolWindow = 0x00000080
	wsExAppWindow  = 0x00040000
	gwOwner        = 4

	keyRead = 0x20019

	// 图标相关消息
	wmGetIcon      = 0x007F
	wmSetIcon      = 0x0080
	iconSmall      = 0
	iconBig        = 1
	iconSmall2     = 2
	smtAbortIfHung = 0x0002

	// PROCESS_QUERY_LIMITED_INFORMATION
	processQueryLimitedInformation = 0x1000

	// DWMWA_CLOAKED：被 DWM 隐藏的窗口（其它虚拟桌面、挂起的 UWP、输入法浮层等）
	dwmwaCloaked  = 14
	uwpCoreClass  = "Windows.UI.Core.CoreWindow"
	uwpFrameClass = "ApplicationFrameWindow"

	// ITaskbarList 在 vtable 中的方法索引（前 3 个是 IUnknown）
	vtHrInit    = 3
	vtAddTab    = 4
	vtDeleteTab = 5
	vtRelease   = 2

	// IVirtualDesktopManager::IsWindowOnCurrentVirtualDesktop
	vtIsWindowOnCurrentVirtualDesktop = 3
)

var (
	clsidTaskbarList = win32.GUID{0x56FDF344, 0xFD6D, 0x11d0, [8]byte{0x95, 0x8A, 0x00, 0x60, 0x97, 0xC9, 0xA0, 0x90}}
	iidITaskbarList  = win32.GUID{0x56FDF342, 0xFD6D, 0x11d0, [8]byte{0x95, 0x8A, 0x00, 0x60, 0x97, 0xC9, 0xA0, 0x90}}

	// IVirtualDesktopManager：官方文档化接口，用于判断窗口是否在当前虚拟桌面
	clsidVirtualDesktopMgr = win32.GUID{0xAA509086, 0x5CA9, 0x4C25, [8]byte{0x8F, 0x95, 0x58, 0x9D, 0x3C, 0x07, 0xB4, 0x8A}}
	iidIVirtualDesktopMgr  = win32.GUID{0xA5CD92FF, 0x29BE, 0x454C, [8]byte{0x8D, 0x04, 0xD8, 0x28, 0x79, 0xFB, 0x3F, 0x1B}}

	virtualDeskPath  = `SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\VirtualDesktops`
	virtualDeskValue = "CurrentVirtualDesktop"

	selfPid = uint32(os.Getpid())

	// GWL_EXSTYLE = -20，以无符号形式表示，便于直接传给 GetWindowLongPtrW
	gwlExStyle = ^uintptr(19)

	// GCLP_HICON = -14 / GCLP_HICONSM = -34
	gclpHicon   = ^uintptr(13)
	gclpHiconSm = ^uintptr(33)

	vdmInstance uintptr
)

// 注册表路径/值名预先转成 UTF-16，避免轮询时每次分配
var (
	virtualDeskPathPtr, _  = syscall.UTF16PtrFromString(virtualDeskPath)
	virtualDeskValuePtr, _ = syscall.UTF16PtrFromString(virtualDeskValue)
)

// ---------- 窗口判定 ----------

// IsAppWindow 判断窗口是否属于需要在任务栏上占位的应用窗口
func IsAppWindow(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	if r, _, _ := win32.IsWindowVisible.Call(hwnd); r == 0 {
		return false
	}
	if n, _, _ := win32.GetWindowTextLengthW.Call(hwnd); n == 0 {
		return false
	}
	ex, _, _ := win32.GetWindowLongPtrW.Call(hwnd, gwlExStyle)
	if uint32(ex)&wsExToolWindow != 0 {
		return false
	}
	if uint32(ex)&wsExAppWindow == 0 {
		owner, _, _ := win32.GetWindow.Call(hwnd, uintptr(gwOwner))
		if owner != 0 {
			return false
		}
	}
	var pid uint32
	win32.GetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid != selfPid
}

// EnumWindows 的回调只注册一次：syscall.NewCallback 注册的闭包无法释放，
// 每次枚举都新建会随运行时间持续泄漏，这里改成包级复用 + 复用一个收集切片。
var (
	enumCallback uintptr
	enumBuf      []uintptr
	uwpFrames    = make(map[string]bool)
)

func init() {
	enumCallback = syscall.NewCallback(collectAppWindow)
}

func collectAppWindow(hwnd, lparam uintptr) uintptr {
	// 只收集当前虚拟桌面上的窗口，否则 AddTab 会把其它桌面的窗口拉到当前桌面任务栏
	if IsAppWindow(hwnd) && onCurrentDesktop(hwnd) {
		enumBuf = append(enumBuf, hwnd)
	}
	return 1
}

// isCloaked 判断窗口是否被 DWM 隐藏（cloaked 的窗口不出现在任务栏上）
func isCloaked(hwnd uintptr) bool {
	var cloaked uint32
	hr, _, _ := win32.DwmGetWindowAttribute.Call(
		hwnd,
		dwmwaCloaked,
		uintptr(unsafe.Pointer(&cloaked)),
		unsafe.Sizeof(cloaked),
	)
	return hr == 0 && cloaked != 0
}

// ListAppWindows 枚举当前虚拟桌面上的应用窗口。
// 这里保持宽松（不做 cloaked 过滤），避免切换瞬间新桌面窗口尚未解除 cloaked 时被漏重建。
func ListAppWindows() []uintptr {
	enumBuf = enumBuf[:0]
	win32.EnumWindows.Call(enumCallback, 0)
	out := make([]uintptr, len(enumBuf))
	copy(out, enumBuf)
	return out
}

// ListTaskbarWindows 返回任务栏上真正有按钮的窗口，仅用于计数展示与排障：
//   - 排除被 DWM 隐藏（cloaked）的窗口：其它桌面、挂起的 UWP、输入法浮层等，任务栏不给它们画按钮
//   - UWP 应用的内容窗口（CoreWindow）与框架窗口（ApplicationFrameWindow）只保留框架窗口
func ListTaskbarWindows() []uintptr {
	all := ListAppWindows()

	for k := range uwpFrames {
		delete(uwpFrames, k)
	}
	for _, h := range all {
		if class, title, _ := WindowInfo(h); class == uwpFrameClass {
			uwpFrames[title] = true
		}
	}

	out := make([]uintptr, 0, len(all))
	for _, h := range all {
		if isCloaked(h) {
			continue
		}
		if class, title, _ := WindowInfo(h); class == uwpCoreClass && uwpFrames[title] {
			continue
		}
		out = append(out, h)
	}
	return out
}

// WindowInfo 返回窗口的类名、标题与所属进程，用于排障时输出窗口清单
func WindowInfo(hwnd uintptr) (class, title string, pid uint32) {
	cls := make([]uint16, 256)
	n, _, _ := win32.GetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&cls[0])), uintptr(len(cls)))
	class = syscall.UTF16ToString(cls[:n])

	t := make([]uint16, 512)
	n, _, _ = win32.GetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&t[0])), uintptr(len(t)))
	title = syscall.UTF16ToString(t[:n])

	win32.GetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return class, title, pid
}

// ---------- 任务视图判定 ----------

// TaskViewActive 判断当前前台进程是否为 ShellExperienceHost（任务视图 / 系统面板宿主）。
// 任务视图打开时，鼠标划过桌面预览会连续改变桌面 ID，此时必须完全不动作。
func TaskViewActive() bool {
	fg, _, _ := win32.GetForegroundWindow.Call()
	if fg == 0 {
		return false
	}
	var pid uint32
	win32.GetWindowThreadProcessId.Call(fg, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return false
	}
	h, _, _ := win32.OpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if h == 0 {
		return false
	}
	defer win32.CloseHandle.Call(h)

	buf := make([]uint16, 512)
	size := uint32(len(buf))
	r, _, _ := win32.QueryFullProcessImageNameW.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r == 0 {
		return false
	}
	name := syscall.UTF16ToString(buf[:size])
	return strings.HasSuffix(strings.ToLower(name), `\shellexperiencehost.exe`)
}

// ---------- 任务栏 COM ----------

func comTaskbar() uintptr {
	var iface uintptr
	hr, _, _ := win32.CoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidTaskbarList)),
		0,
		win32.ClsctxInproc,
		uintptr(unsafe.Pointer(&iidITaskbarList)),
		uintptr(unsafe.Pointer(&iface)),
	)
	if hr != 0 || iface == 0 {
		return 0
	}
	win32.CallVt(iface, vtHrInit, 0)
	return iface
}

// virtualDesktopManager 取得 IVirtualDesktopManager 实例（同一线程复用）
func virtualDesktopManager() uintptr {
	if vdmInstance != 0 {
		return vdmInstance
	}
	var p uintptr
	hr, _, _ := win32.CoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidVirtualDesktopMgr)),
		0,
		win32.ClsctxAll,
		uintptr(unsafe.Pointer(&iidIVirtualDesktopMgr)),
		uintptr(unsafe.Pointer(&p)),
	)
	if hr != 0 || p == 0 {
		return 0
	}
	vdmInstance = p
	return p
}

// onCurrentDesktop 判断窗口是否位于当前虚拟桌面。取不到信息时按“是”处理，保持旧行为
func onCurrentDesktop(hwnd uintptr) bool {
	m := virtualDesktopManager()
	if m == 0 {
		return true
	}
	var on int32
	hr := win32.CallVt2(m, vtIsWindowOnCurrentVirtualDesktop, hwnd, uintptr(unsafe.Pointer(&on)))
	if hr != 0 {
		return true
	}
	return on != 0
}

func comRelease(obj uintptr) {
	if obj != 0 {
		win32.CallVt(obj, vtRelease, 0)
	}
}

// RetabAll 对当前桌面所有应用窗口重建任务栏按钮（会闪动）
func RetabAll() int {
	wins := ListAppWindows()
	tl := comTaskbar()
	if tl == 0 {
		return 0
	}
	for _, h := range wins {
		win32.CallVt(tl, vtDeleteTab, h)
	}
	time.Sleep(10 * time.Millisecond)
	for _, h := range wins {
		win32.CallVt(tl, vtAddTab, h)
	}
	win32.DwmFlush.Call()
	comRelease(tl)
	return len(wins)
}

// RetabOne 对单个窗口重建任务栏按钮；窗口不在当前桌面时跳过
func RetabOne(hwnd uintptr) bool {
	if !onCurrentDesktop(hwnd) {
		return false
	}
	tl := comTaskbar()
	if tl == 0 {
		return false
	}
	win32.CallVt(tl, vtDeleteTab, hwnd)
	time.Sleep(10 * time.Millisecond)
	win32.CallVt(tl, vtAddTab, hwnd)
	win32.DwmFlush.Call()
	comRelease(tl)
	return true
}

// ---------- 重发图标（不删除任务栏按钮，理论上无闪动） ----------

func sendMsgTimeout(hwnd uintptr, msg uint32, wparam, lparam uintptr) uintptr {
	var res uintptr
	win32.SendMessageTimeoutW.Call(
		hwnd,
		uintptr(msg),
		wparam,
		lparam,
		uintptr(smtAbortIfHung),
		500,
		uintptr(unsafe.Pointer(&res)),
	)
	return res
}

// queryIcon 读取窗口当前图标：优先 WM_GETICON，失败再取窗口类的图标
func queryIcon(hwnd uintptr) (big, small uintptr) {
	big = sendMsgTimeout(hwnd, wmGetIcon, iconBig, 0)
	small = sendMsgTimeout(hwnd, wmGetIcon, iconSmall, 0)
	if small == 0 {
		small = sendMsgTimeout(hwnd, wmGetIcon, iconSmall2, 0)
	}
	if big == 0 {
		big, _, _ = win32.GetClassLongPtrW.Call(hwnd, gclpHicon)
	}
	if small == 0 {
		small, _, _ = win32.GetClassLongPtrW.Call(hwnd, gclpHiconSm)
	}
	return
}

// ResendIcon 把同样的图标再发一次，触发任务栏重新读取该按钮的图标
func ResendIcon(hwnd uintptr) bool {
	if !onCurrentDesktop(hwnd) {
		return false
	}
	big, small := queryIcon(hwnd)
	if big == 0 && small == 0 {
		return false
	}
	if big != 0 {
		sendMsgTimeout(hwnd, wmSetIcon, iconBig, big)
	}
	if small != 0 {
		sendMsgTimeout(hwnd, wmSetIcon, iconSmall, small)
	}
	win32.DwmFlush.Call()
	return true
}

// ResendAll 对当前桌面所有应用窗口重发图标
func ResendAll() int {
	wins := ListAppWindows()
	ok := 0
	for _, h := range wins {
		if ResendIcon(h) {
			ok++
		}
	}
	return ok
}

// ---------- 虚拟桌面 ----------

// DesktopSignature 读取当前虚拟桌面的 GUID（前 16 字节）。
// 用定长数组返回、并复用注册表路径字符串，避免 40ms 轮询里反复分配。
func DesktopSignature() (sig [16]byte, ok bool) {
	var hKey syscall.Handle
	r, _, _ := win32.RegOpenKeyExW.Call(
		uintptr(syscall.HKEY_CURRENT_USER),
		uintptr(unsafe.Pointer(virtualDeskPathPtr)),
		0,
		keyRead,
		uintptr(unsafe.Pointer(&hKey)),
	)
	if r != 0 {
		return sig, false
	}
	defer win32.RegCloseKey.Call(uintptr(hKey))

	var buf [64]byte
	size := uint32(len(buf))
	var typ uint32
	r, _, _ = win32.RegQueryValueExW.Call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(virtualDeskValuePtr)),
		0,
		uintptr(unsafe.Pointer(&typ)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	// 只取前 16 字节（GUID），避免尾部字节变化造成误判
	if r != 0 || size < 16 {
		return sig, false
	}
	copy(sig[:], buf[:16])
	return sig, true
}
