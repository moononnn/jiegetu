package editor

import (
	"bytes"
	"image"
	"testing"
)

func TestArrowShaftAndHead(t *testing.T) {
	base := solidBase(40, 20, strokeBase)
	before := append([]byte(nil), base.Pix...)
	out := composeOpOnce(t, base, Arrow{A: Point{X: 5, Y: 5}, B: Point{X: 25, Y: 5}, Width: 4, Color: brushRed})
	// 杆身 y∈[3,7]；箭头三角在 x=14..25 之间张到 y=5±5.5。
	checkPixels(t, base, out, []pixelWant{
		{10, 5, brushRed, false}, {10, 4, brushRed, false}, {10, 6, brushRed, false},
		{20, 5, brushRed, false}, {20, 7, brushRed, false}, {14, 5, brushRed, false},
		{10, 2, Color{}, true}, {20, 8, Color{}, true}, {25, 7, Color{}, true},
		{0, 0, Color{}, true}, {39, 19, Color{}, true},
	})
	checkRectUnchanged(t, base, out, image.Rect(4, -1, 27, 12))
	if !bytes.Equal(base.Pix, before) {
		t.Fatal("改了底图")
	}
}

func TestArrowReverseDragFlipsTip(t *testing.T) {
	base := solidBase(40, 20, strokeBase)
	out := composeOpOnce(t, base, Arrow{A: Point{X: 25, Y: 5}, B: Point{X: 5, Y: 5}, Width: 4, Color: brushRed})
	checkPixels(t, base, out, []pixelWant{
		{5, 5, brushRed, false}, {20, 5, brushRed, false}, {10, 5, brushRed, false},
		{5, 2, Color{}, true}, {20, 9, Color{}, true},
	})
}

func TestArrowDegenerateIsDisc(t *testing.T) {
	base := solidBase(20, 20, strokeBase)
	out := composeOpOnce(t, base, Arrow{A: Point{X: 10, Y: 10}, B: Point{X: 10, Y: 10}, Width: 4, Color: brushRed})
	checkPixels(t, base, out, []pixelWant{
		{10, 10, brushRed, false}, {12, 10, brushRed, false}, {10, 12, brushRed, false},
		{8, 10, brushRed, false}, {10, 8, brushRed, false},
		{13, 10, Color{}, true}, {12, 12, Color{}, true}, {0, 0, Color{}, true},
	})
}

func TestArrowClippingOutsideViewport(t *testing.T) {
	base := solidBase(16, 16, strokeBase)
	out := composeOpOnce(t, base, Arrow{A: Point{X: -8, Y: 8}, B: Point{X: 14, Y: 8}, Width: 4, Color: brushRed})
	checkPixels(t, base, out, []pixelWant{
		{0, 8, brushRed, false}, {13, 8, brushRed, false}, {0, 0, Color{}, true},
	})
}

func TestArrowGuardNoops(t *testing.T) {
	base := solidBase(16, 16, strokeBase)
	cases := []struct {
		name string
		op   Arrow
	}{
		{"零宽", Arrow{A: Point{X: 2, Y: 2}, B: Point{X: 12, Y: 12}, Width: 0, Color: brushRed}},
		{"负宽", Arrow{A: Point{X: 2, Y: 2}, B: Point{X: 12, Y: 12}, Width: -3, Color: brushRed}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := composeOpOnce(t, base, tc.op)
			checkBytesEqual(t, base.Pix, out.Pix)
		})
	}
}
