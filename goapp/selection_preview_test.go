package main

import (
	"bytes"
	"image"
	"runtime"
	"testing"
)

// previewRGBALegacy 是优化前 previewRGBA 的原样参考（2×2 面积平均、+2 四舍五入、alpha 恒 255）：
// 保留在测试里逐字节对照与同场景 bench，不在生产路径调用。
func previewRGBALegacy(data []byte, w, h int) ([]byte, int, int) {
	rowBytes := w * 4
	pw, ph := w/2, h/2
	if pw < 1 || ph < 1 || len(data) < rowBytes*h {
		return nil, 0, 0
	}
	out := make([]byte, pw*ph*4)
	for y := 0; y < ph; y++ {
		top := data[(2*y)*rowBytes:]
		bottom := data[(2*y+1)*rowBytes:]
		dst := out[y*pw*4 : (y+1)*pw*4]
		for x := 0; x < pw; x++ {
			t0, t1 := top[8*x:8*x+4], top[8*x+4:8*x+8]
			b0, b1 := bottom[8*x:8*x+4], bottom[8*x+4:8*x+8]
			d := dst[4*x : 4*x+4]
			d[0] = uint8((uint16(t0[0]) + uint16(t1[0]) + uint16(b0[0]) + uint16(b1[0]) + 2) >> 2)
			d[1] = uint8((uint16(t0[1]) + uint16(t1[1]) + uint16(b0[1]) + uint16(b1[1]) + 2) >> 2)
			d[2] = uint8((uint16(t0[2]) + uint16(t1[2]) + uint16(b0[2]) + uint16(b1[2]) + 2) >> 2)
			d[3] = 255
		}
	}
	return out, pw, ph
}

// patternFrame 生成通道各不相同的帧：覆盖 0..255 全域、四舍五入的进位边界与全透明 alpha，
// pad>0 时行尾带填充字节，逼 frameRGBA 走逐行拷贝。
func patternFrame(w, h, pad int) *desktopFrame {
	rowBytes := w * 4
	stride := rowBytes + pad
	pix := make([]byte, stride*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := y*stride + x*4
			pix[i+0] = uint8((x*37 + y*61 + 3) % 256)
			pix[i+1] = uint8((x*17 + y*29 + 127) % 256)
			pix[i+2] = uint8((x*5 + y*11 + 251) % 256)
			pix[i+3] = uint8((x*13 + y*7 + 1) % 256)
		}
		for k := rowBytes; k < stride; k++ {
			pix[y*stride+k] = 0xA5
		}
	}
	img := &image.NRGBA{Pix: pix, Stride: stride, Rect: image.Rect(0, 0, w, h)}
	return &desktopFrame{Bounds: image.Rect(0, 0, w, h), Image: img}
}

func TestPreviewRGBAMatchesLegacyByteForByte(t *testing.T) {
	sizes := []struct {
		name string
		w, h int
	}{
		{"2x2", 2, 2}, {"3x2", 3, 2}, {"2x3", 2, 3}, {"3x3", 3, 3}, {"4x3", 4, 3},
		{"5x7", 5, 7}, {"17x13", 17, 13}, {"64x48", 64, 48}, {"2x2padded", 2, 2},
		{"1x1", 1, 1}, {"2x1", 2, 1}, {"1x10", 1, 10}, {"4x1", 4, 1},
	}
	for _, pad := range []int{0, 12} {
		for _, sz := range sizes {
			live := &webSelectionSession{frame: patternFrame(sz.w, sz.h, pad)}
			data, w, h := live.frameRGBA()
			wantData, wantW, wantH := previewRGBALegacy(data, w, h)
			gotData, gotW, gotH := live.previewRGBA()
			if gotW != wantW || gotH != wantH {
				t.Fatalf("%s pad=%d 尺寸 %dx%d，想要 %dx%d", sz.name, pad, gotW, gotH, wantW, wantH)
			}
			if !bytes.Equal(gotData, wantData) {
				t.Fatalf("%s pad=%d 像素不一致", sz.name, pad)
			}
		}
	}
	// 合成帧（原有测试夹具）同样逐字节一致。
	for _, sz := range []struct{ w, h int }{{4, 3}, {16, 9}, {40, 30}, {33, 21}} {
		live := &webSelectionSession{frame: synthFrame(sz.w, sz.h)}
		data, w, h := live.frameRGBA()
		wantData, wantW, wantH := previewRGBALegacy(data, w, h)
		gotData, gotW, gotH := live.previewRGBA()
		if gotW != wantW || gotH != wantH || !bytes.Equal(gotData, wantData) {
			t.Fatalf("synth %dx%d 不一致", sz.w, sz.h)
		}
	}
	// 空会话与空像素：与旧实现同样返回 (nil,0,0)。
	for _, live := range []*webSelectionSession{nil, {}, {frame: &desktopFrame{}}} {
		gotData, gotW, gotH := live.previewRGBA()
		if gotData != nil || gotW != 0 || gotH != 0 {
			t.Fatalf("空会话应返回空预览，得 %d 字节 %dx%d", len(gotData), gotW, gotH)
		}
	}
}

// TestPreviewRGBAEdgePixels 针对进位边界与极值逐像素核对（0/1/2/3/254/255 组合）。
func TestPreviewRGBAEdgePixels(t *testing.T) {
	values := []byte{0, 1, 2, 3, 253, 254, 255}
	img := image.NewNRGBA(image.Rect(0, 0, len(values)*2, 2))
	for i := 0; i < len(values); i++ {
		for dy := 0; dy < 2; dy++ {
			for dx := 0; dx < 2; dx++ {
				at := img.PixOffset(i*2+dx, dy)
				img.Pix[at+0] = values[(i+dx+dy)%len(values)]
				img.Pix[at+1] = values[(i*2+dx)%len(values)]
				img.Pix[at+2] = 255 - values[(i+dy)%len(values)]
				img.Pix[at+3] = byte(dy * 255)
			}
		}
	}
	live := &webSelectionSession{frame: &desktopFrame{Image: img}}
	data, w, h := live.frameRGBA()
	wantData, wantW, wantH := previewRGBALegacy(data, w, h)
	gotData, gotW, gotH := live.previewRGBA()
	if gotW != wantW || gotH != wantH || !bytes.Equal(gotData, wantData) {
		t.Fatalf("边界像素不一致")
	}
	for i := 3; i < len(gotData); i += 4 {
		if gotData[i] != 255 {
			t.Fatalf("alpha 应恒为 255，第 %d 像素是 %d", i/4, gotData[i])
		}
	}
}

func BenchmarkSelectionPreviewRGBA(b *testing.B) {
	for _, sz := range []struct {
		name string
		w, h int
	}{{"1080p", 1920, 1080}, {"4K", 3840, 2160}} {
		frame := patternFrame(sz.w, sz.h, 0)
		live := &webSelectionSession{frame: frame}
		data, w, h := live.frameRGBA()
		for _, impl := range []struct {
			name   string
			legacy bool
		}{{"legacy", true}, {"new", false}} {
			b.Run(sz.name+"/"+impl.name, func(b *testing.B) {
				b.ReportAllocs()
				b.ResetTimer()
				var out []byte
				for i := 0; i < b.N; i++ {
					if impl.legacy {
						out, _, _ = previewRGBALegacy(data, w, h)
					} else {
						out, _, _ = live.previewRGBA()
					}
				}
				if len(out) == 0 {
					b.Fatal("空预览")
				}
				runtime.KeepAlive(out)
			})
		}
	}
}
