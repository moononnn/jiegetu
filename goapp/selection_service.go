package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
)

// 选区会话：一次截图从取帧到输出只属于一个 webSelectionSession。
// 页面从进程内资源协议拉冻结帧（不靠大块 JSON/base64），只回 CSS 像素矩形，
// 原始像素裁切、圆角、写盘与复制都在这里做。
type webSelectionSession struct {
	frame      *desktopFrame
	win        *mygo.Window
	rounded    bool
	regions    []windowRegion
	foreground clipPasteTarget

	done   chan struct{}
	once   sync.Once
	ready  bool
	closed bool
	mu     sync.Mutex
	// innerW/innerH 是上一次页面报上来的视口 CSS 尺寸，供后续换算。
	innerW, innerH float64
	// pageReady 只在真实页面调 selection.Ready 后置真；init 结束只置 ready，
	// 不能当作可 Show 的依据。revealed 记窗口是否已经由页面 Ready 亮出来；
	// readyTimer 是未 Ready 的长超时退出计时器，到点只取消会话，绝不强制 Show。
	pageReady  bool
	revealed   bool
	readyTimer *time.Timer
	// cloaked 记选区窗仍被 DWM cloak：Show 后先不露给用户，等页面在可见后报
	// FirstFrame 且 DWM 合成过那一帧再解除；frameSeen 防重复上报，
	// firstFrameTimer 是 Show 后等不到 FirstFrame 的有界失败退出计时器，
	// 到点只取消会话，不盲目解除 cloak。
	cloaked         bool
	frameSeen       bool
	firstFrameTimer *time.Timer
	revealAt        time.Time
	// captureStart 是这次截图开始的时间，用来在诊断里记账各段耗时。
	captureStart time.Time
	committing   bool // 保存或复制时不唤回冻结窗。
	renderLost   bool

	restoreControl bool // 从设置页发起，最后一层取消时才恢复设置页。
	disarmEscape   func()
	escapeCanceled func() bool

	// windowRegionBase 是基准快照的冻结副本，细节查询只并回它、不改它。
	windowRegionBase []windowRegion
	// windowRegionDetail 是细节合并结果；windowRegionDetailDone 关闭表示查询结束。
	// detailCancel 在会话结束时取消仍在跑的细节查询。
	windowRegionDetail     []windowRegion
	windowRegionDetailDone chan struct{}
	detailCancel           context.CancelFunc
	// regionsReady 关闭表示基准窗口候选查询已结束（可能为空）；nil 表示
	// 测试直接给了 regions/windowRegionBase，不需要等。
	regionsReady chan struct{}
	// frameToken 是冻结帧在进程内资源协议上的凭证（原始 RGBA 像素直传）。
	frameToken string
	// frameReady 在后台取帧结果挂到 frame 之后关闭；nil 表示帧在建会话时已就绪。
	// frameJob 是仍在跑的后台取帧任务，关窗/取消时取消它；frameErr 记取帧失败原因。
	frameReady chan struct{}
	frameJob   *selectionCaptureJob
	frameErr   error
}

// rememberViewport 记下页面报的视口尺寸，空值不覆盖。
func (s *webSelectionSession) rememberViewport(width, height float64) {
	if width <= 0 || height <= 0 {
		return
	}
	s.mu.Lock()
	s.innerW, s.innerH = width, height
	s.mu.Unlock()
}

// selectionInit 是选区页 initialization 的负载，字段名对齐原 IPC。
type selectionInit struct {
	PixelsURL string `json:"pixelsUrl,omitempty"`
	// PreviewURL 是半分辨率预览帧的地址；整帧够大时才有，页面先用它亮窗再换高清。
	PreviewURL           string      `json:"previewUrl,omitempty"`
	WindowFrame          frameRect   `json:"windowFrame"`
	RoundedDefault       bool        `json:"roundedDefault"`
	WindowRegions        []regionRow `json:"windowRegions"`
	WindowRegionsPending bool        `json:"windowRegionsPending,omitempty"`
	Mode                 string      `json:"mode"`
	Frame                *frameRect  `json:"frame,omitempty"`
	Screens              []frameRect `json:"screens,omitempty"`
}

type frameRect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

type regionRow struct {
	Bounds  frameRect   `json:"bounds"`
	Client  *frameRect  `json:"client"`
	Regions []frameRect `json:"regions,omitempty"`
	Blocked bool        `json:"blocked,omitempty"`
}

