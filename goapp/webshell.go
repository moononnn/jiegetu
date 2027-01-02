package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"goapp/internal/settings"
)

// 产品壳：前端沿用原 Electron 版的 HTML/CSS/JS，由 MyGo 的 WebView2 承载；
// Go 只替掉原来的主进程。开发期的原生预览窗仍在 -native 分支里，方便对照。

//go:embed webpreload.js
var webPreloadScript string

//go:embed webselection.js
var webSelectionPreloadScript string

//go:embed webeditor.js
var webEditorPreloadScript string

//go:embed webscrollbar.js
var webScrollBarPreloadScript string

// webShell 持有产品壳的窗口、托盘、热键与设置。窗口与托盘只在主线程碰；
// 后台算出来的东西一律 postToMain 排队再应用。
type webShell struct {
	root    string // 前端根目录：含 renderer/ 与 core/ 的仓库根
	profile *previewProfile

	winMu sync.Mutex // 保护 win 快照与设置窗回收状态
	win   *mygo.Window
	tray  *trayController
	// trayNative 是真实托盘图标，快捷菜单按它锚定弹出位置。
	trayNative *mygo.Tray
	// trayTip 写托盘悬停提示；nil 表示没托盘（未启用或创建失败）。
	trayTip func(string)
	// trayMenu 是当前那扇快捷菜单；nil 表示没有。
	trayMenu *trayMenuHost
	// trayMenuClosedAt 记上次菜单收起的时间：右键托盘图标时系统可能先把菜单
	// 当「点外面」关掉再送来这次右键，刚关掉的几百毫秒内不再重开。
	trayMenuClosedAt time.Time
	// trayClicks 记托盘点击的短暂意图，防止同一次点击混发左右键/通知点击。
	trayClicks trayClickGuard
	hk               *hotkeyController
	// clipHk 是剪贴板历史键的独立控制器；nil 表示没注册。
	clipHk *hotkeyController
	// welcome 是首启引导窗；nil 表示没有。
	welcome *mygo.Window
	// exitPrompt 是选区页正在等的一次退出确认；nil 表示没有。
	exitPrompt *exitPrompt
	// clipTarget 是呼出剪贴板窗前的前台窗口，定向粘贴用。
	clipTargetMu sync.Mutex
	clipTarget   clipPasteTarget
	wall         wallCompanion
	// stash 是「一摞」截图的小浮条与暂存；nil 表示没装。
	stash *stashService

	status   string
	lastErr  bool
	// clipboardMove 是搬剪贴板历史的进度；nil 表示没在搬。受 mu 保护。
	clipboardMove *clipboardMoveProgress
	theme    themeState
	// themeSource 是主题档位（system/light/dark）的跨协程快照，供系统主题监听读；
	// 配置只在主线程读写。themeWake 在切回跟随系统时叫醒监听立即同步。
	themeSource atomic.Value
	themeWake   chan struct{}
	closing     bool
	quitting bool
	// quitSource 记这次退出是谁发起的（托盘、--quit、设置窗开不了等）；beforeQuit 统一写诊断。
	quitSource string
	// allowAutoLaunch 只在装好的发行版里为真：开发期不写 HKCU 的 Run 项。
	allowAutoLaunch bool
	lastFile        string
	// 设置窗用户关闭后的延时回收：代次变化（重开或旧窗销毁）会让旧定时器失效。
	settingsReclaimTimer   settingsReclaimTimer
	settingsReclaimSeq     uint64
	settingsReclaimRetries int // 本轮关闭已安排的临时忙/超时复核次数

	// 改键租约：录入期间暂停本应用原热键，取消、失焦或关窗必须恢复。
	lease *hotkeyLease
	// sel 是正在进行的截图会话；nil 表示没有。
	sel          *webSelectionSession
	layers       captureLayers
	nestedEscape nestedEscapeState
	// editor 是正在进行的编辑文档；nil 表示没有。
	editor *editorDoc
	// scroll 是进行中的长截图会话；scrollPreview 是已收下但选区页还需查看的长图。
	scroll        *webScrollSession
	scrollPreview *webScrollSession
	// gif 是进行中的 GIF 录制会话。
	gif *webGIFSession
	// video 是进行中的有声视频录制会话。
	video     *videoSession
	videoFeed atomic.Pointer[videoFeed]
	// videoEditor 是进行中的剪辑，videoExport 是一次本地导出。
	videoEditor *videoEditorSession
	videoExport *videoExportJob
	// stopThemeWatch 解除系统主题变化的轮询。
	stopThemeWatch func()
	// stopDisplayWatch 解除显示器变化监听（变化时作废普通热键的屏矩形快照）。
	stopDisplayWatch func()
	// 检查更新：小账本在配置目录 update.json，自动检查由 stopUpdateWatch 收掉。
	updateMu        sync.Mutex
	updateLoaded    bool
	updateRecord    updateRecord
	updateChecking  bool
	updateLastErr   string
	stopUpdateWatch func()
	// capturePagePath 非空时，启动几秒后把设置页截成 PNG 再退出，供无头核对。
	capturePagePath string
	// helperPath 是显式指定的 WGC 取帧组件（开发期用）。
	helperPath string
	// clipboardHelperOverride 是显式指定的剪贴板组件（开发期用）。
	clipboardHelperOverride string
	// recordHelperOverride 是显式指定的 GIF 录制组件（开发期用）。
	recordHelperOverride string
	// helperOverride 返回显式指定的取帧组件路径。
	helperOverride func() string

	// 跨图批注工作台：一组一窗，token 认窗。
	// quietUI 为真时所有测试窗只建不显，跑自检不在别人屏幕上弹窗。
	quietUI       bool
	workspaceLock sync.Mutex
	workspaces    map[string]*workspaceRecord

	mu sync.Mutex
}

