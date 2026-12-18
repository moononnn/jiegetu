package scroll

import (
	"image"
	"math"
)

const (
	previewMaxWidth  = 240
	previewMaxHeight = 480
)

// renderPreview samples the ordered strips directly, without composing a full
// image. Only the small output grid is read; its memory is independent of the
// stitched height. Invalid/empty strips cannot enter the preview.
func renderPreview(width int, parts []*image.NRGBA) (img *image.NRGBA, sourceHeight int) {
	if width <= 0 || width > maxLongPixels {
		return nil, 0
	}
	var valid []*image.NRGBA
	var total int
	for _, part := range parts {
		if part == nil || part.Bounds().Empty() || part.Rect.Dx() != width {
			continue
		}
		h := part.Rect.Dy()
		if h < 1 || !completeRows(part, width, h) {
			continue
		}
		if h > maxLongHeight-total || h+total > maxLongPixels/width {
			return nil, 0
		}
		valid = append(valid, part)
		total += h
	}
	if total == 0 {
		return nil, 0
	}
	scale := min(1, float64(previewMaxWidth)/float64(width), float64(previewMaxHeight)/float64(total))
	outW, outH := max(1, int(math.Floor(float64(width)*scale))), max(1, int(math.Floor(float64(total)*scale)))
	out := image.NewNRGBA(image.Rect(0, 0, outW, outH))
	var xOffsets [previewMaxWidth]int
	for x := 0; x < outW; x++ {
		xOffsets[x] = x * width / outW * 4
	}
	part, top, bottom := 0, 0, valid[0].Rect.Dy()
	for y := 0; y < outH; y++ {
		sy := y * total / outH
		for sy >= bottom {
			part++
			top = bottom
			bottom += valid[part].Rect.Dy()
		}
		src := valid[part]
		row, dst := (sy-top)*src.Stride, y*out.Stride
		for _, offset := range xOffsets[:outW] {
			copy(out.Pix[dst:dst+4], src.Pix[row+offset:row+offset+4])
			dst += 4
		}
	}
	return out, total
}
