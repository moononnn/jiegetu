package scroll

import (
	"errors"
	"image"
)

const (
	maxLongPixels = 32_000_000
	maxLongHeight = 30_000
)

// exposedRows keeps only the newly exposed rows. Positive movement reveals the
// bottom of the new frame; negative movement reveals the top.
func exposedRows(src *image.NRGBA, shift int) (*image.NRGBA, error) {
	if src == nil || src.Rect.Empty() || shift == 0 || shift >= src.Rect.Dy() || shift <= -src.Rect.Dy() {
		return nil, errors.New("无效拼接位移")
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	if w <= 0 || h <= 0 || w > maxFramePixels/h || !completeRows(src, w, h) {
		return nil, errors.New("无效采集帧")
	}
	start, newHeight := 0, -shift
	if shift > 0 {
		start, newHeight = h-shift, shift
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, newHeight))
	copyRows(dst, 0, src, start, newHeight)
	return dst, nil
}

// composeRows preserves order and source pixels. Check the complete budget and
// all parts before allocating the output; no partial image escapes on failure.
func composeRows(parts []*image.NRGBA, width int) (*image.NRGBA, error) {
	if width <= 0 || len(parts) == 0 {
		return nil, errors.New("无效图像片段")
	}
	var height int
	for _, p := range parts {
		if p == nil || p.Rect.Empty() || p.Rect.Dx() != width || p.Rect.Dy() <= 0 {
			return nil, errors.New("无效图像片段")
		}
		h := p.Rect.Dy()
		if h > maxLongHeight-height || h+height > maxLongPixels/width {
			return nil, errors.New("长图已达到尺寸上限")
		}
		if !completeRows(p, width, h) {
			return nil, errors.New("无效图像片段")
		}
		height += h
	}
	out := image.NewNRGBA(image.Rect(0, 0, width, height))
	y := 0
	for _, p := range parts {
		h := p.Rect.Dy()
		copyRows(out, y, p, 0, h)
		y += h
	}
	return out, nil
}

// Input dimensions have already been checked against the frame/output budget.
func completeRows(img *image.NRGBA, w, h int) bool {
	row := w * 4
	return img.Stride >= row && len(img.Pix) >= row && (len(img.Pix)-row)/img.Stride >= h-1
}

func copyRows(dst *image.NRGBA, destY int, src *image.NRGBA, sourceY, height int) {
	rowBytes := dst.Rect.Dx() * 4
	for y := 0; y < height; y++ {
		s, d := (sourceY+y)*src.Stride, (destY+y)*dst.Stride
		copy(dst.Pix[d:d+rowBytes], src.Pix[s:s+rowBytes])
	}
}
