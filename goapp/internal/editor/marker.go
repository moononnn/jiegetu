package editor

import "image"

// Marker 是半透明粗笔折线：几何与 Brush 相同（圆头圆角），但每个像素只按
// Alpha 混合一次，同一笔内重复经过同一像素不会叠深（旧版整条笔迹只 stroke
// 一次、globalAlpha 固定，这里把该行为固化为逐像素单次混合）。
// Alpha 为 0..255 的源透明度；Alpha 为 0、Width 小于 1 或没有采样点时无操作。
type Marker struct {
	Points    []Point
	Width     int
	Color     Color
	Alpha     uint8
	AntiAlias bool
}

// clone 复制采样点切片，保证提交后调用方改动不影响历史。
func (m Marker) clone() Marker {
	m.Points = append([]Point(nil), m.Points...)
	return m
}

// paintMarker 把 Marker 画进 out 的 view 区域，视口外不写。
func paintMarker(out *image.NRGBA, view image.Rectangle, m Marker) {
	if m.Width < 1 || len(m.Points) == 0 {
		return
	}
	shape := polylineShape{pts: m.Points, r: float64(m.Width) / 2}
	paintPolyline(out, view, shape, m.Color, m.Alpha, m.AntiAlias)
}
