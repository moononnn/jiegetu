package editor

import (
	"bytes"
	"image"
	"testing"
)

func TestMosaicBlockAverages(t *testing.T) {
	base := gridBase(8, 8)
	before := append([]byte(nil), base.Pix...)
	out := composeOpOnce(t, base, Mosaic{A: Point{X: 1, Y: 1}, B: Point{X: 5, Y: 5}, Grain: 2})
	// 2x2 块平均值：R/G 取 (x*10,y*10) 均值，B 取 (x+y) 均值。
	for _, tc := range []struct {
		x, y int
		want Color
	}{
		{1, 1, Color{R: 15, G: 15, B: 3}}, {2, 2, Color{R: 15, G: 15, B: 3}},
		{3, 1, Color{R: 35, G: 15, B: 5}}, {4, 2, Color{R: 35, G: 15, B: 5}},
		{1, 3, Color{R: 15, G: 35, B: 5}}, {2, 4, Color{R: 15, G: 35, B: 5}},
		{3, 3, Color{R: 35, G: 35, B: 7}}, {4, 4, Color{R: 35, G: 35, B: 7}},
	} {
		checkColor(t, out, tc.x, tc.y, tc.want)
	}
	// 区域外一律不动。
	checkRectUnchanged(t, base, out, image.Rect(1, 1, 5, 5))
	if !bytes.Equal(base.Pix, before) {
		t.Fatal("改了底图")
	}
}

func TestMosaicBoundaryBlockClippedToRegion(t *testing.T) {
	base := gridBase(8, 8)
	out := composeOpOnce(t, base, Mosaic{A: Point{X: 1, Y: 1}, B: Point{X: 4, Y: 5}, Grain: 2})
	// 右列只有一列、下行只有两行：平均只算区域内的像素，边界不外溢。
	checkPixels(t, base, out, []pixelWant{
		{1, 1, Color{R: 15, G: 15, B: 3}, false},
		{3, 1, Color{R: 30, G: 15, B: 5}, false}, // (3,1),(3,2)
		{1, 3, Color{R: 15, G: 35, B: 5}, false},
		{3, 3, Color{R: 30, G: 35, B: 7}, false}, // (3,3),(3,4)
		{4, 4, Color{}, true}, {0, 0, Color{}, true}, {7, 7, Color{}, true},
	})
}

func TestMosaicGrainLargerThanRegion(t *testing.T) {
	base := gridBase(8, 8)
	out := composeOpOnce(t, base, Mosaic{A: Point{X: 2, Y: 2}, B: Point{X: 4, Y: 4}, Grain: 8})
	for _, p := range [][2]int{{2, 2}, {3, 2}, {2, 3}, {3, 3}} {
		checkColor(t, out, p[0], p[1], Color{R: 25, G: 25, B: 5})
	}
	checkRectUnchanged(t, base, out, image.Rect(2, 2, 4, 4))
}

func TestMosaicRegionClippedToViewport(t *testing.T) {
	base := gridBase(8, 8)
	out := composeOpOnce(t, base, Mosaic{A: Point{X: -2, Y: -2}, B: Point{X: 2, Y: 2}, Grain: 2})
	// 块从区域原点 (-2,-2) 铺，只有 (0,0)-(2,2) 落在画面内。
	checkPixels(t, base, out, []pixelWant{
		{0, 0, Color{R: 5, G: 5, B: 1}, false}, {1, 1, Color{R: 5, G: 5, B: 1}, false},
		{2, 2, Color{}, true}, {0, 2, Color{}, true},
	})
}

func TestMosaicReverseDragSameBlocks(t *testing.T) {
	base := gridBase(8, 8)
	a := Mosaic{A: Point{X: 1, Y: 1}, B: Point{X: 5, Y: 5}, Grain: 2}
	b := Mosaic{A: Point{X: 5, Y: 5}, B: Point{X: 1, Y: 1}, Grain: 2}
	checkBytesEqual(t, composeOpOnce(t, base, a).Pix, composeOpOnce(t, base, b).Pix)
}

func TestMosaicUsesCurrentImage(t *testing.T) {
	base := gridBase(8, 8)
	h := NewHistory()
	h.Commit(FillRect{A: Point{X: 1, Y: 1}, B: Point{X: 3, Y: 3}, Color: Color{R: 100, G: 100, B: 100}})
	h.Commit(Mosaic{A: Point{X: 1, Y: 1}, B: Point{X: 3, Y: 3}, Grain: 2})
	out, err := Compose(base, h)
	if err != nil {
		t.Fatal(err)
	}
	checkColor(t, out, 1, 1, Color{R: 100, G: 100, B: 100})
	checkColor(t, out, 2, 2, Color{R: 100, G: 100, B: 100})
	checkBase(t, base, out, 4, 4)
}

func TestMosaicGuardNoops(t *testing.T) {
	base := gridBase(8, 8)
	cases := []struct {
		name string
		op   Mosaic
	}{
		{"零颗粒", Mosaic{A: Point{X: 1, Y: 1}, B: Point{X: 4, Y: 4}, Grain: 0}},
		{"负颗粒", Mosaic{A: Point{X: 1, Y: 1}, B: Point{X: 4, Y: 4}, Grain: -2}},
		{"空矩形", Mosaic{A: Point{X: 2, Y: 2}, B: Point{X: 2, Y: 2}, Grain: 2}},
		{"全在画面外", Mosaic{A: Point{X: -9, Y: -9}, B: Point{X: -3, Y: -3}, Grain: 2}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := composeOpOnce(t, base, tc.op)
			checkBytesEqual(t, base.Pix, out.Pix)
		})
	}
}
