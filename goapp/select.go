package main

import (
	"errors"
	"image"
	"image/png"
	"io"
	"math"
	"os"
)

// 预览绘制盒的默认尺寸（DIPs）。
const (
	previewWidth  = 640
	previewHeight = 400
)

// drawnImage 返回 iw×ih 的图在 boxW×boxH 盒内等比 contain 后的绘制矩形
// （盒内本地 DIPs）。留出的黑边不参与像素映射。
func drawnImage(iw, ih int, boxW, boxH float32) (x, y, w, h float32) {
	if iw <= 0 || ih <= 0 || boxW <= 0 || boxH <= 0 {
		return 0, 0, 0, 0
	}
	scale := math.Min(float64(boxW)/float64(iw), float64(boxH)/float64(ih))
	w = float32(scale * float64(iw))
	h = float32(scale * float64(ih))
	x = (boxW - w) / 2
	y = (boxH - h) / 2
	return x, y, w, h
}

// selectionRect 把盒内两点映射成原图像素的半开矩形：
// 端点分别四舍五入并夹紧到 [0,iw]/[0,ih]，反向拖动取 min/max。
// 两点重合（点击）返回空矩形。
func selectionRect(iw, ih int, dx, dy, dw, dh, ax, ay, bx, by float32) image.Rectangle {
	if iw <= 0 || ih <= 0 || dw <= 0 || dh <= 0 {
		return image.Rectangle{}
	}
	x0 := clampRound((ax-dx)/dw*float32(iw), iw)
	y0 := clampRound((ay-dy)/dh*float32(ih), ih)
	x1 := clampRound((bx-dx)/dw*float32(iw), iw)
	y1 := clampRound((by-dy)/dh*float32(ih), ih)
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	if x0 == x1 || y0 == y1 {
		return image.Rectangle{}
	}
	return image.Rect(x0, y0, x1, y1)
}

func clampRound(v float32, max int) int {
	n := int(math.Round(float64(v)))
	if n < 0 {
		return 0
	}
	if n > max {
		return max
	}
	return n
}

// cropImage 拷贝 sel 范围内的原始像素，不做重采样。
func cropImage(src *image.NRGBA, sel image.Rectangle) (*image.NRGBA, error) {
	if src == nil {
		return nil, errors.New("没有图像")
	}
	r := src.Bounds().Intersect(sel)
	if r.Empty() {
		return nil, errors.New("选区无效")
	}
	dst := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	for y := 0; y < r.Dy(); y++ {
		s := src.PixOffset(r.Min.X, r.Min.Y+y)
		d := y * dst.Stride
		copy(dst.Pix[d:d+r.Dx()*4], src.Pix[s:s+r.Dx()*4])
	}
	return dst, nil
}

// pngEncode 是实际编码入口；单测可替换它来统计编码次数，生产始终是 png.Encode。
var pngEncode = png.Encode

// encodePNG 写原始像素 PNG，不重采样。
func encodePNG(w io.Writer, img image.Image) error {
	return pngEncode(w, img)
}

// savePNGExclusive 用独占创建写 PNG：已存在直接报错，不覆盖；
// 编码或关闭失败时只清理本次创建的文件。
func savePNGExclusive(path string, img image.Image) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if err := encodePNG(f, img); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

// savePNGBytesExclusive 把已经编码好的 PNG 字节独占写入 path：已存在直接报错，不覆盖；
// 写入或关闭失败时只清理本次创建的文件。
func savePNGBytesExclusive(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}
