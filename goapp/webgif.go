package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "embed"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
)

// GIF 录制：选区页点「录制 GIF」→ 建一扇录制浮条窗（原版 gif-recorder.html）
// → 用户在浮条上点「开始」才真采屏 → 停止后出 GIF 预览 → 保存 / 另存 / 复制。
// 采样与编码走已经移植好的 runGIF（wgc-record.exe + gifrecord）。

//go:embed webgif.js
var webGIFPreloadScript string

const (
	gifRecordMaxBytes = 48 * 1024 * 1024
	gifPreviewMaxW    = 4096
	gifPreviewMaxH    = 4096
	// gifCacheMaxFiles 是 GIF 复制缓存目录里保留的文件数上限。
	gifCacheMaxFiles = 200
)

type webGIFSession struct {
	token   string
	roi     image.Rectangle // 物理像素
	display image.Rectangle // 选区所在显示器（物理像素），录制遮罩用
	screens []image.Rectangle
	helper  string
	rounded bool

	// inBar 为真时窗口还是选区外的录制浮条（420×44），进预览要先等页面拿到 GIF 再撑成面板。
	inBar bool

	win  *mygo.Window
	bar  *mygo.Window // 录制浮条就是这扇窗本身，保留字段便于统一收尾
	mask *mygo.Window // 录制阶段压暗选区外的方角遮罩
	// borders 是录制期间代替选区窗的实体边。
	borders []*mygo.Window
	// work 与 scale 是开浮条时的工作区（物理像素）和 DPI 缩放，
	// 预览与编辑要把同一扇窗改成一整块面板，摆位得用它俩。
	work  image.Rectangle
	scale float64

	ctx    context.Context
	cancel context.CancelFunc
	finish chan struct{}
	once   sync.Once

	mode      string
	data      []byte
	width     int
	height    int
	elapsedMs int

	mu     sync.Mutex
	closed bool
	// edit 是正在进行的 GIF 剪辑会话。
	edit *gifEditSession
}

type gifStatus struct {
	Mode      string `json:"mode"`
	ElapsedMs int    `json:"elapsedMs,omitempty"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	Message   string `json:"message,omitempty"`
}

type gifPreviewPayload struct {
	Bytes     string `json:"bytes"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	ElapsedMs int    `json:"elapsedMs"`
	SourceID  string `json:"sourceId,omitempty"`
}

var (
	gifStatusEvent  = mygo.NewEvent[gifStatus]("gif:status")
	gifPreviewEvent = mygo.NewEvent[gifPreviewPayload]("gif:preview")
)

// —— 选区页入口 ——

// resolveGIFRegion maps a crop on the frozen bitmap to a single physical display.
func resolveGIFRegion(frame *desktopFrame, local image.Rectangle, current []image.Rectangle) (roi, owner image.Rectangle, err error) {
	if len(frame.Screens) == 0 || !sameDesktopTopology(frame.Screens, current) {
		return image.Rectangle{}, image.Rectangle{}, errors.New("显示器配置已变化，请重新截图")
	}
	roi = local.Add(frame.Bounds.Min)
	for _, screen := range current {
		if roi.In(screen) {
			if !owner.Empty() {
				return image.Rectangle{}, image.Rectangle{}, errors.New("无法确定 GIF 录制选区所属的显示器")
			}
			owner = screen
		}
	}
	if roi.Empty() || owner.Empty() {
		return image.Rectangle{}, image.Rectangle{}, errors.New("GIF 录制选区须完整落在同一块显示器内")
	}
	return roi, owner, nil
}

