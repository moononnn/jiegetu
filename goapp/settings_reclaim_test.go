package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

type settingsReclaimCheckState struct {
	current   bool
	destroyed bool
	visible   bool
	busy      bool
}

func (st *settingsReclaimCheckState) probe(confirm func() (bool, error)) settingsReclaimProbe {
	return settingsReclaimProbe{
		current:   func() bool { return st.current },
		destroyed: func() bool { return st.destroyed },
		visible:   func() bool { return st.visible },
		busy:      func() bool { return st.busy },
		confirm:   confirm,
	}
}

func TestSettingsReclaimAllowedChecksBeforeAndAfterEval(t *testing.T) {
	ready := func() *settingsReclaimCheckState {
		return &settingsReclaimCheckState{current: true}
	}
	for _, tc := range []struct {
		name string
		set  func(*settingsReclaimCheckState)
	}{
		{"not current", func(st *settingsReclaimCheckState) { st.current = false }},
		{"destroyed", func(st *settingsReclaimCheckState) { st.destroyed = true }},
		{"visible", func(st *settingsReclaimCheckState) { st.visible = true }},
		{"busy", func(st *settingsReclaimCheckState) { st.busy = true }},
	} {
		st := ready()
		tc.set(st)
		confirmCalls := 0
		if settingsReclaimAllowed(st.probe(func() (bool, error) {
			confirmCalls++
			return true, nil
		})) {
			t.Fatalf("%s: 前置条件不满足也允许回收", tc.name)
		}
		if confirmCalls != 0 {
			t.Fatalf("%s: 前置条件不满足仍询问了页面 %d 次", tc.name, confirmCalls)
		}
	}

	for _, tc := range []struct {
		name    string
		confirm func() (bool, error)
	}{
		{"confirm false", func() (bool, error) { return false, nil }},
		{"confirm error", func() (bool, error) { return false, errors.New("eval failed") }},
		{"confirm nil", nil},
	} {
		st := ready()
		if settingsReclaimAllowed(st.probe(tc.confirm)) {
			t.Fatalf("%s: 没得到肯定答复也允许回收", tc.name)
		}
	}

	for _, tc := range []struct {
		name string
		flip func(*settingsReclaimCheckState)
	}{
		{"reopened after eval", func(st *settingsReclaimCheckState) { st.current = false }},
		{"destroyed during eval", func(st *settingsReclaimCheckState) { st.destroyed = true }},
		{"shown during eval", func(st *settingsReclaimCheckState) { st.visible = true }},
		{"busy after eval", func(st *settingsReclaimCheckState) { st.busy = true }},
	} {
		st := ready()
		if settingsReclaimAllowed(st.probe(func() (bool, error) {
			tc.flip(st)
			return true, nil
		})) {
			t.Fatalf("%s: Eval 重入后状态改变仍允许回收", tc.name)
		}
	}

	// 隐藏状态下才询问，并在页面肯定答复后仍为同一状态才可回收。
	st := ready()
	calls := 0
	if !settingsReclaimAllowed(st.probe(func() (bool, error) {
		calls++
		return true, nil
	})) {
		t.Fatal("全部条件满足且页面肯定时应当允许回收")
	}
	if calls != 1 {
		t.Fatalf("页面询问次数 = %d, want 1", calls)
	}
}