type themeState struct {
	Source string `json:"source"`
	Dark   bool   `json:"dark"`
}

// detectRepositoryRoot 找含 renderer/index.html 的仓库根。
func detectRepositoryRoot(start string) (string, error) {
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	for i := 0; i < 8; i++ {
		if _, err := os.Stat(filepath.Join(dir, "renderer", "index.html")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", errors.New("找不到前端目录（renderer/index.html）")
}

// isolateProfile 为真时所有读写都落在预览目录（自检、试验）。
var isolateProfile bool

// quitRequest 表示这次启动只为请已在运行的实例正常退出（--quit）。
var quitRequest bool

// hasQuitFlag 认第二实例转发过来的命令行里的退出请求。
func hasQuitFlag(args []string) bool {
	for _, arg := range args {
		if arg == "-quit" || arg == "--quit" {
			return true
		}
	}
	return false
}

// newWebShell 建立产品壳；不建窗口，先把设置读进来。
func newWebShell(root string) (*webShell, error) {
	settingsPath := productSettingsPath
	if isolateProfile {
		settingsPath = previewSettingsPath
	}
	file, err := settingsPath()
	if err != nil {
		return nil, err
	}
	shell := &webShell{root: root, profile: loadPreviewProfile(file)}
	if shell.profile.loadErr != nil {
		shell.status = "设置读取失败：" + shell.profile.loadErr.Error()
		shell.lastErr = true
	}
	shell.theme = currentTheme(shell.profile.state.Theme)
	shell.setThemeSource(shell.profile.state.Theme)
	return shell, nil
}

// quitApp 退出整个壳。MyGo 的 Quit 偶尔会被窗口或页面拖住，
// 这里留一个硬兜底：点下退出之后进程必须在几百毫秒内走掉。
func (s *webShell) quitApp() {
	source := s.quitSourceName()
	go func() {
		time.Sleep(400 * time.Millisecond)
		diag.Record("app-exit-fallback", map[string]any{"source": source})
		os.Exit(0)
	}()
	mygo.App.Quit()
}

// markQuitSource 记下这次退出是谁发起的；只认第一个，后面的不覆盖。
func (s *webShell) markQuitSource(source string) {
	s.mu.Lock()
	if s.quitSource == "" {
		s.quitSource = source
	}
	s.mu.Unlock()
}

// quitSourceName 返回退出源；没标记过就归到通用的 app-quit。
func (s *webShell) quitSourceName() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.quitSource != "" {
		return s.quitSource
	}
	return "app-quit"
}

// runWebShell 是产品壳入口：绑定桥服务、起窗口和托盘，然后跑事件循环。
func runWebShell(root string, allowAutoLaunch bool, capturePagePath string, selfCheck bool, editorCheck bool, clipCheck string, clipRecCheck bool, scrollCheck bool, gifCheck bool, wsCheck bool, videoCheck bool, helper string, clipHelper string, recordHelper string) error {
	// 只留一个实例：再双击一次只是把已有的设置窗抬出来，不会多一个托盘。
	if !mygo.App.RequestSingleInstanceLock() {
		return nil
	}
	if quitRequest {
		// 没有实例在跑时 --quit 什么都不做，直接退出，不要起窗口和托盘。
		return nil
	}
	// 崩溃留痕与启动记录：之后任何一次莫名消失，至少有据可查。
	if crashPath, err := installCrashTrace(); err != nil {
		diag.Record("crash-trace-failed", map[string]any{"error": err.Error()})
	} else {
		diag.Record("crash-trace-installed", map[string]any{"file": filepath.Base(crashPath)})
	}
	{
		exe, _ := os.Executable()
		diag.Record("app-start", map[string]any{"pid": os.Getpid(), "version": appVersion, "exe": exe, "isolated": isolateProfile})
	}
	if !isolateProfile {
		closeGate, err := acquireSetupGate(setupGateName)
		if err != nil {
			return err
		}
		defer closeGate()
	}
	shell, err := newWebShell(root)
	if err != nil {
		return err
	}
	// 启动时就把保存的浅色/深色/跟随系统交给 MyGo，页面首帧即按对应外观绘制。
	applyNativeTheme(shell.profile.state.Theme)
	mygo.App.OnSecondInstance(func(args []string, workingDir string) {
		if hasQuitFlag(args) {
			shell.markQuitSource("cli")
			diag.Record("quit-request", map[string]any{"source": "cli"})
			shell.quitApp()
			return
		}
		shell.showFromSecondInstance()
	})
	shell.allowAutoLaunch = trialBuild != "isolated" && (allowAutoLaunch || packagedExe())
	shell.capturePagePath = capturePagePath
	shell.helperPath = helper
	shell.helperOverride = func() string { return shell.helperPath }
	shell.clipboardHelperOverride = clipHelper
	shell.recordHelperOverride = recordHelper
	shell.stash = newStashService(shell)
	if err := mygo.Protocol.Handle("mygo", shell.videoFrontend(mygo.FileServer(os.DirFS(root)))); err != nil {
		return err
	}
	mygo.BindAs("shot", &shotService{shell: shell})
	mygo.BindAs("selection", &selectionBridge{service: &selectionService{shell: shell}})
	mygo.BindAs("nestedEscape", &nestedEscapeService{shell: shell})
	mygo.BindAs("editor", &editorService{shell: shell})
	mygo.BindAs("scrollbar", &scrollBarService{shell: shell})
	mygo.BindAs("gifrec", &gifBridge{service: &gifService{shell: shell}})
	mygo.BindAs("clipboard", newClipboardService(shell))
	mygo.BindAs("stash", shell.stash)
	mygo.BindAs("ws", &workspaceService{shell: shell})
	mygo.BindAs("trayMenu", &trayMenuService{shell: shell})
	mygo.BindAs("welcome", &welcomeService{shell: shell})
	mygo.BindAs("video", &videoBridge{&videoService{shell: shell}})
	mygo.BindAs("videoEditor", &videoEditorService{shell: shell})
	mygo.BindAs("videoExport", &videoExportService{shell: shell})
	mygo.App.WhenReady(func() {
		// 只看页面、不需要人看的自检一律静默开窗。
		if wsCheck || videoCheck {
			shell.quietUI = true
		}
		mygo.App.OnBeforeQuit(shell.beforeQuit)
		// 托盘程序关掉最后一扇窗（选区窗、编辑窗）后要继续待命，不能当成退出；
		// 启动不弹设置窗时，选区窗一关就是「最后一个窗口」，没这个监听会直接退出。
		mygo.App.OnWindowAllClosed(func() {})
		if exe, err := os.Executable(); err == nil {
			if err := shell.reconcileInstalledLaunch(exe); err != nil {
				shell.setStatus(err.Error(), true)
			}
		}
		// 先建托盘：正常启动不弹设置窗，只在托盘待命并冒一条「截个图已启动」。
		if ctl, err := setupWebTray(shell); err != nil {
			shell.setStatus("托盘创建失败："+err.Error(), true)
		} else {
			shell.tray = ctl
			mygo.App.OnQuit(func() { ctl.Destroy() })
		}
		shell.registerStartupHotkeys()
		// 装了以后第一次（或覆盖升级后）先问一遍引导，引导关掉后再进托盘。
		welcomeShown := shell.maybeOpenWelcome() && shell.welcome != nil
		// 自检、预览、capture-page 仍要一扇设置窗；托盘没建成就没入口，也退回设置窗。
		if !welcomeShown && (isolateProfile || shell.tray == nil) {
			if err := shell.openSettingsWindow(""); err != nil {
				log.Print(err)
				shell.markQuitSource("settings-open-failed")
				mygo.App.Quit()
				return
			}
		} else if !welcomeShown {
			shell.noticeStarted()
		}
		if err := shell.restartWall(); err != nil {
			diag.Record("wall-start-failed", nil)
		}
		shell.stopThemeWatch = shell.watchSystemTheme()
		// 显示器增删/分辨率变化：作废普通热键的屏矩形快照，下次 F1 重新同步枚举。
		// 只作废不在这里枚举：变化通知到达时拓扑可能还在过渡。
		shell.stopDisplayWatch = mygo.Screen.OnDisplaysChanged(func() { plainCaptureDisplayRects.invalidate() })
		// 自检和独立验收版不自动联网查更新；正经安装／便携版启动后每天看一次。
		if !isolateProfile && trialBuild != "isolated" {
			shell.stopUpdateWatch = shell.watchUpdates()
		}
		if shell.capturePagePath != "" {
			shell.capturePageAndQuit()
		}
		if selfCheck {
			shell.captureSelfCheck()
		}
		if editorCheck {
			shell.editorSelfCheck()
		}
		if clipCheck != "" {
			shell.clipboardSelfCheck(clipCheck)
		}
		if clipRecCheck {
			shell.clipRecSelfCheck()
		}
		if scrollCheck {
			shell.scrollSelfCheck()
		}
		if gifCheck {
			shell.gifSelfCheck()
		}
		if wsCheck {
			_ = runWorkspaceSelfCheck(shell)
		}
		if videoCheck {
			shell.quietUI = true
			_ = runVideoSelfCheck(shell)
		}
		// 设置里开着记录就跟程序一起起来，关程序时一起收。
		if shell.profile.state.Clipboard.Enabled {
			go shell.clipboard().startRecorder()
		}
		mygo.App.OnQuit(func() { shell.clipboard().stopRecorder() })
		// 卡死兜底：选区页连续一阵不应答就强制退出，别把全屏选区窗留在屏幕上。
		startFreezeWatchdog(shell)
	})
	runErr := mygo.App.Run()
	if runErr != nil {
		diag.Record("app-run-error", map[string]any{"error": runErr.Error()})
	}
	return runErr
}

const (
	settingsReclaimDelay      = 12 * time.Second
	settingsReclaimMaxRetries = 2
)

// settingsReclaimTimer 是延时定时器的最小接口；测试替换注入点，不真的等 12 秒。
type settingsReclaimTimer interface {
	Stop() bool
}

var (
	settingsReclaimAfterFunc = func(d time.Duration, fn func()) settingsReclaimTimer {
		return time.AfterFunc(d, fn)
	}
	settingsReclaimRunOnMain = mygo.RunOnMain
)

// settingsWindow 返回当前设置窗快照；窗口可能正被回收或重建，调用方要允许拿到 nil。
func (s *webShell) settingsWindow() *mygo.Window {
	s.winMu.Lock()
	defer s.winMu.Unlock()
	return s.win
}

func (s *webShell) setSettingsWindow(win *mygo.Window) {
	s.winMu.Lock()
	s.win = win
	s.winMu.Unlock()
}

// clearSettingsWindow 只在当前设置窗还是 win 时清空，避免旧窗的关闭回调清掉新窗；
// 同时作废它的回收定时器。
func (s *webShell) clearSettingsWindow(win *mygo.Window) bool {
	s.winMu.Lock()
	defer s.winMu.Unlock()
	if s.win != win {
		return false
	}
	s.win = nil
	s.settingsReclaimSeq++
	s.settingsReclaimRetries = 0
	if s.settingsReclaimTimer != nil {
		s.settingsReclaimTimer.Stop()
		s.settingsReclaimTimer = nil
	}
	return true
}

// cancelSettingsReclaim 在重新打开/显示设置窗时取消上次关窗后的延迟回收。
func (s *webShell) cancelSettingsReclaim() {
	s.winMu.Lock()
	s.settingsReclaimSeq++
	s.settingsReclaimRetries = 0
	if s.settingsReclaimTimer != nil {
		s.settingsReclaimTimer.Stop()
		s.settingsReclaimTimer = nil
	}
	s.winMu.Unlock()
}

// armSettingsReclaim 在主动关闭或截图成功后为隐藏的设置窗安排复核；截图中的临时隐藏不触发。
func (s *webShell) armSettingsReclaim(win *mygo.Window) {
	if win == nil {
		return
	}
	s.winMu.Lock()
	if s.win != win {
		s.winMu.Unlock()
		return
	}
	s.settingsReclaimSeq++
	seq := s.settingsReclaimSeq
	s.settingsReclaimRetries = 0
	if s.settingsReclaimTimer != nil {
		s.settingsReclaimTimer.Stop()
		s.settingsReclaimTimer = nil
	}
	if s.tray == nil {
		s.winMu.Unlock()
		return
	}
	s.settingsReclaimTimer = settingsReclaimAfterFunc(settingsReclaimDelay, func() {
		settingsReclaimRunOnMain(func() { s.settingsReclaimDue(win, seq) })
	})
	s.winMu.Unlock()
}

func (s *webShell) settingsReclaimDue(win *mygo.Window, seq uint64) {
	s.winMu.Lock()
	if s.win != win || s.settingsReclaimSeq != seq || s.tray == nil {
		s.winMu.Unlock()
		diag.Record("settings-reclaim-blocked", map[string]any{"reason": settingsReclaimReasonStale})
		return
	}
	s.settingsReclaimTimer = nil
	s.settingsReclaimSeq++
	token := s.settingsReclaimSeq
	s.winMu.Unlock()
	s.reclaimSettingsWindow(win, token)
}

// settingsReclaimProbe 是一次关窗后回收复核所需的检查；各函数都在主线程读取。
type settingsReclaimProbe struct {
	current   func() bool
	destroyed func() bool
	visible   func() bool
	busy      func() bool
	confirm   func() (bool, error)
	// release 在销毁前取一次窗口状态，附在 settings-idle-release 上；nil 时只记事件名。
	release func() map[string]any
}

const (
	settingsReclaimReasonBusy        = "busy"
	settingsReclaimReasonStale       = "stale"
	settingsReclaimReasonDestroyed   = "destroyed"
	settingsReclaimReasonPageRefused = "page-refused"
	settingsReclaimReasonPageTimeout = "page-timeout"
	settingsReclaimReasonNoResponse  = "page-no-response"
)

// settingsReclaimBlockedReason 返回枚举的未回收原因；空串表示可以回收。
// 只返回固定原因，不携带页面内容、路径、窗口标题或错误正文。
func settingsReclaimBlockedReason(probe settingsReclaimProbe) string {
	ready := func() string {
		if !probe.current() {
			return settingsReclaimReasonStale
		}
		if probe.destroyed() {
			return settingsReclaimReasonDestroyed
		}
		if probe.visible() {
			return settingsReclaimReasonStale
		}
		if probe.busy() {
			return settingsReclaimReasonBusy
		}
		return ""
	}
	if reason := ready(); reason != "" {
		return reason
	}
	if probe.confirm == nil {
		return settingsReclaimReasonNoResponse
	}
	ok, err := probe.confirm()
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return settingsReclaimReasonPageTimeout
		}
		return settingsReclaimReasonNoResponse
	}
	if !ok {
		return settingsReclaimReasonPageRefused
	}
	// win.Page().Eval 在主线程会用 await 抽事件，期间可能重开设置窗、开始截图或改键；
	// Eval 返回后必须把同窗、同次关闭、隐藏、未销毁和空闲条件全部重新复核。
	return ready()
}

