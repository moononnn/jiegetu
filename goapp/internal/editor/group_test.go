package editor

import (
	"image"
	"testing"
)

func groupBase() *image.NRGBA { return solidBase(30, 20, strokeBase) }

func TestHistoryGroupUndoRedoWholeGroup(t *testing.T) {
	base := groupBase()
	red := Color{R: 200, G: 0, B: 0}
	h := NewHistory()
	h.BeginGroup()
	h.Commit(FillRect{A: Point{X: 1, Y: 1}, B: Point{X: 5, Y: 5}, Color: red})
	h.Commit(Line{A: Point{X: 10, Y: 10}, B: Point{X: 20, Y: 10}, Width: 3, Color: red})
	h.EndGroup()

	out, err := Compose(base, h)
	if err != nil {
		t.Fatal(err)
	}
	checkColor(t, out, 3, 3, red)
	checkColor(t, out, 15, 10, red)

	// 一次撤销整组回退。
	if !h.Undo() {
		t.Fatal("组内撤销失败")
	}
	if h.CanUndo() {
		t.Fatal("整组回退后不应再能撤销")
	}
	out, _ = Compose(base, h)
	checkBase(t, base, out, 3, 3)
	checkBase(t, base, out, 15, 10)

	// 一次重做整组恢复。
	if !h.Redo() {
		t.Fatal("组内重做失败")
	}
	if h.CanRedo() {
		t.Fatal("整组恢复后不应再能重做")
	}
	out, _ = Compose(base, h)
	checkColor(t, out, 3, 3, red)
	checkColor(t, out, 15, 10, red)
}

func TestHistoryEmptyGroupNotPushed(t *testing.T) {
	base := groupBase()
	h := NewHistory()
	h.BeginGroup()
	h.EndGroup()
	if h.CanUndo() {
		t.Fatal("空组入了栈")
	}
	out, err := Compose(base, h)
	if err != nil {
		t.Fatal(err)
	}
	checkBytesEqual(t, base.Pix, out.Pix)

	// 空组后面再提交普通操作，撤销只回退这一条。
	red := Color{R: 200, G: 0, B: 0}
	h.Commit(FillRect{A: Point{X: 1, Y: 1}, B: Point{X: 3, Y: 3}, Color: red})
	if !h.Undo() || h.CanUndo() {
		t.Fatal("空组后的单条撤销不对")
	}
}

func TestHistoryNestedGroupUndoesOutermost(t *testing.T) {
	base := groupBase()
	red := Color{R: 200, G: 0, B: 0}
	h := NewHistory()
	h.BeginGroup()
	h.Commit(FillRect{A: Point{X: 1, Y: 1}, B: Point{X: 3, Y: 3}, Color: red})
	h.BeginGroup()
	h.Commit(FillRect{A: Point{X: 5, Y: 5}, B: Point{X: 7, Y: 7}, Color: red})
	h.Commit(FillRect{A: Point{X: 9, Y: 9}, B: Point{X: 11, Y: 11}, Color: red})
	h.EndGroup()
	h.EndGroup()

	out, _ := Compose(base, h)
	checkColor(t, out, 2, 2, red)
	checkColor(t, out, 6, 6, red)
	checkColor(t, out, 10, 10, red)

	if !h.Undo() {
		t.Fatal("嵌套组撤销失败")
	}
	out, _ = Compose(base, h)
	checkBase(t, base, out, 2, 2)
	checkBase(t, base, out, 6, 6)
	checkBase(t, base, out, 10, 10)

	if !h.Redo() {
		t.Fatal("嵌套组重做失败")
	}
	out, _ = Compose(base, h)
	checkColor(t, out, 2, 2, red)
	checkColor(t, out, 6, 6, red)
	checkColor(t, out, 10, 10, red)
}

func TestHistoryGroupKeepsEarlierOps(t *testing.T) {
	base := groupBase()
	red := Color{R: 200, G: 0, B: 0}
	blue := Color{R: 0, G: 0, B: 200}
	h := NewHistory()
	h.Commit(FillRect{A: Point{X: 1, Y: 1}, B: Point{X: 3, Y: 3}, Color: blue})
	h.BeginGroup()
	h.Commit(FillRect{A: Point{X: 5, Y: 5}, B: Point{X: 7, Y: 7}, Color: red})
	h.Commit(FillRect{A: Point{X: 9, Y: 9}, B: Point{X: 11, Y: 11}, Color: red})
	h.EndGroup()

	if !h.Undo() {
		t.Fatal("撤销失败")
	}
	out, _ := Compose(base, h)
	checkBase(t, base, out, 6, 6)
	checkColor(t, out, 2, 2, blue)

	if !h.Undo() {
		t.Fatal("组外单条撤销失败")
	}
	out, _ = Compose(base, h)
	checkBase(t, base, out, 2, 2)
}

func TestHistoryGroupCommitTruncatesRedo(t *testing.T) {
	base := groupBase()
	red := Color{R: 200, G: 0, B: 0}
	green := Color{R: 0, G: 200, B: 0}
	h := NewHistory()
	h.BeginGroup()
	h.Commit(FillRect{A: Point{X: 1, Y: 1}, B: Point{X: 3, Y: 3}, Color: red})
	h.Commit(FillRect{A: Point{X: 5, Y: 5}, B: Point{X: 7, Y: 7}, Color: red})
	h.EndGroup()
	h.Undo()
	h.Commit(FillRect{A: Point{X: 9, Y: 9}, B: Point{X: 11, Y: 11}, Color: green})
	if h.CanRedo() {
		t.Fatal("提交后未截断 redo")
	}
	out, _ := Compose(base, h)
	checkBase(t, base, out, 2, 2)
	checkColor(t, out, 10, 10, green)
}

func TestHistoryEndGroupWithoutBeginIsNoop(t *testing.T) {
	h := NewHistory()
	h.EndGroup()
	if h.CanUndo() {
		t.Fatal("无始 EndGroup 不应产生可撤销内容")
	}
}

func TestHistoryCommitSnapshotsNewOps(t *testing.T) {
	base := solidBase(20, 20, strokeBase)
	h := NewHistory()
	brush := Brush{Points: []Point{{X: 2, Y: 2}, {X: 8, Y: 8}}, Width: 3, Color: Color{R: 200, G: 0, B: 0}}
	h.Commit(&brush)
	brush.Points[1] = Point{X: 15, Y: 15}
	brush.Width = 9

	mosaic := Mosaic{A: Point{X: 2, Y: 10}, B: Point{X: 6, Y: 14}, Grain: 2}
	h.Commit(&mosaic)
	mosaic.Grain = 7

	text := Text{At: Point{X: 10, Y: 2}, Glyph: glyphImage(2, 2, []uint8{
		10, 20, 30, 255, 40, 50, 60, 255,
		70, 80, 90, 255, 100, 110, 120, 255,
	})}
	h.Commit(&text)
	text.Glyph.SetNRGBA(0, 0, colorNRGBA(1, 1, 1, 255))

	out, err := Compose(base, h)
	if err != nil {
		t.Fatal(err)
	}
	checkColor(t, out, 5, 5, Color{R: 200, G: 0, B: 0})
	checkBase(t, base, out, 15, 15)
	checkNRGBA(t, out, 10, 2, colorNRGBA(10, 20, 30, 255))
}
