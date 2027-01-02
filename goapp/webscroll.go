package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// 长截图（WebView2 版）：页面自己算匹配，Go 只提供三样东西——
// 一帧一帧的原生截图、选区外的浮条、以及选区外遮罩。
// 滚轮与右键取消交给 gdi-capture.exe 的子命令，和原版一致。

const (
	scrollBarTitle       = "长截图"
	scrollFrameInterval  = 50 * time.Millisecond
	scrollPreviewMaxW    = 1000
	scrollPreviewMaxH    = 800
	scrollSampleMaxBytes = 64 * 1024 * 1024
	// 启动长截图时等选区页 startScrollCapture() 的最长时限；页面答应了却没动静不能一直挂着。
	scrollStartTimeout = 20 * time.Second

	// 浮条进度负载的边界，对齐原版 main/scrolling.cjs 的预览与参照限制。
	scrollMaxHeight          = 30_000
	scrollReferenceMaxW      = 960
	scrollReferenceMaxH      = 320
	scrollReferenceMaxData   = 2_000_000
	scrollBarPreviewMaxW     = 240
	scrollBarPreviewMaxH     = 480
	scrollBarPreviewMaxData  = 1_000_000
	scrollProgressMessageMax = 200
	pngDataURLPrefix         = "data:image/png;base64,"

	// 本轮长截图的两颗全局键，和原版一致：Esc 完成、Ctrl+Alt+Esc 取消。
	scrollFinishAccelerator = "Escape"
	scrollCancelAccelerator = "Ctrl+Alt+Escape"
	scrollFinishDescription = "长截图 · 完成"
	scrollCancelDescription = "长截图 · 取消"
)

// webScrollDisplays 是物理屏枚举的测试注入点；生产走 physicalDisplayRects。
var webScrollDisplays = physicalDisplayRects
var webScrollWork = queryScrollBarWork

type webScrollSession struct {
	token  string
	pixels frameRect // 帧内物理像素矩形（长图区域）
	frame  frameRect // 冻结帧的物理范围
	source *ScrollSource

	bar          *mygo.Window
	mask         *mygo.Window
	protectedBar bool // 浮条压在选区上，必须已排除出采集

	wheelInput  io.WriteCloser
	cancelInput io.WriteCloser

	previewPending bool
	long           *image.NRGBA // 拼好的长图
	ready          bool
	paused         bool

	lastStatus scrollBarStatus // 本轮浮条最近一次可信状态

	screens []image.Rectangle // 本轮冻结的物理拓扑；会话中变化即安全中止
	owner   image.Rectangle
	work    image.Rectangle
	roi     image.Rectangle
	scale   float64
	keys    *scrollKeyController // 本轮全局键；只卸自己注册成功的键

	mu     sync.Mutex
	closed bool
}

// scrollKeyController 持有本轮注册成功的全局键；只卸自己那两颗，不碰别人的键。
type scrollKeyController struct {
	finish string
	cancel string
	once   sync.Once
}

func (c *scrollKeyController) cleanup() {
	if c == nil {
		return
	}
	c.once.Do(func() {
		if c.finish != "" {
			unregisterGlobalShortcut(c.finish)
		}
		if c.cancel != "" {
			unregisterGlobalShortcut(c.cancel)
		}
	})
}

// registerScrollKeys 在会话窗口就绪后注册本轮全局键。隔离自检不抢键；
// 单颗键被占用只记这颗没注册上，另一颗照常用，退出时只卸自己注册成功的键。
func (s *webShell) registerScrollKeys(session *webScrollSession) {
	if isolateProfile || session == nil {
		return
	}
	ctl := &scrollKeyController{}
	if err := registerGlobalShortcut(scrollFinishAccelerator, mygo.GlobalShortcutOptions{Description: scrollFinishDescription}, func() {
		_ = s.finishScrollSession(session)
	}); err == nil {
		ctl.finish = scrollFinishAccelerator
	}
	if err := registerGlobalShortcut(scrollCancelAccelerator, mygo.GlobalShortcutOptions{Description: scrollCancelDescription}, func() {
		s.abortScrollSession(session, "hotkey-cancel")
	}); err == nil {
		ctl.cancel = scrollCancelAccelerator
	}
	session.keys = ctl
}

// scrollConfigPayload 是页面要的采样配置。
type scrollConfigPayload struct {
	Token  string    `json:"token"`
	Pixels frameRect `json:"pixels"`
	Frame  frameRect `json:"frame"`
}

// nativeFramePayload 是一帧原始像素；data 走 base64，页面还原成 Uint8Array。
type nativeFramePayload struct {
	Fresh  bool   `json:"fresh"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Data   string `json:"data,omitempty"`
}

// scrollBarStatus 是浮条页面认的状态字段；只放页面真正会用的有界字段。
type scrollBarStatus struct {
	Height    int                 `json:"height"`
	Added     int                 `json:"added,omitempty"`
	Message   string              `json:"message"`
	CanFinish bool                `json:"canFinish"`
	Reference *scrollBarReference `json:"reference,omitempty"`
	Preview   *scrollBarPreview   `json:"preview,omitempty"`
	Viewport  *scrollBarViewport  `json:"viewport,omitempty"`
}

// scrollBarReference 是底部局部参照，限 960×320 的有界 PNG。
type scrollBarReference struct {
	DataURL string `json:"dataUrl"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
}

// scrollBarPreview 是整张长图的缩略预览，限 240×480，sourceHeight 绑定本帧高度。
type scrollBarPreview struct {
	DataURL      string `json:"dataUrl"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	SourceHeight int    `json:"sourceHeight"`
}

// scrollBarViewport 是当前位置框在成图坐标里的位置。
type scrollBarViewport struct {
	Top     int  `json:"top"`
	Height  int  `json:"height"`
	Matched bool `json:"matched"`
}

// previewImagePayload 是原图预览回包，形状对齐 selection.js 的 result。
type previewImagePayload struct {
	DataURL string `json:"dataUrl"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
}

