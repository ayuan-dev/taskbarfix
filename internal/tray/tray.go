// Package tray 实现 Win32 原生托盘图标：图标宿主窗口、右键菜单、气泡提示、
// 第二实例信号监听与退出流程。全部走 Shell_NotifyIcon，无第三方库。
package tray

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"taskbarfix/internal/autostart"
	"taskbarfix/internal/logx"
	"taskbarfix/internal/win32"
)

const (
	wmApp          = 0x8000
	wmTray         = wmApp + 1
	wmSignal       = wmApp + 2
	wmStartBalloon = wmApp + 3
	wmDestroy      = 0x0002
	wmRButtonUp    = 0x0205
	wmLButtonDbl   = 0x0203
	wmContextMenu  = 0x007B
	wmClose        = 0x0010

	// WS_POPUP：顶层窗口但不显示，托盘图标需要普通窗口承载
	wmPopupStyle = 0x80000000

	nimAdd    = 0
	nimModify = 1
	nimDelete = 2
	nifMsg    = 0x1
	nifIcon   = 0x2
	nifTip    = 0x4
	nifInfo   = 0x10
	niffInfo  = 0x1

	mfString    = 0x0
	mfSeparator = 0x800

	tpmRightButton = 0x0002
	tpmReturnCmd   = 0x0100

	idiApplication = 32512
	smCxSmIcon     = 49

	cmdFix       = 1
	cmdPause     = 2
	cmdAutostart = 3
	cmdQuit      = 4
)

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type notifyIconData struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         win32.GUID
	HBalloonIcon     uintptr
}

type notifyIconIdentifier struct {
	CbSize   uint32
	HWnd     uintptr
	UID      uint32
	GuidItem win32.GUID
}

type point struct {
	X int32
	Y int32
}

type rect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

var (
	trayHwnd          uintptr
	nid               notifyIconData
	msgTaskbarCreated uint32
	trayWndProc       uintptr
	className, _      = syscall.UTF16FromString("TaskbarFixTrayWnd")
	tipText, _        = syscall.UTF16FromString("TaskbarFix - 任务栏图标修复")

	// 点击菜单后由主循环消费；暂停开关跨 goroutine 共享
	actions = make(chan string, 8)
	paused  atomic.Bool
)

// Actions 返回托盘“立即修复”请求通道
func Actions() <-chan string {
	return actions
}

// Paused 报告当前是否处于暂停监听状态
func Paused() bool {
	return paused.Load()
}

// SignalExisting 通知已在运行的实例：刚才执行了一次修复，请弹气泡
func SignalExisting() {
	name, _ := syscall.UTF16PtrFromString(`Local\TaskbarFix_Signal`)
	h, _, _ := win32.CreateEventW.Call(0, 0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return
	}
	win32.SetEvent.Call(h)
	win32.CloseHandle.Call(h)
}

func updateTrayTip() {
	var t string
	if paused.Load() {
		t = "TaskbarFix - 已暂停"
	} else {
		t = "TaskbarFix - 监听中"
	}
	u, _ := syscall.UTF16FromString(t)
	copy(nid.SzTip[:], u)
	nid.UFlags = nifTip
	win32.ShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
	nid.UFlags = nifMsg | nifIcon | nifTip
}

// loadTrayIcon 优先加载 exe 同目录下的 taskbarfix.ico，找不到时回退到系统通用图标
func loadTrayIcon() uintptr {
	if exe, err := os.Executable(); err == nil {
		ico := filepath.Join(filepath.Dir(exe), "taskbarfix.ico")
		if _, statErr := os.Stat(ico); statErr == nil {
			p, _ := syscall.UTF16PtrFromString(ico)
			cx, _, _ := win32.GetSystemMetrics.Call(smCxSmIcon)
			if cx == 0 {
				cx = 16
			}
			// IMAGE_ICON=1, LR_LOADFROMFILE=0x10, LR_SHARED=0x8000
			h, _, _ := win32.LoadImageW.Call(0, uintptr(unsafe.Pointer(p)), 1, cx, cx, 0x10|0x8000)
			if h != 0 {
				return h
			}
		}
	}
	h, _, _ := win32.LoadIconW.Call(0, idiApplication)
	return h
}

