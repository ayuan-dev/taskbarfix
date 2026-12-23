// Package tray 实现 Win32 原生托盘图标：图标宿主窗口、右键菜单、气泡提示、
// 第二实例信号监听与退出流程。全部走 Shell_NotifyIcon，无第三方库。
package tray

import (
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"taskbarfix/internal/autostart"
	"taskbarfix/internal/logx"
	"taskbarfix/internal/uninstall"
	"taskbarfix/internal/win32"
)

const (
	wmApp          = 0x8000
	wmTray         = wmApp + 1
	wmSignal       = wmApp + 2
	wmStartBalloon = wmApp + 3
	wmNull         = 0x0000
	wmDestroy      = 0x0002
	wmLButtonUp    = 0x0202
	wmRButtonUp    = 0x0205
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
	mfChecked   = 0x8
	mfGrayed    = 0x1
	mfSeparator = 0x800

	tpmRightButton = 0x0002
	tpmReturnCmd   = 0x0100

	idiApplication = 32512
	smCxSmIcon     = 49
	smCySmIcon     = 50

	keyRead = 0x20019

	swShowNormal = 1
	diNormal     = 3
	dibRGBColors = 0

	cmdFix        = 1
	cmdPause      = 2
	cmdAutostart  = 3
	cmdOpenLog    = 4
	cmdOpenFolder = 5
	cmdUninstall  = 6
	cmdQuit       = 7

	// MessageBox 按钮与图标
	mbYesNo       = 0x00000004
	mbIconError   = 0x00000010
	mbIconWarning = 0x00000030
	mbDefButton2  = 0x00000100
	idYes         = 6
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

// 以下三个结构用于把图标离屏绘制成 32 位位图后去色
type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type bitmapInfo struct {
	BmiHeader bitmapInfoHeader
	BmiColors [1]uint32
}

type iconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

var (
	trayHwnd          uintptr
	nid               notifyIconData
	msgTaskbarCreated uint32
	trayWndProc       uintptr
	className, _      = syscall.UTF16FromString("TaskbarFixTrayWnd")
	tipText, _        = syscall.UTF16FromString("TaskbarFix - 任务栏图标修复")

	// 正常态 / 暂停态（灰显）图标句柄
	iconNormal uintptr
	iconPaused uintptr

	// 主循环每秒上报一次当前桌面的应用窗口数，供菜单状态栏显示
	windowCount atomic.Int64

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

// SetWindowCount 由主循环上报当前桌面的应用窗口数，供菜单状态栏显示
// （窗口枚举与 COM 都留在主线程，UI 线程只读这个值）
func SetWindowCount(n int) {
	windowCount.Store(int64(n))
}

// ApplySystemTheme 让系统菜单跟随系统深浅色：深色时启用 uxtheme 的 ForceDark。
// 必须在创建任何窗口前调用；系统不认这两个序号时静默保持默认外观。
func ApplySystemTheme() {
	if appsUseLightTheme() {
		return
	}
	// 序号 135 = SetPreferredAppMode(int)，2 = ForceDark
	setPreferred := win32.ProcByOrdinal("uxtheme.dll", 135)
	if setPreferred == 0 {
		return
	}
	if r, _, _ := syscall.SyscallN(setPreferred, 2); r > 3 {
		return
	}
	// 序号 136 = FlushMenuThemes()
	if flush := win32.ProcByOrdinal("uxtheme.dll", 136); flush != 0 {
		syscall.SyscallN(flush)
	}
}

// appsUseLightTheme 读取系统「应用模式」是否为浅色；读不到时按浅色处理
func appsUseLightTheme() bool {
	const personalizePath = `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`
	var hKey syscall.Handle
	pathPtr, _ := syscall.UTF16PtrFromString(personalizePath)
	r, _, _ := win32.RegOpenKeyExW.Call(
		uintptr(syscall.HKEY_CURRENT_USER),
		uintptr(unsafe.Pointer(pathPtr)),
		0,
		keyRead,
		uintptr(unsafe.Pointer(&hKey)),
	)
	if r != 0 {
		return true
	}
	defer win32.RegCloseKey.Call(uintptr(hKey))

	namePtr, _ := syscall.UTF16PtrFromString("AppsUseLightTheme")
	var v uint32
	size := uint32(unsafe.Sizeof(v))
	var typ uint32
	r, _, _ = win32.RegQueryValueExW.Call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(unsafe.Pointer(&typ)),
		uintptr(unsafe.Pointer(&v)),
		uintptr(unsafe.Pointer(&size)),
	)
	if r != 0 {
		return true
	}
	return v != 0
}

// updateTrayState 同步托盘提示文字与图标（暂停时换成灰显图标）
func updateTrayState() {
	t := "TaskbarFix - 监听中"
	if paused.Load() {
		t = "TaskbarFix - 已暂停"
	}
	u, _ := syscall.UTF16FromString(t)
	copy(nid.SzTip[:], u)
	nid.UFlags = nifTip | nifIcon
	nid.HIcon = currentIcon()
	win32.ShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
	nid.UFlags = nifMsg | nifIcon | nifTip
}

// currentIcon 返回当前应显示的图标；暂停态首次使用时才生成灰显版本
func currentIcon() uintptr {
	if !paused.Load() {
		return iconNormal
	}
	if iconPaused == 0 {
		iconPaused = grayIcon(iconNormal)
	}
	if iconPaused == 0 {
		return iconNormal
	}
	return iconPaused
}

// grayIcon 把图标离屏绘制到 32 位 DIB 后按亮度去色，返回新图标句柄；
// 失败返回 0，调用方回退到原图标。
func grayIcon(src uintptr) uintptr {
	if src == 0 {
		return 0
	}
	cx, _, _ := win32.GetSystemMetrics.Call(smCxSmIcon)
	cy, _, _ := win32.GetSystemMetrics.Call(smCySmIcon)
	if cx == 0 || cy == 0 {
		return 0
	}

	bmi := bitmapInfo{BmiHeader: bitmapInfoHeader{
		BiSize:     uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		BiWidth:    int32(cx),
		BiHeight:   -int32(cy), // 负高度表示自上而下，便于按行遍历像素
		BiPlanes:   1,
		BiBitCount: 32,
	}}
	var bits unsafe.Pointer
	hbm, _, _ := win32.CreateDIBSection.Call(0, uintptr(unsafe.Pointer(&bmi)), dibRGBColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hbm == 0 || bits == nil {
		return 0
	}
	defer win32.DeleteObject.Call(hbm)

	hdc, _, _ := win32.CreateCompatibleDC.Call(0)
	if hdc == 0 {
		return 0
	}
	old, _, _ := win32.SelectObject.Call(hdc, hbm)
	win32.DrawIconEx.Call(hdc, 0, 0, src, cx, cy, 0, 0, diNormal)
	win32.SelectObject.Call(hdc, old)
	win32.DeleteDC.Call(hdc)

	px := unsafe.Slice((*uint8)(bits), int(cx*cy*4))
	for i := 0; i+3 < len(px); i += 4 {
		b, g, r := uint32(px[i]), uint32(px[i+1]), uint32(px[i+2])
		l := uint8((r*299 + g*587 + b*114) / 1000)
		px[i], px[i+1], px[i+2] = l, l, l
	}

	mask, _, _ := win32.CreateBitmap.Call(cx, cy, 1, 1, 0)
	ii := iconInfo{FIcon: 1, HbmMask: mask, HbmColor: hbm}
	h, _, _ := win32.CreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	if mask != 0 {
		win32.DeleteObject.Call(mask)
	}
	return h
}

// statusText 生成菜单顶部的状态行
func statusText() string {
	state := "监听中"
	if paused.Load() {
		state = "已暂停"
	}
	return fmt.Sprintf("TaskbarFix · %s · 当前桌面 %d 个窗口", state, windowCount.Load())
}

// appendItem 追加一个菜单项；text 为空表示分隔线
func appendItem(menu uintptr, flags, id uintptr, text string) {
	if text == "" {
		win32.AppendMenuW.Call(menu, flags, 0, 0)
		return
	}
	s, _ := syscall.UTF16PtrFromString(text)
	win32.AppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(s)))
}

