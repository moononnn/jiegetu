package main

import (
	"path/filepath"
	"testing"
	"time"

	"goapp/internal/settings"
)

func newTrayMenuTestShell(t *testing.T) *webShell {
	t.Helper()
	state := settings.Defaults()
	state.Hotkey = "F1"
	state.Clipboard.Enabled = true
	state.Clipboard.Paused = true
	state.Clipboard.Hotkey = "Ctrl+Alt+V"
	return &webShell{profile: &previewProfile{file: filepath.Join(t.TempDir(), "settings.json"), state: state}}
}

// 状态只拿菜单要的字段：快捷键文案、能否完成长截图、上一张、剪贴板相位。
func TestTrayMenuStateReflectsSettings(t *testing.T) {
	shell := newTrayMenuTestShell(t)
	got := shell.trayMenuState()
	if got.HotkeyLabel != "F1" {
		t.Errorf("快捷键文案 = %q，想要 F1", got.HotkeyLabel)
	}
	if got.HotkeyRegistered {
		t.Error("没注册热键时不该报已注册")
	}
	if got.CanFinishScroll {
		t.Error("没有长截图会话时不该能完成")
	}
	if got.HasLastFile {
		t.Error("还没截过图时不该有上一张")
	}
	if got.ClipboardHotkey != "Ctrl + Alt + V" {
		t.Errorf("剪贴板快捷键文案 = %q", got.ClipboardHotkey)
	}
	if !got.ClipboardEnabled || !got.ClipboardPaused {
		t.Errorf("剪贴板相位 = enabled %v paused %v", got.ClipboardEnabled, got.ClipboardPaused)
	}
}

// 有进行中的长截图会话时可完成；注册热键后热键算已注册。
func TestTrayMenuStateCanFinishScroll(t *testing.T) {
	shell := newTrayMenuTestShell(t)
	shell.hk = &hotkeyController{acc: "F1"}
	shell.scroll = &webScrollSession{}
	got := shell.trayMenuState()
	if !got.CanFinishScroll {
		t.Error("有长截图会话时应该能完成")
	}
	if !got.HotkeyRegistered {
		t.Error("注册了热键应该报已注册")
	}
}

// 没开菜单时任何动作都被拒，免得页面拿到越权能力。
func TestTrayMenuActionRequiresOpenMenu(t *testing.T) {
	svc := &trayMenuService{shell: newTrayMenuTestShell(t)}
	if _, err := svc.Action("capture"); err == nil {
		t.Fatal("菜单没开时动作应该被拒")
	}
}

// 白名单外的动作一律不执行。
func TestTrayMenuActionRejectsUnknown(t *testing.T) {
	shell := newTrayMenuTestShell(t)
	shell.trayMenu = &trayMenuHost{ready: true}
	svc := &trayMenuService{shell: shell}
	if _, err := svc.Action("format-disk"); err == nil {
		t.Fatal("未知动作应该被拒")
	}
}

// 没有长截图会话时，finish-scroll 报错，不会空跑。
func TestTrayMenuActionRejectsFinishWithoutScroll(t *testing.T) {
	shell := newTrayMenuTestShell(t)
	shell.trayMenu = &trayMenuHost{ready: true}
	svc := &trayMenuService{shell: shell}
	if _, err := svc.Action("finish-scroll"); err == nil {
		t.Fatal("没有长截图时 finish-scroll 应该报错")
	}
}

// 刚关掉的菜单不因这次右键的重开请求而闪一下又开。
func TestToggleTrayMenuDebouncesRightAfterClose(t *testing.T) {
	shell := newTrayMenuTestShell(t)
	shell.trayMenuClosedAt = time.Now()
	shell.toggleTrayMenu()
	if shell.trayMenu != nil {
		t.Fatal("刚关掉 350ms 内不该重开")
	}
}
