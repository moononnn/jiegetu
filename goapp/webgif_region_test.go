package main

import (
	"image"
	"testing"
)

func TestGIFRegionUsesPhysicalMonitorCoordinates(t *testing.T) {
	left := image.Rect(-1920, -120, 0, 960)
	right := image.Rect(0, 0, 2560, 1440)
	frame := &desktopFrame{Bounds: left.Union(right), Screens: []image.Rectangle{right, left}}
	for _, tc := range []struct {
		name       string
		local      image.Rectangle
		current    []image.Rectangle
		roi, owner image.Rectangle
	}{
		{"negative screen offset", image.Rect(80, 70, 760, 430), []image.Rectangle{left, right}, image.Rect(-1840, -50, -1160, 310), left},
		{"place floating bar on the right screen", image.Rect(2000, 150, 2800, 750), frame.Screens, image.Rect(80, 30, 880, 630), right},
		{"reject a cross screen recording", image.Rect(1800, 150, 2100, 750), frame.Screens, image.Rectangle{}, image.Rectangle{}},
		{"reject a stale snapshot", image.Rect(80, 70, 760, 430), []image.Rectangle{left}, image.Rectangle{}, image.Rectangle{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			roi, owner, err := resolveGIFRegion(frame, tc.local, tc.current)
			if roi != tc.roi || owner != tc.owner || ((err != nil) != tc.roi.Empty()) {
				t.Fatalf("resolveGIFRegion = %v, %v, %v; want %v, %v", roi, owner, err, tc.roi, tc.owner)
			}
		})
	}
}
