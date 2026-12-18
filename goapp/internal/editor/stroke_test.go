package editor

import (
	"bytes"
	"image"
	"image/color"
	"testing"
)

var (
	strokeBase  = color.NRGBA{R: 10, G: 20, B: 30, A: 255}
	strokeRed   = color.NRGBA{R: 200, G: 0, B: 0, A: 255}
	strokeBlue  = color.NRGBA{R: 0, G: 0, B: 200, A: 255}
	strokeBlack = color.NRGBA{R: 0, G: 0, B: 0, A: 255}
)

func solidBase(w, h int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = c.R
		img.Pix[i+1] = c.G
		img.Pix[i+2] = c.B
		img.Pix[i+3] = c.A
	}
	return img
}

func composeOne(t *testing.T, base *image.NRGBA, op Op) *image.NRGBA {
	t.Helper()
	h := NewHistory()
	h.Commit(op)
	out, err := Compose(base, h)
	if err != nil {
		t.Fatalf("合成失败：%v", err)
	}
	return out
}

func TestComposeLineRoundCapsAndWidth(t *testing.T) {
	base := solidBase(40, 20, strokeBase)
	before := append([]byte(nil), base.Pix...)
	out := composeOne(t, base, Line{A: Point{X: 10, Y: 10}, B: Point{X: 30, Y: 10}, Width: 4, Color: Color{200, 0, 0}})

	for _, p := range [][2]int{{10, 10}, {20, 10}, {30, 10}, {9, 10}, {20, 8}, {20, 9}} {
		if got := out.NRGBAAt(p[0], p[1]); got != strokeRed {
			t.Fatalf("线内 (%d,%d) = %+v", p[0], p[1], got)
		}
	}
	for _, p := range [][2]int{{20, 7}, {20, 12}, {7, 10}, {0, 0}, {39, 19}} {
		if got := out.NRGBAAt(p[0], p[1]); got != strokeBase {
			t.Fatalf("线外 (%d,%d) = %+v", p[0], p[1], got)
		}
	}
	if !bytes.Equal(base.Pix, before) {
		t.Fatal("改了底图")
	}
}

func TestComposeDiagonalLine(t *testing.T) {
	base := solidBase(30, 30, strokeBase)
	out := composeOne(t, base, Line{A: Point{X: 5, Y: 5}, B: Point{X: 20, Y: 20}, Width: 2, Color: Color{200, 0, 0}})
	for _, p := range [][2]int{{5, 5}, {12, 12}, {19, 19}} {
		if got := out.NRGBAAt(p[0], p[1]); got != strokeRed {
			t.Fatalf("端点/中段 (%d,%d) = %+v", p[0], p[1], got)
		}
	}
	if got := out.NRGBAAt(12, 6); got != strokeBase {
		t.Fatalf("线外 = %+v", got)
	}
}

func TestComposeStrokeRectHollow(t *testing.T) {
	base := solidBase(40, 30, strokeBase)
	out := composeOne(t, base, StrokeRect{A: Point{X: 10, Y: 10}, B: Point{X: 30, Y: 20}, Width: 4, Color: Color{0, 0, 200}})

	for _, p := range [][2]int{{20, 10}, {20, 19}, {10, 15}, {29, 15}, {11, 11}, {9, 9}} {
		if got := out.NRGBAAt(p[0], p[1]); got != strokeBlue {
			t.Fatalf("边上 (%d,%d) = %+v", p[0], p[1], got)
		}
	}
	for _, p := range [][2]int{{20, 15}, {13, 13}, {20, 7}, {7, 15}, {39, 29}} {
		if got := out.NRGBAAt(p[0], p[1]); got != strokeBase {
			t.Fatalf("非边上 (%d,%d) = %+v", p[0], p[1], got)
		}
	}
}

func TestComposeStrokeRectReverseDrag(t *testing.T) {
	base := solidBase(40, 30, strokeBase)
	out := composeOne(t, base, StrokeRect{A: Point{X: 30, Y: 20}, B: Point{X: 10, Y: 10}, Width: 4, Color: Color{0, 0, 200}})
	if got := out.NRGBAAt(20, 10); got != strokeBlue {
		t.Fatalf("反向矩形边 = %+v", got)
	}
	if got := out.NRGBAAt(20, 15); got != strokeBase {
		t.Fatalf("反向矩形内 = %+v", got)
	}
}

