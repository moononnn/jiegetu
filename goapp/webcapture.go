package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
)

// 产品壳的截图流程：热键/托盘/按钮 → 取全桌面 → 打开原版选区页 →
// 页面自己框选并发 commit → 裁切/圆角/复制或保存 → 关窗。

// clipHelperPath 找 WGC 取帧组件：显式路径先试，再看 exe 同级与仓库 native/。
func (s *webShell) clipHelperPath() (string, error) {
	var candidates []string
	if override := s.helperOverride(); override != "" {
		candidates = append(candidates, override)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(dir, "wgc-capture.exe"),
			filepath.Join(dir, "native", "wgc-capture.exe"),
		)
	}
	candidates = append(candidates, filepath.Join(s.root, "native", "wgc-capture.exe"))
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("找不到 wgc-capture.exe")
}

// The settings button and tray hide the control window; the global key does not.
func (s *webShell) startCaptureFlow() { s.captureWithControlHidden(true) }

func (s *webShell) captureWithControlHidden(hideControl bool) {
	if s.closing || s.quitting {
		return
	}
	// 只有热键叠截。托盘和设置页继续走旧窗唤回。
	l := &s.layers
	l.mu.Lock()
	if l.preparing || l.recovering || l.calls != l.waiting {
		l.mu.Unlock()
		s.setStatus("当前截图还在进行，稍后再试。", true)
		return
	}
	live := s.sel
	l.mu.Unlock()
	// 判定阶段不占用准备标志，避免连按 F1 吞掉还在加载的页面发来的 Init/Ready。
	var win captureWindow
	if live != nil {
		win = s.nestedTarget()
		if hideControl || win == nil || win.IsDestroyed() || win.IsMinimized() || !win.IsVisible() {
			if s.recallCapture(live) {
				s.captureWithControlHidden(hideControl)
			}
			return
		}
	}
	l.mu.Lock()
	if l.preparing || l.recovering || l.calls != l.waiting || s.sel != live {
		l.mu.Unlock()
		return
	}
	l.preparing = true
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.preparing = false
		l.mu.Unlock()
	}()
	var disarm func()
	var canceled func() bool
	if live != nil {
		if err := s.suspendCapture(win); err != nil {
			s.setStatus(err.Error(), true)
			return
		}
		// 取帧、建窗或定位失败均只回到上一层。已恢复时此调用无操作。
		defer s.resumeCaptureParent()
		disarm, canceled = s.armNestedEscape(win)
		defer func() {
			if disarm != nil {
				disarm()
			}
		}()
	}
	diag.Record("capture-start", nil)
	captureStart := time.Now()
	helper, err := s.clipHelperPath()
	if err != nil {
		s.setStatus("没有取帧组件："+err.Error(), true)
		diag.Record("capture-error", map[string]any{"stage": "helper", "message": err.Error()})
		return
	}
	controlWin := s.settingsWindow()
	settingsVisible := hideControl && controlWin != nil && !controlWin.IsDestroyed() && controlWin.IsVisible()
	if settingsVisible {
		controlWin.Hide()
	}
	foreground := scrollForegroundTarget()
	// 截图前先把一摞面板收起来，别把面板截进冻结底图；摞本身留着。
	if s.stash != nil {
		s.stash.dismissPanelForCapture()
	}
	// 普通热键没有可叠加的父层、也不隐藏设置窗：后台整帧采集和主线程隐藏建窗并行。
	// 叠截、托盘/设置页入口以及枚举失败仍走原顺序流程。
	// 屏矩形优先读显示器矩形快照：命中免掉这次同步枚举，首次/显示器变化后
	// 仍同步枚举一次；取帧任务自己照常真实枚举并校验拓扑。
	if live == nil && !hideControl {
		if rects, err := plainCaptureDisplayRects.snapshot(); err == nil {
			if plan, err := buildDesktopPlan(rects); err == nil {
				s.capturePlainHotkeyParallel(helper, rects, plan.union, foreground, captureStart)
				return
			}
		}
	}
	frame, regionsCh, err := s.captureFrameForSelection(helper, settingsVisible)
	if canceled != nil && canceled() {
		s.setStatus("已取消这次叠加截图，回到原来的选区页。", false)
		return
	}
	if err != nil {
		s.setStatus(err.Error(), true)
		diag.Record("capture-error", map[string]any{"stage": "frame", "message": err.Error()})
		if settingsVisible {
			s.restoreSettingsWindow(controlWin)
		}
		return
	}
	if !s.captureParentsAlive() {
		s.setStatus("原来的选区页已经不在了，这次叠加截图作废。", true)
		return
	}
	diag.Record("capture-frame", map[string]any{"ms": time.Since(captureStart).Milliseconds()})
	if err := s.openSelectionWindow(frame, regionsCh, foreground, settingsVisible, disarm, canceled, captureStart); err != nil {
		s.setStatus("选区页没起来："+err.Error(), true)
		diag.Record("capture-error", map[string]any{"stage": "selection", "message": err.Error()})
		if settingsVisible {
			s.restoreSettingsWindow(controlWin)
		}
		return
	}
	disarm = nil // 已由子层接管，直到 Ready 或提前结束。
	s.cancelLoadingChild()
}