func TestSettingsReclaimBlockedByActiveWork(t *testing.T) {
	oldClip := activeClipboardService
	activeClipboardService = nil
	t.Cleanup(func() { activeClipboardService = oldClip })

	if (&webShell{}).settingsReclaimBlocked() {
		t.Fatal("空闲壳不应阻止回收")
	}
	if (&webShell{tray: &trayController{}}).settingsReclaimBlocked() {
		t.Fatal("只有托盘时应可回收")
	}
	shell := &webShell{}
	activeClipboardService = &clipboardService{shell: shell, win: &clipboardWindow{hidden: true}}
	if shell.settingsReclaimBlocked() {
		t.Fatal("同时收起两个窗口时，剪贴板不应阻止设置页回收")
	}
	activeClipboardService = nil

	for _, tc := range []struct {
		name  string
		setup func(*webShell)
	}{
		{"quitting", func(s *webShell) { s.quitting = true }},
		{"closing", func(s *webShell) { s.closing = true }},
		{"selection", func(s *webShell) { s.sel = &webSelectionSession{} }},
		{"nested parents", func(s *webShell) { s.layers.parents = []captureParent{{}} }},
		{"preparing capture", func(s *webShell) { s.layers.preparing = true }},
		{"recovering capture", func(s *webShell) { s.layers.recovering = true }},
		{"hotkey lease", func(s *webShell) { s.lease = &hotkeyLease{} }},
		{"editor", func(s *webShell) { s.editor = &editorDoc{} }},
		{"scroll", func(s *webShell) { s.scroll = &webScrollSession{} }},
		{"scroll preview", func(s *webShell) { s.scrollPreview = &webScrollSession{} }},
		{"gif", func(s *webShell) { s.gif = &webGIFSession{} }},
		{"video", func(s *webShell) { s.video = &videoSession{} }},
		{"video editor", func(s *webShell) { s.videoEditor = &videoEditorSession{} }},
		{"video export", func(s *webShell) { s.videoExport = &videoExportJob{} }},
		{"welcome", func(s *webShell) { s.welcome = new(mygo.Window) }},
		{"tray menu", func(s *webShell) { s.trayMenu = &trayMenuHost{} }},
		{"exit prompt", func(s *webShell) { s.exitPrompt = &exitPrompt{} }},
		{"workspace", func(s *webShell) { s.workspaces = map[string]*workspaceRecord{"g": {}} }},
	} {
		activeClipboardService = nil
		shell := &webShell{}
		tc.setup(shell)
		if !shell.settingsReclaimBlocked() {
			t.Fatalf("%s: 忙状态没有阻止回收", tc.name)
		}
		activeClipboardService = nil
	}
}

type settingsReclaimFakeTimer struct {
	stops int
}

func (t *settingsReclaimFakeTimer) Stop() bool {
	t.stops++
	return t.stops == 1
}

type settingsReclaimScheduled struct {
	delay time.Duration
	fn    func()
	timer *settingsReclaimFakeTimer
}

func stubSettingsReclaimTimers(t *testing.T) *[]*settingsReclaimScheduled {
	t.Helper()
	oldAfter := settingsReclaimAfterFunc
	oldRun := settingsReclaimRunOnMain
	t.Cleanup(func() {
		settingsReclaimAfterFunc = oldAfter
		settingsReclaimRunOnMain = oldRun
	})
	calls := []*settingsReclaimScheduled{}
	settingsReclaimAfterFunc = func(d time.Duration, fn func()) settingsReclaimTimer {
		entry := &settingsReclaimScheduled{delay: d, fn: fn, timer: &settingsReclaimFakeTimer{}}
		calls = append(calls, entry)
		return entry.timer
	}
	settingsReclaimRunOnMain = func(fn func()) { fn() }
	return &calls
}

func prepareSettingsReclaimAttempt(shell *webShell, win *mygo.Window, seq uint64) {
	shell.setSettingsWindow(win)
	shell.winMu.Lock()
	shell.settingsReclaimSeq = seq
	shell.settingsReclaimTimer = nil
	shell.settingsReclaimRetries = 0
	shell.winMu.Unlock()
}

