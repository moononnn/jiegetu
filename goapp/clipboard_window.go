package main

import (
	_ "embed"
	"errors"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// 剪贴板历史窗：单窗、按需创建。页面只拿窄接口，窗口 token 由主进程发，
// 关窗先问页面（预览开着就只关预览），回执超时再安全收起。

//go:embed webclipboard.js
var webClipboardPreloadScript string

var (
	clipStateEvent        = mygo.NewEvent[clipState]("clip:state")
	clipTokenEvent        = mygo.NewEvent[string]("clip:token")
	clipShownEvent        = mygo.NewEvent[struct{}]("clip:shown")
	clipHiddenEvent       = mygo.NewEvent[int64]("clip:hidden")
	clipCloseRequestEvent = mygo.NewEvent[int64]("clip:close-request")
)

const clipCloseAckTimeout = 320 * time.Millisecond

const clipReleaseDelay = 12 * time.Second

type clipboardTimer interface {
	Stop() bool
}

// 测试里替换这个注入点，不真的等 12 秒。
var clipReleaseAfterFunc = func(d time.Duration, fn func()) clipboardTimer {
	return time.AfterFunc(d, fn)
}

// clipboardWindowApi 是窗口要用到的原生操作；测试里换成假的，不真建 WebView2。
type clipboardWindowApi interface {
	Show()
	Hide()
	Focus()
	IsMinimized() bool
	Restore()
	IsVisible() bool
	IsDestroyed() bool
	Destroy()
	Update(func())
	Page() *mygo.Page
}

type clipPendingClose struct {
	id    int64
	timer *time.Timer
}

type clipboardWindow struct {
	shell *webShell
	svc   *clipboardService
	api   clipboardWindowApi

	mu            sync.Mutex
	token         string
	ready         bool
	hidden        bool
	disposed      bool
	closeSeq      int64
	pendingClose  *clipPendingClose
	visibility    int64
	releaseTimer  clipboardTimer
	releaseSeq    int64
	resume        *clipResume
	pendingResume *clipResume
}

func isNativeClipboardWindow(api clipboardWindowApi) bool {
	_, native := api.(*mygo.Window)
	return native
}

// openClipboardHistory 打开（或重新呼出）剪贴板历史窗。
func (s *webShell) openClipboardHistory() error {
	return s.clipboard().openWindow()
}

func (svc *clipboardService) openWindow() error {
	// 记下呼出前的前台窗口，供「粘贴」把焦点还回去。
	if svc.shell != nil {
		svc.shell.rememberClipboardTarget()
	}
	if win := svc.window(); win != nil {
		err := win.show()
		if err == nil && isNativeClipboardWindow(win.api) {
			diag.Record("clipboard-window-reopen", nil)
		}
		return err
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           "截个图 · 剪贴板",
		Width:           760,
		Height:          640,
		MinWidth:        560,
		MinHeight:       460,
		Frameless:       true,
		BackgroundColor: "light-dark(#fbf8f2, #17231f)",
		URL:             "/renderer/clipboard-history.html",
		Page: mygo.PageOptions{
			PreloadScript: webClipboardPreloadScript,
			DevTools:      mygo.DevToolsEnabled,
		},
	})
	if win == nil {
		return errors.New("剪贴板窗口创建失败")
	}
	token := svc.resetToken()
	cw := &clipboardWindow{shell: svc.shell, svc: svc, api: win, token: token}
	svc.setWindow(cw)
	win.OnClose(func(e *mygo.CloseEvent) { cw.onClose(e) })
	win.OnClosed(func() { cw.onClosed() })
	if page := win.Page(); page != nil {
		page.OnDOMReady(func() { cw.onReady() })
	}
	win.Show()
	if isNativeClipboardWindow(cw.api) {
		diag.Record("clipboard-window-create", nil)
	}
	cw.emitToken()
	cw.emitShown()
	cw.pushState()
	return nil
}

func (cw *clipboardWindow) page() *mygo.Page {
	if cw == nil || cw.api == nil {
		return nil
	}
	return cw.api.Page()
}

func (cw *clipboardWindow) onReady() {
	cw.mu.Lock()
	if cw.disposed {
		cw.mu.Unlock()
		return
	}
	cw.ready = true
	hidden, visibility := cw.hidden, cw.visibility
	cw.mu.Unlock()
	cw.emitToken()
	// 快速打开又收起时，页面可能错过第一次隐藏通知。
	if hidden {
		cw.emitHidden(visibility)
		return
	}
	cw.emitShown()
	cw.pushState()
}