// checkedFlag 把 bool 转成菜单的勾选标志位
func checkedFlag(on bool) uintptr {
	if on {
		return mfChecked
	}
	return 0
}

// openPath 用系统默认方式打开文件或目录
func openPath(path string) {
	if path == "" {
		return
	}
	verb, _ := syscall.UTF16PtrFromString("open")
	p, _ := syscall.UTF16PtrFromString(path)
	win32.ShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(p)), 0, 0, swShowNormal)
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

// confirmUninstall 弹出系统对话框二次确认，默认按钮为「否」
func confirmUninstall() bool {
	text := "将执行以下清理并退出：\r\n" +
		"· 移除开机自启项\r\n" +
		"· 删除日志文件（TaskbarFix.log / TaskbarFix.log.1）\r\n" +
		"· 删除程序文件（taskbarfix.exe、taskbarfix.ico）"
	title := "卸载 TaskbarFix"
	t, _ := syscall.UTF16PtrFromString(text)
	c, _ := syscall.UTF16PtrFromString(title)
	r, _, _ := win32.MessageBoxW.Call(
		trayHwnd,
		uintptr(unsafe.Pointer(t)),
		uintptr(unsafe.Pointer(c)),
		mbYesNo|mbIconWarning|mbDefButton2,
	)
	return r == idYes
}

