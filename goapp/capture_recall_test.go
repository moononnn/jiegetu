package main

import "testing"

func TestCaptureRecallBusy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prepare func(*webShell)
		want    string
	}{
		{"loading", func(s *webShell) { s.sel.revealed = false }, "截图正在准备中，稍等即可框选。"},
		{"saving", func(s *webShell) { s.sel.committing = true }, "正在保存或复制当前截图，完成后再按 F1。"},
		{"editor", func(s *webShell) { s.editor = &editorDoc{} }, "图片编辑正在打开，稍等一下。"},
		{"gif", func(s *webShell) { s.gif = &webGIFSession{} }, "正在录制或预览 GIF，完成后再按 F1。"},
		{"video", func(s *webShell) { s.video = &videoSession{} }, "正在录制或剪辑视频，完成后再按 F1。"},
		{"editing", func(s *webShell) { s.videoEditor = &videoEditorSession{} }, "正在录制或剪辑视频，完成后再按 F1。"},
		{"scroll", func(s *webShell) { s.scroll = &webScrollSession{} }, "正在生成长截图，进行中不能重开；等它完成或按 Esc 收起。"},
		{"confirm", func(s *webShell) { s.exitPrompt = &exitPrompt{} }, "正在等待退出确认，请先在弹窗里选择保留或放弃。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live := &webSelectionSession{revealed: true}
			s := &webShell{sel: live}
			tc.prepare(s)
			s.captureWithControlHidden(false)
			s.startCaptureFlow()
			if got, _ := s.currentStatus(); got != tc.want || s.sel != live {
				t.Fatalf("status=%q, same session=%v", got, s.sel == live)
			}
		})
	}
}

func TestRecallWindow(t *testing.T) {
	win := &fakeClipWindow{hidden: true}
	if !recallWindow(win) || !win.focused || !win.IsVisible() {
		t.Fatal("hidden window not restored")
	}
	gone := &fakeClipWindow{destroyed: true}
	if recallWindow(gone) || gone.shown || gone.focused {
		t.Fatal("destroyed window touched")
	}
}
