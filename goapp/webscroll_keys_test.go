package main

import (
	"errors"
	"image"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo"
)

// stubScrollKeyGlobals 把全局键注入点换成记录器，测试结束还原。
func stubScrollKeyGlobals(t *testing.T) (*[]string, *[]string) {
	t.Helper()
	oldReg, oldUnreg := registerGlobalShortcut, unregisterGlobalShortcut
	var registered, unregistered []string
	registerGlobalShortcut = func(acc string, _ mygo.GlobalShortcutOptions, _ func()) error {
		registered = append(registered, acc)
		return nil
	}
	unregisterGlobalShortcut = func(acc string) { unregistered = append(unregistered, acc) }
	t.Cleanup(func() { registerGlobalShortcut, unregisterGlobalShortcut = oldReg, oldUnreg })
	return &registered, &unregistered
}

// scrollTestSession 造一个带冻结拓扑与已注册全局键的会话，供中止路径复用。
func scrollTestSession() *webScrollSession {
	return &webScrollSession{
		token:   "tok",
		screens: []image.Rectangle{image.Rect(0, 0, 1920, 1080)},
		keys:    &scrollKeyController{finish: scrollFinishAccelerator, cancel: scrollCancelAccelerator},
	}
}

func TestScrollKeyAcceleratorsMatchOriginal(t *testing.T) {
	if scrollFinishAccelerator != "Escape" || scrollCancelAccelerator != "Ctrl+Alt+Escape" {
		t.Fatalf("全局键 = %q / %q", scrollFinishAccelerator, scrollCancelAccelerator)
	}
	if scrollFinishDescription == "" || scrollCancelDescription == "" {
		t.Fatal("全局键描述不能为空")
	}
}

func TestRegisterScrollKeysRegistersBothAndCleanupIsIdempotent(t *testing.T) {
	registered, unregistered := stubScrollKeyGlobals(t)
	oldIsolate := isolateProfile
	isolateProfile = false
	defer func() { isolateProfile = oldIsolate }()

	shell := &webShell{}
	session := &webScrollSession{token: "tok"}
	shell.registerScrollKeys(session)
	if !slices.Equal(*registered, []string{scrollFinishAccelerator, scrollCancelAccelerator}) {
		t.Fatalf("注册键 = %v", *registered)
	}
	if session.keys == nil || session.keys.finish != scrollFinishAccelerator || session.keys.cancel != scrollCancelAccelerator {
		t.Fatalf("控制器 = %+v", session.keys)
	}
	session.keys.cleanup()
	session.keys.cleanup()
	if !slices.Equal(*unregistered, []string{scrollFinishAccelerator, scrollCancelAccelerator}) {
		t.Fatalf("注销键 = %v", *unregistered)
	}
}

func TestRegisterScrollKeysIsolatedProfileDoesNotRegister(t *testing.T) {
	registered, unregistered := stubScrollKeyGlobals(t)
	oldIsolate := isolateProfile
	isolateProfile = true
	defer func() { isolateProfile = oldIsolate }()

	(&webShell{}).registerScrollKeys(&webScrollSession{token: "tok"})
	if len(*registered) != 0 || len(*unregistered) != 0 {
		t.Fatalf("隔离自检抢了键：注册 %v，注销 %v", *registered, *unregistered)
	}
}

func TestRegisterScrollKeysConflictKeepsOtherAndCleanupUnregistersOnlySuccess(t *testing.T) {
	oldReg, oldUnreg := registerGlobalShortcut, unregisterGlobalShortcut
	defer func() { registerGlobalShortcut, unregisterGlobalShortcut = oldReg, oldUnreg }()
	var unregistered []string
	registerGlobalShortcut = func(acc string, _ mygo.GlobalShortcutOptions, _ func()) error {
		if acc == scrollFinishAccelerator {
			return errors.New("被占用")
		}
		return nil
	}
	unregisterGlobalShortcut = func(acc string) { unregistered = append(unregistered, acc) }
	oldIsolate := isolateProfile
	isolateProfile = false
	defer func() { isolateProfile = oldIsolate }()

	shell := &webShell{}
	session := &webScrollSession{token: "tok"}
	shell.registerScrollKeys(session)
	if session.keys == nil || session.keys.finish != "" || session.keys.cancel != scrollCancelAccelerator {
		t.Fatalf("控制器 = %+v", session.keys)
	}
	session.keys.cleanup()
	if !slices.Equal(unregistered, []string{scrollCancelAccelerator}) {
		t.Fatalf("注销键 = %v", unregistered)
	}
}

func TestScrollTopologyChanged(t *testing.T) {
	old := webScrollDisplays
	defer func() { webScrollDisplays = old }()
	base := []image.Rectangle{image.Rect(0, 0, 1920, 1080), image.Rect(1920, 0, 3840, 1080)}
	session := &webScrollSession{screens: base}

	webScrollDisplays = func() ([]image.Rectangle, error) { return []image.Rectangle{base[1], base[0]}, nil }
	if session.topologyChanged() {
		t.Fatal("同拓扑换顺序不算变化")
	}
	webScrollDisplays = func() ([]image.Rectangle, error) {
		return append(append([]image.Rectangle{}, base...), image.Rect(3840, 0, 5760, 1080)), nil
	}
	if !session.topologyChanged() {
		t.Fatal("多一块屏要算变化")
	}
	webScrollDisplays = func() ([]image.Rectangle, error) { return nil, errors.New("枚举失败") }
	if !session.topologyChanged() {
		t.Fatal("枚举失败要算变化")
	}
	if (&webScrollSession{}).topologyChanged() {
		t.Fatal("没有冻结基准不算变化")
	}
}