func rectToFrameRect(r image.Rectangle) frameRect {
	return frameRect{X: r.Min.X, Y: r.Min.Y, Width: r.Dx(), Height: r.Dy()}
}

// regionRows 把内部窗口候选换成页面认识的形状（不带私有字段）。
func regionRows(regions []windowRegion) []regionRow {
	rows := make([]regionRow, 0, len(regions))
	for _, region := range regions {
		row := regionRow{Bounds: rectToFrameRect(region.bounds), Blocked: region.blocked}
		if !region.blocked {
			if !region.client.Empty() {
				row.Client = ptrFrameRect(rectToFrameRect(region.client))
			}
			for _, element := range region.elements {
				row.Regions = append(row.Regions, rectToFrameRect(element))
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// selectionService 是选区页的桥服务。
type selectionService struct {
	shell *webShell
}

func (svc *selectionService) session() *webSelectionSession {
	return svc.shell.sel
}

// sinceCapture 返回距这次截图开始的毫秒数；测试里没记开始时间时返回 -1。
func (s *webSelectionSession) sinceCapture() int64 {
	if s == nil || s.captureStart.IsZero() {
		return -1
	}
	return time.Since(s.captureStart).Milliseconds()
}

// frameSnapshot 在锁下取冻结帧的本地引用：关窗清空 live.frame 后，已经拿到
// 快照的读者仍可安全用完，之后的读者只会看到 nil。
func (s *webSelectionSession) frameSnapshot() *desktopFrame {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	return s.frame
}

// baseRegionsLocked 返回当前基准候选与是否仍在等后台的基准查询；调用方持 s.mu。
func (s *webSelectionSession) baseRegionsLocked() ([]windowRegion, bool) {
	if s.regionsReady != nil {
		select {
		case <-s.regionsReady:
		default:
			return nil, true
		}
	}
	if len(s.windowRegionBase) > 0 {
		return s.windowRegionBase, false
	}
	return s.regions, false
}

// waitForFrame 等后台取帧把冻结帧挂到会话；只应在 IPC goroutine 上调用，
// 不持锁、不进主线程等待，主线程可继续完成建窗与帧挂接。
// 后台失败返回取帧错误，关窗/取消返回会话已结束；context 取消也能及时退出。
func (s *webSelectionSession) waitForFrame(ctx context.Context) error {
	if s == nil {
		return errors.New("没有正在进行的截图")
	}
	s.mu.Lock()
	if s.frame != nil {
		s.mu.Unlock()
		return nil
	}
	ready, done, frameErr := s.frameReady, s.done, s.frameErr
	s.mu.Unlock()
	if ready == nil {
		if frameErr != nil {
			return frameErr
		}
		return errors.New("没有正在进行的截图")
	}
	var canceled <-chan struct{}
	if ctx != nil {
		canceled = ctx.Done()
	}
	select {
	case <-ready:
	case <-done:
	case <-canceled:
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.frame != nil {
		return nil
	}
	if s.frameErr != nil {
		return s.frameErr
	}
	if s.closed {
		return errors.New("这一轮截图已经结束")
	}
	return errors.New("没有正在进行的截图")
}

// Init 交出冻结帧地址与当前已到齐的窗口候选；同一会话只答一次。
// 后台帧未到时在这里等它挂接；选区桥在页面自己的 IPC goroutine 上调用，
// 所以等待不会占住主线程，主线程仍可完成帧挂接/亮窗。
// 基准窗口候选如果还在后台查，就先返回已就绪的帧和一个 pending 标记，
// 页面稍后再整表拉取，不把选区窗的亮屏拖在候选查询后面。
func (svc *selectionService) Init() (selectionInit, error) {
	return svc.init(context.Background())
}

func (svc *selectionService) init(ctx context.Context) (selectionInit, error) {
	return svc.initFor(svc.session(), ctx)
}

func (svc *selectionService) initFor(live *webSelectionSession, ctx context.Context) (selectionInit, error) {
	if live == nil {
		return selectionInit{}, errors.New("没有正在进行的截图")
	}
	// 合法 Init 进入服务后先记累计耗时，再等后台帧：和随后的 selection-init 对照，
	// 可区分页面迟到（两者接近）和宿主等帧（enter 早、init 晚）；不记任何正文。
	live.mu.Lock()
	if live.closed {
		live.mu.Unlock()
		return selectionInit{}, errors.New("这一轮截图已经结束")
	}
	if live.ready {
		live.mu.Unlock()
		return selectionInit{}, errors.New("选区页面已初始化")
	}
	enteredMs := live.sinceCapture()
	live.mu.Unlock()
	diag.Record("selection-init-enter", map[string]any{"ms": enteredMs})
	if err := live.waitForFrame(ctx); err != nil {
		return selectionInit{}, err
	}
	live.mu.Lock()
	if live.closed {
		live.mu.Unlock()
		return selectionInit{}, errors.New("这一轮截图已经结束")
	}
	if live.ready {
		live.mu.Unlock()
		return selectionInit{}, errors.New("选区页面已初始化")
	}
	frame := live.frame
	if frame == nil {
		live.mu.Unlock()
		return selectionInit{}, errors.New("没有正在进行的截图")
	}
	live.ready = true
	base, pending := live.baseRegionsLocked()
	if live.frameToken == "" {
		live.frameToken = rand.Text()
	}
	token := live.frameToken
	live.mu.Unlock()

	diag.Record("selection-init", map[string]any{"ms": live.sinceCapture(), "regionsPending": pending})
	previewURL := ""
	if img := frame.Image; img != nil {
		b := img.Bounds()
		if b.Dx() >= 2 && b.Dy() >= 2 && b.Dx()*b.Dy()*4 >= selectionPreviewMinBytes {
			previewURL = "/_capture/selection/" + token + "/preview.rgba"
		}
	}
	screens := make([]frameRect, 0, len(frame.Screens))
	for _, screen := range frame.Screens {
		screens = append(screens, rectToFrameRect(screen.Sub(frame.Bounds.Min)))
	}
	return selectionInit{
		PixelsURL:            "/_capture/selection/" + token + "/frame.rgba",
		PreviewURL:           previewURL,
		WindowFrame:          rectToFrameRect(frame.Bounds),
		RoundedDefault:       live.rounded,
		WindowRegions:        regionRows(base),
		WindowRegionsPending: pending,
		Mode:                 "desktop",
		Frame:                ptrFrameRect(rectToFrameRect(frame.Bounds)),
		Screens:              screens,
	}, nil
}

// Ready 表示页面已经画好冻结帧，可以接受鼠标；只有这里能把 pageReady 置真，
// 也只有真实页面 Ready 才允许 revealSelection 去 Show/Focus。
func (svc *selectionService) Ready() bool {
	return svc.readyFor(svc.session())
}

func (svc *selectionService) readyFor(live *webSelectionSession) bool {
	if live == nil || svc.shell == nil {
		return false
	}
	// 先确认这个会话仍是当前选区，再置 pageReady；超时关闭或换新会话后旧回调直接落空。
	svc.shell.layers.mu.Lock()
	current := svc.shell.sel == live
	svc.shell.layers.mu.Unlock()
	if !current {
		return false
	}
	live.mu.Lock()
	if live.closed || live.frame == nil {
		live.mu.Unlock()
		return false
	}
	live.pageReady = true
	if live.readyTimer != nil {
		live.readyTimer.Stop()
		live.readyTimer = nil
	}
	live.mu.Unlock()
	svc.shell.revealSelection(live)
	return true
}

// FirstFrame 表示窗口显示后页面已经画出首帧（可见后等过两帧 requestAnimationFrame），
// 等 DWM 合成过就直接解除 cloak，让选区窗真正上屏。
func (svc *selectionService) FirstFrame() bool {
	return svc.firstFrameFor(svc.session())
}

func (svc *selectionService) firstFrameFor(live *webSelectionSession) bool {
	if live == nil || svc.shell == nil {
		return false
	}
	live.mu.Lock()
	closed := live.closed
	live.mu.Unlock()
	if closed {
		return false
	}
	svc.shell.firstFrame(live)
	return svc.shell.sel == live
}

// WindowRegionsBase 等基准窗口候选查询结束后，把整表交给页面。
// 查询在后台跑，选区窗先亮；超时或取消返回 nil。
func (svc *selectionService) WindowRegionsBase() []regionRow {
	live := svc.session()
	if live == nil {
		return nil
	}
	if live.regionsReady != nil {
		select {
		case <-live.regionsReady:
		case <-time.After(windowRegionsTimeout + 2*time.Second):
			return nil
		}
	}
	if svc.session() != live {
		return nil
	}
	live.mu.Lock()
	base, pending := live.baseRegionsLocked()
	live.mu.Unlock()
	if pending || len(base) == 0 {
		return nil
	}
	return regionRows(base)
}

// WindowRegionsDetailed 等待本轮的延迟 MSAA 细节查询，返回相对基准快照的补丁。
// 补丁只带 index/bounds/client/新增 regions，不带 nativeKey、PID 或 HWND。
// 查询未启动、失败或被取消时返回空表，快路径（基准候选）不受影响。
func (svc *selectionService) WindowRegionsDetailed() []windowRegionPatch {
	live := svc.session()
	if live == nil {
		return nil
	}
	// 基准候选还在后台查时先等它到齐；细节查询要等基准到了才启动。
	if live.regionsReady != nil {
		select {
		case <-live.regionsReady:
		case <-time.After(windowRegionsTimeout + 2*time.Second):
			return nil
		}
	}
	if svc.session() != live {
		return nil
	}
	live.mu.Lock()
	base, pending := live.baseRegionsLocked()
	live.mu.Unlock()
	if pending || len(base) == 0 {
		return nil
	}
	live.mu.Lock()
	done := live.windowRegionDetailDone
	live.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(windowRegionDetailTimeout + 500*time.Millisecond):
			return nil
		}
	}
	if svc.session() != live {
		return nil
	}
	live.mu.Lock()
	merged := live.windowRegionDetail
	live.mu.Unlock()
	if len(merged) == 0 {
		return nil
	}
	return createWindowRegionDetailPatch(base, merged)
}

// baseRegions 返回基准快照：优先用建窗时冻结的副本，测试直建的会话回退到 regions。
// 关窗后返回 nil，避免在途细节查询借清空后的会话继续合并。
func (s *webSelectionSession) baseRegions() []windowRegion {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	if len(s.windowRegionBase) > 0 {
		return s.windowRegionBase
	}
	return s.regions
}

// startWindowRegionDetail 在选区窗建立后异步发起一次细节查询。
// 没有 helper 或没有已标记的根窗口时立即结束，不拖慢基准快照快路径。
func (s *webSelectionSession) startWindowRegionDetail(helper string) {
	if s == nil {
		return
	}
	done := make(chan struct{})
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		close(done)
		return
	}
	s.windowRegionDetailDone = done
	s.mu.Unlock()
	targets := windowRegionDetailTargets(s.baseRegions())
	if helper == "" || len(targets) == 0 {
		close(done)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	if s.closed || s.windowRegionDetailDone != done {
		s.mu.Unlock()
		cancel()
		close(done)
		return
	}
	s.detailCancel = cancel
	s.mu.Unlock()
	go func() {
		defer close(done)
		rows, err := queryWindowRegionDetails(ctx, helper, os.Getpid(), targets)
		if err != nil {
			return
		}
		base := s.baseRegions()
		if base == nil {
			return
		}
		merged, err := mergeWindowRegionDetails(base, rows)
		if err != nil {
			return
		}
		s.setWindowRegionDetail(done, merged)
	}()
}

// setWindowRegionDetail 只在同一次细节查询仍然有效且会话未关闭时写回结果。
func (s *webSelectionSession) setWindowRegionDetail(done chan struct{}, merged []windowRegion) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.windowRegionDetailDone == done && !s.closed {
		s.windowRegionDetail = merged
	}
}

// windowRegionPatch 是发给选区页的细节增量：字段恰好 index/bounds/client/regions。
type windowRegionPatch struct {
	Index   int         `json:"index"`
	Bounds  frameRect   `json:"bounds"`
	Client  *frameRect  `json:"client"`
	Regions []frameRect `json:"regions"`
}

// createWindowRegionDetailPatch 只挑出相对基准新增的区域，并保持基准的行序。
func createWindowRegionDetailPatch(baseRows, mergedRows []windowRegion) []windowRegionPatch {
	if len(baseRows) != len(mergedRows) {
		return nil
	}
	var patches []windowRegionPatch
	for index := range baseRows {
		base, merged := baseRows[index], mergedRows[index]
		if base.blocked || base.bounds != merged.bounds || !sameNullableRect(base.client, merged.client) {
			continue
		}
		old := make(map[image.Rectangle]struct{}, len(base.elements))
		for _, r := range base.elements {
			old[r] = struct{}{}
		}
		var regions []frameRect
		for _, r := range merged.elements {
			if _, ok := old[r]; ok {
				continue
			}
			regions = append(regions, rectToFrameRect(r))
		}
		if len(regions) == 0 {
			continue
		}
		patch := windowRegionPatch{Index: index, Bounds: rectToFrameRect(base.bounds), Regions: regions}
		if !base.client.Empty() {
			patch.Client = ptrFrameRect(rectToFrameRect(base.client))
		}
		patches = append(patches, patch)
	}
	return patches
}

// Commit 处理复制/保存：把页面给的 CSS 像素矩形换回原始像素再裁切。
func (svc *selectionService) Commit(rect frameRect, action string, longToken string, rounded bool, innerW, innerH float64) (commitResult, error) {
	live := svc.session()
	frame := live.frameSnapshot()
	if frame == nil {
		return commitResult{}, errors.New("这一轮截图已经结束")
	}
	if action != "copy" && action != "save" && action != "save-quick" {
		return commitResult{OK: false, Message: "这一步还没接到 MyGo 主进程"}, nil
	}
	live.mu.Lock()
	if live.closed || live.committing || live.frame == nil {
		live.mu.Unlock()
		return commitResult{OK: false, Message: "当前截图已结束或正在保存"}, nil
	}
	live.committing = true
	live.mu.Unlock()
	defer func() {
		live.mu.Lock()
		live.committing = false
		live.mu.Unlock()
	}()
	live.rememberViewport(innerW, innerH)
	// 长图已经拼好：保存/复制直接用那份，不再从冻结帧裁。
	if strings.TrimSpace(longToken) != "" {
		long := svc.shell.lastLongImage()
		if long == nil {
			return commitResult{OK: false, Message: "长图已失效，请重新接长"}, nil
		}
		return svc.shell.finishLongOutput(long, action, rounded)
	}
	sel, err := selectionToPixels(rect, innerW, innerH, frame)
	if err != nil {
		return commitResult{}, err
	}
	img, err := prepareScreenshot(frame.Image, sel, rounded)
	if err != nil {
		return commitResult{OK: false, Message: "成图裁切失败：" + err.Error()}, nil
	}
	if action == "copy" {
		if err := svc.shell.copyImageToClipboard(img); err != nil {
			return commitResult{OK: false, Message: "复制失败：" + err.Error()}, nil
		}
		diag.Record("capture-commit", map[string]any{"action": action, "width": img.Bounds().Dx(), "height": img.Bounds().Dy()})
		svc.shell.closeSelectionIf(live, "copied")
		return commitResult{OK: true, Copied: true, Message: "已复制"}, nil
	}
	path, canceled, copyErr, err := svc.shell.saveImageAndCopy(img, action == "save")
	if err != nil {
		return commitResult{OK: false, Message: "保存失败：" + err.Error()}, nil
	}
	if canceled {
		return commitResult{Canceled: true, Message: "已取消保存，没有写文件也没有复制"}, nil
	}
	svc.shell.lastFile = path
	svc.shell.closeSelectionIf(live, "saved")
	diag.Record("capture-commit", map[string]any{"action": action, "width": img.Bounds().Dx(), "height": img.Bounds().Dy(), "copied": copyErr == nil})
	message := "已保存到 " + path
	if copyErr != nil {
		message += "；复制失败：" + copyErr.Error()
	}
	return commitResult{OK: true, Saved: true, File: path, Copied: copyErr == nil, Message: message}, nil
}

// Diagnostic 收页面报上来的诊断事件：只收固定形状的标量字段，限速在日记侧。
func (svc *selectionService) Diagnostic(name string, fields map[string]any) bool {
	if name == "" {
		return false
	}
	out := diagFields(fields)
	if name == "selection-preload-start" {
		if out == nil {
			out = map[string]any{}
		}
		if live := svc.session(); live != nil {
			out["hostMs"] = live.sinceCapture()
		}
	}
	diag.Record(name, out)
	return true
}

// diagFields 只留字符串、数字、布尔与空值，字符串截短，最多 24 个字段。
func diagFields(fields map[string]any) map[string]any {
	if len(fields) == 0 {
		return nil
	}
	out := make(map[string]any, len(fields))
	count := 0
	for key, value := range fields {
		if count >= 24 {
			break
		}
		switch typed := value.(type) {
		case string:
			if len(typed) > 200 {
				typed = typed[:200]
			}
			out[key] = typed
		case bool, float64, int, int64:
			out[key] = value
		case nil:
			out[key] = nil
		}
		count++
	}
	return out
}

// Cancel 由页面在 Esc、 inizialize 失败等出口调用。
func (svc *selectionService) Cancel(reason string) bool {
	svc.shell.closeSelection(reason)
	return true
}

// RequestExit 没有编辑稿或长图，直接放行退出；有的话先问一声。
func (svc *selectionService) RequestExit(token, source string) (bool, error) {
	shell := svc.shell
	live := shell.sel
	if live == nil {
		return false, errors.New("这一轮截图已经结束")
	}
	live.mu.Lock()
	liveWin, closed := live.win, live.closed
	live.mu.Unlock()
	if closed || liveWin == nil {
		return false, errors.New("这一轮截图已经结束")
	}
	// 页面只有在真有编辑稿或长图时才传 token；没有就直接退。
	if token == "" {
		shell.closeSelection("exit")
		return true, nil
	}
	if !shell.askExit(liveWin, source) || shell.sel != live {
		return false, nil
	}
	shell.closeEditor("exit")
	shell.closeSelection("exit")
	return true, nil
}

// finishLongOutput 保存或复制拼好的长图；成功后结束本轮。
// 圆角不复制整张长图：由只读四角视图编码器按需在行缓冲上改 alpha，原长图保持不变。
func (s *webShell) finishLongOutput(long *image.NRGBA, action string, rounded bool) (commitResult, error) {
	live := s.sel
	if action == "copy" {
		data, err := encodeLongOutputPNG(long, rounded)
		if err != nil {
			return commitResult{OK: false, Message: "复制失败：" + err.Error()}, nil
		}
		if err := s.copyPNGBytesToClipboard(data); err != nil {
			return commitResult{OK: false, Message: "复制失败：" + err.Error()}, nil
		}
		s.closeSelectionIf(live, "long-copied")
		return commitResult{OK: true, Copied: true, Message: "已复制长图"}, nil
	}
	path, canceled, copyErr, err := s.saveLongOutputAndCopy(long, rounded, action == "save")
	if err != nil {
		return commitResult{OK: false, Message: "保存失败：" + err.Error()}, nil
	}
	if canceled {
		return commitResult{Canceled: true, Message: "已取消保存，长图保留，可重新保存或复制"}, nil
	}
	s.lastFile = path
	s.closeSelectionIf(live, "long-saved")
	message := "已保存到 " + path
	if copyErr != nil {
		message += "；复制失败：" + copyErr.Error()
	}
	return commitResult{OK: true, Saved: true, File: path, Copied: copyErr == nil, Message: message}, nil
}

// commitResult 是提交回包，形状对齐原 IPC 的 {ok, canceled, message, ...}。
type commitResult struct {
	OK       bool   `json:"ok"`
	Canceled bool   `json:"canceled,omitempty"`
	Saved    bool   `json:"saved,omitempty"`
	Copied   bool   `json:"copied,omitempty"`
	File     string `json:"file,omitempty"`
	Message  string `json:"message,omitempty"`
}

func ptrFrameRect(r frameRect) *frameRect { return &r }

// selectionToPixels 把页面的 CSS 像素矩形换算成冻结帧内的原始像素半开矩形。
func selectionToPixels(rect frameRect, innerW, innerH float64, frame *desktopFrame) (image.Rectangle, error) {
	if frame == nil || frame.Image == nil {
		return image.Rectangle{}, errors.New("没有冻结帧")
	}
	if innerW <= 0 || innerH <= 0 {
		return image.Rectangle{}, errors.New("视口尺寸无效")
	}
	img := frame.Image.Bounds()
	if img.Dx() <= 0 || img.Dy() <= 0 {
		return image.Rectangle{}, errors.New("冻结帧为空")
	}
	scaleX := float64(img.Dx()) / innerW
	scaleY := float64(img.Dy()) / innerH
	x0 := int(math.Round(float64(rect.X) * scaleX))
	y0 := int(math.Round(float64(rect.Y) * scaleY))
	x1 := int(math.Round(float64(rect.X+rect.Width) * scaleX))
	y1 := int(math.Round(float64(rect.Y+rect.Height) * scaleY))
	sel := image.Rect(x0, y0, x1, y1).Intersect(img)
	if sel.Empty() {
		return image.Rectangle{}, errors.New("选区为空")
	}
	if len(frame.Screens) > 0 {
		physical := sel.Sub(img.Min).Add(frame.Bounds.Min)
		for _, screen := range frame.Screens {
			if physical.Overlaps(screen) {
				return sel, nil
			}
		}
		return image.Rectangle{}, errors.New("选区不在任何屏幕上，请重新框选")
	}
	return sel, nil
}

// encodeImagePNG 把成图按规范 PNG 编码一次；保存并复制的路径共用同一份字节。
func encodeImagePNG(img *image.NRGBA) ([]byte, error) {
	var buf bytes.Buffer
	if err := encodePNG(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// copyPNGBytesToClipboard 把已经编码好的 PNG 字节交给系统剪贴板；字节只在本次调用内借用。
func (s *webShell) copyPNGBytesToClipboard(data []byte) error {
	payload := transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, data)))
	if err := clipboardWrite(payload); err != nil {
		return err
	}
	if s.stash != nil {
		s.stash.observeOwnCopy(data)
	}
	return nil
}

// copyImageToClipboard 把成图编码成 PNG 交给系统剪贴板。
func (s *webShell) copyImageToClipboard(img *image.NRGBA) error {
	data, err := encodeImagePNG(img)
	if err != nil {
		return err
	}
	return s.copyPNGBytesToClipboard(data)
}

// clipboardWrite 生产走系统剪贴板；测试里换成假的。
var clipboardWrite = func(data transfer.Data) error { return mygo.Clipboard.Write(data) }

// saveDialogFunc 生产弹系统另存框；测试里换成假的。
var saveDialogFunc = func(opts mygo.SaveDialogOptions) (string, error) {
	return mygo.Dialog.Save(opts)
}

// saveImageTo 与 saveImageAndCopy 同一套命名、目录与独占写入，但只存文件、不走剪贴板；
// 可由调用方指定对话框父窗口与失效校验：一摞编辑窗没有选会话，也要能弹自己的「另存」框。
func (s *webShell) saveImageTo(img *image.NRGBA, askPath bool, parent *mygo.Window, stillValid func() bool) (string, bool, error) {
	target, canceled, err := s.resolveSaveTarget(img, askPath, parent, stillValid)
	if err != nil || canceled {
		return "", canceled, err
	}
	if err := savePNGExclusive(target, img); err != nil {
		return "", false, err
	}
	return target, false, nil
}

// saveImageAndCopy 保存并复制成图：只编码一次，同一份 PNG 字节既独占写文件又交剪贴板。
// 取消时零编码零写入；保存成功但复制失败时 copyErr 单独返回，文件已落盘。
func (s *webShell) saveImageAndCopy(img *image.NRGBA, askPath bool) (path string, canceled bool, copyErr error, saveErr error) {
	owner := s.sel
	return s.saveImageAndCopyTo(img, askPath, owner.window(), func() bool { return s.sel == owner })
}

// saveImageAndCopyTo 与 saveImageAndCopy 相同，可由调用方指定对话框父窗口与失效校验。
func (s *webShell) saveImageAndCopyTo(img *image.NRGBA, askPath bool, parent *mygo.Window, stillValid func() bool) (path string, canceled bool, copyErr error, saveErr error) {
	target, canceled, err := s.resolveSaveTarget(img, askPath, parent, stillValid)
	if err != nil || canceled {
		return "", canceled, nil, err
	}
	data, err := encodeImagePNG(img)
	if err != nil {
		return "", false, nil, err
	}
	if err := savePNGBytesExclusive(target, data); err != nil {
		return "", false, nil, err
	}
	return target, false, s.copyPNGBytesToClipboard(data), nil
}

// saveLongOutputAndCopy 长图保存并复制：圆角由只读四角视图编码处理，不复制整张长图；
// 取消另存时零编码零写入；文件与剪贴板共用同一份字节。
func (s *webShell) saveLongOutputAndCopy(long *image.NRGBA, rounded, askPath bool) (path string, canceled bool, copyErr error, saveErr error) {
	owner := s.sel
	target, canceled, err := s.resolveSaveTarget(long, askPath, owner.window(), func() bool { return s.sel == owner })
	if err != nil || canceled {
		return "", canceled, nil, err
	}
	data, err := encodeLongOutputPNG(long, rounded)
	if err != nil {
		return "", false, nil, err
	}
	if err := savePNGBytesExclusive(target, data); err != nil {
		return "", false, nil, err
	}
	return target, false, s.copyPNGBytesToClipboard(data), nil
}

// resolveSaveTarget 决定这张图写到哪里：askPath=true 弹另存框，否则直接写设置里的文件夹。
// canceled 表示用户在对话框里取消（或会话已失效），此时不该编码或写文件。
func (s *webShell) resolveSaveTarget(img *image.NRGBA, askPath bool, parent *mygo.Window, stillValid func() bool) (string, bool, error) {
	folder := s.resolveSaveFolder()
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", false, err
	}
	name := screenshotFileName(time.Now(), img.Bounds().Dx(), img.Bounds().Dy())
	target := filepath.Join(folder, name)
	if !askPath {
		return target, false, nil
	}
	chosen, err := saveDialogFunc(mygo.SaveDialogOptions{
		Parent:      parent,
		Title:       "保存截图",
		ButtonLabel: "保存",
		DefaultPath: target,
		Filters:     []mygo.FileFilter{{Name: "PNG 图片", Extensions: []string{"png"}}},
	})
	if err != nil {
		return "", false, err
	}
	if chosen == "" || (stillValid != nil && !stillValid()) {
		return "", true, nil
	}
	return chosen, false, nil
}