// runUninstall 完整卸载：确认 → 去自启、删日志、安排自删程序文件 → 退出
func runUninstall() {
	if !confirmUninstall() {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		logx.Printf("卸载失败: 取不到程序路径: %v", err)
		return
	}
	logPath := logx.Path()

	logx.Printf("用户选择卸载，开始清理")
	removeTrayIcon()
	if trayHwnd != 0 {
		win32.DestroyWindow.Call(trayHwnd)
	}
	logx.Close() // 日志文件必须先关闭才能删除

	if err := uninstall.Run(logPath, exe); err != nil {
		// 自删命令没起来时明确提示，避免进程退出后残留文件无人知道
		logx.Printf("卸载未完成: %v", err)
		msg, _ := syscall.UTF16PtrFromString("自动删除程序文件失败，请手动删除：\r\n" + exe)
		title, _ := syscall.UTF16PtrFromString("卸载未完成")
		win32.MessageBoxW.Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), mbIconError)
	}
	os.Exit(0)
}

// trayIconRect 查询托盘图标在屏幕上的实际矩形，用于确认图标真的挂上去了
func trayIconRect() (rect, bool) {
	// 排障用的可选接口，缺导出时直接跳过，不能让进程崩掉
	if err := win32.ShellNotifyIconGetRect.Find(); err != nil {
		return rect{}, false
	}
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
	if iconNormal == 0 {
		iconNormal = loadTrayIcon()
	}
	nid.HIcon = currentIcon()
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

	// 勾选类操作执行后菜单会关闭，这里在同一位置重新弹出，
	// 方便连续切换“暂停监听 / 开机自启”，不必每次都重新点击托盘图标。
	for {
		menu, _, _ := win32.CreatePopupMenu.Call()
		if menu == 0 {
			return
		}

		// 顶部状态行：灰色不可点，直接给出运行状态与当前桌面窗口数
		appendItem(menu, mfString|mfGrayed, 0, statusText())
		appendItem(menu, mfSeparator, 0, "")

		// 立即修复设为默认项（加粗，回车触发）
		appendItem(menu, mfString, cmdFix, "立即修复(&F)")
		appendItem(menu, mfString|checkedFlag(paused.Load()), cmdPause, "暂停监听(&P)")
		appendItem(menu, mfString|checkedFlag(autostart.Enabled()), cmdAutostart, "开机自启(&A)")

		appendItem(menu, mfSeparator, 0, "")
		appendItem(menu, mfString, cmdOpenLog, "打开日志(&L)")
		appendItem(menu, mfString, cmdOpenFolder, "打开程序目录(&D)")

		appendItem(menu, mfSeparator, 0, "")
		appendItem(menu, mfString, cmdUninstall, "卸载(&U)")
		appendItem(menu, mfString, cmdQuit, "退出(&X)")

		win32.SetMenuDefaultItem.Call(menu, cmdFix, 0)

		win32.SetForegroundWindow.Call(trayHwnd)
		r, _, _ := win32.TrackPopupMenu.Call(menu, tpmRightButton|tpmReturnCmd, uintptr(pt.X), uintptr(pt.Y), 0, trayHwnd, 0)
		win32.DestroyMenu.Call(menu)
		// 菜单关闭后补一条空消息，避免菜单短暂置顶残留
		win32.PostMessageW.Call(trayHwnd, wmNull, 0, 0)

		switch uint32(r) {
		case cmdFix:
			select {
			case actions <- "fix":
			default:
			}
			return
		case cmdPause:
			paused.Store(!paused.Load())
			updateTrayState()
			logx.Printf("暂停监听 -> %v", paused.Load())
			continue // 状态变了，重开菜单让勾选立即反映出来
		case cmdAutostart:
			if _, err := autostart.Toggle(); err != nil {
				logx.Printf("开机自启设置失败: %v", err)
				showBalloon("TaskbarFix", "开机自启设置失败: "+err.Error())
			} else {
				logx.Printf("开机自启 -> %v", autostart.Enabled())
			}
			continue
		case cmdOpenLog:
			openPath(logx.Path())
			return
		case cmdOpenFolder:
			if exe, err := os.Executable(); err == nil {
				openPath(filepath.Dir(exe))
			}
			return
		case cmdUninstall:
			runUninstall()
			return
		case cmdQuit:
			requestQuit()
			return
		default: // 0 = 取消、ESC 或点击菜单外部
			return
		}
	}
}

func trayProc(hwnd, msg, wparam, lparam uintptr) uintptr {
	switch uint32(msg) {
	case wmTray:
		switch uint32(lparam) {
		case wmLButtonUp, wmRButtonUp, wmContextMenu:
			showMenu()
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
