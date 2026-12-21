package main

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"

	"goapp/internal/settings"
)

const (
	trayTipF1         = "截个图 · 左键设置 · 右键快捷菜单 · F1 截图"
	trayTipCtrlAltF12 = "截个图 · 左键设置 · 右键快捷菜单 · Ctrl + Alt + F12 截图"
	trayTipBare       = "截个图 · 左键设置 · 右键快捷菜单"
)

// newWebTrayTestShell 造一个只有设置文件的壳：不建窗口、不注册真热键。
func newWebTrayTestShell(t *testing.T, hotkey string) (*webShell, *[]string) {
	t.Helper()
	state := settings.Defaults()
	state.Hotkey = hotkey
	shell := &webShell{profile: &previewProfile{file: filepath.Join(t.TempDir(), "settings.json"), state: state}}
	tips := &[]string{}
	shell.trayTip = func(tip string) { *tips = append(*tips, tip) }
	return shell, tips
}

func lastTrayTip(tips []string) string {
	if len(tips) == 0 {
		return ""
	}
	return tips[len(tips)-1]
}

// 提示文案与原版 main/index.cjs 同形，键名按原版 hotkeyLabel 展开成「Ctrl + Alt + F12」。
func TestWebTrayToolTipFollowsHotkey(t *testing.T) {
	cases := []struct{ hotkey, want string }{
		{"F1", trayTipF1},
		{"Ctrl+Alt+F12", trayTipCtrlAltF12},
		{"F1 ", trayTipF1},
		{"", trayTipBare},
		{"   ", trayTipBare},
	}
	for _, tc := range cases {
		if got := trayToolTipFor(tc.hotkey); got != tc.want {
			t.Fatalf("trayToolTipFor(%q) = %q, want %q", tc.hotkey, got, tc.want)
		}
	}
}

// 启动时托盘悬停提示要和原版一样带上当前截图键，而不是固定一句「截个图」。
func TestSetupWebTrayStartsWithConfiguredHotkey(t *testing.T) {
	oldNew := newTrayIcon
	defer func() { newTrayIcon = oldNew }()
	var gotOpts mygo.TrayOptions
	newTrayIcon = func(opts mygo.TrayOptions) (trayIcon, error) {
		gotOpts = opts
		return &fakeTrayIcon{}, nil
	}
	shell, _ := newWebTrayTestShell(t, "F1")
	ctl, err := setupWebTray(shell)
	if err != nil || ctl == nil {
		t.Fatalf("托盘没建起来：%+v,%v", ctl, err)
	}
	if got := gotOpts.ToolTip; got != trayTipF1 {
		t.Fatalf("启动提示 = %q", got)
	}
}

// 改键成功：提示立刻换成新键，不等设置落盘。
func TestRegisterHotkeyRefreshesTrayToolTipOnSuccess(t *testing.T) {
	stubClipboardHotkeys(t)
	shell, tips := newWebTrayTestShell(t, "F1")
	if err := shell.registerHotkey("Ctrl+Alt+F12"); err != nil {
		t.Fatal(err)
	}
	if got := lastTrayTip(*tips); got != trayTipCtrlAltF12 {
		t.Fatalf("改键成功后提示 = %q", got)
	}
}

// 改键失败：提示仍指向还生效的旧键，不写没抢到的组合。
func TestRegisterHotkeyFailureKeepsWorkingHotkeyInTrayToolTip(t *testing.T) {
	spy := stubClipboardHotkeys(t)
	spy.regErrs["Ctrl+Shift+Q"] = errors.New("被占用")
	shell, tips := newWebTrayTestShell(t, "F1")
	shell.hk = &hotkeyController{acc: "F1"}
	if err := shell.registerHotkey("Ctrl+Shift+Q"); err == nil {
		t.Fatal("被占用的键不该注册成功")
	}
	if got := lastTrayTip(*tips); got != trayTipF1 {
		t.Fatalf("改键失败后提示 = %q", got)
	}
}