// 不把编辑器背后的冻结窗或录制中的选区抬到前台。
func (s *webShell) recallCapture(live *webSelectionSession) bool {
	live.mu.Lock()
	closed, revealed, committing := live.closed, live.revealed, live.committing
	live.mu.Unlock()
	s.mu.Lock()
	confirming := s.exitPrompt != nil
	s.mu.Unlock()
	switch {
	case closed || s.sel != live || s.quietUI:
		return false
	case !revealed:
		s.setStatus("截图正在准备中，稍等即可框选。", false)
	case committing:
		s.setStatus("正在保存或复制当前截图，完成后再按 F1。", true)
	case s.video != nil || s.videoEditor != nil || s.videoExport != nil:
		s.setStatus("正在录制或剪辑视频，完成后再按 F1。", true)
	case s.gif != nil:
		if g := s.gif; g.stablePreview() && g.win != nil && !g.win.IsDestroyed() && !g.win.IsVisible() && recallWindow(g.win) {
			s.setStatus("已唤回 GIF 预览，未清除草稿。", false)
			return false
		}
		s.setStatus("正在录制或预览 GIF，完成后再按 F1。", true)
	case s.scrollPreview != nil && s.scrollPreview.previewPending:
		s.setStatus("长图预览还在生成，稍等一下再按 F1。", true)
	case s.scroll != nil:
		s.setStatus("正在生成长截图，进行中不能重开；等它完成或按 Esc 收起。", true)
	case confirming:
		s.setStatus("正在等待退出确认，请先在弹窗里选择保留或放弃。", true)
	case s.editor != nil && !s.editor.ready && !s.editor.renderLost.Load():
		s.setStatus("图片编辑正在打开，稍等一下。", true)
	default:
		return s.recoverCapture(live)
	}
	return false
}

func recallWindow(win captureWindow) bool {
	if win.IsDestroyed() {
		return false
	}
	if win.IsMinimized() {
		win.Restore()
	}
	win.Show()
	win.Focus()
	return !win.IsDestroyed() && win.IsVisible()
}

// captureFrameForSelection 取一帧：隐藏窗口后等合成刷新，再逐屏取帧。
// 基准窗口候选同时在后台查，结果通过返回的 channel 晚点到，不挡选区和亮窗。
func (s *webShell) captureFrameForSelection(helper string, waited bool) (*desktopFrame, <-chan []windowRegion, error) {
	ctx, cancel := newCaptureContext()
	defer cancel()
	if waited {
		if err := waitForDesktopRefresh(ctx); err != nil {
			return nil, nil, errors.New("桌面还没稳住，先没截：" + err.Error())
		}
	}
	retained, err := s.retainedCapturePixels()
	if err != nil {
		return nil, nil, err
	}
	return s.captureFrameForSelectionReady(ctx, helper, retained)
}