// BeginRecord 由选区页调用：算好物理区域、收起选区窗、亮出录制浮条。
func (svc *selectionService) BeginRecord(rect frameRect, rounded bool, innerW, innerH float64) (map[string]any, error) {
	shell := svc.shell
	live := shell.sel
	frame := live.frameSnapshot()
	if frame == nil {
		return nil, errors.New("这一轮截图已经结束")
	}
	if shell.gif != nil {
		return nil, errors.New("GIF 录制仍在进行")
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
	if sel.Dx() > gifPreviewMaxW || sel.Dy() > gifPreviewMaxH || sel.Dx()*sel.Dy() > 4000000 {
		return nil, errors.New("这个选区太大，GIF 放不下")
	}
	helper, err := shell.recordHelperPath()
	if err != nil {
		return nil, err
	}
	screens, err := physicalDisplayRects()
	if err != nil {
		return nil, fmt.Errorf("读不到显示器配置：%w", err)
	}
	roi, owner, err := resolveGIFRegion(frame, sel, screens)
	if err != nil {
		return nil, err
	}
	work, scale, err := queryScrollBarWork(owner)
	if err != nil {
		return nil, fmt.Errorf("读不到浮条位置：%w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	session := &webGIFSession{
		token:   newLeaseToken(),
		roi:     roi,
		display: owner,
		screens: screens,
		helper:  helper,
		rounded: rounded,
		work:    work,
		scale:   scale,
		ctx:     ctx,
		cancel:  cancel,
		finish:  make(chan struct{}),
		mode:    "ready",
		inBar:   true,
	}
	shell.gif = session
	if err := shell.openGIFWindow(session, work, scale); err != nil {
		session.cancel()
		shell.gif = nil
		return nil, err
	}
	// 准备阶段不动选区窗：它本身就是蒙版（框外暗、框内亮），
	// 工具条由页面自己收起。等真点「开始」才亮边框、把它藏起来。
	shell.pushGIFStatus(session, gifStatus{Mode: "ready", Width: sel.Dx(), Height: sel.Dy(), Message: "点「开始」才开录，最长 30 秒"})
	return map[string]any{"ready": true, "token": session.token, "width": sel.Dx(), "height": sel.Dy()}, nil
}

// —— 录制浮条服务 ——

type gifService struct {
	shell *webShell
}

func (svc *gifService) session() *webGIFSession { return svc.shell.gif }

// Ready 是浮条页挂载后的第一次握手。
func (svc *gifService) Ready() (gifStatus, error) {
	session := svc.session()
	if session == nil {
		return gifStatus{Mode: "error", Message: "录制已经结束"}, nil
	}
	return svc.shell.gifStatusOf(session), nil
}

// Action 处理开始 / 停止 / 取消 / 重录 / 保存 / 复制。
func (svc *gifService) Action(action string) (map[string]any, error) {
	shell := svc.shell
	session := svc.session()
	if session == nil {
		return nil, errors.New("录制已经结束")
	}
	switch action {
	case "start":
		if session.mode != "ready" {
			return nil, errors.New("这一步不能开始")
		}
		if current, err := physicalDisplayRects(); err != nil || !sameDesktopTopology(session.screens, current) {
			return nil, errors.New("显示器配置已变化，请取消后重新截图")
		}
		shell.startGIFRecording(session)
		return map[string]any{"started": true}, nil
	case "stop":
		session.mu.Lock()
		if session.mode == "recording" {
			session.mode = "finishing"
		}
		session.mu.Unlock()
		// 立刻换成「正在生成 GIF…」：编码要时间，别让浮条还停在录制中。
		shell.pushGIFStatus(session, gifStatus{Mode: "finishing", Width: session.roi.Dx(), Height: session.roi.Dy(), Message: "正在编码 GIF，请稍候"})
		session.requestFinish()
		return map[string]any{"stopped": true}, nil
	case "cancel":
		shell.finishGIF("cancel")
		return map[string]any{"canceled": true}, nil
	case "retry":
		if session.mode == "recording" || session.mode == "finishing" || session.mode == "encoding" {
			return nil, errors.New("正在处理，稍后再试")
		}
		// 预览窗和录制条复用同一扇窗。重录时撤掉可拖动面板，回到取景区外。
		rect, err := placeGIFBar(session.work, session.roi, session.scale)
		if err != nil {
			return nil, err
		}
		if win := session.win; win != nil && !win.IsDestroyed() {
			x, y, w, h := dipRect(rect, session.scale)
			win.SetMovable(false)
			win.SetMinimizable(false)
			win.SetBounds(mygo.Rectangle{X: x, Y: y, Width: w, Height: h})
			// 回录制条又变回调位置的浮条：贴在最上面、不占任务栏。
			win.SetAlwaysOnTop(true)
			win.SetSkipTaskbar(true)
		}
		shell.resetGIF(session)
		shell.showGIFMask(session)
		return map[string]any{"ready": true}, nil
	case "save", "save-quick":
		return shell.saveGIF(session, action == "save")
	case "copy":
		if err := shell.copyGIF(session); err != nil {
			return nil, err
		}
		shell.finishGIF("copied")
		return map[string]any{"ok": true, "message": "已复制 GIF"}, nil
	case "edit":
		shell.layoutGIFPanel(session, gifEditPanel)
		return map[string]any{"ok": true}, nil
	case "edit-close":
		shell.layoutGIFPanel(session, gifPreviewPanel)
		return map[string]any{"ok": true}, nil
	case "preview-ready":
		// 页面已拿到 GIF，现在才把浮条撑成预览面板。
		shell.revealGIFPreview(session)
		return map[string]any{"ok": true}, nil
	default:
		return nil, errors.New("不支持的录制操作")
	}
}

// —— 会话动作 ——

func (s *webShell) startGIFRecording(session *webGIFSession) {
	session.mu.Lock()
	session.mode = "recording"
	session.mu.Unlock()
	// 与原版同一顺序：先亮边框条，再把选区窗藏起来——录的是真实桌面，不能把自己录进去。
	// 遮罩先亮、边框后建：遮罩压暗选区外，后建的边框窗压在遮罩之上，绿边仍看得见。
	s.showGIFMask(session)
	s.openGIFBorders(session, session.scale)
	if win := s.sel.window(); win != nil && !win.IsDestroyed() {
		win.Hide()
	}
	if session.win != nil && !session.win.IsDestroyed() {
		session.win.SetAlwaysOnTop(true)
	}
	s.pushGIFStatus(session, gifStatus{Mode: "recording", Width: session.roi.Dx(), Height: session.roi.Dy(), Message: "正在录制 · 点「停止」或按 Esc 结束"})
	started := time.Now()
	go func() {
		data, err := runGIF(session.ctx, session.helper, session.roi, session.rounded, session.finish, func(update GIFRunUpdate) {
			s.scheduleGIFUpdate(session, update)
		})
		elapsed := int(time.Since(started) / time.Millisecond)
		s.scheduleGIFDone(session, elapsed, data, err)
	}()
}

// scheduleGIFUpdate / scheduleGIFDone 把录制进度与收尾交回主线程；不依赖设置窗（s.win 可能已回收）。
// 录制收尾从不反向等待工作协程，这里同步等待主线程不会阻塞死锁。
func (s *webShell) scheduleGIFUpdate(session *webGIFSession, update GIFRunUpdate) {
	shellRunOnMain(func() {
		if s.gif != session {
			return
		}
		s.pushGIFStatus(session, gifStatus{Mode: "recording", ElapsedMs: update.ElapsedMs, Width: session.roi.Dx(), Height: session.roi.Dy(), Message: "正在录制 · 点「停止」结束"})
	})
}

func (s *webShell) scheduleGIFDone(session *webGIFSession, elapsed int, data []byte, err error) {
	shellRunOnMain(func() {
		if s.gif != session {
			return
		}
		if err != nil && !errors.Is(err, errGIFFinish) && !errors.Is(err, context.Canceled) {
			session.mu.Lock()
			session.mode = "error"
			session.mu.Unlock()
			s.pushGIFStatus(session, gifStatus{Mode: "error", Message: "GIF 没录成：" + err.Error()})
			return
		}
		if len(data) == 0 {
			session.mu.Lock()
			session.mode = "error"
			session.mu.Unlock()
			s.pushGIFStatus(session, gifStatus{Mode: "error", Message: "没有采到画面，换个选区再试"})
			return
		}
		session.mu.Lock()
		session.mode = "preview"
		session.data = data
		session.width, session.height = session.roi.Dx(), session.roi.Dy()
		session.elapsedMs = elapsed
		session.mu.Unlock()
		// 边框条与遮罩只属于录制阶段：进预览前先拆掉，否则会压在预览面板上。
		s.destroyGIFBorders(session)
		s.destroyGIFMask(session)
		// 先把状态和 GIF 送给页面，等页面回 preview-ready 再撑窗；
		// 页面没回话（脚本出错等）也要自己撑开，不能一直卡在小浮条上。
		s.pushGIFStatus(session, gifStatus{Mode: "preview", ElapsedMs: elapsed, Width: session.roi.Dx(), Height: session.roi.Dy(), Message: "GIF 已生成，可保存或复制"})
		s.pushGIFPreview(session)
		time.AfterFunc(gifRevealFallback, func() {
			shellRunOnMain(func() {
				if s.gif == session {
					s.revealGIFPreview(session)
				}
			})
		})
	})
}

// requestFinish 通知采样循环收尾；重复调用安全。
func (s *webGIFSession) requestFinish() {
	s.once.Do(func() { close(s.finish) })
}

func (s *webGIFSession) payload() (gifPreviewPayload, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return gifPreviewPayload{
		Bytes:     base64.StdEncoding.EncodeToString(s.data),
		Width:     s.width,
		Height:    s.height,
		ElapsedMs: s.elapsedMs,
		SourceID:  s.token,
	}, len(s.data)
}

func (s *webShell) pushGIFStatus(session *webGIFSession, status gifStatus) {
	if session == nil || session.win == nil {
		return
	}
	_ = gifStatusEvent.EmitPage(session.win.Page(), status)
}

func (s *webShell) pushGIFPreview(session *webGIFSession) {
	if session == nil || session.win == nil {
		return
	}
	payload, _ := session.payload()
	_ = gifPreviewEvent.EmitPage(session.win.Page(), payload)
}

func (s *webShell) gifStatusOf(session *webGIFSession) gifStatus {
	session.mu.Lock()
	defer session.mu.Unlock()
	return gifStatus{Mode: session.mode, ElapsedMs: session.elapsedMs, Width: session.width, Height: session.height}
}

// resetGIF 丢掉这一次的帧，回到可重新开始的状态。
func (s *webShell) resetGIF(session *webGIFSession) {
	session.mu.Lock()
	session.mode = "ready"
	session.data = nil
	session.elapsedMs = 0
	session.finish = make(chan struct{})
	session.once = sync.Once{}
	session.inBar = true
	session.mu.Unlock()
	s.pushGIFStatus(session, gifStatus{Mode: "ready", Width: session.roi.Dx(), Height: session.roi.Dy(), Message: "点「开始」才开录，最长 30 秒"})
}

// saveGIF 写盘（需要路径就弹框），成功后复制一份并结束本轮。
func (s *webShell) saveGIF(session *webGIFSession, askPath bool) (map[string]any, error) {
	session.mu.Lock()
	data := session.data
	width, height := session.width, session.height
	session.mu.Unlock()
	if len(data) == 0 {
		return nil, errors.New("还没有可保存的 GIF")
	}
	folder := s.resolveSaveFolder()
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return nil, err
	}
	name := fmt.Sprintf("%s_%dx%d.gif", time.Now().UTC().Format("2006-01-02T15-04-05-000Z"), width, height)
	target := filepath.Join(folder, name)
	if askPath {
		chosen, err := saveDialogFunc(mygo.SaveDialogOptions{
			Parent:      session.win,
			Title:       "保存 GIF",
			ButtonLabel: "保存",
			DefaultPath: target,
			Filters:     []mygo.FileFilter{{Name: "GIF 动图", Extensions: []string{"gif"}}},
		})
		if err != nil {
			return nil, err
		}
		if chosen == "" {
			s.pushGIFStatus(session, gifStatus{Mode: "preview", Message: "已取消保存，GIF 还在"})
			return map[string]any{"canceled": true, "message": "已取消保存，GIF 还在"}, nil
		}
		target = chosen
	}
	if err := os.WriteFile(target, data, 0o644); err != nil {
		return nil, errors.New("写入 GIF 失败：" + err.Error())
	}
	_ = s.copyGIF(session)
	s.finishGIF("saved")
	return map[string]any{"ok": true, "file": target, "message": "已保存到 " + target}, nil
}

// copyGIF 把动图原文件放进剪贴板（资源管理器可直接粘贴）。
func (s *webShell) copyGIF(session *webGIFSession) error {
	session.mu.Lock()
	data := session.data
	session.mu.Unlock()
	if len(data) == 0 {
		return errors.New("还没有可复制的 GIF")
	}
	// 走组件时多一个「GIF」格式，聊天工具粘出来是动图；组件不在就退成普通文件。
	if err := s.publishGIF(data); err == nil {
		return nil
	}
	temp := filepath.Join(os.TempDir(), fmt.Sprintf("jiegetu-%d.gif", time.Now().UnixNano()))
	if err := os.WriteFile(temp, data, 0o644); err != nil {
		return err
	}
	data2, err := transfer.FileData(temp)
	if err != nil {
		return err
	}
	if err := mygo.Clipboard.Write(data2); err != nil {
		return err
	}
	s.lastFile = temp
	return nil
}

// gifClipboardPath 找 GIF 剪贴板组件：与剪贴板组件同一套查找顺序。
func gifClipboardPath(root string) (string, error) {
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, "gif-clipboard.exe"), filepath.Join(dir, "native", "gif-clipboard.exe"))
	}
	if root != "" {
		candidates = append(candidates, filepath.Join(root, "native", "gif-clipboard.exe"))
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path, nil
		}
	}
	return "", errors.New("找不到 gif-clipboard.exe")
}

