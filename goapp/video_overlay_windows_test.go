package main

import (
	"errors"
	"image"
	"testing"

	"github.com/egoist/mygo"
)

type fakeVideoOverlayWindow struct {
	hwnd      uintptr
	visible   bool
	showWorks bool
	destroyed int
	shown     int
	hidden    int
	closed    int
}

func (f *fakeVideoOverlayWindow) Page() *mygo.Page      { return nil }
func (f *fakeVideoOverlayWindow) NativeHandle() uintptr { return f.hwnd }
func (f *fakeVideoOverlayWindow) ShowInactive() {
	f.shown++
	if f.showWorks {
		f.visible = true
	}
}
func (f *fakeVideoOverlayWindow) Hide()             { f.hidden++; f.visible = false }
func (f *fakeVideoOverlayWindow) IsVisible() bool   { return f.visible }
func (f *fakeVideoOverlayWindow) IsDestroyed() bool { return f.destroyed > 0 }
func (f *fakeVideoOverlayWindow) Destroy()          { f.destroyed++; f.visible = false }
func (f *fakeVideoOverlayWindow) OnClosed(fn func()) (off func()) {
	f.closed++
	return func() {}
}

type videoOverlayStubs struct {
	win       videoOverlayWindow
	newErr    error
	newCalls  int
	opts      mygo.WindowOptions
	fit       func(uintptr, image.Rectangle) error
	scale     float64
	setErr    error
	getErr    error
	getValue  uint32
	getSet    bool
	affinityN int
}

func stubVideoOverlay(t *testing.T, st *videoOverlayStubs) {
	t.Helper()
	oldNew, oldFit, oldScale := newVideoOverlayWindow, fitVideoOverlayWindow, videoOverlayScaleFor
	oldSet, oldGet := videoOverlaySetDisplayAffinity, videoOverlayGetDisplayAffinity
	oldShow, oldHide, oldDestroy := showVideoOverlayWindow, hideVideoOverlayWindow, destroyVideoOverlayWindow

	newVideoOverlayWindow = func(opts mygo.WindowOptions) (videoOverlayWindow, error) {
		st.newCalls++
		st.opts = opts
		if st.newErr != nil {
			return nil, st.newErr
		}
		if st.win == nil {
			st.win = &fakeVideoOverlayWindow{hwnd: 1, showWorks: true}
		}
		return st.win, nil
	}
	fitVideoOverlayWindow = func(hwnd uintptr, target image.Rectangle) error {
		if st.fit != nil {
			return st.fit(hwnd, target)
		}
		return nil
	}
	videoOverlayScaleFor = func(image.Rectangle) float64 {
		if st.scale == 0 {
			return 1
		}
		return st.scale
	}
	videoOverlaySetDisplayAffinity = func(uintptr, uint32) error {
		st.affinityN++
		return st.setErr
	}
	videoOverlayGetDisplayAffinity = func(uintptr) (uint32, error) {
		if st.getErr != nil {
			return 0, st.getErr
		}
		if st.getSet {
			return st.getValue, nil
		}
		return videoOverlayWDAExcludeFromCapture, nil
	}
	t.Cleanup(func() {
		newVideoOverlayWindow, fitVideoOverlayWindow, videoOverlayScaleFor = oldNew, oldFit, oldScale
		videoOverlaySetDisplayAffinity, videoOverlayGetDisplayAffinity = oldSet, oldGet
		showVideoOverlayWindow, hideVideoOverlayWindow, destroyVideoOverlayWindow = oldShow, oldHide, oldDestroy
	})
}

func TestExcludeVideoOverlayFromCapture(t *testing.T) {
	t.Run("设置并读回成功", func(t *testing.T) {
		st := &videoOverlayStubs{}
		stubVideoOverlay(t, st)
		if err := excludeVideoOverlayFromCapture(9); err != nil {
			t.Fatalf("不该报错：%v", err)
		}
		if st.affinityN == 0 {
			t.Fatal("没调过 SetWindowDisplayAffinity")
		}
	})
	t.Run("句柄为空", func(t *testing.T) {
		if err := excludeVideoOverlayFromCapture(0); err == nil {
			t.Fatal("零句柄该报错")
		}
	})
	t.Run("设置失败", func(t *testing.T) {
		st := &videoOverlayStubs{setErr: errors.New("set")}
		stubVideoOverlay(t, st)
		if err := excludeVideoOverlayFromCapture(9); err == nil {
			t.Fatal("设置失败该报错")
		}
	})
	t.Run("读回失败", func(t *testing.T) {
		st := &videoOverlayStubs{getErr: errors.New("get")}
		stubVideoOverlay(t, st)
		if err := excludeVideoOverlayFromCapture(9); err == nil {
			t.Fatal("读回失败该报错")
		}
	})
	t.Run("读回不是免于采集", func(t *testing.T) {
		st := &videoOverlayStubs{getSet: true, getValue: 1} // WDA_MONITOR
		stubVideoOverlay(t, st)
		if err := excludeVideoOverlayFromCapture(9); err == nil {
			t.Fatal("读回不符该报错")
		}
	})
}

