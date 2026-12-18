package gifrecord

import (
	"image"
	"image/color"
	"math"
)

// RoundMask 与宽高绑定，只计算一次四角裁切索引。
type RoundMask struct {
	width  int
	height int
	radius float64
	cuts   []int
}

// NewRoundMask 复刻旧 worker：radius = min(24, min(w,h)/30)，
// 每像素 4×4 子采样，命中率 ≥8/16 的角像素保留，其余加入裁切集合。
func NewRoundMask(width, height int) (*RoundMask, error) {
	if !validSize(width, height) {
		return nil, coded("BAD_SIZE", "GIF 圆角尺寸超出编码限制")
	}
	radius := math.Min(24, float64(min(width, height))/30)
	mask := &RoundMask{width: width, height: height, radius: radius}
	radiusSquared := radius * radius
	edge := int(math.Min(math.Ceil(radius), math.Ceil(math.Min(float64(width), float64(height))/2)))
	for y := 0; y < edge; y++ {
		for x := 0; x < edge; x++ {
			hits := 0
			for sy := 0; sy < 4; sy++ {
				for sx := 0; sx < 4; sx++ {
					dx := math.Max(0, radius-float64(x)-(float64(sx)+0.5)/4)
					dy := math.Max(0, radius-float64(y)-(float64(sy)+0.5)/4)
					if dx*dx+dy*dy <= radiusSquared {
						hits++
					}
				}
			}
			if hits >= 8 {
				continue
			}
			rows := []int{y}
			if y != height-1-y {
				rows = append(rows, height-1-y)
			}
			cols := []int{x}
			if x != width-1-x {
				cols = append(cols, width-1-x)
			}
			for _, row := range rows {
				for _, col := range cols {
					mask.cuts = append(mask.cuts, row*width+col)
				}
			}
		}
	}
	return mask, nil
}

// HasCuts 表示这帧需不需要唯一透明槽。
func (m *RoundMask) HasCuts() bool { return m != nil && len(m.cuts) > 0 }

// Radius 返回本尺寸的圆角半径（float64，和旧 worker 一致）。
func (m *RoundMask) Radius() float64 {
	if m == nil {
		return 0
	}
	return m.radius
}

// Apply 把裁切索引应用到全幅 Paletted 帧。
// 有真实 cut：复制出一份新帧并追加唯一全透明色（不改调用方调色板/像素）。
// 无 cut：直接复用输入，transparentIndex 为 -1。
func (m *RoundMask) Apply(frame *image.Paletted) (*image.Paletted, int, error) {
	if m == nil {
		return frame, -1, nil
	}
	if frame == nil || frame.Bounds() != image.Rect(0, 0, m.width, m.height) {
		return nil, -1, coded("BAD_FRAME", "圆角帧尺寸与遮罩不一致")
	}
	if !m.HasCuts() {
		return frame, -1, nil // 像素和调色板仍由 Encoder 校验。
	}
	if len(frame.Palette) > 255 {
		return nil, -1, coded("BAD_PALETTE", "圆角模式量化器需为透明槽预留位置（最多 255 色）")
	}
	pix, palette, _, existingTransparent, err := extractFrame(frame, m.width, m.height)
	if err != nil {
		return nil, -1, err
	}
	if existingTransparent >= 0 {
		return nil, -1, coded("BAD_PALETTE", "圆角输入须全不透明")
	}
	transparentIndex := len(palette)
	palette = append(palette, color.RGBA{})
	for _, position := range m.cuts {
		pix[position] = byte(transparentIndex)
	}
	out := &image.Paletted{Pix: pix, Stride: m.width, Rect: frame.Rect, Palette: palette}
	return out, transparentIndex, nil
}
