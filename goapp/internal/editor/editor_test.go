package editor

import (
	"bytes"
	"image"
	"image/color"
	"testing"
)

func TestComposeRejectsShortBuffer(t *testing.T) {
	base := image.NewNRGBA(image.Rect(0, 0, 2, 3))
	base.Pix = base.Pix[:23]
	if out, err := Compose(base, nil); err == nil || out != nil {
		t.Fatalf("短像素缓冲应拒绝：%v, %v", out, err)
	}
}

func TestUndoHistorySnapshotsCallerOps(t *testing.T) {
	h := NewHistory()
	op := &FillRect{A: Point{0, 0}, B: Point{2, 2}, Color: Color{R: 17}}
	h.Commit(op)
	op.Color.R = 255
	var invalid *FillRect
	h.Commit(invalid)
	out, err := Compose(baseFixture(2, 2), h)
	if err != nil {
		t.Fatal(err)
	}
	checkColor(t, out, 0, 0, Color{R: 17})
	if !h.Undo() || h.CanUndo() {
		t.Fatal("空指针不能加入历史")
	}
}

// baseFixture 生成每像素都不同的不透明底图，任何显露底色都会被抓到。
func baseFixture(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(x*37 + y*11 + 3),
				G: uint8(y*29 + x*7 + 5),
				B: uint8((x+1)*(y+1)*13 + 7),
				A: 255,
			})
		}
	}
	return img
}

func rgb(img *image.NRGBA, x, y int) Color {
	n := img.NRGBAAt(x, y)
	return Color{R: n.R, G: n.G, B: n.B}
}

func checkColor(t *testing.T, img *image.NRGBA, x, y int, want Color) {
	t.Helper()
	if got := rgb(img, x, y); got != want {
		t.Fatalf("像素 (%d,%d) = %+v，期望 %+v", x, y, got, want)
	}
}

func checkBase(t *testing.T, base, img *image.NRGBA, x, y int) {
	t.Helper()
	checkColor(t, img, x, y, rgb(base, x, y))
}

func TestComposeFillCoversBaseAndClipsEdges(t *testing.T) {
	base := baseFixture(8, 6)
	before := append([]byte(nil), base.Pix...)
	cover := Color{R: 210, G: 90, B: 30}

	h := NewHistory()
	h.Commit(FillRect{A: Point{X: 1, Y: 1}, B: Point{X: 4, Y: 3}, Color: cover})
	out, err := Compose(base, h)
	if err != nil {
		t.Fatalf("合成失败：%v", err)
	}
	if got := out.Bounds(); got != image.Rect(0, 0, 8, 6) {
		t.Fatalf("画面范围 %v", got)
	}
	for y := 1; y < 3; y++ {
		for x := 1; x < 4; x++ {
			checkColor(t, out, x, y, cover)
		}
	}
	for _, p := range [][2]int{{0, 0}, {7, 5}, {4, 3}, {1, 3}} {
		checkBase(t, base, out, p[0], p[1])
	}
	if !bytes.Equal(base.Pix, before) {
		t.Fatal("合成改了底图像素")
	}

	// 逆拖：A/B 互换得到同一矩形与同一像素。
	if got, want := (FillRect{A: Point{X: 4, Y: 3}, B: Point{X: 1, Y: 1}}).Bounds(),
		(FillRect{A: Point{X: 1, Y: 1}, B: Point{X: 4, Y: 3}}).Bounds(); got != want {
		t.Fatalf("逆拖矩形 %v != %v", got, want)
	}
	rev := NewHistory()
	rev.Commit(FillRect{A: Point{X: 4, Y: 3}, B: Point{X: 1, Y: 1}, Color: cover})
	outRev, err := Compose(base, rev)
	if err != nil {
		t.Fatalf("逆拖合成失败：%v", err)
	}
	if !bytes.Equal(out.Pix, outRev.Pix) {
		t.Fatal("逆拖合成结果不一致")
	}

	// 越出左/上边界的填充被裁到画面内。
	edge := NewHistory()
	edge.Commit(FillRect{A: Point{X: -3, Y: -2}, B: Point{X: 2, Y: 2}, Color: cover})
	outEdge, err := Compose(base, edge)
	if err != nil {
		t.Fatalf("越界合成失败：%v", err)
	}
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			checkColor(t, outEdge, x, y, cover)
		}
	}
	checkBase(t, base, outEdge, 2, 0)
	checkBase(t, base, outEdge, 0, 2)
	checkBase(t, base, outEdge, 7, 5)

	// 贴右/下边界：最后一列/行被覆盖，边界外不再延伸。
	corner := NewHistory()
	corner.Commit(FillRect{A: Point{X: 6, Y: 4}, B: Point{X: 8, Y: 6}, Color: cover})
	outCorner, err := Compose(base, corner)
	if err != nil {
		t.Fatalf("贴边合成失败：%v", err)
	}
	checkColor(t, outCorner, 6, 4, cover)
	checkColor(t, outCorner, 7, 5, cover)
	checkBase(t, base, outCorner, 5, 5)
}

