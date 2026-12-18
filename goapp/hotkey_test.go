package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo"
)

func stubHotkeyGlobals(t *testing.T) (*int, *int) {
	t.Helper()
	oldReg, oldUnreg := registerGlobalShortcut, unregisterGlobalShortcut
	registrations := 0
	unregistrations := 0
	registerGlobalShortcut = func(string, mygo.GlobalShortcutOptions, func()) error {
		registrations++
		return nil
	}
	unregisterGlobalShortcut = func(string) { unregistrations++ }
	t.Cleanup(func() { registerGlobalShortcut, unregisterGlobalShortcut = oldReg, oldUnreg })
	return &registrations, &unregistrations
}

func TestFixedHotkeyDoesNotTakeOriginalKeys(t *testing.T) {
	if testHotkeyAccelerator != "Ctrl+Alt+F12" {
		t.Fatalf("实验键必须是固定的 Ctrl+Alt+F12，得到 %q", testHotkeyAccelerator)
	}
	if testHotkeyAccelerator == "F1" {
		t.Fatal("绝不能注册原版 F1")
	}
	if !strings.Contains(testHotkeyDescription, "试验版") {
		t.Fatalf("描述应标明试验版：%q", testHotkeyDescription)
	}
}

func TestHotkeyPrereqsMatrix(t *testing.T) {
	cases := []struct {
		name                          string
		trayReady, desktop, helperSet bool
		want                          bool
	}{
		{"三者齐备", true, true, true, true},
		{"无托盘", false, true, true, false},
		{"无 desktop", true, false, true, false},
		{"helper 为空", true, true, false, false},
		{"只有 test-hotkey 本身", false, false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hotkeyPrereqsMet(tc.trayReady, tc.desktop, tc.helperSet); got != tc.want {
				t.Fatalf("hotkeyPrereqsMet = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHotkeyTriggerGuards(t *testing.T) {
	cases := []struct {
		name                                       string
		busy, overlayActive, closing, quitSequence bool
		wantRun                                    bool
	}{
		{"空闲放行", false, false, false, false, true},
		{"取帧中", true, false, false, false, false},
		{"屏上框选中", false, true, false, false, false},
		{"退出中", false, false, true, false, false},
		{"退出序列中", false, false, false, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := &app{busy: tc.busy, overlayActive: tc.overlayActive, closing: tc.closing, quitSequence: tc.quitSequence}
			runs := 0
			a.testHotkeyAction = func() { runs++ }
			a.triggerTestHotkey()
			if (runs == 1) != tc.wantRun {
				t.Fatalf("回调执行 = %d, wantRun %v", runs, tc.wantRun)
			}
		})
	}
}

func TestSetupHotkeyDisabledDoesNotRegister(t *testing.T) {
	registrations, unregistrations := stubHotkeyGlobals(t)
	a := &app{}
	a.setupTestHotkey(false)
	if *registrations != 0 || *unregistrations != 0 {
		t.Fatalf("未启用却动了全局快捷键：注册 %d，注销 %d", *registrations, *unregistrations)
	}
	if a.hotkey != nil || a.hotkeyMessage != "" {
		t.Fatalf("未启用不应留下状态：%+v, %q", a.hotkey, a.hotkeyMessage)
	}
}

func TestSetupHotkeyMissingPrereqsDoesNotRegister(t *testing.T) {
	registrations, _ := stubHotkeyGlobals(t)
	cases := []struct {
		name    string
		tray    bool
		desktop bool
		helper  string
	}{
		{"无托盘", false, true, `C:\helper.exe`},
		{"无 desktop", true, false, `C:\helper.exe`},
		{"helper 无效空串", true, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := *registrations
			a := &app{helper: tc.helper, desktop: tc.desktop}
			if tc.tray {
				a.tray = &trayController{}
			}
			a.setupTestHotkey(true)
			if *registrations != before {
				t.Fatal("先决条件不足仍尝试注册")
			}
			if a.hotkey != nil {
				t.Fatal("先决条件不足不应留下 controller")
			}
			if !strings.Contains(a.hotkeyMessage, "实验快捷键未启用") {
				t.Fatalf("提示不可见：%q", a.hotkeyMessage)
			}
		})
	}
}

func TestSetupHotkeyConflictKeepsWindowUsable(t *testing.T) {
	oldReg, oldUnreg := registerGlobalShortcut, unregisterGlobalShortcut
	defer func() { registerGlobalShortcut, unregisterGlobalShortcut = oldReg, oldUnreg }()
	registerGlobalShortcut = func(string, mygo.GlobalShortcutOptions, func()) error {
		return errors.New("已被占用")
	}
	unregisterGlobalShortcut = func(string) { t.Fatal("注册失败不该注销") }

	a := &app{tray: &trayController{}, desktop: true, helper: `C:\helper.exe`}
	a.setupTestHotkey(true)
	if a.hotkey != nil {
		t.Fatal("冲突时不应留下 controller")
	}
	if !strings.Contains(a.hotkeyMessage, "注册失败") {
		t.Fatalf("冲突提示不可见：%q", a.hotkeyMessage)
	}
	if a.busy || a.closing || a.dragging {
		t.Fatal("注册冲突不得改动窗口可用性状态")
	}
}

func TestSetupHotkeySuccessUsesFixedKeyAndCleanupIsIdempotent(t *testing.T) {
	oldReg, oldUnreg := registerGlobalShortcut, unregisterGlobalShortcut
	defer func() { registerGlobalShortcut, unregisterGlobalShortcut = oldReg, oldUnreg }()

	var gotAcc string
	var gotOpts mygo.GlobalShortcutOptions
	var gotFn func()
	unregistrations := 0
	registerGlobalShortcut = func(acc string, opts mygo.GlobalShortcutOptions, fn func()) error {
		gotAcc, gotOpts, gotFn = acc, opts, fn
		return nil
	}
	unregisterGlobalShortcut = func(acc string) {
		unregistrations++
		if acc != testHotkeyAccelerator {
			t.Fatalf("注销键 = %q, want %q", acc, testHotkeyAccelerator)
		}
	}

	a := &app{tray: &trayController{}, desktop: true, helper: `C:\helper.exe`}
	a.setupTestHotkey(true)
	if gotAcc != testHotkeyAccelerator {
		t.Fatalf("注册键 = %q", gotAcc)
	}
	if gotOpts.Description != testHotkeyDescription {
		t.Fatalf("描述 = %q", gotOpts.Description)
	}
	if a.hotkey == nil {
		t.Fatal("注册成功后应有 controller")
	}
	if !strings.Contains(a.hotkeyMessage, testHotkeyAccelerator) {
		t.Fatalf("成功提示 = %q", a.hotkeyMessage)
	}
	if unregistrations != 0 {
		t.Fatal("注册后立刻注销了")
	}

	runs := 0
	a.testHotkeyAction = func() { runs++ }
	gotFn()
	if runs != 1 {
		t.Fatalf("注册回调未接测试动作：%d", runs)
	}

	a.hotkey.cleanup()
	a.hotkey.cleanup()
	if unregistrations != 1 {
		t.Fatalf("清理不幂等，注销次数 = %d", unregistrations)
	}
}
