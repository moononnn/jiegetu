package editor

import (
	"image"
	"math"
)

// Arrow 是直线加实心箭头：A 到 B 的杆身与 B 端的三角箭头，一次填充成一个
// 多边形（对应旧版 arrow 的单个填充路径，杆身不外露、尖端不被杆身穿出）。
// 宽度 Width 与颜色 Color 可配；几何取旧版口径：箭头长 min(杆长*0.55,
// max(14, Width*3.2))，杆半宽 min(Width/2, 杆长*0.12)，箭头半宽
// max(杆半宽, min(Width*1.5, 箭头长/2))。杆长小于 0.5 时退化为 A 处半径
// Width/2 的圆盘。Width 小于 1 或无方向时无操作。像素按中心是否落在多边形内
// 判定，不透明覆盖。
type Arrow struct {
	A, B  Point
	Width int
	Color Color
}

// arrowPolygon 按旧版口径算出箭头的 7 个顶点（顺时针）。
func arrowPolygon(a Arrow) [7][2]float64 {
	ax, ay := float64(a.A.X), float64(a.A.Y)
	bx, by := float64(a.B.X), float64(a.B.Y)
	dx, dy := bx-ax, by-ay
	length := math.Hypot(dx, dy)
	ux, uy := dx/length, dy/length
	nx, ny := -uy, ux
	head := math.Min(length*0.55, math.Max(14, float64(a.Width)*3.2))
	halfShaft := math.Min(float64(a.Width)/2, length*0.12)
	halfHead := math.Max(halfShaft, math.Min(float64(a.Width)*1.5, head*0.5))
	x, y := bx-ux*head, by-uy*head
	return [7][2]float64{
		{ax + nx*halfShaft, ay + ny*halfShaft},
		{x + nx*halfShaft, y + ny*halfShaft},
		{x + nx*halfHead, y + ny*halfHead},
		{bx, by},
		{x - nx*halfHead, y - ny*halfHead},
		{x - nx*halfShaft, y - ny*halfShaft},
		{ax - nx*halfShaft, ay - ny*halfShaft},
	}
}

// paintArrow 把 Arrow 画进 out 的 view 区域，视口外不写。
func paintArrow(out *image.NRGBA, view image.Rectangle, a Arrow) {
	if a.Width < 1 {
		return
	}
	ax, ay := float64(a.A.X), float64(a.A.Y)
	bx, by := float64(a.B.X), float64(a.B.Y)
	if math.Hypot(bx-ax, by-ay) < 0.5 {
		// 无方向：退化为 A 处圆盘。
		paintPolyline(out, view, polylineShape{pts: []Point{a.A}, r: float64(a.Width) / 2}, a.Color, 255, false)
		return
	}
	poly := arrowPolygon(a)
	bbox := polygonBounds(poly).Intersect(view)
	if bbox.Empty() {
		return
	}
	for y := bbox.Min.Y; y < bbox.Max.Y; y++ {
		for x := bbox.Min.X; x < bbox.Max.X; x++ {
			if pointInPolygon(float64(x), float64(y), poly) {
				i := out.PixOffset(x-view.Min.X, y-view.Min.Y)
				out.Pix[i] = a.Color.R
				out.Pix[i+1] = a.Color.G
				out.Pix[i+2] = a.Color.B
				out.Pix[i+3] = 255
			}
		}
	}
}

// polygonBounds 返回顶点保守整数定界（可越界）。
func polygonBounds(poly [7][2]float64) image.Rectangle {
	x0, y0 := poly[0][0], poly[0][1]
	x1, y1 := x0, y0
	for _, v := range poly[1:] {
		if v[0] < x0 {
			x0 = v[0]
		}
		if v[0] > x1 {
			x1 = v[0]
		}
		if v[1] < y0 {
			y0 = v[1]
		}
		if v[1] > y1 {
			y1 = v[1]
		}
	}
	return image.Rect(int(math.Floor(x0)), int(math.Floor(y0)),
		int(math.Ceil(x1))+1, int(math.Ceil(y1))+1)
}

// pointInPolygon 用射线法（even-odd）判定连续点是否落在多边形内，边界按
// 固定规则处理，结果确定。
func pointInPolygon(px, py float64, poly [7][2]float64) bool {
	inside := false
	n := len(poly)
	for i, j := 0, n-1; i < n; j, i = i, i+1 {
		xi, yi := poly[i][0], poly[i][1]
		xj, yj := poly[j][0], poly[j][1]
		if (yi > py) != (yj > py) {
			if px < (xj-xi)*(py-yi)/(yj-yi)+xi {
				inside = !inside
			}
		}
	}
	return inside
}
