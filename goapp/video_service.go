package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"

	_ "embed"
)

// 有声视频录制：原版 `video-recorder.html` 在页面里做裁剪、合成与 MediaRecorder 编码，
// 主进程只提供屏幕流授权、音源配置、浮条控制、光标位置与成品落盘。
//
// 屏幕流的来源：WebView2 的 getDisplayMedia 默认会弹系统的「选择共享内容」。
// 这里通过 Chromium 的自动选源开关把它变成静默选整屏（见 silentCaptureArgument），
// 跟原版 Electron 直接授全屏流的行为对齐。

//go:embed webvideo.js
var webVideoPreloadScript string

var (
	videoIndicatorEvent = mygo.NewEvent[map[string]any]("video:indicator")
	videoCursorEvent    = mygo.NewEvent[map[string]any]("video:cursor-push")
	videoStopEvent      = mygo.NewEvent[struct{}]("video:stop")
	videoPauseEvent     = mygo.NewEvent[struct{}]("video:pause")
	videoResumeEvent    = mygo.NewEvent[struct{}]("video:resume")
)

const (
	videoMaxDurationMs = 300000
	videoMaxBytes      = 512 << 20
)

// silentCaptureArgument 返回让 getDisplayMedia 直接选整屏的浏览器开关。
// Chromium 按源名做子串匹配；WebView2 的选择器是英文界面，源名可能是
// 「Entire screen」或 Edge 自己的「Entire Screen」，所以只给通配的「Entire」。
// 之前按系统语言给的「整个屏幕」匹配不上，选择器就会弹在控件里。
func silentCaptureArgument() string {
	return "--auto-select-desktop-capture-source=Entire"
}

// ensureSilentScreenCapture 在第一个 WebView2 环境创建之前写好启动参数。
// 环境变量由 WebView2 加载器读取，晚于建窗就没用了。
// 除了自动选源，还要关掉后台节流：录制页是隐藏窗，一旦被当成“不可见”就会掉帧。
func ensureSilentScreenCapture() {
	const key = "WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS"
	current := os.Getenv(key)
	if strings.Contains(current, "--auto-select-desktop-capture-source") {
		return
	}
	flags := []string{
		silentCaptureArgument(),
		"--disable-background-timer-throttling",
		"--disable-renderer-backgrounding",
		"--disable-backgrounding-occluded-windows",
		// 旧 Electron 版在 Windows 上给录制关了硬件视频编码（disable-accelerated-video-encode），
		// 开头一两秒的卡顿和帧率偏低就是这条压住的；新版 WebView2 壳子把它补回来，只关录制编码。
		"--disable-accelerated-video-encode",
	}
	_ = os.Setenv(key, strings.TrimSpace(current+" "+strings.Join(flags, " ")))
}

// interfaceLanguage 取系统界面语言：优先内核 API，失败再看注册表。
// Chromium 的自动选源按源名前缀匹配，屏幕名跟着界面语言走。
func interfaceLanguage() string {
	if lang := userUILanguage(); lang != "" {
		return lang
	}
	if value, err := readRegistryString(`Control Panel\Desktop`, "PreferredUILanguages"); err == nil && value != "" {
		return value
	}
	return "en-US"
}

type videoService struct {
	shell *webShell
}

type videoSession struct {
	token   string
	rect    frameRect // 物理像素矩形（绝对坐标）
	display frameRect
	screens []image.Rectangle
	feed    *videoFeed
	plan    videoPlan

	cancelOpening func() // 设备启动未完成时也能退出。

	mode    string // ready / starting / recording / paused / saving / unsaved / saved / failed
	message string

	// result 是这一轮录制交上来的原片。保存成功、或交给剪辑页之前一直留着：
	// 它就是唯一一份，丢了就得重新录。saving 表示另存框正等着用户，重复点击不再叠一层。
	result *videoRecordingResult
	saving bool

	recorderWin  *mygo.Window
	indicatorWin *mygo.Window
	overlayWin   videoOverlayWindow
	maskWin      *mygo.Window // 开录后压暗选区外的整屏遮罩
	// overlayBlocked 记住叠加层建不起来或排不出采集：不再重试，录制照常。
	overlayBlocked bool

	// 直采时浮条窗临时放大给 WebView2 的屏幕选择器用；barBounds 是放大前的浮条位置大小。
	pickerExpanded bool
	barBounds      mygo.Rectangle
	// shareBarWatched 表示已经开始收拾 WebView2 的「正在共享屏幕」提示窗。
	shareBarWatched bool

	startedAt   time.Time
	pausedTotal time.Duration

	// tracker 是这一轮的指针追踪进程；nil 表示没起或已停。
	tracker *cursorTracker

	mu     sync.Mutex
	closed bool
	// barProtected 记浮条已设过 WDA_EXCLUDEFROMCAPTURE（只单向补，不撤）。
	barProtected bool
	// barWatchOff 是浮条移位/缩放监听的解绑函数；交接给剪辑或收尾时摘掉。
	barWatchOff []func()
}

