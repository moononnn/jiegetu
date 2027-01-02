package main

import (
	"errors"
	"fmt"
	"image"
	"sync"

	"goapp/internal/gifrecord"
)

// GIF 剪辑：原版编辑页把「裁切后的时间线」逐帧重画成 RGBA 交回来，
// 主进程逐帧量化编码，最后替换掉预览里的那张 GIF。
// 这里只管字节：裁切、删段、点位都发生在页面里。

type gifEditSession struct {
	token    string
	sourceID string
	width    int
	height   int
	frames   int
	duration int
	seen     int
	encoded  int
	elapsed  int

	encoder *gifrecord.Encoder
	mu      sync.Mutex
	closed  bool
}

// Edit 是编辑页的桥方法：begin / frame / finish / abort。
func (svc *gifService) Edit(action string, payload map[string]any) (map[string]any, error) {
	shell := svc.shell
	session := shell.gif
	if session == nil {
		return nil, errors.New("录制已经结束")
	}
	switch action {
	case "begin":
		return shell.beginGIFEdit(session, payload)
	case "frame":
		return shell.writeGIFEditFrame(session, payload)
	case "finish":
		return shell.finishGIFEdit(session)
	case "abort":
		shell.abortGIFEdit(session)
		return map[string]any{"ok": true}, nil
	default:
		return nil, errors.New("不支持的 GIF 编辑操作")
	}
}

// beginGIFEdit 校验这次编辑的尺寸与帧数，开一个编码器。
func (s *webShell) beginGIFEdit(session *webGIFSession, payload map[string]any) (map[string]any, error) {
	session.mu.Lock()
	sourceID := session.token
	session.mu.Unlock()
	if id, _ := payload["sourceId"].(string); id != "" && id != sourceID {
		return nil, errors.New("这段 GIF 已经换掉了")
	}
	width, height := jsonInt(payload["width"]), jsonInt(payload["height"])
	frames, duration := jsonInt(payload["frames"]), jsonInt(payload["durationMs"])
	if width <= 0 || height <= 0 || width > gifPreviewMaxW || height > gifPreviewMaxH {
		return nil, errors.New("编辑尺寸无效")
	}
	// 裁切只能比原来小，不能凭空变出像素。
	if width > session.width || height > session.height {
		return nil, errors.New("编辑尺寸超过了这段 GIF")
	}
	// 上限照原版：帧数不超过 512，时长 10..31000ms 且按 10ms 对齐，帧数不超时长的十分之一。
	if frames < 1 || frames > 512 || duration < 10 || duration > 31000 || duration%10 != 0 || frames > duration/10 {
		return nil, errors.New("编辑帧序列无效")
	}
	if session.edit != nil {
		session.edit.abort()
	}
	encoder, err := gifrecord.NewEncoder(gifrecord.Config{Width: width, Height: height, MaxBytes: gifRecordMaxBytes})
	if err != nil {
		return nil, fmt.Errorf("编辑编码器开不起来：%w", err)
	}
	edit := &gifEditSession{
		token:    newLeaseToken(),
		sourceID: sourceID,
		width:    width,
		height:   height,
		frames:   frames,
		duration: duration,
		encoder:  encoder,
	}
	session.mu.Lock()
	session.edit = edit
	session.mu.Unlock()
	return map[string]any{"token": edit.token, "width": width, "height": height, "frames": frames}, nil
}

// writeGIFEditFrame 收一帧 RGBA：量化为调色板图再交给编码器。
func (s *webShell) writeGIFEditFrame(session *webGIFSession, payload map[string]any) (map[string]any, error) {
	session.mu.Lock()
	edit := session.edit
	session.mu.Unlock()
	if edit == nil {
		return nil, errors.New("编辑会话已失效")
	}
	if token, _ := payload["token"].(string); token != edit.token {
		return nil, errors.New("编辑会话已失效")
	}
	edit.mu.Lock()
	defer edit.mu.Unlock()
	if edit.closed {
		return nil, errors.New("编辑已经结束")
	}
	raw, err := clipBytesPayload(payload, "rgba")
	if err != nil {
		return nil, err
	}
	need := edit.width * edit.height * 4
	if len(raw) != need {
		return nil, fmt.Errorf("这一帧像素长度不对：%d，应当是 %d", len(raw), need)
	}
	elapsed := jsonInt(payload["elapsedMs"])
	// 页面给的是累计时间戳（首帧必须 0，后续递增），不是单帧时长。
	if edit.seen == 0 {
		if elapsed != 0 {
			return nil, errors.New("第一帧的时间戳应当是 0")
		}
	} else if elapsed < edit.elapsed+10 {
		return nil, errors.New("帧时间不能回退")
	}
	if elapsed >= edit.duration {
		return nil, fmt.Errorf("帧时间超出了总时长（%dms）", edit.duration)
	}
	if edit.seen >= edit.frames {
		return nil, errors.New("帧数超过了这次编辑的上限")
	}
	edit.elapsed = elapsed
	img := &image.NRGBA{Pix: raw, Stride: edit.width * 4, Rect: image.Rect(0, 0, edit.width, edit.height)}
	paletted, err := quantizeGIFFrame(img, false, nil)
	if err != nil {
		return nil, fmt.Errorf("这一帧量化失败：%w", err)
	}
	if err := edit.encoder.FrameOwned(paletted, edit.elapsed); err != nil {
		return nil, fmt.Errorf("这一帧编码失败：%w", err)
	}
	edit.seen++
	return map[string]any{"ok": true, "frame": edit.seen}, nil
}

// finishGIFEdit 收尾：出新 GIF，替换预览。
func (s *webShell) finishGIFEdit(session *webGIFSession) (map[string]any, error) {
	session.mu.Lock()
	edit := session.edit
	session.mu.Unlock()
	if edit == nil {
		return nil, errors.New("编辑会话已失效")
	}
	edit.mu.Lock()
	if edit.closed {
		edit.mu.Unlock()
		return nil, errors.New("编辑已经结束")
	}
	edit.closed = true
	// 总时长用页面声明的裁后时长，最后一帧的停留就靠它算。
	data, err := edit.encoder.Finish(edit.duration)
	seen := edit.seen
	edit.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("生成 GIF 失败：%w", err)
	}
	if seen == 0 || len(data) == 0 {
		return nil, errors.New("没有可生成的帧")
	}
	session.mu.Lock()
	session.data = data
	session.width = edit.width
	session.height = edit.height
	session.mode = "preview"
	session.edit = nil
	session.mu.Unlock()
	s.pushGIFStatus(session, gifStatus{Mode: "preview", Width: edit.width, Height: edit.height, Message: "已应用编辑，可保存或复制"})
	s.pushGIFPreview(session)
	return map[string]any{"ok": true, "frames": seen}, nil
}

// abortGIFEdit 丢掉这次编辑，原预览不动。
func (s *webShell) abortGIFEdit(session *webGIFSession) {
	session.mu.Lock()
	edit := session.edit
	session.edit = nil
	session.mu.Unlock()
	if edit != nil {
		edit.mu.Lock()
		if !edit.closed {
			edit.encoder.Cancel()
			edit.closed = true
		}
		edit.mu.Unlock()
	}
}

func (e *gifEditSession) abort() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return
	}
	e.encoder.Cancel()
	e.closed = true
}