var (
	scrollBarStatusEvent   = mygo.NewEvent[scrollBarStatus]("scroll-bar:status")
	scrollCompleteEvent    = mygo.NewEvent[scrollCompletePayload]("shot:scroll-complete")
	scrollAbortEvent       = mygo.NewEvent[string]("shot:scroll-abort")
	scrollStopEvent        = mygo.NewEvent[string]("shot:scroll-stop")
	scrollBarPreloadScript string
)

// scrollCompletePayload 是长图结果交回选区页的形状。
type scrollCompletePayload struct {
	OK      bool   `json:"ok"`
	Token   string `json:"token,omitempty"`
	Warning string `json:"warning,omitempty"`
	Preview string `json:"preview,omitempty"`
	Width   int    `json:"width,omitempty"`
	Height  int    `json:"height,omitempty"`
	Message string `json:"message,omitempty"`
}

// —— 选区页调用的入口 ——

// resolveWebScrollRegion 把冻结帧局部选区换算成物理 ROI 与所属屏，
// 同屏约束、48×96 最小框与像素上限全部复用 resolveScrollRegion。
func resolveWebScrollRegion(frame *desktopFrame, local image.Rectangle, current []image.Rectangle) (image.Rectangle, image.Rectangle, error) {
	return resolveScrollRegion(frame.Bounds, frame.Screens, current, local)
}

// frameLocalROI 把物理绝对 ROI 换回冻结帧局部坐标；负原点屏靠减 Min 对齐。
func frameLocalROI(bounds, roi image.Rectangle) image.Rectangle {
	return image.Rect(roi.Min.X-bounds.Min.X, roi.Min.Y-bounds.Min.Y,
		roi.Max.X-bounds.Min.X, roi.Max.Y-bounds.Min.Y)
}

// topologyChanged 重新枚举物理屏；没有冻结基准时不算变化。
// 枚举失败也当变化：无法确认安全就中止，不带着旧几何继续拼。
func (s *webScrollSession) topologyChanged() bool {
	if len(s.screens) == 0 {
		return false
	}
	current, err := webScrollDisplays()
	if err != nil || !sameDesktopTopology(s.screens, current) {
		return true
	}
	if s.owner.Empty() {
		return false
	}
	work, scale, err := webScrollWork(s.owner)
	return err != nil || work != s.work || scale != s.scale
}

// barSafetyError 复核浮条位置与采集排除：普通浮条必须仍在选区外，
// 受保护浮条允许压选区，但必须仍在工作区内且排除仍成立。
// 浮条不在（或已销毁）时只有普通无浮条模式还能收帧：受保护浮条压在选区上，
// 它一消失就没有“未污染”的保证（对齐原版 barCaptureSafe 的 `return !scroll.protectedBar`）。
// 返回 nil 才允许接收这一帧；失败一律走既有采样中止路径。
func (s *webScrollSession) barSafetyError() error {
	if s.bar == nil || s.bar.IsDestroyed() {
		if s.protectedBar {
			return errors.New("受保护浮条已不在")
		}
		return nil
	}
	return scrollBarFrameSafe(s.bar.NativeHandle(), s.protectedBar, s.work, s.roi)
}