func settingsReclaimAllowed(probe settingsReclaimProbe) bool {
	return settingsReclaimBlockedReason(probe) == ""
}

func settingsReclaimRetryable(reason string) bool {
	return reason == settingsReclaimReasonBusy || reason == settingsReclaimReasonPageTimeout || reason == settingsReclaimReasonNoResponse
}

// scheduleSettingsReclaimRetry 只在同一窗同一轮仍隐藏且临时忙/超时时再延迟复核，
// 最多 settingsReclaimMaxRetries 次；代次在锁下核对，旧轮不会覆盖重开或新关窗的定时器。
func (s *webShell) scheduleSettingsReclaimRetry(win *mygo.Window, seq uint64, reason string, hidden func() bool) bool {
	if win == nil || !settingsReclaimRetryable(reason) || hidden == nil || !hidden() {
		return false
	}
	s.winMu.Lock()
	defer s.winMu.Unlock()
	if s.settingsReclaimTimer != nil || s.win != win || s.settingsReclaimSeq != seq || s.tray == nil || s.quitting {
		return false
	}
	if s.settingsReclaimRetries >= settingsReclaimMaxRetries {
		return false
	}
	s.settingsReclaimRetries++
	s.settingsReclaimSeq++
	next := s.settingsReclaimSeq
	s.settingsReclaimTimer = settingsReclaimAfterFunc(settingsReclaimDelay, func() {
		settingsReclaimRunOnMain(func() { s.settingsReclaimDue(win, next) })
	})
	return true
}

