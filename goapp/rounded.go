package main

import (
	"image"
	"math"
)

func prepareScreenshot(src *image.NRGBA, sel image.Rectangle, rounded bool) (*image.NRGBA, error) {
	img, err := cropImage(src, sel)
	if err == nil && rounded {
		applyScreenshotCorners(img)
	}
	return img, err
}

// applyScreenshotCorners 仅修改新裁切的像素副本，复刻 core/rounded-screenshot.cjs 的圆角覆盖：
// 半径 min(24, 短边/30)，每像素 4×4 子采样，只采四角并镜像，
// 中心行列重合时不重复乘。Go NRGBA 为非预乘，只乘 Alpha；
// 结果 A=0 时清空 RGB，与旧版 PNG 的透明黑语义对齐。
func applyScreenshotCorners(dst *image.NRGBA) {
	w, h := dst.Rect.Dx(), dst.Rect.Dy()

	radius := math.Min(24, math.Min(float64(w), float64(h))/30)
	radiusSquared := radius * radius
	edge := int(math.Ceil(radius))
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
			if hits == 16 {
				continue
			}
			rows := []int{y}
			if y != h-1-y {
				rows = append(rows, h-1-y)
			}
			cols := []int{x}
			if x != w-1-x {
				cols = append(cols, w-1-x)
			}
			for _, row := range rows {
				for _, col := range cols {
					i := dst.PixOffset(col, row)
					alpha := (int(dst.Pix[i+3])*hits + 8) / 16
					if alpha == 0 {
						dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = 0, 0, 0, 0
						continue
					}
					dst.Pix[i+3] = uint8(alpha)
				}
			}
		}
	}
}
