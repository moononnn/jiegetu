package editor

import (
	"errors"
	"image"
)

// Compose 把 base 与 cursor 之前的操作合成一张新图：不改底图，按提交顺序覆盖；
// 画面取最后一条 Crop 的视口，底图拷贝与填充都裁到视口和底图边缘。
func Compose(base *image.NRGBA, h *History) (*image.NRGBA, error) {
	if base == nil || base.Bounds().Empty() {
		return nil, errors.New("editor: 底图为空")
	}
	w, height := base.Bounds().Dx(), base.Bounds().Dy()
	if w < 1 || height < 1 || w > 30000 || height > 30000 || w > 36_000_000/height {
		return nil, errors.New("editor: 底图尺寸超过编辑容量")
	}
	rowBytes := w * 4
	if base.Stride < rowBytes || len(base.Pix) < rowBytes || (len(base.Pix)-rowBytes)/base.Stride < height-1 {
		return nil, errors.New("editor: 底图像素缓冲不完整")
	}
	if h == nil {
		h = NewHistory()
	}
	view := h.View(base.Bounds()).Intersect(base.Bounds())
	if view.Empty() {
		return nil, errors.New("editor: 裁切视口为空")
	}
	out := image.NewNRGBA(image.Rect(0, 0, view.Dx(), view.Dy()))
	copyRows(out, base, view)
	for _, op := range h.ops[:h.cursor] {
		switch op := op.(type) {
		case FillRect:
			fillRect(out, op, view)
		case Line:
			if s, ok := lineShape(op); ok {
				paintStroke(out, view, s, op.Color)
			}
		case StrokeRect:
			if s, ok := strokeRectShape(op); ok {
				paintStroke(out, view, s, op.Color)
			}
		case Brush:
			paintBrush(out, view, op)
		case Arrow:
			paintArrow(out, view, op)
		case Mosaic:
			paintMosaic(out, view, op)
		case Marker:
			paintMarker(out, view, op)
		case Text:
			paintText(out, view, op)
		}
	}
	return out, nil
}

// copyRows 把 base 的 view 区域按行搬进 out，out 的原点对应 view.Min。
func copyRows(out, base *image.NRGBA, view image.Rectangle) {
	rowBytes := view.Dx() * 4
	for y := 0; y < view.Dy(); y++ {
		src := base.PixOffset(view.Min.X, view.Min.Y+y)
		dst := out.PixOffset(0, y)
		copy(out.Pix[dst:dst+rowBytes], base.Pix[src:src+rowBytes])
	}
}

// fillRect 用不透明色填满矩形与视口的交集，交集之外的像素不动。
func fillRect(out *image.NRGBA, r FillRect, view image.Rectangle) {
	b := r.Bounds().Intersect(view)
	if b.Empty() {
		return
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		row := out.PixOffset(b.Min.X-view.Min.X, y-view.Min.Y)
		for x := 0; x < b.Dx(); x++ {
			i := row + x*4
			out.Pix[i] = r.Color.R
			out.Pix[i+1] = r.Color.G
			out.Pix[i+2] = r.Color.B
			out.Pix[i+3] = 255
		}
	}
}
