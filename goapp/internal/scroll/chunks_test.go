package scroll

import (
	"image"
	"image/color"
	"math"
	"testing"
)

func rowFixture(y int) color.NRGBA {
	return color.NRGBA{byte(y * 13), byte(y * 29), byte(y * 61), byte(240 - y)}
}

func scrollFixture(top int) *image.NRGBA {
	bounds := image.Rect(2, 1, 6, 7)
	img := image.NewNRGBA(image.Rect(0, 0, 9, 7))
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			img.SetNRGBA(x, y, rowFixture(top+y-bounds.Min.Y))
		}
	}
	return img.SubImage(bounds).(*image.NRGBA)
}

func TestExposedRowsAndComposeBidirectionally(t *testing.T) {
	seed := scrollFixture(4)
	top, err := exposedRows(scrollFixture(2), -2)
	if err != nil {
		t.Fatal(err)
	}
	bottom, err := exposedRows(scrollFixture(7), 3)
	if err != nil {
		t.Fatal(err)
	}
	out, err := composeRows([]*image.NRGBA{top, seed, bottom}, 4)
	if err != nil {
		t.Fatal(err)
	}
	if out.Bounds() != image.Rect(0, 0, 4, 11) {
		t.Fatalf("bounds=%v", out.Bounds())
	}
	for y := 0; y < 11; y++ {
		for x := 0; x < 4; x++ {
			if got, want := out.NRGBAAt(x, y), rowFixture(2+y); got != want {
				t.Fatalf("(%d,%d): %v != %v", x, y, got, want)
			}
		}
	}
}

func TestScrollChunksRejectInvalidInputBeforeOutput(t *testing.T) {
	for _, shift := range []int{0, 6, -6, math.MinInt} {
		if got, err := exposedRows(scrollFixture(2), shift); err == nil || got != nil {
			t.Errorf("shift=%d got=%v err=%v", shift, got, err)
		}
	}
	for _, dims := range []image.Point{{1, 30_001}, {8_001, 4_000}, {4, 6}} {
		bad := &image.NRGBA{Rect: image.Rectangle{Max: dims}, Stride: math.MaxInt, Pix: make([]byte, 16)}
		if got, err := composeRows([]*image.NRGBA{bad}, dims.X); err == nil || got != nil {
			t.Errorf("dims=%v got=%v err=%v", dims, got, err)
		}
	}
	if _, err := composeRows([]*image.NRGBA{scrollFixture(2)}, 5); err == nil {
		t.Fatal("width mismatch accepted")
	}
}