func (cw *clipboardWindow) isReady() bool {
	if cw == nil {
		return false
	}
	cw.mu.Lock()
	ready := cw.ready && !cw.disposed && cw.api != nil
	api := cw.api
	cw.mu.Unlock()
	if !ready {
		return false
	}
	return !api.IsDestroyed()
}

func (cw *clipboardWindow) statePushAllowed() bool {
	cw.mu.Lock()
	defer cw.mu.Unlock()
	return !cw.hidden && !cw.disposed
}

func (cw *clipboardWindow) pushState() {
	if cw == nil {
		return
	}
	// 隐藏后后台的相位与历史推送没有意义，等 show 时再统一推一次。
	if !cw.statePushAllowed() {
		return
	}
	page := cw.page()
	if page == nil {
		return
	}
	_ = clipStateEvent.EmitPage(page, cw.svc.state())
}

func (cw *clipboardWindow) emitToken() {
	page := cw.page()
	if page == nil {
		return
	}
	cw.mu.Lock()
	token := cw.token
	cw.mu.Unlock()
	_ = clipTokenEvent.EmitPage(page, token)
}

func (cw *clipboardWindow) emitShown() {
	page := cw.page()
	if page == nil {
		return
	}
	_ = clipShownEvent.EmitPage(page, struct{}{})
}

func (cw *clipboardWindow) emitHidden(visibility int64) {
	page := cw.page()
	if page == nil {
		return
	}
	_ = clipHiddenEvent.EmitPage(page, visibility)
}

func (cw *clipboardWindow) show() error {
	cw.mu.Lock()
	if cw.disposed || cw.api == nil {
		cw.mu.Unlock()
		return errors.New("剪贴板窗口已关闭")
	}
	cw.clearPendingClose()
	cw.clearReleaseTimer()
	cw.visibility++
	cw.hidden = false
	api := cw.api
	cw.mu.Unlock()

	if api.IsMinimized() {
		api.Restore()
	}
	if !api.IsVisible() {
		api.Show()
	}
	api.Focus()
	cw.emitToken()
	cw.emitShown()
	cw.pushState()
	return nil
}

func (cw *clipboardWindow) hide() error {
	cw.mu.Lock()
	if cw.disposed || cw.api == nil {
		cw.mu.Unlock()
		return errors.New("剪贴板窗口已关闭")
	}
	cw.clearPendingClose()
	cw.clearReleaseTimer()
	cw.visibility++
	visibility := cw.visibility
	cw.hidden = true
	api := cw.api
	cw.mu.Unlock()

	api.Hide()
	if isNativeClipboardWindow(api) {
		diag.Record("clipboard-window-hide", map[string]any{"visibility": visibility})
	}
	cw.emitHidden(visibility)
	return nil
}

// releaseHidden 收页面回执：只有当前隐藏窗口、同代次且没有待关闭请求时才
// 安排 12 秒后的回收；重复隐藏、重开或关闭都会取消它。
func (cw *clipboardWindow) releaseHidden(visibility int64, resume *clipResume) {
	cw.mu.Lock()
	if !cw.canRelease(visibility) || cw.releaseTimer != nil {
		cw.mu.Unlock()
		return
	}
	api, seq := cw.api, cw.releaseSeq
	cw.pendingResume = cloneClipResume(resume)
	cw.releaseTimer = clipReleaseAfterFunc(clipReleaseDelay, func() {
		cw.mu.Lock()
		valid := seq == cw.releaseSeq && cw.canRelease(visibility)
		cw.mu.Unlock()
		if valid {
			api.Update(func() { cw.destroyReleased(api, visibility, seq) })
		}
	})
	native := isNativeClipboardWindow(api)
	cw.mu.Unlock()
	if native {
		diag.Record("clipboard-release-arranged", map[string]any{"visibility": visibility, "resume": resume != nil})
	}
}

// noteReleaseKeep 只记录前端告知的本次保留原因，不安排销毁也不占住代次。
func (cw *clipboardWindow) noteReleaseKeep(visibility int64, keep string) {
	cw.mu.Lock()
	matched := !cw.disposed && cw.api != nil && cw.hidden && cw.visibility == visibility && cw.pendingClose == nil
	api := cw.api
	cw.mu.Unlock()
	if matched && isNativeClipboardWindow(api) {
		diag.Record("clipboard-release-keep", map[string]any{"reason": keep})
	}
}