// requestQuit 统一退出流程：移除图标 → 销毁窗口 → 结束进程
func requestQuit() {
	removeTrayIcon()
	if trayHwnd != 0 {
		win32.DestroyWindow.Call(trayHwnd)
	}
	logx.Printf("用户退出，进程结束")
	logx.Close()
	os.Exit(0)
}

// trayIconRect 查询托盘图标在屏幕上的实际矩形，用于确认图标真的挂上去了
func trayIconRect() (rect, bool) {
	id := notifyIconIdentifier{
		CbSize: uint32(unsafe.Sizeof(notifyIconIdentifier{})),
		HWnd:   trayHwnd,
		UID:    1,
	}
	var rc rect
	hr, _, _ := win32.ShellNotifyIconGetRect.Call(uintptr(unsafe.Pointer(&id)), uintptr(unsafe.Pointer(&rc)))
	return rc, hr == 0
}

func addTrayIcon() {
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = trayHwnd
	nid.UID = 1
	nid.UFlags = nifMsg | nifIcon | nifTip
	nid.UCallbackMessage = wmTray
	nid.HIcon = loadTrayIcon()
	copy(nid.SzTip[:], tipText)
	r, _, err := win32.ShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	if r == 0 {
		logx.Printf("警告: Shell_NotifyIcon 注册失败: %v (cbSize=%d hIcon=%d)", err, nid.CbSize, nid.HIcon)
	} else if rc, ok := trayIconRect(); ok {
		logx.Printf("托盘图标已注册，屏幕矩形=(%d,%d)-(%d,%d) cbSize=%d hIcon=%d", rc.Left, rc.Top, rc.Right, rc.Bottom, nid.CbSize, nid.HIcon)
	} else {
		logx.Printf("托盘图标注册返回成功但查不到矩形（可能被系统隐藏）cbSize=%d hIcon=%d", nid.CbSize, nid.HIcon)
	}
}

func removeTrayIcon() {
	win32.ShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

// showBalloon 通过气泡提示告知用户动作已执行（双击启动 / 第二次启动时）
func showBalloon(title, msg string) {
	var n notifyIconData = nid
	n.UFlags = nifInfo
	t, _ := syscall.UTF16FromString(title)
	m, _ := syscall.UTF16FromString(msg)
	copy(n.SzInfoTitle[:], t)
	copy(n.SzInfo[:], m)
	n.DwInfoFlags = niffInfo
	win32.ShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&n)))
}

// startSignalWatcher 监听“第二实例启动”的信号，收到后弹出气泡
func startSignalWatcher() {
	go func() {
		name, _ := syscall.UTF16PtrFromString(`Local\TaskbarFix_Signal`)
		h, _, _ := win32.CreateEventW.Call(0, 0, 0, uintptr(unsafe.Pointer(name)))
		if h == 0 {
			return
		}
		for {
			r, _, _ := win32.WaitForSingleObject.Call(h, 0xFFFFFFFF) // INFINITE
			if r != 0 {
				return
			}
			win32.PostMessageW.Call(trayHwnd, wmSignal, 0, 0)
		}
	}()
}

