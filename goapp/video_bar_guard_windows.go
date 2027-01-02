package main

import (
	"errors"
	"fmt"
	"image"
	"unsafe"

	"github.com/egoist/mygo"
)

// 录制浮条防入镜策略（只限 Go 版视频浮条；叠加层、GIF、长图保护不变）：
// 浮条禁阴影、固定不可移动缩放最大化，并尽量仍摆在选区外。
// 只有 Windows 里读到的可见浮条实际物理外框与选区 ROI 留出安全间隙时，才不设
// WDA_EXCLUDEFROMCAPTURE（正常在选区外时 UU 远程不再被多余排除）；位置不明、贴边/相交、
// 全屏没空间一律保留原「设 WDA + 读回校验，失败不开录」；录起来后被系统移位/缩放带进
// ROI 时只单向补设 WDA，补不上就安全停止。诊断只记策略原因，不写位置。

// errVideoBarGuard 与原提示一致：无法确认浮条不会入镜时不开始录制。
var errVideoBarGuard = errors.New("无法确认录制浮条不会入镜，录制未开始")

// videoBarGuardMargin 是安全分离要求的物理像素间隙。
// 浮条窗已关阴影（DisableShadow），视觉像素不出 GetWindowRect，2px 只吸收 DPI/圆角取整。
const videoBarGuardMargin = 2

// 测试可替换：读可见浮条的实际物理外框、补设 WDA 排除采集、取窗口句柄。
var (
	videoBarOuterBounds  = readVideoBarOuterBounds
	videoBarProtect      = excludeVideoOverlayFromCapture
	videoBarWindowHandle = func(win *mygo.Window) uintptr {
		if win == nil || win.IsDestroyed() {
			return 0
		}
		return win.NativeHandle()
	}
)

// readVideoBarOuterBounds 读可见浮条的 Win32 实际物理外框（GetWindowRect）；
// 用 withLocalWindowPixels 确保在 Per-Monitor V2 的物理像素坐标里读取，
// 同时用 Win32 IsWindowVisible 确认浮条真的可见。
func readVideoBarOuterBounds(win *mygo.Window) (image.Rectangle, error) {
	if win == nil || win.IsDestroyed() {
		return image.Rectangle{}, errors.New("录制浮条不可见")
	}
	hwnd := videoBarWindowHandle(win)
	if hwnd == 0 {
		return image.Rectangle{}, errors.New("录制浮条句柄为空")
	}
	var outer image.Rectangle
	if err := withLocalWindowPixels(hwnd, func() error {
		if visible, _, _ := overlayIsVisible.Call(hwnd); visible == 0 {
			return errors.New("录制浮条不可见")
		}
		var r monitorRect
		if ok, _, callErr := getOverlayWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 {
			return fmt.Errorf("读取录制浮条外框：%w", callErr)
		}
		outer = monitorRectImage(r)
		if outer.Empty() {
			return errors.New("录制浮条外框为空")
		}
		return nil
	}); err != nil {
		return image.Rectangle{}, err
	}
	return outer, nil
}

// videoBarROI 是录制采样的真实 ROI（session.rect，物理像素）。
func videoBarROI(session *videoSession) image.Rectangle {
	if session == nil {
		return image.Rectangle{}
	}
	r := session.rect
	return image.Rect(r.X, r.Y, r.X+r.Width, r.Y+r.Height)
}

// videoBarSafelyOutsideROI 判断浮条物理外框与 ROI 是否安全分离：
// 外框向外扩 videoBarGuardMargin 后不与 ROI 相交。贴边（0 间隙）与相交都不算安全。
func videoBarSafelyOutsideROI(outer, roi image.Rectangle) bool {
	if outer.Empty() || roi.Empty() {
		return false
	}
	return !outer.Inset(-videoBarGuardMargin).Overlaps(roi)
}

// videoBarGuardPolicy 给不加位置数值的策略结论：outside-roi / overlap / unknown。
func videoBarGuardPolicy(session *videoSession, win *mygo.Window) string {
	if win == nil {
		return "unknown"
	}
	outer, err := videoBarOuterBounds(win)
	if err != nil {
		return "unknown"
	}
	if !videoBarSafelyOutsideROI(outer, videoBarROI(session)) {
		return "overlap"
	}
	return "outside-roi"
}

