package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	_ "embed"
)

// 视频剪辑：原版 `video-editor.html` 负责时间轴与裁剪交互，导出交给一扇独立的
// 隐藏页（`video-built-in-export.html`）用 WebCodecs 重编码，主进程只做三件事：
// 交出原片、收成品、打开另存窗口。不需要外部 ffmpeg。

//go:embed webvideoeditor.js
var webVideoEditorPreloadScript string

//go:embed webvideoexport.js
var webVideoExportPreloadScript string

// videoEditorSession 是一轮剪辑：原片、成品、窗口与保存状态。
type videoEditorSession struct {
	token     string
	original  []byte
	mimeType  string
	extension string
	hasAudio  bool
	warning   string

	loaded bool
	saving bool
	win    *mygo.Window
	owner  *videoSession

	mu sync.Mutex
}

// videoExportJob 是一次本地导出：等隐藏页把成品交回来。
type videoExportJob struct {
	original []byte
	hasAudio bool
	mimeType string
	ext      string
	plan     videoEditPlan

	result chan videoExportResult
}

type videoExportResult struct {
	bytes   []byte
	ext     string
	mime    string
	code    string
	message string
}

type videoEditorService struct {
	shell *webShell
}

type videoExportService struct {
	shell *webShell
}

// —— 打开剪辑页 ——

// openVideoEditor 由录制流程调用：把原片交给剪辑页，等用户裁剪或保存原片。
func (s *webShell) openVideoEditor(original []byte, mimeType, extension string, hasAudio bool, warning string, owner *videoSession) error {
	if s.videoEditor != nil {
		return errors.New("已经有一轮剪辑在进行")
	}
	session := &videoEditorSession{
		token:     newLeaseToken(),
		original:  original,
		mimeType:  mimeType,
		extension: extension,
		hasAudio:  hasAudio,
		warning:   warning,
		owner:     owner,
	}
	s.videoEditor = session
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             "截个图 · 视频剪辑",
		Width:             1180,
		Height:            760,
		MinWidth:          760,
		MinHeight:         520,
		TitleBarStyle:     mygo.TitleBarHidden,
		TitleBarHeight:    40,
		HideWindowButtons: true,
		DisableMaximize:   true,
		BackgroundColor:   "light-dark(#fbf8f2, #17231f)",
		URL:               "/renderer/video-editor.html",
		Page: mygo.PageOptions{
			PreloadScript: webVideoEditorPreloadScript,
			DevTools:      mygo.DevToolsEnabled,
		},
	})
	if win == nil {
		s.videoEditor = nil
		return errors.New("剪辑页创建失败")
	}
	session.win = win
	win.OnClose(func(e *mygo.CloseEvent) {
		// Native close follows the same confirmation path as the page button.
		e.PreventDefault()
		if page := win.Page(); page != nil {
			_ = videoEditorCloseEvent.EmitPage(page, struct{}{})
		}
	})
	win.OnClosed(func() { s.videoEditorClosed(session) })
	// 自检时只建不显。
	if !s.quietUI {
		win.Show()
	}
	return nil
}

// 正常保存、明确放弃都已由 finishEditor 解除绑定。只恢复意外关闭的那一轮。
func (s *webShell) videoEditorClosed(editor *videoEditorSession) {
	if s.videoEditor != editor {
		return
	}
	s.videoEditor = nil
	owner := editor.owner
	if owner == nil || (s.video != nil && s.video != owner) {
		return
	}
	owner.mu.Lock()
	if owner.closed || owner.result == nil {
		owner.mu.Unlock()
		s.restoreSelectionWindow()
		return
	}
	owner.mode = "unsaved"
	indicator := owner.indicatorWin
	owner.mu.Unlock()
	s.video = owner
	if indicator != nil && !indicator.IsDestroyed() {
		indicator.Show()
	}
	s.pushVideoIndicator(owner, "编辑器已关闭，原视频保留，可重试保存", "unsaved")
}

// —— 剪辑页桥 ——

func (svc *videoEditorService) current() *videoEditorSession { return svc.shell.videoEditor }