func TestComposeCropViewportAndClip(t *testing.T) {
	base := baseFixture(10, 8)
	cover := Color{R: 25, G: 130, B: 200}

	h := NewHistory()
	h.Commit(Crop{Rect: image.Rect(2, 1, 7, 5)})
	out, err := Compose(base, h)
	if err != nil {
		t.Fatalf("裁切合成失败：%v", err)
	}
	if got := out.Bounds(); got != image.Rect(0, 0, 5, 4) {
		t.Fatalf("裁切画面 %v", got)
	}
	for y := 0; y < 4; y++ {
		for x := 0; x < 5; x++ {
			checkColor(t, out, x, y, rgb(base, x+2, y+1))
		}
	}

	// 裁切后提交的填充裁在新视口内，视口外不画。
	h.Commit(FillRect{A: Point{X: 3, Y: 2}, B: Point{X: 9, Y: 9}, Color: cover})
	out, err = Compose(base, h)
	if err != nil {
		t.Fatalf("裁切后填充合成失败：%v", err)
	}
	if got := out.Bounds(); got != image.Rect(0, 0, 5, 4) {
		t.Fatalf("填充不应改变视口：%v", got)
	}
	for ay := 2; ay < 5; ay++ {
		for ax := 3; ax < 7; ax++ {
			checkColor(t, out, ax-2, ay-1, cover)
		}
	}
	checkColor(t, out, 0, 0, rgb(base, 2, 1))
	checkColor(t, out, 0, 2, rgb(base, 2, 3))

	// 裁切后提交的填充完全在视口外：画面仍是底图。
	outside := NewHistory()
	outside.Commit(Crop{Rect: image.Rect(2, 1, 7, 5)})
	outside.Commit(FillRect{A: Point{X: -5, Y: -5}, B: Point{X: 1, Y: 1}, Color: cover})
	outOutside, err := Compose(base, outside)
	if err != nil {
		t.Fatalf("视口外填充合成失败：%v", err)
	}
	checkColor(t, outOutside, 0, 0, rgb(base, 2, 1))
	checkColor(t, outOutside, 4, 3, rgb(base, 6, 4))
}

func TestComposeFillBeforeCropClippedByViewport(t *testing.T) {
	base := baseFixture(10, 8)
	cover := Color{R: 60, G: 170, B: 40}

	h := NewHistory()
	h.Commit(FillRect{A: Point{X: 0, Y: 0}, B: Point{X: 9, Y: 7}, Color: cover})
	h.Commit(Crop{Rect: image.Rect(2, 1, 7, 5)})
	out, err := Compose(base, h)
	if err != nil {
		t.Fatalf("先填充后裁切合成失败：%v", err)
	}
	if got := out.Bounds(); got != image.Rect(0, 0, 5, 4) {
		t.Fatalf("裁切画面 %v", got)
	}
	for y := 0; y < 4; y++ {
		for x := 0; x < 5; x++ {
			checkColor(t, out, x, y, cover)
		}
	}
}

func TestComposeOverlapKeepsCommitOrder(t *testing.T) {
	base := baseFixture(8, 6)
	first := Color{R: 10, G: 20, B: 30}
	second := Color{R: 200, G: 100, B: 50}

	h := NewHistory()
	h.Commit(FillRect{A: Point{X: 1, Y: 1}, B: Point{X: 5, Y: 4}, Color: first})
	h.Commit(FillRect{A: Point{X: 3, Y: 2}, B: Point{X: 7, Y: 5}, Color: second})
	out, err := Compose(base, h)
	if err != nil {
		t.Fatalf("重叠合成失败：%v", err)
	}
	for y := 2; y < 4; y++ {
		for x := 3; x < 5; x++ {
			checkColor(t, out, x, y, second)
		}
	}
	checkColor(t, out, 1, 1, first)
	checkColor(t, out, 2, 3, first)
	checkColor(t, out, 6, 4, second)
	checkBase(t, base, out, 0, 0)
}

