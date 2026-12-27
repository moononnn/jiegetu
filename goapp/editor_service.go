package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
)

// 图片编辑窗：独立 `image-editor-window.html` 只负责画布和工具，主进程负责
// 持有文档（裁好的原图）、开窗、收编辑结果、写盘或复制。点「编辑」后选区窗收起，
// 编辑窗就是这一轮截图的唯一页面；关闭编辑窗等于退出这轮截图，不再回到框选页。

type editorDoc struct {
	token   string
	source  *image.NRGBA
	rect    image.Rectangle // 冻结帧里的原始像素矩形
	rounded bool
	warning string

	win        *mygo.Window
	ready      bool
	renderLost atomic.Bool
	done       chan struct{}

	// stashItemID > 0 表示这扇编辑窗是从「一摞」的图片卡进来的，只存回那一项。
	stashItemID int64

	// segment 是当前这批分段导出；segmentMu 保护它整体（含在途写盘）。
	segmentMu sync.Mutex
	segment   *editorSegment
}

// editorService 是编辑窗的桥服务。
type editorService struct {
	shell *webShell
}

func (svc *editorService) doc() *editorDoc {
	return svc.shell.editor
}

// EditSource 由选区页调用：把选区裁下来、存成一份编辑文档、开编辑窗。
func (svc *selectionService) EditSource(rect frameRect, longToken, warning string, innerW, innerH float64) (editorSource, error) {
	shell := svc.shell
	live := shell.sel
	if live == nil {
		return editorSource{}, errors.New("这一轮截图已经结束")
	}
	live.mu.Lock()
	frame, rounded, closed := live.frame, live.rounded, live.closed
	live.mu.Unlock()
	if closed || frame == nil {
		return editorSource{}, errors.New("这一轮截图已经结束")
	}
	if shell.editor != nil {
		return editorSource{Token: shell.editor.token, Width: shell.editor.source.Bounds().Dx(), Height: shell.editor.source.Bounds().Dy()}, nil
	}
	live.rememberViewport(innerW, innerH)
	var source *image.NRGBA
	var sel image.Rectangle
	// 长图已经拼好：编辑窗拿整张长图，不能拿冻结帧里屏幕上那一块。
	if strings.TrimSpace(longToken) != "" {
		long := shell.longImageForToken(longToken)
		if long == nil {
			return editorSource{}, errors.New("长图尚未就绪或已失效")
		}
		source, sel, rounded = long, long.Bounds(), false
	} else {
		var err error
		sel, err = selectionToPixels(rect, innerW, innerH, frame)
		if err != nil {
			return editorSource{}, err
		}
		source, err = cropImage(frame.Image, sel)
		if err != nil {
			return editorSource{}, err
		}
	}
	doc := &editorDoc{
		token:   newLeaseToken(),
		source:  source,
		rect:    sel,
		rounded: rounded,
		warning: warning,
		done:    make(chan struct{}),
	}
	shell.editor = doc
	if err := openEditorWindowFunc(shell, doc); err != nil {
		shell.editor = nil
		return editorSource{}, err
	}
	// 编辑窗已经接过这一轮：选区页立刻收起，不再留在下面等「返回预览」。
	live.mu.Lock()
	liveWin := live.win
	live.mu.Unlock()
	if liveWin != nil && !liveWin.IsDestroyed() {
		liveWin.Hide()
	}
	return editorSource{Token: doc.token, Width: source.Bounds().Dx(), Height: source.Bounds().Dy()}, nil
}

// EditState 由选区页调用：open 唤回编辑窗，discard 丢弃这份文档。
func (svc *selectionService) EditState(token, action string) (bool, error) {
	shell := svc.shell
	doc := shell.editor
	if doc == nil || doc.token != token {
		return false, errors.New("编辑文档已失效")
	}
	switch action {
	case "open":
		if doc.win == nil {
			return false, errors.New("编辑窗口已关闭")
		}
		doc.win.Show()
		doc.win.Focus()
		if shell.sel != nil && shell.sel.win != nil {
			shell.sel.win.Hide()
		}
		return true, nil
	case "discard":
		shell.closeEditor("discard")
		return true, nil
	default:
		return false, errors.New("未知的编辑状态操作")
	}
}

