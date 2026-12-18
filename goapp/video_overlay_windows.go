package main

import (
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"strconv"
	"syscall"
	"unsafe"

	"github.com/egoist/mygo"
)

// 屏幕叠加层：录制期把光带、点击烟花、滚轮箭头与按键标签画在选区上。
// 窗口建好先不显示；开录才 ShowInactive，鼠标穿透、不抢焦点。
// 显示前用 Win32 WDA_EXCLUDEFROMCAPTURE 把窗口排除出采集并读回确认：
// 没排出去就不显示，避免屏幕上有特效、成片里又叠一份。

const videoOverlayWDAExcludeFromCapture = 0x11

// videoOverlayWindow 是叠加层窗口的最小接口；真实 MyGo 窗口实现它，测试换伪实现。
type videoOverlayWindow interface {
	Page() *mygo.Page
	NativeHandle() uintptr
	ShowInactive()
	Hide()
	IsVisible() bool
	IsDestroyed() bool
	Destroy()
	OnClosed(fn func()) (off func())
}

var (
	videoOverlayUser32      = syscall.NewLazyDLL("user32.dll")
	videoOverlaySetAffinity = videoOverlayUser32.NewProc("SetWindowDisplayAffinity")
	videoOverlayGetAffinity = videoOverlayUser32.NewProc("GetWindowDisplayAffinity")
)

// 这两个调用测试可换掉；生产走真实 user32。
var (
	videoOverlaySetDisplayAffinity = func(hwnd uintptr, affinity uint32) error {
		if err := videoOverlaySetAffinity.Find(); err != nil {
			return err
		}
		if ret, _, callErr := videoOverlaySetAffinity.Call(hwnd, uintptr(affinity)); ret == 0 {
			return fmt.Errorf("设置叠加层采集亲和：%w", callErr)
		}
		return nil
	}
	videoOverlayGetDisplayAffinity = func(hwnd uintptr) (uint32, error) {
		if err := videoOverlayGetAffinity.Find(); err != nil {
			return 0, err
		}
		var got uint32
		if ret, _, callErr := videoOverlayGetAffinity.Call(hwnd, uintptr(unsafe.Pointer(&got))); ret == 0 {
			return 0, fmt.Errorf("读回叠加层采集亲和：%w", callErr)
		}
		return got, nil
	}
)

// excludeVideoOverlayFromCapture 把叠加层排除出屏幕采集，并读回验证。
// 读回不等于 0x11 就报错：此时不显示，录制照常，只是没有屏幕特效。
func excludeVideoOverlayFromCapture(hwnd uintptr) error {
	if hwnd == 0 {
		return errors.New("叠加层窗口句柄为空")
	}
	if err := videoOverlaySetDisplayAffinity(hwnd, videoOverlayWDAExcludeFromCapture); err != nil {
		return err
	}
	got, err := videoOverlayGetDisplayAffinity(hwnd)
	if err != nil {
		return err
	}
	if got != videoOverlayWDAExcludeFromCapture {
		return fmt.Errorf("叠加层采集亲和 = %#x，不是免于采集", got)
	}
	return nil
}

// 窗口创建、定位与显示都留注入点，测试不开真窗。
var (
	newVideoOverlayWindow = func(opts mygo.WindowOptions) (videoOverlayWindow, error) {
		win := mygo.NewWindow(opts)
		if win == nil {
			return nil, errors.New("叠加层窗口创建失败")
		}
		return win, nil
	}
	fitVideoOverlayWindow = fitOverlayWindow
	videoOverlayScaleFor  = func(target image.Rectangle) float64 {
		_, scale, err := queryScrollBarWork(target)
		if err != nil || scale <= 0 {
			return 1
		}
		return scale
	}
	showVideoOverlayWindow    = func(w videoOverlayWindow) { w.ShowInactive() }
	hideVideoOverlayWindow    = func(w videoOverlayWindow) { w.Hide() }
	destroyVideoOverlayWindow = func(w videoOverlayWindow) {
		if w != nil {
			w.Destroy()
		}
	}
)

// videoOverlayURL 给叠加层页面物理原点与物理尺寸（画布按这个开）。
func videoOverlayURL(target image.Rectangle) string {
	return "/renderer/video-overlay.html?x=" + strconv.Itoa(target.Min.X) +
		"&y=" + strconv.Itoa(target.Min.Y) +
		"&w=" + strconv.Itoa(target.Dx()) +
		"&h=" + strconv.Itoa(target.Dy())
}