// captureFrameForSelectionReady 在给定上下文里并发查窗口候选并逐屏取帧。
// 候选查询自带超时、不跟着取帧 ctx 取消；帧原样交回，不另拷像素。
func (s *webShell) captureFrameForSelectionReady(ctx context.Context, helper string, retained int) (*desktopFrame, <-chan []windowRegion, error) {
	regionsChannel := make(chan []windowRegion, 1)
	go func() {
		// queryWindowRegions 自带 800ms 超时，不跟着取帧的 ctx 一起取消。
		rows, _ := queryWindowRegions(context.Background(), helper)
		regionsChannel <- rows
	}()
	frame, err := captureDesktopRetaining(ctx, helper, retained)
	if err != nil {
		return nil, nil, errors.New("取帧失败：" + err.Error())
	}
	return frame, regionsChannel, nil
}

// selectionCaptureJob 是一次普通热键的后台整帧采集。字段只在 done 关闭前由
// worker 写入，读方等 done（或会话自己的 done）关闭后再读；没有常驻缓存，
// 也没有第二次像素拷贝。
type selectionCaptureJob struct {
	done      chan struct{}
	cancel    context.CancelFunc
	frame     *desktopFrame
	regionsCh <-chan []windowRegion
	err       error
}

func startSelectionCaptureJob(run func(context.Context) (*desktopFrame, <-chan []windowRegion, error)) *selectionCaptureJob {
	ctx, cancel := newCaptureContext()
	job := &selectionCaptureJob{done: make(chan struct{}), cancel: cancel}
	go func() {
		defer cancel()
		frame, regionsCh, err := run(ctx)
		job.frame, job.regionsCh, job.err = frame, regionsCh, err
		close(job.done)
	}()
	return job
}

func (j *selectionCaptureJob) cancelJob() {
	if j != nil && j.cancel != nil {
		j.cancel()
	}
}

// startParallelSelectionCapture 先拉起后台取帧任务，再在调用线程（主线程）执行
// open；open 负责建隐藏窗并注册会话，失败时立即取消取帧。测试用假任务和假建窗
// 走同一个入口，验证两边确实重叠而不启动 GUI。
func startParallelSelectionCapture(start func() *selectionCaptureJob, open func(*selectionCaptureJob) error) (*selectionCaptureJob, error) {
	job := start()
	if err := open(job); err != nil {
		job.cancelJob()
		return job, err
	}
	return job, nil
}

// capturePlainHotkeyParallel 是普通热键快路径：后台整帧采集与主线程隐藏建窗、
// 加载选区页同时进行；页面 Init 只在自己的 IPC goroutine 里等帧，不占主线程。
// 取消、取帧失败或物理拓扑变化时关掉这一层并取消后台任务。
func (s *webShell) capturePlainHotkeyParallel(helper string, screens []image.Rectangle, bounds image.Rectangle, foreground clipPasteTarget, captureStart time.Time) {
	retained, err := s.retainedCapturePixels()
	if err != nil {
		s.setStatus(err.Error(), true)
		return
	}
	var live *webSelectionSession
	job, err := startParallelSelectionCapture(
		func() *selectionCaptureJob {
			return startSelectionCaptureJob(func(ctx context.Context) (*desktopFrame, <-chan []windowRegion, error) {
				diag.Record("capture-job-start", map[string]any{"ms": time.Since(captureStart).Milliseconds()})
				frame, regionsCh, err := s.captureFrameForSelectionReady(ctx, helper, retained)
				if err == nil {
					diag.Record("capture-frame", map[string]any{"ms": time.Since(captureStart).Milliseconds()})
				}
				return frame, regionsCh, err
			})
		},
		func(job *selectionCaptureJob) error {
			var openErr error
			live, openErr = s.openPendingSelectionWindow(bounds, job, foreground, captureStart)
			return openErr
		},
	)
	if err != nil || live == nil {
		message := "选区窗创建失败"
		if err != nil {
			message = err.Error()
		}
		job.cancelJob()
		s.setStatus("选区页没起来："+message, true)
		diag.Record("capture-error", map[string]any{"stage": "selection", "message": message})
		return
	}
	go func() {
		select {
		case <-job.done:
		case <-live.done:
			return
		}
		mygo.RunOnMain(func() {
			s.completePendingSelection(live, job, screens, helper)
		})
	}()
}

