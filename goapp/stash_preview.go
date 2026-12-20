package main

import (
	_ "embed"
	"encoding/base64"
	"errors"
	"math"
	"time"

	"github.com/egoist/mygo"
)

// —— 一撂看大图 ——
// 面板里的图片缩略图点一下，弹出浮在图所在显示器中间的小窗（不铺满屏幕）：
// 图片适应窗口居中，可滚轮缩放、按住拖动、双击在适应与 2 倍之间切换；
// Esc / 返回回到面板。看大图期间暂停一摞的过期计时并注销 Ctrl+V，
// 关掉后恢复计时并回到面板（若是切到别的程序导致失焦，只收起看图窗，不抢焦点）。

//go:embed webstashpreview.js
var webStashPreviewPreloadScript string

type stashPreviewPayload struct {
	DataURL string `json:"dataUrl"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
}

var stashPreviewOpenEvent = mygo.NewEvent[stashPreviewPayload]("stash:preview-open")

// stashPreviewWorkArea 找看图窗该出现在哪块工作区：优先面板当前所在的显示器（DIP 坐标），
// 面板位置不可用时退回目标窗口所在的显示器，再退回主屏。
func stashPreviewWorkArea(panelBounds mygo.Rectangle, panelOK bool, anchor stashAnchor, displays []stashDisplayInfo) mygo.Rectangle {
	if len(displays) > 0 {
		if panelOK && panelBounds.Width > 0 && panelBounds.Height > 0 {
			centerX := panelBounds.X + panelBounds.Width/2
			centerY := panelBounds.Y + panelBounds.Height/2
			for _, display := range displays {
				bounds := display.DIPBounds
				if centerX >= bounds.X && centerX < bounds.X+bounds.Width && centerY >= bounds.Y && centerY < bounds.Y+bounds.Height &&
					display.DIPWorkArea.Width > 0 && display.DIPWorkArea.Height > 0 {
					return display.DIPWorkArea
				}
			}
		}
		if anchor.Window.Dx() > 0 && anchor.Window.Dy() > 0 {
			if display, ok := stashDisplayForRect(anchor.Window, displays); ok &&
				display.DIPWorkArea.Width > 0 && display.DIPWorkArea.Height > 0 {
				return display.DIPWorkArea
			}
		}
		for _, display := range displays {
			if display.Primary && display.DIPWorkArea.Width > 0 && display.DIPWorkArea.Height > 0 {
				return display.DIPWorkArea
			}
		}
		for _, display := range displays {
			if display.DIPWorkArea.Width > 0 && display.DIPWorkArea.Height > 0 {
				return display.DIPWorkArea
			}
		}
	}
	return mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 720}
}

// stashPreviewWindowBounds 按图片尺寸给一个浮在工作区中间的小窗：
// 不铺满屏幕，宽最多工作区的 68%（上限 1080 DIP），高最多 72%（上限 780 DIP）；
// 图片按像素折成适应舞台的大小，窗口外框再加标题栏 44 与底栏 40。
func stashPreviewWindowBounds(work mygo.Rectangle, imageW, imageH int) mygo.Rectangle {
	if work.Width <= 0 || work.Height <= 0 {
		work = mygo.Rectangle{X: 0, Y: 0, Width: 1280, Height: 720}
	}
	maxW := int(float64(work.Width) * 0.68)
	if maxW > 1080 {
		maxW = 1080
	}
	if maxW > work.Width {
		maxW = work.Width
	}
	maxH := int(float64(work.Height) * 0.72)
	if maxH > 780 {
		maxH = 780
	}
	if maxH > work.Height {
		maxH = work.Height
	}
	minW := 380
	if minW > maxW {
		minW = maxW
	}
	minH := 280
	if minH > maxH {
		minH = maxH
	}
	winW, winH := minW, minH
	if imageW > 0 && imageH > 0 {
		maxStageW := maxW - stashPreviewChromeW
		maxStageH := maxH - stashPreviewChromeH
		if maxStageW < 100 {
			maxStageW = 100
		}
		if maxStageH < 100 {
			maxStageH = 100
		}
		fit := math.Min(1, math.Min(float64(maxStageW)/float64(imageW), float64(maxStageH)/float64(imageH)))
		winW = int(math.Floor(float64(imageW)*fit)) + stashPreviewChromeW
		winH = int(math.Floor(float64(imageH)*fit)) + stashPreviewChromeH
		if winW < minW {
			winW = minW
		}
		if winW > maxW {
			winW = maxW
		}
		if winH < minH {
			winH = minH
		}
		if winH > maxH {
			winH = maxH
		}
	}
	x := work.X + (work.Width-winW)/2
	y := work.Y + (work.Height-winH)/2
	return mygo.Rectangle{X: x, Y: y, Width: winW, Height: winH}
}

func (svc *stashService) capturePanelBounds() (mygo.Rectangle, bool) {
	win := svc.window()
	if win == nil || win.IsDestroyed() {
		return mygo.Rectangle{}, false
	}
	bounds := win.Bounds()
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return mygo.Rectangle{}, false
	}
	return bounds, true
}

// View 由面板图片缩略图点击调用：收起面板，打开覆盖同一块屏幕工作区的看图窗。
func (svc *stashService) View(id int64) stashActionResult {
	if svc == nil || svc.shell == nil {
		return stashActionResult{OK: false, Message: "大图窗还没准备好"}
	}
	svc.mu.Lock()
	if svc.viewing {
		svc.mu.Unlock()
		return stashActionResult{OK: false, Message: "大图已经开着了"}
	}
	if svc.editing || svc.busy {
		svc.mu.Unlock()
		return stashActionResult{OK: false, Message: "先把正在编辑或粘贴的事做完"}
	}
	var target *stashItem
	for _, item := range svc.items {
		if item.ID == id && item.Kind == stashKindImage {
			target = item
			break
		}
	}
	if target == nil || len(target.PNG) == 0 {
		svc.mu.Unlock()
		return stashActionResult{OK: false, Message: "这张图已经不在这一摞里了"}
	}
	data := append([]byte(nil), target.PNG...)
	width, height := target.Width, target.Height
	if width <= 0 || height <= 0 {
		if info, ok := inspectStashImage(data); ok {
			width, height = info.Width, info.Height
		}
	}
	anchor := svc.anchor
	svc.viewing = true
	svc.timerGen++
	if svc.timer != nil {
		svc.timer.Stop()
		svc.timer = nil
	}
	svc.mu.Unlock()

	panelBounds, panelOK := svc.capturePanelBounds()
	svc.hidePanel()
	svc.syncHotkey()
	if err := svc.openStashPreviewWindow(id, data, width, height, panelBounds, panelOK, anchor); err != nil {
		svc.mu.Lock()
		svc.viewing = false
		svc.viewWin = nil
		svc.viewPayload = stashPreviewPayload{}
		if len(svc.items) > 0 {
			svc.lastCopy = svc.timeNow()
		}
		svc.mu.Unlock()
		svc.scheduleCurrent()
		svc.syncHotkey()
		svc.showPanel()
		return stashActionResult{OK: false, Message: "大图窗没能打开：" + err.Error()}
	}
	return stashActionResult{OK: true}
}

func (svc *stashService) openStashPreviewWindow(id int64, data []byte, width, height int, panelBounds mygo.Rectangle, panelOK bool, anchor stashAnchor) error {
	if len(data) == 0 {
		return errors.New("这张图是空的")
	}
	work := stashPreviewWorkArea(panelBounds, panelOK, anchor, stashDisplaysSnapshot())
	bounds := stashPreviewWindowBounds(work, width, height)
	payload := stashPreviewPayload{
		DataURL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(data),
		Width:   width,
		Height:  height,
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             "截个图 · 看大图",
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
		URL:               "/renderer/stash-preview.html",
		Page: mygo.PageOptions{
			PreloadScript: webStashPreviewPreloadScript,
			DevTools:      mygo.DevToolsEnabled,
		},
	})
	if win == nil {
		return errors.New("看图窗创建失败")
	}
	svc.mu.Lock()
	svc.viewWin = win
	svc.viewPayload = payload
	svc.mu.Unlock()

	win.OnClose(func(e *mygo.CloseEvent) {
		if svc.shell != nil && svc.shell.quitting {
			return
		}
		e.PreventDefault()
		svc.finishStashPreview(win, true)
	})
	win.OnClosed(func() { svc.finishStashPreview(win, false) })
	win.OnBlur(func() {
		go func() {
			time.Sleep(90 * time.Millisecond)
			if win.IsDestroyed() {
				return
			}
			svc.mu.Lock()
			stillViewing := svc.viewing && svc.viewWin == win
			svc.mu.Unlock()
			if stillViewing && !win.IsFocused() {
				// 切到别的程序：收起看图窗，让一摞按空白面板那样留在后台等 Ctrl+V。
				svc.finishStashPreview(win, false)
			}
		}()
	})
	win.Page().OnDOMReady(func() { svc.sendStashPreviewOpen(win) })
	win.Show()
	win.Focus()
	diag.Record("stash-preview-open", map[string]any{
		"itemId": id, "width": width, "height": height,
		"x": bounds.X, "y": bounds.Y, "windowWidth": bounds.Width, "windowHeight": bounds.Height,
		"workWidth": work.Width, "workHeight": work.Height,
	})
	return nil
}

func (svc *stashService) sendStashPreviewOpen(win *mygo.Window) {
	svc.mu.Lock()
	if svc.viewWin != win {
		svc.mu.Unlock()
		return
	}
	payload := svc.viewPayload
	svc.mu.Unlock()
	_ = stashPreviewOpenEvent.EmitPage(win.Page(), payload)
}

// ClosePreview 由看图页点返回 / 点空白 / 按 Esc 调用。
func (svc *stashService) ClosePreview() stashActionResult {
	if svc == nil {
		return stashActionResult{OK: true}
	}
	svc.finishStashPreview(nil, true)
	return stashActionResult{OK: true}
}

// finishStashPreview 收掉看图窗并恢复一摞的计时与 Ctrl+V；showPanel 为 true 时回到面板。
func (svc *stashService) finishStashPreview(win *mygo.Window, showPanel bool) {
	if svc == nil {
		return
	}
	svc.mu.Lock()
	if win != nil && svc.viewWin != win {
		svc.mu.Unlock()
		return
	}
	if !svc.viewing && svc.viewWin == nil {
		svc.mu.Unlock()
		return
	}
	targetWin := svc.viewWin
	svc.viewWin = nil
	svc.viewing = false
	svc.viewPayload = stashPreviewPayload{}
	svc.mu.Unlock()
	if targetWin != nil && !targetWin.IsDestroyed() {
		targetWin.Update(func() { targetWin.Destroy() })
	}
	if svc.shell == nil || svc.shell.quitting {
		return
	}
	svc.mu.Lock()
	if len(svc.items) > 0 {
		svc.lastCopy = svc.timeNow()
	}
	svc.mu.Unlock()
	svc.scheduleCurrent()
	if showPanel && svc.count() > 0 {
		svc.syncHotkey()
		svc.showPanel()
		return
	}
	svc.syncHotkey()
}