func TestComposeStrokeClipping(t *testing.T) {
	base := solidBase(20, 20, strokeBase)
	before := append([]byte(nil), base.Pix...)
	out := composeOne(t, base, Line{A: Point{X: -5, Y: 10}, B: Point{X: 25, Y: 10}, Width: 4, Color: Color{200, 0, 0}})
	if got := out.NRGBAAt(0, 10); got != strokeRed {
		t.Fatalf("左缘 = %+v", got)
	}
	if got := out.NRGBAAt(19, 10); got != strokeRed {
		t.Fatalf("右缘 = %+v", got)
	}
	if !bytes.Equal(base.Pix, before) {
		t.Fatal("改了底图")
	}

	// 空心矩形越界部分被裁掉，画面内边框仍在。
	out = composeOne(t, base, StrokeRect{A: Point{X: -5, Y: 5}, B: Point{X: 25, Y: 15}, Width: 4, Color: Color{0, 0, 200}})
	if got := out.NRGBAAt(10, 5); got != strokeBlue {
		t.Fatalf("越界矩形边 = %+v", got)
	}
	if got := out.NRGBAAt(10, 10); got != strokeBase {
		t.Fatalf("越界矩形内 = %+v", got)
	}

	// 完全在画面外的描边不画。
	out = composeOne(t, base, Line{A: Point{X: -10, Y: -10}, B: Point{X: -5, Y: -5}, Width: 4, Color: Color{200, 0, 0}})
	if !bytes.Equal(out.Pix, base.Pix) {
		t.Fatal("画面外描边画了像素")
	}
}

func TestComposeStrokeOrderSolidCoverWins(t *testing.T) {
	base := solidBase(40, 30, strokeBase)
	redOp := Line{A: Point{X: 5, Y: 15}, B: Point{X: 35, Y: 15}, Width: 6, Color: Color{200, 0, 0}}
	cover := FillRect{A: Point{X: 15, Y: 10}, B: Point{X: 25, Y: 20}, Color: Color{}}

	t.Run("黑遮盖在后", func(t *testing.T) {
		h := NewHistory()
		h.Commit(redOp)
		h.Commit(cover)
		out, err := Compose(base, h)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range [][2]int{{20, 15}, {16, 12}, {24, 18}} {
			if got := out.NRGBAAt(p[0], p[1]); got != strokeBlack {
				t.Fatalf("遮盖内 (%d,%d) = %+v", p[0], p[1], got)
			}
		}
		for _, p := range [][2]int{{10, 15}, {14, 15}, {26, 15}} {
			if got := out.NRGBAAt(p[0], p[1]); got != strokeRed {
				t.Fatalf("遮盖外线段 (%d,%d) = %+v", p[0], p[1], got)
			}
		}
	})
	t.Run("黑遮盖在前", func(t *testing.T) {
		h := NewHistory()
		h.Commit(cover)
		h.Commit(redOp)
		out, err := Compose(base, h)
		if err != nil {
			t.Fatal(err)
		}
		if got := out.NRGBAAt(20, 15); got != strokeRed {
			t.Fatalf("后画线段 = %+v", got)
		}
	})
}

func TestHistoryUndoRollbackStroke(t *testing.T) {
	base := solidBase(40, 30, strokeBase)
	h := NewHistory()
	h.Commit(Line{A: Point{X: 5, Y: 5}, B: Point{X: 20, Y: 5}, Width: 4, Color: Color{200, 0, 0}})
	h.Commit(StrokeRect{A: Point{X: 10, Y: 10}, B: Point{X: 30, Y: 20}, Width: 4, Color: Color{0, 0, 200}})

	out, err := Compose(base, h)
	if err != nil {
		t.Fatal(err)
	}
	if got := out.NRGBAAt(20, 5); got != strokeRed {
		t.Fatalf("线 = %+v", got)
	}
	if got := out.NRGBAAt(20, 10); got != strokeBlue {
		t.Fatalf("矩形 = %+v", got)
	}

	if !h.Undo() {
		t.Fatal("撤销失败")
	}
	out, _ = Compose(base, h)
	if got := out.NRGBAAt(20, 10); got != strokeBase {
		t.Fatalf("撤销矩形未回滚：%+v", got)
	}
	if got := out.NRGBAAt(20, 5); got != strokeRed {
		t.Fatalf("撤销矩形动了线：%+v", got)
	}

	if !h.Undo() {
		t.Fatal("撤销失败")
	}
	out, _ = Compose(base, h)
	if !bytes.Equal(out.Pix, base.Pix) {
		t.Fatal("全部撤销未回底图")
	}

	if !h.Redo() || !h.Redo() {
		t.Fatal("重做失败")
	}
	out, _ = Compose(base, h)
	if got := out.NRGBAAt(20, 5); got != strokeRed {
		t.Fatalf("重做线 = %+v", got)
	}
	if got := out.NRGBAAt(20, 10); got != strokeBlue {
		t.Fatalf("重做矩形 = %+v", got)
	}
}

