# TaskbarFix

修复 Windows 11 **切换虚拟桌面后任务栏按钮图标变成白方块**的问题。

用 `Ctrl + Win + 方向键` 切桌面后，任务栏上的应用图标会变成白色方块，微软到 Windows 11 26300.10253 仍未修复，也没有官方补丁。本工具用外部强制重建任务栏按钮的方式绕过：在桌面切换的瞬间对窗口执行 `ITaskbarList::DeleteTab` + `AddTab`，让任务栏重新读取图标，且重建被切换动画遮挡，肉眼无感。

## 特性

- **切桌面瞬间重建**：轮询注册表 `CurrentVirtualDesktop` 检测切换，延迟参数默认全 0，重建藏在切换动画里，不闪不抖
- **只处理当前桌面**：用 `IVirtualDesktopManager::IsWindowOnCurrentVirtualDesktop` 过滤，不会把其它桌面的窗口拉到当前任务栏
- **任务视图静默**：前台是 `ShellExperienceHost`（Win+Tab）期间完全不动作，避免鼠标划过预览触发几十次重建
- **托盘菜单**：顶部状态行（监听中/已暂停 + 当前桌面窗口数）、立即修复（默认项）、暂停监听与开机自启（真勾选）、打开日志、打开程序目录、卸载、退出；左键单击即可弹出，深色主题下菜单跟随系统
- **状态可见**：暂停时托盘图标灰显、悬停提示变「已暂停」，不必依赖容易被免打扰吞掉的气泡
- **单实例保护**：已有一个实例在跑时，再次双击只会执行一次修复并提示，不会起第二个常驻进程
- **零第三方依赖**：只调用 Win32 / COM，GUI 子系统无控制台窗口

## 系统要求

- Windows 11（amd64），需要在用户会话中运行（不是 Windows 服务）
- 自行构建需要 Go 1.25 或更高

## 快速开始

1. 取到 `taskbarfix.exe` 与 `taskbarfix.ico`，**放在同一目录**（图标缺失会回退为系统通用图标）
2. 双击 `taskbarfix.exe`，托盘出现图标（默认在 `^` 折叠区，可拖到任务栏常显）
3. 需要开机自启时：托盘图标右键 → `开机自启`

## 托盘菜单

```
TaskbarFix · 监听中 · 当前桌面 5 个窗口
──────────────────────────────
立即修复(&F)
✓ 暂停监听(&P)
✓ 开机自启(&A)
──────────────────────────────
打开日志(&L)
打开程序目录(&D)
──────────────────────────────
卸载(&U)
退出(&X)
```

左键或右键单击托盘图标都会弹出菜单；`立即修复` 是默认项，打开菜单后直接回车即可执行。

状态行的数量是「任务栏上真正有按钮的窗口」：被 DWM 隐藏的窗口（其它虚拟桌面、挂起的 UWP、输入法浮层）和 UWP 的内容窗口重复项都不计入；固定但未运行的应用没有窗口，也不会被算进去。

`暂停监听`、`开机自启` 是勾选项：点一下菜单会在原位置重新展开并刷新勾选，可以连续切几项，最后按 `ESC` 或点菜单外面收起。其余项（修复、打开日志/目录、卸载、退出）执行后菜单关闭。

## 卸载

托盘菜单 → `卸载(&U)`，二次确认后执行：

1. 移除开机自启项（`HKCU\...\Run\TaskbarFix`）
2. 删除日志 `TaskbarFix.log` 与 `TaskbarFix.log.1`
3. 退出进程，并由隐藏的 `cmd` 在约 2 秒后删除 `taskbarfix.exe` 与同目录 `taskbarfix.ico`

绿色单文件工具没有安装器，所以卸载就是自清理 + 自删除。若自动删除失败，会弹框给出提示，此时手动删掉 `taskbarfix.exe`、`taskbarfix.ico` 即可。

**删除范围只有上面三类**，实现上做了限制：

- 日志只删文件名恰好是 `TaskbarFix.log` / `TaskbarFix.log.1` 的；用 `-log` 指到别处的自定义文件不会被删
- 只删自己这个 exe 与同目录的 `taskbarfix.ico`（后者还需确认是普通文件），不动目录、不动同目录其它文件
- 只删注册表 `Run` 下名为 `TaskbarFix` 的一个值，不碰其它键