const settingsReclaimScript = "typeof window.shotSettingsReclaimable === 'function' && window.shotSettingsReclaimable() === true"

// settingsReclaimBlocked 保守判断设置窗是否仍被截图、改键、弹窗或忙任务需要的上下文占用。
func (s *webShell) settingsReclaimBlocked() bool {
	if s.quitting || s.closing {
		return true
	}
	s.layers.mu.Lock()
	layersBusy := len(s.layers.parents) > 0 || s.layers.preparing || s.layers.recovering
	s.layers.mu.Unlock()
	if layersBusy || s.sel != nil {
		return true
	}
	if s.lease != nil || s.editor != nil {
		return true
	}
	if s.scroll != nil || s.scrollPreview != nil || s.gif != nil {
		return true
	}
	if s.video != nil || s.videoEditor != nil || s.videoExport != nil {
		return true
	}
	if s.welcome != nil || s.trayMenu != nil {
		return true
	}
	s.mu.Lock()
	exitPrompt := s.exitPrompt != nil
	s.mu.Unlock()
	if exitPrompt {
		return true
	}
	s.workspaceLock.Lock()
	workspaces := len(s.workspaces) > 0
	s.workspaceLock.Unlock()
	if workspaces {
		return true
	}
	// 剪贴板历史是独立窗口，不能让它的隐藏状态永久阻止设置页回收。
	return false
}