// videoRecordingResult 是一轮录制交上来的原片与格式，保存与剪辑都从这份字节走。
type videoRecordingResult struct {
	bytes     []byte
	extension string
	mimeType  string
	hasAudio  bool
	warning   string
}

type videoPlan struct {
	Mode       string `json:"mode"`
	WantSystem bool   `json:"wantSystem"`
	WantMic    bool   `json:"wantMicrophone"`
	Mix        bool   `json:"mix"`
}

// BeginVideo 由选区页调用：算好物理区域、亮出录制浮条。准备阶段选区窗留着当蒙版，
// 等用户在浮条上点「开始」才换录制遮罩、收起选区窗。
func (svc *selectionService) BeginVideo(rect frameRect, innerW, innerH float64) (map[string]any, error) {
	shell := svc.shell
	live := shell.sel
	frame := live.frameSnapshot()
	if frame == nil {
		return nil, errors.New("这一轮截图已经结束")
	}
	if shell.video != nil || shell.videoEditor != nil {
		return nil, errors.New("视频录制仍在进行")
	}
	// 录制不经过 commit，视口尺寸只能从这一次调用里拿。
	live.rememberViewport(innerW, innerH)
	innerW, innerH = live.viewport()
	if innerW <= 0 || innerH <= 0 {
		return nil, errors.New("视口尺寸还没报过来")
	}
	sel, err := selectionToPixels(rect, innerW, innerH, frame)
	if err != nil {
		return nil, err
	}
	// 单边与总像素上限照原版：4096 与 3840×2160。
	if sel.Dx() > 4096 || sel.Dy() > 4096 || sel.Dx()*sel.Dy() > 3840*2160 {
		return nil, errors.New("这个选区太大，视频放不下")
	}
	screens, err := physicalDisplayRects()
	if err != nil {
		return nil, fmt.Errorf("读不到显示器配置：%w", err)
	}
	roi, display, err := videoRegion(frame, sel, screens)
	if err != nil {
		return nil, err
	}
	session := &videoSession{
		token:   newLeaseToken(),
		rect:    rectToFrameRect(roi),
		display: rectToFrameRect(display),
		screens: screens,
		plan:    videoPlan{Mode: "none"},
		mode:    "ready",
	}
	shell.video = session
	diag.Record("video-begin", map[string]any{"w": session.rect.Width, "h": session.rect.Height})
	if err := shell.openVideoWindows(session); err != nil {
		shell.video = nil
		diag.Record("video-begin-failed", map[string]any{"message": err.Error()})
		return nil, err
	}
	// 准备阶段选区窗就是蒙版（框外暗、框内亮），工具条由页面自己收起，
	// 等真点「开始」才换成录制遮罩、把选区窗藏起来。
	shell.pushVideoIndicator(session, "准备好了，点击开始录制", "")
	diag.Record("video-begin-ready", nil)
	return map[string]any{"started": true, "token": session.token}, nil
}

// CancelVideo 取消「准备录制」阶段的视频录制（等同浮条上的「取消」）：
// 收掉这一轮录制，把选区窗和工具条放回来。只在还停在准备阶段时接受。
func (svc *selectionService) CancelVideo() bool {
	sh := svc.shell
	if sh == nil || sh.video == nil {
		return false
	}
	session := sh.video
	session.mu.Lock()
	ready := session.mode == "ready" && !session.closed
	session.mu.Unlock()
	if !ready {
		return false
	}
	sh.finishVideo("canceled", "")
	return true
}

// —— 窗口 ——

func (s *webShell) openVideoWindows(session *videoSession) error {
	indicator, err := s.openVideoIndicator(session)
	if err != nil {
		return err
	}
	session.indicatorWin = indicator
	// 录制页是一块 16×16 的小窗：它需要一次真实点击才能拿到屏幕流，
	// 所以放在选区所在屏幕的右下角，点一下就收起，看不见也不挡事。
	gx, gy, scale := videoGestureSpot(session.rect)
	recorder := mygo.NewWindow(mygo.WindowOptions{
		Title:           "截个图 · 视频录制",
		Width:           16,
		Height:          16,
		X:               gx / int(scale+0.5),
		Y:               gy / int(scale+0.5),
		UseContentSize:  true,
		Frameless:       true,
		BackgroundColor: "#000000",
		URL:             "/renderer/video-recorder.html",
		Page: mygo.PageOptions{
			PreloadScript: webVideoPreloadScript,
			DevTools:      mygo.DevToolsEnabled,
		},
	})
	if recorder == nil {
		indicator.Destroy()
		return errors.New("录制页创建失败")
	}
	session.recorderWin = recorder
	if page := recorder.Page(); page != nil {
		page.OnRenderProcessGone(func(string) {
			if s.video == session && session.recorderWin == recorder {
				(&videoService{shell: s}).markFailed(session, "录制页意外退出")
			}
		})
		page.SetPermissionHandler(func(req mygo.PermissionRequest) bool {
			session.mu.Lock()
			defer session.mu.Unlock()
			return recorderPermission(req, session.plan.WantMic, !session.closed && session.mode == "starting")
		})
	}
	recorder.OnClosed(func() {
		// A late close from a previous recorder must not end its replacement.
		session.mu.Lock()
		active := !session.closed && session.recorderWin == recorder
		session.mu.Unlock()
		if active && s.video == session {
			s.finishVideo("failed", "录制页意外退出")
		}
	})
	// 叠加层建好先不显示：备录阶段屏幕上不该有特效，开录才 show。
	// 建不起来（含排不出采集）不挡录制，开录时再试一次，仍不行就只录无特效。
	if overlay, err := s.openVideoOverlay(session); err == nil {
		session.overlayWin = overlay
		diag.Record("video-begin-overlay", map[string]any{"ok": true})
	} else {
		diag.Record("video-begin-overlay", map[string]any{"ok": false, "message": err.Error()})
	}
	// 选区窗在准备阶段留着当蒙版，也是置顶窗；浮条建好后再置顶一次，压在它上面。
	if !indicator.IsDestroyed() {
		indicator.SetAlwaysOnTop(true)
	}
	return nil
}