// openVideoOverlay 建一扇隐藏、透明、鼠标穿透、置顶的叠加层窗，
// 按选区物理矩形定位，并在显示前把它排除出采集。
func (s *webShell) openVideoOverlay(session *videoSession) (videoOverlayWindow, error) {
	if session == nil {
		return nil, errors.New("没有录制会话")
	}
	target := image.Rect(session.rect.X, session.rect.Y, session.rect.X+session.rect.Width, session.rect.Y+session.rect.Height)
	if target.Empty() {
		return nil, errors.New("叠加层物理矩形为空")
	}
	scale := videoOverlayScaleFor(target)
	if scale <= 0 {
		scale = 1
	}
	w := int(math.Round(float64(target.Dx()) / scale))
	h := int(math.Round(float64(target.Dy()) / scale))
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	win, err := newVideoOverlayWindow(mygo.WindowOptions{
		Title:             "截个图 · 录制叠加",
		Width:             w,
		Height:            h,
		X:                 int(math.Round(float64(target.Min.X) / scale)),
		Y:                 int(math.Round(float64(target.Min.Y) / scale)),
		UseContentSize:    true,
		Hidden:            true,
		Frameless:         true,
		Transparent:       true,
		DisableShadow:     true,
		DisableResize:     true,
		DisableMove:       true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		IgnoreMouseEvents: true,
		URL:               videoOverlayURL(target),
		Page: mygo.PageOptions{
			PreloadScript: webVideoPreloadScript,
			DevTools:      mygo.DevToolsEnabled,
		},
	})
	if err != nil {
		return nil, err
	}
	hwnd := win.NativeHandle()
	if hwnd == 0 {
		destroyVideoOverlayWindow(win)
		return nil, errors.New("叠加层窗口句柄为空")
	}
	applyLegacyOverlayStyle(hwnd)
	if err := fitVideoOverlayWindow(hwnd, target); err != nil {
		destroyVideoOverlayWindow(win)
		return nil, fmt.Errorf("叠加层物理定位失败：%w", err)
	}
	if err := excludeVideoOverlayFromCapture(hwnd); err != nil {
		destroyVideoOverlayWindow(win)
		return nil, fmt.Errorf("叠加层排除采集失败：%w", err)
	}
	// 窗口自己关掉（渲染进程没了等）时清掉会话里的引用，别留野指针。
	win.OnClosed(func() {
		session.mu.Lock()
		if session.overlayWin == win {
			session.overlayWin = nil
		}
		session.mu.Unlock()
	})
	return win, nil
}

// showVideoOverlay 只在录制期调用：窗口没建就补建；已经显示就什么都不做。
// 建不起来或显示不出来就记 blocked，不再重试，录制不受影响。
func (s *webShell) showVideoOverlay(session *videoSession) {
	if session == nil {
		return
	}
	// 实验开关：JIEGETU_VIDEO_OVERLAY_OFF=1 时不亮录制叠加层窗（对照黑屏/滚轮卡住用）。
	if os.Getenv("JIEGETU_VIDEO_OVERLAY_OFF") == "1" {
		return
	}
	session.mu.Lock()
	if session.closed || session.overlayBlocked {
		session.mu.Unlock()
		return
	}
	win := session.overlayWin
	session.mu.Unlock()

	if win != nil && win.IsDestroyed() {
		session.mu.Lock()
		if session.overlayWin == win {
			session.overlayWin = nil
		}
		session.mu.Unlock()
		win = nil
	}
	if win == nil {
		created, err := s.openVideoOverlay(session)
		if err != nil {
			session.mu.Lock()
			session.overlayBlocked = true
			session.mu.Unlock()
			return
		}
		session.mu.Lock()
		if session.closed || session.overlayWin != nil {
			session.mu.Unlock()
			destroyVideoOverlayWindow(created)
			return
		}
		session.overlayWin = created
		win = created
		session.mu.Unlock()
	}
	if win.IsVisible() {
		return
	}
	showVideoOverlayWindow(win)
	if !win.IsVisible() {
		session.mu.Lock()
		if session.overlayWin == win {
			session.overlayWin = nil
			session.overlayBlocked = true
		}
		session.mu.Unlock()
		destroyVideoOverlayWindow(win)
		return
	}
	// 叠在后建的遮罩之上（遮罩中间是透的，特效要透出来），浮条再压在两者之上。
	if top, ok := win.(interface{ SetAlwaysOnTop(bool) }); ok {
		top.SetAlwaysOnTop(true)
	}
	if bar := session.indicatorWin; bar != nil && !bar.IsDestroyed() {
		bar.SetAlwaysOnTop(true)
	}
	// 页面在备录阶段不开画布；真要显示了才让它启动逐帧绘制。
	if page := win.Page(); page != nil {
		_, _ = evalOnMain(page, "window.startVideoOverlayEffects?.()")
	}
}

// hideVideoOverlay 暂停、收尾与失败时把叠加层收起来；窗口没显示就什么都不做。
func (s *webShell) hideVideoOverlay(session *videoSession) {
	if session == nil {
		return
	}
	session.mu.Lock()
	win := session.overlayWin
	session.mu.Unlock()
	if win == nil || win.IsDestroyed() || !win.IsVisible() {
		return
	}
	hideVideoOverlayWindow(win)
}

// destroyVideoOverlay 彻底拆掉叠加层：结束、取消、保存与退出都走这里。
func (s *webShell) destroyVideoOverlay(session *videoSession) {
	if session == nil {
		return
	}
	session.mu.Lock()
	win := session.overlayWin
	session.overlayWin = nil
	session.mu.Unlock()
	if win != nil && !win.IsDestroyed() {
		destroyVideoOverlayWindow(win)
	}
}
