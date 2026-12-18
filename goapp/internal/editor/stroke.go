package editor

import (
	"image"
	"math"
)

// strokeShape 是一个待描边的形状：inside 报告连续坐标是否落在笔宽内，
// bounds 给出图像坐标下的定界（可越界，裁切在 paintStroke 里做）。
type strokeShape interface {
	inside(x, y float64) bool
	bounds() image.Rectangle
}

// rowRange 由线条实现：xrange 返回像素行 [y,y+1) 内可能有着色的像素 x 区间
// [px0,px1)。区间把线段在 [y-r,y+1+r] 上的 t 投影到 x±r 后保守取整；
// 行外返回 false。它只是参考遍历的保守子集，覆盖率判定仍走 inside。
type rowRange interface {
	xrange(y int) (px0, px1 int, ok bool)
}

// hole 由空心矩形实现：holeRect 返回完全落在内孔里、可整段跳过的像素矩形（含端点）。
type hole interface {
	holeRect() (x0, y0, x1, y1 int, ok bool)
}

// capsule 是线段的圆头笔形：线段 A-B 与半径 r 的圆盘的 Minkowski 和，
// 对应旧版 ctx.lineCap='round' 的 stroke。
type capsule struct {
	ax, ay, bx, by, r float64
}

func (c capsule) inside(x, y float64) bool {
	dx, dy := c.bx-c.ax, c.by-c.ay
	l2 := dx*dx + dy*dy
	t := 0.0
	if l2 > 0 {
		t = ((x-c.ax)*dx + (y-c.ay)*dy) / l2
		if t < 0 {
			t = 0
		} else if t > 1 {
			t = 1
		}
	}
	px, py := c.ax+t*dx, c.ay+t*dy
	return (x-px)*(x-px)+(y-py)*(y-py) <= c.r*c.r
}

func (c capsule) bounds() image.Rectangle {
	x0, x1 := c.ax, c.bx
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	y0, y1 := c.ay, c.by
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	return image.Rect(int(math.Floor(x0-c.r)), int(math.Floor(y0-c.r)),
		int(math.Ceil(x1+c.r)), int(math.Ceil(y1+c.r)))
}

// xrange 见 rowRange：对像素行 [y,y+1) 取 [y-r,y+1+r] 的 t 区间，
// 投影到线段 x 后向两侧各放 r，再保守取整。
func (c capsule) xrange(y int) (int, int, bool) {
	yLo := float64(y) - c.r
	yHi := float64(y+1) + c.r
	dx := c.bx - c.ax
	dy := c.by - c.ay
	var t0, t1 float64
	if dy == 0 {
		if c.ay < yLo || c.ay > yHi {
			return 0, 0, false
		}
		t0, t1 = 0, 1
	} else {
		t0 = (yLo - c.ay) / dy
		t1 = (yHi - c.ay) / dy
		if t0 > t1 {
			t0, t1 = t1, t0
		}
		if t0 < 0 {
			t0 = 0
		}
		if t1 > 1 {
			t1 = 1
		}
		if t0 > t1 {
			return 0, 0, false
		}
	}
	xa := c.ax + t0*dx
	xb := c.ax + t1*dx
	if xa > xb {
		xa, xb = xb, xa
	}
	return int(math.Floor(xa - c.r)), int(math.Ceil(xb + c.r)), true
}

// rectStroke 是空心矩形笔形：矩形边界与半径 r 的圆盘的 Minkowski 和，
// 外侧圆角、内侧直角，对应旧版 ctx.lineJoin='round' 的 strokeRect。
type rectStroke struct {
	x0, y0, x1, y1, r float64
}

func (s rectStroke) inside(x, y float64) bool {
	var d float64
	if x >= s.x0 && x <= s.x1 && y >= s.y0 && y <= s.y1 {
		d = math.Min(math.Min(x-s.x0, s.x1-x), math.Min(y-s.y0, s.y1-y))
	} else {
		dx := math.Max(math.Max(s.x0-x, 0), x-s.x1)
		dy := math.Max(math.Max(s.y0-y, 0), y-s.y1)
		d = math.Hypot(dx, dy)
	}
	return d <= s.r
}

