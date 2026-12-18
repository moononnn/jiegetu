package main

import (
	"image"
	"testing"
)

func TestBrowserVideoRegionRejectsUnverifiedMonitor(t *testing.T) {
	left, right := image.Rect(-1920, -100, 0, 980), image.Rect(0, 0, 1920, 1080)
	local := image.Rect(10, 50, 120, 250)
	frame := &desktopFrame{Bounds: left, Screens: []image.Rectangle{left}}
	roi, owner, err := browserVideoRegion(frame, local, frame.Screens)
	if err != nil || roi != local.Add(left.Min) || owner != left {
		t.Fatalf("single physical display: %v, %v, %v", roi, owner, err)
	}
	if _, _, err := browserVideoRegion(frame, local, []image.Rectangle{right}); err == nil {
		t.Fatal("old snapshot should not record after a display change")
	}
	frame.Bounds, frame.Screens = left.Union(right), []image.Rectangle{left, right}
	if _, _, err := browserVideoRegion(frame, local, frame.Screens); err == nil {
		t.Fatal("automatic browser selection cannot identify two same-size displays")
	}
}
