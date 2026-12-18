package main

import (
	"image"
	"testing"
)

func TestPickWindowRegion(t *testing.T) {
	// Negative-origin capture; fixture rows are physical, expected rectangles local.
	frame := image.Rect(-70, -40, 30, 60)
	front := windowRegion{bounds: image.Rect(-50, -30, 20, 30), client: image.Rect(-48, -27, 18, 27), elements: []image.Rectangle{
		image.Rect(-40, -18, 10, 10), image.Rect(-34, -12, -21, 4),
	}}
	back := windowRegion{bounds: frame, elements: []image.Rectangle{image.Rect(-33, -10, -30, -3)}}
	for _, tc := range []struct {
		name     string
		point    image.Point
		rows     []windowRegion
		viewport float64
		want     image.Rectangle
	}{
		{"最前窗口里的最小控件", image.Pt(39, 31), []windowRegion{front, back}, 100, image.Rect(36, 28, 49, 44)},
		{"自己的窗口遮挡后窗", image.Pt(39, 31), []windowRegion{{bounds: front.bounds, blocked: true}, back}, 100, image.Rectangle{}},
		{"窗框命中不穿透", image.Pt(20, 10), []windowRegion{front, back}, 100, image.Rect(20, 10, 90, 70)},
		{"没有控件则客户区", image.Pt(76, 56), []windowRegion{front, back}, 100, image.Rect(22, 13, 88, 67)},
		{"更高缩放下客户区不足两逻辑像素", image.Pt(76, 56), []windowRegion{front, back}, 25, image.Rect(20, 10, 90, 70)},
		{"跨出画面只返回交集", image.Pt(1, 1), []windowRegion{{bounds: image.Rect(-99, -90, -12, 30)}}, 100, image.Rect(0, 0, 58, 70)},
		{"右端点不算命中", image.Pt(90, 25), []windowRegion{front}, 100, image.Rectangle{}},
		{"帧外拒绝", image.Pt(100, 0), []windowRegion{back}, 100, image.Rectangle{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := pickWindowRegion(frame, tc.point, tc.rows, tc.viewport, tc.viewport)
			if got != tc.want || ok != !tc.want.Empty() {
				t.Fatalf("got %v %t; want %v", got, ok, tc.want)
			}
		})
	}
}
