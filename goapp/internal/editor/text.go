package editor

import "image"

// Text 把调用方已栅格化的 RGBA 字形位图合成到图像上：At 是字形左上角在图像
// 坐标中的位置，按字形自身的 alpha 做 Over 混合，超界部分裁掉，不越界写。
// 本包不解析字体，字形由来路负责。Glyph 为 nil 或像素缓冲不完整时无操作。
type Text struct {
	At    Point
	Glyph *image.NRGBA
}

// clone 复制字形位图，保证提交后调用方改动不会影响历史。
func (t Text) clone() Text {
	if t.Glyph == nil {
		return t
	}
	g := *t.Glyph
	g.Pix = append([]uint8(nil), t.Glyph.Pix...)
	t.Glyph = &g
	return t
}

// paintText 把 Text 画进 out 的 view 区域，视口外不写。
func paintText(out *image.NRGBA, view image.Rectangle, t Text) {
	if t.Glyph == nil || !nrgbaComplete(t.Glyph) {
		return
	}
	gb := t.Glyph.Bounds()
	if gb.Empty() {
		return
	}
	dst := image.Rect(t.At.X, t.At.Y, t.At.X+gb.Dx(), t.At.Y+gb.Dy()).Intersect(view)
	if dst.Empty() {
		return
	}
	for y := dst.Min.Y; y < dst.Max.Y; y++ {
		gy := y - t.At.Y + gb.Min.Y
		for x := dst.Min.X; x < dst.Max.X; x++ {
			gx := x - t.At.X + gb.Min.X
			i := t.Glyph.PixOffset(gx, gy)
			alpha := t.Glyph.Pix[i+3]
			if alpha == 0 {
				continue
			}
			c := Color{R: t.Glyph.Pix[i], G: t.Glyph.Pix[i+1], B: t.Glyph.Pix[i+2]}
			blendCoverage(out, view, x, y, c, alpha, 1)
		}
	}
}

// nrgbaComplete 检查 NRGBA 的像素缓冲是否覆盖整个 Bounds（防御调用方给半截缓冲）。
func nrgbaComplete(img *image.NRGBA) bool {
	b := img.Bounds()
	if b.Empty() {
		return false
	}
	rowBytes := b.Dx() * 4
	if img.Stride < rowBytes {
		return false
	}
	last := img.PixOffset(b.Max.X-1, b.Max.Y-1)
	return last >= 0 && last+3 < len(img.Pix)
}