func (s rectStroke) bounds() image.Rectangle {
	return image.Rect(int(math.Floor(s.x0-s.r)), int(math.Floor(s.y0-s.r)),
		int(math.Ceil(s.x1+s.r)), int(math.Ceil(s.y1+s.r)))
}

// holeRect 见 hole：内孔是 (x0+r,x1-r)×(y0+r,y1-r)，整格落在里面的像素才跳过。
func (s rectStroke) holeRect() (int, int, int, int, bool) {
	x0 := int(math.Ceil(s.x0 + s.r))
	y0 := int(math.Ceil(s.y0 + s.r))
	x1 := int(math.Floor(s.x1-s.r)) - 1
	y1 := int(math.Floor(s.y1-s.r)) - 1
	if x0 > x1 || y0 > y1 {
		return 0, 0, 0, 0, false
	}
	return x0, y0, x1, y1, true
}

// strokeSamples 是每个像素的子采样数：简单定界子采样，不与 Skia 逐像素对齐。
const strokeSamples = 4

// paintStroke 用子采样覆盖率把 shape 描到 out 的 view 区域内，半开裁到 view 边缘。
// 线条按行用 xrange 缩到笔迹附近；空心矩形跳过完全在内孔里的像素。两者都只跳过
// 覆盖率必为 0 的像素，判定方式不变，输出与参考遍历逐字节一致。
func paintStroke(out *image.NRGBA, view image.Rectangle, shape strokeShape, c Color) {
	bbox := shape.bounds().Intersect(view)
	if bbox.Empty() {
		return
	}
	step := 1.0 / strokeSamples
	total := float64(strokeSamples * strokeSamples)
	rows, hasRows := shape.(rowRange)
	var hx0, hy0, hx1, hy1 int
	hasHole := false
	if h, ok := shape.(hole); ok {
		hx0, hy0, hx1, hy1, hasHole = h.holeRect()
	}
	for y := bbox.Min.Y; y < bbox.Max.Y; y++ {
		x0, x1 := bbox.Min.X, bbox.Max.X
		if hasRows {
			px0, px1, ok := rows.xrange(y)
			if !ok {
				continue
			}
			if px0 > x0 {
				x0 = px0
			}
			if px1 < x1 {
				x1 = px1
			}
		}
		for x := x0; x < x1; x++ {
			if hasHole && x >= hx0 && x <= hx1 && y >= hy0 && y <= hy1 {
				continue
			}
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

// blendStroke 按覆盖率把不透明色 c 以 Over 方式混进 out 的 (x,y)（图像坐标）。
func blendStroke(out *image.NRGBA, view image.Rectangle, x, y int, c Color, cov float64) {
	blendCoverage(out, view, x, y, c, 255, cov)
}

// lineShape 把 Line 转成圆头笔形；笔宽小于 1 时返回 false（旧版最小笔宽为 1）。
func lineShape(l Line) (capsule, bool) {
	if l.Width < 1 {
		return capsule{}, false
	}
	return capsule{
		ax: float64(l.A.X), ay: float64(l.A.Y),
		bx: float64(l.B.X), by: float64(l.B.Y),
		r: float64(l.Width) / 2,
	}, true
}

// strokeRectShape 把 StrokeRect 转成空心矩形笔形；笔宽小于 1 时返回 false。
func strokeRectShape(r StrokeRect) (rectStroke, bool) {
	if r.Width < 1 {
		return rectStroke{}, false
	}
	b := r.Bounds()
	return rectStroke{
		x0: float64(b.Min.X), y0: float64(b.Min.Y),
		x1: float64(b.Max.X), y1: float64(b.Max.Y),
		r: float64(r.Width) / 2,
	}, true
}