func TestComposeStrokeWidthGuard(t *testing.T) {
	base := solidBase(20, 20, strokeBase)
	for _, op := range []Op{
		Line{A: Point{X: 2, Y: 10}, B: Point{X: 18, Y: 10}, Width: 0, Color: Color{200, 0, 0}},
		Line{A: Point{X: 2, Y: 10}, B: Point{X: 18, Y: 10}, Width: -3, Color: Color{200, 0, 0}},
		StrokeRect{A: Point{X: 2, Y: 2}, B: Point{X: 18, Y: 18}, Width: 0, Color: Color{0, 0, 200}},
	} {
		out := composeOne(t, base, op)
		if !bytes.Equal(out.Pix, base.Pix) {
			t.Fatalf("笔宽 %+v 仍画了像素", op)
		}
	}
}

func TestHistoryCommitSnapshotStroke(t *testing.T) {
	base := solidBase(20, 20, strokeBase)
	h := NewHistory()
	line := Line{A: Point{X: 1, Y: 1}, B: Point{X: 5, Y: 5}, Width: 2, Color: Color{200, 0, 0}}
	h.Commit(&line)
	line.B = Point{X: 9, Y: 9} // 提交后改动指针，不应影响历史
	rect := StrokeRect{A: Point{X: 10, Y: 2}, B: Point{X: 18, Y: 8}, Width: 2, Color: Color{0, 0, 200}}
	h.Commit(&rect)
	rect.B = Point{X: 19, Y: 9}

	out, err := Compose(base, h)
	if err != nil {
		t.Fatal(err)
	}
	if got := out.NRGBAAt(4, 4); got != strokeRed {
		t.Fatalf("指针快照线 = %+v", got)
	}
	if got := out.NRGBAAt(9, 9); got != strokeBase {
		t.Fatalf("提交后改动泄漏 = %+v", got)
	}
	if got := out.NRGBAAt(14, 2); got != strokeBlue {
		t.Fatalf("指针快照矩形 = %+v", got)
	}
	if got := out.NRGBAAt(19, 9); got != strokeBase {
		t.Fatalf("矩形提交后改动泄漏 = %+v", got)
	}
}

// paintStrokeReference 是优化前的参考遍历：整段 bbox × 4×4 子采样逐像素判定。
// 只用于对拍，确认 paintStroke 的按行/内孔裁剪没有改变输出。
func paintStrokeReference(out *image.NRGBA, view image.Rectangle, shape strokeShape, c Color) {
	bbox := shape.bounds().Intersect(view)
	if bbox.Empty() {
		return
	}
	step := 1.0 / strokeSamples
	total := float64(strokeSamples * strokeSamples)
	for y := bbox.Min.Y; y < bbox.Max.Y; y++ {
		for x := bbox.Min.X; x < bbox.Max.X; x++ {
			var hit int
			for sy := 0; sy < strokeSamples; sy++ {
				py := float64(y) + (float64(sy)+0.5)*step
				for sx := 0; sx < strokeSamples; sx++ {
					if shape.inside(float64(x)+(float64(sx)+0.5)*step, py) {
						hit++
					}
				}
			}
			if hit > 0 {
				blendStroke(out, view, x, y, c, float64(hit)/total)
			}
		}
	}
}

// composeReference 用参考遍历走同一套合成顺序，输出应与 Compose 逐字节一致。
func composeReference(base *image.NRGBA, h *History) *image.NRGBA {
	view := h.View(base.Bounds()).Intersect(base.Bounds())
	out := image.NewNRGBA(image.Rect(0, 0, view.Dx(), view.Dy()))
	copyRows(out, base, view)
	for _, op := range h.ops[:h.cursor] {
		switch op := op.(type) {
		case FillRect:
			fillRect(out, op, view)
		case Line:
			if s, ok := lineShape(op); ok {
				paintStrokeReference(out, view, s, op.Color)
			}
		case StrokeRect:
			if s, ok := strokeRectShape(op); ok {
				paintStrokeReference(out, view, s, op.Color)
			}
		}
	}
	return out
}

