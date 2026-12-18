package scroll

import (
	"crypto/sha256"
	"fmt"
	"image"
	"image/color"
	"testing"
)

func TestScrollPreviewMatchesOriginalSampling(t *testing.T) {
	const w = 301
	var parts []*image.NRGBA
	var start int
	for _, h := range []int{211, 463} {
		bounds := image.Rect(2, 1, 2+w, 1+h)
		canvas := image.NewNRGBA(image.Rect(0, 0, w+4, h+1))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				canvas.SetNRGBA(x+2, y+1, color.NRGBA{R: byte(x*7 + (y+start)*13), G: byte(x), B: byte(y + start), A: 255})
			}
		}
		parts = append(parts, canvas.SubImage(bounds).(*image.NRGBA))
		start += h
	}
	out, n := renderPreview(w, parts)
	if out == nil || n != 674 || out.Bounds() != image.Rect(0, 0, 214, 480) {
		t.Fatalf("preview=%v height=%d", out != nil, n)
	}
	// core/scroll-preview.mjs renderPreview for the exact same generated frame data.
	if got := fmt.Sprintf("%x", sha256.Sum256(out.Pix)); got != "9a2bf804e897b9dc82f3aa0922de3d74d336478f7757b7aa01d64b82cf490e24" {
		t.Fatalf("旧版预览采样不匹配：%s", got)
	}
}

func TestScrollPreviewSkipsInvalidParts(t *testing.T) {
	good := scrollFixture(4)
	out, n := renderPreview(4, []*image.NRGBA{nil, image.NewNRGBA(image.Rect(0, 0, 3, 6)), good})
	if out == nil || n != 6 || out.Bounds() != image.Rect(0, 0, 4, 6) || out.NRGBAAt(0, 5) != rowFixture(9) {
		t.Fatal("没有按旧版忽略无效片段")
	}
	if out, n = renderPreview(4, []*image.NRGBA{nil}); out != nil || n != 0 {
		t.Fatal("无图时不应分配预览")
	}
}