func TestNativeFrameAbortsOnTopologyChange(t *testing.T) {
	oldDisp := webScrollDisplays
	defer func() { webScrollDisplays = oldDisp }()
	webScrollDisplays = func() ([]image.Rectangle, error) { return []image.Rectangle{image.Rect(0, 0, 800, 600)}, nil }
	_, unregistered := stubScrollKeyGlobals(t)
	oldIsolate := isolateProfile
	isolateProfile = true
	defer func() { isolateProfile = oldIsolate }()

	shell := &webShell{scroll: scrollTestSession()}
	svc := &selectionService{shell: shell}
	if _, err := svc.NativeFrame("tok"); err == nil || !strings.Contains(err.Error(), "显示器配置已变化") {
		t.Fatalf("NativeFrame err = %v", err)
	}
	if shell.scroll != nil {
		t.Fatal("拓扑变化后会话应已安全中止")
	}
	if !slices.Equal(*unregistered, []string{scrollFinishAccelerator, scrollCancelAccelerator}) {
		t.Fatalf("中止时注销键 = %v", *unregistered)
	}
}

func TestFinishScrollSessionAbortsOnTopologyChange(t *testing.T) {
	oldDisp := webScrollDisplays
	defer func() { webScrollDisplays = oldDisp }()
	webScrollDisplays = func() ([]image.Rectangle, error) { return []image.Rectangle{image.Rect(0, 0, 800, 600)}, nil }
	_, unregistered := stubScrollKeyGlobals(t)
	oldIsolate := isolateProfile
	isolateProfile = true
	defer func() { isolateProfile = oldIsolate }()

	shell := &webShell{scroll: scrollTestSession()}
	if err := shell.finishScrollSession(shell.scroll); err == nil || !strings.Contains(err.Error(), "显示器配置已变化") {
		t.Fatalf("finishScrollSession err = %v", err)
	}
	if shell.scroll != nil {
		t.Fatal("拓扑变化后会话应已安全中止")
	}
	if !slices.Equal(*unregistered, []string{scrollFinishAccelerator, scrollCancelAccelerator}) {
		t.Fatalf("中止时注销键 = %v", *unregistered)
	}
}

func TestFinishScrollSessionWithoutPageKeepsSession(t *testing.T) {
	oldDisp := webScrollDisplays
	defer func() { webScrollDisplays = oldDisp }()
	webScrollDisplays = func() ([]image.Rectangle, error) { return []image.Rectangle{image.Rect(0, 0, 1920, 1080)}, nil }
	oldIsolate := isolateProfile
	isolateProfile = true
	defer func() { isolateProfile = oldIsolate }()

	shell := &webShell{scroll: scrollTestSession()}
	if err := shell.finishScrollSession(shell.scroll); err == nil || !strings.Contains(err.Error(), "选区页已关闭") {
		t.Fatalf("finishScrollSession err = %v", err)
	}
	if shell.scroll == nil {
		t.Fatal("没有选区页不该中止会话")
	}
}

func TestScrollResultAbortsOnTopologyChange(t *testing.T) {
	oldDisp := webScrollDisplays
	defer func() { webScrollDisplays = oldDisp }()
	webScrollDisplays = func() ([]image.Rectangle, error) { return []image.Rectangle{image.Rect(0, 0, 800, 600)}, nil }
	_, unregistered := stubScrollKeyGlobals(t)
	oldIsolate := isolateProfile
	isolateProfile = true
	defer func() { isolateProfile = oldIsolate }()

	shell := &webShell{scroll: scrollTestSession()}
	svc := &selectionService{shell: shell}
	if ok, err := svc.ScrollResult("tok", "", "", nil); ok || err == nil || !strings.Contains(err.Error(), "显示器配置已变化") {
		t.Fatalf("ScrollResult = %v, %v", ok, err)
	}
	if shell.scroll != nil {
		t.Fatal("拓扑变化后会话应已安全中止")
	}
	if !slices.Equal(*unregistered, []string{scrollFinishAccelerator, scrollCancelAccelerator}) {
		t.Fatalf("中止时注销键 = %v", *unregistered)
	}
}

func TestAbortScrollSessionIgnoresStaleSession(t *testing.T) {
	shell := &webShell{scroll: &webScrollSession{token: "current"}}
	shell.abortScrollSession(&webScrollSession{token: "stale"}, "test")
	if shell.scroll == nil || shell.scroll.token != "current" {
		t.Fatal("不该动当前会话")
	}
}

func TestCancelClearsSessionAndUnregistersKeys(t *testing.T) {
	_, unregistered := stubScrollKeyGlobals(t)
	oldIsolate := isolateProfile
	isolateProfile = true
	defer func() { isolateProfile = oldIsolate }()

	shell := &webShell{scroll: scrollTestSession()}
	svc := &scrollBarService{shell: shell}
	if ok, err := svc.Cancel(); !ok || err != nil {
		t.Fatalf("Cancel = %v, %v", ok, err)
	}
	if shell.scroll != nil {
		t.Fatal("会话应已结束")
	}
	if !slices.Equal(*unregistered, []string{scrollFinishAccelerator, scrollCancelAccelerator}) {
		t.Fatalf("注销键 = %v", *unregistered)
	}
}
