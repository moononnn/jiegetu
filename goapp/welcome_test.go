package main

import (
	"os"
	"path/filepath"
	"testing"

	"goapp/internal/settings"
)

// withConfigDir 把用户配置目录换到临时目录。
func withConfigDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old := userConfigDir
	userConfigDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { userConfigDir = old })
	return dir
}

func TestInstalledWelcomeRequiresInstallerMarker(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "截个图.exe")
	marker := filepath.Join(dir, installedMarker)
	if installedWelcomeAt(exe) {
		t.Fatal("portable builds must not register an installed shortcut")
	}
	for _, tc := range []struct {
		data string
		want bool
	}{
		{"unrelated", false},
		{"jiegetu-go-installed-v1\r\n", true},
	} {
		if err := os.WriteFile(marker, []byte(tc.data), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := installedWelcomeAt(exe); got != tc.want {
			t.Fatalf("installedWelcomeAt = %t with %q, want %t", got, tc.data, tc.want)
		}
	}
}

func TestAutoLaunchLeavesOtherInstallAloneAndCanTurnOff(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "截个图.exe")
	other := `"C:\other\截个图.exe"`
	values := map[string]string{runValueName: other}
	oldRead, oldWrite := readAutoLaunch, writeAutoLaunch
	t.Cleanup(func() { readAutoLaunch, writeAutoLaunch = oldRead, oldWrite })
	readAutoLaunch = func(_, name string) (string, error) { return values[name], nil }
	writeAutoLaunch = func(_, name, value string) error { values[name] = value; return nil }
	shell := welcomeTestShell()
	shell.profile.file = filepath.Join(dir, "settings.json")
	if err := setAutoLaunchForExe(shell, exe, true); err == nil || values[runValueName] != other {
		t.Fatal("portable must not take a Run entry owned by another build")
	}
	if err := setAutoLaunchForExe(shell, exe, false); err != nil || values[runValueName] != other {
		t.Fatalf("disable must not delete another build's entry: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, installedMarker), []byte("jiegetu-go-installed-v1\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := setAutoLaunchForExe(shell, exe, true); err != nil || !ownsAutoLaunch(exe, values["Jiegetu.Go.Installed"]) {
		t.Fatalf("installer should use its own Run entry: %v", err)
	}
	if err := setAutoLaunchForExe(shell, exe, false); err != nil || shell.profile.state.AutoLaunch || values["Jiegetu.Go.Installed"] != "" {
		t.Fatalf("disable should save and succeed: %v", err)
	}
	if values[runValueName] != other {
		t.Fatal("installed build touched the legacy Run entry")
	}
}

func welcomeTestShell() *webShell {
	return &webShell{profile: &previewProfile{state: settings.Defaults()}}
}

// 开发版不打扰，哪怕有 pending 标记。
func TestMaybeOpenWelcomeSkipsDev(t *testing.T) {
	dir := withConfigDir(t)
	root := filepath.Join(dir, productProfileDir)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, welcomePendingName), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	shell := welcomeTestShell()
	if shell.maybeOpenWelcome() {
		t.Fatal("开发版不该弹引导")
	}
}

// 问过就不再问：有 flag 就跳过，不看 exe 的时间戳。
func TestMaybeOpenWelcomeSkipsOnceAsked(t *testing.T) {
	dir := withConfigDir(t)
	root := filepath.Join(dir, productProfileDir)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, welcomeFlagName), []byte(`{"at":"x"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	shell := welcomeTestShell()
	shell.allowAutoLaunch = true
	if shell.maybeOpenWelcome() {
		t.Fatal("问过之后不该再弹")
	}
}

// 安装器留下的 pending 标记会让它再问一遍（只验判定走到“要问”，不真建窗）。
func TestWelcomeFilesHonorPending(t *testing.T) {
	dir := withConfigDir(t)
	root := filepath.Join(dir, productProfileDir)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(root, welcomePendingName)
	if err := os.WriteFile(pending, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	shell := welcomeTestShell()
	flag, gotPending, err := shell.welcomeFiles()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(flag); !os.IsNotExist(err) {
		t.Fatal("flag 不该存在")
	}
	if _, err := os.Stat(gotPending); err != nil {
		t.Fatal("pending 应该在")
	}
}

// 开发／测试进程旁边没有 renderer，不该被当成发行包。
func TestPackagedExeFalseInDev(t *testing.T) {
	if packagedExe() {
		t.Fatal("测试进程旁边没有 renderer，不该算发行包")
	}
}

// markWelcomeDone 写 flag 并清掉 pending。
func TestMarkWelcomeDone(t *testing.T) {
	dir := withConfigDir(t)
	root := filepath.Join(dir, productProfileDir)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(root, welcomePendingName)
	if err := os.WriteFile(pending, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	shell := welcomeTestShell()
	shell.writeWelcomeDone(false)
	if _, err := os.Stat(filepath.Join(root, welcomeFlagName)); err != nil {
		t.Fatalf("没写 welcome-done：%v", err)
	}
	if _, err := os.Stat(pending); err != nil {
		t.Fatalf("便携引导不能消费安装版 pending：%v", err)
	}
	shell.writeWelcomeDone(true)
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		t.Fatal("welcome-pending 应该被清掉")
	}
	if shell.maybeOpenWelcome() == true {
		t.Fatal("标记之后不该再弹")
	}
}
