// Package scroll contains pixel processing for scrolling screenshots.
package scroll

import (
	"errors"
	"image"
)

const (
	columns        = 48
	maxFramePixels = 16_000_000
)

// frameFingerprint matches core/scroll.mjs: each row retains its own y position,
// interior contrast samples, and edge samples for separating fixed background.
type frameFingerprint struct {
	width, height                int
	rows, ranges, detail         []byte
	background, backgroundDetail []byte
}

func fingerprint(frame *image.NRGBA) (frameFingerprint, error) {
	if frame == nil || frame.Rect.Empty() || frame.Rect.Dx() < 16 || frame.Rect.Dy() < 48 {
		return frameFingerprint{}, errors.New("选区至少需要 16 × 48 像素")
	}
	w, h := frame.Rect.Dx(), frame.Rect.Dy()
	if w > maxFramePixels/h {
		return frameFingerprint{}, errors.New("长截图采集帧超出像素上限")
	}
	rowBytes := w * 4
	if frame.Stride < rowBytes || len(frame.Pix) < rowBytes || (len(frame.Pix)-rowBytes)/frame.Stride < h-1 {
		return frameFingerprint{}, errors.New("长截图采集帧像素不完整")
	}
	out := frameFingerprint{
		width: w, height: h,
		rows: make([]byte, h*columns), ranges: make([]byte, h), detail: make([]byte, h*columns),
		background: make([]byte, h*4), backgroundDetail: make([]byte, h*4),
	}
	gray := func(x, y int) int {
		i := min(max(0, y), h-1)*frame.Stride + min(max(0, x), w-1)*4
		return (int(frame.Pix[i])*77 + int(frame.Pix[i+1])*150 + int(frame.Pix[i+2])*29) >> 8
	}
	contrast := func(x, y, value int) byte {
		return byte(max(absDiff(value, gray(x-2, y)), absDiff(value, gray(x+2, y)),
			absDiff(value, gray(x, y-2)), absDiff(value, gray(x, y+2))))
	}
	var xs [columns]int
	for c := range xs {
		xs[c] = min(w-1, int(float64(w)*(.06+.88*(float64(c)+.5)/columns)))
	}
	var edges [4]int
	for c, ratio := range [...]float64{.01, .03, .97, .99} {
		edges[c] = int(float64(w) * ratio)
	}
	for y := 0; y < h; y++ {
		lo, hi := 255, 0
		for c, x := range xs {
			value := gray(x, y)
			out.rows[y*columns+c] = byte(value)
			out.detail[y*columns+c] = contrast(x, y, value)
			lo, hi = min(lo, value), max(hi, value)
		}
		out.ranges[y] = byte(hi - lo)
		for c, x := range edges {
			value := gray(x, y)
			out.background[y*4+c] = byte(value)
			out.backgroundDetail[y*4+c] = contrast(x, y, value)
		}
	}
	return out, nil
}

func absDiff(a, b int) int {
	if a < b {
		return b - a
	}
	return a - b
}