func newSelectionWindow(width, height int, background string) *mygo.Window {
	return mygo.NewWindow(mygo.WindowOptions{
		Title:             "截个图 · 框选",
		Width:             width,
		Height:            height,
		Frameless:         true,
		Hidden:            true,
		DisableResize:     true,
		DisableMove:       true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		BackgroundColor:   background,
		URL:               "/renderer/selection.html",
		Page: mygo.PageOptions{
			PreloadScript: nestedEscapePreload + "\n" + webSelectionPreloadScript,
			DevTools:      mygo.DevToolsEnabled,
		},
	})
}

// setupSelectionWindow 在隐藏窗上设 cloak、定位、崩溃与关闭处理；调用前会话已登记为 s.sel。
func (s *webShell) setupSelectionWindow(live *webSelectionSession, win *mygo.Window, bounds image.Rectangle) error {
	hwnd := win.NativeHandle()
	if hwnd == 0 {
		s.closeSelectionIf(live, "no-handle")
		return errors.New("选区窗句柄为空")
	}
	// 先把隐藏的窗口 cloak 上；Show 之后到网页画出首帧前 DWM 不会把它露给用户。
	if setWindowCloaked(hwnd, true) {
		live.mu.Lock()
		live.cloaked = true
		live.mu.Unlock()
	}
	if err := fitOverlayWindow(hwnd, bounds); err != nil {
		s.closeSelectionIf(live, "fit")
		return fmt.Errorf("选区窗定位失败：%w", err)
	}
	page := win.Page()
	// 选区页加载阶段只记时间点，不带 URL、错误正文或页面内容；最多四次同步小写入。
	page.OnDOMReady(func() { s.recordSelectionLoad(live, "selection-dom-ready") })
	page.OnDidFinishLoad(func() { s.recordSelectionLoad(live, "selection-did-finish-load") })
	page.OnDidFailLoad(func(*mygo.LoadError) { s.recordSelectionLoad(live, "selection-did-fail-load") })
	page.OnRenderProcessGone(func(string) {
		live.mu.Lock()
		live.renderLost = true
		loading := !live.revealed
		live.mu.Unlock()
		if s.sel == live {
			s.keepCurrentPrompt()
			if loading && len(s.layers.parents) > 0 {
				s.closeSelectionIf(live, "nested-show-failed")
			}
		}
	})
	win.OnClose(func(e *mygo.CloseEvent) {
		e.PreventDefault()
		if s.sel == live {
			s.closeSelectionIf(live, "close")
		}
	})
	return nil
}

// recordSelectionLoad 在选区加载事件上只写事件名与距截图开始的毫秒；旧会话/已关窗不再记。
func (s *webShell) recordSelectionLoad(live *webSelectionSession, event string) {
	if live == nil {
		return
	}
	s.layers.mu.Lock()
	current := s.sel == live
	s.layers.mu.Unlock()
	live.mu.Lock()
	closed := live.closed
	live.mu.Unlock()
	if !current || closed {
		return
	}
	diag.Record(event, map[string]any{"ms": live.sinceCapture()})
}

func startSelectionRegions(live *webSelectionSession, regionsCh <-chan []windowRegion, helper string) {
	go func() {
		var rows []windowRegion
		var ok bool
		if regionsCh != nil {
			rows, ok = <-regionsCh
		}
		live.mu.Lock()
		closed := live.closed
		if !closed && ok && len(live.windowRegionBase) == 0 {
			live.windowRegionBase = rows
		}
		live.mu.Unlock()
		if !closed && helper != "" {
			live.startWindowRegionDetail(helper)
		}
		if live.regionsReady != nil {
			close(live.regionsReady)
		}
	}()
}

