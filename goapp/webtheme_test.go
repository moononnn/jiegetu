package main

import (
	"path/filepath"
	"testing"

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