func (s *webShell) reclaimSettingsWindow(win *mygo.Window, seq uint64) bool {
	if win == nil {
		return false
	}
	probe := settingsReclaimProbe{
		current: func() bool {
			if s.quitting {
				return false
			}
			s.winMu.Lock()
			defer s.winMu.Unlock()
			return s.win == win && s.settingsReclaimSeq == seq && s.tray != nil
		},
		destroyed: win.IsDestroyed,
		visible:   win.IsVisible,
		busy:      s.settingsReclaimBlocked,
		confirm: func() (bool, error) {
			if win.IsDestroyed() {
				return false, errors.New("设置窗已销毁")
			}
			page := win.Page()
			if page == nil {
				return false, errors.New("设置窗页面不可用")
			}
			// 隐藏页面无响应就保留，不能为省内存无限等待页面答复。
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			value, err := page.EvalContext(ctx, settingsReclaimScript)
			if err != nil {
				return false, err
			}
			reclaimable, ok := value.(bool)
			return ok && reclaimable, nil
		},
		release: func() map[string]any {
			return map[string]any{
				"visible":   win.IsVisible(),
				"minimized": win.IsMinimized(),
			}
		},
	}
	return s.reclaimSettingsWindowWith(win, seq, probe, win.Destroy)
}

func (s *webShell) reclaimSettingsWindowWith(win *mygo.Window, seq uint64, probe settingsReclaimProbe, destroy func()) bool {
	if win == nil {
		return false
	}
	reason := settingsReclaimBlockedReason(probe)
	if reason != "" {
		diag.Record("settings-reclaim-blocked", map[string]any{"reason": reason})
		s.scheduleSettingsReclaimRetry(win, seq, reason, func() bool {
			return probe.current() && !probe.destroyed() && !probe.visible()
		})
		return false
	}
	// 确认回收前在锁下原子核对同一窗、同代次与托盘仍在，避免销毁刚被重开的窗口。
	s.winMu.Lock()
	if s.win != win || s.settingsReclaimSeq != seq || s.tray == nil || s.quitting {
		s.winMu.Unlock()
		diag.Record("settings-reclaim-blocked", map[string]any{"reason": settingsReclaimReasonStale})
		return false
	}
	s.settingsReclaimSeq++
	s.settingsReclaimRetries = 0
	s.winMu.Unlock()
	var fields map[string]any
	if probe.release != nil {
		fields = probe.release()
	}
	if destroy != nil {
		destroy()
	}
	diag.Record("settings-idle-release", fields)
	return true
}