// canRelease 只在持锁时检查会话；原生窗口状态另在主线程核对。
func (cw *clipboardWindow) canRelease(visibility int64) bool {
	return !cw.disposed && cw.api != nil && cw.hidden && cw.visibility == visibility && cw.pendingClose == nil
}

func (cw *clipboardWindow) destroyReleased(api clipboardWindowApi, visibility, seq int64) {
	native := isNativeClipboardWindow(api)
	skip := func(reason string) {
		if native {
			diag.Record("clipboard-release-skip", map[string]any{"visibility": visibility, "reason": reason})
		}
	}
	if api.IsDestroyed() {
		skip("destroyed")
		return
	}
	if api.IsVisible() {
		skip("visible")
		return
	}
	if cw.svc != nil && cw.svc.window() != cw {
		skip("stale-window")
		return
	}
	cw.mu.Lock()
	if seq != cw.releaseSeq || cw.api != api || !cw.canRelease(visibility) {
		cw.mu.Unlock()
		skip("stale")
		return
	}
	handoff := cloneClipResume(cw.pendingResume)
	cw.disposed = true
	cw.ready = false
	cw.clearReleaseTimer()
	cw.mu.Unlock()
	api.Destroy()
	if cw.svc != nil {
		cw.svc.handoffResume(cw, handoff)
	}
	if native {
		diag.Record("clipboard-idle-release", nil)
	}
	if cw.svc != nil {
		cw.svc.clearWindow(cw)
	}
}

// onClose 先拦下关闭，问页面是只关预览还是收起窗口；没回执就超时收起。
func (cw *clipboardWindow) onClose(e *mygo.CloseEvent) {
	e.PreventDefault()
	cw.mu.Lock()
	if cw.disposed || cw.api == nil {
		cw.mu.Unlock()
		return
	}
	cw.clearPendingClose()
	cw.clearReleaseTimer()
	cw.closeSeq++
	id := cw.closeSeq
	cw.pendingClose = &clipPendingClose{id: id}
	api := cw.api
	cw.mu.Unlock()

	sent := false
	if page := cw.pageFrom(api); page != nil {
		if clipCloseRequestEvent.EmitPage(page, id) == nil {
			sent = true
		}
	}
	if !sent {
		_ = cw.hide()
		return
	}
	timer := time.AfterFunc(clipCloseAckTimeout, func() {
		cw.mu.Lock()
		if cw.pendingClose == nil || cw.pendingClose.id != id {
			cw.mu.Unlock()
			return
		}
		cw.pendingClose = nil
		cw.mu.Unlock()
		_ = cw.hide()
	})
	cw.mu.Lock()
	if cw.pendingClose != nil && cw.pendingClose.id == id {
		cw.pendingClose.timer = timer
	}
	cw.mu.Unlock()
}

// ackClose 收页面回执：hide 才真收起，stay 只是预览已关、窗口留着。
func (cw *clipboardWindow) ackClose(id int64, action string) bool {
	cw.mu.Lock()
	pending := cw.pendingClose
	if pending == nil || pending.id != id {
		cw.mu.Unlock()
		return false
	}
	cw.pendingClose = nil
	if pending.timer != nil {
		pending.timer.Stop()
	}
	cw.mu.Unlock()
	if action == "hide" {
		_ = cw.hide()
	}
	return true
}

func (cw *clipboardWindow) onClosed() {
	cw.mu.Lock()
	cw.clearPendingClose()
	cw.clearReleaseTimer()
	cw.ready = false
	cw.disposed = true
	cw.mu.Unlock()
	if cw.svc != nil {
		cw.svc.clearWindow(cw)
	}
}

func (cw *clipboardWindow) pageFrom(api clipboardWindowApi) *mygo.Page {
	if api == nil {
		return nil
	}
	return api.Page()
}

// clearPendingClose 必须在持锁时调用。
func (cw *clipboardWindow) clearPendingClose() {
	if cw.pendingClose == nil {
		return
	}
	if cw.pendingClose.timer != nil {
		cw.pendingClose.timer.Stop()
	}
	cw.pendingClose = nil
}

// clearReleaseTimer 必须在持锁时调用。
func (cw *clipboardWindow) clearReleaseTimer() {
	if cw.releaseTimer != nil {
		cw.releaseTimer.Stop()
		cw.releaseTimer = nil
	}
	cw.pendingResume = nil
	cw.releaseSeq++
}
