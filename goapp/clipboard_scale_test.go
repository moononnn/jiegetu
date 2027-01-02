package main

import (
	"bytes"
	"image"
	"image/color"
	"math"
	"testing"
)

// scaleClipImageLegacy 是优化前 scaleClipImage 的原样参考：每采样点走一次 src.At(...).RGBA()（color.Color 接口装箱）。
// 优化后的实现必须与它逐字节一致（每通道数学、透明预乘、边界与取整完全相同）。
func scaleClipImageLegacy(src image.Image, width, height int) image.Image {
	dst := image.NewNRGBA(image.Rect(0, 0, width, height))
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= 0 || sh <= 0 {
		return dst
	}
	for y := 0; y < height; y++ {
		fy := (float64(y) + 0.5) * float64(sh) / float64(height)
		y0 := int(math.Floor(fy))
		y1 := y0 + 1
		if y0 >= sh {
			y0 = sh - 1
		}
		if y1 >= sh {
			y1 = sh - 1
		}
		wy := fy - float64(y0)
		for x := 0; x < width; x++ {
			fx := (float64(x) + 0.5) * float64(sw) / float64(width)
			x0 := int(math.Floor(fx))
			x1 := x0 + 1
			if x0 >= sw {
				x0 = sw - 1
			}
			if x1 >= sw {
				x1 = sw - 1
			}
			wx := fx - float64(x0)
			r00, g00, b00, a00 := src.At(sb.Min.X+x0, sb.Min.Y+y0).RGBA()
			r10, g10, b10, a10 := src.At(sb.Min.X+x1, sb.Min.Y+y0).RGBA()
			r01, g01, b01, a01 := src.At(sb.Min.X+x0, sb.Min.Y+y1).RGBA()
			r11, g11, b11, a11 := src.At(sb.Min.X+x1, sb.Min.Y+y1).RGBA()
			lerp := func(a, b, c, d uint32) uint8 {
				top := float64(a)*(1-wx) + float64(b)*wx
				bottom := float64(c)*(1-wx) + float64(d)*wx
				return uint8((top*(1-wy) + bottom*wy) / 256)
			}
			i := dst.PixOffset(x, y)
			dst.Pix[i+0] = lerp(r00, r10, r01, r11)
			dst.Pix[i+1] = lerp(g00, g10, g01, g11)
			dst.Pix[i+2] = lerp(b00, b10, b01, b11)
			dst.Pix[i+3] = lerp(a00, a10, a01, a11)
		}
	}
	return dst
}

// scaleClipTestNRGBAPixels 生成确定性 NRGBA 字节：混有全不透明与各种半透明 alpha。
func scaleClipTestNRGBAPixels(n int, seed uint32) []byte {
	pix := make([]byte, n*4)
	v := seed
	for i := 0; i < n; i++ {
		v = v*1664525 + 1013904223
		a := byte(v >> 24)
		if i%5 == 0 {
			a = 0xFF
		}
		v = v*1664525 + 1013904223
		pix[i*4+0] = byte(v >> 24)
		pix[i*4+1] = byte(v >> 16)
		pix[i*4+2] = byte(v >> 8)
		pix[i*4+3] = a
	}
	return pix
}

// scaleClipTestPremul 把 NRGBA 字节就地转成预乘 RGBA 字节（通道不超过 alpha）。
func scaleClipTestPremul(pix []byte) []byte {
	for i := 0; i < len(pix); i += 4 {
		a := uint32(pix[i+3])
		pix[i+0] = byte(uint32(pix[i+0]) * a / 255)
		pix[i+1] = byte(uint32(pix[i+1]) * a / 255)
		pix[i+2] = byte(uint32(pix[i+2]) * a / 255)
	}
	return pix
}

// scaleClipGenericImage 是自定义的通用 image.Image 实现：不在类型化快路径里，必须走通用降级。
type scaleClipGenericImage struct{ img *image.NRGBA }

func (g scaleClipGenericImage) ColorModel() color.Model { return color.NRGBAModel }
func (g scaleClipGenericImage) Bounds() image.Rectangle { return g.img.Bounds() }
func (g scaleClipGenericImage) At(x, y int) color.Color { return g.img.At(x, y) }

