package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo"
)

type fakeTrayIcon struct {
	onLeft       func()
	onRight      func()
	destroyCount int
}

func (f *fakeTrayIcon) OnClick(fn func()) func()      { f.onLeft = fn; return func() {} }
func (f *fakeTrayIcon) OnRightClick(fn func()) func() { f.onRight = fn; return func() {} }
func (f *fakeTrayIcon) Destroy()                      { f.destroyCount++ }

func TestDestroyTrayOnlyOnce(t *testing.T) {
	icon := &fakeTrayIcon{}
	tray := &trayController{icon: icon}
	tray.Destroy()
	tray.Destroy()
	if icon.destroyCount != 1 {
		t.Fatalf("托盘销毁次数：%d", icon.destroyCount)
	}
}

func TestTrayQuitBlockedMatrix(t *testing.T) {
	cases := []struct {
		name            string
		overlayActive   bool
		savingDefault   bool
		busy, cancelSet bool
		want            bool
	}{
		{"空闲", false, false, false, false, false},
		{"取帧有取消通道", false, false, true, true, false},
		{"取帧未就绪", false, false, true, false, true},
		{"导出中", false, false, true, false, true},
		{"设置保存中", false, true, false, false, true},
		{"屏上框选中", true, false, true, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := trayQuitBlocked(tc.overlayActive, tc.savingDefault, tc.busy, tc.cancelSet); got != tc.want {
				t.Fatalf("trayQuitBlocked = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTrayMayRestoreMatrix(t *testing.T) {
	cases := []struct {
		name                         string
		overlayActive, busy, closing bool
		want                         bool
	}{
		{"空闲", false, false, false, true},
		{"取帧中", false, true, false, false},
		{"屏上框选中", true, true, false, false},
		{"退出中", false, false, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := trayMayRestore(tc.overlayActive, tc.busy, tc.closing); got != tc.want {
				t.Fatalf("trayMayRestore = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWindowClosePolicy(t *testing.T) {
	cases := []struct {
		name       string
		tray       bool
		busy       bool
		quitSeq    bool
		wantBlock  bool
		wantHide   bool
		wantClosed bool
	}{
		{"无托盘空闲按原样关窗", false, false, false, false, false, true},
		{"无托盘输出中拒绝关窗", false, true, false, true, false, false},
		{"有托盘空闲隐藏", true, false, false, true, true, false},
		{"有托盘输出中保持可见", true, true, false, true, false, false},
		{"退出序列中放行关窗", true, false, true, false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := &app{busy: tc.busy, quitSequence: tc.quitSeq}
			if tc.tray {
				a.tray = &trayController{}
			}
			hidden := false
			a.hidePreview = func() { hidden = true }
			e := &mygo.CloseEvent{}
			a.windowClose(e)
			if e.DefaultPrevented() != tc.wantBlock {
				t.Fatalf("Prevented = %v, want %v", e.DefaultPrevented(), tc.wantBlock)
			}
			if hidden != tc.wantHide {
				t.Fatalf("hide 调用 = %v, want %v", hidden, tc.wantHide)
			}
			if a.closing != tc.wantClosed {
				t.Fatalf("closing = %v, want %v", a.closing, tc.wantClosed)
			}
		})
	}
}

func TestBeforeQuitPolicy(t *testing.T) {
	cases := []struct {
		name        string
		busy        bool
		saving      bool
		overlay     bool
		wantPrevent bool
	}{
		{"空闲放行", false, false, false, false},
		{"取帧未就绪拒绝", true, false, false, true},
		{"保存中拒绝", false, true, false, true},
		{"框选中拒绝", false, false, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := &app{busy: tc.busy, savingDefault: tc.saving, overlayActive: tc.overlay}
			e := &mygo.QuitEvent{}
			a.beforeQuit(e)
			if e.DefaultPrevented() != tc.wantPrevent {
				t.Fatalf("Prevented = %v, want %v", e.DefaultPrevented(), tc.wantPrevent)
			}
			if tc.wantPrevent {
				if a.quitSequence {
					t.Fatal("被拒绝后必须清掉退出序列标记")
				}
				return
			}
			if !a.closing {
				t.Fatal("放行后应进入 closing")
			}
		})
	}

	t.Run("有取消通道时等待取帧收尾", func(t *testing.T) {
		a := &app{busy: true}
		a.cancel = func() {}
		done := make(chan struct{})
		close(done)
		a.done = done
		e := &mygo.QuitEvent{}
		a.beforeQuit(e)
		if e.DefaultPrevented() || !a.closing {
			t.Fatalf("允许退出：prevented=%v closing=%v", e.DefaultPrevented(), a.closing)
		}
	})
}

func TestSetupTrayDisabledDoesNotTouchTray(t *testing.T) {
	oldNew := newTrayIcon
	newTrayIcon = func(mygo.TrayOptions) (trayIcon, error) {
		t.Fatal("未启用 -tray 不得创建托盘")
		return nil, nil
	}
	defer func() { newTrayIcon = oldNew }()

	ctl, err := setupTray(&app{}, false)
	if err != nil || ctl != nil {
		t.Fatalf("未启用应返回 nil,nil，得到 %+v,%v", ctl, err)
	}
}

func TestSetupTrayWiresHandlersAndUsesIsolatedTooltip(t *testing.T) {
	oldNew, oldPopup := newTrayIcon, popupTrayMenu
	defer func() { newTrayIcon, popupTrayMenu = oldNew, oldPopup }()

	icon := &fakeTrayIcon{}
	var gotOpts mygo.TrayOptions
	newTrayIcon = func(opts mygo.TrayOptions) (trayIcon, error) {
		gotOpts = opts
		return icon, nil
	}
	var popped *mygo.Menu
	popupTrayMenu = func(menu *mygo.Menu) { popped = menu }

	a := &app{}
	ctl, err := setupTray(a, true)
	if err != nil {
		t.Fatal(err)
	}
	if gotOpts.ID != trayIconID {
		t.Fatalf("托盘 ID = %q, want %q", gotOpts.ID, trayIconID)
	}
	if !strings.Contains(gotOpts.ToolTip, "截个图 Go 试验版") {
		t.Fatalf("ToolTip 应标明试验版：%q", gotOpts.ToolTip)
	}
	if len(ctl.menu.Items()) != 2 {
		t.Fatalf("菜单项数 = %d, want 2", len(ctl.menu.Items()))
	}

	a.tray = ctl
	shown := 0
	a.showPreview = func() { shown++ }
	if icon.onRight == nil || icon.onLeft == nil {
		t.Fatal("左右键回调未注册")
	}
	icon.onRight()
	if popped != ctl.menu {
		t.Fatal("右键应弹出同一份菜单")
	}
	icon.onLeft()
	if shown != 1 {
		t.Fatalf("左键恢复预览调用 = %d, want 1", shown)
	}
}

func TestSetupTrayCreationFailureKeepsNormalClose(t *testing.T) {
	oldNew := newTrayIcon
	newTrayIcon = func(mygo.TrayOptions) (trayIcon, error) { return nil, errors.New("托盘不可用") }
	defer func() { newTrayIcon = oldNew }()

	a := &app{}
	ctl, err := setupTray(a, true)
	if err == nil || ctl != nil {
		t.Fatalf("创建失败应报错：%+v,%v", ctl, err)
	}
	e := &mygo.CloseEvent{}
	a.windowClose(e)
	if e.DefaultPrevented() {
		t.Fatal("托盘不可用时应保持窗口正常关闭")
	}
	if !a.closing {
		t.Fatal("托盘不可用时应走原来的关窗路径")
	}
}

func TestRestorePreviewFromTrayBlocksSideEffects(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*app)
	}{
		{"取帧中", func(a *app) { a.busy = true; a.cancel = func() {} }},
		{"框选中", func(a *app) { a.overlayActive = true }},
		{"退出中", func(a *app) { a.closing = true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := &app{tray: &trayController{}}
			shown := 0
			a.showPreview = func() { shown++ }
			tc.setup(a)
			a.restorePreviewFromTray()
			if shown != 0 {
				t.Fatal("有副作用未完时不得恢复预览")
			}
			if !strings.Contains(a.status, "暂不显示预览") {
				t.Fatalf("应给出可见提示：%q", a.status)
			}
		})
	}

	t.Run("空闲时恢复", func(t *testing.T) {
		a := &app{tray: &trayController{}}
		shown := 0
		a.showPreview = func() { shown++ }
		a.restorePreviewFromTray()
		if shown != 1 {
			t.Fatalf("恢复预览调用 = %d, want 1", shown)
		}
	})

	t.Run("无托盘不动", func(t *testing.T) {
		a := &app{}
		shown := 0
		a.showPreview = func() { shown++ }
		a.restorePreviewFromTray()
		if shown != 0 {
			t.Fatal("无托盘不得恢复")
		}
	})
}

func TestRequestQuitFromTrayRefusesBusyWork(t *testing.T) {
	oldQuit := requestAppQuit
	defer func() { requestAppQuit = oldQuit }()
	quits := 0
	requestAppQuit = func() { quits++ }

	cases := []struct {
		name  string
		setup func(*app)
	}{
		{"取帧未就绪", func(a *app) { a.busy = true }},
		{"导出中", func(a *app) { a.busy = true }},
		{"设置保存中", func(a *app) { a.savingDefault = true }},
		{"框选中", func(a *app) { a.overlayActive = true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := &app{}
			tc.setup(a)
			a.requestQuitFromTray()
			if quits != 0 {
				t.Fatal("有未完成输出时不得退出")
			}
			if !strings.Contains(a.status, "暂不能退出") {
				t.Fatalf("拒绝应可见：%q", a.status)
			}
		})
	}

	a := &app{}
	a.requestQuitFromTray()
	if quits != 1 {
		t.Fatalf("空闲时退出请求 = %d, want 1", quits)
	}
}

func TestBeginOverlayAlwaysClearedByReturnedFunc(t *testing.T) {
	a := &app{}
	end := a.beginOverlay()
	if !a.overlayActive {
		t.Fatal("beginOverlay 应记录框选进行中")
	}
	end()
	if a.overlayActive {
		t.Fatal("返回的清理函数必须清掉 overlayActive")
	}
}
