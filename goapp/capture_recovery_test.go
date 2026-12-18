package main

import (
	"errors"
	"testing"

	"golang.org/x/sys/windows"
)

func TestCaptureRestartOnlyExplicitYes(t *testing.T) {
	for _, tc := range []struct {
		id   int32
		err  error
		want bool
	}{{6, nil, true}, {6, errors.New("dialog"), false}, {7, nil, false}, {2, nil, false}, {0, nil, false}, {1, nil, false}} {
		got := askCaptureRestart(func(parent windows.HWND, message, title *uint16, style uint32) (int32, error) {
			if parent != 0 || style&0xf != windows.MB_YESNOCANCEL || style&0x300 != windows.MB_DEFBUTTON2 {
				t.Fatalf("unsafe default: owner=%v flags=%x", parent, style)
			}
			return tc.id, tc.err
		})
		if got != tc.want {
			t.Fatalf("answer %d err %v -> restart=%v", tc.id, tc.err, got)
		}
	}
}

func TestCaptureRecoveryRechecksSession(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		healthy, discard        bool
		staleProbe, staleDialog bool
	}{
		{name: "healthy", healthy: true}, {name: "keep"}, {name: "discard", discard: true},
		{name: "session changed during probe", staleProbe: true},
		{name: "session changed during dialog", discard: true, staleDialog: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			win := &fakeClipWindow{hidden: true}
			active, asked := true, false
			restart, message := recoverWindow(win, func() bool { return active }, func() bool {
				active = !tc.staleProbe
				return tc.healthy
			}, func() bool {
				asked = true
				if win.IsVisible() {
					t.Fatal("dialog obscured by old window")
				}
				active = !tc.staleDialog
				return tc.discard
			})
			if asked != (!tc.healthy && !tc.staleProbe) || restart != (active && tc.discard) {
				t.Fatalf("asked=%v restart=%v", asked, restart)
			}
			if !active && message != "" || active && !restart && (!win.IsVisible() || message == "") {
				t.Fatalf("visible=%v message=%q", win.IsVisible(), message)
			}
		})
	}
}

func TestCaptureRecoveryGoneDoesNotDropDraft(t *testing.T) {
	called := 0
	restart, _ := recoverWindow(nil, func() bool { return true }, func() bool { t.Fatal("cannot probe missing window"); return false }, func() bool { called++; return false })
	if restart || called != 1 {
		t.Fatal("missing window must ask and preserve by default")
	}
}

func TestCaptureRecoverySkipsLostParent(t *testing.T) {
	s, root, _ := newTestShell(t, false)
	middle := pushTestCapture(t, s, &fakeClipWindow{shown: true})
	pushTestCapture(t, s, &fakeClipWindow{shown: true})
	middle.renderLost = true
	if s.captureParentsAlive() {
		t.Fatal("accepted lost parent")
	}
	s.closeSelection("cancel")
	if !middle.closed || s.sel != root {
		t.Fatal("did not return to nearest surviving ancestor")
	}
}
