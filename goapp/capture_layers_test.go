package main

import (
	"context"
	"image"
	"os"
	"testing"

	"github.com/egoist/mygo"
)

func pushTestCapture(t *testing.T, s *webShell, parent captureWindow) *webSelectionSession {
	t.Helper()
	s.layers.preparing = true
	if err := s.suspendCapture(parent); err != nil {
		t.Fatal(err)
	}
	if !parent.IsVisible() || s.sel != nil || s.editor != nil || s.scrollPreview != nil {
		t.Fatal("must capture the visible parent before hiding it")
	}
	s.sel = &webSelectionSession{frame: synthFrame(400, 300), revealed: true}
	s.layers.preparing = false
	if !s.hideCaptureParents(s.sel) || parent.IsVisible() {
		t.Fatal("parent must be hidden after child reveal")
	}
	return s.sel
}

func TestNestedCaptureThreeLayers(t *testing.T) {
	s, root, copied := newTestShell(t, false)
	rootWindow, middleWindow := &fakeClipWindow{shown: true}, &fakeClipWindow{shown: true}
	doc := &editorDoc{token: "draft", done: make(chan struct{})}
	preview := &webScrollSession{long: image.NewNRGBA(image.Rect(0, 0, 10, 50))}
	s.editor, s.scrollPreview = doc, preview
	middle := pushTestCapture(t, s, rootWindow)
	child := pushTestCapture(t, s, middleWindow)
	if count, err := s.retainedCapturePixels(); err != nil || count != 240500 {
		t.Fatalf("retained=%d err=%v", count, err)
	}
	s.layers.preparing = true
	if err := s.suspendCapture(&fakeClipWindow{}); err == nil || s.sel != child {
		t.Fatal("fourth level changed active session")
	}
	s.layers.preparing = false
	svc := &selectionService{shell: s}
	old := saveDialogFunc
	t.Cleanup(func() { saveDialogFunc = old })
	saveDialogFunc = func(mygo.SaveDialogOptions) (string, error) { return "", nil }
	r := frameRect{Width: 80, Height: 50}
	result, err := svc.Commit(r, "save", "", false, 400, 300)
	if err != nil || !result.Canceled || s.sel != child || middleWindow.IsVisible() || len(*copied) != 0 {
		t.Fatalf("save cancellation changed layer: %+v %v", result, err)
	}
	result, err = svc.Commit(r, "copy", "", false, 400, 300)
	if err != nil || !result.OK || len(*copied) == 0 || s.sel != middle || !middleWindow.IsVisible() || rootWindow.IsVisible() {
		t.Fatalf("copy did not resume middle: %+v %v", result, err)
	}
	svc.Cancel("escape")
	if s.sel != root || !rootWindow.IsVisible() || !rootWindow.focused || s.editor != doc || s.scrollPreview != preview || len(s.layers.parents) != 0 {
		t.Fatal("root preview or edit document lost")
	}
	select {
	case <-doc.done:
		t.Fatal("parent document closed")
	default:
	}
}

func TestNestedCaptureLostParentAndQuit(t *testing.T) {
	for _, quit := range []bool{false, true} {
		s, root, _ := newTestShell(t, false)
		first, second := &fakeClipWindow{shown: true}, &fakeClipWindow{shown: true}
		middle := pushTestCapture(t, s, first)
		pushTestCapture(t, s, second)
		second.Destroy()
		s.quitting = quit
		s.closeSelection("cancel")
		if !middle.closed || len(s.layers.parents) != 0 {
			t.Fatal("destroyed parent was not released")
		}
		if quit && (s.sel != nil || !root.closed || first.IsVisible()) {
			t.Fatal("quit revived parent")
		}
		if !quit && (s.sel != root || !first.IsVisible()) {
			t.Fatal("missing surviving grandparent")
		}
	}
}

func TestNestedCaptureBudgetBeforeSnapshot(t *testing.T) {
	calls := 0
	enum := func(context.Context) ([]image.Rectangle, error) {
		return []image.Rectangle{image.Rect(-10, 0, 10, 10)}, nil
	}
	snap := func(_ context.Context, _ string, r image.Rectangle) (*image.NRGBA, error) {
		calls++
		return image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy())), nil
	}
	if _, err := captureDesktopBudgeted(context.Background(), "", captureMaxPixels-199, enum, snap); err == nil || calls != 0 {
		t.Fatal("over budget snapshot started")
	}
	if _, err := captureDesktopBudgeted(context.Background(), "", captureMaxPixels-200, enum, snap); err != nil || calls != 1 {
		t.Fatalf("exact limit: calls=%d err=%v", calls, err)
	}
}

