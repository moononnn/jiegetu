package main

import (
	"errors"
	"image"
	"math"

	"goapp/internal/scroll"
)

// 全屏长截图在选区外放不下浮条时，原版把最小档浮条压进工作区右上角，
// 先给窗口设 WDA_EXCLUDEFROMCAPTURE 并读回确认，再显示。Go 只在同一条
// 采集方式（gdi-capture.exe 的 BitBlt，与原版 Electron 用的 GDI 取屏一致）
// 上照做：保护确认不了就不显示浮条，退回无浮条两热键兜底或回原页，
// 绝不把未受保护的浮条录进长图。WGC 录制/首帧不经过这里，不在那种采集方式上强开。

const (
	scrollProtectedBarWidthDIP  = 240 // DIP，原版最小档宽度
	scrollProtectedBarHeightDIP = 104 // DIP，原版最小档高度
)

// scrollBarProtectionSupported 报告本轮采集方式能否保证浮条不入图。
// 长截图采样只有 GDI BitBlt 一种；将来若接上无法确认排除的采集方式，
// 必须在这里如实改成 false，受保护浮条会自动退回无浮条。
var scrollBarProtectionSupported = true

// scrollBarPlacement 是本轮浮条的落点：Protected 为真表示它允许压在选区上，
// 但必须已排除出采集，且仍留在工作区内。
type scrollBarPlacement struct {
	Rect      image.Rectangle
	Protected bool
}

// planScrollBar 决定浮条放哪：先按原版优先级找选区外的位置，放不下才退到
// 受保护浮条。空矩形表示这一轮只能无浮条（工作区不够、或不支持保护）。
func planScrollBar(work, roi image.Rectangle, scale float64) scrollBarPlacement {
	if rect := scroll.OutsideBar(work, roi, scale); !rect.Empty() {
		return scrollBarPlacement{Rect: rect}
	}
	if !scrollBarProtectionSupported {
		return scrollBarPlacement{}
	}
	if rect := protectedScrollBarRect(work, scale); !rect.Empty() {
		return scrollBarPlacement{Rect: rect, Protected: true}
	}
	return scrollBarPlacement{}
}

// protectedScrollBarRect 复刻原版全屏最小档：240×104 DIP 贴工作区右上角。
// 工作区小于最小档就返回空矩形（原版同样直接拒绝），交给无浮条兜底。
func protectedScrollBarRect(work image.Rectangle, scale float64) image.Rectangle {
	if work.Empty() || !(scale > 0 && scale <= 8) {
		return image.Rectangle{}
	}
	w := int(math.Round(scrollProtectedBarWidthDIP * scale))
	h := int(math.Round(scrollProtectedBarHeightDIP * scale))
	if w <= 0 || h <= 0 || w > work.Dx() || h > work.Dy() {
		return image.Rectangle{}
	}
	return image.Rect(work.Max.X-w, work.Min.Y, work.Max.X, work.Min.Y+h)
}

// 每帧复核用的注入点：生产走 Win32 读真实外框与采集亲和，测试换伪句柄/伪矩形。
var (
	scrollBarFrameBounds     = scrollBarOuterBounds
	scrollBarFrameProtection = scrollBarProtectionHeld
)

// scrollBarProtectionHeld 读回窗口采集亲和，确认浮条仍被排除出采集。
func scrollBarProtectionHeld(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	got, err := videoOverlayGetDisplayAffinity(hwnd)
	return err == nil && got == videoOverlayWDAExcludeFromCapture
}

// scrollBarFrameSafe 用给定句柄复核浮条：普通浮条必须仍在工作区内且不进选区，
// 受保护浮条允许压选区，但必须仍在工作区内且采集排除仍成立。返回 nil 才收帧。
func scrollBarFrameSafe(hwnd uintptr, protected bool, work, roi image.Rectangle) error {
	if hwnd == 0 {
		return errors.New("浮条窗口已关闭")
	}
	outer, err := scrollBarFrameBounds(hwnd)
	if err != nil || outer.Empty() {
		return errors.New("浮条位置读不到")
	}
	if !outer.In(work) {
		return errors.New("浮条移出工作区")
	}
	if protected {
		if !scrollBarFrameProtection(hwnd) {
			return errors.New("浮条采集排除已失效")
		}
		return nil
	}
	if outer.Overlaps(roi) {
		return errors.New("浮条移入采集范围")
	}
	return nil
}
