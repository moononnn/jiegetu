package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"goapp/internal/editor"
)

func previewSource(w, h int) *image.NRGBA {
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

func dragPreview(e *editorPreview, x0, y0, x1, y1 float32) {
	e.handleInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, X: x0, Y: y0})
	e.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: x1, Y: y1})
	e.handleInput(ui.InputEvent{Kind: ui.InputPointerUp, X: x1, Y: y1})
}

func composedPreview(t *testing.T, e *editorPreview) *image.NRGBA {
	t.Helper()
	out, err := editor.Compose(e.src, e.history)
	if err != nil {
		t.Fatalf("合成失败：%v", err)
	}
	return out
}

func assertBlackCover(t *testing.T, img *image.NRGBA, r image.Rectangle) {
	t.Helper()
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			n := img.NRGBAAt(x, y)
			if n.R != 0 || n.G != 0 || n.B != 0 || n.A != 255 {
				t.Fatalf("遮盖内 (%d,%d) = %+v", x, y, n)
			}
		}
	}
}

func assertBasePixel(t *testing.T, base, img *image.NRGBA, x, y int) {
	t.Helper()
	if got, want := img.NRGBAAt(x, y), base.NRGBAAt(x, y); got != want {
		t.Fatalf("(%d,%d) = %+v，期望 %+v", x, y, got, want)
	}
}

func TestEditorPreviewAppAppliesOnlyFlattenedPixels(t *testing.T) {
	a, tt, queue := newTestApp(t)
	original := a.img
	originalSelection := image.Rect(50, 60, 150, 160)
	a.sel = originalSelection
	a.captureOrigin = originOfDesktopFrame(&desktopFrame{Bounds: original.Bounds(), Screens: []image.Rectangle{original.Bounds()}})
	tt.Frame()
	if err := tt.Click("批注遮盖"); err != nil || a.editor == nil {
		t.Fatalf("编辑入口：%v", err)
	}
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.editor != nil || a.img != original || a.sel != originalSelection || len(a.captureOrigin.screens) != 1 {
		t.Fatal("取消修改了冻结图或原选择")
	}
	if err := tt.Click("批注遮盖"); err != nil || a.editor == nil {
		t.Fatalf("编辑入口：%v", err)
	}
	e := a.editor
	e.boxW, e.boxH = 100, 100
	dragPreview(e, 20, 20, 80, 80)
	a.copyPNG()
	if a.busy {
		t.Fatal("编辑中不能复制旧图")
	}
	e.apply()
	tt.Frame()
	if a.editor != nil || a.img == original || a.sel != image.Rect(0, 0, 100, 100) || len(a.captureOrigin.screens) != 0 {
		t.Fatal("成图应替换原预览且不能再发起桌面采集")
	}
	var copied transfer.Data
	a.clipboardWrite = func(value transfer.Data) error { copied = value; return nil }
	if err := tt.Click("复制 PNG"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, queue, "遮盖后复制", func() bool { return a.status == "已复制 PNG" })
	data, err := copied.Read(transfer.PNG)
	if err != nil {
		t.Fatal(err)
	}
	out, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if got := nrgbaAt(t, out, 50, 50); got != (color.NRGBA{A: 255}) {
		t.Fatalf("遮盖下的像素漏进剪贴板：%v", got)
	}
	if got := nrgbaAt(t, out, 5, 5); got != original.NRGBAAt(55, 65) {
		t.Fatalf("遮盖外像素变了：%v", got)
	}
}

func TestEditorPreviewDragCommitsBlackCover(t *testing.T) {
	src := previewSource(200, 100)
	before := append([]byte(nil), src.Pix...)
	e := newEditorPreview(src, nil, nil)
	e.boxW, e.boxH = 200, 100
	if e.builds != 1 {
		t.Fatalf("初始重建 %d", e.builds)
	}

	dragPreview(e, 50, 25, 150, 75)
	if !e.history.CanUndo() || e.history.CanRedo() {
		t.Fatalf("历史状态 undo=%v redo=%v", e.history.CanUndo(), e.history.CanRedo())
	}
	out := composedPreview(t, e)
	assertBlackCover(t, out, image.Rect(50, 25, 150, 75))
	assertBasePixel(t, src, out, 0, 0)
	assertBasePixel(t, src, out, 199, 99)
	assertBasePixel(t, src, out, 49, 24)
	if !bytes.Equal(src.Pix, before) {
		t.Fatal("改了源图")
	}
	if e.builds != 2 {
		t.Fatalf("重建次数 %d", e.builds)
	}
}

