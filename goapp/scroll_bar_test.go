package main

import (
	"errors"
	"image"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"goapp/internal/scroll"
)

type fakeScrollBarWindow struct {
	hwnd      uintptr
	visible   bool
	destroyed int
	updates   int
	onClose   func(*mygo.CloseEvent)
}

func (f *fakeScrollBarWindow) NativeHandle() uintptr { return f.hwnd }
func (f *fakeScrollBarWindow) ShowInactive()         { f.visible = true }
func (f *fakeScrollBarWindow) IsVisible() bool       { return f.visible }
func (f *fakeScrollBarWindow) Destroy() {
	f.destroyed++
	f.visible = false
}
func (f *fakeScrollBarWindow) Update(fn func()) { f.updates++; fn() }
func (f *fakeScrollBarWindow) OnClose(fn func(*mygo.CloseEvent)) (off func()) {
	f.onClose = fn
	return func() {}
}

func stubScrollBarHooks(t *testing.T, w scrollBarWindow, fit func(uintptr, uintptr, image.Rectangle) error, verify func(uintptr, image.Rectangle, image.Rectangle, image.Rectangle) error) {
	t.Helper()
	oldNew, oldFit, oldVerify := newScrollBarWindow, fitScrollBarWindow, verifyScrollBarWindow
	newScrollBarWindow = func(mygo.WindowOptions) scrollBarWindow { return w }
	fitScrollBarWindow = fit
	verifyScrollBarWindow = verify
	t.Cleanup(func() {
		newScrollBarWindow, fitScrollBarWindow, verifyScrollBarWindow = oldNew, oldFit, oldVerify
	})
}

func TestScrollBarPlacementValid(t *testing.T) {
	work := image.Rect(0, 0, 800, 600)
	roi := image.Rect(100, 100, 400, 400)
	if !scrollBarPlacementValid(image.Rect(420, 100, 600, 300), work, roi) {
		t.Fatal("选区外应为有效")
	}
	if scrollBarPlacementValid(image.Rect(350, 100, 500, 300), work, roi) {
		t.Fatal("与 ROI 相交应无效")
	}
	if scrollBarPlacementValid(image.Rect(-10, 100, 100, 300), work, roi) {
		t.Fatal("超出 work 应无效")
	}
	if scrollBarPlacementValid(image.Rect(420, 100, 900, 300), work, roi) {
		t.Fatal("右边界越界应无效")
	}
}

func TestOpenScrollBarSuccess(t *testing.T) {
	work := image.Rect(0, 0, 1920, 1040)
	roi := image.Rect(100, 150, 900, 800)
	bar := scroll.OutsideBar(work, roi, 1)
	if bar.Empty() {
		t.Fatal("合成几何应能放下浮条")
	}
	w := &fakeScrollBarWindow{hwnd: 1}
	var fitBar image.Rectangle
	var verified int
	stubScrollBarHooks(t, w,
		func(hwnd, owner uintptr, target image.Rectangle) error {
			if owner != 0 {
				t.Fatalf("owner = %d", owner)
			}
			fitBar = target
			return nil
		},
		func(hwnd uintptr, target, wk, r image.Rectangle) error {
			if target != bar || wk != work || r != roi {
				t.Fatalf("verify 参数 = %v %v %v", target, wk, r)
			}
			verified++
			return nil
		})
	b, err := openScrollBar(ScrollBarSpec{Title: "GIF 录制", Work: work, ROI: roi, Scale: 1}, func() {}, func() {})
	if err != nil {
		t.Fatal(err)
	}
	if b.state.title != "GIF 录制" {
		t.Fatalf("title = %q", b.state.title)
	}
	if fitBar != bar {
		t.Fatalf("fit bar = %v，应为 %v", fitBar, bar)
	}
	if verified == 0 {
		t.Fatal("show 后应验证真实外框")
	}
	if !w.visible {
		t.Fatal("浮条应显示")
	}
	b.SetStatus("高度 120")
	if w.updates == 0 || b.state.status != "高度 120" {
		t.Fatalf("状态未更新：updates=%d status=%q", w.updates, b.state.status)
	}
	b.Close()
	if w.destroyed != 1 {
		t.Fatalf("destroy = %d", w.destroyed)
	}
}

