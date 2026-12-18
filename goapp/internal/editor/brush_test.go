package editor

import (
	"bytes"
	"image"
	"testing"
)

var brushRed = Color{R: 200, G: 0, B: 0}

func TestBrushPolylineRoundCapsAndJoins(t *testing.T) {
	base := solidBase(30, 16, strokeBase)
	before := append([]byte(nil), base.Pix...)
	out := composeOpOnce(t, base, Brush{
		Points: []Point{{X: 5, Y: 8}, {X: 20, Y: 8}},
		Width:  4,
		Color:  brushRed,
	})
	// 半径 2：像素中心到折线距离 <= 2 即覆盖，x∈[3,22]、y∈[6,10]。
	checkPixels(t, base, out, []pixelWant{
		{5, 8, brushRed, false}, {20, 8, brushRed, false},
		{3, 8, brushRed, false}, {22, 8, brushRed, false},
		{10, 6, brushRed, false}, {10, 10, brushRed, false},
		{2, 8, Color{}, true}, {23, 8, Color{}, true},
		{10, 5, Color{}, true}, {10, 11, Color{}, true},
		{0, 0, Color{}, true}, {29, 15, Color{}, true},
	})
	checkRectUnchanged(t, base, out, image.Rect(2, 5, 24, 12))
	if !bytes.Equal(base.Pix, before) {
		t.Fatal("改了底图")
	}
}

func TestBrushCornerRoundJoin(t *testing.T) {
	base := solidBase(30, 30, strokeBase)
	out := composeOpOnce(t, base, Brush{
		Points: []Point{{X: 5, Y: 5}, {X: 15, Y: 5}, {X: 15, Y: 15}},
		Width:  6,
		Color:  brushRed,
	})
	// 拐角外缘应被圆角连接填满，内侧直角处保持底色。
	checkPixels(t, base, out, []pixelWant{
		{10, 5, brushRed, false}, {15, 10, brushRed, false},
		{17, 3, brushRed, false}, {13, 7, brushRed, false},
		{15, 15, brushRed, false},
		{0, 0, Color{}, true}, {29, 29, Color{}, true},
	})
}

func TestBrushSinglePointIsDisc(t *testing.T) {
	base := solidBase(20, 20, strokeBase)
	out := composeOpOnce(t, base, Brush{Points: []Point{{X: 10, Y: 10}}, Width: 4, Color: brushRed})
	checkPixels(t, base, out, []pixelWant{
		{10, 10, brushRed, false}, {12, 10, brushRed, false}, {10, 12, brushRed, false},
		{8, 10, brushRed, false}, {10, 8, brushRed, false},
		{13, 10, Color{}, true}, {12, 12, Color{}, true}, {0, 0, Color{}, true},
	})
}

func TestBrushReversePointsSamePixels(t *testing.T) {
	base := solidBase(24, 24, strokeBase)
	forward := Brush{Points: []Point{{X: 3, Y: 4}, {X: 18, Y: 20}}, Width: 5, Color: brushRed}
	reverse := Brush{Points: []Point{{X: 18, Y: 20}, {X: 3, Y: 4}}, Width: 5, Color: brushRed}
	checkBytesEqual(t, composeOpOnce(t, base, forward).Pix, composeOpOnce(t, base, reverse).Pix)
}

func TestBrushClippingOutsideViewport(t *testing.T) {
	base := solidBase(12, 12, strokeBase)
	out := composeOpOnce(t, base, Brush{
		Points: []Point{{X: -6, Y: -6}, {X: 6, Y: 6}},
		Width:  6,
		Color:  brushRed,
	})
	checkPixels(t, base, out, []pixelWant{
		{0, 0, brushRed, false}, {6, 6, brushRed, false}, {11, 11, Color{}, true},
	})
}

func TestBrushGuardNoops(t *testing.T) {
	base := solidBase(12, 12, strokeBase)
	cases := []struct {
		name string
		op   Brush
	}{
		{"零宽", Brush{Points: []Point{{X: 2, Y: 2}, {X: 8, Y: 8}}, Width: 0, Color: brushRed}},
		{"负宽", Brush{Points: []Point{{X: 2, Y: 2}, {X: 8, Y: 8}}, Width: -4, Color: brushRed}},
		{"空折线", Brush{Points: nil, Width: 4, Color: brushRed}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := composeOpOnce(t, base, tc.op)
			checkBytesEqual(t, base.Pix, out.Pix)
		})
	}
}

func TestBrushAntiAliasDeterministic(t *testing.T) {
	base := solidBase(30, 30, strokeBase)
	op := Brush{Points: []Point{{X: 5, Y: 5}, {X: 20, Y: 20}}, Width: 3, Color: brushRed, AntiAlias: true}
	first := composeOpOnce(t, base, op)
	second := composeOpOnce(t, base, op)
	checkBytesEqual(t, first.Pix, second.Pix)

	// 斜线内部像素仍是不透明全覆盖。
	checkColor(t, first, 10, 10, brushRed)
	// 斜线穿过像素内部时按子采样覆盖率混合：既不是底色也不是全色。
	edge := first.NRGBAAt(10, 12)
	if edge == strokeBase || edge == strokeRed {
		t.Fatalf("抗锯齿边缘像素 = %+v，应是中间值", edge)
	}
}