func TestSettingsReclaimTimerAndOldWindowIsolation(t *testing.T) {
	_ = stubDiagFile(t)
	oldAfter := settingsReclaimAfterFunc
	oldRun := settingsReclaimRunOnMain
	t.Cleanup(func() {
		settingsReclaimAfterFunc = oldAfter
		settingsReclaimRunOnMain = oldRun
	})
	type scheduled struct {
		delay time.Duration
		fn    func()
		timer *settingsReclaimFakeTimer
	}
	var calls []*scheduled
	settingsReclaimAfterFunc = func(d time.Duration, fn func()) settingsReclaimTimer {
		entry := &scheduled{delay: d, fn: fn, timer: &settingsReclaimFakeTimer{}}
		calls = append(calls, entry)
		return entry.timer
	}
	settingsReclaimRunOnMain = func(fn func()) { fn() }

	// 旧窗的 OnClosed 不能清掉已经换上的新窗，也不能停掉新窗的定时器。
	shell := &webShell{tray: &trayController{}}
	oldWin := new(mygo.Window)
	newWin := new(mygo.Window)
	shell.setSettingsWindow(oldWin)
	shell.armSettingsReclaim(oldWin)
	if len(calls) != 1 || calls[0].delay != settingsReclaimDelay || settingsReclaimDelay != 12*time.Second {
		t.Fatalf("关窗应安排 12 秒回收，实际 calls=%d delay=%v", len(calls), settingsReclaimDelay)
	}
	shell.cancelSettingsReclaim()
	if calls[0].timer.stops != 1 {
		t.Fatalf("重开应停掉旧定时器，stops=%d", calls[0].timer.stops)
	}
	shell.armSettingsReclaim(oldWin)
	if len(calls) != 2 {
		t.Fatalf("第二次关闭应安排新定时器，calls=%d", len(calls))
	}
	// 旧定时器迟到：代次已变，不能动新定时器。
	calls[0].fn()
	if shell.settingsReclaimTimer != calls[1].timer {
		t.Fatal("旧关闭的迟到回调不应清掉新关闭的定时器")
	}
	// 换成新窗后，旧窗 OnClosed 不应清掉新窗。
	shell.setSettingsWindow(newWin)
	if shell.clearSettingsWindow(oldWin) {
		t.Fatal("旧窗 OnClosed 不应清掉新窗")
	}
	if shell.settingsWindow() != newWin {
		t.Fatal("新窗指针被旧窗关闭回调清掉")
	}
	if calls[1].timer.stops != 0 {
		t.Fatalf("旧窗 OnClosed 不应停掉新窗的回收定时器，stops=%d", calls[1].timer.stops)
	}
	// 同窗同次关闭到期且退出中：走到复核但不销毁，也不碰真实窗口方法。
	shell.setSettingsWindow(oldWin)
	shell.cancelSettingsReclaim()
	shell.armSettingsReclaim(oldWin)
	last := calls[len(calls)-1]
	shell.quitting = true
	last.fn()
	if shell.settingsWindow() != oldWin {
		t.Fatal("退出中到期复核不应销毁窗口")
	}
	if shell.settingsReclaimTimer != nil {
		t.Fatal("到期复核后应清掉定时器槽")
	}

	// 托盘不在时不安排回收。
	before := len(calls)
	noTray := &webShell{}
	noTray.setSettingsWindow(oldWin)
	noTray.armSettingsReclaim(oldWin)
	if len(calls) != before {
		t.Fatal("没有托盘时不应安排回收定时器")
	}
}

func TestSettingsReclaimBlockedReasonsAndFixedEvents(t *testing.T) {
	readDiag := stubDiagFile(t)
	calls := stubSettingsReclaimTimers(t)
	confirmOK := func() (bool, error) { return true, nil }
	for _, tc := range []struct {
		name    string
		state   settingsReclaimCheckState
		confirm func() (bool, error)
		want    string
		retry   bool
	}{
		{"invalid", settingsReclaimCheckState{current: false}, confirmOK, settingsReclaimReasonStale, false},
		{"destroyed", settingsReclaimCheckState{current: true, destroyed: true}, confirmOK, settingsReclaimReasonDestroyed, false},
		{"visible", settingsReclaimCheckState{current: true, visible: true}, confirmOK, settingsReclaimReasonStale, false},
		{"busy", settingsReclaimCheckState{current: true, busy: true}, confirmOK, settingsReclaimReasonBusy, true},
		{"page refused", settingsReclaimCheckState{current: true}, func() (bool, error) { return false, nil }, settingsReclaimReasonPageRefused, false},
		{"page timeout", settingsReclaimCheckState{current: true}, func() (bool, error) { return false, context.DeadlineExceeded }, settingsReclaimReasonPageTimeout, true},
		{"page no response", settingsReclaimCheckState{current: true}, func() (bool, error) {
			return false, errors.New("secret C:\\\\Users\\\\someone\\\\doc.txt 窗口标题 草稿正文")
		}, settingsReclaimReasonNoResponse, true},
		{"confirm missing", settingsReclaimCheckState{current: true}, nil, settingsReclaimReasonNoResponse, true},
	} {
		shell := &webShell{tray: &trayController{}}
		win := new(mygo.Window)
		prepareSettingsReclaimAttempt(shell, win, 7)
		before := len(*calls)
		destroyed := 0
		state := tc.state
		if shell.reclaimSettingsWindowWith(win, 7, state.probe(tc.confirm), func() { destroyed++ }) {
			t.Fatalf("%s: 阻塞时仍回收", tc.name)
		}
		if destroyed != 0 {
			t.Fatalf("%s: 阻塞时销毁了窗口 %d 次", tc.name, destroyed)
		}
		wantCalls := before
		if tc.retry {
			wantCalls++
		}
		if len(*calls) != wantCalls {
			t.Fatalf("%s: 定时器数 = %d, want %d", tc.name, len(*calls), wantCalls)
		}
		if tc.retry {
			if got := (*calls)[len(*calls)-1].delay; got != settingsReclaimDelay {
				t.Fatalf("%s: 复核延迟 = %v", tc.name, got)
			}
			if shell.settingsReclaimRetries != 1 {
				t.Fatalf("%s: retries = %d, want 1", tc.name, shell.settingsReclaimRetries)
			}
		}
		events := readDiag()
		if len(events) == 0 {
			t.Fatalf("%s: 缺少阻塞事件", tc.name)
		}
		last := events[len(events)-1]
		if last["event"] != "settings-reclaim-blocked" || last["reason"] != tc.want {
			t.Fatalf("%s: 事件 = %v", tc.name, last)
		}
		for key, value := range last {
			switch key {
			case "ts", "event", "reason":
			default:
				t.Fatalf("%s: 事件带了意外字段 %q", tc.name, key)
			}
			if text, ok := value.(string); ok && strings.Contains(text, "secret") {
				t.Fatalf("%s: 事件泄露了错误正文", tc.name)
			}
		}
	}
}