// Load 交原片：只在第一次调用时给字节，避免重复超大负载。
func (svc *videoEditorService) Load() (map[string]any, error) {
	session := svc.current()
	if session == nil {
		return nil, errors.New("剪辑页已失效")
	}
	session.mu.Lock()
	first := !session.loaded
	session.loaded = true
	bytesCopy := session.original
	session.mu.Unlock()
	if !first {
		return nil, errors.New("视频已加载")
	}
	return map[string]any{
		"bytes":             base64.StdEncoding.EncodeToString(bytesCopy),
		"mimeType":          session.mimeType,
		"originalExtension": session.extension,
		"warning":           session.warning,
	}, nil
}

// SaveOriginal 不裁剪，直接把录好的原片存下来。
func (svc *videoEditorService) SaveOriginal() (map[string]any, error) {
	session := svc.current()
	if session == nil {
		return nil, errors.New("剪辑页已失效")
	}
	if !session.beginSave() {
		return map[string]any{"saved": false, "message": "正在处理，请稍候"}, nil
	}
	defer session.endSave()
	return svc.saveVideo(session, session.original, session.extension), nil
}

// ExportEdit 按裁剪计划重编码：起一扇隐藏导出页，等它交字节。
func (svc *videoEditorService) ExportEdit(payload map[string]any) (map[string]any, error) {
	shell := svc.shell
	session := svc.current()
	if session == nil {
		return nil, errors.New("剪辑页已失效")
	}
	plan, err := videoPlanFromPayload(payload)
	if err != nil {
		var codeErr *videoEditError
		if errors.As(err, &codeErr) {
			return map[string]any{"saved": false, "code": codeErr.Code, "message": codeErr.Message}, nil
		}
		return nil, err
	}
	if plan.NoOp {
		return svc.SaveOriginal()
	}
	if !session.beginSave() {
		return map[string]any{"saved": false, "code": "export-busy", "message": "正在处理，请稍候"}, nil
	}
	defer session.endSave()
	job, err := shell.exportVideoLocally(session.original, session.hasAudio, session.mimeType, plan)
	if err != nil {
		return map[string]any{"saved": false, "code": "export-failed", "message": err.Error()}, nil
	}
	if job.code != "" {
		return map[string]any{"saved": false, "code": job.code, "message": videoExportMessage(job.code)}, nil
	}
	return svc.saveVideo(session, job.bytes, job.ext), nil
}

// Close 关剪辑页；discard 为真表示用户确认放弃未导出的改动。
func (svc *videoEditorService) Close(discard bool) (map[string]any, error) {
	session := svc.current()
	if session == nil {
		return map[string]any{"closed": false}, nil
	}
	session.mu.Lock()
	busy := session.saving
	session.mu.Unlock()
	if busy {
		return map[string]any{"closed": false, "message": "正在保存，请稍候"}, nil
	}
	if !discard {
		return map[string]any{"closed": false, "confirmationRequired": true}, nil
	}
	svc.finishEditor(session, "video-editor-discard")
	return map[string]any{"closed": true}, nil
}

// —— 本地导出页 ——

// exportVideoLocally 起一扇隐藏页做重编码，等它把字节交回来。
func (s *webShell) exportVideoLocally(original []byte, hasAudio bool, mimeType string, plan videoEditPlan) (videoExportResult, error) {
	job := &videoExportJob{
		original: original,
		hasAudio: hasAudio,
		mimeType: mimeType,
		plan:     plan,
		result:   make(chan videoExportResult, 1),
	}
	s.videoExport = job
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           "截个图 · 本地导出",
		Width:           200,
		Height:          150,
		Hidden:          true,
		BackgroundColor: "#000000",
		URL:             "/renderer/video-built-in-export.html",
		Page: mygo.PageOptions{
			PreloadScript: webVideoExportPreloadScript,
			DevTools:      mygo.DevToolsEnabled,
		},
	})
	if win == nil {
		s.videoExport = nil
		return videoExportResult{}, errors.New("导出页创建失败")
	}
	// 导出页自己会跑完并调 Complete；这里只等结果加上一条超时保险。
	var result videoExportResult
	select {
	case result = <-job.result:
	case <-time.After(150 * time.Second):
		result = videoExportResult{code: "export-failed", message: "导出超时"}
	}
	mygo.RunOnMain(func() {
		if !win.IsDestroyed() {
			win.Close()
		}
	})
	s.videoExport = nil
	return result, nil
}

