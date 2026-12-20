package main

import (
	_ "embed"
	"errors"
	"strings"

	"github.com/egoist/mygo"
)

// —— 一摞编辑文字 ——
// 面板里的文字卡点一下，收起面板，打开纸色文字编辑小窗（不铺满屏）：
// 原来的整段文字放进文本框，改完点「存回一摞」替换原来那一项，位置与勾选不变；
// 点「取消」、右上角叉叉或按 Esc 原样回到面板。编辑期间暂停一摞的过期计时并注销 Ctrl+V。

//go:embed webstashtextedit.js
var webStashTextEditPreloadScript string

const (
	stashTextEditorWidth  = 560
	stashTextEditorHeight = 400
	stashTextEditorGap    = 8
)

type stashTextEditorPayload struct {
	ID   int64  `json:"id"`
	Text string `json:"text"`
}

var stashTextOpenEvent = mygo.NewEvent[stashTextEditorPayload]("stash:text-open")

// stashTextEditorWindowBounds 给编辑窗一个居中在工作区里的纸色小窗，尺寸不超出工作区。
func stashTextEditorWindowBounds(work mygo.Rectangle) mygo.Rectangle {
	if work.Width <= 0 || work.Height <= 0 {
		work = mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 720}
	}
	maxW := work.Width - stashTextEditorGap*2
	if maxW < 1 {
		maxW = work.Width
	}
	maxH := work.Height - stashTextEditorGap*2
	if maxH < 1 {
		maxH = work.Height
	}
	winW, winH := stashTextEditorWidth, stashTextEditorHeight
	if winW > maxW {
		winW = maxW
	}
	if winH > maxH {
		winH = maxH
	}
	x := work.X + (work.Width-winW)/2
	y := work.Y + (work.Height-winH)/2
	return mygo.Rectangle{X: x, Y: y, Width: winW, Height: winH}
}

func normalizeStashText(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	return strings.ReplaceAll(value, "\r", "\n")
}

// replaceText 把编辑后的文字换回原来那一项（只改文字；ID、顺序和勾选不变）。
func (svc *stashService) replaceText(id int64, text string) error {
	svc.mu.Lock()
	err := svc.replaceTextLocked(id, text)
	svc.mu.Unlock()
	if err != nil {
		return err
	}
	svc.recordStashEdited(stashKindText, normalizeStashText(text), nil)
	svc.syncStashRecord()
	return nil
}

func (svc *stashService) replaceTextLocked(id int64, text string) error {
	text = normalizeStashText(text)
	if strings.TrimSpace(text) == "" {
		return errors.New("文字不能为空")
	}
	for _, item := range svc.items {
		if item.ID != id {
			continue
		}
		if item.Kind != stashKindText {
			return errors.New("这一项不是文字")
		}
		svc.bytes -= item.sizeBytes()
		item.Text = text
		item.Key = stashKeyOfText(text)
		item.Asset = ""
		svc.bytes += item.sizeBytes()
		return nil
	}
	return errors.New("这段文字已经不在这一摞里了")
}

// openStashTextEditor 给文字卡开编辑窗；存回或取消后收起并回到面板。
func (svc *stashService) openStashTextEditor(id int64, text string, panelBounds mygo.Rectangle, panelOK bool, anchor stashAnchor) error {
	work := stashPreviewWorkArea(panelBounds, panelOK, anchor, stashDisplaysSnapshot())
	bounds := stashTextEditorWindowBounds(work)
	payload := stashTextEditorPayload{ID: id, Text: text}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             "截个图 · 编辑文字",
		X:                 bounds.X,
		Y:                 bounds.Y,
		Width:             bounds.Width,
		Height:            bounds.Height,
		UseContentSize:    true,
		Frameless:         true,
		Transparent:       true,
		BackgroundColor:   "#00000000",
		DisableShadow:     true,
		Hidden:            true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		URL:               "/renderer/stash-text-edit.html",
		Page: mygo.PageOptions{
			PreloadScript: webStashTextEditPreloadScript,
			DevTools:      mygo.DevToolsEnabled,
		},
	})
	if win == nil {
		return errors.New("文字编辑窗创建失败")
	}
	svc.mu.Lock()
	svc.textWin = win
	svc.textEditID = id
	svc.textPayload = payload
	svc.mu.Unlock()

	win.OnClose(func(e *mygo.CloseEvent) {
		if svc.shell != nil && svc.shell.quitting {
			return
		}
		e.PreventDefault()
		svc.finishStashTextEditor(win)
	})
	win.OnClosed(func() { svc.finishStashTextEditor(win) })
	win.Page().OnDOMReady(func() { svc.sendStashTextEditorOpen(win) })
	win.Show()
	win.Focus()
	diag.Record("stash-text-edit-open", map[string]any{
		"itemId": id, "length": len([]rune(text)),
		"x": bounds.X, "y": bounds.Y, "windowWidth": bounds.Width, "windowHeight": bounds.Height,
		"workWidth": work.Width, "workHeight": work.Height,
	})
	return nil
}

