package main

import (
	"image"
	"io"
	"testing"
)

func TestScrollWithoutBarRequiresFinishAndCancelShortcuts(t *testing.T) {
	if canRunWithoutScrollBar(nil) || canRunWithoutScrollBar(&scrollKeyController{finish: scrollFinishAccelerator}) ||
		canRunWithoutScrollBar(&scrollKeyController{cancel: scrollCancelAccelerator}) {
		t.Fatal("starting without a bar must require both escape routes")
	}
	if !canRunWithoutScrollBar(&scrollKeyController{finish: scrollFinishAccelerator, cancel: scrollCancelAccelerator}) {
		t.Fatal("both registered shortcuts should allow capture without a bar")
	}
}

func TestFullScreenScrollKeys(t *testing.T) {
	both := &scrollKeyController{finish: scrollFinishAccelerator, cancel: scrollCancelAccelerator}
	if !scrollKeysSufficient(false, false, nil) {
		t.Fatal("ordinary bar should remain usable without shortcuts")
	}
	for _, protected := range []bool{false, true} {
		if scrollKeysSufficient(!protected, protected, nil) || !scrollKeysSufficient(!protected, protected, both) {
			t.Fatalf("full-screen shortcut requirement lost, protected=%v", protected)
		}
	}
}

func TestScrollTopologyIncludesDPIAndWorkArea(t *testing.T) {
	screen := image.Rect(-1920, 0, 0, 1080)
	work := image.Rect(-1920, 0, 0, 1040)
	currentWork, currentScale := work, 1.25
	oldDisplays, oldWork := webScrollDisplays, webScrollWork
	t.Cleanup(func() { webScrollDisplays, webScrollWork = oldDisplays, oldWork })
	webScrollDisplays = func() ([]image.Rectangle, error) { return []image.Rectangle{screen}, nil }
	webScrollWork = func(image.Rectangle) (image.Rectangle, float64, error) { return currentWork, currentScale, nil }
	s := &webScrollSession{screens: []image.Rectangle{screen}, owner: screen, work: work, scale: 1.25}
	if s.topologyChanged() {
		t.Fatal("unchanged topology should not abort capture")
	}
	currentScale = 1.5
	if !s.topologyChanged() {
		t.Fatal("change of DPI should abort even when physical bounds stay the same")
	}
	currentScale, currentWork = 1.25, screen
	if !s.topologyChanged() {
		t.Fatal("change of usable work area should abort")
	}
}

func TestScrollFinishReleasesItsWheelHelper(t *testing.T) {
	read, write := io.Pipe()
	defer read.Close()
	s := &webScrollSession{wheelInput: write}
	stopScrollWheel(s)
	stopScrollWheel(s)
	if _, err := read.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("owned wheel helper should receive EOF: %v", err)
	}
}

func TestCheckedScrollTargetRejectsMissingWindow(t *testing.T) {
	if checkedScrollTarget(clipPasteTarget{}) != 0 || checkedScrollTarget(clipPasteTarget{hwnd: 1, pid: 1}) != 0 {
		t.Fatal("must not pass an invalid foreground HWND to the wheel helper")
	}
}