// BeginScroll 由选区页在选区内滚轮时调用：CSS 像素矩形换回物理像素，
// 收起选区窗、起遮罩与浮条，并让页面自己跑采集循环。
func (svc *selectionService) BeginScroll(rect frameRect, innerW, innerH float64) (bool, error) {
	shell := svc.shell
	live := shell.sel
	if live == nil {
		return false, errors.New("这一轮截图已经结束")
	}
	live.mu.Lock()
	frame, win, closed := live.frame, live.win, live.closed
	live.mu.Unlock()
	if closed || frame == nil {
		return false, errors.New("这一轮截图已经结束")
	}
	if shell.scroll != nil {
		return false, errors.New("长截图仍在进行")
	}
	pixels, err := selectionToPixels(rect, innerW, innerH, frame)
	if err != nil {
		return false, err
	}
	current, err := webScrollDisplays()
	if err != nil {
		return false, fmt.Errorf("读不到显示器配置：%w", err)
	}
	roi, owner, err := resolveWebScrollRegion(frame, pixels, current)
	if err != nil {
		return false, err
	}
	frameBounds := frame.Bounds
	// 会话内的 pixels 是冻结帧局部坐标；ROI 是物理绝对坐标。两者都要给对了，
	// 负原点屏才不会把采样和浮条放到错误位置。
	pixels = frameLocalROI(frameBounds, roi)
	if pixels.Dx()*pixels.Dy()*4 > scrollSampleMaxBytes {
		return false, errors.New("选区太大，长截图放不下")
	}
	work, scale, err := webScrollWork(owner)
	if err != nil {
		return false, fmt.Errorf("读不到浮条位置：%w", err)
	}
	// 选区外放不下就退到受保护浮条；连它都放不下才无浮条。
	placement := planScrollBar(work, roi, scale)
	noBar := placement.Rect.Empty()
	if noBar {
		if isolateProfile || win == nil {
			return false, errors.New("选区外放不下浮条")
		}
		if !confirmNoScrollBar(win, false) {
			return false, nil
		}
		if shell.sel != live || shell.scroll != nil {
			return false, errors.New("这一轮截图已经变化，请重新启动长截图")
		}
	}
	helper, err := shell.gdiHelperPath()
	if err != nil {
		return false, err
	}
	source, err := OpenScrollSource(context.Background(), helper, roi)
	if err != nil {
		return false, err
	}
	session := &webScrollSession{
		token:        newLeaseToken(),
		pixels:       rectToFrameRect(pixels),
		frame:        rectToFrameRect(frameBounds),
		screens:      slices.Clone(current),
		owner:        owner,
		work:         work,
		roi:          roi,
		scale:        scale,
		source:       source,
		protectedBar: placement.Protected,
	}
	shell.scroll = session
	live.rememberViewport(innerW, innerH)
	if win != nil {
		win.Hide()
	}
	if err := shell.openScrollMask(session, scale); err != nil {
		shell.closeScroll("mask-failed")
		if win != nil {
			win.Show()
		}
		return false, err
	}
	if !noBar {
		if err := shell.openScrollBar(session, placement, work, roi, scale); err != nil {
			if !placement.Protected {
				shell.closeScroll("bar-failed")
				shell.restoreSelectionWindow()
				return false, err
			}
			// 受保护浮条建不起来或保护确认不了：不显示未受保护的浮条。
			// 先把整块遮罩收掉、把选框露回来再问：模态框不能压在置顶遮罩下面。
			session.protectedBar = false
			shell.dropScrollMask(session)
			if win != nil {
				win.Show()
			}
			fallback := !isolateProfile && win != nil && confirmNoScrollBar(win, true)
			if !fallback {
				if shell.scroll == session {
					shell.closeScroll("protected-bar-unavailable")
					shell.restoreSelectionWindow()
				}
				return false, nil
			}
			if shell.sel != live || shell.scroll != session {
				if shell.scroll == session {
					shell.closeScroll("protected-bar-unavailable")
				}
				return false, errors.New("这一轮截图已经变化，请重新启动长截图")
			}
			if win != nil {
				win.Hide()
			}
			if err := shell.openScrollMask(session, scale); err != nil {
				shell.closeScroll("mask-failed")
				shell.restoreSelectionWindow()
				return false, err
			}
			noBar = true
		}
	}
	shell.registerScrollKeys(session)
	if !scrollKeysSufficient(noBar, session.protectedBar, session.keys) {
		shell.closeScroll("no-bar-hotkeys-unavailable")
		shell.restoreSelectionWindow()
		return false, errors.New("全屏长截图快捷键未能注册，已保留选框，请释放 Esc 和 Ctrl+Alt+Esc 后重试")
	}
	shell.startScrollBridges(session, roi, live.foreground)
	barMode := "outside"
	if noBar {
		barMode = "none"
	} else if session.protectedBar {
		barMode = "protected"
	}
	diag.Record("scroll-start", map[string]any{"width": pixels.Dx(), "height": pixels.Dy(), "bar": barMode})
	if win != nil {
		ctx, cancel := context.WithTimeout(context.Background(), scrollStartTimeout)
		_, err := win.Page().EvalContext(ctx, "window.startScrollCapture()")
		cancel()
		if err != nil {
			shell.abortScrollSession(session, "start-failed")
			if errors.Is(err, context.DeadlineExceeded) {
				return false, errors.New("长截图启动超时，请重新框选重试")
			}
			return false, fmt.Errorf("长截图没能开始：%w", err)
		}
		// 启动途中被取消（右键、Ctrl+Alt+Esc、拓扑变化等）时如实回“没有开始”：
		// 选区页据此把提交锁还回去，不能停在「正在开启长截图」上。
		if shell.scroll != session {
			return false, nil
		}
	}
	return true, nil
}

// ScrollConfig 交出本轮长截图的像素范围与帧尺寸。
func (svc *selectionService) ScrollConfig() (scrollConfigPayload, error) {
	session := svc.shell.scroll
	if session == nil {
		return scrollConfigPayload{}, errors.New("没有进行中的长截图")
	}
	return scrollConfigPayload{Token: session.token, Pixels: session.pixels, Frame: session.frame}, nil
}

// NativeFrame 采一帧长图区域的原生像素。
func (svc *selectionService) NativeFrame(token string) (nativeFramePayload, error) {
	shell := svc.shell
	session := shell.scroll
	if session == nil || session.token != token {
		return nativeFramePayload{}, errors.New("长截图已失效")
	}
	if session.topologyChanged() {
		shell.abortScrollSession(session, "display-changed")
		return nativeFramePayload{}, errors.New("显示器配置已变化，长截图已中止")
	}
	if err := session.barSafetyError(); err != nil {
		shell.abortScrollSession(session, "bar-overlap")
		return nativeFramePayload{}, fmt.Errorf("%v，长截图已中止", err)
	}
	if session.isPaused() {
		return nativeFramePayload{Fresh: false}, nil
	}
	if session.source == nil {
		return nativeFramePayload{}, errors.New("长截图采样源不可用")
	}
	img, err := session.source.Next()
	if errors.Is(err, ErrNoFreshFrame) {
		return nativeFramePayload{Fresh: false}, nil
	}
	if err != nil {
		return nativeFramePayload{}, fmt.Errorf("采样失败：%w", err)
	}
	if session.topologyChanged() {
		shell.abortScrollSession(session, "display-changed")
		return nativeFramePayload{}, errors.New("采样时显示器配置变化，未接收这帧")
	}
	if err := session.barSafetyError(); err != nil {
		shell.abortScrollSession(session, "bar-overlap")
		return nativeFramePayload{}, fmt.Errorf("%v，未接收这帧", err)
	}
	raw, _, err := scrollFrameExactRGBA(img)
	if err != nil {
		return nativeFramePayload{}, fmt.Errorf("采样帧像素无效：%w", err)
	}
	bounds := img.Bounds()
	return nativeFramePayload{
		Fresh:  true,
		Width:  bounds.Dx(),
		Height: bounds.Dy(),
		Data:   base64.StdEncoding.EncodeToString(raw),
	}, nil
}