// publishGIF 先把动图落进缓存目录（剪贴板里放的是真实文件路径），再交给组件发布。
func (s *webShell) publishGIF(data []byte) error {
	helper, err := gifClipboardPath(s.root)
	if err != nil {
		return err
	}
	cache := filepath.Join(userPicturesDir(), "JiegeTu")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return err
	}
	sweepGIFCache(cache)
	target := filepath.Join(cache, "GIF-"+newLeaseToken()+".gif")
	if err := os.WriteFile(target, data, 0o644); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, helper, "--publish", target)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.Output()
	if err != nil {
		return err
	}
	var reply struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(out, &reply); err != nil || !reply.OK {
		return errors.New("GIF 剪贴板组件没确认发布成功")
	}
	return nil
}

// sweepGIFCache 只清自己写的那些缓存 GIF，别动这个目录下别人的东西。
func sweepGIFCache(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var owned []os.DirEntry
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), "GIF-") && strings.HasSuffix(entry.Name(), ".gif") {
			owned = append(owned, entry)
		}
	}
	if len(owned) <= gifCacheMaxFiles {
		return
	}
	for _, entry := range owned[:len(owned)-gifCacheMaxFiles] {
		_ = os.Remove(filepath.Join(dir, entry.Name()))
	}
}

// destroyGIFBorders 拆掉录制边框；可重复调用。
func (s *webShell) destroyGIFBorders(session *webGIFSession) {
	if session == nil {
		return
	}
	for _, border := range session.borders {
		if border == nil {
			continue
		}
		w := border
		w.Update(func() { w.Destroy() })
	}
	session.borders = nil
}

