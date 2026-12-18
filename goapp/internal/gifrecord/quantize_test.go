package gifrecord

import (
	"bytes"
	"image"
	"image/gif"
	"math/rand"
	"reflect"
	"testing"
	"time"
)

func nrgbaOf(width, height int, fill func(x, y int) (uint8, uint8, uint8, uint8)) *image.NRGBA {
	frame := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			r, g, b, a := fill(x, y)
			offset := frame.PixOffset(x, y)
			frame.Pix[offset] = r
			frame.Pix[offset+1] = g
			frame.Pix[offset+2] = b
			frame.Pix[offset+3] = a
		}
	}
	return frame
}

func TestQuantizeExactSmallPalette(t *testing.T) {
	colors := [4][3]uint8{{255, 0, 0}, {0, 255, 0}, {0, 0, 255}, {255, 255, 255}}
	frame := nrgbaOf(2, 2, func(x, y int) (uint8, uint8, uint8, uint8) {
		c := colors[y*2+x]
		return c[0], c[1], c[2], 255
	})
	quantized, err := Quantize(frame, 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(quantized.Palette) != 4 {
		t.Fatalf("调色板 = %d，want 4", len(quantized.Palette))
	}
	gotPalette := map[uint8][3]uint8{}
	for index, entry := range quantized.Palette {
		r, g, b, _ := entry.RGBA()
		gotPalette[uint8(index)] = [3]uint8{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)}
	}
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			index := quantized.Pix[y*quantized.Stride+x]
			want := colors[y*2+x]
			if gotPalette[index] != want {
				t.Fatalf("(%d,%d) 颜色 = %v, want %v（索引 %d）", x, y, gotPalette[index], want, index)
			}
		}
	}
}

func TestQuantizeIgnoresAlpha(t *testing.T) {
	frame := nrgbaOf(4, 1, func(x, y int) (uint8, uint8, uint8, uint8) {
		return 10, 20, 30, uint8(x * 60)
	})
	quantized, err := Quantize(frame, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(quantized.Palette) != 1 {
		t.Fatalf("alpha 不该影响量化：%d 色", len(quantized.Palette))
	}
	for _, index := range quantized.Pix {
		if index != 0 {
			t.Fatal("所有像素应映射到同一索引")
		}
	}
}

func TestQuantizeBudgetAndDeterminism(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	frame := nrgbaOf(64, 64, func(x, y int) (uint8, uint8, uint8, uint8) {
		return uint8(rng.Intn(256)), uint8(rng.Intn(256)), uint8(rng.Intn(256)), 255
	})
	first, err := Quantize(frame, 16)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Quantize(frame, 16)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatal("相同输入必须得到完全相同的索引帧")
	}
	if len(first.Palette) > 16 || len(first.Palette) == 0 {
		t.Fatalf("16 色预算得到 %d 色", len(first.Palette))
	}
	errorTotal := 0
	for index, entry := range first.Pix {
		r, g, b, _ := first.Palette[entry].RGBA()
		source := frame.Pix[index*4 : index*4+3]
		errorTotal += absDiff(source[0], uint8(r>>8)) + absDiff(source[1], uint8(g>>8)) + absDiff(source[2], uint8(b>>8))
	}
	if errorTotal/64/64 > 95 {
		t.Fatalf("16 色保真误差过大：平均每像素 %d", errorTotal/64/64)
	}

	rich, err := Quantize(frame, 255)
	if err != nil {
		t.Fatal(err)
	}
	if len(rich.Palette) > 255 {
		t.Fatalf("255 色预算得到 %d 色", len(rich.Palette))
	}
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func TestQuantizeHighContrastTextKeepsEdges(t *testing.T) {
	const width, height = 96, 32
	isInk := func(x, y int) bool {
		// 细十字与斜线，黑白高对比。
		return x == width/2 || y == height/2 || x == y*3 || x+y == width-1
	}
	frame := nrgbaOf(width, height, func(x, y int) (uint8, uint8, uint8, uint8) {
		if isInk(x, y) {
			return 0, 0, 0, 255
		}
		return 255, 255, 255, 255
	})
	quantized, err := Quantize(frame, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(quantized.Palette) != 2 {
		t.Fatalf("调色板 = %d", len(quantized.Palette))
	}
	luma := make([]int, 2)
	for index, entry := range quantized.Palette {
		r, g, b, _ := entry.RGBA()
		luma[index] = int(uint8(r>>8)) + int(uint8(g>>8)) + int(uint8(b>>8))
	}
	dark, bright := 0, 1
	if luma[1] < luma[0] {
		dark, bright = 1, 0
	}
	mistakes := 0
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			index := quantized.Pix[y*quantized.Stride+x]
			want := byte(bright)
			if isInk(x, y) {
				want = byte(dark)
			}
			if index != want {
				mistakes++
			}
		}
	}
	if mistakes != 0 {
		t.Fatalf("高对比边缘误判 %d 像素", mistakes)
	}
}