func TestVideoOverlayURL(t *testing.T) {
	got := videoOverlayURL(image.Rect(-1920, -1080, -1920+3840, -1080+2160))
	want := "/renderer/video-overlay.html?x=-1920&y=-1080&w=3840&h=2160"
	if got != want {
		t.Fatalf("URL = %q, want %q", got, want)
	}
}

func TestOpenVideoOverlayBuildsHiddenPhysicalWindow(t *testing.T) {
	target := image.Rect(-100, 200, 700, 800)
	var fitTarget image.Rectangle
	fake := &fakeVideoOverlayWindow{hwnd: 7, showWorks: true}
	st := &videoOverlayStubs{win: fake, scale: 2}
	st.fit = func(_ uintptr, target image.Rectangle) error {
		fitTarget = target
		return nil
	}
	stubVideoOverlay(t, st)

	session := &videoSession{rect: frameRect{X: -100, Y: 200, Width: 800, Height: 600}}
	win, err := (&webShell{}).openVideoOverlay(session)
	if err != nil {
		t.Fatal(err)
	}
	if win == nil {
		t.Fatal("没拿到叠加层窗口")
	}
	if st.opts.URL != videoOverlayURL(target) {
		t.Fatalf("URL = %q", st.opts.URL)
	}
	if st.opts.Width != 400 || st.opts.Height != 300 {
		t.Fatalf("DIP 尺寸 = %dx%d，应为 400x300", st.opts.Width, st.opts.Height)
	}
	if st.opts.X != -50 || st.opts.Y != 100 {
		t.Fatalf("DIP 原点 = (%d,%d)，应为 (-50,100)", st.opts.X, st.opts.Y)
	}
	for name, ok := range map[string]bool{
		"隐藏":    st.opts.Hidden,
		"无框":    st.opts.Frameless,
		"透明":    st.opts.Transparent,
		"无阴影":   st.opts.DisableShadow,
		"鼠标穿透":  st.opts.IgnoreMouseEvents,
		"置顶":    st.opts.AlwaysOnTop,
		"不进任务栏": st.opts.SkipTaskbar,
		"不可缩放":  st.opts.DisableResize,
		"不可移动":  st.opts.DisableMove,
		"按内容尺寸": st.opts.UseContentSize,
	} {
		if !ok {
			t.Fatalf("%s 没开", name)
		}
	}
	if st.opts.Page.PreloadScript != webVideoPreloadScript {
		t.Fatal("叠加层没装视频预载")
	}
	if fitTarget != target {
		t.Fatalf("定位目标 = %v，应为 %v", fitTarget, target)
	}
	if st.affinityN == 0 {
		t.Fatal("显示前没设采集亲和")
	}
	if fake.closed == 0 {
		t.Fatal("没注册 OnClosed")
	}
	if fake.visible {
		t.Fatal("建好就显示了")
	}
}

func TestOpenVideoOverlayDestroysOnFailure(t *testing.T) {
	cases := []struct {
		name   string
		fitErr error
		setErr error
		getErr error
		getSet bool
		getVal uint32
	}{
		{"定位失败", errors.New("fit"), nil, nil, false, 0},
		{"设置亲和失败", nil, errors.New("set"), nil, false, 0},
		{"读回失败", nil, nil, errors.New("get"), false, 0},
		{"读回不符", nil, nil, nil, true, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeVideoOverlayWindow{hwnd: 1, showWorks: true}
			st := &videoOverlayStubs{win: fake, fit: func(uintptr, image.Rectangle) error { return tc.fitErr }, setErr: tc.setErr, getErr: tc.getErr, getSet: tc.getSet, getValue: tc.getVal}
			stubVideoOverlay(t, st)
			session := &videoSession{rect: frameRect{X: 0, Y: 0, Width: 10, Height: 10}}
			if _, err := (&webShell{}).openVideoOverlay(session); err == nil {
				t.Fatal("该报错")
			}
			if fake.destroyed == 0 {
				t.Fatal("失败该销毁窗口")
			}
		})
	}
}

func TestShowVideoOverlayCreatesOnceAndIdempotent(t *testing.T) {
	fake := &fakeVideoOverlayWindow{hwnd: 1, showWorks: true}
	st := &videoOverlayStubs{win: fake, scale: 1}
	stubVideoOverlay(t, st)
	session := &videoSession{rect: frameRect{X: 0, Y: 0, Width: 100, Height: 50}, mode: "recording"}
	shell := &webShell{}

	shell.showVideoOverlay(session)
	if st.newCalls != 1 || fake.shown != 1 {
		t.Fatalf("开录该建一次显示一次：new=%d shown=%d", st.newCalls, fake.shown)
	}
	if session.overlayWin == nil {
		t.Fatal("会话没记上叠加层")
	}
	shell.showVideoOverlay(session)
	if st.newCalls != 1 || fake.shown != 1 {
		t.Fatalf("已显示不该重复建/显示：new=%d shown=%d", st.newCalls, fake.shown)
	}
}