// scrollFrameExactRGBA 把一帧原生像素按可见范围交出紧凑排列的 RGBA（每像素 4 字节、逐行首尾相接）：
// 可见范围在内存里本来就连续（步幅恰好等于 宽×4、且像素覆盖可见范围）时直接返回 img.Pix 的精确切片，
// 不另拷一整帧；带行间填充、子图切片或其它不连续情况保留逐行复制到新分配的精确大小数组。
// 返回的切片只覆盖可见范围，不带出可见范围以外的行间填充或尾部字节；越界（像素不够可见范围用）一律报错，不静默截短。
//
// direct 为真时切片借用 img.Pix，仅可在本次同步编码期间使用。编码期间像素稳定可证：
// 长截图的帧只来自 ScrollSource.Next，它每帧新分配 payload（scroll_capture_windows.go:174）并包成新的 NRGBA（:186），
// 去重另存一份 lastPixels 副本（:185）不共用底层，单飞锁（:123-138）保证不并发复用同一帧；
// 返回的 img 只被 NativeFrame 本次调用同步读取、编码完即丢，没有其他持有者会改写像素。
func scrollFrameExactRGBA(img *image.NRGBA) (pix []byte, direct bool, err error) {
	if img == nil {
		return nil, false, errors.New("采样帧为空")
	}
	bounds := img.Rect
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return []byte{}, false, nil
	}
	rowBytes := int64(w) * 4
	need := rowBytes * int64(h)
	if need <= 0 || need > int64(len(img.Pix)) {
		return nil, false, errors.New("采样帧像素不足可见范围")
	}
	stride := int64(img.Stride)
	// 可见范围连续：Pix[0] 就是 Rect.Min 处像素，行距恰好 宽×4，可见范围就是 Pix 开头的 need 字节；
	// 用全切片表达式卡住容量，后续对返回值的 append 不可能碰到尾部填充或越界。
	if stride == rowBytes {
		return img.Pix[:int(need):int(need)], true, nil
	}
	if h > 1 && stride <= 0 {
		return nil, false, errors.New("采样帧步幅无效")
	}
	raw := make([]byte, 0, int(need))
	for row := int64(0); row < int64(h); row++ {
		start := row * stride
		end := start + rowBytes
		if start < 0 || end > int64(len(img.Pix)) {
			return nil, false, errors.New("采样帧像素越界")
		}
		raw = append(raw, img.Pix[int(start):int(end)]...)
	}
	return raw, false, nil
}

// ScrollReady 在遮罩显示并自检通过后回执，页面才真正开采样。
func (svc *selectionService) ScrollReady(token string) (bool, error) {
	shell := svc.shell
	session := shell.scroll
	if session == nil || session.token != token {
		return false, errors.New("长截图已失效")
	}
	session.ready = true
	status := session.lastStatus
	status.Message = "已对齐 · 上下滚动继续接长"
	status.CanFinish = false
	shell.pushScrollBarStatus(session, status)
	return true, nil
}

// ScrollProgress 把进度推给浮条：字段与尺寸逐项校验，只转发有界内容。
func (svc *selectionService) ScrollProgress(token string, state map[string]any) (bool, error) {
	shell := svc.shell
	session := shell.scroll
	if session == nil || session.token != token {
		return false, nil
	}
	status, ok := scrollProgressStatus(session, state)
	if !ok {
		return false, nil
	}
	session.lastStatus = status
	shell.pushScrollBarStatus(session, status)
	return true, nil
}

// ScrollFinishing 表示页面在收尾（采末帧），浮条只改文案。
func (svc *selectionService) ScrollFinishing(token string) (bool, error) {
	shell := svc.shell
	session := shell.scroll
	if session == nil || session.token != token {
		return false, nil
	}
	status := session.lastStatus
	status.Message = "正在收尾，请稍候…"
	status.CanFinish = false
	shell.pushScrollBarStatus(session, status)
	return true, nil
}

// scrollProgressStatus 从页面状态里挑出浮条认的有界字段。
// 顶层 height/message 不合法就整条丢弃；参照/预览/视口各自校验，
// 不合法的字段沿用上一份可信值，不让损坏图片中断采集。
func scrollProgressStatus(session *webScrollSession, state map[string]any) (scrollBarStatus, bool) {
	height, ok := payloadInt(state["height"])
	if !ok || height < session.pixels.Height || height > scrollMaxHeight {
		return scrollBarStatus{}, false
	}
	message, ok := state["message"].(string)
	if !ok {
		return scrollBarStatus{}, false
	}

	status := session.lastStatus
	status.Height = height
	status.Added = height - session.pixels.Height
	status.Message = truncateMessage(message, scrollProgressMessageMax)
	status.CanFinish = true

	if ref, ok := parseScrollReference(state["reference"]); ok {
		status.Reference = ref
	}
	if preview, ok := parseScrollPreview(state["preview"], height); ok {
		status.Preview = preview
	}
	if view, ok := parseScrollViewport(state["viewport"], height); ok {
		view.Matched = view.Matched && status.Preview != nil && status.Preview.SourceHeight == height
		status.Viewport = view
	} else if status.Viewport != nil && status.Preview != nil && status.Preview.SourceHeight == height {
		fallback := *status.Viewport
		fallback.Matched = false
		status.Viewport = &fallback
	} else {
		status.Viewport = nil
	}
	return status, true
}