// openVideoIndicator 建浮条窗：停在选区所在屏幕、工作区底部，尽量不挡画面。
func (s *webShell) openVideoIndicator(session *videoSession) (*mygo.Window, error) {
	x, y, _ := videoBarPlacement(session.rect, videoBarWidth, videoBarHeight)
	win := mygo.NewWindow(videoIndicatorWindowOptions(x, y))
	if win == nil {
		return nil, errors.New("录制浮条创建失败")
	}
	win.Page().SetPermissionHandler(func(req mygo.PermissionRequest) bool {
		session.mu.Lock()
		defer session.mu.Unlock()
		return recorderPermission(req, session.plan.WantMic, session.recorderWin == win && !session.closed && session.mode == "starting")
	})
	win.Page().OnRenderProcessGone(func(string) {
		if s.video == session {
			s.finishVideo("failed", "录制浮条意外退出")
		}
	})
	win.OnClosed(func() {
		if s.video == session {
			s.finishVideo("failed", "录制浮条已关闭")
		}
	})
	win.Page().OnDOMReady(func() {
		s.pushVideoIndicator(session, "", "")
	})
	win.Show()
	return win, nil
}

// videoBarWidth/videoBarHeight/videoBarGap 是浮条尺寸与间隙（DIP）。
const (
	videoBarWidth  = 520
	videoBarHeight = 52
	videoBarGap    = 8
)

// videoIndicatorWindowOptions 是录制浮条窗的创建选项：尺寸、样式与置顶照旧，
// 只禁移动/缩放/最大化（并关阴影）把它固定住，不被人或误操作拖进采集区；
// 关阴影后视觉像素不出 GetWindowRect，安全间隙只需极小余量。
func videoIndicatorWindowOptions(x, y int) mygo.WindowOptions {
	return mygo.WindowOptions{
		Title:             "截个图 · 录制",
		Width:             videoBarWidth,
		Height:            videoBarHeight,
		X:                 x,
		Y:                 y,
		UseContentSize:    true,
		Frameless:         true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		DisableMove:       true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		DisableShadow:     true,
		BackgroundColor:   "light-dark(#fbf8f2, #17231f)",
		URL:               "/renderer/video-indicator.html",
		Page: mygo.PageOptions{
			PreloadScript: videoRegionPreload + "\n" + webVideoPreloadScript,
			DevTools:      mygo.DevToolsEnabled,
		},
	}
}

// videoBarPlacement 算出浮条位置（DIP）：贴着选区外放，优先在选区正下方且左缘对齐，
// 放不下再依次试上方、右侧、左侧，最后夹进工作区；不把浮条甩到屏幕中间去。
func videoBarPlacement(selection frameRect, width, height int) (int, int, float64) {
	owner := image.Rect(selection.X, selection.Y, selection.X+selection.Width, selection.Y+selection.Height)
	work, scale, err := queryScrollBarWork(owner)
	if err != nil || work.Empty() {
		return 0, 0, 1
	}
	return videoBarPlacementIn(work, owner, width, height, scale)
}

// videoBarPlacementIn 是 videoBarPlacement 的纯几何版（工作区/选区为物理像素，返回 DIP）。
// 放不进工作区或选区外无位置时退回底部居中（会压在选区上，但至少能操作）。
func videoBarPlacementIn(work, owner image.Rectangle, width, height int, scale float64) (int, int, float64) {
	if scale <= 0 {
		scale = 1
	}
	barW := int(math.Round(float64(width) * scale))
	barH := int(math.Round(float64(height) * scale))
	gap := int(math.Ceil(videoBarGap * scale))
	if barW <= 0 || barH <= 0 || barW > work.Dx() || barH > work.Dy() {
		return 0, 0, scale
	}
	clamp := func(value, low, high int) int { return min(max(value, low), high) }
	if bar, ok := placeVideoBar(work, owner, barW, barH, gap); ok {
		return int(math.Round(float64(bar.Min.X) / scale)), int(math.Round(float64(bar.Min.Y) / scale)), scale
	}
	// 选区占满工作区时退回底部居中（会压在选区上，但至少能操作）。
	x := clamp(work.Min.X+(work.Dx()-barW)/2, work.Min.X, work.Max.X-barW)
	y := clamp(work.Max.Y-barH-gap, work.Min.Y, work.Max.Y-barH)
	return int(math.Round(float64(x) / scale)), int(math.Round(float64(y) / scale)), scale
}