// finishGIF 收掉录制窗，把选区窗放回来。
func (s *webShell) finishGIF(reason string) {
	session := s.gif
	if session == nil {
		return
	}
	s.gif = nil
	s.releaseGIF(session)
	s.closeSelection("gif-" + reason)
}

func (s *webShell) releaseGIF(session *webGIFSession) {
	if session.cancel != nil {
		session.cancel()
	}
	s.abortGIFEdit(session)
	if session.win != nil {
		win := session.win
		session.win = nil
		win.Update(func() { win.Destroy() })
	}
	s.destroyGIFBorders(session)
	s.destroyGIFMask(session)
}

// 浮条尺寸与原版一致：420×44 DIP 的透明窗，圆角与卡片底色都由页面自己画。
const (
	gifBarWidthDIP    = 420
	gifBarHeightDIP   = 44
	gifBarGapDIP      = 8
	gifBorderThickDIP = 2
	gifBorderColor    = "#63ad8b"
)

// placeGIFBar 在选区外给浮条找位置：下、上、右、左依次试，再夹进工作区。
// 坐标与尺寸都是物理像素，跟原版 placeBar 一致。
func placeGIFBar(work, roi image.Rectangle, scale float64) (image.Rectangle, error) {
	w := int(math.Round(gifBarWidthDIP * scale))
	h := int(math.Round(gifBarHeightDIP * scale))
	gap := int(math.Ceil(gifBarGapDIP * scale))
	if w <= 0 || h <= 0 || w > work.Dx() || h > work.Dy() {
		return image.Rectangle{}, errors.New("选区外放不下录制浮条")
	}
	clamp := func(value, low, high int) int {
		return min(max(value, low), high)
	}
	candidates := [][2]int{
		{roi.Min.X, roi.Max.Y + gap},
		{roi.Min.X, roi.Min.Y - h - gap},
		{roi.Max.X + gap, roi.Min.Y},
		{roi.Min.X - w - gap, roi.Min.Y},
	}
	for _, c := range candidates {
		x := clamp(c[0], work.Min.X, work.Max.X-w)
		y := clamp(c[1], work.Min.Y, work.Max.Y-h)
		bar := image.Rect(x, y, x+w, y+h)
		if bar.In(work) && !bar.Overlaps(roi) {
			return bar, nil
		}
	}
	return image.Rectangle{}, errors.New("选区外放不下录制浮条")
}