// Load 给导出页原片与裁剪计划。
func (svc *videoExportService) Load() (map[string]any, error) {
	job := svc.shell.videoExport
	if job == nil {
		return nil, errors.New("没有正在进行的导出")
	}
	return map[string]any{
		"original": map[string]any{
			"bytes":    base64.StdEncoding.EncodeToString(job.original),
			"hasAudio": job.hasAudio,
			"mimeType": job.mimeType,
			"extension": func() string {
				if len(job.original) > 8 && string(job.original[4:8]) == "ftyp" {
					return "mp4"
				}
				return "webm"
			}(),
		},
		"plan": map[string]any{
			"durationMs": job.plan.DurationMs,
			"ranges":     job.plan.Spans,
			"totalMs":    job.plan.TotalMs,
		},
	}, nil
}

// Complete 收成品。
func (svc *videoExportService) Complete(payload map[string]any) (bool, error) {
	job := svc.shell.videoExport
	if job == nil {
		return false, errors.New("没有正在进行的导出")
	}
	encoded, _ := payload["bytes"].(string)
	raw, err := base64.StdEncoding.DecodeString(encoded)
	var result videoExportResult
	if err != nil || len(raw) == 0 {
		result = videoExportResult{code: "export-encoder", message: "导出结果无效"}
	} else {
		ext, _ := payload["extension"].(string)
		if ext != "mp4" && ext != "webm" {
			ext = "mp4"
		}
		mime, _ := payload["mimeType"].(string)
		result = videoExportResult{bytes: raw, ext: ext, mime: mime}
	}
	select {
	case job.result <- result:
	default:
	}
	return true, nil
}

// Fail 收失败码。
func (svc *videoExportService) Fail(code string) (bool, error) {
	job := svc.shell.videoExport
	if job == nil {
		return false, nil
	}
	select {
	case job.result <- videoExportResult{code: code, message: videoExportMessage(code)}:
	default:
	}
	return true, nil
}

// videoExportMessage 把子码翻成人话，页面直接显示。
func videoExportMessage(code string) string {
	switch code {
	case "export-input":
		return "这段视频读不出来，导出没法开始"
	case "export-timing":
		return "时间轴和画面对不上，导出没做"
	case "export-encoder":
		return "这台机器没能编出合适的视频"
	case "export-busy":
		return "上一次导出还没结束"
	case "timeline-too-short":
		return "保留的画面太短了，再调整一下"
	case "timeline-too-many-cuts":
		return "删除的段数太多，先合并几段"
	case "timeline-invalid":
		return "剪辑参数不对"
	default:
		return "导出失败了，原片还留着，可以重试"
	}
}

// videoPlanFromPayload 把页面交的剪辑参数转成保留片段。
func videoPlanFromPayload(payload map[string]any) (videoEditPlan, error) {
	if payload == nil {
		return videoEditPlan{}, &videoEditError{Code: "timeline-invalid", Message: "剪辑参数缺失"}
	}
	allowed := map[string]bool{"durationMs": true, "startMs": true, "endMs": true, "cuts": true, "cutStartMs": true, "cutEndMs": true}
	for key := range payload {
		if !allowed[key] {
			return videoEditPlan{}, &videoEditError{Code: "timeline-invalid", Message: "剪辑参数包含未知字段"}
		}
	}
	duration, ok1 := clipInt64(payload["durationMs"])
	start, ok2 := clipInt64(payload["startMs"])
	end, ok3 := clipInt64(payload["endMs"])
	if !ok1 || !ok2 || !ok3 {
		return videoEditPlan{}, &videoEditError{Code: "timeline-invalid", Message: "剪辑时间必须是整数毫秒"}
	}
	legacy := payload["cutStartMs"] != nil || payload["cutEndMs"] != nil
	listed := payload["cuts"] != nil
	if legacy && listed {
		return videoEditPlan{}, &videoEditError{Code: "timeline-invalid", Message: "不能同时提交单段删除和删除列表"}
	}
	var cuts []videoSpan
	if listed {
		list, ok := payload["cuts"].([]any)
		if !ok {
			return videoEditPlan{}, &videoEditError{Code: "timeline-invalid", Message: "删除区间必须是数组"}
		}
		for _, item := range list {
			entry, ok := item.(map[string]any)
			if !ok {
				return videoEditPlan{}, &videoEditError{Code: "timeline-invalid", Message: "删除区间无效"}
			}
			from, okFrom := clipInt64(entry["startMs"])
			to, okTo := clipInt64(entry["endMs"])
			if !okFrom || !okTo {
				return videoEditPlan{}, &videoEditError{Code: "timeline-invalid", Message: "删除区间无效"}
			}
			cuts = append(cuts, videoSpan{StartMs: int(from), EndMs: int(to)})
		}
		if list == nil {
			cuts = []videoSpan{}
		}
	}
	var remove *videoSpan
	if legacy {
		from, okFrom := clipInt64(payload["cutStartMs"])
		to, okTo := clipInt64(payload["cutEndMs"])
		if !okFrom || !okTo {
			return videoEditPlan{}, &videoEditError{Code: "timeline-invalid", Message: "单段删除需要同时给出起止时间"}
		}
		remove = &videoSpan{StartMs: int(from), EndMs: int(to)}
	}
	return normalizeVideoEdit(int(duration), int(start), int(end), cuts, remove)
}