// parseScrollReference 校验底部局部参照：960×320 以内、PNG 头尺寸一致、data URL 有界。
func parseScrollReference(value any) (*scrollBarReference, bool) {
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	width, ok := payloadInt(obj["width"])
	if !ok || width <= 0 || width > scrollReferenceMaxW {
		return nil, false
	}
	height, ok := payloadInt(obj["height"])
	if !ok || height <= 0 || height > scrollReferenceMaxH {
		return nil, false
	}
	dataURL, ok := obj["dataUrl"].(string)
	if !ok || len(dataURL) > scrollReferenceMaxData {
		return nil, false
	}
	pngWidth, pngHeight, ok := pngDataURLSize(dataURL)
	if !ok || pngWidth != width || pngHeight != height {
		return nil, false
	}
	return &scrollBarReference{DataURL: dataURL, Width: width, Height: height}, true
}

// parseScrollPreview 校验长图缩略预览：240×480 以内、sourceHeight 绑定本帧高度。
func parseScrollPreview(value any, sourceHeight int) (*scrollBarPreview, bool) {
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	width, ok := payloadInt(obj["width"])
	if !ok || width <= 0 || width > scrollBarPreviewMaxW {
		return nil, false
	}
	height, ok := payloadInt(obj["height"])
	if !ok || height <= 0 || height > scrollBarPreviewMaxH {
		return nil, false
	}
	bound, ok := payloadInt(obj["sourceHeight"])
	if !ok || bound != sourceHeight {
		return nil, false
	}
	dataURL, ok := obj["dataUrl"].(string)
	if !ok || len(dataURL) > scrollBarPreviewMaxData {
		return nil, false
	}
	pngWidth, pngHeight, ok := pngDataURLSize(dataURL)
	if !ok || pngWidth != width || pngHeight != height {
		return nil, false
	}
	return &scrollBarPreview{DataURL: dataURL, Width: width, Height: height, SourceHeight: bound}, true
}

// parseScrollViewport 校验当前位置框：非负、有高度、不越出本帧成图。
func parseScrollViewport(value any, total int) (*scrollBarViewport, bool) {
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, false
	}
	top, ok := payloadInt(obj["top"])
	if !ok || top < 0 {
		return nil, false
	}
	height, ok := payloadInt(obj["height"])
	if !ok || height <= 0 || top+height > total {
		return nil, false
	}
	matched, ok := obj["matched"].(bool)
	if !ok {
		return nil, false
	}
	return &scrollBarViewport{Top: top, Height: height, Matched: matched}, true
}

// payloadInt 把 IPC 数字严格转成整数；小数、NaN、无穷都算无效。
func payloadInt(value any) (int, bool) {
	switch v := value.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) || v < math.MinInt64 || v > math.MaxInt64 {
			return 0, false
		}
		return int(v), true
	case int:
		return v, true
	case int64:
		return int(v), true
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}

// pngDataURLSize 只解 PNG 头核对声明尺寸，不解码整张图。
func pngDataURLSize(dataURL string) (int, int, bool) {
	if !strings.HasPrefix(dataURL, pngDataURLPrefix) {
		return 0, 0, false
	}
	body := dataURL[len(pngDataURLPrefix):]
	if len(body) == 0 || len(body)%4 != 0 {
		return 0, 0, false
	}
	padding := 0
	for i := 0; i < len(body); i++ {
		switch c := body[i]; {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '+', c == '/':
			if padding > 0 {
				return 0, 0, false
			}
		case c == '=':
			padding++
			if padding > 2 {
				return 0, 0, false
			}
		default:
			return 0, 0, false
		}
	}
	raw, err := base64.StdEncoding.DecodeString(body)
	if err != nil || len(raw) < 33 {
		return 0, 0, false
	}
	if !bytes.Equal(raw[:8], pngSignature) || binary.BigEndian.Uint32(raw[8:12]) != 13 || string(raw[12:16]) != "IHDR" {
		return 0, 0, false
	}
	width := int(binary.BigEndian.Uint32(raw[16:20]))
	height := int(binary.BigEndian.Uint32(raw[20:24]))
	if width <= 0 || height <= 0 {
		return 0, 0, false
	}
	return width, height, true
}

// truncateMessage 按字符数截断，避免半截 UTF-8。
func truncateMessage(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

// ScrollResult 收下拼好的长图：存起来、把缩略图交回选区页。
func (svc *selectionService) ScrollResult(token, pngBase64, warning string, checkRegions any) (bool, error) {
	shell := svc.shell
	session := shell.scroll
	if session == nil || session.token != token {
		return false, errors.New("长截图已失效")
	}
	if session.topologyChanged() {
		shell.abortScrollSession(session, "display-changed")
		return false, errors.New("显示器配置已变化，长截图已中止")
	}
	raw, err := base64.StdEncoding.DecodeString(pngBase64)
	if err != nil || len(raw) == 0 {
		return false, errors.New("长图编码无效")
	}
	decoded, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return false, errors.New("长图解码失败")
	}
	long := nrgbaOf(decoded)
	session.long = long
	session.previewPending = true
	shell.closeScroll("result")
	shell.restoreSelectionWindow()
	preview, err := thumbnailDataURL(long, scrollPreviewMaxW, scrollPreviewMaxH)
	if err != nil {
		return false, err
	}
	_ = scrollCompleteEvent.EmitPage(shell.selWindowPage(), scrollCompletePayload{
		OK:      true,
		Token:   token,
		Warning: warning,
		Preview: preview,
		Width:   long.Bounds().Dx(),
		Height:  long.Bounds().Dy(),
	})
	return true, nil
}

// ScrollError 结束本轮：把失败原因交回选区页，成图仍是原来的选区。
func (svc *selectionService) ScrollError(token, message, reason string) (bool, error) {
	shell := svc.shell
	session := shell.scroll
	if session == nil || session.token != token {
		return false, nil
	}
	if message == "" {
		message = "长截图没有完成"
	}
	shell.closeScroll("error:" + reason)
	shell.restoreSelectionWindow()
	_ = scrollCompleteEvent.EmitPage(shell.selWindowPage(), scrollCompletePayload{OK: false, Message: message})
	return true, nil
}