func TestSettingsReclaimSuccessEventAndAtomicGuard(t *testing.T) {
	readDiag := stubDiagFile(t)
	calls := stubSettingsReclaimTimers(t)
	shell := &webShell{tray: &trayController{}}
	win := new(mygo.Window)
	prepareSettingsReclaimAttempt(shell, win, 11)
	destroyed := 0
	state := settingsReclaimCheckState{current: true}
	if !shell.reclaimSettingsWindowWith(win, 11, state.probe(func() (bool, error) { return true, nil }), func() { destroyed++ }) {
		t.Fatal("空闲时应回收")
	}
	if destroyed != 1 || len(*calls) != 0 {
		t.Fatalf("销毁次数 = %d, 定时器数 = %d", destroyed, len(*calls))
	}
	if shell.settingsReclaimSeq != 12 || shell.settingsReclaimRetries != 0 {
		t.Fatalf("回收后代次 = %d, retries = %d", shell.settingsReclaimSeq, shell.settingsReclaimRetries)
	}
	events := readDiag()
	if len(events) == 0 || events[len(events)-1]["event"] != "settings-idle-release" {
		t.Fatalf("成功回收事件 = %v", events)
	}

	// Eval 期间重开设置窗：复核后原子守卫拒绝销毁，也不安排重试。
	shell2 := &webShell{tray: &trayController{}}
	prepareSettingsReclaimAttempt(shell2, win, 21)
	destroyed = 0
	state2 := settingsReclaimCheckState{current: true}
	if shell2.reclaimSettingsWindowWith(win, 21, state2.probe(func() (bool, error) {
		shell2.cancelSettingsReclaim()
		return true, nil
	}), func() { destroyed++ }) {
		t.Fatal("Eval 后已重开仍回收")
	}
	if destroyed != 0 {
		t.Fatalf("Eval 后已重开仍销毁 %d 次", destroyed)
	}
	events = readDiag()
	last := events[len(events)-1]
	if last["event"] != "settings-reclaim-blocked" || last["reason"] != settingsReclaimReasonStale {
		t.Fatalf("重开阻塞事件 = %v", last)
	}
}

func TestSettingsReclaimReleaseEventCarriesWindowState(t *testing.T) {
	readDiag := stubDiagFile(t)
	shell := &webShell{tray: &trayController{}}
	win := new(mygo.Window)
	prepareSettingsReclaimAttempt(shell, win, 31)
	state := settingsReclaimCheckState{current: true}
	probe := state.probe(func() (bool, error) { return true, nil })
	probe.release = func() map[string]any {
		return map[string]any{"visible": false, "minimized": true}
	}
	if !shell.reclaimSettingsWindowWith(win, 31, probe, func() {}) {
		t.Fatal("空闲时应回收")
	}
	events := readDiag()
	last := events[len(events)-1]
	if last["event"] != "settings-idle-release" || last["visible"] != false || last["minimized"] != true {
		t.Fatalf("回收事件未带窗口状态：%v", last)
	}
}

