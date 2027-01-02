package main

import (
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"goapp/internal/settings"
)

func TestSetThemeReturnsFullStateAndAppliesNativeSource(t *testing.T) {
	oldApply := applyNativeThemeSource
	var applied []string
	applyNativeThemeSource = func(source string) { applied = append(applied, source) }
	t.Cleanup(func() { applyNativeThemeSource = oldApply })

	dir := t.TempDir()
	shell := &webShell{profile: &previewProfile{
		file:  filepath.Join(dir, "settings.json"),
		state: settings.Defaults(),
	}}
	shell.profile.state.SaveFolder = dir
	shell.profile.state.RoundedOutput = true
	shell.status = "就绪"
	svc := &shotService{shell: shell}

	next, err := svc.SetTheme("dark")
	if err != nil {
		t.Fatalf("切深色失败：%v", err)
	}
	if next.Theme.Source != "dark" || !next.Theme.Dark {
		t.Fatalf("回包主题应为深色：%+v", next.Theme)
	}
	// 设置页拿到回包会整包 showState；不能只剩主题，否则开机自启等开关会被当 false 清掉。
	if next.SaveFolder != dir || !next.RoundedOutput || next.Message != "就绪" {
		t.Fatalf("回包必须是完整设置态：%+v", next)
	}
	if len(applied) != 1 || applied[0] != "dark" {
		t.Fatalf("应把深色交给 MyGo 强制外观：%v", applied)
	}
	saved, err := settings.Load(shell.profile.file)
	if err != nil || saved.Theme != "dark" {
		t.Fatalf("主题没有落盘：saved=%+v err=%v", saved, err)
	}

	if _, err := svc.SetTheme("neon"); err == nil {
		t.Fatal("非法主题应报错")
	}
	if len(applied) != 1 || shell.profile.state.Theme != "dark" {
		t.Fatalf("非法主题不应动原生外观或设置：applied=%v theme=%q", applied, shell.profile.state.Theme)
	}

	next, err = svc.SetTheme("light")
	if err != nil || next.Theme.Source != "light" || next.Theme.Dark {
		t.Fatalf("切浅色回包不对：next=%+v err=%v", next, err)
	}
	if len(applied) != 2 || applied[1] != "light" {
		t.Fatalf("切浅色也应交给 MyGo：%v", applied)
	}
}

func TestNormalizeThemeSource(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"dark", "dark"}, {"light", "light"}, {"system", "system"}, {"", "system"}, {"neon", "system"},
	} {
		if got := normalizeThemeSource(tc.in); got != tc.want {
			t.Errorf("normalizeThemeSource(%q) = %q，想要 %q", tc.in, got, tc.want)
		}
	}
}

// TestWatchSystemThemeSkipsRegistryWhenFixed 验证固定浅色/深色时不轮询系统注册表、不推主题。
func TestWatchSystemThemeSkipsRegistryWhenFixed(t *testing.T) {
	oldLight, oldInterval, oldPost := systemThemeLight, systemThemePollInterval, postWatchedTheme
	t.Cleanup(func() {
		systemThemeLight, systemThemePollInterval, postWatchedTheme = oldLight, oldInterval, oldPost
	})
	var reads atomic.Int32
	systemThemeLight = func() (bool, bool) {
		reads.Add(1)
		return false, true
	}
	systemThemePollInterval = 10 * time.Millisecond
	posted := make(chan themeState, 8)
	postWatchedTheme = func(_ *webShell, next themeState) { posted <- next }

	shell := &webShell{profile: &previewProfile{state: settings.Defaults()}}
	shell.setThemeSource("dark")
	stop := shell.watchSystemTheme()
	time.Sleep(120 * time.Millisecond)
	stop()
	stop() // 解除订阅可重复调用
	if got := reads.Load(); got != 0 {
		t.Fatalf("固定主题不该读系统注册表轮询，实际读了 %d 次", got)
	}
	select {
	case next := <-posted:
		t.Fatalf("固定主题不该推主题变化：%+v", next)
	default:
	}
}

// TestWatchSystemThemeSyncsImmediatelyWhenSwitchedToSystem 验证切回跟随系统时立即核对同步，
// 之后系统深浅变化继续跟随，取消订阅后不再推送。
func TestWatchSystemThemeSyncsImmediatelyWhenSwitchedToSystem(t *testing.T) {
	oldLight, oldInterval, oldPost, oldApply := systemThemeLight, systemThemePollInterval, postWatchedTheme, applyNativeThemeSource
	t.Cleanup(func() {
		systemThemeLight, systemThemePollInterval, postWatchedTheme, applyNativeThemeSource = oldLight, oldInterval, oldPost, oldApply
	})
	var light atomic.Bool
	light.Store(true) // 系统当前浅色
	var reads atomic.Int32
	systemThemeLight = func() (bool, bool) {
		reads.Add(1)
		return light.Load(), true
	}
	systemThemePollInterval = 20 * time.Millisecond
	posted := make(chan themeState, 32)
	postWatchedTheme = func(_ *webShell, next themeState) { posted <- next }
	applyNativeThemeSource = func(string) {}

	dir := t.TempDir()
	st := settings.Defaults()
	st.Theme = "dark"
	st.SaveFolder = dir
	shell := &webShell{profile: &previewProfile{file: filepath.Join(dir, "settings.json"), state: st}}
	shell.theme = currentTheme("dark")
	shell.setThemeSource("dark")
	stop := shell.watchSystemTheme()
	defer stop()
	time.Sleep(90 * time.Millisecond)
	if reads.Load() != 0 {
		t.Fatalf("固定深色时不该读注册表：%d", reads.Load())
	}

	// 切回跟随系统：不等轮询点，立即核对并同步。
	svc := &shotService{shell: shell}
	start := time.Now()
	state, err := svc.SetTheme("system")
	if err != nil {
		t.Fatalf("切回跟随系统失败：%v", err)
	}
	if state.Theme.Source != "system" || state.Theme.Dark {
		t.Fatalf("切回系统后设置态不对：%+v", state.Theme)
	}
	select {
	case next := <-posted:
		if next.Source != "system" || next.Dark {
			t.Fatalf("立即同步推来的主题不对：%+v", next)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("切回跟随系统应立即同步，没等到推送")
	}
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Fatalf("切回跟随系统同步太慢：%v", elapsed)
	}

	// 之后系统改成深色：轮询继续跟随并推送。
	light.Store(false)
	deadline := time.After(time.Second)
	for {
		select {
		case next := <-posted:
			if next.Source == "system" && next.Dark {
				goto followed
			}
		case <-deadline:
			t.Fatal("跟随系统后系统深浅变化应被跟上")
		}
	}
followed:
	stop()
	for len(posted) > 0 {
		<-posted
	}
	before := reads.Load()
	light.Store(true)
	time.Sleep(80 * time.Millisecond)
	if len(posted) != 0 {
		t.Fatalf("取消订阅后不该再推送：%d", len(posted))
	}
	if reads.Load() > before+1 {
		t.Fatalf("取消订阅后不该继续轮询：before=%d after=%d", before, reads.Load())
	}
}
