package main

import (
	"image"

	"github.com/egoist/mygo/ui"

	"goapp/internal/editor"
)

// coverColor 是隐私遮盖的固定黑色；填充总是不透明。
var coverColor = editor.Color{}

// 旧版 0.97.0 的默认标记色 #e05278 与笔宽 6（原图像素）；固定值，不做设置项。
var markerColor = editor.Color{R: 0xe0, G: 0x52, B: 0x78}

const markerWidth = 6

// 同一画布上的三种工具；默认仍是黑色实心遮盖。
const (
	toolCover = iota
	toolLine
	toolRect
)

func uiColor(c editor.Color) ui.Color { return ui.RGBA(c.R, c.G, c.B, 1) }

// startEditor keeps the frozen screenshot untouched until the edit is applied.
// A committed edit becomes a new, flattened image, with no desktop capture origin.
func (a *app) startEditor() {
	if a.busy || a.closing || a.overlayActive || a.dragging || a.editor != nil || a.sel.Empty() {
		return
	}
	base, err := cropImage(a.img, a.sel)
	if err != nil {
		a.status = "无法进入批注：" + err.Error()
		return
	}
	var active *editorPreview
	active = newEditorPreview(base, func(result *image.NRGBA) {
		if a.editor != active || a.closing {
			return
		}
		a.img, a.bmp, a.sel = result, ui.NewBitmap(result), result.Bounds()
		a.captureOrigin = desktopCaptureOrigin{}
		a.editor = nil
		a.status = "遮盖已应用，可复制或导出 PNG"
	}, func() {
		if a.editor == active {
			a.editor = nil
		}
	})
	if active.bmp == nil {
		a.status = "无法进入批注：选区超出编辑容量"
		return
	}
	a.editor = active
}

// editorPreview 是可嵌入的批注视图/控制器：拿到已裁好的选区 NRGBA，默认画固定
// 黑色实心遮盖，也可用直线与空心框标记，单独持有 editor.History。预览缩放不写源图；
// 拖拽只进本地预览，完成/撤销/重做才重建位图。
type editorPreview struct {
	src     *image.NRGBA
	history *editor.History
	Apply   func(*image.NRGBA)
	Cancel  func()

	tool int

	bmp        *ui.Bitmap
	builds     int
	lastCommit editor.Op

	boxHandle      ui.Handle
	boxW, boxH     float32
	dragging       bool
	startX, startY float32
	draftA, draftB image.Point
}

// newEditorPreview 用已裁好的选区建立控制器；apply/cancel 可为 nil，由后续主程序接。
func newEditorPreview(src *image.NRGBA, apply func(*image.NRGBA), cancel func()) *editorPreview {
	e := &editorPreview{src: src, history: editor.NewHistory(), Apply: apply, Cancel: cancel}
	e.rebuild()
	return e
}

// rebuild 只在完成/历史变化时调用：重新合成并换掉位图，拖动过程不碰它。
func (e *editorPreview) rebuild() {
	if e.src == nil {
		return
	}
	out, err := editor.Compose(e.src, e.history)
	if err != nil {
		return
	}
	e.bmp = ui.NewBitmap(out)
	e.builds++
}

func (e *editorPreview) view(c *ui.Context) {
	hint := "拖框生成黑色遮盖 · 应用后写回选区"
	switch e.tool {
	case toolLine:
		hint = "拖出直线标记 · 应用后写回选区"
	case toolRect:
		hint = "拖出空心框标记 · 应用后写回选区"
	}
	ui.Column(c).Fill().Padding(16).Gap(12).Children(func() {
		ui.Text(c, "批注遮盖").FontSize(18).Bold()
		ui.Text(c, hint).FontSize(12)
		ui.Segmented(c, &e.tool, "遮盖", "直线", "空心框").Label("工具")
		box := ui.Box(c).Width(previewWidth).Height(previewHeight).Bind(&e.boxHandle)
		if br := e.boxHandle.Bounds(c); br.W > 0 && br.H > 0 {
			e.boxW, e.boxH = br.W, br.H
		}
		box.HandleInput(e.handleInput)
		box.Draw(e.draw)
		ui.Row(c).Gap(8).Children(func() {
			if ui.Button(c, "撤销").Disabled(e.dragging || !e.history.CanUndo()).Clicked() {
				e.undo()
			}
			if ui.Button(c, "重做").Disabled(e.dragging || !e.history.CanRedo()).Clicked() {
				e.redo()
			}
			if ui.Button(c, "应用").Disabled(e.dragging).Clicked() {
				e.apply()
			}
			if ui.Button(c, "取消").Clicked() {
				e.cancel()
			}
		})
	})
}

// pointAt 把预览盒内 DIP 坐标映射回原图像素，夹紧到画面内；保方向（不交换两端）。
func (e *editorPreview) pointAt(px, py float32) image.Point {
	if e.bmp == nil || e.boxW <= 0 || e.boxH <= 0 {
		return image.Point{}
	}
	iw, ih := e.bmp.Size()
	dx, dy, dw, dh := drawnImage(iw, ih, e.boxW, e.boxH)
	return image.Pt(
		clampRound((px-dx)/dw*float32(iw), iw),
		clampRound((py-dy)/dh*float32(ih), ih),
	)
}