// restoreSettingsWindow 只恢复当前仍存在的同一扇设置窗；已回收或被替换时不动。
func (s *webShell) restoreSettingsWindow(win *mygo.Window) {
	if win == nil || win.IsDestroyed() || s.settingsWindow() != win {
		return
	}
	diag.Record("settings-restore", map[string]any{
		"visible":   win.IsVisible(),
		"minimized": win.IsMinimized(),
	})
	win.Show()
}

// openSettingsWindow 只在主线程调用：一扇常驻的设置窗，关掉只是隐藏。
func (s *webShell) openSettingsWindow(section string) error {
	win := s.settingsWindow()
	if win != nil && win.IsDestroyed() {
		s.clearSettingsWindow(win)
		win = nil
	}
	s.cancelSettingsReclaim()
	if win != nil {
		visibleBefore, minimizedBefore := win.IsVisible(), win.IsMinimized()
		if win.IsMinimized() {
			win.Restore()
		}
		win.Show()
		win.Focus()
		if section != "" {
			s.emitFocusSection(section)
		}
		diag.Record("settings-open", map[string]any{
			"reused":          true,
			"visibleBefore":   visibleBefore,
			"minimizedBefore": minimizedBefore,
		})
		return nil
	}
	win = mygo.NewWindow(mygo.WindowOptions{
		Title:           "截个图",
		Width:           760,
		Height:          620,
		MinWidth:        580,
		MinHeight:       480,
		Frameless:       true,
		BackgroundColor: "light-dark(#fbf8f2, #17231f)",
		URL:             "/renderer/index.html",
		Page: mygo.PageOptions{
			PreloadScript: webPreloadScript,
			DevTools:      mygo.DevToolsEnabled,
		},
	})
	if win == nil {
		return errors.New("设置窗创建失败")
	}
	s.setSettingsWindow(win)
	win.OnClose(func(e *mygo.CloseEvent) {
		if s.quitting || s.settingsWindow() != win {
			return
		}
		diag.Record("settings-close", map[string]any{
			"visible":   win.IsVisible(),
			"minimized": win.IsMinimized(),
			"maximized": win.IsMaximized(),
		})
		if s.tray != nil {
			e.PreventDefault()
			win.Hide()
			diag.Record("settings-hide", map[string]any{
				"visible":   win.IsVisible(),
				"minimized": win.IsMinimized(),
			})
			s.armSettingsReclaim(win)
			return
		}
		s.quitting = true
	})
	win.OnClosed(func() { s.clearSettingsWindow(win) })
	win.OnBlur(func() { s.endHotkeyLease("blur") })
	win.OnMaximize(func() { s.emitWindowState() })
	win.OnUnmaximize(func() { s.emitWindowState() })
	// 自检跑在别人的桌面上时不开窗，页面照样加载。
	if !s.quietUI {
		win.Show()
	}
	if section != "" {
		s.emitFocusSection(section)
	}
	diag.Record("settings-open", map[string]any{"reused": false})
	return nil
}

