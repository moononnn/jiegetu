package main

import (
	"errors"
	"image"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"goapp/internal/settings"
)

func TestPreviewSettingsPathUsesFixedIsolatedDir(t *testing.T) {
	root := t.TempDir()
	old := userConfigDir
	userConfigDir = func() (string, error) { return root, nil }
	defer func() { userConfigDir = old }()

	got, err := previewSettingsPath()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "Jiegetu-Go-Preview", "settings.json")
	if got != want {
		t.Fatalf("配置路径 = %q, want %q", got, want)
	}
}

func TestNewPreviewProfileDisabledDoesNotTouchConfigRoot(t *testing.T) {
	called := false
	old := userConfigDir
	userConfigDir = func() (string, error) {
		called = true
		return t.TempDir(), nil
	}
	defer func() { userConfigDir = old }()

	profile, err := newPreviewProfile(false)
	if err != nil {
		t.Fatal(err)
	}
	if profile != nil {
		t.Fatal("未启用 -profile 时不应创建配置对象")
	}
	if called {
		t.Fatal("未启用 -profile 时不得访问配置根")
	}
}

func TestLoadPreviewProfileMissingIsDefaultsWithoutWriting(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "nested", "Jiegetu-Go-Preview")
	file := filepath.Join(directory, "settings.json")
	profile := loadPreviewProfile(file)
	if profile.loadErr != nil {
		t.Fatalf("缺文件不应报错：%v", profile.loadErr)
	}
	if !reflect.DeepEqual(profile.state, settings.Defaults()) {
		t.Fatalf("缺文件应回默认：%+v", profile.state)
	}
	if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("只读 Load 不得落盘，stat 结果 %v", err)
	}
	if _, err := os.Stat(directory); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("只读 Load 不得建目录，stat 结果 %v", err)
	}
}

func TestLoadPreviewProfileReadsOnly(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	want := settings.Defaults()
	want.RoundedOutput = true
	if err := settings.Save(file, want); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	profile := loadPreviewProfile(file)
	if profile.loadErr != nil {
		t.Fatalf("Load 失败：%v", profile.loadErr)
	}
	if !profile.state.RoundedOutput {
		t.Fatal("Load 应读出 roundedOutput")
	}
	after, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("Load 不得修改原文件")
	}
}

func TestToggleDefaultRoundedSavesCreatesDirAndCommitsMemory(t *testing.T) {
	a, tt, queue := newTestApp(t)
	root := t.TempDir()
	file := filepath.Join(root, previewProfileDir, "settings.json")
	a.profile = loadPreviewProfile(file)
	a.defaultRounded = a.profile.state.RoundedOutput
	tt.Frame()

	// 新选区先按当前默认（关）起步。
	tt.Press(a.boxX+128, a.boxY+100)
	tt.Move(a.boxX+256, a.boxY+200)
	tt.Release(a.boxX+256, a.boxY+200)
	tt.Frame()
	if a.rounded {
		t.Fatal("默认关时新建选区不应带圆角")
	}

	// 本次选区单独打开圆角，默认切换不应改它。
	if err := tt.Click("圆角"); err != nil {
		t.Fatal(err)
	}
	if !a.rounded {
		t.Fatal("本次圆角未开")
	}
	if err := tt.Click("默认圆角"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, queue, "默认圆角保存完成", func() bool {
		return !a.savingDefault && strings.Contains(a.status, "已保存默认圆角")
	})
	if !a.defaultRounded {
		t.Fatal("保存成功后默认开关未提交内存")
	}
	if !a.profile.state.RoundedOutput {
		t.Fatal("保存成功后配置状态未提交内存")
	}
	if !a.rounded {
		t.Fatal("默认圆角变化改了当次选区")
	}
	if info, err := os.Stat(filepath.Dir(file)); err != nil || !info.IsDir() {
		t.Fatalf("显式点击应创建隔离目录，stat 结果 %v", err)
	}
	loaded, err := settings.Load(file)
	if err != nil {
		t.Fatal(err)
	}
	want := settings.Defaults()
	want.RoundedOutput = true
	if !reflect.DeepEqual(loaded, want) {
		t.Fatalf("磁盘读回 = %+v, want %+v", loaded, want)
	}
}