func TestEditorPreviewMapping(t *testing.T) {
	// 1:1 盒内映射：正向、反向、夹紧、点击、图外起拖。
	t.Run("正向", func(t *testing.T) {
		e := newEditorPreview(previewSource(200, 100), nil, nil)
		e.boxW, e.boxH = 200, 100
		dragPreview(e, 10, 20, 60, 80)
		assertBlackCover(t, composedPreview(t, e), image.Rect(10, 20, 60, 80))
	})
	t.Run("反向", func(t *testing.T) {
		e := newEditorPreview(previewSource(200, 100), nil, nil)
		e.boxW, e.boxH = 200, 100
		dragPreview(e, 60, 80, 10, 20)
		assertBlackCover(t, composedPreview(t, e), image.Rect(10, 20, 60, 80))
	})
	t.Run("夹紧", func(t *testing.T) {
		e := newEditorPreview(previewSource(200, 100), nil, nil)
		e.boxW, e.boxH = 200, 100
		dragPreview(e, 50, 25, 250, 125)
		assertBlackCover(t, composedPreview(t, e), image.Rect(50, 25, 200, 100))
	})
	t.Run("点击不入历史", func(t *testing.T) {
		e := newEditorPreview(previewSource(200, 100), nil, nil)
		e.boxW, e.boxH = 200, 100
		dragPreview(e, 60, 30, 60, 30)
		if e.history.CanUndo() {
			t.Fatal("点击入了历史")
		}
		if e.builds != 1 {
			t.Fatalf("点击重建 %d", e.builds)
		}
	})
	t.Run("图外起拖不开始", func(t *testing.T) {
		// 400x100 图在 200x100 盒里 contain 成 200x50，上下留黑边。
		e := newEditorPreview(previewSource(400, 100), nil, nil)
		e.boxW, e.boxH = 200, 100
		if e.handleInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, X: 100, Y: 10}) {
			t.Fatal("黑边里不应开始拖拽")
		}
		if e.history.CanUndo() {
			t.Fatal("黑边拖拽入了历史")
		}
	})
}

func TestEditorPreviewScalingKeepsSourcePixels(t *testing.T) {
	// 400x200 图在 200x100 盒里缩到 0.5；映射仍落回原始像素。
	src := previewSource(400, 200)
	before := append([]byte(nil), src.Pix...)
	e := newEditorPreview(src, nil, nil)
	e.boxW, e.boxH = 200, 100
	dragPreview(e, 50, 25, 150, 75)
	assertBlackCover(t, composedPreview(t, e), image.Rect(100, 50, 300, 150))
	if !bytes.Equal(src.Pix, before) {
		t.Fatal("缩放预览改了源图像素")
	}
}

func TestEditorPreviewCanceledDragDoesNotCommit(t *testing.T) {
	src := previewSource(200, 100)
	e := newEditorPreview(src, nil, nil)
	e.boxW, e.boxH = 200, 100
	e.handleInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, X: 50, Y: 25})
	e.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 150, Y: 75})
	e.handleInput(ui.InputEvent{Kind: ui.InputPointerUp, X: 150, Y: 75, Canceled: true})
	if e.history.CanUndo() {
		t.Fatal("取消入了历史")
	}
	if e.builds != 1 {
		t.Fatalf("取消重建 %d", e.builds)
	}
	if e.draftA != e.draftB || e.dragging {
		t.Fatal("取消后草稿/状态未清")
	}
}

func TestEditorPreviewDragDoesNotRebuildPerMove(t *testing.T) {
	src := previewSource(200, 100)
	e := newEditorPreview(src, nil, nil)
	e.boxW, e.boxH = 200, 100
	e.handleInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, X: 50, Y: 25})
	e.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 100, Y: 50})
	if e.builds != 1 {
		t.Fatalf("移动重建 %d", e.builds)
	}
	if e.draftA == e.draftB {
		t.Fatal("草稿为空")
	}
	e.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 150, Y: 75})
	if e.builds != 1 {
		t.Fatalf("再次移动重建 %d", e.builds)
	}
	e.handleInput(ui.InputEvent{Kind: ui.InputPointerUp, X: 150, Y: 75})
	if e.builds != 2 {
		t.Fatalf("完成应重建：%d", e.builds)
	}
}

