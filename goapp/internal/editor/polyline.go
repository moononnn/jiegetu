package editor

import (
	"image"
	"math"
)

// polylineShape 是折线的圆头笔形：折线各段与两端点圆盘（半径 r）的并集，
// 对应旧版 lineCap/lineJoin 都是 round 的 stroke。判定用连续坐标，像素取中心。
type polylineShape struct {
	pts []Point
	r   float64
}

// inside 报告连续坐标 (x,y) 是否落在笔形内（到折线的最近点距离不超过 r）。
func (p polylineShape) inside(x, y float64) bool {
	if len(p.pts) == 0 {
		return false
	}
	r2 := p.r * p.r
	if len(p.pts) == 1 {
		dx := x - float64(p.pts[0].X)
		dy := y - float64(p.pts[0].Y)
		return dx*dx+dy*dy <= r2
	}
	for i := 1; i < len(p.pts); i++ {
		if dist2ToSegment(x, y, float64(p.pts[i-1].X), float64(p.pts[i-1].Y),
			float64(p.pts[i].X), float64(p.pts[i].Y)) <= r2 {
			return true
		}
	}
	return false
}

// dist2ToSegment 是点 (px,py) 到线段 (ax,ay)-(bx,by) 的距离平方。
func dist2ToSegment(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	l2 := dx*dx + dy*dy
	t := 0.0
	if l2 > 0 {
		t = ((px-ax)*dx + (py-ay)*dy) / l2
		if t < 0 {
			t = 0
		} else if t > 1 {
			t = 1
		}
	}
	qx, qy := ax+t*dx, ay+t*dy
	return (px-qx)*(px-qx) + (py-qy)*(py-qy)
}

// bounds 返回笔形在图像坐标下的保守定界（可越界，裁切由绘制函数做）。
func (p polylineShape) bounds() image.Rectangle {
	if len(p.pts) == 0 {
		return image.Rectangle{}
	}
	x0, x1 := p.pts[0].X, p.pts[0].X
	y0, y1 := p.pts[0].Y, p.pts[0].Y
	for _, q := range p.pts[1:] {
		if q.X < x0 {
			x0 = q.X
		}
		if q.X > x1 {
			x1 = q.X
		}
		if q.Y < y0 {
			y0 = q.Y
		}
		if q.Y > y1 {
			y1 = q.Y
		}
	}
	return image.Rect(int(math.Floor(float64(x0)-p.r)), int(math.Floor(float64(y0)-p.r)),
		int(math.Ceil(float64(x1)+p.r))+1, int(math.Ceil(float64(y1)+p.r))+1)
}

// paintPolyline 把圆头折线画进 out 的 view 区域。aa 为真时用固定 4x4 子采样
// 覆盖率做半透明边缘，否则按像素中心是否落在笔形内做硬边缘；两种模式都对每个
// 像素只混合一次，折线自我重叠不会叠深。alpha 为 0 或没有采样点时无操作。
func paintPolyline(out *image.NRGBA, view image.Rectangle, shape polylineShape, c Color, alpha uint8, aa bool) {
	if alpha == 0 || len(shape.pts) == 0 {
		return
	}
	bbox := shape.bounds().Intersect(view)
	if bbox.Empty() {
		return
	}
	step := 1.0 / strokeSamples
	total := float64(strokeSamples * strokeSamples)
	for y := bbox.Min.Y; y < bbox.Max.Y; y++ {
		for x := bbox.Min.X; x < bbox.Max.X; x++ {
			cov := 0.0
			if aa {
				hit := 0
				for sy := 0; sy < strokeSamples; sy++ {
					py := float64(y) + (float64(sy)+0.5)*step
					for sx := 0; sx < strokeSamples; sx++ {
						if shape.inside(float64(x)+(float64(sx)+0.5)*step, py) {
							hit++
						}
					}
				}
				cov = float64(hit) / total
			} else if shape.inside(float64(x), float64(y)) {
				cov = 1
			}
			if cov > 0 {
				blendCoverage(out, view, x, y, c, alpha, cov)
			}
		}
	}
}

// blendCoverage 把颜色 c 以 alpha*cov 的源透明度按 Over 混进 out 的 (x,y)。
// 输入输出都是 NRGBA 直通alpha；调用方保证 (x,y) 在 view 内。
func blendCoverage(out *image.NRGBA, view image.Rectangle, x, y int, c Color, alpha uint8, cov float64) {
	if cov <= 0 || alpha == 0 {
		return
	}
	i := out.PixOffset(x-view.Min.X, y-view.Min.Y)
	da := float64(out.Pix[i+3]) / 255
	dr := float64(out.Pix[i]) / 255 * da
	dg := float64(out.Pix[i+1]) / 255 * da
	db := float64(out.Pix[i+2]) / 255 * da
	sa := float64(alpha) / 255 * cov
	sr := float64(c.R) / 255 * sa
	sg := float64(c.G) / 255 * sa
	sb := float64(c.B) / 255 * sa
	oa := sa + da*(1-sa)
	if oa <= 0 {
		out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = 0, 0, 0, 0
		return
	}
	out.Pix[i] = uint8(math.Round((sr + dr*(1-sa)) / oa * 255))
	out.Pix[i+1] = uint8(math.Round((sg + dg*(1-sa)) / oa * 255))
	out.Pix[i+2] = uint8(math.Round((sb + db*(1-sa)) / oa * 255))
	out.Pix[i+3] = uint8(math.Round(oa * 255))
}