// openSelectionWindow 建立一个覆盖整块桌面的选区窗，加载原版 selection.html。
func (s *webShell) openSelectionWindow(frame *desktopFrame, regionsCh <-chan []windowRegion, foreground clipPasteTarget, restoreControl bool, disarm func(), canceled func() bool, captureStart time.Time) error {
	win := newSelectionWindow(frame.Bounds.Dx(), frame.Bounds.Dy(), frameCoverColor(frame))
	if win == nil {
		return errors.New("选区窗创建失败")
	}
	diag.Record("selection-window", map[string]any{"ms": time.Since(captureStart).Milliseconds()})
	live := &webSelectionSession{
		frame:        frame,
		win:          win,
		rounded:      s.profile.state.RoundedOutput,
		foreground:   foreground,
		captureStart: captureStart,
		regionsReady: make(chan struct{}),
	}
	live.restoreControl = restoreControl
	live.disarmEscape, live.escapeCanceled = disarm, canceled
	if n := len(s.layers.parents); n > 0 {
		live.restoreControl = s.layers.parents[n-1].sel.restoreControl
	}
	s.layers.mu.Lock()
	s.sel = live
	s.layers.preparing = false
	s.layers.mu.Unlock()
	// 基准窗口候选晚点到：到了就装进会话、启动延迟 MSAA 细节查询，
	// 再关 regionsReady 通知页面来取整表。晚到前页面先正常框选。
	helper, helperErr := s.clipHelperPath()
	if helperErr != nil {
		helper = ""
	}
	startSelectionRegions(live, regionsCh, helper)
	if err := s.setupSelectionWindow(live, win, frame.Bounds); err != nil {
		return err
	}
	// 不在建窗时 Show：只有页面画好冻结帧并调 selection.Ready 才亮窗；
	// 页面迟迟不 Ready 由长超时在主线程取消并提示，绝不按超时强制显示未绘制窗口。
	s.armSelectionReadyTimeout(live, len(s.layers.parents) > 0)
	return nil
}

// openPendingSelectionWindow 只建隐藏窗、挂好 cloaked 与定位，不在这里等帧；
// 选区页会先加载并在 Init 里等帧，取帧结果到达后由 completePendingSelection 挂进同一会话。
func (s *webShell) openPendingSelectionWindow(bounds image.Rectangle, job *selectionCaptureJob, foreground clipPasteTarget, captureStart time.Time) (*webSelectionSession, error) {
	win := newSelectionWindow(bounds.Dx(), bounds.Dy(), "#000000")
	if win == nil {
		return nil, errors.New("选区窗创建失败")
	}
	diag.Record("selection-window", map[string]any{"ms": time.Since(captureStart).Milliseconds()})
	live := &webSelectionSession{
		win:          win,
		rounded:      s.profile.state.RoundedOutput,
		foreground:   foreground,
		captureStart: captureStart,
		regionsReady: make(chan struct{}),
		frameReady:   make(chan struct{}),
		done:         make(chan struct{}),
		frameJob:     job,
	}
	if n := len(s.layers.parents); n > 0 {
		live.restoreControl = s.layers.parents[n-1].sel.restoreControl
	}
	s.layers.mu.Lock()
	s.sel = live
	s.layers.preparing = false
	s.layers.mu.Unlock()
	if err := s.setupSelectionWindow(live, win, bounds); err != nil {
		return nil, err
	}
	// 从会话建立就计长超时，覆盖页面加载、Init 等帧与绘制；到点只取消，不 Show。
	s.armSelectionReadyTimeout(live, false)
	return live, nil
}

// pendingFrameError 只读已经结束的后台任务：失败、缺帧或拓扑与建窗时不一致都拒绝交付。
func pendingFrameError(job *selectionCaptureJob, initialScreens []image.Rectangle) error {
	if job == nil {
		return errors.New("取帧失败：没有后台取帧任务")
	}
	select {
	case <-job.done:
	default:
		return errors.New("取帧失败：后台取帧还没有结束")
	}
	if job.err != nil {
		return job.err
	}
	if job.frame == nil || job.frame.Image == nil {
		return errors.New("取帧失败：冻结帧为空")
	}
	if len(initialScreens) > 0 && !sameDesktopTopology(job.frame.Screens, initialScreens) {
		return errors.New("取帧失败：desktop: 取帧期间物理拓扑变化，已放弃")
	}
	return nil
}