// showFromSecondInstance 又双击了一次快捷图标：不弹设置窗，只提示已在运行；正在截图就不打扰。
func (s *webShell) showFromSecondInstance() {
	if s.sel != nil || s.closing {
		return
	}
	s.noticeAlreadyRunning()
}

// shellRunOnMain 把后台结果交回主线程；不依赖设置窗是否还在，测试里可替换。
var shellRunOnMain = mygo.RunOnMain

// postToMain 把后台计算的结果交回设置窗刷新；窗口已回收就丢弃，不报错。
func (s *webShell) postToMain(fn func()) {
	win := s.settingsWindow()
	if win == nil || win.IsDestroyed() {
		return
	}
	win.Update(func() {
		if win.IsDestroyed() || s.settingsWindow() != win {
			return
		}
		fn()
	})
}

// setStatus 记一条状态并推给设置页；error 只影响文案颜色。
func (s *webShell) setStatus(message string, isErr bool) {
	s.mu.Lock()
	s.status, s.lastErr = message, isErr
	s.mu.Unlock()
	s.emitStatus()
}

func (s *webShell) currentStatus() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status, s.lastErr
}

// saveSettings 写盘并更新内存；写失败保留原状态并把错误抛给调用方。
func (s *webShell) saveSettings(next settings.Settings) error {
	if err := writePreviewState(s.profile.file, next); err != nil {
		return err
	}
	s.profile.state = next
	return nil
}

// beforeQuit 收掉热键与托盘，避免退出路上留下注册残留。
func (s *webShell) beforeQuit(e *mygo.QuitEvent) {
	s.quitting = true
	source := s.quitSourceName()
	sessionEnding := e != nil && e.SessionEnding
	if sessionEnding {
		source = "session-end"
	}
	diag.Record("app-quit", map[string]any{"source": source, "sessionEnding": sessionEnding})
	if len(s.layers.parents) > 0 {
		s.closeSelection("app-quit")
		s.resumeCaptureParent()
	}
	// 先把提示换成「正在退出」再收托盘：与原版退出时的提示一致，
	// 不会在收尾阶段还报一个已经用不了的快捷键。
	s.setTrayToolTipText(webTrayQuitToolTip)
	s.stopWall()
	s.stopVideoFeed(s.video)
	s.stopVideoCursorTracker(s.video)
	s.closeScroll("quit")
	s.closeTrayMenu()
	s.closeWelcome()
	s.endHotkeyLease("quit")
	if s.hk != nil {
		s.hk.cleanup()
		s.hk = nil
	}
	if s.clipHk != nil {
		s.clipHk.cleanup()
		s.clipHk = nil
	}
	if s.tray != nil {
		s.tray.Destroy()
		s.tray = nil
	}
	if s.stopThemeWatch != nil {
		s.stopThemeWatch()
		s.stopThemeWatch = nil
	}
	if s.stopDisplayWatch != nil {
		s.stopDisplayWatch()
		s.stopDisplayWatch = nil
	}
	if s.stopUpdateWatch != nil {
		s.stopUpdateWatch()
		s.stopUpdateWatch = nil
	}
}

// hotkeyLease 是一条改键租约：token 只对开始它的那次录入有效。
type hotkeyLease struct {
	token         string
	target        string // "shot" 或 "clipboard"
	restore       string // 原键；空表示开始前就没注册
	wasRegistered bool
}

// endHotkeyLease 结束租约并把原热键注册回去；找不到就不做。
// 退出路上只丢租约，绝不重新注册；租约只恢复自己那颗键。
func (s *webShell) endHotkeyLease(reason string) *hotkeyLease {
	lease := s.lease
	if lease == nil {
		return nil
	}
	s.lease = nil
	if s.quitting || !lease.wasRegistered || lease.restore == "" {
		_ = reason
		return lease
	}
	if lease.target == "clipboard" {
		s.registerClipboardHotkey(lease.restore)
	} else if err := s.registerHotkey(lease.restore); err != nil {
		s.setStatus(fmt.Sprintf("原来的快捷键 %s 没能恢复，可能被别的程序占用了。", acceleratorLabel(lease.restore)), true)
	}
	_ = reason
	return lease
}