// handleInput 吃下 PointerDown 后接管移动/抬起；捕获取消只清草稿，不入历史。
func (e *editorPreview) handleInput(ev ui.InputEvent) bool {
	switch ev.Kind {
	case ui.InputPointerDown:
		if ev.Button != 0 || e.bmp == nil {
			return false
		}
		iw, ih := e.bmp.Size()
		x, y, w, h := drawnImage(iw, ih, e.boxW, e.boxH)
		if ev.X < x || ev.Y < y || ev.X >= x+w || ev.Y >= y+h {
			return false
		}
		e.dragging = true
		e.startX, e.startY = ev.X, ev.Y
		e.draftA, e.draftB = image.Point{}, image.Point{}
		return true
	case ui.InputPointerMove:
		if !e.dragging {
			return false
		}
		e.draftA = e.pointAt(e.startX, e.startY)
		e.draftB = e.pointAt(ev.X, ev.Y)
		return true
	case ui.InputPointerUp:
		if !e.dragging {
			return false
		}
		e.dragging = false
		if ev.Canceled {
			e.draftA, e.draftB = image.Point{}, image.Point{}
			return true
		}
		a := e.pointAt(e.startX, e.startY)
		b := e.pointAt(ev.X, ev.Y)
		e.draftA, e.draftB = image.Point{}, image.Point{}
		if a == b {
			return true
		}
		pa, pb := editor.Point{X: a.X, Y: a.Y}, editor.Point{X: b.X, Y: b.Y}
		switch e.tool {
		case toolLine:
			e.lastCommit = editor.Line{A: pa, B: pb, Width: markerWidth, Color: markerColor}
		case toolRect:
			e.lastCommit = editor.StrokeRect{A: pa, B: pb, Width: markerWidth, Color: markerColor}
		default:
			e.lastCommit = editor.FillRect{A: pa, B: pb, Color: coverColor}
		}
		e.history.Commit(e.lastCommit)
		e.rebuild()
		return true
	}
	return false
}

// draw 画已合成位图，再叠上正在拖的草稿；草稿不改位图。
func (e *editorPreview) draw(p *ui.Painter, r ui.Rect) {
	if e.bmp == nil {
		return
	}
	iw, ih := e.bmp.Size()
	dx, dy, dw, dh := drawnImage(iw, ih, r.W, r.H)
	p.Image(e.bmp, ui.Rect{X: r.X + dx, Y: r.Y + dy, W: dw, H: dh}, ui.FillBox)
	if !e.dragging || e.draftA == e.draftB || iw <= 0 || ih <= 0 {
		return
	}
	scale := dw / float32(iw)
	switch e.tool {
	case toolLine:
		ax := r.X + dx + float32(e.draftA.X)/float32(iw)*dw
		ay := r.Y + dy + float32(e.draftA.Y)/float32(ih)*dh
		bx := r.X + dx + float32(e.draftB.X)/float32(iw)*dw
		by := r.Y + dy + float32(e.draftB.Y)/float32(ih)*dh
		p.StrokePolyline([][2]float32{{ax, ay}, {bx, by}}, float32(markerWidth)*scale, uiColor(markerColor))
	case toolRect:
		rect := e.draftUIRect(r, dx, dy, dw, dh)
		half := float32(markerWidth) * scale / 2
		rect.X -= half
		rect.Y -= half
		rect.W += 2 * half
		rect.H += 2 * half
		p.Stroke(rect, uiColor(markerColor), min(half, rect.W/2, rect.H/2), float32(markerWidth)*scale)
	default:
		p.Fill(e.draftUIRect(r, dx, dy, dw, dh), uiColor(coverColor), 0)
	}
}

// draftUIRect 把草稿两端（原图像素）映射成预览 DIP 矩形（未扩边）。
func (e *editorPreview) draftUIRect(r ui.Rect, dx, dy, dw, dh float32) ui.Rect {
	iw, ih := e.bmp.Size()
	x0, x1 := e.draftA.X, e.draftB.X
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	y0, y1 := e.draftA.Y, e.draftB.Y
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	return ui.Rect{
		X: r.X + dx + float32(x0)/float32(iw)*dw,
		Y: r.Y + dy + float32(y0)/float32(ih)*dh,
		W: float32(x1-x0) / float32(iw) * dw,
		H: float32(y1-y0) / float32(ih) * dh,
	}
}

func (e *editorPreview) undo() {
	if e.history.Undo() {
		e.rebuild()
	}
}

func (e *editorPreview) redo() {
	if e.history.Redo() {
		e.rebuild()
	}
}

// apply 把当前合成结果交给主程序；源图本身不动。
func (e *editorPreview) apply() {
	if e.Apply == nil || e.dragging {
		return
	}
	out, err := editor.Compose(e.src, e.history)
	if err != nil {
		return
	}
	e.Apply(out)
}

// cancel 清掉未完成的拖拽并通知主程序；不改源图。
func (e *editorPreview) cancel() {
	e.dragging = false
	e.draftA, e.draftB = image.Point{}, image.Point{}
	if e.Cancel != nil {
		e.Cancel()
	}
}
