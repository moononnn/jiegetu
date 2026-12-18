// Package editor 移植旧版 renderer/image-editor.js 的批注编辑核心：整数物理像素的
// 不透明填充矩形、圆头线段与空心矩形、自由手绘、箭头、马赛克、半透明马克笔与
// 字形合成，以及裁切视口。只覆盖旧版连续坐标的整数子集，不声称与 Skia 逐像素
// 一致；裁切工具、UI、OCR 与字体解析不在本包内。
package editor

import "image"

// Point 是源图像上的整数物理像素坐标。
type Point struct {
	X, Y int
}

// Color 是不透明颜色；填充按不透明覆盖，描边按子采样覆盖率做 Over 混合。
type Color struct {
	R, G, B uint8
}

// FillRect 是一次不透明填充矩形：从 A 拖到 B，方向无关，逆拖得到同一矩形。
type FillRect struct {
	A, B  Point
	Color Color
}

// Bounds 返回归一化后的半开矩形，对应旧版 fillRect(min.x, min.y, |dx|, |dy|)。
func (r FillRect) Bounds() image.Rectangle {
	x0, x1 := r.A.X, r.B.X
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	y0, y1 := r.A.Y, r.B.Y
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	return image.Rect(x0, y0, x1, y1)
}

// Line 是一条圆头线段：从 A 到 B，笔宽 Width（原图像素），颜色不透明。
// 对应旧版 line 的 stroke：lineCap/lineJoin 都是 round。
type Line struct {
	A, B  Point
	Width int
	Color Color
}

// StrokeRect 是一个空心矩形：从 A 拖到 B，圆角连接、笔宽 Width（原图像素）。
// 对应旧版 rect（fill=false）的 strokeRect。
type StrokeRect struct {
	A, B  Point
	Width int
	Color Color
}

// Bounds 返回归一化后的半开矩形（A/B 方向无关）。
func (r StrokeRect) Bounds() image.Rectangle {
	x0, x1 := r.A.X, r.B.X
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	y0, y1 := r.A.Y, r.B.Y
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	return image.Rect(x0, y0, x1, y1)
}

// Crop 把画面裁成源图像上的整数矩形（半开，绝对坐标）。
type Crop struct {
	Rect image.Rectangle
}

// Op 是历史中的一条操作，只允许本包定义的类型。
type Op interface {
	editorOp()
}

func (FillRect) editorOp()   {}
func (StrokeRect) editorOp() {}
func (Line) editorOp()       {}
func (Crop) editorOp()       {}
func (Brush) editorOp()      {}
func (Arrow) editorOp()      {}
func (Mosaic) editorOp()     {}
func (Marker) editorOp()     {}
func (Text) editorOp()       {}

// History 独立保存操作序列与 cursor：提交时截断 redo，撤销/重做只移动 cursor，
// 不接触底图像素。groupOf/groups/open 支撑 BeginGroup/EndGroup 的成组撤销。
type History struct {
	ops     []Op
	cursor  int
	groupOf []int
	groups  []groupSpan
	open    []int
}

// NewHistory 建立空历史。
func NewHistory() *History { return &History{} }

// Commit 追加一条操作，并截断 cursor 之后的 redo 分支。打开的组会给新操作打上
// 组标记；Text 的字形位图按值复制，指针型操作也一律存值快照。
func (h *History) Commit(op Op) {
	switch value := op.(type) {
	case FillRect, StrokeRect, Line, Crop, Arrow, Mosaic:
	case Brush:
		op = value.clone()
	case Marker:
		op = value.clone()
	case Text:
		op = value.clone()
	case *FillRect:
		if value == nil {
			return
		}
		op = *value
	case *StrokeRect:
		if value == nil {
			return
		}
		op = *value
	case *Line:
		if value == nil {
			return
		}
		op = *value
	case *Crop:
		if value == nil {
			return
		}
		op = *value
	case *Brush:
		if value == nil {
			return
		}
		op = value.clone()
	case *Arrow:
		if value == nil {
			return
		}
		op = *value
	case *Mosaic:
		if value == nil {
			return
		}
		op = *value
	case *Marker:
		if value == nil {
			return
		}
		op = value.clone()
	case *Text:
		if value == nil {
			return
		}
		op = value.clone()
	default:
		return
	}
	h.truncateRedo()
	gid := -1
	if n := len(h.open); n > 0 {
		gid = h.open[n-1]
	}
	h.groupOf = append(h.groupOf, gid)
	h.ops = append(h.ops, op)
	h.cursor++
	for _, id := range h.open {
		h.groups[id].end = h.cursor
	}
}

// Undo 回退一条操作；若它属于某个组则整组回退。已在最初位置时返回 false。
func (h *History) Undo() bool {
	if h.cursor == 0 {
		return false
	}
	if gid := h.outermostGroup(h.cursor - 1); gid >= 0 && h.groups[gid].start < h.cursor {
		h.cursor = h.groups[gid].start
		return true
	}
	h.cursor--
	return true
}

// Redo 重做一条操作；若它属于某个组则整组重做。已在最新位置时返回 false。
func (h *History) Redo() bool {
	if h.cursor >= len(h.ops) {
		return false
	}
	if gid := h.outermostGroup(h.cursor); gid >= 0 && h.groups[gid].end > h.cursor {
		h.cursor = h.groups[gid].end
		return true
	}
	h.cursor++
	return true
}

// CanUndo 报告是否还能撤销。
func (h *History) CanUndo() bool { return h.cursor > 0 }

// CanRedo 报告是否还能重做。
func (h *History) CanRedo() bool { return h.cursor < len(h.ops) }

// View 返回 cursor 之前最后一条 Crop 的矩形；没有裁切时就是 base。
func (h *History) View(base image.Rectangle) image.Rectangle {
	for i := h.cursor - 1; i >= 0; i-- {
		if c, ok := h.ops[i].(Crop); ok {
			return c.Rect
		}
	}
	return base
}