// editorSource 是给选区页的元数据，不含像素。
type editorSource struct {
	Token  string `json:"token"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// openEditorWindowFunc 供测试替换：真实实现要建窗口，离屏测试里不能真建。
var openEditorWindowFunc = (*webShell).openEditorWindow

// openEditorWindow 建一扇普通窗口加载编辑页，并在 DOM 就绪后发出打开指令。
func (s *webShell) openEditorWindow(doc *editorDoc) error {
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           "截个图 · 编辑",
		Width:           1080,
		Height:          760,
		MinWidth:        640,
		MinHeight:       480,
		TitleBarStyle:   mygo.TitleBarHidden,
		TitleBarHeight:  36,
		BackgroundColor: "light-dark(#fbf8f2, #17231f)",
		URL:             "/renderer/image-editor-window.html",
		Page: mygo.PageOptions{
			PreloadScript: nestedEscapePreload + "\n" + webEditorPreloadScript,
			DevTools:      mygo.DevToolsEnabled,
		},
	})
	if win == nil {
		return errors.New("编辑窗创建失败")
	}
	doc.win = win
	win.OnClose(func(e *mygo.CloseEvent) {
		e.PreventDefault()
		if s.editor != doc {
			return
		}
		if doc.stashItemID > 0 {
			s.cancelStashEditor(doc)
			return
		}
		// 普通截图：原生 X 也只申请退出，由页面弹确认；不再回到选区预览页。
		if page := doc.win.Page(); page != nil {
			if err := editorCloseRequestEvent.EmitPage(page, struct{}{}); err == nil {
				return
			}
		}
		s.closeSelection("exit")
	})
	win.Page().OnRenderProcessGone(func(string) {
		doc.renderLost.Store(true)
		if s.editor == doc {
			s.keepCurrentPrompt()
		}
	})
	win.Page().OnDOMReady(func() { s.sendEditorOpen(doc) })
	win.Show()
	return nil
}

// sendEditorOpen 把文档交出去：宽高、物理矩形、默认圆角与整图 data URL。
func (s *webShell) sendEditorOpen(doc *editorDoc) {
	if doc == nil || doc.win == nil {
		return
	}
	buf := &bytes.Buffer{}
	if err := png.Encode(buf, doc.source); err != nil {
		s.setStatus("编辑原图编码失败："+err.Error(), true)
		return
	}
	payload := editorOpenPayload{
		Token:          doc.token,
		Width:          doc.source.Bounds().Dx(),
		Height:         doc.source.Bounds().Dy(),
		Rect:           rectToFrameRect(doc.rect),
		RoundedDefault: doc.rounded,
		DataURL:        "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()),
		Warning:        doc.warning,
	}
	if doc.stashItemID > 0 {
		payload.Mode = "stash"
	}
	_ = editorOpenEvent.EmitPage(doc.win.Page(), payload)
}

type editorOpenPayload struct {
	Token          string    `json:"token"`
	Width          int       `json:"width"`
	Height         int       `json:"height"`
	Rect           frameRect `json:"rect"`
	RoundedDefault bool      `json:"roundedDefault"`
	DataURL        string    `json:"dataUrl"`
	Warning        string    `json:"warning"`
	Mode           string    `json:"mode,omitempty"`
}

// openStashEditor 给「一摞」面板的图片卡开编辑窗：源图取自这一项，存回时替换该项。
func (s *webShell) openStashEditor(id int64) error {
	if s == nil || s.stash == nil {
		return errors.New("一摞还没准备好")
	}
	if s.editor != nil {
		return errors.New("编辑窗正在使用，先把它关掉")
	}
	data, err := s.stash.imageSnapshot(id)
	if err != nil {
		return err
	}
	decoded, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return errors.New("这张图读不出来了")
	}
	img := nrgbaOf(decoded)
	// 从一摞打开的新文档：圆角初始值跟「默认圆角」设置走，和新建截图/新图的初始状态一致。
	rounded := false
	if s.profile != nil && s.profile.state.RoundedOutput {
		rounded = true
	}
	doc := &editorDoc{
		token:       newLeaseToken(),
		source:      img,
		rect:        img.Bounds(),
		rounded:     rounded,
		done:        make(chan struct{}),
		stashItemID: id,
	}
	s.editor = doc
	if err := openEditorWindowFunc(s, doc); err != nil {
		s.editor = nil
		return err
	}
	return nil
}

// cancelStashEditor 取消一摞的编辑：丢掉这次编辑稿，回到面板（那一项原样不动）。
func (s *webShell) cancelStashEditor(doc *editorDoc) {
	if doc == nil || doc.stashItemID <= 0 || s.editor != doc {
		return
	}
	id := doc.stashItemID
	s.closeEditor("stash-cancel")
	if s.stash != nil {
		s.stash.finishEditing(id)
	}
}

// Ready 由编辑页在成功解码后调用；首次就绪前选区页要等这一步。
func (svc *editorService) Ready(token string) (bool, error) {
	shell := svc.shell
	doc := svc.doc()
	if doc == nil || doc.token != token {
		return false, errors.New("编辑文档已失效")
	}
	if !doc.ready {
		doc.ready = true
		if doc.win != nil {
			doc.win.Focus()
		}
		if shell.sel != nil && shell.sel.win != nil {
			shell.sel.win.Hide()
		}
	}
	return true, nil
}

// OpenFailed 由编辑页在解码失败时调用；文档整体作废，不静默回原图。
func (svc *editorService) OpenFailed(token, message string) (bool, error) {
	shell := svc.shell
	doc := svc.doc()
	if doc == nil || doc.token != token {
		return false, nil
	}
	if doc.stashItemID > 0 {
		shell.cancelStashEditor(doc)
	} else {
		// 打开失败：把刚收起的选区页放回来，让她还能重试或直接复制。
		if live := shell.sel; live != nil && live.win != nil && !live.win.IsDestroyed() {
			live.win.Show()
			live.win.Focus()
		}
		shell.closeEditor("open-failed")
	}
	shell.setStatus("编辑原图没能打开："+message, true)
	return true, nil
}

// Close 是旧「返回预览」入口的收口：普通截图不再回选区页，直接结束这一轮（一摞仍回面板）。
func (svc *editorService) Close(payload map[string]any) (bool, error) {
	shell := svc.shell
	doc := svc.doc()
	if doc == nil {
		return false, errors.New("没有可返回的编辑文档")
	}
	token, _ := payload["token"].(string)
	if !shell.beginEditorCall(token) {
		return false, errors.New("编辑文档已失效")
	}
	defer shell.endSelectionCall()
	if doc.stashItemID > 0 {
		shell.cancelStashEditor(doc)
		return true, nil
	}
	shell.closeSelection("exit")
	return true, nil
}

// Commit 保存或复制编辑结果；两个动作都先校验 PNG 字节。
func (svc *editorService) Commit(action string, edited map[string]any) (commitResult, error) {
	shell := svc.shell
	doc := svc.doc()
	if doc == nil {
		return commitResult{}, errors.New("编辑文档已失效")
	}
	if edited == nil {
		return commitResult{}, errors.New("编辑结果缺失")
	}
	token, _ := edited["token"].(string)
	if token != doc.token || !shell.beginEditorCall(token) {
		return commitResult{}, errors.New("编辑结果与当前文档不符")
	}
	defer shell.endSelectionCall()
	encoded, _ := edited["png"].(string)
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) == 0 {
		return commitResult{}, errors.New("编辑结果编码无效")
	}
	decoded, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return commitResult{}, errors.New("编辑结果解码失败")
	}
	img := nrgbaOf(decoded)
	if action == "stash" {
		if doc.stashItemID <= 0 {
			return commitResult{}, errors.New("这一摞不在编辑状态")
		}
		if shell.stash == nil {
			return commitResult{OK: false, Message: "这一摞还没准备好"}, nil
		}
		if err := shell.stash.replaceImage(doc.stashItemID, img); err != nil {
			return commitResult{OK: false, Message: "存回一摞失败：" + err.Error()}, nil
		}
		id := doc.stashItemID
		shell.closeEditor("stash-saved")
		shell.stash.finishEditing(id)
		return commitResult{OK: true, Copied: true, Message: "已存回这一摞"}, nil
	}
	// 一摞编辑窗里的「保存 / 另存」只写文件：不复制到剪贴板（免得把一摞的临时 Ctrl+V 和剪贴板历史搅乱），
	// 也不改这一摞；存回一摞仍然走上面的「存回一摞」主按钮。
	if doc.stashItemID > 0 && (action == "save" || action == "save-quick") {
		id := doc.stashItemID
		path, canceled, err := shell.saveImageTo(img, action == "save", doc.win, func() bool { return shell.editor == doc })
		if err != nil {
			return commitResult{OK: false, Message: "保存失败：" + err.Error()}, nil
		}
		if canceled {
			return commitResult{Canceled: true, Message: "已取消保存，编辑保留，可重新保存"}, nil
		}
		shell.lastFile = path
		shell.closeEditor("stash-saved-file")
		if shell.stash != nil {
			shell.stash.finishEditing(id)
		}
		return commitResult{OK: true, Saved: true, File: path, Message: "已保存到 " + path}, nil
	}
	if action == "copy" {
		if err := shell.copyImageToClipboard(img); err != nil {
			return commitResult{OK: false, Message: "复制失败：" + err.Error()}, nil
		}
		shell.closeEditor("copied")
		shell.closeSelection("copied")
		return commitResult{OK: true, Copied: true, Message: "已复制"}, nil
	}
	if action != "save" && action != "save-quick" {
		return commitResult{}, errors.New("请选择保存或复制")
	}
	path, canceled, err := shell.saveImage(img, action == "save")
	if err != nil {
		return commitResult{OK: false, Message: "保存失败：" + err.Error()}, nil
	}
	if canceled {
		return commitResult{Canceled: true, Message: "已取消保存，编辑保留，可重新保存或复制"}, nil
	}
	shell.lastFile = path
	copyErr := shell.copyImageToClipboard(img)
	shell.closeEditor("saved")
	shell.closeSelection("saved")
	message := "已保存到 " + path
	if copyErr != nil {
		message += "；复制失败：" + copyErr.Error()
	}
	return commitResult{OK: true, Saved: true, File: path, Copied: copyErr == nil, Message: message}, nil
}

// RequestExit keeps the visible draft unless the editor explicitly confirms discard.
func (svc *editorService) RequestExit(token, source string) (bool, error) {
	doc := svc.doc()
	if doc == nil || doc.token != token {
		return false, errors.New("编辑文档已失效")
	}
	if !svc.shell.beginEditorCall(token) {
		return false, errors.New("编辑文档已失效")
	}
	defer svc.shell.endSelectionCall()
	if doc.stashItemID > 0 {
		svc.shell.cancelStashEditor(doc)
		return true, nil
	}
	if !svc.shell.askExit(doc.win, source) || svc.doc() != doc {
		return false, nil
	}
	svc.shell.closeEditor("exit")
	svc.shell.closeSelection("exit")
	return true, nil
}

func (svc *editorService) ReplyExitConfirmation(id, choice string) (bool, error) {
	return svc.shell.replyExit(id, choice)
}

func (svc *editorService) ExportReply(id string, ok bool, payload any) (bool, error) {
	return false, errors.New("导出回执还没接到 MyGo 主进程")
}

// —— 分段导出 ——
// 目录由 mygo 正式目录框选，文件名/序号/写盘全在 Go 这边；编辑页只逐段交 PNG。
// 每个文件都用 O_EXCL 写，绝不覆盖已有文件；中途取消/失败只如实报已写多少张，不删旧文件。

const (
	maxSegmentPNGBytes   = 128 << 20
	maxSegmentBatchBytes = 256 << 20
)

// editorSegment 是一批分段导出的状态；written/bytes 只在这把锁里改。
type editorSegment struct {
	id      string
	token   string
	dir     string
	plan    *segmentPlan
	written int
	bytes   int
	state   string // ready / done / aborted / failed
}

// pickSegmentDir 生产弹 mygo 目录选择框；测试换成假的，不启动真实桌面。
var pickSegmentDir = func(parent *mygo.Window) (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:            parent,
		Title:             "选择分段导出的文件夹",
		ButtonLabel:       "导出到这里",
		Directory:         true,
		CreateDirectories: true,
	})
	if err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", nil
	}
	return paths[0], nil
}

// SegmentStart 选目录并开一批：取消不算失败，已结束的旧批次才能开新的。
func (svc *editorService) SegmentStart(token string) (map[string]any, error) {
	doc := svc.doc()
	if doc == nil || doc.token != token {
		return nil, errors.New("编辑文档已失效")
	}
	if !svc.shell.beginEditorCall(token) {
		return nil, errors.New("编辑文档已失效")
	}
	defer svc.shell.endSelectionCall()
	doc.segmentMu.Lock()
	defer doc.segmentMu.Unlock()
	if doc.segment != nil {
		switch doc.segment.state {
		case "done", "aborted", "failed":
		default:
			return nil, errors.New("上一次分段导出还没结束")
		}
	}
	root, err := pickSegmentDir(doc.win)
	if err != nil {
		return nil, err
	}
	if root == "" {
		return map[string]any{"canceled": true}, nil
	}
	dir, err := uniqueSegmentDir(root)
	if err != nil {
		return nil, err
	}
	batch := &editorSegment{id: newLeaseToken(), token: doc.token, dir: dir, state: "ready"}
	doc.segment = batch
	return map[string]any{"ok": true, "batchId": batch.id, "dir": batch.dir}, nil
}

// SegmentBegin 只信主进程自己算的计划：页面只报要切的整张输出尺寸。
func (svc *editorService) SegmentBegin(payload map[string]any) (map[string]any, error) {
	doc := svc.doc()
	if doc == nil {
		return nil, errors.New("编辑文档已失效")
	}
	token, _ := payload["token"].(string)
	batchID, _ := payload["batchId"].(string)
	if token != doc.token {
		return nil, errors.New("编辑文档已失效")
	}
	doc.segmentMu.Lock()
	defer doc.segmentMu.Unlock()
	batch := doc.segment
	if batch == nil || batch.id != batchID {
		return nil, errors.New("分段导出会话已失效")
	}
	if batch.state != "ready" || batch.plan != nil || batch.written != 0 {
		return nil, errors.New("分段计划已经确定")
	}
	width, height := jsonInt(payload["width"]), jsonInt(payload["height"])
	plan, err := planSegments(width, height)
	if err != nil {
		return nil, err
	}
	if err := checkEditSize(plan.Width, plan.Height); err != nil {
		return nil, err
	}
	if len(plan.Segments) > maxSegmentCount {
		return nil, errors.New("分段数量超过上限")
	}
	batch.plan = &plan
	return map[string]any{"ok": true, "width": plan.Width, "height": plan.Height, "total": len(plan.Segments), "segmentHeight": plan.SegmentHeight, "overlap": plan.Overlap}, nil
}

// SegmentPart 逐段写盘：序号必须正好接着已写张数，PNG 尺寸必须与计划相符。
func (svc *editorService) SegmentPart(payload map[string]any) (map[string]any, error) {
	doc := svc.doc()
	if doc == nil {
		return nil, errors.New("编辑文档已失效")
	}
	token, _ := payload["token"].(string)
	batchID, _ := payload["batchId"].(string)
	if token != doc.token {
		return nil, errors.New("编辑文档已失效")
	}
	doc.segmentMu.Lock()
	defer doc.segmentMu.Unlock()
	batch := doc.segment
	if batch == nil || batch.id != batchID {
		return nil, errors.New("分段导出会话已失效")
	}
	if batch.state != "ready" {
		return nil, errors.New("分段导出会话已失效")
	}
	index := jsonInt(payload["index"])
	if index != batch.written {
		return nil, errors.New("分段顺序不对，已停止导出")
	}
	if batch.plan == nil || index < 0 || index >= len(batch.plan.Segments) {
		return nil, errors.New("分段序号超出计划")
	}
	encoded, _ := payload["png"].(string)
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) == 0 || len(raw) > maxSegmentPNGBytes {
		return nil, errors.New("分段图片无效或过大")
	}
	width, height, ok := clipPNGSize(raw)
	if !ok || width != batch.plan.Width || height != batch.plan.Segments[index].Height {
		return nil, errors.New("分段图片尺寸与计划不符")
	}
	// 整批累计字节闸放在写盘之前：超限就一张也不写。
	if batch.bytes+len(raw) > maxSegmentBatchBytes {
		return nil, fmt.Errorf("这一批超过 %dMB 上限，已停止导出", maxSegmentBatchBytes/1048576)
	}
	name, err := segmentFileName(index, len(batch.plan.Segments))
	if err != nil {
		return nil, err
	}
	target := filepath.Join(batch.dir, name)
	if err := writeSegmentExclusive(target, raw); err != nil {
		batch.state = "failed"
		if os.IsExist(err) {
			return nil, fmt.Errorf("目标文件已存在，未覆盖：%s", name)
		}
		return nil, fmt.Errorf("写入分段失败：%v", err)
	}
	batch.written++
	batch.bytes += len(raw)
	return map[string]any{"ok": true, "written": batch.written, "total": len(batch.plan.Segments), "bytes": batch.bytes}, nil
}

// SegmentDone 收尾：只有 ready 且写满计划张数才算完成。
func (svc *editorService) SegmentDone(payload map[string]any) (map[string]any, error) {
	doc := svc.doc()
	if doc == nil {
		return nil, errors.New("编辑文档已失效")
	}
	token, _ := payload["token"].(string)
	batchID, _ := payload["batchId"].(string)
	if token != doc.token {
		return nil, errors.New("编辑文档已失效")
	}
	doc.segmentMu.Lock()
	defer doc.segmentMu.Unlock()
	batch := doc.segment
	if batch == nil || batch.id != batchID {
		return nil, errors.New("分段导出会话已失效")
	}
	if batch.plan == nil {
		return nil, errors.New("分段还没有计划")
	}
	if batch.state != "ready" || batch.written != len(batch.plan.Segments) {
		return nil, errors.New("分段还没写完，不能算完成")
	}
	batch.state = "done"
	return map[string]any{"ok": true, "dir": batch.dir, "files": batch.written, "bytes": batch.bytes, "total": len(batch.plan.Segments)}, nil
}

// SegmentAbort 停一批：终态不可复活，已写的不删，只如实报数。
func (svc *editorService) SegmentAbort(payload map[string]any) (map[string]any, error) {
	doc := svc.doc()
	if doc == nil {
		return nil, errors.New("编辑文档已失效")
	}
	token, _ := payload["token"].(string)
	batchID, _ := payload["batchId"].(string)
	if token != doc.token {
		return nil, errors.New("编辑文档已失效")
	}
	doc.segmentMu.Lock()
	defer doc.segmentMu.Unlock()
	batch := doc.segment
	if batch == nil || batch.id != batchID {
		return map[string]any{"ok": false, "written": 0}, nil
	}
	switch batch.state {
	case "done", "aborted", "failed":
	default:
		batch.state = "aborted"
	}
	return map[string]any{"ok": true, "written": batch.written, "bytes": batch.bytes, "dir": batch.dir, "state": batch.state}, nil
}

// uniqueSegmentDir 在用户选的目录下新建一个唯一子目录；重名就加序号，绝不复用旧目录。
func uniqueSegmentDir(root string) (string, error) {
	base := "截个图分段-" + time.Now().Format("20060102-150405")
	for n := 1; n <= 50; n++ {
		name := base
		if n > 1 {
			name = fmt.Sprintf("%s-%d", base, n)
		}
		target := filepath.Join(root, name)
		err := os.Mkdir(target, 0o755)
		if err == nil {
			return target, nil
		}
		if !os.IsExist(err) {
			return "", fmt.Errorf("无法新建分段目录：%v", err)
		}
	}
	return "", errors.New("同一秒里已经有太多分段目录，请稍后重试")
}

// writeSegmentExclusive 用独占创建写一段：已存在直接报错，不覆盖。
func writeSegmentExclusive(path string, raw []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

func (svc *editorService) RecognizeText(payload map[string]any) (ocrResult, error) {
	doc := svc.doc()
	if doc == nil {
		return ocrResult{}, errors.New("编辑文档已失效")
	}
	if token, _ := payload["token"].(string); token != doc.token {
		return ocrResult{}, errors.New("识别请求已失效")
	}
	encoded, _ := payload["png"].(string)
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) == 0 {
		return ocrResult{}, errors.New("识别图片为空")
	}
	width, height := jsonInt(payload["width"]), jsonInt(payload["height"])
	return svc.shell.recognize(raw, width, height)
}

func (svc *editorService) CopyText(payload map[string]any) (bool, error) {
	doc := svc.doc()
	if doc == nil {
		return false, errors.New("编辑文档已失效")
	}
	if token, _ := payload["token"].(string); token != doc.token {
		return false, errors.New("识别请求已失效")
	}
	text, _ := payload["text"].(string)
	if err := copyTextToClipboard(text); err != nil {
		return false, err
	}
	return true, nil
}

// jsonInt 把 IPC 过来的数字安全转成 int（JSON 解码后是 float64）。
func jsonInt(value any) int {
	switch v := value.(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return 0
		}
		return int(n)
	default:
		return 0
	}
}

// closeEditor 销毁编辑窗并清文档。
func (s *webShell) closeEditor(reason string) {
	doc := s.editor
	if doc == nil {
		return
	}
	s.editor = nil
	releaseEditor(doc)
}

func releaseEditor(doc *editorDoc) {
	if doc.win != nil {
		win := doc.win
		doc.win = nil
		win.Update(func() { win.Destroy() })
	}
	if doc.done != nil {
		select {
		case <-doc.done:
		default:
			close(doc.done)
		}
	}
}

// nrgbaOf 把任意解码结果转成 NRGBA 副本。
func nrgbaOf(src image.Image) *image.NRGBA {
	if nrgba, ok := src.(*image.NRGBA); ok {
		return nrgba
	}
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			r, g, b2, a := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			i := dst.PixOffset(x, y)
			dst.Pix[i] = uint8(r >> 8)
			dst.Pix[i+1] = uint8(g >> 8)
			dst.Pix[i+2] = uint8(b2 >> 8)
			dst.Pix[i+3] = uint8(a >> 8)
		}
	}
	return dst
}

// selWindowPage 返回选区窗的页面；没有就返回 nil。
func (s *webShell) selWindowPage() *mygo.Page {
	if s.sel == nil || s.sel.win == nil {
		return nil
	}
	return s.sel.win.Page()
}

var (
	editorOpenEvent         = mygo.NewEvent[editorOpenPayload]("shot:editor-open")
	editorCloseRequestEvent = mygo.NewEvent[struct{}]("shot:editor-close-requested")
)

var _ = fmt.Sprintf
var _ = time.Now