// openGIFBorders 在选区外侧画一圈边界。选区窗收起后，靠这条边告诉用户录的是哪一块。
//
// 只开一扇比选区大两倍边厚的透明窗，边由页面画：四条独立窄窗的厚度
// 低于窗口最小尺寸，会被系统撑成一块色块。
func (s *webShell) openGIFBorders(session *webGIFSession, scale float64) {
	thick := int(math.Round(gifBorderThickDIP * scale))
	if thick < 1 {
		thick = 1
	}
	x, y, w, h := dipRect(session.roi.Inset(-thick), scale)
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             "截个图 · 录制范围",
		Width:             w,
		Height:            h,
		X:                 x,
		Y:                 y,
		UseContentSize:    true,
		Frameless:         true,
		Transparent:       true,
		Hidden:            true,
		DisableResize:     true,
		DisableMove:       true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		IgnoreMouseEvents: true,
		URL:               "/renderer/gif-frame.html?thick=" + strconv.Itoa(gifBorderThickDIP),
	})
	if win == nil {
		return
	}
	win.ShowInactive()
	session.borders = append(session.borders, win)
}

// 面板尺寸与原版一致：预览 900×650，进剪辑 1100×850。
var (
	gifPreviewPanel = [2]int{900, 650}
	gifEditPanel    = [2]int{1100, 850}
)

