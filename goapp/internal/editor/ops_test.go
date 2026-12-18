package editor

import (
	"bytes"
	"image"
	"image/color"
	"testing"
)

// pixelWant 是一条逐像素断言：unchanged 为真时要求与底图完全一致（含 alpha）。
type pixelWant struct {
	x, y      int
	want      Color
	unchanged bool
}

// composeOpOnce 把单条操作提交进新历史并合成。
func composeOpOnce(t *testing.T, base *image.NRGBA, op Op) *image.NRGBA {
	t.Helper()
	h := NewHistory()
	h.Commit(op)
	out, err := Compose(base, h)
	if err != nil {
		t.Fatalf("合成失败：%v", err)
	}
	return out
}

func checkPixels(t *testing.T, base, out *image.NRGBA, wants []pixelWant) {
	t.Helper()
	for _, w := range wants {
		if w.unchanged {
			checkBase(t, base, out, w.x, w.y)
			continue
		}
		checkColor(t, out, w.x, w.y, w.want)
	}
}

// checkNRGBA 断言某像素的完整 NRGBA（含 alpha）。
func checkNRGBA(t *testing.T, img *image.NRGBA, x, y int, want color.NRGBA) {
	t.Helper()
	if got := img.NRGBAAt(x, y); got != want {
		t.Fatalf("像素 (%d,%d) = %+v，期望 %+v", x, y, got, want)
	}
}

// checkRectUnchanged 断言 rect 之外（画面内）的像素与底图逐像素一致。
func checkRectUnchanged(t *testing.T, base, out *image.NRGBA, rect image.Rectangle) {
	t.Helper()
	b := base.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if x >= rect.Min.X && x < rect.Max.X && y >= rect.Min.Y && y < rect.Max.Y {
				continue
			}
			checkBase(t, base, out, x, y)
		}
	}
}

func checkBytesEqual(t *testing.T, a, b []byte) {
	t.Helper()
	if !bytes.Equal(a, b) {
		t.Fatal("两幅画面像素不一致")
	}
}

// colorNRGBA 便于按完整通道写断言。
func colorNRGBA(r, g, b, a uint8) color.NRGBA { return color.NRGBA{R: r, G: g, B: b, A: a} }

// gridBase 是手工编排的小值底图：像素 (x,y) = (x*10, y*10, x+y, 255)，
// 平均值的每一位都能手算核对，不触发 uint8 回绕。
func gridBase(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 10), G: uint8(y * 10), B: uint8(x + y), A: 255})
		}
	}
	return img
}