// PreviewReady 表示选区页已经把缩略图画好，成图可以保存或复制了。
func (svc *selectionService) PreviewReady(token string) (bool, error) {
	session := svc.shell.scrollPreview
	if session == nil || session.token != token {
		// 长图已收下但浮条会话已经结束时，仍认为预览有效。
		if svc.shell.lastLongImage() != nil {
			return true, nil
		}
		return false, errors.New("长图预览事务已失效")
	}
	session.previewPending = false
	return true, nil
}

// PreviewImage 交出长图原图（完整尺寸，不缩），供页面放大查看。
// 只认本轮 token 对应的那份成图，旧会话的图不能给新 token 看。
func (svc *selectionService) PreviewImage(token string) (previewImagePayload, error) {
	long := svc.shell.longImageForToken(token)
	if long == nil {
		return previewImagePayload{}, errors.New("没有可查看的长图")
	}
	dataURL, err := pngDataURL(long)
	if err != nil {
		return previewImagePayload{}, err
	}
	bounds := long.Bounds()
	return previewImagePayload{DataURL: dataURL, Width: bounds.Dx(), Height: bounds.Dy()}, nil
}

// —— 浮条服务 ——

type scrollBarService struct {
	shell *webShell
}

func (svc *scrollBarService) State() scrollBarStatus {
	session := svc.shell.scroll
	if session == nil {
		return scrollBarStatus{Message: "长截图已结束"}
	}
	status := session.lastStatus
	if status.Message == "" {
		status.Message = "已对齐 · 上下滚动继续接长"
	}
	return status
}

// ToggleCapture 暂停/继续采样；暂停时浮条要能说清楚。
func (svc *scrollBarService) ToggleCapture() (scrollBarStatus, error) {
	shell := svc.shell
	session := shell.scroll
	if session == nil {
		return scrollBarStatus{}, errors.New("长截图已结束")
	}
	paused := session.togglePaused()
	message := "已暂停采样 · 点「继续」恢复"
	if !paused {
		message = "已继续 · 上下滚动接着接"
	}
	status := session.lastStatus
	status.Message = message
	status.CanFinish = true
	shell.pushScrollBarStatus(session, status)
	return status, nil
}

// Finish 让页面收工（它自己会采末帧、拼图、回 scrollResult）。
func (svc *scrollBarService) Finish() (bool, error) {
	shell := svc.shell
	if shell.scroll == nil {
		return false, errors.New("长截图已结束")
	}
	if err := shell.finishScrollSession(shell.scroll); err != nil {
		return false, err
	}
	return true, nil
}

// finishScrollSession 是浮条「完成」与全局 Esc 共用的收尾请求：只对当前会话生效。
// 拓扑已变化时安全中止并如实报错，绝不在旧几何上收工。
func (s *webShell) finishScrollSession(session *webScrollSession) error {
	if session == nil || s.scroll != session {
		return errors.New("长截图已结束")
	}
	if session.topologyChanged() {
		s.abortScrollSession(session, "display-changed")
		return errors.New("显示器配置已变化，长截图已中止")
	}
	page := s.selWindowPage()
	if page == nil {
		return errors.New("选区页已关闭")
	}
	status := session.lastStatus
	status.Message = "正在收尾，请稍候…"
	status.CanFinish = false
	s.pushScrollBarStatus(session, status)
	_ = scrollStopEvent.EmitPage(page, session.token)
	stopScrollWheel(session)
	return nil
}

// Stop only the wheel helper we started. EOF asks it to unhook and quit.
func stopScrollWheel(session *webScrollSession) {
	if session == nil || session.wheelInput == nil {
		return
	}
	_ = session.wheelInput.Close()
	session.wheelInput = nil
}

// Cancel 取消本轮；成图仍是原选区。
func (svc *scrollBarService) Cancel() (bool, error) {
	shell := svc.shell
	if shell.scroll == nil {
		return false, nil
	}
	shell.abortScrollSession(shell.scroll, "cancel")
	return true, nil
}

// abortScrollSession 安全中止本轮：只处理当前会话，收窗、停子进程、还原选区并通知页面。
// 页面收到 scroll-abort 会停掉采集循环，不留下半份长图。
func (s *webShell) abortScrollSession(session *webScrollSession, reason string) {
	if session == nil || s.scroll != session {
		return
	}
	token := session.token
	s.closeScroll(reason)
	s.restoreSelectionWindow()
	page := s.selWindowPage()
	_ = scrollAbortEvent.EmitPage(page, token)
	// 选区页在长截图开始前就把 committing 置上了。取消后主进程把窗亮回来，
	// 必须同时给一条 ok:false 的结束消息：页面收到才会交回提交锁、把按钮和滚轮放开，
	// 否则整屏只剩一张点不动的选区画面（「正在开启长截图」一直不消失）。
	_ = scrollCompleteEvent.EmitPage(page, scrollCompletePayload{
		OK:      false,
		Message: "长截图已停止，未保存或复制。可继续框选或再试长截图。",
	})
}

// —— 窗口与桥 ——