func TestSettingsReclaimRetryLimitAndOldTimerIsolation(t *testing.T) {
	_ = stubDiagFile(t)
	calls := stubSettingsReclaimTimers(t)
	shell := &webShell{tray: &trayController{}}
	win := new(mygo.Window)
	shell.setSettingsWindow(win)
	shell.armSettingsReclaim(win)
	if len(*calls) != 1 {
		t.Fatalf("关窗应安排 1 个定时器，实际 %d", len(*calls))
	}
	consume := func() uint64 {
		shell.winMu.Lock()
		defer shell.winMu.Unlock()
		shell.settingsReclaimTimer = nil
		shell.settingsReclaimSeq++
		return shell.settingsReclaimSeq
	}
	hidden := func() bool { return true }
	token := consume()
	if !shell.scheduleSettingsReclaimRetry(win, token, settingsReclaimReasonBusy, hidden) {
		t.Fatal("第一次临时忙应安排复核")
	}
	if len(*calls) != 2 || (*calls)[1].delay != settingsReclaimDelay || shell.settingsReclaimRetries != 1 {
		t.Fatalf("第一次重试异常: calls=%d retries=%d", len(*calls), shell.settingsReclaimRetries)
	}
	token = consume()
	if !shell.scheduleSettingsReclaimRetry(win, token, settingsReclaimReasonPageTimeout, hidden) {
		t.Fatal("第二次超时应安排复核")
	}
	if len(*calls) != 3 || shell.settingsReclaimRetries != 2 {
		t.Fatalf("第二次重试异常: calls=%d retries=%d", len(*calls), shell.settingsReclaimRetries)
	}
	token = consume()
	if shell.scheduleSettingsReclaimRetry(win, token, settingsReclaimReasonBusy, hidden) {
		t.Fatal("同一轮最多只再延迟复核 2 次")
	}
	if len(*calls) != 3 || shell.settingsReclaimTimer != nil {
		t.Fatalf("超过上限仍安排了定时器 calls=%d timer=%v", len(*calls), shell.settingsReclaimTimer)
	}
	if shell.scheduleSettingsReclaimRetry(win, token, settingsReclaimReasonPageRefused, hidden) {
		t.Fatal("页面草稿否决不应安排重试")
	}

	// 重开或新关窗换代后，旧复核回调与旧代次都不能清掉或覆盖新定时器。
	shell.cancelSettingsReclaim()
	shell.armSettingsReclaim(win)
	if len(*calls) != 4 {
		t.Fatalf("新关窗应安排新定时器，实际 calls=%d", len(*calls))
	}
	newTimer := shell.settingsReclaimTimer
	(*calls)[2].fn()
	if shell.settingsReclaimTimer != newTimer {
		t.Fatal("旧重试回调覆盖了新关窗的定时器")
	}
	if shell.scheduleSettingsReclaimRetry(win, token, settingsReclaimReasonPageTimeout, hidden) {
		t.Fatal("旧代次不应再安排重试")
	}
	if shell.settingsReclaimTimer != newTimer || (*calls)[3].timer.stops != 0 || len(*calls) != 4 {
		t.Fatalf("旧代次覆盖了新定时器: timer=%v stops=%d calls=%d", shell.settingsReclaimTimer, (*calls)[3].timer.stops, len(*calls))
	}

	// 不再隐藏时不安排复核。
	shell.cancelSettingsReclaim()
	shell.armSettingsReclaim(win)
	if len(*calls) != 5 {
		t.Fatalf("再次关窗应安排定时器，实际 calls=%d", len(*calls))
	}
	token = consume()
	if shell.scheduleSettingsReclaimRetry(win, token, settingsReclaimReasonBusy, func() bool { return false }) {
		t.Fatal("窗口不再隐藏时不应安排复核")
	}
	if len(*calls) != 5 || shell.settingsReclaimTimer != nil {
		t.Fatalf("不隐藏仍安排了复核 calls=%d timer=%v", len(*calls), shell.settingsReclaimTimer)
	}
}

func TestCriticalMainCallbacksIgnoreMissingSettingsWindow(t *testing.T) {
	oldRun := shellRunOnMain
	t.Cleanup(func() { shellRunOnMain = oldRun })
	var ran []string
	shellRunOnMain = func(fn func()) {
		ran = append(ran, "main")
		fn()
	}

	shell := &webShell{} // s.win == nil：设置窗已回收
	called := false
	shell.postToMain(func() { called = true })
	if called {
		t.Fatal("postToMain 不应在设置窗回收后执行 UI 回调")
	}

	session := &webGIFSession{}
	shell.gif = session
	shell.scheduleGIFUpdate(session, GIFRunUpdate{ElapsedMs: 40})
	shell.scheduleGIFDone(session, 0, nil, errors.New("boom"))
	session.mu.Lock()
	mode := session.mode
	session.mu.Unlock()
	if mode != "error" {
		t.Fatalf("GIF 收尾回调被丢弃，mode=%q", mode)
	}

	scroll := &webScrollSession{}
	shell.scheduleScrollRightClick(scroll)
	if len(ran) != 3 {
		t.Fatalf("GIF/右键长截图回调应经主线程调度执行，次数=%d", len(ran))
	}
}