## 构建

```powershell
.\build.ps1          # 产物：dist\taskbarfix.exe + dist\taskbarfix.ico
.\build.ps1 -Icon    # 图标有变更时，先重生成 cmd\taskbarfix\rsrc.syso 再编译
```

等价的手工命令：

```powershell
rsrc.exe -ico assets\taskbarfix.ico -o cmd\taskbarfix\rsrc.syso -arch amd64
go build -trimpath -ldflags "-s -w -H=windowsgui" -o dist\taskbarfix.exe .\cmd\taskbarfix
Copy-Item assets\taskbarfix.ico dist\
```

`rsrc.exe` 来自 `go install github.com/akavel/rsrc@latest`；`rsrc.syso` 必须位于 main 包目录才会被链接进 exe 图标。

## 命令行参数

| 参数 | 默认 | 说明 |
|---|---|---|
| `-switchsettle` | 0 | 桌面切换沉淀时间（ms）。调大更稳，但重建更容易被看见 |
| `-switchdelay` | 0 | 桌面稳定后的额外等待（ms） |
| `-switchcooldown` | 0 | 两次切换处理的最小间隔（ms） |
| `-verifydelay` | 180 | 切换处理后再复核一遍的延迟（ms），修补偶发白块；0 关闭 |
| `-interval` | 40 | 主循环轮询间隔（ms） |
| `-method` | retab | `retab`（删按钮重建，有效）/ `resend`（重发图标，实测无效但无副作用） |
| `-noswitch` | 关 | 不处理桌面切换（排障用） |
| `-newwindow` | 关 | 启用新窗口监听（默认关闭：Windows 自身正常，介入只会造成抖动） |
| `-quiet` / `-maxwait` | 220 / 600 | 仅 `-newwindow` 生效：新窗口静默合并的等待时间 |
| `-once` | 关 | 执行一次全量处理后退出（手动修复用） |
| `-notray` | 关 | 不显示托盘图标，纯后台运行 |
| `-log` | `%LOCALAPPDATA%\TaskbarFix.log` | 日志文件路径 |
| `-memstat` | 关 | 每 30 秒输出一次 Go 内存统计（HeapAlloc/HeapSys/NumGC），排障用 |

## 开机自启

托盘右键点 `✓ 开机自启` / `✕ 开机自启` 即可切换，写的是当前用户登录项，无需管理员权限：

```
HKCU\Software\Microsoft\Windows\CurrentVersion\Run
    TaskbarFix = "D:\...\taskbarfix.exe"
```

程序被移动后首次运行会自动把登记路径改成新位置。**不要**用 NSSM 之类的服务方式（服务跑在 Session 0，看不到用户任务栏），也不建议与计划任务方式同时启用。

## 目录结构

```
cmd/taskbarfix/      入口：参数、WinEvent 钩子、单实例、主循环
internal/win32/      Win32 / COM 原生绑定
internal/taskbar/    窗口枚举、虚拟桌面判定、重建按钮、重发图标
internal/tray/       托盘图标、菜单、气泡、退出、卸载入口
internal/uninstall/  卸载清理（去自启、删日志、自删除程序文件）
internal/autostart/  开机自启开关
internal/logx/       时间戳日志（控制台 + 文件双写，10 MB 轮转）
assets/              图标资源；docs/ 详细开发文档
```

## 已知限制

1. 治标不治本：缺陷在 Windows 任务栏（XAML）内部，微软修复后即可退役
2. 托盘图标默认进入 `^` 折叠区，需在「设置 → 个性化 → 任务栏 → 其他系统托盘图标」里打开
3. exe 未签名，通知气泡标题显示为 `taskbarfix.exe`
4. 移动 exe 时必须同时带走 `taskbarfix.ico`
5. 日志按 10 MB 自动轮转，只保留一份 `.1` 备份，长期运行占用上限约 20 MB

## 更多

原理细节、已排除的无效方案、调参过程与踩坑记录见 [docs/开发文档.md](docs/开发文档.md)。

## 许可证

[MIT](LICENSE)