func TestHistoryUndoRedoAndCommitTruncatesRedo(t *testing.T) {
	base := baseFixture(8, 6)
	c1 := Color{R: 1, G: 2, B: 3}
	c2 := Color{R: 4, G: 5, B: 6}
	c3 := Color{R: 7, G: 8, B: 9}

	h := NewHistory()
	h.Commit(FillRect{A: Point{X: 0, Y: 0}, B: Point{X: 2, Y: 2}, Color: c1})
	h.Commit(FillRect{A: Point{X: 4, Y: 4}, B: Point{X: 6, Y: 6}, Color: c2})
	if !h.CanUndo() || h.CanRedo() {
		t.Fatalf("初始游标状态 undo=%v redo=%v", h.CanUndo(), h.CanRedo())
	}

	if !h.Undo() {
		t.Fatal("撤销失败")
	}
	out, err := Compose(base, h)
	if err != nil {
		t.Fatalf("撤销后合成失败：%v", err)
	}
	checkColor(t, out, 0, 0, c1)
	checkBase(t, base, out, 4, 4)
	if !h.CanRedo() {
		t.Fatal("撤销后应可重做")
	}

	if !h.Redo() {
		t.Fatal("重做失败")
	}
	out, err = Compose(base, h)
	if err != nil {
		t.Fatalf("重做后合成失败：%v", err)
	}
	checkColor(t, out, 4, 4, c2)

	// 撤销后提交新操作：redo 分支被截断，被撤销的 c2 不再出现。
	h.Undo()
	h.Commit(FillRect{A: Point{X: 0, Y: 4}, B: Point{X: 2, Y: 6}, Color: c3})
	if h.CanRedo() {
		t.Fatal("提交后未截断 redo")
	}
	out, err = Compose(base, h)
	if err != nil {
		t.Fatalf("截断后合成失败：%v", err)
	}
	checkColor(t, out, 0, 0, c1)
	checkColor(t, out, 0, 4, c3)
	checkBase(t, base, out, 4, 4)

	if !h.Undo() || !h.Undo() {
		t.Fatal("连续撤销失败")
	}
	if h.CanUndo() {
		t.Fatal("已到最初位置仍可撤销")
	}
	out, err = Compose(base, h)
	if err != nil {
		t.Fatalf("全部撤销后合成失败：%v", err)
	}
	if !bytes.Equal(out.Pix, base.Pix) {
		t.Fatal("全部撤销后应回到底图")
	}
}

func TestHistoryCropUndoRedo(t *testing.T) {
	base := baseFixture(10, 8)

	h := NewHistory()
	h.Commit(Crop{Rect: image.Rect(2, 1, 7, 5)})
	out, err := Compose(base, h)
	if err != nil {
		t.Fatalf("裁切合成失败：%v", err)
	}
	if got := out.Bounds(); got != image.Rect(0, 0, 5, 4) {
		t.Fatalf("裁切画面 %v", got)
	}

	if !h.Undo() {
		t.Fatal("撤销裁切失败")
	}
	out, err = Compose(base, h)
	if err != nil {
		t.Fatalf("撤销裁切后合成失败：%v", err)
	}
	if got := out.Bounds(); got != image.Rect(0, 0, 10, 8) {
		t.Fatalf("撤销裁切后画面 %v", got)
	}

	if !h.Redo() {
		t.Fatal("重做裁切失败")
	}
	out, err = Compose(base, h)
	if err != nil {
		t.Fatalf("重做裁切后合成失败：%v", err)
	}
	if got := out.Bounds(); got != image.Rect(0, 0, 5, 4) {
		t.Fatalf("重做裁切后画面 %v", got)
	}
}

func TestComposeZeroSizeFillIsNoop(t *testing.T) {
	base := baseFixture(4, 4)
	h := NewHistory()
	h.Commit(FillRect{A: Point{X: 2, Y: 2}, B: Point{X: 2, Y: 2}, Color: Color{R: 9, G: 9, B: 9}})
	out, err := Compose(base, h)
	if err != nil {
		t.Fatalf("零尺寸填充合成失败：%v", err)
	}
	if !bytes.Equal(out.Pix, base.Pix) {
		t.Fatal("零尺寸填充改了像素")
	}
}

func TestComposeRejectsEmptyCropAndNilBase(t *testing.T) {
	base := baseFixture(4, 4)
	h := NewHistory()
	h.Commit(Crop{Rect: image.Rect(2, 2, 2, 2)})
	if _, err := Compose(base, h); err == nil {
		t.Fatal("空裁切视口应报错")
	}
	if _, err := Compose(nil, NewHistory()); err == nil {
		t.Fatal("空底图应报错")
	}
}
