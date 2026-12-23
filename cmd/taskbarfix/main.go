// taskbarfix 监听虚拟桌面切换，自动重建任务栏按钮以修复图标变白方块的问题。
//
// 不使用任何第三方依赖，只调用 Win32 / COM：
//   - WinEvent 钩子（EVENT_OBJECT_CREATE / EVENT_OBJECT_SHOW）捕获新窗口
//   - 注册表 CurrentVirtualDesktop 比对捕获虚拟桌面切换
//   - ITaskbarList 的 DeleteTab / AddTab 强制任务栏重新读取窗口图标
package main

import (
	"flag"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"taskbarfix/internal/autostart"
	"taskbarfix/internal/logx"
	"taskbarfix/internal/taskbar"
	"taskbarfix/internal/tray"
	"taskbarfix/internal/win32"
)

const (
	eventObjectCreate      = 0x8000
	eventObjectShow        = 0x8002
	wineventOutOfContext   = 0x0000
	wineventSkipOwnProcess = 0x0002
	objidWindow            = 0
)

var hookCallback uintptr

// startUI 在独占线程上安装可选的 WinEvent 钩子与托盘图标，随后进入消息循环
func startUI(ch chan uintptr, withHook, withTray bool) {
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		if withHook {
			hookCallback = syscall.NewCallback(func(hook, event, hwnd, idObject, idChild, thread, evtTime uintptr) uintptr {
				if uint32(idObject&0xffffffff) != objidWindow || uint32(idChild&0xffffffff) != 0 {
					return 0
				}
				if taskbar.IsAppWindow(hwnd) {
					select {
					case ch <- hwnd:
					default:
					}
				}
				return 0
			})

			h, _, _ := win32.SetWinEventHook.Call(
				eventObjectCreate,
				eventObjectShow,
				0,
				hookCallback,
				0,
				0,
				wineventOutOfContext|wineventSkipOwnProcess,
			)
			if h == 0 {
				logx.Printf("错误: SetWinEventHook 失败")
			}
		}

		if withTray {
			if !tray.Create() {
				logx.Printf("警告: 托盘图标创建失败，改为无界面运行")
			}
		}

		var m win32.MSG
		for {
			r, _, _ := win32.GetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 {
				return
			}
			win32.TranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			win32.DispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()
}

func main() {
	runtime.LockOSThread()
	runtime.GOMAXPROCS(2)

	quiet := flag.Int("quiet", 220, "新窗口静默时间（毫秒），连续这么久没有新窗口才统一处理")
	maxWait := flag.Int("maxwait", 600, "最长等待上限（毫秒），累计等满即强制处理")
	switchDelay := flag.Int("switchdelay", 0, "桌面切换后额外等待（毫秒）；默认 0，让重建藏在切换动画里")
	switchSettle := flag.Int("switchsettle", 0, "桌面切换沉淀时间（毫秒）；默认 0 立即处理")
	switchCooldown := flag.Int("switchcooldown", 0, "两次切换处理的最小间隔（毫秒）")
	verifyDelay := flag.Int("verifydelay", 180, "切换处理后再复核一遍的延迟（毫秒）；修补个别窗口残留的白块，0 关闭")
	interval := flag.Int("interval", 40, "主循环轮询间隔（毫秒）")
	newWindowFlag := flag.Bool("newwindow", false, "启用新窗口监听（默认关闭：Windows 自身正常，介入只会造成抖动）")
	noSwitch := flag.Bool("noswitch", false, "不处理桌面切换")
	noTray := flag.Bool("notray", false, "不显示托盘图标，纯后台运行")
	once := flag.Bool("once", false, "只执行一次全量处理后退出")
	method := flag.String("method", "retab", "处理方式：retab（删除重建按钮，有闪动）或 resend（重发图标，无闪动）")
	memstat := flag.Bool("memstat", false, "每 30 秒输出一次 Go 内存统计（排障用）")
	dumpWindows := flag.Bool("dumpwindows", false, "输出当前桌面被统计的窗口清单后退出（排障用）")
	logPath := flag.String("log", logx.DefaultPath(), "日志文件路径")
	flag.Parse()

	logx.Init(*logPath)

	hr, _, _ := win32.CoInitializeEx.Call(0, win32.CoInitApartment)
	if hr != 0 && hr != 1 { // 1 = S_FALSE，已初始化过
		logx.Fatalf("错误: CoInitializeEx 失败 0x%X", hr)
	}

	// 系统使用深色主题时让托盘菜单跟随；必须在创建任何窗口前调用
	tray.ApplySystemTheme()

	if *dumpWindows {
		wins := taskbar.ListTaskbarWindows()
		logx.Printf("窗口清单 | 任务栏按钮 %d 个", len(wins))
		for _, h := range wins {
			class, title, pid := taskbar.WindowInfo(h)
			logx.Printf("  hwnd=%#x pid=%d class=%s title=%q", h, pid, class, title)
		}
		return
	}

	if *once {
		if *method == "resend" {
			n := taskbar.ResendAll()
			logx.Printf("单次重发完成，处理 %d 个窗口", n)
			return
		}
		n := taskbar.RetabAll()
		logx.Printf("单次重建完成，处理 %d 个按钮", n)
		return
	}

	if !acquireSingleInstance() {
		// 已有实例：这次启动当作一次“手动修复”，并通过气泡让用户看到反馈
		n := taskbar.RetabAll()
		tray.SignalExisting()
		logx.Printf("已有实例在运行，本次启动执行一次修复（%d 个按钮）后退出", n)
		return
	}

	noNewWindow := !*newWindowFlag

	// 程序被移动过（例如从旧目录迁到 dist）时，同步开机自启登记路径
	if autostart.Refresh() {
		logx.Printf("开机自启路径已更新为当前程序路径")
	}

	lastDesktop, haveDesktop := taskbar.DesktopSignature()
	if !haveDesktop && !*noSwitch {
		logx.Fatalf("错误: 读不到 CurrentVirtualDesktop，无法监听桌面切换")
	}

	hookCh := make(chan uintptr, 256)
	startUI(hookCh, !noNewWindow, !*noTray)

	useResend := *method == "resend"

	wins := taskbar.ListTaskbarWindows()
	tray.SetWindowCount(len(wins))
	logx.Printf("监听已启动 | 方式=%s 新窗口=%v 沉淀=%dms 等待=%dms 冷却=%dms 轮询=%dms 当前桌面按钮=%d",
		*method, !noNewWindow, *switchSettle, *switchDelay, *switchCooldown, *interval, len(wins))

	pending := make(map[uintptr]time.Time)
	var lastNewAt, firstAtTime time.Time
	switchCount, batchCount := 0, 0

	// 已登记窗口：窗口重新显示（切桌面、任务视图悬停）不算新窗口
	known := make(map[uintptr]bool)
	for _, h := range taskbar.ListAppWindows() {
		known[h] = true
	}
	lastKnownRefresh := time.Now()

	// 桌面切换沉淀：Win+Tab 里鼠标划过预览会连续改变桌面，必须等稳定后再动作
	lastHandled := lastDesktop
	var settleSig [16]byte
	var settleAt time.Time
	var lastSwitchAction time.Time

	// 切换后复核：个别窗口在切换瞬间重建仍可能残留白块，稍后再补一遍
	var verifyAt time.Time
	verifyPending := false
	verifyCount := 0

	var lastMemAt time.Time

	ticker := time.NewTicker(time.Duration(*interval) * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case h := <-hookCh:
			// 已登记的窗口只是“重新显示”（切桌面 / 任务视图悬停），不是新窗口
			if known[h] {
				continue
			}
			if taskbar.TaskViewActive() {
				continue
			}
			if _, ok := pending[h]; !ok {
				now := time.Now()
				pending[h] = now
				lastNewAt = now
				if firstAtTime.IsZero() {
					firstAtTime = now
				}
			}

		case <-tray.Actions():
			// 托盘菜单/双击触发的立即修复
			if useResend {
				n := taskbar.ResendAll()
				logx.Printf("手动修复(resend) -> 处理 %d 个窗口", n)
			} else {
				n := taskbar.RetabAll()
				logx.Printf("手动修复(retab) -> 处理 %d 个按钮", n)
			}
			pending = make(map[uintptr]time.Time)
			firstAtTime = time.Time{}

		case <-ticker.C:
			// 任务视图打开期间整体静默：悬停预览会连续改变桌面 ID，此时不能动作
			if taskbar.TaskViewActive() {
				settleSig = [16]byte{}
				pending = make(map[uintptr]time.Time)
				firstAtTime = time.Time{}
				continue
			}

			// 周期校准已知窗口集合，剔除已关闭的窗口
			if time.Since(lastKnownRefresh) >= time.Second {
				fresh := make(map[uintptr]bool)
				for _, h := range taskbar.ListAppWindows() {
					fresh[h] = true
				}
				for h := range known {
					if !fresh[h] {
						delete(known, h)
					}
				}
				known = fresh
				lastKnownRefresh = time.Now()
				tray.SetWindowCount(len(taskbar.ListTaskbarWindows()))
			}

			// 排障：定时输出 Go 内存统计
			if *memstat && time.Since(lastMemAt) >= 30*time.Second {
				var ms runtime.MemStats
				runtime.ReadMemStats(&ms)
				logx.Printf("内存 | HeapAlloc=%.1fMB HeapInuse=%.1fMB HeapSys=%.1fMB StackInuse=%.1fMB Sys=%.1fMB NumGC=%d",
					float64(ms.HeapAlloc)/1e6, float64(ms.HeapInuse)/1e6, float64(ms.HeapSys)/1e6,
					float64(ms.StackInuse)/1e6, float64(ms.Sys)/1e6, ms.NumGC)
				lastMemAt = time.Now()
			}

			// 1) 桌面切换（带沉淀与冷却）
			if !*noSwitch {
				if sig, ok := taskbar.DesktopSignature(); ok && sig != settleSig {
					settleSig = sig
					settleAt = time.Now()
				}
				if settleSig != ([16]byte{}) && settleSig != lastHandled &&
					time.Since(settleAt) >= time.Duration(*switchSettle)*time.Millisecond &&
					time.Since(lastSwitchAction) >= time.Duration(*switchCooldown)*time.Millisecond {
					// 桌面已经稳定，且离上次动作够久
					pending = make(map[uintptr]time.Time)
					firstAtTime = time.Time{}
					lastHandled = settleSig
					lastSwitchAction = time.Now()
					if tray.Paused() {
						continue
					}
					time.Sleep(time.Duration(*switchDelay) * time.Millisecond)
					switchCount++
					var n int
					if useResend {
						n = taskbar.ResendAll()
					} else {
						n = taskbar.RetabAll()
					}
					logx.Printf("切换 #%d -> 处理 %d 个（沉淀 %dms）", switchCount, n, *switchSettle)
					pending = make(map[uintptr]time.Time)
					firstAtTime = time.Time{}
					// 新桌面上的窗口全部登记，避免它们的 show 事件被当成新窗口
					fresh := make(map[uintptr]bool)
					for _, h := range taskbar.ListAppWindows() {
						fresh[h] = true
					}
					known = fresh
					lastKnownRefresh = time.Now()
					tray.SetWindowCount(len(taskbar.ListTaskbarWindows()))
					if *verifyDelay > 0 {
						verifyAt = time.Now().Add(time.Duration(*verifyDelay) * time.Millisecond)
						verifyPending = true // 连切时会被覆盖，最终只复核最后一跳
					}
					continue
				}
			}

			// 2) 切换后复核：补一遍重建，修补个别窗口残留的白块
			if verifyPending && !time.Now().Before(verifyAt) {
				verifyPending = false
				if tray.Paused() {
					continue
				}
				var n int
				if useResend {
					n = taskbar.ResendAll()
				} else {
					n = taskbar.RetabAll()
				}
				verifyCount++
				logx.Printf("复核 #%d -> 补处理 %d 个", verifyCount, n)
				continue
			}

			// 3) 新窗口批量处理
			if noNewWindow || len(pending) == 0 {
				continue
			}
			if tray.Paused() {
				pending = make(map[uintptr]time.Time)
				firstAtTime = time.Time{}
				continue
			}
			now := time.Now()
			quietMs := now.Sub(lastNewAt).Milliseconds()
			waitedMs := now.Sub(firstAtTime).Milliseconds()
			if quietMs < int64(*quiet) && waitedMs < int64(*maxWait) {
				continue
			}
			ok, total := 0, len(pending)
			for h := range pending {
				if useResend {
					if taskbar.ResendIcon(h) {
						ok++
					}
				} else if taskbar.RetabOne(h) {
					ok++
				}
				known[h] = true
			}
			pending = make(map[uintptr]time.Time)
			firstAtTime = time.Time{}
			batchCount++
			logx.Printf("新窗口批 #%d -> 处理 %d 个，成功 %d 个（静默 %dms / 累计 %dms）", batchCount, total, ok, quietMs, waitedMs)
		}
	}
}

// acquireSingleInstance 单实例保护：避免同时跑多个副本互相抢任务栏
func acquireSingleInstance() bool {
	name, _ := syscall.UTF16PtrFromString(`Local\TaskbarFix_SingleInstance`)
	h, _, err := win32.CreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return true
	}
	if errno, ok := err.(syscall.Errno); ok && errno == 183 { // ERROR_ALREADY_EXISTS
		return false
	}
	return true
}