func TestNestedCaptureGIFPreview(t *testing.T) {
	s, _, _ := newTestShell(t, false)
	g := &webGIFSession{mode: "recording", width: 40, height: 20, data: []byte("draft")}
	if g.stablePreview() {
		t.Fatal("recording treated as stable preview")
	}
	g.mode = "preview"
	if !g.stablePreview() {
		t.Fatal("finished preview blocked")
	}
	s.gif = g
	pushTestCapture(t, s, &fakeClipWindow{shown: true})
	pixels, err := s.retainedCapturePixels()
	if err != nil || pixels != 120800 || s.gif != nil {
		t.Fatalf("GIF isolation: pixels=%d err=%v", pixels, err)
	}
	g.width = 0
	if _, err := s.retainedCapturePixels(); err == nil {
		t.Fatal("unknown preview size accepted")
	}
	g.width = 40
	s.closeSelection("cancel")
	if s.gif != g || string(g.data) != "draft" {
		t.Fatal("preview lost")
	}
	bridge := &gifBridge{service: &gifService{shell: s}}
	if _, err := bridge.Action(context.Background(), "cancel"); err == nil || s.gif != g {
		t.Fatal("foreign GIF action accepted")
	}
}

func TestNestedCaptureExitPrompt(t *testing.T) {
	s, _, _ := newTestShell(t, false)
	prompt := &exitPrompt{id: "parent", ready: make(chan struct{}), choice: make(chan string, 1)}
	s.exitPrompt = prompt
	s.layers.preparing = true
	if err := s.suspendCapture(&fakeClipWindow{}); err == nil {
		t.Fatal("unpainted confirmation suspended")
	}
	for i := 0; i < 2; i++ {
		if ok, err := s.replyExit(prompt.id, "ready"); !ok || err != nil {
			t.Fatal(err)
		}
	}
	s.layers.calls, s.layers.waiting = 1, 1
	pushTestCapture(t, s, &fakeClipWindow{shown: true})
	if ok, _ := s.replyExit(prompt.id, "discard"); ok || len(prompt.choice) != 0 {
		t.Fatal("suspended confirmation accepted a reply")
	}
	s.closeSelection("cancel")
	if s.exitPrompt != prompt || len(prompt.choice) != 0 {
		t.Fatal("parent prompt no longer waiting")
	}
	if ok, err := s.replyExit(prompt.id, "keep"); !ok || err != nil || s.waitExitChoice(prompt) != "keep" {
		t.Fatal("resumed prompt rejected a valid choice")
	}
}

func TestNestedCaptureStaleDialogCannotWriteOrCloseParent(t *testing.T) {
	s, parent, copied := newTestShell(t, false)
	child := pushTestCapture(t, s, &fakeClipWindow{shown: true})
	old := saveDialogFunc
	t.Cleanup(func() { saveDialogFunc = old })
	path := t.TempDir() + "/late.png"
	saveDialogFunc = func(mygo.SaveDialogOptions) (string, error) {
		s.closeSelectionIf(child, "close")
		return path, nil
	}
	result, err := (&selectionService{shell: s}).Commit(frameRect{Width: 80, Height: 50}, "save", "", false, 400, 300)
	s.closeSelectionIf(child, "close")
	if err != nil || !result.Canceled || s.sel != parent || parent.closed || len(*copied) != 0 {
		t.Fatalf("late save affected parent: %+v %v", result, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("stale dialog wrote a file: %v", err)
	}
}

func TestNestedCaptureRollbackBeforeChild(t *testing.T) {
	s, root, _ := newTestShell(t, false)
	win := &fakeClipWindow{shown: true}
	s.layers.preparing = true
	if err := s.suspendCapture(win); err != nil {
		t.Fatal(err)
	}
	s.resumeCaptureParent()
	if s.sel != root || root.closed || !win.focused || win.hidden {
		t.Fatal("failed capture lost the original window")
	}
}
