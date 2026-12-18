package main

import (
	"errors"
	"image"
	"strings"
	"testing"
)

// stubScrollBarFrameCheck 把每帧复核的 Win32 入口换成伪实现，测试结束还原。
func stubScrollBarFrameCheck(t *testing.T, bounds func(uintptr) (image.Rectangle, error), protection func(uintptr) bool) {
	t.Helper()
	oldBounds, oldProtection := scrollBarFrameBounds, scrollBarFrameProtection
	t.Cleanup(func() { scrollBarFrameBounds, scrollBarFrameProtection = oldBounds, oldProtection })
	if bounds != nil {
		scrollBarFrameBounds = bounds
	}
	if protection != nil {
		scrollBarFrameProtection = protection
	}
}

func TestProtectedScrollBarRectMatchesOriginalMinimumSlot(t *testing.T) {
	for _, tc := range []struct {
		name  string
		work  image.Rectangle
		scale float64
		want  image.Rectangle
	}{
		{
			name: "1.0 缩放在工作区右上角放 240×104",
			work: image.Rect(0, 0, 1920, 1040), scale: 1,
			want: image.Rect(1680, 0, 1920, 104),
		},
		{
			name: "负原点屏贴着 work 右上角",
			work: image.Rect(-1920, -120, 0, 920), scale: 1,
			want: image.Rect(-240, -120, 0, -16),
		},
		{
			name: "1.5 缩放按 DIP 换物理像素",
			work: image.Rect(0, 0, 2880, 1560), scale: 1.5,
			want: image.Rect(2520, 0, 2880, 156),
		},
		{
			name: "2.0 缩放",
			work: image.Rect(0, 0, 3840, 2080), scale: 2,
			want: image.Rect(3360, 0, 3840, 208),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := protectedScrollBarRect(tc.work, tc.scale)
			if got != tc.want {
				t.Fatalf("受保护浮条 = %v，想要 %v", got, tc.want)
			}
			if !got.In(tc.work) {
				t.Fatalf("受保护浮条 %v 跑出工作区 %v", got, tc.work)
			}
		})
	}
}

func TestProtectedScrollBarRectRejectsTinyWorkAreaOrBadScale(t *testing.T) {
	if got := protectedScrollBarRect(image.Rect(0, 0, 239, 103), 1); !got.Empty() {
		t.Fatalf("工作区小于最小档应返回空：%v", got)
	}
	if got := protectedScrollBarRect(image.Rect(0, 0, 1920, 1040), 0); !got.Empty() {
		t.Fatalf("缩放为 0 应返回空：%v", got)
	}
	if got := protectedScrollBarRect(image.Rect(0, 0, 1920, 1040), 9); !got.Empty() {
		t.Fatalf("缩放超出上限应返回空：%v", got)
	}
	if got := protectedScrollBarRect(image.Rectangle{}, 1); !got.Empty() {
		t.Fatalf("空工作区应返回空：%v", got)
	}
}

func TestPlanScrollBarFallsBackToProtectedOnlyWhenOutsideIsFull(t *testing.T) {
	work := image.Rect(0, 0, 1920, 1040)
	oldSupported := scrollBarProtectionSupported
	t.Cleanup(func() { scrollBarProtectionSupported = oldSupported })

	// 普通小选区：仍走原版优先级，浮条严格在选区外。
	placement := planScrollBar(work, image.Rect(200, 200, 900, 800), 1)
	if placement.Protected || placement.Rect.Empty() {
		t.Fatalf("小选区应拿到选区外的普通浮条：%+v", placement)
	}
	if !placement.Rect.In(work) || placement.Rect.Overlaps(image.Rect(200, 200, 900, 800)) {
		t.Fatalf("普通浮条越界或压到选区：%v", placement.Rect)
	}

	// 全屏选区：选区外无处可放，才退到受保护浮条。
	scrollBarProtectionSupported = true
	placement = planScrollBar(work, work, 1)
	if !placement.Protected {
		t.Fatalf("全屏选区应退到受保护浮条：%+v", placement)
	}
	if !placement.Rect.In(work) || !placement.Rect.Overlaps(work) {
		t.Fatalf("受保护浮条应在工作区内：%v", placement.Rect)
	}
	if placement.Rect != image.Rect(1680, 0, 1920, 104) {
		t.Fatalf("受保护浮条位置 = %v", placement.Rect)
	}

	// 采集方式不能保证排除时不在选区上强开。
	scrollBarProtectionSupported = false
	if placement := planScrollBar(work, work, 1); !placement.Rect.Empty() || placement.Protected {
		t.Fatalf("不支持保护时应退回无浮条：%+v", placement)
	}

	// 工作区连最小档都放不下：无浮条。
	scrollBarProtectionSupported = true
	if placement := planScrollBar(image.Rect(0, 0, 200, 80), image.Rect(0, 0, 200, 80), 1); !placement.Rect.Empty() {
		t.Fatalf("工作区太小应退回无浮条：%+v", placement)
	}
}