func (svc *stashService) sendStashTextEditorOpen(win *mygo.Window) {
	svc.mu.Lock()
	if svc.textWin != win {
		svc.mu.Unlock()
		return
	}
	payload := svc.textPayload
	svc.mu.Unlock()
	_ = stashTextOpenEvent.EmitPage(win.Page(), payload)
}

// SaveText 由文字编辑窗点「存回一摞」调用：替换原来那一项，收起编辑窗并回到面板。
func (svc *stashService) SaveText(id int64, text string) stashActionResult {
	if svc == nil {
		return stashActionResult{OK: false, Message: "这一摞还没准备好"}
	}
	text = normalizeStashText(text)
	if strings.TrimSpace(text) == "" {
		return stashActionResult{OK: false, Message: "文字不能为空，点「取消」回到一摞"}
	}
	svc.mu.Lock()
	if svc.textWin == nil || svc.textEditID != id {
		svc.mu.Unlock()
		return stashActionResult{OK: false, Message: "这段文字不在编辑状态，回到一摞再看看"}
	}
	if err := svc.replaceTextLocked(id, text); err != nil {
		svc.mu.Unlock()
		return stashActionResult{OK: false, Message: err.Error()}
	}
	win := svc.textWin
	svc.textWin = nil
	svc.textEditID = 0
	svc.textPayload = stashTextEditorPayload{}
	svc.mu.Unlock()
	if win != nil && !win.IsDestroyed() {
		win.Update(func() { win.Destroy() })
	}
	svc.recordStashEdited(stashKindText, text, nil)
	svc.syncStashRecord()
	svc.pushState()
	svc.finishEditing(id)
	return stashActionResult{OK: true}
}

// CancelTextEdit 由文字编辑窗点「取消」、右上角叉叉或按 Esc 调用：原样回到面板。
func (svc *stashService) CancelTextEdit() stashActionResult {
	if svc == nil {
		return stashActionResult{OK: true}
	}
	svc.mu.Lock()
	win := svc.textWin
	svc.mu.Unlock()
	svc.finishStashTextEditor(win)
	return stashActionResult{OK: true}
}

// finishStashTextEditor 收掉文字编辑窗（不保存）并恢复一摞的计时与 Ctrl+V，回到面板。
func (svc *stashService) finishStashTextEditor(win *mygo.Window) {
	if svc == nil {
		return
	}
	svc.mu.Lock()
	if win != nil && svc.textWin != win {
		svc.mu.Unlock()
		return
	}
	if svc.textWin == nil && svc.textEditID == 0 {
		svc.mu.Unlock()
		return
	}
	targetWin := svc.textWin
	id := svc.textEditID
	svc.textWin = nil
	svc.textEditID = 0
	svc.textPayload = stashTextEditorPayload{}
	svc.mu.Unlock()
	if targetWin != nil && !targetWin.IsDestroyed() {
		targetWin.Update(func() { targetWin.Destroy() })
	}
	if id <= 0 {
		svc.mu.Lock()
		svc.editing = false
		svc.mu.Unlock()
		svc.scheduleCurrent()
		svc.syncHotkey()
		return
	}
	svc.finishEditing(id)
}
