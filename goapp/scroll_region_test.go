package main

import (
	"image"
	"strings"
	"testing"
)

func TestOriginOfDesktopFrameOwnsGeometry(t *testing.T) {
	if empty := originOfDesktopFrame(nil); !empty.bounds.Empty() || len(empty.screens) != 0 {
		t.Fatalf("合成图不能开启真实采集：%+v", empty)
	}
	bounds := image.Rect(-1200, 0, 0, 1000)
	frame := &desktopFrame{Bounds: bounds, Screens: []image.Rectangle{bounds}}
	origin := originOfDesktopFrame(frame)
	frame.Screens[0] = image.Rectangle{}
	if origin.bounds != bounds || origin.screens[0] != bounds {
		t.Fatalf("快照几何被来源修改：%+v", origin)
	}
}

func TestResolveScrollRegion(t *testing.T) {
	left, main := image.Rect(-1200, -100, 0, 900), image.Rect(0, 0, 1920, 1080)
	union := left.Union(main)
	original, current := []image.Rectangle{left, main}, []image.Rectangle{main, left}
	roi, owner, err := resolveScrollRegion(union, original, current, image.Rect(10, 20, 310, 420))
	if err != nil || roi != image.Rect(-1190, -80, -890, 320) || owner != left {
		t.Fatalf("union ROI=%v owner=%v err=%v", roi, owner, err)
	}
	roi, owner, err = resolveScrollRegion(main, original, current, image.Rect(10, 20, 310, 420))
	if err != nil || roi != image.Rect(10, 20, 310, 420) || owner != main {
		t.Fatalf("single display ROI=%v owner=%v err=%v", roi, owner, err)
	}
}

func TestResolveScrollRegionRejectsUnsafeSelections(t *testing.T) {
	left, main := image.Rect(-1200, -100, 0, 900), image.Rect(0, 0, 1920, 1080)
	union := left.Union(main)
	original := []image.Rectangle{left, main}
	cases := []struct {
		name             string
		screens, current []image.Rectangle
		selection        image.Rectangle
		want             string
	}{
		{"disconnected", original, []image.Rectangle{left}, image.Rect(10, 20, 310, 420), "配置已变化"},
		{"synthetic", nil, nil, image.Rect(10, 20, 310, 420), "配置已变化"},
		{"cross screen", original, original, image.Rect(1100, 200, 1300, 420), "同一块"},
		{"gap above main", original, original, image.Rect(1300, 0, 1600, 100), "同一块"},
		{"out of image", original, original, image.Rect(-1, 20, 310, 420), "有效"},
		{"too small", original, original, image.Rect(10, 20, 57, 420), "48 × 96"},
		{"overlap", []image.Rectangle{left, union}, []image.Rectangle{left, union}, image.Rect(10, 20, 310, 420), "无法确定"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			roi, owner, err := resolveScrollRegion(union, c.screens, c.current, c.selection)
			if err == nil || !strings.Contains(err.Error(), c.want) || !roi.Empty() || !owner.Empty() {
				t.Fatalf("ROI=%v owner=%v err=%v, want %s", roi, owner, err, c.want)
			}
		})
	}
}
