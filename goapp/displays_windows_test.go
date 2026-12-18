package main

import (
	"image"
	"testing"
)

func TestWindowDisplayBoundsRejectsInvalidWindow(t *testing.T) {
	bounds, err := windowDisplayBounds(0)
	if err == nil || bounds != (image.Rectangle{}) {
		t.Fatalf("无效窗口不能退回主屏：bounds=%v err=%v", bounds, err)
	}
}