func TestQuantizeWithRoundMaskAndEncoder(t *testing.T) {
	rng := rand.New(rand.NewSource(11))
	const width, height = 240, 240
	frame := nrgbaOf(width, height, func(x, y int) (uint8, uint8, uint8, uint8) {
		return uint8(rng.Intn(256)), uint8(rng.Intn(256)), uint8(rng.Intn(256)), 255
	})
	quantized, err := Quantize(frame, 255)
	if err != nil {
		t.Fatal(err)
	}
	if len(quantized.Palette) > 255 {
		t.Fatalf("圆角预算应 ≤255，得到 %d", len(quantized.Palette))
	}
	mask, err := NewRoundMask(width, height)
	if err != nil {
		t.Fatal(err)
	}
	masked, transparentIndex, err := mask.Apply(quantized)
	if err != nil {
		t.Fatal(err)
	}
	if !mask.HasCuts() {
		t.Fatal("240×240 应有圆角裁切")
	}
	encoder, err := NewEncoder(Config{Width: width, Height: height, MaxBytes: 48 * 1024 * 1024})
	if err != nil {
		t.Fatal(err)
	}
	if err := encoder.Frame(masked, 0); err != nil {
		t.Fatal(err)
	}
	data, err := encoder.Finish(100)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded.Image) != 1 || decoded.Delay[0] != 10 {
		t.Fatalf("解码 = %d %+v", len(decoded.Image), decoded.Delay)
	}
	if got := decoded.Image[0].ColorIndexAt(0, 0); got != uint8(transparentIndex) {
		t.Fatalf("圆角透明索引 = %d, want %d", got, transparentIndex)
	}
	if decoded.Image[0].ColorIndexAt(width/2, height/2) >= uint8(transparentIndex) {
		t.Fatal("中心不应透明")
	}
	if _, _, _, alpha := decoded.Image[0].Palette[transparentIndex].RGBA(); alpha != 0 {
		t.Fatal("解码后透明槽 alpha 非 0")
	}
}

func TestQuantizeOpaque256Budget(t *testing.T) {
	frame := nrgbaOf(32, 32, func(x, y int) (uint8, uint8, uint8, uint8) {
		return uint8(x * 8), uint8(y * 8), uint8((x + y) * 4), 255
	})
	quantized, err := Quantize(frame, 256)
	if err != nil {
		t.Fatal(err)
	}
	if len(quantized.Palette) > 256 {
		t.Fatalf("256 色预算得到 %d", len(quantized.Palette))
	}
	encoder, _ := NewEncoder(Config{Width: 32, Height: 32, MaxBytes: 1 << 20})
	if err := encoder.Frame(quantized, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := encoder.Finish(100); err != nil {
		t.Fatal(err)
	}
}

func TestQuantizeRejectsBadInput(t *testing.T) {
	if _, err := Quantize(nil, 8); code(err) != "BAD_FRAME" {
		t.Fatalf("nil = %v", err)
	}
	if _, err := Quantize(nrgbaOf(2, 2, func(int, int) (uint8, uint8, uint8, uint8) { return 1, 2, 3, 255 }), 0); code(err) != "BAD_COLORS" {
		t.Fatalf("预算 0 = %v", err)
	}
	if _, err := Quantize(nrgbaOf(2, 2, func(int, int) (uint8, uint8, uint8, uint8) { return 1, 2, 3, 255 }), 257); code(err) != "BAD_COLORS" {
		t.Fatalf("预算 257 = %v", err)
	}
	offset := image.NewNRGBA(image.Rect(1, 0, 3, 2))
	if _, err := Quantize(offset, 8); code(err) != "BAD_FRAME" {
		t.Fatalf("偏移边界 = %v", err)
	}
	oversized := image.NewNRGBA(image.Rect(0, 0, 4097, 1))
	if _, err := Quantize(oversized, 8); code(err) != "BAD_SIZE" {
		t.Fatalf("超尺寸 = %v", err)
	}
	shortStride := &image.NRGBA{Rect: image.Rect(0, 0, 2, 2), Stride: 8, Pix: make([]byte, 15)}
	if _, err := Quantize(shortStride, 8); code(err) != "BAD_FRAME" {
		t.Fatalf("缓冲不完整 = %v", err)
	}
	hugeStride := &image.NRGBA{Rect: image.Rect(0, 0, 2, 2), Stride: 1 << 40, Pix: make([]byte, 16)}
	if _, err := Quantize(hugeStride, 8); code(err) != "BAD_FRAME" {
		t.Fatalf("超大 stride = %v", err)
	}
}

func TestQuantizeCustomStrideIsHonored(t *testing.T) {
	full := nrgbaOf(2, 2, func(x, y int) (uint8, uint8, uint8, uint8) {
		return uint8(x * 200), 0, uint8(y * 200), 255
	})
	padded := &image.NRGBA{Rect: full.Rect, Stride: 8, Pix: make([]byte, 8*2)}
	for y := 0; y < 2; y++ {
		copy(padded.Pix[y*8:y*8+8], full.Pix[y*full.Stride:y*full.Stride+8])
	}
	got, err := Quantize(padded, 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Pix) != 4 {
		t.Fatalf("自定义 stride 结果异常")
	}
	again, err := Quantize(full, 8)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, again) {
		t.Fatal("自定义 stride 应与紧凑帧结果一致")
	}
}

func TestMediumFrameBenchmarkBudget(t *testing.T) {
	const width, height = 1920, 1080
	frame := nrgbaOf(width, height, func(x, y int) (uint8, uint8, uint8, uint8) {
		return uint8((x * 255) / width), uint8((y * 255) / height), uint8((x + y) % 256), 255
	})
	start := time.Now()
	quantized, err := Quantize(frame, 255)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if len(quantized.Palette) > 255 {
		t.Fatalf("调色板 = %d", len(quantized.Palette))
	}
	t.Logf("1920×1080 量化耗时 %v（%.1f ns/px），调色板 %d 色",
		elapsed, float64(elapsed.Nanoseconds())/float64(width*height), len(quantized.Palette))
	if elapsed > 3*time.Second {
		t.Fatalf("中等尺寸量化过慢：%v", elapsed)
	}
}

func BenchmarkQuantize1080p(b *testing.B) {
	const width, height = 1920, 1080
	frame := nrgbaOf(width, height, func(x, y int) (uint8, uint8, uint8, uint8) {
		return uint8((x * 255) / width), uint8((y * 255) / height), uint8((x + y) % 256), 255
	})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Quantize(frame, 255); err != nil {
			b.Fatal(err)
		}
	}
}