// placeVideoBar 在选区外找浮条位置：下、上、右、左依次试，下方与上方都与选区左缘对齐。
// 先选满足完整 gap 的候选，都没才退回只需不重叠的候选：clamp 可能把下方挤到只剩 0~1px
// 的缝，而上方明明很宽裕，优先满足间隙可避免白白触发 WDA 保护。
func placeVideoBar(work, owner image.Rectangle, barW, barH, gap int) (image.Rectangle, bool) {
	if barW <= 0 || barH <= 0 || barW > work.Dx() || barH > work.Dy() {
		return image.Rectangle{}, false
	}
	if gap < 0 {
		gap = 0
	}
	clamp := func(value, low, high int) int { return min(max(value, low), high) }
	candidates := [][2]int{
		{owner.Min.X, owner.Max.Y + gap},        // 正下方，左缘对齐选区
		{owner.Min.X, owner.Min.Y - barH - gap}, // 正上方，左缘对齐选区
		{owner.Max.X + gap, owner.Min.Y},
		{owner.Min.X - barW - gap, owner.Min.Y},
	}
	for _, requireGap := range []bool{true, false} {
		for _, c := range candidates {
			x := clamp(c[0], work.Min.X, work.Max.X-barW)
			y := clamp(c[1], work.Min.Y, work.Max.Y-barH)
			bar := image.Rect(x, y, x+barW, y+barH)
			if !bar.In(work) || bar.Overlaps(owner) {
				continue
			}
			if requireGap && bar.Overlaps(owner.Inset(-gap)) {
				continue
			}
			return bar, true
		}
	}
	return image.Rectangle{}, false
}

func clampInt(value, min, max int) int {
	if max < min {
		return min
	}
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}

// monitorOf 找 owner 中心命中的显示器。
func monitorOf(owner image.Rectangle) (scrollBarMonitor, error) {
	monitors, err := enumScrollBarMonitors()
	if err != nil {
		return scrollBarMonitor{}, err
	}
	center := image.Pt(owner.Min.X+owner.Dx()/2, owner.Min.Y+owner.Dy()/2)
	for _, mon := range monitors {
		if center.In(mon.bounds) {
			return mon, nil
		}
	}
	if len(monitors) > 0 {
		return monitors[0], nil
	}
	return scrollBarMonitor{}, errors.New("没有显示器")
}

// —— 桥：录制页 ——

// Config 是录制页启动时拿的配置：选区与显示器都用物理像素，跟冻结帧同一套坐标。
func (svc *videoService) Config() (map[string]any, error) {
	session := svc.session()
	if session == nil {
		return nil, errors.New("这一轮录制已经结束")
	}
	return map[string]any{
		"selection":       session.rect,
		"displayPhysical": session.display,
		"displayId":       "0",
		"plan":            session.plan,
		"limits": map[string]any{
			"maxDurationMs": videoMaxDurationMs,
			"maxBytes":      videoMaxBytes,
		},
	}, nil
}

// State 是录制页回报的状态：转发到浮条，同时收下真实开始/暂停的时间点。
func (svc *videoService) State(payload map[string]any) (bool, error) {
	session := svc.session()
	if session == nil {
		return false, errors.New("这一轮录制已经结束")
	}
	state, _ := payload["state"].(string)
	message, _ := payload["message"].(string)
	diag.Record("video-state", map[string]any{"state": state, "message": message})
	switch state {
	case "starting":
		message := "正在准备…"
		session.mu.Lock()
		picker := session.pickerExpanded
		session.mu.Unlock()
		if picker {
			message = "请在弹出窗口里选「整个屏幕」并点「共享」"
		}
		svc.shell.pushVideoIndicator(session, message, "starting")
		// 录制页真的收到点击、开始要流了，这时亮遮罩不会挡模拟点击。
		svc.shell.showVideoMask(session)
	case "recording", "resumed":
		session.mu.Lock()
		if session.mode != "starting" && session.mode != "recording" && session.mode != "paused" {
			session.mu.Unlock()
			return false, nil
		}
		started := session.mode == "starting"
		if started {
			session.startedAt = time.Now()
		}
		session.mode = "recording"
		session.mu.Unlock()
		if started {
			svc.shell.startVideoCursorTracker(session)
		}
		// 录制期才把叠加层亮出来；重复上报状态时 show 自己幂等。
		svc.shell.showVideoOverlay(session)
		svc.shell.pushVideoIndicator(session, "", "recording")
		// 先不自动藏 WebView2 自己的共享提示窗：两次「再录一次就卡死」都发生在藏过它之后，
		// 怀疑硬藏它的窗把 WebView2 的屏幕共享状态机搞乱了，先恢复原样观察。
		// svc.shell.watchVideoSharingBar(session)
	case "paused":
		session.mu.Lock()
		session.mode = "paused"
		session.mu.Unlock()
		svc.shell.hideVideoOverlay(session)
		svc.shell.pushVideoIndicator(session, "", "paused")
	case "stopping":
		session.mu.Lock()
		session.mode = "saving"
		session.mu.Unlock()
		svc.shell.stopVideoCursorTracker(session)
		svc.shell.hideVideoOverlay(session)
		svc.shell.pushVideoIndicator(session, "正在收尾…", "saving")
	case "failed":
		svc.markFailed(session, message)
	}
	// 直采的选择器一旦有了结果（录起来或失败），就把临时放大的浮条窗收回原样。
	if state != "starting" {
		svc.shell.collapseVideoPicker(session)
	}
	return true, nil
}