func TestDefaultRoundedSaveFailureKeepsMemoryAndShowsError(t *testing.T) {
	a, tt, queue := newTestApp(t)
	root := t.TempDir()
	blocker := filepath.Join(root, "blocker")
	if err := os.WriteFile(blocker, []byte("占用"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.profile = &previewProfile{file: filepath.Join(blocker, "settings.json"), state: settings.Defaults()}
	a.profile.state.RoundedOutput = true
	a.defaultRounded = true
	tt.Frame()

	// 新建选区先跟随默认（开），再把本次圆角关掉，让它与默认不同。
	tt.Press(a.boxX+128, a.boxY+100)
	tt.Move(a.boxX+256, a.boxY+200)
	tt.Release(a.boxX+256, a.boxY+200)
	tt.Frame()
	if !a.rounded {
		t.Fatal("默认开时新建选区应带圆角")
	}
	if err := tt.Click("圆角"); err != nil {
		t.Fatal(err)
	}
	if a.rounded {
		t.Fatal("本次圆角未关")
	}

	if err := tt.Click("默认圆角"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, queue, "默认圆角保存失败回执", func() bool {
		return !a.savingDefault && strings.Contains(a.status, "未保存")
	})
	if !a.defaultRounded {
		t.Fatal("失败后默认开关未回滚")
	}
	if !a.profile.state.RoundedOutput {
		t.Fatal("失败后内存配置被改写")
	}
	if a.rounded {
		t.Fatal("失败后当次选区被改写")
	}
	if _, err := os.Stat(filepath.Join(blocker, "settings.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("失败不得写出文件，stat 结果 %v", err)
	}
}

func TestUnreadableProfileCannotBeOverwritten(t *testing.T) {
	a, _, _ := newTestApp(t)
	path := filepath.Join(t.TempDir(), "settings.json")
	original := make([]byte, 300*1024)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	a.profile = loadPreviewProfile(path)
	if a.profile.loadErr == nil {
		t.Fatal("超限文件未报读取错误")
	}
	a.defaultRounded = true // 界面的草稿不能写进不可读的配置。
	a.saveDefaultRounded()
	if a.busy || a.initialRounded() {
		t.Fatal("读取失败后仍打开了默认值或启动写入")
	}
	got, err := os.ReadFile(path)
	if err != nil || len(got) != len(original) {
		t.Fatalf("配置被覆盖：len=%d err=%v", len(got), err)
	}
}

func TestNewFrameInitialRoundedFromProfile(t *testing.T) {
	a, _, queue := newTestApp(t)
	a.profile = loadPreviewProfile(filepath.Join(t.TempDir(), "settings.json"))
	a.profile.state.RoundedOutput = true
	a.defaultRounded = true
	a.rounded = false
	exe, _ := fakeEnv(t, "ok")
	a.helper = exe
	a.hasROI = true
	a.roi = image.Rect(0, 0, 2, 2)
	a.startCapture()
	waitFor(t, queue, "新帧到达", func() bool { return a.status != "取帧中…" && a.status != "测试" })
	if !a.rounded {
		t.Fatal("新抓帧应以默认圆角为初始当前值")
	}
}

func TestNewSelectionInitialRoundedFromProfile(t *testing.T) {
	a, tt, _ := newTestApp(t)
	a.profile = loadPreviewProfile(filepath.Join(t.TempDir(), "settings.json"))
	a.profile.state.RoundedOutput = true
	a.defaultRounded = true
	a.rounded = false
	tt.Frame()

	tt.Press(a.boxX+128, a.boxY+100)
	tt.Move(a.boxX+256, a.boxY+200)
	tt.Release(a.boxX+256, a.boxY+200)
	tt.Frame()
	if !a.rounded {
		t.Fatal("新建选区应以默认圆角为初始当前值")
	}
}

func TestPreviewEntryAbsentWhenProfileDisabled(t *testing.T) {
	_, tt, _ := newTestApp(t)
	if tt.HasText("默认圆角") {
		t.Fatal("未启用 -profile 不应出现默认圆角入口")
	}
}
