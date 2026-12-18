package main

import (
	"image"
	"testing"
)

// 浮条尺寸跟着原版走：420×44 DIP，选在选区下方，中间留 8 DIP。
func TestPlaceGIFBarPrefersBelow(t *testing.T) {
	work := image.Rect(0, 0, 1920, 1040)
	roi := image.Rect(400, 300, 1200, 700)
	got, err := placeGIFBar(work, roi, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := image.Rect(400, 708, 820, 752)
	if got != want {
		t.Fatalf("浮条 = %v，想要 %v", got, want)
	}
}

// 选区贴着工作区底边时，浮条退到选区上方，而不是压进任务栏。
func TestPlaceGIFBarFallsAboveWhenBottomIsFull(t *testing.T) {
	work := image.Rect(0, 0, 1920, 1040)
	roi := image.Rect(400, 900, 1200, 1030)
	got, err := placeGIFBar(work, roi, 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.Overlaps(roi) {
		t.Fatalf("浮条压在选区里：%v", got)
	}
	if got.Max.Y > roi.Min.Y {
		t.Fatalf("浮条应该在选区上方：%v", got)
	}
	if !got.In(work) {
		t.Fatalf("浮条跑出工作区：%v", got)
	}
}

// 高 DPI 下尺寸按物理像素放大，位置仍是物理像素。
func TestPlaceGIFBarScalesWithDPI(t *testing.T) {
	work := image.Rect(0, 0, 3840, 2080)
	roi := image.Rect(800, 600, 2400, 1400)
	got, err := placeGIFBar(work, roi, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got.Dx() != 840 || got.Dy() != 88 {
		t.Fatalf("浮条尺寸 = %dx%d，想要 840x88", got.Dx(), got.Dy())
	}
	if got.Min.Y != roi.Max.Y+16 {
		t.Fatalf("浮条上沿 = %d，想要 %d", got.Min.Y, roi.Max.Y+16)
	}
}

// 选区几乎占满工作区时直接拒绝，不把浮条甩到看不见的地方。
func TestPlaceGIFBarRefusesWhenNowhereFits(t *testing.T) {
	work := image.Rect(0, 0, 1920, 1040)
	roi := image.Rect(0, 0, 1920, 1040)
	if _, err := placeGIFBar(work, roi, 1); err == nil {
		t.Fatal("放不下时应该报错")
	}
}