// prepareVideoBarGuard 在开录前决定浮条要不要设 WDA：
// outside-roi → 不设；unknown/overlap → 保留原来的 excludeVideoOverlayFromCapture
// 并读回校验，失败不开录。
func (s *webShell) prepareVideoBarGuard(session *videoSession, win *mygo.Window) error {
	if session == nil {
		return errVideoBarGuard
	}
	policy := videoBarGuardPolicy(session, win)
	if policy == "outside-roi" {
		diag.Record("video-bar-guard", map[string]any{"stage": "start", "policy": policy})
		return nil
	}
	if win == nil {
		diag.Record("video-bar-guard", map[string]any{"stage": "start", "policy": policy, "result": "refused"})
		return errVideoBarGuard
	}
	if err := videoBarProtect(videoBarWindowHandle(win)); err != nil {
		diag.Record("video-bar-guard", map[string]any{"stage": "start", "policy": policy, "result": "protect-failed"})
		return errVideoBarGuard
	}
	session.mu.Lock()
	session.barProtected = true
	session.mu.Unlock()
	diag.Record("video-bar-guard", map[string]any{"stage": "start", "policy": policy, "result": "protected"})
	return nil
}

// videoBarBoundsWatcher 是浮条窗的移位/缩放事件源；*mygo.Window 实现，测试可用假窗。
type videoBarBoundsWatcher interface {
	OnMove(func()) func()
	OnResize(func()) func()
}

// watchVideoBarShift 挂系统移位/缩放重核验（事件驱动，不加轮询），返回解绑函数。
func watchVideoBarShift(win videoBarBoundsWatcher, onShift func()) []func() {
	if win == nil || onShift == nil {
		return nil
	}
	return []func(){win.OnMove(onShift), win.OnResize(onShift)}
}

// watchVideoBarBounds 给录制浮条挂移位/缩放监听；解绑函数存会话，交接或收尾时摘掉。
func (s *webShell) watchVideoBarBounds(session *videoSession, win *mygo.Window) {
	if session == nil || win == nil {
		return
	}
	offs := watchVideoBarShift(win, func() { s.recheckVideoBarGuard(session) })
	session.mu.Lock()
	session.barWatchOff = append(session.barWatchOff, offs...)
	session.mu.Unlock()
}

// unwatchVideoBarBounds 摘掉浮条移位/缩放监听；可重复调用。
func (s *webShell) unwatchVideoBarBounds(session *videoSession) {
	if session == nil {
		return
	}
	session.mu.Lock()
	offs := session.barWatchOff
	session.barWatchOff = nil
	session.mu.Unlock()
	for _, off := range offs {
		if off != nil {
			off()
		}
	}
}

// recheckVideoBarGuard 在系统移位/缩放后重新核验：仍在安全距离就只记策略；
// 不安全且还没补过 WDA 就单向补设（补后不撤）；补不上就安全停止录制。
// 只对仍是当前会话且仍在采集相位的浮条生效，编辑交接（editing/s.video 已换）与收尾不碰。
func (s *webShell) recheckVideoBarGuard(session *videoSession) {
	if session == nil || s.video != session {
		return
	}
	session.mu.Lock()
	win := session.indicatorWin
	active := !session.closed &&
		(session.mode == "starting" || session.mode == "recording" || session.mode == "paused")
	protected := session.barProtected
	session.mu.Unlock()
	if !active || protected || win == nil || win.IsDestroyed() {
		return
	}
	policy := videoBarGuardPolicy(session, win)
	if policy == "outside-roi" {
		diag.Record("video-bar-guard", map[string]any{"stage": "shift", "policy": policy})
		return
	}
	if err := videoBarProtect(videoBarWindowHandle(win)); err != nil {
		diag.Record("video-bar-guard", map[string]any{"stage": "shift", "policy": policy, "result": "protect-failed"})
		s.safeStopVideoBar(session)
		return
	}
	session.mu.Lock()
	session.barProtected = true
	session.mu.Unlock()
	diag.Record("video-bar-guard", map[string]any{"stage": "shift", "policy": policy, "result": "protected"})
}

// safeStopVideoBar 是补保护失败时的安全停止：不取消不退出；
// 已开录/暂停走原视频 stop（录制页照常收尾），还没开录（starting）按失败收起。
// 托盘右键菜单的「停止录制」仍是录制中的兜底停止入口。
func (s *webShell) safeStopVideoBar(session *videoSession) {
	if session == nil || s.video != session {
		return
	}
	session.mu.Lock()
	closed, mode := session.closed, session.mode
	session.mu.Unlock()
	if closed {
		return
	}
	switch mode {
	case "recording", "paused":
		_, _ = (&videoService{shell: s}).Action("stop", nil)
	case "starting":
		(&videoService{shell: s}).markFailed(session, "录制浮条无法确认不入镜，录制已停止")
	}
}
