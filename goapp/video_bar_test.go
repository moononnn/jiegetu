package main

import (
	"image"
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