func showMenu() {
	var pt point
	win32.GetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

	menu, _, _ := win32.CreatePopupMenu.Call()
	defer win32.DestroyMenu.Call(menu)

	s1, _ := syscall.UTF16PtrFromString("立即修复")
	win32.AppendMenuW.Call(menu, mfString, cmdFix, uintptr(unsafe.Pointer(s1)))

	// 一个菜单项同时表达状态和操作：✓ 监听中（点一下暂停）/ ✕ 暂停监听（点一下恢复）
	toggleLabel := "✓ 监听中"
	if paused.Load() {
		toggleLabel = "✕ 暂停监听"
	}
	tg, _ := syscall.UTF16PtrFromString(toggleLabel)
	win32.AppendMenuW.Call(menu, mfString, cmdPause, uintptr(unsafe.Pointer(tg)))

	// 开机自启开关：同样用 ✓ / ✕ 表示当前状态
	autoLabel := "✕ 开机自启"
	if autostart.Enabled() {
		autoLabel = "✓ 开机自启"
	}
	ag, _ := syscall.UTF16PtrFromString(autoLabel)
	win32.AppendMenuW.Call(menu, mfString, cmdAutostart, uintptr(unsafe.Pointer(ag)))

	win32.AppendMenuW.Call(menu, mfSeparator, 0, 0)
	s3, _ := syscall.UTF16PtrFromString("退出")
	win32.AppendMenuW.Call(menu, mfString, cmdQuit, uintptr(unsafe.Pointer(s3)))

	win32.SetForegroundWindow.Call(trayHwnd)
	r, _, _ := win32.TrackPopupMenu.Call(menu, tpmRightButton|tpmReturnCmd, uintptr(pt.X), uintptr(pt.Y), 0, trayHwnd, 0)

	switch uint32(r) {
	case cmdFix:
		select {
		case actions <- "fix":
		default:
		}
	case cmdPause:
		paused.Store(!paused.Load())
		updateTrayTip()
	case cmdAutostart:
		on, err := autostart.Toggle()
		if err != nil {
			logx.Printf("开机自启设置失败: %v", err)
			showBalloon("TaskbarFix", "开机自启设置失败: "+err.Error())
			return
		}
		if on {
			logx.Printf("已开启开机自启")
			showBalloon("TaskbarFix", "已开启开机自启")
		} else {
			logx.Printf("已关闭开机自启")
			showBalloon("TaskbarFix", "已关闭开机自启")
		}
	case cmdQuit:
		requestQuit()
	}
}

func trayProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	switch uint32(msg) {
	case wmTray:
		switch uint32(lparam) {
		case wmRButtonUp, wmContextMenu:
			showMenu()
		case wmLButtonDbl:
			select {
			case actions <- "fix":
			default:
			}
		}
		return 0
	case wmDestroy:
		win32.PostQuitMessage.Call(0)
		return 0
	case wmClose:
		requestQuit()
		return 0
	case wmSignal:
		showBalloon("TaskbarFix", "已执行一次任务栏图标修复")
		return 0
	case wmStartBalloon:
		showBalloon("TaskbarFix", "已启动，正在监听虚拟桌面切换")
		return 0
	default:
		if msgTaskbarCreated != 0 && uint32(msg) == msgTaskbarCreated {
			addTrayIcon()
			return 0
		}
	}
	r, _, _ := win32.DefWindowProcW.Call(hwnd, msg, wparam, lparam)
	return r
}

// Create 创建隐藏窗口并挂上托盘图标；必须在持有消息循环的线程上调用
func Create() bool {
	hInst, _, _ := win32.GetModuleHandleW.Call(0)
	trayWndProc = syscall.NewCallback(trayProc)

	wc := wndClassExW{
		LpfnWndProc:   trayWndProc,
		HInstance:     hInst,
		LpszClassName: &className[0],
	}
	wc.CbSize = uint32(unsafe.Sizeof(wc))
	if r, _, err := win32.RegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		// 1410 = ERROR_CLASS_ALREADY_EXISTS，重复注册不算失败
		if e, ok := err.(syscall.Errno); !ok || e != 1410 {
			logx.Printf("RegisterClassExW 失败: %v", err)
			return false
		}
	}

	// WS_POPUP 顶层窗口但不显示：托盘图标需要普通窗口，消息专用窗口会导致图标不出现
	hwnd, _, err := win32.CreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(&className[0])),
		0,
		wmPopupStyle,
		0, 0, 0, 0,
		0, // 无父窗口
		0,
		hInst,
		0,
	)
	if hwnd == 0 {
		logx.Printf("CreateWindowExW 失败: %v", err)
		return false
	}
	trayHwnd = hwnd
	addTrayIcon()
	// 图标刚注册时立刻发气泡会被系统忽略，延后一点再弹
	go func() {
		time.Sleep(1200 * time.Millisecond)
		win32.PostMessageW.Call(trayHwnd, wmStartBalloon, 0, 0)
	}()
	startSignalWatcher()

	name, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	r, _, _ := win32.RegisterWindowMessageW.Call(uintptr(unsafe.Pointer(name)))
	msgTaskbarCreated = uint32(r)
	return true
}