// 启动就没注册上：提示退回设置里写的键，与原版 currentHotkey 同口径。
func TestRegisterHotkeyFailureFallsBackToConfiguredKey(t *testing.T) {
	spy := stubClipboardHotkeys(t)
	spy.regErrs["Ctrl+Alt+F12"] = errors.New("被占用")
	shell, tips := newWebTrayTestShell(t, "F1")
	if err := shell.registerHotkey("Ctrl+Alt+F12"); err == nil {
		t.Fatal("被占用的键不该注册成功")
	}
	if got := lastTrayTip(*tips); got != trayTipF1 {
		t.Fatalf("注册失败后提示 = %q", got)
	}
}

// 设置页改键成功：提示跟到真正落盘的新键。
func TestSetHotkeyUpdatesTrayToolTip(t *testing.T) {
	stubClipboardHotkeys(t)
	shell, _ := newClipboardHotkeyShell(t)
	tips := &[]string{}
	shell.trayTip = func(tip string) { *tips = append(*tips, tip) }
	if _, err := (&shotService{shell: shell}).SetHotkey("Ctrl+Alt+F12", ""); err != nil {
		t.Fatal(err)
	}
	if shell.profile.state.Hotkey != "Ctrl+Alt+F12" {
		t.Fatalf("设置没落盘：%q", shell.profile.state.Hotkey)
	}
	if got := lastTrayTip(*tips); got != trayTipCtrlAltF12 {
		t.Fatalf("改键成功后提示 = %q", got)
	}
}

// 设置页改键失败：设置与提示都留在旧键，不把候选键写上去。
func TestSetHotkeyFailureKeepsTrayToolTipOnOldKey(t *testing.T) {
	spy := stubClipboardHotkeys(t)
	spy.regErrs["Ctrl+Shift+Q"] = errors.New("被占用")
	spy.regErrs["F1"] = errors.New("被占用")
	shell, _ := newClipboardHotkeyShell(t)
	tips := &[]string{}
	shell.trayTip = func(tip string) { *tips = append(*tips, tip) }
	if _, err := (&shotService{shell: shell}).SetHotkey("Ctrl+Shift+Q", ""); err == nil {
		t.Fatal("被占用的键不该保存成功")
	}
	if shell.profile.state.Hotkey != "F1" {
		t.Fatalf("失败后设置被改了：%q", shell.profile.state.Hotkey)
	}
	if got := lastTrayTip(*tips); got != trayTipF1 {
		t.Fatalf("改键失败后提示 = %q", got)
	}
}

// 退出：先把提示换成「正在退出」，再收托盘。
func TestBeforeQuitSetsExitToolTipBeforeDroppingTray(t *testing.T) {
	stubDiagFile(t)
	shell, _ := newWebTrayTestShell(t, "F1")
	icon := &fakeTrayIcon{}
	shell.tray = &trayController{icon: icon}
	last := ""
	destroyedWhenTip := -1
	shell.trayTip = func(tip string) {
		last = tip
		destroyedWhenTip = icon.destroyCount
	}
	shell.beforeQuit(&mygo.QuitEvent{})
	if last != webTrayQuitToolTip {
		t.Fatalf("退出提示 = %q", last)
	}
	if destroyedWhenTip != 0 {
		t.Fatal("退出提示得写在收托盘之前")
	}
	if icon.destroyCount != 1 {
		t.Fatalf("托盘销毁次数 = %d, want 1", icon.destroyCount)
	}
	if !shell.quitting {
		t.Fatal("beforeQuit 应进入退出态")
	}
}

// 没有托盘（未启用或创建失败）时写提示必须安静跳过。
func TestTrayToolTipWithoutTrayIsNoOp(t *testing.T) {
	stubDiagFile(t)
	stubClipboardHotkeys(t)
	shell := &webShell{profile: &previewProfile{state: settings.Defaults()}}
	shell.refreshTrayToolTip()
	shell.setTrayToolTipText(webTrayQuitToolTip)
	if err := shell.registerHotkey("F1"); err != nil {
		t.Fatal(err)
	}
	shell.beforeQuit(&mygo.QuitEvent{})
}