// gifRevealFallback 是页面没回 preview-ready 时的兜底：到点自己把浮条撑成面板。
const gifRevealFallback = 1500 * time.Millisecond

// revealGIFPreview 把还在录制浮条里的窗撑成预览面板，只做一次。
// 页面拿到 GIF 并画好后才回 preview-ready，撑大时里面已经是预览而不是录制条。
func (s *webShell) revealGIFPreview(session *webGIFSession) {
	if session == nil {
		return
	}
	session.mu.Lock()
	if !session.inBar || session.mode != "preview" {
		session.mu.Unlock()
		return
	}
	session.inBar = false
	session.mu.Unlock()
	s.layoutGIFPanel(session, gifPreviewPanel)
}

// layoutGIFPanel 把浮条窗改成一整块面板，居中摆在工作区里。
// 预览与剪辑都在同一扇窗里换内容，不撑开的话剪辑页会被挤进 44 高的小条。
func (s *webShell) layoutGIFPanel(session *webGIFSession, size [2]int) {
	if session == nil || session.win == nil {
		return
	}
	work, scale := session.work, session.scale
	if work.Empty() || scale <= 0 {
		return
	}
	w := int(math.Round(float64(size[0]) * scale))
	h := int(math.Round(float64(size[1]) * scale))
	if w > work.Dx() {
		w = work.Dx()
	}
	if h > work.Dy() {
		h = work.Dy()
	}
	x := work.Min.X + (work.Dx()-w)/2
	y := work.Min.Y + (work.Dy()-h)/2
	dx, dy, dw, dh := dipRect(image.Rect(x, y, x+w, y+h), scale)
	win := session.win
	win.SetMovable(true)
	win.SetMinimizable(true)
	win.SetBounds(mygo.Rectangle{X: dx, Y: dy, Width: dw, Height: dh})
	// 成片预览与剪辑是普通窗口：不压着别的程序，任务栏里也要有它的按钮。
	win.SetAlwaysOnTop(false)
	win.SetSkipTaskbar(false)
	win.Show()
	win.Focus()
}