func TestEditorPreviewUndoRedoUpdatesPreview(t *testing.T) {
	src := previewSource(200, 100)
	e := newEditorPreview(src, nil, nil)
	e.boxW, e.boxH = 200, 100
	dragPreview(e, 50, 25, 150, 75)

	e.undo()
	if e.history.CanUndo() {
		t.Fatal("撤销后仍可撤销")
	}
	if out := composedPreview(t, e); !bytes.Equal(out.Pix, src.Pix) {
		t.Fatal("撤销后仍有遮盖")
	}

	e.redo()
	if out := composedPreview(t, e); out.NRGBAAt(100, 50) == src.NRGBAAt(100, 50) {
		t.Fatal("重做后遮盖未回")
	}
	assertBlackCover(t, composedPreview(t, e), image.Rect(50, 25, 150, 75))

	// 撤销后提交新遮盖：redo 分支被截断。
	e.undo()
	dragPreview(e, 10, 10, 20, 20)
	if e.history.CanRedo() {
		t.Fatal("提交未截断 redo")
	}
	out := composedPreview(t, e)
	assertBlackCover(t, out, image.Rect(10, 10, 20, 20))
	assertBasePixel(t, src, out, 100, 50)
}

func TestEditorPreviewApplyAndCancelCallbacks(t *testing.T) {
	src := previewSource(200, 100)
	before := append([]byte(nil), src.Pix...)
	var applied *image.NRGBA
	cancels := 0
	e := newEditorPreview(src, func(r *image.NRGBA) { applied = r }, func() { cancels++ })
	e.boxW, e.boxH = 200, 100
	dragPreview(e, 50, 25, 150, 75)

	e.apply()
	if applied == nil {
		t.Fatal("未调用 Apply")
	}
	if applied == src {
		t.Fatal("Apply 传了源图")
	}
	assertBlackCover(t, applied, image.Rect(50, 25, 150, 75))
	if !bytes.Equal(src.Pix, before) {
		t.Fatal("应用改了源图")
	}

	e.cancel()
	if cancels != 1 {
		t.Fatalf("取消回调 %d", cancels)
	}
	if !bytes.Equal(src.Pix, before) {
		t.Fatal("取消改了源图")
	}
}

func blackPixelCount(img *image.RGBA) int {
	n := 0
	for i := 0; i+3 < len(img.Pix); i += 4 {
		if img.Pix[i] == 0 && img.Pix[i+1] == 0 && img.Pix[i+2] == 0 && img.Pix[i+3] == 255 {
			n++
		}
	}
	return n
}

func TestEditorPreviewViewBindsBoxAndShowsControls(t *testing.T) {
	e := newEditorPreview(previewSource(200, 100), nil, nil)
	tt := ui.NewTester(e.view, 704, 560)
	tt.Frame()
	if e.boxW != previewWidth || e.boxH != previewHeight {
		t.Fatalf("视图盒尺寸 %.0fx%.0f", e.boxW, e.boxH)
	}
	for _, name := range []string{"撤销", "重做", "应用", "取消"} {
		if _, ok := tt.AccessByRole(ui.RoleButton, name); !ok {
			t.Fatalf("缺少按钮 %s", name)
		}
	}
}

func TestEditorPreviewViewDrawsCoverAndDraft(t *testing.T) {
	e := newEditorPreview(previewSource(200, 100), nil, nil)
	tt := ui.NewTester(e.view, 704, 560)
	tt.Frame()
	base := blackPixelCount(tt.Image())

	// 拖动中只把草稿画在预览上，位图不变。
	e.handleInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, X: 10, Y: 50})
	e.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 300, Y: 300})
	tt.Frame()
	if got := blackPixelCount(tt.Image()); got <= base {
		t.Fatalf("草稿未画出来：%d <= %d", got, base)
	}
	if e.builds != 1 {
		t.Fatalf("拖动重建 %d", e.builds)
	}

	// 完成后位图重建，遮盖持续显示。
	e.handleInput(ui.InputEvent{Kind: ui.InputPointerUp, X: 300, Y: 300})
	tt.Frame()
	if e.builds != 2 {
		t.Fatalf("完成应重建：%d", e.builds)
	}
	if got := blackPixelCount(tt.Image()); got <= base {
		t.Fatalf("遮盖未画出来：%d <= %d", got, base)
	}
	assertBlackCover(t, composedPreview(t, e), image.Rect(3, 3, 94, 81))
}