// screenshotFileName 对齐旧版命名：时间戳 + 输出尺寸 + 8 位随机后缀。
func screenshotFileName(now time.Time, width, height int) string {
	stamp := strings.Replace(now.UTC().Format("2006-01-02T15-04-05.000Z"), ".", "-", 1)
	var suffix [4]byte
	rand.Read(suffix[:])
	return fmt.Sprintf("%s_%dx%d_%x.png", stamp, width, height, suffix)
}

// closeSelection 结束本轮：关窗、清会话、恢复设置窗。
func (s *webShell) closeSelection(reason string) {
	s.closeSelectionIf(s.sel, reason)
}

func (s *webShell) closeSelectionIf(live *webSelectionSession, reason string) {
	s.layers.mu.Lock()
	if live == nil || live != s.sel {
		s.layers.mu.Unlock()
		return
	}
	s.sel = nil
	s.scrollPreview = nil
	s.mu.Lock()
	keepExitPrompt(s.exitPrompt)
	s.exitPrompt = nil
	s.mu.Unlock()
	s.layers.mu.Unlock()
	s.closeEditor(reason)
	releaseSelection(live)
	s.resumeCaptureParent()
	if s.sel == nil {
		// 4K 冻结帧有 31MB 量级，闭窗后把 Go 堆里用不到的内存还给系统，
		// 否则后台闲置时进程会一直留着整屏帧的高水位。
		go func() {
			time.Sleep(150 * time.Millisecond)
			debug.FreeOSMemory()
			recordMemory("selection-closed")
		}()
	}
	if s.sel == nil && !s.quitting && live.restoreControl {
		switch reason {
		case "cancelled", "cancel", "exit", "close", "failed", "ready-timeout", "first-frame-timeout", "nested-parent-lost", "nested-timeout", "nested-show-failed":
			s.restoreSettingsWindow(s.settingsWindow())
		case "copied", "saved", "long-copied", "long-saved":
			// 从设置窗发起并成功完成时没有 OnClose；到最后一层结束才允许回收。
			if win := s.settingsWindow(); win != nil {
				win.Update(func() {
					if s.settingsWindow() == win && !win.IsDestroyed() && !win.IsVisible() && s.sel == nil && !s.quitting {
						s.armSettingsReclaim(win)
					}
				})
			}
		}
	}
}