// registerHotkey 注册截图热键；失败时保留原来已注册的那颗键。
// 同一颗键重复注册直接 no-op：MyGo 不接受同键二次注册，Retry 也不能把它卸掉。
// 托盘悬停提示跟着「现在在用哪颗键」走，成功与失败都同步一次。
func (s *webShell) registerHotkey(accelerator string) error {
	if s.hk != nil && s.hk.acc == accelerator {
		s.refreshTrayToolTip()
		return nil
	}
	previous := s.hk
	err := registerGlobalShortcut(accelerator, mygo.GlobalShortcutOptions{Description: "截个图"}, func() {
		s.captureWithControlHidden(false)
	})
	if err != nil {
		// 没抢到就还是原来那颗键在用，提示跟着它，不指向没注册上的组合。
		s.refreshTrayToolTip()
		return err
	}
	if previous != nil {
		previous.cleanup()
	}
	s.hk = &hotkeyController{acc: accelerator}
	s.refreshTrayToolTip()
	return nil
}

// registerStartupHotkeys 启动时注册截图与剪贴板两颗全局键。
// 自检与试验（isolateProfile）不抢全局键，避免在别人屏幕上占住热键。
func (s *webShell) registerStartupHotkeys() {
	if isolateProfile {
		return
	}
	if err := s.registerHotkey(s.profile.state.Hotkey); err != nil {
		s.setStatus(fmt.Sprintf("%s 注册失败，可能被别的程序占用了（还开着的旧版截个图、Snipaste 这类都会占）。可换一个快捷键，也可直接点「截图」。", acceleratorLabel(s.profile.state.Hotkey)), true)
	}
	// 记录开关关着也要能呼出历史，所以这颗键跟 enabled 无关。
	s.registerClipboardHotkey(s.profile.state.Clipboard.Hotkey)
}

// registerClipboardHotkey 注册剪贴板历史键：与截图键互不复用。
// 同一颗键重复注册直接 no-op；抢不到就保留原注册并回报。
func (s *webShell) registerClipboardHotkey(accelerator string) bool {
	wanted, ok := settings.NormalizeClipboardHotkey(accelerator)
	if !ok {
		return false
	}
	if s.clipHk != nil && s.clipHk.acc == wanted {
		return true
	}
	if wanted == s.profile.state.Hotkey {
		s.setStatus(fmt.Sprintf("%s 已经留给截图；剪贴板热键没有占用它，可从托盘打开历史。", acceleratorLabel(wanted)), true)
		return false
	}
	if err := registerGlobalShortcut(wanted, mygo.GlobalShortcutOptions{Description: "截个图 · 剪贴板历史"}, func() {
		if s.quitting {
			return
		}
		s.openClipboardWindow()
	}); err != nil {
		s.setStatus(fmt.Sprintf("剪贴板热键 %s 被其他程序占用了；仍可从托盘打开历史。", acceleratorLabel(wanted)), true)
		return false
	}
	if previous := s.clipHk; previous != nil {
		previous.cleanup()
	}
	s.clipHk = &hotkeyController{acc: wanted}
	return true
}

// commitClipboardHotkey 换剪贴板键：先抢新键，再写设置，两步都成功才提交。
// 冲突或写盘失败时旧设置保留；旧键在直接路径下照常注册，在租约路径下交给租约恢复。
func (s *webShell) commitClipboardHotkey(next settings.Settings, lease *hotkeyLease) error {
	wanted := next.Clipboard.Hotkey
	if wanted == s.profile.state.Hotkey {
		return fmt.Errorf("%s 已经留给截图，换一个组合", acceleratorLabel(wanted))
	}
	previous := s.clipHk
	var fresh *hotkeyController
	if previous == nil || previous.acc != wanted {
		if err := registerGlobalShortcut(wanted, mygo.GlobalShortcutOptions{Description: "截个图 · 剪贴板历史"}, func() {
			if s.quitting {
				return
			}
			s.openClipboardWindow()
		}); err != nil {
			return fmt.Errorf("%s 被其他程序占用了，换一个试试", acceleratorLabel(wanted))
		}
		fresh = &hotkeyController{acc: wanted}
	}
	if err := s.saveSettings(next); err != nil {
		if fresh != nil {
			fresh.cleanup()
		}
		return fmt.Errorf("设置没有保存成功：%s；快捷键没有改，已保留原来的设置", err.Error())
	}
	if fresh != nil {
		if previous != nil {
			previous.cleanup()
		}
		s.clipHk = fresh
	}
	if lease != nil {
		s.lease = nil
	}
	return nil
}

// triggerCapture 由热键、托盘与设置页按钮触发。
func (s *webShell) triggerCapture() { s.triggerCaptureWithMode(false) }

// triggerCaptureWithMode 开始一帧截图；fullDesktop 目前与普通截图一致（都是全桌面）。
func (s *webShell) triggerCaptureWithMode(fullDesktop bool) {
	if s.closing {
		return
	}
	_ = fullDesktop
	s.startCaptureFlow()
}

// openClipboardWindow 打开剪贴板历史窗（实现见 clipboard_window.go）。
func (s *webShell) openClipboardWindow() {
	if err := s.openClipboardHistory(); err != nil {
		s.setStatus(err.Error(), true)
	}
}

func acceleratorLabel(accelerator string) string {
	return strings.ReplaceAll(accelerator, "+", " + ")
}