func TestPlanScrollBarNeverPutsAnOrdinaryBarOverTheSelection(t *testing.T) {
	work := image.Rect(0, 0, 2560, 1400)
	oldSupported := scrollBarProtectionSupported
	t.Cleanup(func() { scrollBarProtectionSupported = oldSupported })
	for _, supported := range []bool{true, false} {
		scrollBarProtectionSupported = supported
		for w := 48; w <= 2560; w += 256 {
			for h := 96; h <= 1400; h += 256 {
				roi := image.Rect(120, 120, 120+w, 120+h)
				if !roi.In(work) {
					continue
				}
				placement := planScrollBar(work, roi, 1)
				if placement.Rect.Empty() {
					continue
				}
				if !placement.Rect.In(work) {
					t.Fatalf("浮条 %v 跑出工作区 %v", placement.Rect, work)
				}
				if !placement.Protected && placement.Rect.Overlaps(roi) {
					t.Fatalf("普通浮条 %v 压到选区 %v", placement.Rect, roi)
				}
			}
		}
	}
}

func TestScrollBarProtectionHeldReadsBackExclusion(t *testing.T) {
	oldGet := videoOverlayGetDisplayAffinity
	t.Cleanup(func() { videoOverlayGetDisplayAffinity = oldGet })

	if scrollBarProtectionHeld(0) {
		t.Fatal("空句柄不能算已排除")
	}

	var seen uintptr
	videoOverlayGetDisplayAffinity = func(hwnd uintptr) (uint32, error) {
		seen = hwnd
		return videoOverlayWDAExcludeFromCapture, nil
	}
	if !scrollBarProtectionHeld(4242) || seen != 4242 {
		t.Fatalf("读回免于采集应成立：hwnd=%d", seen)
	}

	for _, tc := range []struct {
		name string
		got  uint32
		err  error
	}{
		{name: "读回监视器保护", got: 0x01},
		{name: "读回未设置", got: 0},
		{name: "读回失败", err: errors.New("失败")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.got, tc.err
			videoOverlayGetDisplayAffinity = func(uintptr) (uint32, error) { return got, err }
			if scrollBarProtectionHeld(4242) {
				t.Fatalf("%s 不该算已排除", tc.name)
			}
		})
	}
}

func TestScrollBarFrameSafeGatesOrdinaryAndProtectedBars(t *testing.T) {
	work := image.Rect(0, 0, 1920, 1040)
	roi := image.Rect(100, 100, 900, 700)
	inside := image.Rect(1600, 0, 1840, 104)
	overlap := image.Rect(200, 200, 440, 304)
	outside := image.Rect(1600, 2000, 1840, 2104)

	bounds := inside
	var boundsErr error
	protection := true
	stubScrollBarFrameCheck(t,
		func(uintptr) (image.Rectangle, error) { return bounds, boundsErr },
		func(uintptr) bool { return protection })

	if err := scrollBarFrameSafe(0, true, work, roi); err == nil || !strings.Contains(err.Error(), "已关闭") {
		t.Fatalf("空句柄应拒绝收帧：%v", err)
	}
	boundsErr = errors.New("读不到")
	if err := scrollBarFrameSafe(7, false, work, roi); err == nil || !strings.Contains(err.Error(), "读不到") {
		t.Fatalf("读不到外框应拒绝收帧：%v", err)
	}
	boundsErr = nil

	// 普通浮条：压在选区上就不收这一帧。
	bounds = overlap
	if err := scrollBarFrameSafe(7, false, work, roi); err == nil || !strings.Contains(err.Error(), "采集范围") {
		t.Fatalf("普通浮条压选区应拒绝：%v", err)
	}
	// 受保护浮条：允许压选区，但保护必须在。
	if err := scrollBarFrameSafe(7, true, work, roi); err != nil {
		t.Fatalf("受保护浮条压选区应放行：%v", err)
	}
	protection = false
	if err := scrollBarFrameSafe(7, true, work, roi); err == nil || !strings.Contains(err.Error(), "排除已失效") {
		t.Fatalf("保护失效应拒绝收帧：%v", err)
	}
	protection = true

	// 移出工作区，两种浮条都不收。
	bounds = outside
	if err := scrollBarFrameSafe(7, true, work, roi); err == nil || !strings.Contains(err.Error(), "移出工作区") {
		t.Fatalf("受保护浮条出界应拒绝：%v", err)
	}
	if err := scrollBarFrameSafe(7, false, work, roi); err == nil || !strings.Contains(err.Error(), "移出工作区") {
		t.Fatalf("普通浮条出界应拒绝：%v", err)
	}

	// 普通浮条留在选区外且在工作区内才收帧。
	bounds = inside
	if err := scrollBarFrameSafe(7, false, work, roi); err != nil {
		t.Fatalf("普通浮条在选区外应放行：%v", err)
	}
}

// 原版 barCaptureSafe：浮条不在（或已销毁）时只有普通无浮条模式还能收帧，
// 受保护浮条压在选区上，它消失就等于保护没了，必须拦帧。
func TestScrollSessionBarSafetyRequiresProtectedBar(t *testing.T) {
	ordinary := &webScrollSession{work: image.Rect(0, 0, 1920, 1040), roi: image.Rect(100, 100, 900, 700)}
	if err := ordinary.barSafetyError(); err != nil {
		t.Fatalf("普通无浮条模式不该拦帧：%v", err)
	}
	protected := &webScrollSession{
		protectedBar: true,
		work:         image.Rect(0, 0, 1920, 1040),
		roi:          image.Rect(0, 0, 1920, 1040),
	}
	if err := protected.barSafetyError(); err == nil || !strings.Contains(err.Error(), "受保护浮条") {
		t.Fatalf("受保护浮条消失必须拦帧：%v", err)
	}
}