func TestOpenScrollBarDefaultTitle(t *testing.T) {
	work := image.Rect(0, 0, 1920, 1040)
	roi := image.Rect(100, 150, 900, 800)
	w := &fakeScrollBarWindow{hwnd: 1}
	stubScrollBarHooks(t, w, func(uintptr, uintptr, image.Rectangle) error { return nil },
		func(uintptr, image.Rectangle, image.Rectangle, image.Rectangle) error { return nil })
	b, err := openScrollBar(ScrollBarSpec{Work: work, ROI: roi, Scale: 1}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if b.state.title != "长截图" {
		t.Fatalf("默认 title = %q", b.state.title)
	}
	b.Close()
}

func TestOpenScrollBarExternalCloseRoutesCancel(t *testing.T) {
	work := image.Rect(0, 0, 1920, 1040)
	roi := image.Rect(100, 150, 900, 800)
	w := &fakeScrollBarWindow{hwnd: 1}
	stubScrollBarHooks(t, w, func(uintptr, uintptr, image.Rectangle) error { return nil },
		func(uintptr, image.Rectangle, image.Rectangle, image.Rectangle) error { return nil })
	finish, cancel := 0, 0
	b, err := openScrollBar(ScrollBarSpec{Work: work, ROI: roi, Scale: 1}, func() { finish++ }, func() { cancel++ })
	if err != nil {
		t.Fatal(err)
	}
	if w.onClose == nil {
		t.Fatal("真实窗口应注册外部关闭回调；fake 未收到")
	}
	w.onClose(&mygo.CloseEvent{})
	w.onClose(&mygo.CloseEvent{})
	if finish != 0 || cancel != 1 {
		t.Fatalf("外部关闭应路由取消且只一次：finish=%d cancel=%d", finish, cancel)
	}
	if w.destroyed == 0 {
		t.Fatal("外部关闭应 teardown")
	}
	b.Close()
}

func TestScrollBarSetStatusAfterCloseNoOp(t *testing.T) {
	work := image.Rect(0, 0, 1920, 1040)
	roi := image.Rect(100, 150, 900, 800)
	w := &fakeScrollBarWindow{hwnd: 1}
	stubScrollBarHooks(t, w, func(uintptr, uintptr, image.Rectangle) error { return nil },
		func(uintptr, image.Rectangle, image.Rectangle, image.Rectangle) error { return nil })
	b, err := openScrollBar(ScrollBarSpec{Work: work, ROI: roi, Scale: 1}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	b.SetStatus("进度 1")
	updates := w.updates
	b.Close()
	b.SetStatus("进度 2")
	if w.updates != updates {
		t.Fatalf("Close 后状态更新应 no-op：updates=%d -> %d", updates, w.updates)
	}
	b.Close()
}

func TestMatchScrollBarMonitor(t *testing.T) {
	monitors := []scrollBarMonitor{
		{bounds: image.Rect(-1920, -1080, 0, 0), work: image.Rect(-1920, -1080, 0, -40)},
		{bounds: image.Rect(0, 0, 1920, 1080), work: image.Rect(0, 0, 1920, 1040)},
	}
	if i, err := matchScrollBarMonitor(monitors, image.Rect(-100, -50, -10, -10), image.Pt(-55, -30)); err != nil || i != 0 {
		t.Fatalf("中心命中：i=%d err=%v", i, err)
	}
	if i, err := matchScrollBarMonitor(monitors, image.Rect(10, 10, 20, 20), image.Pt(15, 15)); err != nil || i != 1 {
		t.Fatalf("中心命中：i=%d err=%v", i, err)
	}
	if _, err := matchScrollBarMonitor(monitors, image.Rect(0, 0, 1920, 1080), image.Pt(960, 540)); err != nil {
		t.Fatalf("精确 bounds 应命中：%v", err)
	}
	if _, err := matchScrollBarMonitor(monitors, image.Rect(5000, 5000, 5100, 5100), image.Pt(5050, 5050)); err == nil {
		t.Fatal("不在任何屏应报错")
	}
}

func TestOpenScrollBarNoFallback(t *testing.T) {
	work := image.Rect(0, 0, 100, 100)
	roi := image.Rect(0, 0, 100, 100)
	oldNew := newScrollBarWindow
	newScrollBarWindow = func(mygo.WindowOptions) scrollBarWindow { return &fakeScrollBarWindow{} }
	t.Cleanup(func() { newScrollBarWindow = oldNew })
	if _, err := openScrollBar(ScrollBarSpec{Work: work, ROI: roi, Scale: 1}, nil, nil); err == nil {
		t.Fatal("无处可放必须拒绝，不得 fallback")
	}
}

func TestOpenScrollBarFailuresDestroyAndRefuse(t *testing.T) {
	spec := ScrollBarSpec{Work: image.Rect(0, 0, 1920, 1040), ROI: image.Rect(100, 150, 900, 800), Scale: 1}
	fitErr := errors.New("fit boom")
	verifyErr := errors.New("verify boom")
	t.Run("fit 失败", func(t *testing.T) {
		w := &fakeScrollBarWindow{hwnd: 1}
		stubScrollBarHooks(t, w, func(uintptr, uintptr, image.Rectangle) error { return fitErr },
			func(uintptr, image.Rectangle, image.Rectangle, image.Rectangle) error { return nil })
		b, err := openScrollBar(spec, func() { t.Fatal("不应回调") }, func() { t.Fatal("不应回调") })
		if err == nil || b != nil || w.destroyed != 1 {
			t.Fatalf("err=%v bar=%v destroyed=%d", err, b, w.destroyed)
		}
	})
	t.Run("verify 失败", func(t *testing.T) {
		w := &fakeScrollBarWindow{hwnd: 1}
		stubScrollBarHooks(t, w, func(uintptr, uintptr, image.Rectangle) error { return nil },
			func(uintptr, image.Rectangle, image.Rectangle, image.Rectangle) error { return verifyErr })
		b, err := openScrollBar(spec, func() { t.Fatal("不应回调") }, func() { t.Fatal("不应回调") })
		if err == nil || b != nil || w.destroyed != 1 {
			t.Fatalf("err=%v bar=%v destroyed=%d", err, b, w.destroyed)
		}
	})
	t.Run("未显示", func(t *testing.T) {
		w := &fakeScrollBarWindow{hwnd: 1}
		oldShow := scrollBarShow
		scrollBarShow = func(scrollBarWindow) {}
		t.Cleanup(func() { scrollBarShow = oldShow })
		stubScrollBarHooks(t, w, func(uintptr, uintptr, image.Rectangle) error { return nil },
			func(uintptr, image.Rectangle, image.Rectangle, image.Rectangle) error { return nil })
		b, err := openScrollBar(spec, nil, nil)
		if err == nil || b != nil || w.destroyed != 1 {
			t.Fatalf("err=%v bar=%v destroyed=%d", err, b, w.destroyed)
		}
	})
}

func TestScrollBarViewFinishCancelOnce(t *testing.T) {
	var finish, cancel, teardown int
	st := &scrollBarState{
		finish:   func() { finish++ },
		cancel:   func() { cancel++ },
		teardown: func() { teardown++ },
	}
	tt := ui.NewTester(st.view, 240, 120)
	tt.Frame()
	if err := tt.Click("完成"); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	if finish != 1 || cancel != 0 || teardown != 1 {
		t.Fatalf("finish=%d cancel=%d teardown=%d", finish, cancel, teardown)
	}
	st.complete(true)
	if finish != 1 || teardown != 1 {
		t.Fatal("重复 complete 不应再触发")
	}
}
