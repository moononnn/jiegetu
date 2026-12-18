package main

import (
	"strings"
	"sync"

	"github.com/egoist/mygo"
)

const (
	testHotkeyAccelerator = "Ctrl+Alt+F12"
	testHotkeyDescription = "截个图 Go 试验版"
)

// 注入点只服务逻辑测试；生产固定走 MyGo GlobalShortcut。
var (
	registerGlobalShortcut = func(acc string, opts mygo.GlobalShortcutOptions, fn func()) error {
		return mygo.GlobalShortcut.RegisterWith(acc, opts, fn)
	}
	unregisterGlobalShortcut = func(acc string) { mygo.GlobalShortcut.Unregister(acc) }
)

type hotkeyController struct {
	acc  string
	once sync.Once
}

func (c *hotkeyController) cleanup() {
	if c == nil {
		return
	}
	c.once.Do(func() { unregisterGlobalShortcut(c.acc) })
}

func hotkeyPrereqsMet(trayReady, desktop, helperValid bool) bool {
	return trayReady && desktop && helperValid
}

func hotkeyTriggerBlocked(busy, overlayActive, closing, quitSequence bool) bool {
	return busy || overlayActive || closing || quitSequence
}

// setupTestHotkey 只在显式 -test-hotkey 且先决条件全部满足时注册固定实验键。
// 冲突或条件不足只写提示，不动窗口按钮与既有状态。
func (a *app) setupTestHotkey(enabled bool) {
	if !enabled {
		return
	}
	if !hotkeyPrereqsMet(a.tray != nil, a.desktop, strings.TrimSpace(a.helper) != "") {
		a.hotkeyMessage = "实验快捷键未启用：需 -tray 托盘就绪，并以 -desktop 加有效 -helper 启动"
		return
	}
	err := registerGlobalShortcut(testHotkeyAccelerator,
		mygo.GlobalShortcutOptions{Description: testHotkeyDescription},
		a.triggerTestHotkey)
	if err != nil {
		a.hotkeyMessage = "实验快捷键注册失败：" + err.Error()
		return
	}
	ctl := &hotkeyController{acc: testHotkeyAccelerator}
	a.hotkey = ctl
	a.hotkeyMessage = "已启用实验快捷键 " + testHotkeyAccelerator
	mygo.App.OnQuit(ctl.cleanup)
}

// triggerTestHotkey 由 MyGo 在主线程回调；有未完成输出、框选或退出流程时
// 不重入采集。
func (a *app) triggerTestHotkey() {
	if hotkeyTriggerBlocked(a.busy || a.editor != nil, a.overlayActive, a.closing, a.quitSequence) {
		return
	}
	if a.testHotkeyAction != nil {
		a.testHotkeyAction()
		return
	}
	a.startCapture()
}