func (s *videoEditorSession) beginSave() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saving {
		return false
	}
	s.saving = true
	return true
}

func (s *videoEditorSession) endSave() {
	s.mu.Lock()
	s.saving = false
	s.mu.Unlock()
}

func (svc *videoEditorService) finishEditor(session *videoEditorSession, reason string) {
	if svc.current() != session {
		return
	}
	svc.shell.videoEditor = nil
	if owner := session.owner; owner != nil {
		owner.mu.Lock()
		owner.closed = true
		owner.result = nil
		indicator := owner.indicatorWin
		owner.indicatorWin = nil
		owner.mu.Unlock()
		if indicator != nil && !indicator.IsDestroyed() {
			indicator.Close()
		}
	}
	svc.shell.closeSelection(reason)
	if win := session.win; win != nil && !win.IsDestroyed() {
		// The selection is already confirmed; bypass the native close callback.
		win.Destroy()
	}
}

// videoSaveTarget 是一次「选路径再排他写」的落盘请求：剪辑页与录制浮条共用同一套
// 另存框与写入规则，但这里不认任何剪辑会话，只认调用方给的字节与有效性。
type videoSaveTarget struct {
	parent    *mygo.Window
	data      []byte
	extension string
	warning   string
	// valid 在另存框返回后问一次：会话已经被换掉或关掉时，这次回调已经过期。
	valid func() bool
}

// saveVideoFile 弹另存框并用 O_EXCL 排他写盘；取消与写失败都不动已有文件。
func (s *webShell) saveVideoFile(target videoSaveTarget) map[string]any {
	ext := target.extension
	if len(target.data) == 0 || (ext != "mp4" && ext != "webm") {
		return map[string]any{"saved": false, "message": "没有可保存的视频"}
	}
	name := "录制-" + time.Now().UTC().Format("2006-01-02T15-04-05") + "." + ext
	title := "保存视频"
	if target.warning != "" {
		title = target.warning + "：" + title
	}
	path, err := saveDialogFunc(mygo.SaveDialogOptions{
		Parent: target.parent, Title: title, DefaultPath: filepath.Join(s.resolveSaveFolder(), name),
		Filters: []mygo.FileFilter{{Name: strings.ToUpper(ext) + " 视频", Extensions: []string{ext}}},
	})
	if err != nil {
		return map[string]any{"saved": false, "message": "无法打开保存窗口，原片仍保留"}
	}
	if path == "" || (target.valid != nil && !target.valid()) {
		return map[string]any{"saved": false, "canceled": true, "message": "已取消保存，录制结果保留"}
	}
	if !strings.EqualFold(filepath.Ext(path), "."+ext) {
		return map[string]any{"saved": false, "code": "save-path", "message": "保存扩展名需与视频格式一致"}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return map[string]any{"saved": false, "code": "disk-exists", "message": "文件已经存在，换一个文件名再保存"}
	}
	if err == nil {
		_, err = f.Write(target.data)
		err = errors.Join(err, f.Close())
		if err != nil {
			_ = os.Remove(path) // only the partial file we just created
		}
	}
	if err != nil {
		return map[string]any{"saved": false, "code": "disk-write", "message": "保存失败，原片仍保留，可重试"}
	}
	return map[string]any{"saved": true, "file": path}
}

func (svc *videoEditorService) saveVideo(session *videoEditorSession, data []byte, ext string) map[string]any {
	result := svc.shell.saveVideoFile(videoSaveTarget{
		parent:    session.win,
		data:      data,
		extension: ext,
		warning:   session.warning,
		valid:     func() bool { return svc.current() == session },
	})
	if result["saved"] == true {
		svc.finishEditor(session, "video-saved")
	}
	return result
}

var _ = json.Marshal