// deliverPendingFrame 把后台帧直接挂到会话并放行等帧的 Init；不复制帧、不改窗口。
func deliverPendingFrame(live *webSelectionSession, job *selectionCaptureJob, initialScreens []image.Rectangle) error {
	if err := pendingFrameError(job, initialScreens); err != nil {
		return err
	}
	if live == nil {
		return errors.New("没有正在进行的截图")
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.closed {
		return errors.New("这一轮截图已经结束")
	}
	if live.frame != nil {
		return nil
	}
	live.frame = job.frame
	live.frameErr = nil
	live.frameJob = nil
	if live.frameReady != nil {
		close(live.frameReady)
	}
	return nil
}

// completePendingSelection 在主线程收下后台取帧结果：失败、取消或物理拓扑变化时
// 只关这一层并取消取帧；成功时直接挂上同一份 *desktopFrame（不复制像素），
// 更新窗口底色、开始基准窗口候选和亮窗兜底计时，再放行等帧的 Init。
func (s *webShell) completePendingSelection(live *webSelectionSession, job *selectionCaptureJob, initialScreens []image.Rectangle, helper string) {
	s.layers.mu.Lock()
	current := s.sel == live
	s.layers.mu.Unlock()
	if !current || live == nil {
		return
	}
	live.mu.Lock()
	closed := live.closed
	win := live.win
	live.mu.Unlock()
	if closed {
		return
	}
	if err := pendingFrameError(job, initialScreens); err != nil {
		// 快照与真实取帧枚举对不上（或取帧失败）：丢掉屏快照，下一次热键重新
		// 同步枚举，免得一直拿过期快照被拒。
		plainCaptureDisplayRects.invalidate()
		live.mu.Lock()
		stillOpen := !live.closed
		if stillOpen {
			live.frameErr = err
		}
		live.mu.Unlock()
		if !stillOpen {
			return
		}
		s.setStatus(err.Error(), true)
		diag.Record("capture-error", map[string]any{"stage": "frame", "message": err.Error()})
		s.closeSelectionIf(live, "failed")
		return
	}
	if win != nil && !win.IsDestroyed() {
		_ = win.SetBackgroundColor(frameCoverColor(job.frame))
	}
	startSelectionRegions(live, job.regionsCh, helper)
	_ = deliverPendingFrame(live, job, initialScreens)
}

func (s *webShell) cancelLoadingChild() {
	live := s.sel
	if live == nil || live.escapeCanceled == nil || !live.escapeCanceled() {
		return
	}
	live.mu.Lock()
	pending := !live.revealed && !live.closed && live.readyTimer != nil
	live.mu.Unlock()
	if pending {
		s.closeSelectionIf(live, "cancelled")
		s.setStatus("已取消这次叠加截图，回到原来的选区页。", false)
	}
}

// 失败退出计时器：都不是强制显示/强制解除遮挡的时限。
// 普通入口未 Ready 12 秒取消并提示；叠截子层 15 秒取消并恢复父层；
// Show 后等不到 FirstFrame 3 秒取消，绝不盲目解除 cloak。
// 两个 var 仅方便测试覆盖为短时限，生产保持下列默认值。
var (
	selectionReadyTimeout      = 12 * time.Second
	selectionFirstFrameTimeout = 3 * time.Second
)

const selectionNestedReadyTimeout = 15 * time.Second

// armSelectionReadyTimeout 从会话建立起设未 Ready 的超时退出。到点只交给主线程
// 取消该会话并提示；旧计时器即使晚到，也会因当前会话身份不符而完全无操作。
func (s *webShell) armSelectionReadyTimeout(live *webSelectionSession, nested bool) {
	if live == nil {
		return
	}
	timeout := selectionReadyTimeout
	if nested {
		timeout = selectionNestedReadyTimeout
	}
	live.mu.Lock()
	if live.closed || live.pageReady || live.revealed || live.readyTimer != nil {
		live.mu.Unlock()
		return
	}
	live.readyTimer = time.AfterFunc(timeout, func() {
		selectionRunOnMain(func() { s.selectionReadyTimedOut(live) })
	})
	live.mu.Unlock()
}

func (s *webShell) selectionReadyTimedOut(live *webSelectionSession) {
	if live == nil {
		return
	}
	s.layers.mu.Lock()
	current := s.sel == live
	nested := len(s.layers.parents) > 0
	s.layers.mu.Unlock()
	if !current {
		return
	}
	live.mu.Lock()
	expired := !live.closed && !live.pageReady && !live.revealed
	ms := live.sinceCapture()
	live.mu.Unlock()
	if !expired {
		return
	}
	reason := "ready-timeout"
	if nested {
		reason = "nested-timeout"
	}
	diag.Record("selection-ready-timeout", map[string]any{"ms": ms, "nested": nested})
	s.closeSelectionIf(live, reason)
	s.setStatus("截图准备超时，已收回，可重新按 F1。", true)
}

// armSelectionFirstFrameTimeout 在页面 Ready 真正 Show 之后才开始计时。
// 到点只取消会话（叠截时由 closeSelectionIf 恢复父层），不会解除 cloak。
func (s *webShell) armSelectionFirstFrameTimeout(live *webSelectionSession) {
	if live == nil {
		return
	}
	live.mu.Lock()
	if live.closed || !live.revealed || !live.cloaked || live.frameSeen || live.firstFrameTimer != nil {
		live.mu.Unlock()
		return
	}
	live.firstFrameTimer = time.AfterFunc(selectionFirstFrameTimeout, func() {
		selectionRunOnMain(func() { s.selectionFirstFrameTimedOut(live) })
	})
	live.mu.Unlock()
}

func (s *webShell) selectionFirstFrameTimedOut(live *webSelectionSession) {
	if live == nil {
		return
	}
	s.layers.mu.Lock()
	current := s.sel == live
	s.layers.mu.Unlock()
	if !current {
		return
	}
	live.mu.Lock()
	expired := !live.closed && live.revealed && live.cloaked && !live.frameSeen
	sinceRevealMs := time.Since(live.revealAt).Milliseconds()
	ms := live.sinceCapture()
	live.mu.Unlock()
	if !expired {
		return
	}
	diag.Record("selection-first-frame-timeout", map[string]any{"ms": ms, "sinceRevealMs": sinceRevealMs})
	s.closeSelectionIf(live, "first-frame-timeout")
	s.setStatus("选区页没能显示首帧，已收回，可重新按 F1。", true)
}

// revealSelection 只在真实页面调 selection.Ready 置 pageReady 之后亮出选区窗并抢焦点；
// 重复调用只生效一次。init 结束置的 ready 不是 Show 依据，超时也绝不调用这里。
// 带 cloak 的选区窗 Show 后仍对用户不可见，等页面 FirstFrame 且 DWM 合成过那一帧
// 再解除 cloak，第一次出现时就已经是画好的冻结帧。
func (s *webShell) revealSelection(live *webSelectionSession) {
	if live == nil || s.sel != live {
		return
	}
	if live.disarmEscape != nil {
		live.disarmEscape()
		if live.escapeCanceled() {
			s.closeSelectionIf(live, "cancelled")
			return
		}
	}
	live.mu.Lock()
	if live.revealed || live.closed || !live.pageReady || live.frame == nil || live.win == nil {
		live.mu.Unlock()
		return
	}
	live.revealed = true
	live.revealAt = time.Now()
	timer := live.readyTimer
	live.readyTimer = nil
	cloaked := live.cloaked
	win := live.win
	live.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	if !s.captureParentsAlive() {
		s.closeSelectionIf(live, "nested-parent-lost")
		return
	}
	if cloaked {
		// 兜底：建窗时设过的 cloak 属性若没留住，Show 前再设一次。
		setWindowCloaked(win.NativeHandle(), true)
	}
	win.Show()
	if s.sel != live || win.IsDestroyed() {
		return
	}
	diag.Record("selection-reveal", map[string]any{"cloaked": cloaked, "ms": live.sinceCapture()})
	win.Focus()
	if len(s.layers.parents) > 0 && (!win.IsVisible() || !s.hideCaptureParents(live)) && s.sel == live {
		s.closeSelectionIf(live, "nested-show-failed")
		s.setStatus("窗口没能正确显示，这次叠加截图已收回。", true)
		return
	}
	if cloaked {
		s.armSelectionFirstFrameTimeout(live)
	}
}

// firstFrame 收到页面的可见首帧上报：等 DWM 把这一帧合成过，再解除 cloak。
// 同一次会话只认一次上报；收到后停掉首帧失败退出计时器。
func (s *webShell) firstFrame(live *webSelectionSession) {
	if live == nil || s.sel != live {
		return
	}
	live.mu.Lock()
	if live.closed || !live.cloaked || !live.revealed || live.frameSeen {
		live.mu.Unlock()
		return
	}
	live.frameSeen = true
	timer := live.firstFrameTimer
	live.firstFrameTimer = nil
	sinceMs := time.Since(live.revealAt).Milliseconds()
	totalMs := live.sinceCapture()
	live.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	diag.Record("selection-first-frame", map[string]any{"ms": sinceMs, "totalMs": totalMs})
	go func() {
		waitForDwmComposition()
		liftSelectionCloak(live)
	}()
}

// 测试可替换主线程投递、句柄读取与实际 DWM 调用，核对解除成功的记账而不启动 GUI。
var (
	selectionRunOnMain        = mygo.RunOnMain
	selectionWindowHandle     = func(win *mygo.Window) uintptr { return win.NativeHandle() }
	selectionSetWindowCloaked = setWindowCloaked
)

// liftSelectionCloak 解除选区窗的 DWM cloak；幂等，会话已关或没 cloak 就什么都不做。
func liftSelectionCloak(live *webSelectionSession) {
	if live == nil {
		return
	}
	live.mu.Lock()
	if live.closed || !live.cloaked {
		live.mu.Unlock()
		return
	}
	live.cloaked = false
	win := live.win
	timer := live.firstFrameTimer
	live.firstFrameTimer = nil
	live.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	if win == nil || win.IsDestroyed() {
		return
	}
	selectionRunOnMain(func() {
		live.mu.Lock()
		sameWindow := !live.closed && live.win == win
		live.mu.Unlock()
		if !sameWindow || win.IsDestroyed() {
			return
		}
		ok := selectionSetWindowCloaked(selectionWindowHandle(win), false)
		fields := map[string]any{
			"ms":      time.Since(live.revealAt).Milliseconds(),
			"totalMs": live.sinceCapture(),
		}
		if ok {
			diag.Record("selection-uncloak", fields)
		} else {
			diag.Record("selection-uncloak-failed", fields)
		}
	})
}

// frameCoverColor 取冻结帧的平均色，当作选区窗亮出前那一帧的窗口底色。
// 首帧上屏前会短暂露出这个颜色，用画面自己的平均色就不显眼；纯黑就是那一下黑屏。
func frameCoverColor(frame *desktopFrame) string {
	if frame == nil || frame.Image == nil {
		return "#000000"
	}
	bounds := frame.Image.Bounds()
	const step = 24
	var r, g, b, n int
	for y := bounds.Min.Y; y < bounds.Max.Y; y += step {
		for x := bounds.Min.X; x < bounds.Max.X; x += step {
			cr, cg, cb, _ := frame.Image.At(x, y).RGBA()
			r += int(cr >> 8)
			g += int(cg >> 8)
			b += int(cb >> 8)
			n++
		}
	}
	if n == 0 {
		return "#000000"
	}
	return fmt.Sprintf("#%02x%02x%02x", r/n, g/n, b/n)
}
