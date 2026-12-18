package editor

import (
	"bytes"
	"image"
	"image/color"
	"testing"
)

// markerBlend 是 Alpha=87 的红马克笔在 strokeBase(10,20,30,255) 上的 Over 结果。
var markerBlend = Color{R: 75, G: 13, B: 20}

func TestMarkerTranslucentSingleBlend(t *testing.T) {
	base := solidBase(24, 16, strokeBase)
	before := append([]byte(nil), base.Pix...)
	out := composeOpOnce(t, base, Marker{
		Points: []Point{{X: 4, Y: 8}, {X: 16, Y: 8}},
		Width:  4,
		Color:  Color{R: 200, G: 0, B: 0},
		Alpha:  87,
	})
	checkPixels(t, base, out, []pixelWant{
		{4, 8, markerBlend, false}, {16, 8, markerBlend, false}, {10, 8, markerBlend, false},
		{10, 6, markerBlend, false}, {10, 10, markerBlend, false},
		{10, 5, Color{}, true}, {1, 8, Color{}, true}, {0, 0, Color{}, true}, {23, 15, Color{}, true},
	})
	checkNRGBA(t, out, 10, 8, color.NRGBA{R: 75, G: 13, B: 20, A: 255})
	checkRectUnchanged(t, base, out, image.Rect(1, 5, 20, 12))
	if !bytes.Equal(base.Pix, before) {
		t.Fatal("改了底图")
	}
}

func TestMarkerRepeatCoverDoesNotDarken(t *testing.T) {
	base := solidBase(24, 16, strokeBase)
	single := Marker{
		Points: []Point{{X: 4, Y: 8}, {X: 16, Y: 8}},
		Width:  4, Color: Color{R: 200, G: 0, B: 0}, Alpha: 87,
	}
	retrace := Marker{
		Points: []Point{{X: 4, Y: 8}, {X: 16, Y: 8}, {X: 4, Y: 8}, {X: 16, Y: 8}},
		Width:  4, Color: Color{R: 200, G: 0, B: 0}, Alpha: 87,
	}
	cross := Marker{
		Points: []Point{{X: 4, Y: 4}, {X: 16, Y: 12}, {X: 4, Y: 12}, {X: 16, Y: 4}},
		Width:  6, Color: Color{R: 200, G: 0, B: 0}, Alpha: 87,
	}
	// 同一像素被反复覆盖只加一次透明度：与只走一次的结果逐字节一致。
	checkBytesEqual(t, composeOpOnce(t, base, single).Pix, composeOpOnce(t, base, retrace).Pix)
	// 自交叉处同样不叠深：交叉点颜色等于单点覆盖色。
	out := composeOpOnce(t, base, cross)
	checkColor(t, out, 10, 8, markerBlend)
}

func TestMarkerClippingOutsideViewport(t *testing.T) {
	base := solidBase(12, 12, strokeBase)
	out := composeOpOnce(t, base, Marker{
		Points: []Point{{X: -6, Y: -6}, {X: 6, Y: 6}},
		Width:  6, Color: Color{R: 200, G: 0, B: 0}, Alpha: 87,
	})
	checkPixels(t, base, out, []pixelWant{
		{0, 0, markerBlend, false}, {6, 6, markerBlend, false}, {11, 11, Color{}, true},
	})
}

func TestMarkerGuardNoops(t *testing.T) {
	base := solidBase(12, 12, strokeBase)
	cases := []struct {
		name string
		op   Marker
	}{
		{"零透明", Marker{Points: []Point{{X: 2, Y: 2}, {X: 8, Y: 8}}, Width: 4, Color: Color{R: 200}, Alpha: 0}},
		{"零宽", Marker{Points: []Point{{X: 2, Y: 2}, {X: 8, Y: 8}}, Width: 0, Color: Color{R: 200}, Alpha: 87}},
		{"空折线", Marker{Points: nil, Width: 4, Color: Color{R: 200}, Alpha: 87}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := composeOpOnce(t, base, tc.op)
			checkBytesEqual(t, base.Pix, out.Pix)
		})
	}
}

func TestMarkerAntiAliasDeterministic(t *testing.T) {
	base := solidBase(24, 16, strokeBase)
	op := Marker{
		Points: []Point{{X: 4, Y: 8}, {X: 16, Y: 8}},
		Width:  4, Color: Color{R: 200, G: 0, B: 0}, Alpha: 87, AntiAlias: true,
	}
	first := composeOpOnce(t, base, op)
	second := composeOpOnce(t, base, op)
	checkBytesEqual(t, first.Pix, second.Pix)
	checkColor(t, first, 10, 8, markerBlend)
}