func (svc *videoService) markFailed(session *videoSession, message string) {
	diag.Record("video-failed", map[string]any{"message": message})
	session.mu.Lock()
	session.mode = "failed"
	session.mu.Unlock()
	svc.shell.stopVideoFeed(session)
	svc.shell.stopVideoCursorTracker(session)
	svc.shell.hideVideoOverlay(session)
	svc.shell.pushVideoIndicator(session, message, "failed")
}

// 调用方持有 mu。自动到时和编码中断也会直接交回成片。
func (session *videoSession) acceptsResult() bool {
	return !session.closed && session.result == nil && !session.saving &&
		(session.mode == "recording" || session.mode == "paused" || session.mode == "saving")
}

// Result 收成品：先开剪辑页，只有它真的起来了才收录制窗；开不起来就当场保存原片。
func (svc *videoService) Result(payload map[string]any) (map[string]any, error) {
	session := svc.session()
	if session == nil {
		return nil, errors.New("这一轮录制已经结束")
	}
	session.mu.Lock()
	accept := session.acceptsResult()
	session.mu.Unlock()
	if !accept {
		return map[string]any{"saved": false}, nil
	}
	svc.shell.stopVideoFeed(session)
	encoded, _ := payload["bytes"].(string)
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) == 0 {
		svc.markFailed(session, "没有拿到画面")
		return map[string]any{"saved": false}, nil
	}
	if len(raw) > videoMaxBytes {
		svc.markFailed(session, "这个视频太大，没能保存")
		return map[string]any{"saved": false}, nil
	}
	extension, _ := payload["extension"].(string)
	if extension != "mp4" && extension != "webm" {
		extension = "webm"
	}
	mimeType, _ := payload["mimeType"].(string)
	warning := ""
	if interrupted, _ := payload["encoderInterrupted"].(bool); interrupted {
		warning = "编码中断，视频可能不完整"
	}
	pending := &videoRecordingResult{
		bytes:     raw,
		extension: extension,
		mimeType:  mimeType,
		hasAudio:  session.plan.WantSystem || session.plan.WantMic,
		warning:   warning,
	}
	session.mu.Lock()
	// 同一轮录制的重复上报：原片已经在手里，不再收第二份，也不再重开一次剪辑页。
	if !session.acceptsResult() {
		session.mu.Unlock()
		return map[string]any{"saved": false}, nil
	}
	session.result = pending
	session.mu.Unlock()

	if err := svc.shell.openVideoEditor(pending.bytes, pending.mimeType, pending.extension, pending.hasAudio, pending.warning, session); err != nil {
		// 剪辑页没起来：原片还在，录制窗先不收，直接让用户存原片。
		if svc.session() != session {
			return map[string]any{"saved": false}, nil
		}
		svc.shell.setStatus("剪辑页打开失败，原视频保留，请保存原视频", true)
		return svc.saveRecordingResult(session), nil
	}
	svc.shell.handoffVideoToEditor(session)
	return map[string]any{"editing": true, "saved": false}, nil
}

// saveRecordingResult 是原片保存的唯一入口：浮条的 retry-save、录制页的 RetrySave
// 和剪辑页打不开时的兜底都走这里。写成功才收尾，取消或写失败都留着原片。
func (svc *videoService) saveRecordingResult(session *videoSession) map[string]any {
	shell := svc.shell
	session.mu.Lock()
	pending, busy, closed := session.result, session.saving, session.closed
	if pending == nil || busy || closed {
		session.mu.Unlock()
		if pending == nil {
			return map[string]any{"saved": false, "message": "没有待保存的录制结果"}
		}
		return map[string]any{"saved": false, "message": "正在处理，请稍候"}
	}
	session.saving = true
	session.mode = "saving"
	indicator := session.indicatorWin
	session.mu.Unlock()
	defer func() {
		session.mu.Lock()
		session.saving = false
		session.mu.Unlock()
	}()

	shell.pushVideoIndicator(session, "正在保存…", "saving")
	var parent *mygo.Window
	if indicator != nil && !indicator.IsDestroyed() {
		parent = indicator
	}
	result := shell.saveVideoFile(videoSaveTarget{
		parent:    parent,
		data:      pending.bytes,
		extension: pending.extension,
		warning:   pending.warning,
		valid:     func() bool { return svc.stillCurrent(session, pending) },
	})
	// 另存框还开着的时候这一轮就结束了或换了一份原片：不再收尾，也别当成保存成功。
	if !svc.stillCurrent(session, pending) {
		return result
	}
	if result["saved"] == true {
		session.mu.Lock()
		session.result = nil
		session.mu.Unlock()
		shell.pushVideoIndicator(session, "", "saved")
		shell.finishVideo("video-saved", "视频已保存")
		return result
	}
	session.mu.Lock()
	session.mode = "unsaved"
	session.mu.Unlock()
	message, _ := result["message"].(string)
	shell.pushVideoIndicator(session, message, "unsaved")
	return result
}