func TestScaleClipImageMatchesLegacyByteForByte(t *testing.T) {
	const w, h = 37, 23
	nrgbaPix := scaleClipTestNRGBAPixels(w*h, 7)
	nrgba := &image.NRGBA{Pix: nrgbaPix, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
	opaque := &image.NRGBA{Pix: append([]byte(nil), nrgbaPix...), Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
	for i := 0; i < len(opaque.Pix); i += 4 {
		opaque.Pix[i+3] = 0xFF
	}
	rgba := &image.RGBA{Pix: scaleClipTestPremul(append([]byte(nil), nrgbaPix...)), Stride: w * 4, Rect: image.Rect(0, 0, w, h)}

	// 子图：父图比子图大，子图带行间填充与非零 Rect.Min（两类标准类型各一份）。
	subNRGBA := image.NewNRGBA(image.Rect(0, 0, 50, 40))
	copy(subNRGBA.Pix, scaleClipTestNRGBAPixels(50*40, 19))
	subNRGBASrc := subNRGBA.SubImage(image.Rect(9, 6, 9+w, 6+h)).(*image.NRGBA)
	subRGBA := image.NewRGBA(image.Rect(0, 0, 50, 40))
	copy(subRGBA.Pix, scaleClipTestPremul(scaleClipTestNRGBAPixels(50*40, 23)))
	subRGBASrc := subRGBA.SubImage(image.Rect(11, 4, 11+w, 4+h)).(*image.RGBA)

	gray := image.NewGray(image.Rect(0, 0, w, h))
	gray16 := image.NewGray16(image.Rect(0, 0, w, h))
	nrgba64 := image.NewNRGBA64(image.Rect(0, 0, w, h))
	rgba64 := image.NewRGBA64(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			gray.SetGray(x, y, color.Gray{Y: uint8(x*17 + y*29)})
			gray16.SetGray16(x, y, color.Gray16{Y: uint16(x*1211 + y*3727)})
			a := uint8((x*23 + y*41) | 1)
			nrgba64.SetNRGBA64(x, y, color.NRGBA64{R: uint16(x * 911), G: uint16(y * 1531), B: uint16((x + y) * 733), A: uint16(a) * 257})
			rgba64.SetRGBA64(x, y, color.RGBA64{R: uint16(x*911) * uint16(a) / 255, G: uint16(y*1531) * uint16(a) / 255, B: uint16((x+y)*733) * uint16(a) / 255, A: uint16(a) * 257})
		}
	}
	palette := color.Palette{
		color.NRGBA{R: 250, G: 10, B: 10, A: 255},
		color.NRGBA{R: 10, G: 240, B: 30, A: 128},
		color.RGBA{R: 40, G: 60, B: 220, A: 90},
		color.Gray{Y: 77},
		color.Alpha{A: 200},
	}
	paletted := image.NewPaletted(image.Rect(0, 0, w, h), palette)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			paletted.SetColorIndex(x, y, uint8((x*3+y*5)%len(palette)))
		}
	}

	for _, tc := range []struct {
		name string
		src  image.Image
		w, h int
	}{
		{name: "NRGBA半透明缩到更小", src: nrgba, w: 16, h: 10},
		{name: "NRGBA全不透明放大", src: opaque, w: 61, h: 39},
		{name: "RGBA半透明缩到更小", src: rgba, w: 19, h: 13},
		{name: "NRGBA子图非零原点带填充", src: subNRGBASrc, w: 15, h: 9},
		{name: "RGBA子图非零原点带填充", src: subRGBASrc, w: 13, h: 11},
		{name: "Gray", src: gray, w: 20, h: 9},
		{name: "Gray16", src: gray16, w: 9, h: 20},
		{name: "NRGBA64", src: nrgba64, w: 18, h: 12},
		{name: "RGBA64", src: rgba64, w: 12, h: 18},
		{name: "Paletted通用降级", src: paletted, w: 15, h: 15},
		{name: "自定义通用类型降级", src: scaleClipGenericImage{img: nrgba}, w: 21, h: 14},
		{name: "1x1缩到1x1", src: &image.NRGBA{Pix: []byte{10, 20, 30, 40}, Stride: 4, Rect: image.Rect(0, 0, 1, 1)}, w: 1, h: 1},
		{name: "2x3缩到1x1", src: &image.NRGBA{Pix: scaleClipTestNRGBAPixels(6, 3), Stride: 8, Rect: image.Rect(0, 0, 2, 3)}, w: 1, h: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want, ok := scaleClipImageLegacy(tc.src, tc.w, tc.h).(*image.NRGBA)
			if !ok {
				t.Fatal("参考实现应返回 *image.NRGBA")
			}
			gotImg := scaleClipImage(tc.src, tc.w, tc.h)
			got, ok := gotImg.(*image.NRGBA)
			if !ok {
				t.Fatalf("返回类型 = %T，必须仍是 *image.NRGBA", gotImg)
			}
			if got.Rect != want.Rect || got.Stride != want.Stride {
				t.Fatalf("尺寸/步幅变了：%v/%d vs %v/%d", got.Rect, got.Stride, want.Rect, want.Stride)
			}
			if !bytes.Equal(got.Pix, want.Pix) {
				at := -1
				for i := range want.Pix {
					if i < len(got.Pix) && got.Pix[i] != want.Pix[i] {
						at = i
						break
					}
				}
				t.Fatalf("像素与原路径不一致（首个不同字节偏移 %d）", at)
			}
		})
	}
}

func BenchmarkScaleClipImage(b *testing.B) {
	// 实际常用尺寸：clipThumbMaxEdge=480 的缩略图（横图/竖图）与 clipPreviewMaxEdge=1600 的预览图。
	thumbSource := &image.NRGBA{Pix: scaleClipTestNRGBAPixels(1920*1080, 7), Stride: 1920 * 4, Rect: image.Rect(0, 0, 1920, 1080)}
	thumbRGBA := &image.RGBA{Pix: scaleClipTestPremul(scaleClipTestNRGBAPixels(1920*1080, 11)), Stride: 1920 * 4, Rect: image.Rect(0, 0, 1920, 1080)}
	portrait := &image.NRGBA{Pix: scaleClipTestNRGBAPixels(1080*1920, 13), Stride: 1080 * 4, Rect: image.Rect(0, 0, 1080, 1920)}
	preview := &image.NRGBA{Pix: scaleClipTestNRGBAPixels(2560*1440, 17), Stride: 2560 * 4, Rect: image.Rect(0, 0, 2560, 1440)}
	for _, tc := range []struct {
		name string
		src  image.Image
		w, h int
	}{
		{name: "nrgba-thumb-1920x1080-to-480x270", src: thumbSource, w: 480, h: 270},
		{name: "rgba-thumb-1920x1080-to-480x270", src: thumbRGBA, w: 480, h: 270},
		{name: "nrgba-portrait-thumb-1080x1920-to-270x480", src: portrait, w: 270, h: 480},
		{name: "nrgba-preview-2560x1440-to-1600x900", src: preview, w: 1600, h: 900},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if got := scaleClipImage(tc.src, tc.w, tc.h); got.Bounds().Dx() != tc.w {
					b.Fatal("缩放尺寸不符")
				}
			}
		})
	}
}