// openGIFWindow 建录制浮条窗：放在选区外，鼠标不穿透。
func (s *webShell) openGIFWindow(session *webGIFSession, work image.Rectangle, scale float64) error {
	rect, err := placeGIFBar(work, session.roi, scale)
	if err != nil {
		return err
	}
	x, y, w, h := dipRect(rect, scale)
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             "GIF 录制",
		Width:             w,
		Height:            h,
		X:                 x,
		Y:                 y,
		UseContentSize:    true,
		Frameless:         true,
		Transparent:       true,
		Hidden:            true,
		DisableResize:     true,
		DisableMove:       true, // 录制条固定，成片后 layoutGIFPanel 放开拖动。
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		URL:               "/renderer/gif-recorder.html",
		Page: mygo.PageOptions{
			PreloadScript: nestedEscapePreload + "\n" + webGIFPreloadScript,
			DevTools:      mygo.DevToolsEnabled,
		},
	})
	if win == nil {
		return errors.New("录制窗创建失败")
	}
	session.win = win
	win.OnClose(func(e *mygo.CloseEvent) {
		e.PreventDefault()
		if s.gif == session {
			s.finishGIF("close")
		}
	})
	win.ShowInactive()
	return nil
}

// recordHelperPath 找 GIF 录制用的 wgc-record.exe。
func (s *webShell) recordHelperPath() (string, error) {
	var candidates []string
	if s.recordHelperOverride != "" {
		candidates = append(candidates, s.recordHelperOverride)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, "wgc-record.exe"), filepath.Join(dir, "native", "wgc-record.exe"))
	}
	candidates = append(candidates, filepath.Join(s.root, "native", "wgc-record.exe"))
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("找不到 wgc-record.exe")
}

// viewport 读会话记下的视口尺寸。
func (s *webSelectionSession) viewport() (float64, float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.innerW, s.innerH
}

var _ = strings.TrimSpace
var _ = bytes.NewReader