var markerNRGBA = color.NRGBA{R: 0xe0, G: 0x52, B: 0x78, A: 255}

func TestEditorPreviewToolSwitch(t *testing.T) {
	e := newEditorPreview(previewSource(200, 100), nil, nil)
	if e.tool != toolCover {
		t.Fatalf("默认工具 = %d，期望遮盖", e.tool)
	}
	tt := ui.NewTester(e.view, 704, 560)
	tt.Frame()
	for _, tc := range []struct {
		label string
		want  int
	}{
		{"直线", toolLine},
		{"空心框", toolRect},
		{"遮盖", toolCover},
	} {
		if err := tt.Click(tc.label); err != nil {
			t.Fatalf("点击 %s：%v", tc.label, err)
		}
		tt.Frame()
		if e.tool != tc.want {
			t.Fatalf("点 %s 后工具 = %d，期望 %d", tc.label, e.tool, tc.want)
		}
	}
}

func TestEditorPreviewLineDirectionAndMapping(t *testing.T) {
	newLine := func() *editorPreview {
		e := newEditorPreview(previewSource(200, 100), nil, nil)
		e.boxW, e.boxH = 200, 100
		e.tool = toolLine
		return e
	}

	t.Run("斜线保方向", func(t *testing.T) {
		e := newLine()
		dragPreview(e, 20, 10, 180, 90)
		line, ok := e.lastCommit.(editor.Line)
		if !ok {
			t.Fatalf("提交类型 = %T", e.lastCommit)
		}
		if line.A != (editor.Point{X: 20, Y: 10}) || line.B != (editor.Point{X: 180, Y: 90}) {
			t.Fatalf("线端点 = %v -> %v", line.A, line.B)
		}
		if line.Width != markerWidth || line.Color != markerColor {
			t.Fatalf("线样式 = 宽 %d 色 %+v", line.Width, line.Color)
		}
		out := composedPreview(t, e)
		for _, p := range [][2]int{{20, 10}, {100, 50}, {180, 90}} {
			if got := out.NRGBAAt(p[0], p[1]); got != markerNRGBA {
				t.Fatalf("线上 (%d,%d) = %+v", p[0], p[1], got)
			}
		}
		if got := out.NRGBAAt(100, 10); got == markerNRGBA {
			t.Fatal("线外被画了")
		}
	})

	t.Run("反向也保方向", func(t *testing.T) {
		e := newLine()
		dragPreview(e, 180, 90, 20, 10)
		line := e.lastCommit.(editor.Line)
		if line.A != (editor.Point{X: 180, Y: 90}) || line.B != (editor.Point{X: 20, Y: 10}) {
			t.Fatalf("反向线端点 = %v -> %v", line.A, line.B)
		}
	})

	t.Run("纯横竖", func(t *testing.T) {
		e := newLine()
		dragPreview(e, 20, 50, 180, 50)
		if line := e.lastCommit.(editor.Line); line.A != (editor.Point{X: 20, Y: 50}) || line.B != (editor.Point{X: 180, Y: 50}) {
			t.Fatalf("水平线 = %v -> %v", line.A, line.B)
		}
		e = newLine()
		dragPreview(e, 100, 10, 100, 90)
		if line := e.lastCommit.(editor.Line); line.A != (editor.Point{X: 100, Y: 10}) || line.B != (editor.Point{X: 100, Y: 90}) {
			t.Fatalf("垂直线 = %v -> %v", line.A, line.B)
		}
	})
}

