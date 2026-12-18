package editor

import (
	"bytes"
	"image"
	"testing"
)

// glyphImage 用给定的行主序像素建字形位图。
func glyphImage(w, h int, px []uint8) *image.NRGBA {
	g := image.NewNRGBA(image.Rect(0, 0, w, h))
	copy(g.Pix, px)
	return g
}

func TestTextCompositesGlyphAtOrigin(t *testing.T) {
	base := solidBase(20, 10, strokeBase)
	before := append([]byte(nil), base.Pix...)
	glyph := glyphImage(3, 2, []uint8{
		200, 100, 50, 128, 0, 0, 0, 0, 10, 20, 30, 255,
		5, 5, 5, 64, 1, 2, 3, 0, 255, 255, 255, 255,
	})
	out := composeOpOnce(t, base, Text{At: Point{X: 2, Y: 2}, Glyph: glyph})
	// 半透明字形按 Over 混合；全透明像素保持底色。
	checkNRGBA(t, out, 2, 2, colorNRGBA(105, 60, 40, 255))
	checkNRGBA(t, out, 3, 2, colorNRGBA(10, 20, 30, 255))
	checkNRGBA(t, out, 4, 2, colorNRGBA(10, 20, 30, 255))
	checkNRGBA(t, out, 2, 3, colorNRGBA(9, 16, 24, 255))
	checkNRGBA(t, out, 3, 3, colorNRGBA(10, 20, 30, 255))
	checkNRGBA(t, out, 4, 3, colorNRGBA(255, 255, 255, 255))
	checkNRGBA(t, out, 0, 0, colorNRGBA(10, 20, 30, 255))
	checkNRGBA(t, out, 19, 9, colorNRGBA(10, 20, 30, 255))
	if !bytes.Equal(base.Pix, before) {
		t.Fatal("改了底图")
	}
}

func TestTextClipsAtViewportEdge(t *testing.T) {
	base := solidBase(20, 10, strokeBase)
	glyph := glyphImage(2, 2, []uint8{
		10, 20, 30, 255, 40, 50, 60, 255,
		70, 80, 90, 255, 100, 110, 120, 255,
	})
	out := composeOpOnce(t, base, Text{At: Point{X: 18, Y: 8}, Glyph: glyph})
	checkNRGBA(t, out, 18, 8, colorNRGBA(10, 20, 30, 255))
	checkNRGBA(t, out, 19, 8, colorNRGBA(40, 50, 60, 255))
	checkNRGBA(t, out, 18, 9, colorNRGBA(70, 80, 90, 255))
	checkNRGBA(t, out, 19, 9, colorNRGBA(100, 110, 120, 255))
	checkNRGBA(t, out, 17, 8, colorNRGBA(10, 20, 30, 255))
	checkNRGBA(t, out, 0, 0, colorNRGBA(10, 20, 30, 255))
}

func TestTextNegativeOriginClipsLeftAndTop(t *testing.T) {
	base := solidBase(20, 10, strokeBase)
	glyph := glyphImage(2, 2, []uint8{
		10, 20, 30, 255, 40, 50, 60, 255,
		70, 80, 90, 255, 100, 110, 120, 255,
	})
	out := composeOpOnce(t, base, Text{At: Point{X: -1, Y: 3}, Glyph: glyph})
	// 只有字形右列落在画面内：x=0 取字形第 1 列。
	checkNRGBA(t, out, 0, 3, colorNRGBA(40, 50, 60, 255))
	checkNRGBA(t, out, 0, 4, colorNRGBA(100, 110, 120, 255))
	checkNRGBA(t, out, 1, 3, colorNRGBA(10, 20, 30, 255))
	checkNRGBA(t, out, 0, 2, colorNRGBA(10, 20, 30, 255))
}

func TestTextFullyOutsideIsNoop(t *testing.T) {
	base := solidBase(20, 10, strokeBase)
	glyph := glyphImage(2, 2, []uint8{
		10, 20, 30, 255, 40, 50, 60, 255,
		70, 80, 90, 255, 100, 110, 120, 255,
	})
	out := composeOpOnce(t, base, Text{At: Point{X: -5, Y: -5}, Glyph: glyph})
	checkBytesEqual(t, base.Pix, out.Pix)
}

func TestTextGuardNoops(t *testing.T) {
	base := solidBase(20, 10, strokeBase)
	short := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	short.Pix = short.Pix[:3] // 半截缓冲
	cases := []struct {
		name string
		op   Text
	}{
		{"空字形", Text{At: Point{X: 2, Y: 2}, Glyph: nil}},
		{"半截缓冲", Text{At: Point{X: 2, Y: 2}, Glyph: short}},
		{"零尺寸字形", Text{At: Point{X: 2, Y: 2}, Glyph: image.NewNRGBA(image.Rect(0, 0, 0, 0))}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := composeOpOnce(t, base, tc.op)
			checkBytesEqual(t, base.Pix, out.Pix)
		})
	}
}