func TestStrokeOptimizedMatchesReference(t *testing.T) {
	cases := []struct {
		name string
		w, h int
		op   Op
	}{
		{"斜长细线", 100, 80, Line{A: Point{X: 1, Y: 1}, B: Point{X: 99, Y: 73}, Width: 2, Color: Color{200, 0, 0}}},
		{"水平细线", 100, 80, Line{A: Point{X: 5, Y: 40}, B: Point{X: 95, Y: 40}, Width: 3, Color: Color{200, 0, 0}}},
		{"垂直线", 100, 80, Line{A: Point{X: 50, Y: 5}, B: Point{X: 50, Y: 75}, Width: 5, Color: Color{0, 0, 200}}},
		{"越界斜线", 100, 80, Line{A: Point{X: -10, Y: 20}, B: Point{X: 110, Y: 60}, Width: 4, Color: Color{200, 0, 0}}},
		{"单位笔宽", 100, 80, Line{A: Point{X: 10, Y: 10}, B: Point{X: 90, Y: 70}, Width: 1, Color: Color{200, 0, 0}}},
		{"粗斜线", 100, 80, Line{A: Point{X: 20, Y: 20}, B: Point{X: 80, Y: 60}, Width: 15, Color: Color{0, 0, 200}}},
		{"点线", 100, 80, Line{A: Point{X: 50, Y: 40}, B: Point{X: 50, Y: 40}, Width: 6, Color: Color{200, 0, 0}}},
		{"空心矩形", 100, 80, StrokeRect{A: Point{X: 20, Y: 20}, B: Point{X: 80, Y: 60}, Width: 4, Color: Color{0, 0, 200}}},
		{"满幅细边框", 100, 80, StrokeRect{A: Point{X: 0, Y: 0}, B: Point{X: 99, Y: 79}, Width: 2, Color: Color{0, 0, 200}}},
		{"单位边框", 100, 80, StrokeRect{A: Point{X: 10, Y: 10}, B: Point{X: 90, Y: 70}, Width: 1, Color: Color{0, 0, 200}}},
		{"粗边框", 100, 80, StrokeRect{A: Point{X: 30, Y: 20}, B: Point{X: 70, Y: 60}, Width: 25, Color: Color{200, 0, 0}}},
		{"退化竖矩形", 100, 80, StrokeRect{A: Point{X: 50, Y: 20}, B: Point{X: 50, Y: 60}, Width: 4, Color: Color{0, 0, 200}}},
		{"退化横矩形", 100, 80, StrokeRect{A: Point{X: 20, Y: 40}, B: Point{X: 80, Y: 40}, Width: 4, Color: Color{0, 0, 200}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := solidBase(tc.w, tc.h, strokeBase)
			h := NewHistory()
			h.Commit(tc.op)
			want, err := Compose(base, h)
			if err != nil {
				t.Fatal(err)
			}
			got := composeReference(base, h)
			if !bytes.Equal(want.Pix, got.Pix) {
				t.Fatal("优化遍历与参考遍历输出不一致")
			}
		})
	}
}

func TestStrokeOptimizedMatchesReferenceWithCropAndOverlap(t *testing.T) {
	base := solidBase(120, 90, strokeBase)
	h := NewHistory()
	h.Commit(Line{A: Point{X: 5, Y: 45}, B: Point{X: 115, Y: 45}, Width: 6, Color: Color{200, 0, 0}})
	h.Commit(FillRect{A: Point{X: 40, Y: 20}, B: Point{X: 80, Y: 70}, Color: Color{}})
	h.Commit(StrokeRect{A: Point{X: 30, Y: 10}, B: Point{X: 110, Y: 80}, Width: 3, Color: Color{0, 0, 200}})
	h.Commit(Crop{Rect: image.Rect(20, 10, 100, 80)})
	want, err := Compose(base, h)
	if err != nil {
		t.Fatal(err)
	}
	got := composeReference(base, h)
	if !bytes.Equal(want.Pix, got.Pix) {
		t.Fatal("裁切+重叠下优化遍历与参考遍历不一致")
	}
}

func BenchmarkComposeDiagonalThinLine4K(b *testing.B) {
	base := solidBase(3840, 2160, strokeBase)
	h := NewHistory()
	h.Commit(Line{A: Point{X: 0, Y: 0}, B: Point{X: 3839, Y: 2159}, Width: 3, Color: Color{200, 0, 0}})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Compose(base, h); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkComposeFullFrameThinBorder4K(b *testing.B) {
	base := solidBase(3840, 2160, strokeBase)
	h := NewHistory()
	h.Commit(StrokeRect{A: Point{X: 0, Y: 0}, B: Point{X: 3839, Y: 2159}, Width: 2, Color: Color{0, 0, 200}})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Compose(base, h); err != nil {
			b.Fatal(err)
		}
	}
}

// 参考遍历的 4K 基准：与上面两项对照，防止以后主线程应用卡住。
func BenchmarkReferenceDiagonalThinLine4K(b *testing.B) {
	base := solidBase(3840, 2160, strokeBase)
	h := NewHistory()
	h.Commit(Line{A: Point{X: 0, Y: 0}, B: Point{X: 3839, Y: 2159}, Width: 3, Color: Color{200, 0, 0}})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = composeReference(base, h)
	}
}

func BenchmarkReferenceFullFrameThinBorder4K(b *testing.B) {
	base := solidBase(3840, 2160, strokeBase)
	h := NewHistory()
	h.Commit(StrokeRect{A: Point{X: 0, Y: 0}, B: Point{X: 3839, Y: 2159}, Width: 2, Color: Color{0, 0, 200}})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = composeReference(base, h)
	}
}