// stillCurrent 确认这一轮、这一份原片还是当前这一份：过期回调一律当没发生。
func (svc *videoService) stillCurrent(session *videoSession, pending *videoRecordingResult) bool {
	if svc.session() != session {
		return false
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	return !session.closed && session.result == pending
}

// RetrySave 让浮条上的「重试保存」有去路：原片留在这一轮里，跟 retry-save 共用同一条保存。
func (svc *videoService) RetrySave() (bool, error) {
	session := svc.session()
	if session == nil {
		return false, errors.New("没有待保存的录制结果")
	}
	session.mu.Lock()
	pending := session.result
	session.mu.Unlock()
	if pending == nil {
		return false, errors.New("没有待保存的录制结果")
	}
	result := svc.saveRecordingResult(session)
	return result["saved"] == true || result["canceled"] == true, nil
}

// Cursor 交当前光标位置；录制页用它画光带与点击特效。
func (svc *videoService) Cursor() (map[string]any, error) {
	x, y, ok := cursorPosition()
	if !ok {
		return map[string]any{}, nil
	}
	return map[string]any{"x": x, "y": y}, nil
}

// Diag 收录制页的诊断，只记日志，不改行为。
func (svc *videoService) Diag(payload map[string]any) (bool, error) {
	diag.Record("video-page-diag", payload)
	return true, nil
}

// Observe 是冻结观察开关，这里不需要。
func (svc *videoService) Observe(payload map[string]any) (bool, error) { return true, nil }

// Overlay 汇报遮罩就绪。
func (svc *videoService) Overlay(payload map[string]any) (bool, error) { return true, nil }

// Action 由浮条调用：开始/暂停/继续/结束/取消/重试保存。
func (svc *videoService) Action(action string, payload map[string]any) (bool, error) {
	shell := svc.shell
	session := svc.session()
	if session == nil {
		return false, errors.New("这一轮录制已经结束")
	}
	switch action {
	case "start":
		system, _ := payload["systemAudio"].(bool)
		mic, _ := payload["microphone"].(bool)
		mode := "none"
		switch {
		case system && mic:
			mode = "both"
		case system:
			mode = "system"
		case mic:
			mode = "microphone"
		}
		session.mu.Lock()
		if session.closed || session.mode != "ready" {
			session.mu.Unlock()
			return false, nil
		}
		session.plan = videoPlan{Mode: mode, WantSystem: system, WantMic: mic, Mix: system && mic}
		session.mode = "starting"
		session.mu.Unlock()
		shell.pushVideoIndicator(session, "正在准备…", "starting")
		diag.Record("video-start", map[string]any{"system": system, "mic": mic})
		time.AfterFunc(20*time.Second, func() {
			mygo.RunOnMain(func() { shell.expireVideoStart(session) })
		})
		if err := shell.startVideoRecording(session); err != nil {
			diag.Record("video-start-failed", map[string]any{"message": err.Error()})
			svc.markFailed(session, err.Error())
			return false, nil
		}
		return true, nil
	case "pause":
		if session.mode != "recording" || session.recorderWin == nil {
			return true, nil
		}
		_ = videoPauseEvent.EmitPage(session.recorderWin.Page(), struct{}{})
		session.mode = "paused"
		shell.hideVideoOverlay(session)
		shell.pushVideoIndicator(session, "", "paused")
		return true, nil
	case "resume":
		if session.mode != "paused" || session.recorderWin == nil {
			return true, nil
		}
		_ = videoResumeEvent.EmitPage(session.recorderWin.Page(), struct{}{})
		session.mode = "recording"
		shell.showVideoOverlay(session)
		shell.pushVideoIndicator(session, "", "recording")
		return true, nil
	case "stop":
		if session.mode != "recording" && session.mode != "paused" {
			return true, nil
		}
		session.mu.Lock()
		session.mode = "saving"
		session.mu.Unlock()
		shell.stopVideoCursorTracker(session)
		shell.hideVideoOverlay(session)
		shell.pushVideoIndicator(session, "正在收尾…", "saving")
		if session.recorderWin != nil {
			_ = videoStopEvent.EmitPage(session.recorderWin.Page(), struct{}{})
		}
		return true, nil
	case "cancel":
		shell.finishVideo("canceled", "")
		return true, nil
	case "retry-save":
		// 浮条的「重试保存」：跟录制页的 RetrySave 走同一份待保存原片。
		session.mu.Lock()
		pending := session.result
		session.mu.Unlock()
		if pending == nil {
			return false, nil
		}
		svc.saveRecordingResult(session)
		return true, nil
	default:
		return false, errors.New("不支持的录制操作")
	}
}

// —— 内部 ——

func (svc *videoService) session() *videoSession {
	if svc.shell == nil {
		return nil
	}
	return svc.shell.video
}

// videoGestureSpot 算出录制小窗的位置（物理坐标）：选区所在屏幕工作区的右下角。
func videoGestureSpot(selection frameRect) (int, int, float64) {
	owner := image.Rect(selection.X, selection.Y, selection.X+selection.Width, selection.Y+selection.Height)
	work, scale, err := queryScrollBarWork(owner)
	if err != nil || work.Empty() {
		return 0, 0, 1
	}
	return work.Max.X - 20, work.Max.Y - 20, scale
}

// 与原版一样，取流超时后收掉这一轮、把屏幕还给用户。每轮只允许启动一次。
// 直采的选择器还悬着时不能去 Destroy 录制页（WebView2 会卡死主线程），
// 所以收回浮条，并把遮罩撤掉、选区窗放回来，用户能重来或取消。
func (s *webShell) expireVideoStart(session *videoSession) {
	if s.video != session {
		return
	}
	session.mu.Lock()
	if session.closed || session.mode != "starting" {
		session.mu.Unlock()
		return
	}
	session.mode = "failed"
	recorder := session.recorderWin
	session.recorderWin = nil
	session.mu.Unlock()
	s.stopVideoFeed(session)
	s.collapseVideoPicker(session)
	if recorder != nil && recorder != session.indicatorWin && !recorder.IsDestroyed() {
		recorder.Destroy()
	}
	// 把盖在屏幕上的遮罩收掉，选区窗放回来：用户能重新来，不会被一屏点不掉的蒙版困住。
	s.destroyVideoMask(session)
	s.hideVideoOverlay(session)
	s.restoreSelectionWindow()
	s.pushVideoIndicator(session, "录制没有在时限内开始", "failed")
	diag.Record("video-picker-timeout", nil)
}

// startVideoRecording 把配置装到浮条页里，由它启动录制。
// 直采（单屏且不录电脑声音）和原生取帧都走这一条：她刚在浮条上点下「开始」，
// 那次真实点击给这页的用户手势还在有效期内（几秒），getDisplayMedia 正靠它获准。
// 旧做法为直采另开 16×16 小窗、再用 SendInput 去点它，WebView2 里页面收不到点击
// （12/18 诊断：clicked=true 但页面无指针事件、前台未变），所以那条路改成共用浮条页。
func (s *webShell) startVideoRecording(session *videoSession) error {
	screens, err := physicalDisplayRects()
	if err != nil || len(screens) == 0 || !sameDesktopTopology(session.screens, screens) {
		return errors.New("显示器配置已变化，请取消后重新截图")
	}
	win := session.recorderWin
	if win == nil || win.IsDestroyed() {
		return errors.New("录制页不可用")
	}
	config := map[string]any{
		"selection":       session.rect,
		"displayPhysical": session.display,
		"displayId":       "0",
		"plan":            session.plan,
		"limits": map[string]any{
			"maxDurationMs": videoMaxDurationMs,
			"maxBytes":      videoMaxBytes,
		},
	}
	// 直采（WebView2 的 getDisplayMedia）今天实测很不稳：多次卡在选择器（有时第二次、有时第一次）
	// 并把进程拖死。不再依赖它：单屏不录电脑声音也走自己选区取帧（原生路线），
	// 顺带不会有 WebView2 的「正在共享屏幕」提示窗。
	native := true
	_ = screens
	if err := s.prepareVideoBarGuard(session, session.indicatorWin); err != nil {
		return err
	}
	// 录制页就是实际点了「开始」的浮条页；备录时的 16×16 小窗不再需要。
	previous := win
	win = session.indicatorWin
	session.mu.Lock()
	if session.closed || session.mode != "starting" || win == nil {
		session.mu.Unlock()
		return errors.New("录制已取消")
	}
	session.recorderWin = win
	session.mu.Unlock()
	previous.Destroy()
	s.beginVideoViewfinder(session)
	if native {
		token, err := s.startVideoFeed(session, win)
		if err != nil {
			return err
		}
		config["nativeRegion"] = token
	}
	if !native {
		// 直采靠 WebView2 自己的屏幕选择器；它画在控件画面里，浮条太小会被裁成一条缝。
		// 先把浮条窗临时放大到屏幕中央，让选择器完整可见可点；录起来或失败后收回。
		session.mu.Lock()
		if !session.pickerExpanded {
			session.barBounds = win.Bounds()
			session.pickerExpanded = true
		}
		session.mu.Unlock()
		win.SetSize(1100, 760)
		win.Center()
	}
	encoded, err := json.Marshal(config)
	if err != nil {
		return err
	}
	started, err := evalOnMain(win.Page(), fmt.Sprintf(`(async () => { await import('/renderer/video-recorder.mjs'); if (typeof window.startVideoRecording !== 'function') return false; window.startVideoRecording(%s); return true; })()`, string(encoded)))
	if err != nil || started != true {
		return errors.New("录制页尚未就绪，请关闭后重试")
	}
	s.watchVideoBarBounds(session, win)
	return nil
}

// collapseVideoPicker 把直采前临时放大的浮条窗收回录制浮条原样。
func (s *webShell) collapseVideoPicker(session *videoSession) {
	session.mu.Lock()
	expanded, bounds := session.pickerExpanded, session.barBounds
	session.pickerExpanded = false
	session.mu.Unlock()
	if !expanded {
		return
	}
	if win := session.indicatorWin; win != nil && !win.IsDestroyed() {
		win.SetBounds(bounds)
	}
	diag.Record("video-picker-collapse", map[string]any{"bounds": fmt.Sprintf("%d,%d %dx%d", bounds.X, bounds.Y, bounds.Width, bounds.Height)})
}

// watchVideoSharingBar 录制期间反复藏掉 WebView2 的「正在共享屏幕」提示窗：
// WebView2 没有关掉它的接口，只能按窗口隐藏；它再冒出来也照样按掉。录制结束后自己退出。
func (s *webShell) watchVideoSharingBar(session *videoSession) {
	session.mu.Lock()
	if session.shareBarWatched {
		session.mu.Unlock()
		return
	}
	session.shareBarWatched = true
	session.mu.Unlock()
	go func() {
		reported := false
		for {
			session.mu.Lock()
			alive := !session.closed && (session.mode == "recording" || session.mode == "paused")
			session.mu.Unlock()
			if !alive {
				return
			}
			if n, info := hideWebViewSharingBar(); n > 0 && !reported {
				reported = true
				diag.Record("video-sharebar-hidden", map[string]any{"count": n, "window": info})
			}
			time.Sleep(500 * time.Millisecond)
		}
	}()
}

// pushVideoIndicator 更新浮条；message 为空表示沿用浮条自己的阶段文案。
func (s *webShell) pushVideoIndicator(session *videoSession, message string, state string) {
	if session == nil || session.indicatorWin == nil || session.indicatorWin.IsDestroyed() {
		return
	}
	payload := map[string]any{}
	if state != "" {
		payload["state"] = state
	}
	if message != "" {
		payload["message"] = message
	}
	_ = videoIndicatorEvent.EmitPage(session.indicatorWin.Page(), payload)
}

// 剪辑期间只销毁采集页。保留隐藏的浮条，剪辑窗意外关闭时还能存原片。
func (s *webShell) handoffVideoToEditor(session *videoSession) {
	if s.video != session || s.videoEditor == nil || s.videoEditor.owner != session {
		return
	}
	s.unwatchVideoBarBounds(session)
	s.video = nil
	session.mu.Lock()
	recorder, indicator := session.recorderWin, session.indicatorWin
	session.recorderWin = nil
	session.mode = "editing"
	session.mu.Unlock()
	s.stopVideoCursorTracker(session)
	s.destroyVideoOverlay(session)
	s.destroyVideoMask(session)
	if indicator == nil && recorder == nil {
		return
	}
	mygo.RunOnMain(func() {
		if indicator != nil && !indicator.IsDestroyed() {
			indicator.Hide()
		}
		if recorder != nil && recorder != indicator && !recorder.IsDestroyed() {
			recorder.Close()
		}
	})
}

// finishVideo 收掉这一轮：关浮条、关录制页、把选区窗放回来。
func (s *webShell) finishVideo(reason string, message string) {
	session := s.video
	if session == nil {
		return
	}
	s.video = nil
	s.unwatchVideoBarBounds(session)
	session.mu.Lock()
	closed := session.closed
	session.closed = true
	recorder, indicator := session.recorderWin, session.indicatorWin
	session.recorderWin, session.indicatorWin = nil, nil
	session.mu.Unlock()
	s.stopVideoFeed(session)
	s.stopVideoCursorTracker(session)
	s.destroyVideoOverlay(session)
	s.destroyVideoMask(session)
	diag.Record("video-finish", map[string]any{"reason": reason, "message": message})
	if closed {
		return
	}
	if message != "" {
		s.setStatus(message, reason == "failed")
	}
	if indicator == nil && recorder == nil {
		s.restoreSelectionWindow()
		return
	}
	mygo.RunOnMain(func() {
		if indicator != nil && !indicator.IsDestroyed() {
			indicator.Close()
		}
		if recorder != nil && recorder != indicator && !recorder.IsDestroyed() {
			recorder.Close()
		}
	})
	s.restoreSelectionWindow()
}

// copyVideoToClipboard 把成品文件放进剪贴板（资源管理器与聊天工具都能粘）。
func copyVideoToClipboard(path string) error {
	data, err := transfer.FileData(path)
	if err != nil {
		return err
	}
	return clipboardWrite(data)
}

// cursorPosition 读当前光标位置（物理像素）。
func cursorPosition() (int, int, bool) { return getCursorPos() }
