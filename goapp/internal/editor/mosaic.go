package editor

import (
	"image"
	"math"
)

// Mosaic 把矩形区域按 Grain x Grain 的块做平均色填充：每块取块内现有像素的
// R/G/B/A 平均值（四舍五入到整数），再填回块内所有像素。块从区域原点开始
// 铺，最后一行/列按区域边界裁齐，边界像素不外溢、也不读区域外的像素。
// Grain 小于 1 或区域为空时无操作。
type Mosaic struct {
	A, B  Point
	Grain int
}

// Bounds 返回归一化后的半开矩形（A/B 方向无关）。
func (m Mosaic) Bounds() image.Rectangle {
	x0, x1 := m.A.X, m.B.X
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	y0, y1 := m.A.Y, m.B.Y
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	return image.Rect(x0, y0, x1, y1)
}

// paintMosaic 把 Mosaic 画进 out 的 view 区域，视口外不写。块起点按区域原点
// 对齐，只枚举与视口相交的块，最后一块按区域边界裁齐。
func paintMosaic(out *image.NRGBA, view image.Rectangle, m Mosaic) {
	if m.Grain < 1 {
		return
	}
	region := m.Bounds()
	if region.Empty() {
		return
	}
	clip := region.Intersect(view)
	if clip.Empty() {
		return
	}
	g := m.Grain
	xStart := firstBlockStart(region.Min.X, clip.Min.X, g)
	yStart := firstBlockStart(region.Min.Y, clip.Min.Y, g)
	for by := yStart; by < clip.Max.Y; {
		y1 := by + g
		if y1 > region.Max.Y {
			y1 = region.Max.Y
		}
		for bx := xStart; bx < clip.Max.X; {
			x1 := bx + g
			if x1 > region.Max.X {
				x1 = region.Max.X
			}
			block := image.Rect(bx, by, x1, y1).Intersect(view)
			if !block.Empty() {
				avg := averageBlock(out, view, block)
				fillBlock(out, view, block, avg)
			}
			if bx > math.MaxInt-g {
				break
			}
			bx += g
		}
		if by > math.MaxInt-g {
			break
		}
		by += g
	}
}

// firstBlockStart 返回第一块可能与 [low,+inf) 相交的块起点：块起点都是
// origin+k*g。极端坐标（|origin| 或 g 超过 2^40）退回 low，放弃对齐，避免
// 加法溢出；此时只影响远超画面尺寸的块划分，画面内像素仍不越界。
func firstBlockStart(origin, low, g int) int {
	if origin >= low {
		return origin
	}
	if origin < -(1<<40) || g > 1<<40 {
		return low
	}
	k := (low - origin - 1) / g
	return origin + k*g
}

// avgColor 是马赛克的块平均色，含 alpha（Color 只有不透明三通道）。
type avgColor struct {
	R, G, B, A uint8
}

// averageBlock 求 block 内像素 R/G/B/A 的平均值，四舍五入。
func averageBlock(out *image.NRGBA, view image.Rectangle, block image.Rectangle) avgColor {
	var sr, sg, sb, sa uint64
	for y := block.Min.Y; y < block.Max.Y; y++ {
		i := out.PixOffset(block.Min.X-view.Min.X, y-view.Min.Y)
		for x := 0; x < block.Dx(); x++ {
			sr += uint64(out.Pix[i])
			sg += uint64(out.Pix[i+1])
			sb += uint64(out.Pix[i+2])
			sa += uint64(out.Pix[i+3])
			i += 4
		}
	}
	n := uint64(block.Dx() * block.Dy())
	return avgColor{
		R: uint8((sr + n/2) / n),
		G: uint8((sg + n/2) / n),
		B: uint8((sb + n/2) / n),
		A: uint8((sa + n/2) / n),
	}
}

// fillBlock 用 avg 填满 block，alpha 用 avg.A（不强制不透明）。
func fillBlock(out *image.NRGBA, view image.Rectangle, block image.Rectangle, avg avgColor) {
	for y := block.Min.Y; y < block.Max.Y; y++ {
		i := out.PixOffset(block.Min.X-view.Min.X, y-view.Min.Y)
		for x := 0; x < block.Dx(); x++ {
			out.Pix[i] = avg.R
			out.Pix[i+1] = avg.G
			out.Pix[i+2] = avg.B
			out.Pix[i+3] = avg.A
			i += 4
		}
	}
}
