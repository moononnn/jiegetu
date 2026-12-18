package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"sync/atomic"

	"github.com/egoist/mygo/ui"
)

// startLongCapture is a UI-thread action. It only starts from a real, unedited
// desktop selection and leaves that selection untouched if capture is cancelled.
func (a *app) startLongCapture() {
	if a.win == nil || a.busy || a.closing || a.dragging || a.overlayActive || a.editor != nil || len(a.captureOrigin.screens) == 0 {
		return
	}
	origin, selected := a.captureOrigin, a.sel
	current, err := physicalDisplayRects()
	if err != nil {
		a.status = "无法读取显示器：" + err.Error()
		return
	}
	roi, monitor, err := resolveScrollRegion(origin.bounds, origin.screens, current, selected)
	if err != nil {
		a.status = err.Error()
		return
	}
	work, scale, err := queryScrollBarWork(monitor)
	if err != nil {
		a.status = "无法读取长截浮条位置：" + err.Error()
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	finish := make(chan struct{})
	bar, err := openScrollBar(ScrollBarSpec{Owner: a.win.NativeHandle(), Work: work, ROI: roi, Scale: scale}, func() { close(finish) }, cancel)
	if err != nil {
		cancel()
		a.status = "无法开始长截图：" + err.Error()
		return
	}
	a.win.Hide()
	if a.win.IsVisible() {
		cancel()
		bar.Close()
		a.status = "预览窗未隐藏，已取消长截图"
		return
	}
	done := make(chan struct{})
	a.busy, a.cancel, a.done, a.longCaptureActive = true, cancel, done, true
	a.status = "正在长截图…"
	helper := a.helper
	var updating atomic.Bool
	go func() {
		var result ScrollRunResult
		err := waitForDesktopRefresh(ctx)
		if err == nil {
			err = matchLongCaptureDisplays(origin.screens)
		}
		if err == nil {
			result, err = runScroll(ctx, helper, roi, finish, func(update ScrollRunUpdate) {
				if !updating.CompareAndSwap(false, true) {
					return
				}
				text := fmt.Sprintf("已拼接 %d 像素", update.Height)
				a.postUpdate(func() {
					defer updating.Store(false)
					if !a.closing && a.done == done {
						bar.SetStatus(text)
					}
				})
			})
		}
		close(done) // All helpers are gone before the UI can be shown again.
		a.postUpdate(func() {
			bar.Close()
			if a.done != done {
				cancel()
				return
			}
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			cancel()
			a.cancel, a.done, a.busy, a.longCaptureActive = nil, nil, false, false
			if a.closing {
				return
			}
			if err == nil {
				err = matchLongCaptureDisplays(origin.screens)
			}
			a.applyLongCaptureResult(result, err)
			a.win.Show()
		})
	}()
}

func matchLongCaptureDisplays(original []image.Rectangle) error {
	current, err := physicalDisplayRects()
	if err != nil || !sameDesktopTopology(original, current) {
		return errors.New("显示器配置变化或无法读取，已放弃长截图")
	}
	return nil
}

func (a *app) applyLongCaptureResult(result ScrollRunResult, err error) {
	switch {
	case errors.Is(err, context.Canceled):
		a.status = "已取消长截图，未保存或复制"
	case err != nil:
		a.status = "长截图未完成：" + err.Error()
	case result.Image == nil:
		a.status = "没有可保留的长截图，原选区已保留"
	default:
		a.img, a.bmp, a.sel = result.Image, ui.NewBitmap(result.Image), result.Image.Bounds()
		a.captureOrigin = desktopCaptureOrigin{}
		// Long capture produces a new image. Start from the chosen default.
		a.rounded = a.initialRounded()
		switch {
		case result.Limit:
			a.status = "已到长截图上限，保留成图，可复制或导出"
		case result.Interrupted:
			a.status = "采集中断，保留已拼接部分，可复制或导出"
		default:
			a.status = fmt.Sprintf("长截图已完成：%d × %d", a.sel.Dx(), a.sel.Dy())
		}
	}
}