// openScrollMask 建选区外遮罩：覆盖整个冻结帧，鼠标穿透。位置/尺寸按
// 初始 DIP 只用于建窗；真正上屏以 Win32 物理客户区为准。
func (s *webShell) openScrollMask(session *webScrollSession, scale float64) error {
	layout, err := json.Marshal(map[string]any{"frame": session.frame, "pixels": session.pixels})
	if err != nil {
		return err
	}
	target := image.Rect(session.frame.X, session.frame.Y, session.frame.X+session.frame.Width, session.frame.Y+session.frame.Height)
	x, y, w, h := dipRect(target, scale)
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             "截个图 · 采集范围",
		Width:             w,
		Height:            h,
		X:                 x,
		Y:                 y,
		UseContentSize:    true,
		Frameless:         true,
		Transparent:       true,
		IgnoreMouseEvents: true,
		Hidden:            true,
		DisableResize:     true,
		DisableMove:       true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		URL:               "/renderer/scroll-mask.html?layout=" + url.QueryEscape(string(layout)),
	})
	if win == nil {
		return errors.New("遮罩窗创建失败")
	}
	hwnd := win.NativeHandle()
	if err := fitOverlayWindow(hwnd, target); err != nil {
		win.Destroy()
		return fmt.Errorf("遮罩定位失败：%w", err)
	}
	win.ShowInactive()
	if err := checkOverlayWindow(hwnd, target); err != nil {
		win.Destroy()
		return fmt.Errorf("遮罩上屏范围不一致：%w", err)
	}
	session.mask = win
	return nil
}

// dropScrollMask 只收遮罩，不动浮条与采集源；受保护浮条失败要弹模态框前用它。
func (s *webShell) dropScrollMask(session *webScrollSession) {
	if session == nil || session.mask == nil {
		return
	}
	win := session.mask
	session.mask = nil
	win.Update(func() { win.Destroy() })
}

// openScrollBar 建浮条：普通浮条放在选区外，鼠标不穿透，点得到按钮；
// 受保护浮条压在选区上，显示前先设 WDA_EXCLUDEFROMCAPTURE 并读回，
// 确认不了就不显示——宁可不显示浮条，也不让浮条进长图。
func (s *webShell) openScrollBar(session *webScrollSession, placement scrollBarPlacement, work, roi image.Rectangle, scale float64) error {
	rect := placement.Rect
	x, y, w, h := dipRect(rect, scale)
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             scrollBarTitle,
		Width:             w,
		Height:            h,
		X:                 x,
		Y:                 y,
		UseContentSize:    true,
		Frameless:         true,
		Hidden:            true,
		DisableResize:     true,
		DisableMove:       true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		URL:               "/renderer/scroll-bar.html",
		Page: mygo.PageOptions{
			PreloadScript: webScrollBarPreloadScript,
			DevTools:      mygo.DevToolsEnabled,
		},
	})
	if win == nil {
		return errors.New("浮条创建失败")
	}
	hwnd := win.NativeHandle()
	if hwnd == 0 {
		win.Destroy()
		return errors.New("浮条窗口句柄为空")
	}
	if err := fitScrollBarWindowImpl(hwnd, 0, rect); err != nil {
		win.Destroy()
		return fmt.Errorf("浮条定位失败：%w", err)
	}
	if placement.Protected {
		// 和原版一样先设保护再看窗口状态：读回不是“免于采集”就不显示。
		if err := excludeVideoOverlayFromCapture(hwnd); err != nil {
			win.Destroy()
			return fmt.Errorf("浮条排除采集失败：%w", err)
		}
	}
	win.ShowInactive()
	verify := func() error { return verifyScrollBarWindowImpl(hwnd, rect, work, roi) }
	if placement.Protected {
		verify = func() error { return verifyProtectedScrollBar(hwnd, rect, work) }
	}
	if err := withLocalWindowPixels(hwnd, verify); err != nil {
		win.Destroy()
		if placement.Protected {
			return fmt.Errorf("浮条没能安全显示：%w", err)
		}
		return fmt.Errorf("浮条没能安全放在选区外：%w", err)
	}
	session.bar = win
	lost := func() {
		if s.scroll == session && session.bar == win {
			s.abortScrollSession(session, "bar-lost")
			s.setStatus("长截图浮条异常，已停止采集。", true)
		}
	}
	if placement.Protected {
		win.OnClosed(lost)
		win.OnHide(lost)
	}
	win.Page().OnRenderProcessGone(func(string) { lost() })
	return nil
}

// dipRect 把物理矩形换成该屏缩放下的 DIP 矩形（四舍五入到整数）。
func dipRect(rect image.Rectangle, scale float64) (x, y, w, h int) {
	if scale <= 0 {
		scale = 1
	}
	x = int(math.Round(float64(rect.Min.X) / scale))
	y = int(math.Round(float64(rect.Min.Y) / scale))
	w = int(float64(rect.Dx())/scale + 0.5)
	h = int(float64(rect.Dy())/scale + 0.5)
	return x, y, w, h
}

// startScrollBridges 起滚轮转发与右键取消两个短命子进程。
func (s *webShell) startScrollBridges(session *webScrollSession, roi image.Rectangle, foreground clipPasteTarget) {
	exe, err := s.gdiHelperPath()
	if err != nil {
		return
	}
	wheelArgs := []string{"--scroll-wheel",
		fmt.Sprint(roi.Min.X), fmt.Sprint(roi.Min.Y), fmt.Sprint(roi.Dx()), fmt.Sprint(roi.Dy()), fmt.Sprint(checkedScrollTarget(foreground))}
	wheel := hideHelper(exec.Command(exe, wheelArgs...))
	if stdin, err := wheel.StdinPipe(); err == nil {
		if err := wheel.Start(); err == nil {
			session.wheelInput = stdin
			go func() { _ = wheel.Wait() }()
		} else {
			_ = stdin.Close()
		}
	}
	watch := hideHelper(exec.Command(exe, "--watch-cancel"))
	stdin, err := watch.StdinPipe()
	if err != nil {
		return
	}
	stdout, err := watch.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return
	}
	if err := watch.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return
	}
	session.cancelInput = stdin
	go func() {
		defer watch.Wait()
		defer stdin.Close()
		var buf [64]byte
		for {
			n, err := stdout.Read(buf[:])
			if bytes.ContainsRune(buf[:n], 'R') {
				s.scheduleScrollRightClick(session)
				return
			}
			if err != nil {
				return
			}
		}
	}()
}