func releaseSelection(live *webSelectionSession) {
	if live == nil {
		return
	}
	if live.disarmEscape != nil {
		live.disarmEscape()
	}
	live.mu.Lock()
	live.closed = true
	// 关窗后立刻断开冻结帧与窗口候选等大块引用；在途读者已在锁下取过
	// 本地快照，仍可安全用完，这里只阻止之后的新读者和迟到写回。
	live.frame = nil
	live.frameToken = ""
	live.windowRegionBase = nil
	live.windowRegionDetail = nil
	live.windowRegionDetailDone = nil
	live.regions = nil
	if live.readyTimer != nil {
		live.readyTimer.Stop()
		live.readyTimer = nil
	}
	if live.firstFrameTimer != nil {
		live.firstFrameTimer.Stop()
		live.firstFrameTimer = nil
	}
	cancel := live.detailCancel
	live.detailCancel = nil
	job := live.frameJob
	live.frameJob = nil
	win := live.win
	live.win = nil
	live.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if job != nil {
		job.cancelJob()
	}
	live.once.Do(func() {
		if live.done != nil {
			close(live.done)
		}
	})
	if win != nil {
		win.Update(func() { win.Destroy() })
	}
}

func (s *webSelectionSession) window() *mygo.Window {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.win
}

// contextWithCancel 给取帧步骤一个统一预算。
func newCaptureContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), captureWait)
}
