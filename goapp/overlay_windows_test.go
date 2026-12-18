package main

import (
	"image"
	"math"
	"testing"
)

func TestOuterForOverlayClient(t *testing.T) {
	target := image.Rect(-1920, -200, 3840, 2160)
	for _, tc := range []struct {
		name                string
		outer, client, want image.Rectangle
	}{
		{"无边框", image.Rect(0, 0, 800, 600), image.Rect(0, 0, 800, 600), target},
		{"非对称边框与负坐标", image.Rect(91, 70, 909, 710), image.Rect(100, 100, 900, 700), image.Rect(-1929, -230, 3849, 2170)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := outerForOverlayClient(tc.outer, tc.client, target)
			if err != nil || got != tc.want {
				t.Fatalf("got=%v want=%v err=%v", got, tc.want, err)
			}
		})
	}
}

func TestOverlayWindowBoundsRejectInvalid(t *testing.T) {
	outer := image.Rect(0, 0, 12, 12)
	client := image.Rect(1, 1, 11, 11)
	if _, err := outerForOverlayClient(outer, client.Add(image.Pt(2, 0)), client); err == nil {
		t.Fatal("客户区超出外边界")
	}
	if _, err := outerForOverlayClient(outer, client, image.Rect(math.MinInt32, 0, math.MinInt32+10, 10)); err == nil {
		t.Fatal("外边界溢出")
	}
	if err := checkOverlayWindow(0, client); err == nil {
		t.Fatal("零窗口句柄应拒绝")
	}
	if err := fitOverlayWindow(0, client); err == nil {
		t.Fatal("不能定位非本进程的窗口")
	}
}
