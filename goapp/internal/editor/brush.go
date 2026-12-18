package editor

import "image"

// Brush 是一条自由手绘折线：Points 是整数像素采样点，Width 是原图像素笔宽，
// Color 不透明。圆头笔帽与圆角连接，逐像素覆盖：像素中心到折线的最近距离
// 不超过 Width/2 即被覆盖。AntiAlias 为真时改用固定 4x4 子采样覆盖率做边缘，
// 采样点固定，结果确定。Width 小于 1 或没有采样点时无操作。
type Brush struct {
	Points    []Point
	Width     int
	Color     Color
	AntiAlias bool
}

// clone 复制采样点切片，保证提交后调用方改动不影响历史。
func (b Brush) clone() Brush {
	b.Points = append([]Point(nil), b.Points...)
	return b
}

// paintBrush 把 Brush 画进 out 的 view 区域，视口外不写。
func paintBrush(out *image.NRGBA, view image.Rectangle, b Brush) {
	if b.Width < 1 || len(b.Points) == 0 {
		return
	}
	shape := polylineShape{pts: b.Points, r: float64(b.Width) / 2}
	paintPolyline(out, view, shape, b.Color, 255, b.AntiAlias)
}