func TestShowVideoOverlayStopsRetryingAfterFailure(t *testing.T) {
	st := &videoOverlayStubs{newErr: errors.New("建不起来")}
	stubVideoOverlay(t, st)
	session := &videoSession{rect: frameRect{X: 0, Y: 0, Width: 10, Height: 10}}
	shell := &webShell{}

	shell.showVideoOverlay(session)
	if !session.overlayBlocked {
		t.Fatal("建不起来该记 blocked")
	}
	if st.newCalls != 1 {
		t.Fatalf("只该试一次，实际 %d", st.newCalls)
	}
	shell.showVideoOverlay(session)
	if st.newCalls != 1 {
		t.Fatalf("blocked 后不该重试，实际 %d", st.newCalls)
	}
}

func TestShowVideoOverlayGivesUpWhenNotVisible(t *testing.T) {
	fake := &fakeVideoOverlayWindow{hwnd: 1, showWorks: false}
	st := &videoOverlayStubs{win: fake, scale: 1}
	stubVideoOverlay(t, st)
	session := &videoSession{rect: frameRect{X: 0, Y: 0, Width: 10, Height: 10}}
	shell := &webShell{}

	shell.showVideoOverlay(session)
	if !session.overlayBlocked {
		t.Fatal("显示不出来该记 blocked")
	}
	if fake.destroyed == 0 {
		t.Fatal("显示不出来该销毁")
	}
	if session.overlayWin != nil {
		t.Fatal("显示不出来不该留在会话里")
	}
}

func TestShowVideoOverlaySkippedWhenClosed(t *testing.T) {
	st := &videoOverlayStubs{win: &fakeVideoOverlayWindow{hwnd: 1, showWorks: true}}
	stubVideoOverlay(t, st)
	session := &videoSession{closed: true}
	(&webShell{}).showVideoOverlay(session)
	if st.newCalls != 0 {
		t.Fatalf("已关会话不该建窗，实际 %d", st.newCalls)
	}
}

func TestHideVideoOverlay(t *testing.T) {
	fake := &fakeVideoOverlayWindow{hwnd: 1, visible: true}
	session := &videoSession{overlayWin: fake}
	shell := &webShell{}

	shell.hideVideoOverlay(session)
	if fake.hidden != 1 {
		t.Fatalf("显示中该收一次，实际 %d", fake.hidden)
	}
	shell.hideVideoOverlay(session)
	if fake.hidden != 1 {
		t.Fatalf("已收不该重复收，实际 %d", fake.hidden)
	}
}

func TestDestroyVideoOverlay(t *testing.T) {
	fake := &fakeVideoOverlayWindow{hwnd: 1}
	session := &videoSession{overlayWin: fake}
	shell := &webShell{}

	shell.destroyVideoOverlay(session)
	if fake.destroyed != 1 || session.overlayWin != nil {
		t.Fatalf("destroy=%d overlayWin=%v", fake.destroyed, session.overlayWin)
	}
	shell.destroyVideoOverlay(session)
	if fake.destroyed != 1 {
		t.Fatalf("重复 destroy = %d", fake.destroyed)
	}
}

func TestVideoCursorTargetsOnlyThisSessionOverlay(t *testing.T) {
	session := &videoSession{}
	if got := videoCursorTargets(session); len(got) != 0 {
		t.Fatalf("空会话不该有推送目标，实际 %d", len(got))
	}
	fake := &fakeVideoOverlayWindow{hwnd: 1}
	session.overlayWin = fake
	got := videoCursorTargets(session)
	if len(got) != 1 || got[0] != fake {
		t.Fatalf("只该带上这一轮的叠加层，实际 %d", len(got))
	}
	fake.Destroy()
	if got := videoCursorTargets(session); len(got) != 0 {
		t.Fatalf("已销毁的叠加层不该再收，实际 %d", len(got))
	}
}

func TestVideoOverlayStateLifecycle(t *testing.T) {
	fake := &fakeVideoOverlayWindow{hwnd: 1, showWorks: true}
	shell := &webShell{root: t.TempDir()}
	session := &videoSession{mode: "starting", overlayWin: fake}
	shell.video = session
	svc := &videoService{shell: shell}

	if _, err := svc.State(map[string]any{"state": "recording"}); err != nil {
		t.Fatal(err)
	}
	if fake.shown != 1 {
		t.Fatalf("开录该显示一次，实际 %d", fake.shown)
	}
	if _, err := svc.State(map[string]any{"state": "paused"}); err != nil {
		t.Fatal(err)
	}
	if fake.hidden != 1 {
		t.Fatalf("暂停该收一次，实际 %d", fake.hidden)
	}
	if _, err := svc.State(map[string]any{"state": "resumed"}); err != nil {
		t.Fatal(err)
	}
	if fake.shown != 2 {
		t.Fatalf("继续该再显示，实际 %d", fake.shown)
	}
	if _, err := svc.State(map[string]any{"state": "stopping"}); err != nil {
		t.Fatal(err)
	}
	if fake.hidden != 2 {
		t.Fatalf("收尾该再收，实际 %d", fake.hidden)
	}
}