func TestEditorPreviewHollowRect(t *testing.T) {
	src := previewSource(200, 100)
	e := newEditorPreview(src, nil, nil)
	e.boxW, e.boxH = 200, 100
	e.tool = toolRect
	dragPreview(e, 50, 20, 150, 80)
	rect, ok := e.lastCommit.(editor.StrokeRect)
	if !ok {
		t.Fatalf("提交类型 = %T", e.lastCommit)
	}
	if rect.A != (editor.Point{X: 50, Y: 20}) || rect.B != (editor.Point{X: 150, Y: 80}) {
		t.Fatalf("空心框端点 = %v -> %v", rect.A, rect.B)
	}
	out := composedPreview(t, e)
	for _, p := range [][2]int{{100, 20}, {100, 79}, {50, 50}, {149, 50}} {
		if got := out.NRGBAAt(p[0], p[1]); got != markerNRGBA {
			t.Fatalf("边框 (%d,%d) = %+v", p[0], p[1], got)
		}
	}
	if got, want := out.NRGBAAt(100, 50), src.NRGBAAt(100, 50); got != want {
		t.Fatalf("内孔 (%d,%d) = %+v，期望底色 %+v", 100, 50, got, want)
	}
}

func TestEditorPreviewCoverNotLeakingWithMarkers(t *testing.T) {
	src := previewSource(200, 100)
	e := newEditorPreview(src, nil, nil)
	e.boxW, e.boxH = 200, 100
	dragPreview(e, 40, 30, 120, 70) // 默认遮盖
	e.tool = toolLine
	dragPreview(e, 140, 20, 190, 80)

	out := composedPreview(t, e)
	for y := 30; y < 70; y++ {
		for x := 40; x < 120; x++ {
			if got := out.NRGBAAt(x, y); got != (color.NRGBA{A: 255}) {
				t.Fatalf("遮盖内 (%d,%d) = %+v", x, y, got)
			}
		}
	}
	for _, p := range [][2]int{{39, 50}, {120, 50}, {80, 29}, {80, 70}} {
		if got, want := out.NRGBAAt(p[0], p[1]), src.NRGBAAt(p[0], p[1]); got != want {
			t.Fatalf("遮盖越界 (%d,%d) = %+v", p[0], p[1], got)
		}
	}
	if got := out.NRGBAAt(165, 50); got != markerNRGBA {
		t.Fatalf("遮盖外线段 = %+v", got)
	}
}

func TestEditorPreviewSharedUndoRedoAcrossTools(t *testing.T) {
	src := previewSource(200, 100)
	e := newEditorPreview(src, nil, nil)
	e.boxW, e.boxH = 200, 100
	dragPreview(e, 10, 10, 40, 40) // 遮盖
	e.tool = toolLine
	dragPreview(e, 60, 20, 140, 20)
	e.tool = toolRect
	dragPreview(e, 60, 50, 140, 80)

	for i := 0; i < 3; i++ {
		e.undo()
	}
	if out := composedPreview(t, e); !bytes.Equal(out.Pix, src.Pix) {
		t.Fatal("三次撤销未回底图")
	}
	e.redo()
	e.redo()
	e.redo()
	out := composedPreview(t, e)
	if got := out.NRGBAAt(25, 25); got != (color.NRGBA{A: 255}) {
		t.Fatalf("重做遮盖 = %+v", got)
	}
	if got := out.NRGBAAt(100, 20); got != markerNRGBA {
		t.Fatalf("重做直线 = %+v", got)
	}
	if got := out.NRGBAAt(100, 50); got != markerNRGBA {
		t.Fatalf("重做空心框 = %+v", got)
	}
}

func TestEditorPreviewCancelWithMarkers(t *testing.T) {
	for _, tc := range []struct {
		name string
		tool int
	}{
		{"直线", toolLine},
		{"空心框", toolRect},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := previewSource(200, 100)
			before := append([]byte(nil), src.Pix...)
			e := newEditorPreview(src, nil, nil)
			e.boxW, e.boxH = 200, 100
			e.tool = tc.tool
			e.handleInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, X: 50, Y: 25})
			e.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 150, Y: 75})
			e.handleInput(ui.InputEvent{Kind: ui.InputPointerUp, X: 150, Y: 75, Canceled: true})
			if e.history.CanUndo() || e.builds != 1 || e.dragging || e.draftA != e.draftB {
				t.Fatal("标记取消入了历史或未清状态")
			}
			if !bytes.Equal(src.Pix, before) {
				t.Fatal("取消改了源图")
			}
		})
	}
}