// scheduleScrollRightClick 把右键取消交回主线程；不依赖设置窗（s.win 可能已回收）。
// 关闭长截图从不反向等待这个读管道协程，这里同步等待主线程不会阻塞死锁。
func (s *webShell) scheduleScrollRightClick(session *webScrollSession) {
	shellRunOnMain(func() { s.abortScrollSession(session, "right-click") })
}

// gdiHelperPath 找滚轮/取消监听用的 gdi-capture.exe。
func (s *webShell) gdiHelperPath() (string, error) {
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, "gdi-capture.exe"), filepath.Join(dir, "native", "gdi-capture.exe"))
	}
	candidates = append(candidates, filepath.Join(s.root, "native", "gdi-capture.exe"))
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("找不到 gdi-capture.exe")
}

// pushScrollBarStatus 把一条已校验的浮条状态推给页面。
func (s *webShell) pushScrollBarStatus(session *webScrollSession, status scrollBarStatus) {
	if session == nil || session.bar == nil {
		return
	}
	_ = scrollBarStatusEvent.EmitPage(session.bar.Page(), status)
}

// closeScroll 收掉浮条、遮罩与子进程；长图本身留给选区页。
func (s *webShell) closeScroll(reason string) {
	session := s.scroll
	if session == nil {
		return
	}
	s.scroll = nil
	session.mu.Lock()
	session.closed = true
	session.mu.Unlock()
	session.keys.cleanup()
	if session.bar != nil {
		win := session.bar
		session.bar = nil
		win.Update(func() { win.Destroy() })
	}
	if session.mask != nil {
		win := session.mask
		session.mask = nil
		win.Update(func() { win.Destroy() })
	}
	stopScrollWheel(session)
	if session.cancelInput != nil {
		_ = session.cancelInput.Close()
		session.cancelInput = nil
	}
	if session.source != nil {
		_ = session.source.Close()
	}
	if session.long != nil {
		s.scrollPreview = session
	}
	diag.Record("scroll-end", map[string]any{"reason": reason, "hasImage": session.long != nil})
}

// restoreSelectionWindow 把选区窗放回来。
func (s *webShell) restoreSelectionWindow() {
	if s.sel == nil || s.sel.win == nil {
		return
	}
	s.sel.win.Show()
	s.sel.win.Focus()
	if page := s.sel.win.Page(); page != nil {
		// 录制结束把选区页亮回来时明确通知页面恢复工具条；
		// 不靠 focus 事件，准备阶段点一下选区窗也会拿到焦点，会误重置录制状态。
		_, _ = page.Eval("window.selectionRecordingEnded?.()")
	}
}

// lastLongImage 返回最近一次拼好的长图。
func (s *webShell) lastLongImage() *image.NRGBA {
	if s.scrollPreview != nil && s.scrollPreview.long != nil {
		return s.scrollPreview.long
	}
	if s.scroll != nil && s.scroll.long != nil {
		return s.scroll.long
	}
	return nil
}

// longImageForToken 只认本轮 token 对应的那份长图；没有可信成图就返回 nil。
func (s *webShell) longImageForToken(token string) *image.NRGBA {
	if token == "" {
		return nil
	}
	if s.scrollPreview != nil && s.scrollPreview.token == token && s.scrollPreview.long != nil {
		return s.scrollPreview.long
	}
	if s.scroll != nil && s.scroll.token == token && s.scroll.long != nil {
		return s.scroll.long
	}
	return nil
}

func (s *webScrollSession) isPaused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.paused
}

func (s *webScrollSession) togglePaused() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paused = !s.paused
	return s.paused
}

// thumbnailDataURL 把长图缩成预览用的 PNG data URL（等比，不放大）。
func thumbnailDataURL(img *image.NRGBA, maxW, maxH int) (string, error) {
	if img == nil {
		return "", errors.New("没有图片")
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w <= 0 || h <= 0 {
		return "", errors.New("图片为空")
	}
	scale := 1.0
	if maxW > 0 && w > maxW {
		scale = float64(maxW) / float64(w)
	}
	if maxH > 0 && float64(h)*scale > float64(maxH) {
		scale = float64(maxH) / float64(h)
	}
	if scale > 1 {
		scale = 1
	}
	targetW := int(float64(w)*scale + 0.5)
	targetH := int(float64(h)*scale + 0.5)
	if targetW < 1 {
		targetW = 1
	}
	if targetH < 1 {
		targetH = 1
	}
	var out *image.NRGBA
	if targetW == w && targetH == h {
		out = img
	} else {
		out = resizeNearest(img, targetW, targetH)
	}
	return pngDataURL(out)
}

// pngDataURL 编码完整原图，不做任何缩放。
func pngDataURL(src *image.NRGBA) (string, error) {
	buf := &bytes.Buffer{}
	if err := png.Encode(buf, src); err != nil {
		return "", err
	}
	return pngDataURLPrefix + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// resizeNearest 用最近邻缩放：缩略图只求快，不追求采样质量。
func resizeNearest(src *image.NRGBA, w, h int) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	sb := src.Bounds()
	for y := 0; y < h; y++ {
		sy := sb.Min.Y + y*sb.Dy()/h
		for x := 0; x < w; x++ {
			sx := sb.Min.X + x*sb.Dx()/w
			i := src.PixOffset(sx, sy)
			j := dst.PixOffset(x, y)
			copy(dst.Pix[j:j+4], src.Pix[i:i+4])
		}
	}
	return dst
}
