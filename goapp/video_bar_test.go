package main

import (
	"image"
	"math"
	"testing"
)

func TestPlaceVideoBarAlignsBelowSelectionLeftEdge(t *testing.T) {
	work := image.Rect(0, 0, 1920, 1040)
	owner := image.Rect(220, 190, 1050, 910)
	bar, ok := placeVideoBar(work, owner, 520, 52, 8)
	if !ok {
		t.Fatal("应能放在选区下方")
	}
	want := image.Rect(220, 918, 740, 970)
	if bar != want {
		t.Fatalf("bar = %v，应为 %v（左缘对齐选区）", bar, want)
	}
}

func TestPlaceVideoBarTriesAboveWhenBelowNoRoom(t *testing.T) {
	work := image.Rect(0, 0, 1920, 1040)
	owner := image.Rect(220, 700, 1050, 1040)
	bar, ok := placeVideoBar(work, owner, 520, 52, 8)
	if !ok {
		t.Fatal("下方放不下时应放到选区上方")
	}
	want := image.Rect(220, 640, 740, 692)
	if bar != want {
		t.Fatalf("bar = %v，应为 %v", bar, want)
	}
}

func TestPlaceVideoBarRejectsWhenSelectionFillsWorkArea(t *testing.T) {
	work := image.Rect(0, 0, 800, 600)
	owner := image.Rect(0, 0, 800, 600)
	if _, ok := placeVideoBar(work, owner, 520, 52, 8); ok {
		t.Fatal("选区占满工作区时不该硬塞")
	}
}

// 下方被 clamp 挤到只剩 1px 缝、上方很宽裕：优先选满足完整 gap 的上方，
// 不能因为先试了下方就落到贴边位置去触发白白保护。
func TestPlaceVideoBarPrefersGapCandidateOverTightClamp(t *testing.T) {
	work := image.Rect(0, 0, 1280, 653)
	owner := image.Rect(100, 100, 900, 600)
	bar, ok := placeVideoBar(work, owner, 520, 52, 8)
	if !ok {
		t.Fatal("上方有空间时应能放下")
	}
	want := image.Rect(100, 40, 620, 92)
	if bar != want {
		t.Fatalf("bar = %v，应为上方留足间隙的 %v", bar, want)
	}
	if gap := owner.Min.Y - bar.Max.Y; gap < 8 {
		t.Fatalf("与选区间隙 = %d，应满足 8", gap)
	}
}

// 只有贴边（1px 缝）的无重叠位置时，才退回无重叠候选，不硬说放不下。
func TestPlaceVideoBarFallsBackToTightNonOverlap(t *testing.T) {
	work := image.Rect(0, 0, 1280, 653)
	owner := image.Rect(100, 0, 900, 600)
	bar, ok := placeVideoBar(work, owner, 520, 52, 8)
	if !ok {
		t.Fatal("还有不重叠的窄缝时应退回该候选")
	}
	want := image.Rect(100, 601, 620, 653)
	if bar != want {
		t.Fatalf("bar = %v，应为贴近下方的 %v", bar, want)
	}
}

// 250% 缩放、工作区只有 1043×643 时，520×52 DIP 的浮条物理宽 1300 放不进，
// 仍按原逻辑退回左上原点（不改浮条尺寸、不缩水）。
func TestVideoBarPlacementInKeepsOriginalFallbackAt250PercentTinyWorkArea(t *testing.T) {
	work := image.Rect(0, 0, 1043, 643)
	owner := image.Rect(100, 100, 900, 500)
	x, y, scale := videoBarPlacementIn(work, owner, videoBarWidth, videoBarHeight, 2.5)
	if scale != 2.5 || x != 0 || y != 0 {
		t.Fatalf("placement = (%d,%d) scale=%v，想要 (0,0) scale=2.5", x, y, scale)
	}
	barW := int(math.Round(float64(videoBarWidth) * 2.5))
	barH := int(math.Round(float64(videoBarHeight) * 2.5))
	if barW != 1300 || barH != 130 {
		t.Fatalf("浮条物理尺寸 = %dx%d，应保持原尺寸换算 1300x130", barW, barH)
	}
	outer := image.Rect(0, 0, barW, barH)
	if videoBarSafelyOutsideROI(outer, owner) {
		t.Fatal("250% 小工作区放不下的浮条压到选区，不算安全分离")
	}
}

// 100% 的正常摆放坐标仍按原样回到 DIP。
func TestVideoBarPlacementInAlignsBelowAt100Percent(t *testing.T) {
	work := image.Rect(0, 0, 1920, 1040)
	owner := image.Rect(220, 190, 1050, 910)
	x, y, scale := videoBarPlacementIn(work, owner, videoBarWidth, videoBarHeight, 1)
	if scale != 1 || x != 220 || y != 918 {
		t.Fatalf("placement = (%d,%d) scale=%v，想要 (220,918) scale=1", x, y, scale)
	}
}
