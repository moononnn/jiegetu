package main

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

// 与原版相同：只读一次绘制条件，不把选区或画布内容传回主进程。
const selectionHealth = `(() => {
  const image = document.getElementById('desktop');
  const box = document.getElementById('hint')?.getBoundingClientRect();
  return document.readyState === 'complete' && !!image?.complete &&
    image.naturalWidth > 0 && image.naturalHeight > 0 && !!box &&
    box.width > 0 && box.height > 0 && innerWidth > 0 && innerHeight > 0;
})()`

const editorHealth = `(() => {
  const root = document.getElementById('editor-root');
  const canvas = root?.querySelector('canvas');
  return document.readyState === 'complete' && !!root && !root.hidden &&
    !!canvas && canvas.width > 0 && canvas.height > 0 && innerWidth > 0 && innerHeight > 0;
})()`

func drawable(page *mygo.Page, script string) bool {
	if page == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	ok := false
	mygo.RunOnMain(func() {
		value, err := page.EvalContext(ctx, script)
		ok = err == nil && ctx.Err() == nil && value == true
	})
	return ok
}

// MyGo 0.10 的双按钮旧式回退将取消映射到第二项，不能用按钮下标决定丢稿。
// 只接受 Win32 的 IDYES；默认否，Esc、关窗、异常都不放弃。
func askCaptureRestart(show func(windows.HWND, *uint16, *uint16, uint32) (int32, error)) bool {
	const idYes = 6
	message, _ := windows.UTF16PtrFromString("当前截图窗口未能确认恢复。要放弃当前截图并重新截图吗？\n\n选择“是”会丢失未保存的选框、长图或标注。选择“否”或“取消”将保留当前截图。")
	title, _ := windows.UTF16PtrFromString("截图窗口未恢复")
	result, err := show(0, message, title, windows.MB_YESNOCANCEL|windows.MB_DEFBUTTON2|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND)
	return err == nil && result == idYes
}

// 只允许同一张图、同一个展示窗、同一空闲状态下的确认生效。
func recoverWindow(win captureWindow, current, probe, ask func() bool) (restart bool, message string) {
	if !current() {
		return false, ""
	}
	shown := win != nil && recallWindow(win)
	healthy := shown && current() && probe()
	if !current() {
		return false, ""
	}
	if healthy {
		return false, "已尝试唤回当前截图，未清除内容。"
	}
	if win != nil && !win.IsDestroyed() {
		win.Hide()
	}
	if !current() {
		return false, ""
	}
	discard := ask()
	if !current() {
		return false, ""
	}
	if discard {
		return true, ""
	}
	if win != nil {
		recallWindow(win)
	}
	return false, "已保留当前截图数据，没有重新截图。"
}

func (s *webShell) recoverCapture(live *webSelectionSession) bool {
	l := &s.layers
	l.mu.Lock()
	if l.recovering || l.preparing || l.calls != l.waiting || s.sel != live {
		l.mu.Unlock()
		return false
	}
	l.recovering = true
	doc := s.editor
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.recovering = false
		l.mu.Unlock()
	}()
	win, script := live.window(), selectionHealth
	if doc != nil && !doc.inPreview {
		win, script = doc.win, editorHealth
	}
	current := func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		if s.sel != live || s.editor != doc || l.calls != l.waiting || s.closing || s.quitting || s.scroll != nil || s.video != nil || s.videoEditor != nil || s.gif != nil {
			return false
		}
		live.mu.Lock()
		defer live.mu.Unlock()
		if live.closed || live.committing || !live.revealed {
			return false
		}
		if doc != nil && !doc.inPreview {
			return script == editorHealth && doc.win == win
		}
		return script == selectionHealth && live.win == win
	}
	var target captureWindow
	if win != nil {
		target = win
	}
	restart, status := recoverWindow(target, current, func() bool {
		return drawable(win.Page(), script)
	}, func() bool { return askCaptureRestart(windows.MessageBox) })
	if status != "" {
		s.setStatus(status, false)
	}
	if !restart || !current() {
		return false
	}
	s.closeSelectionIf(live, "restart-confirmed")
	return true
}
