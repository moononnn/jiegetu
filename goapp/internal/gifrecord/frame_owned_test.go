package gifrecord

import (
	"bytes"
	"image"
	"image/color"
	"testing"
)

func ownedTestPalette() color.Palette {
	return color.Palette{redOpaque, greenOpaque, blueOpaque, transparent}
}

func buildOwnedGIF(t *testing.T, owned bool) []byte {
	t.Helper()
	enc, err := NewEncoder(Config{Width: 8, Height: 6, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		frame := frameOf(8, 6, ownedTestPalette(), func(x, y int) uint8 { return uint8((x + y + i) % 4) })
		if owned {
			err = enc.FrameOwned(frame, i*100)
		} else {
			err = enc.Frame(frame, i*100)
		}
		if err != nil {
			t.Fatalf("第 %d 帧失败：%v", i, err)
		}
	}
	out, err := enc.Finish(500)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestFrameOwnedMatchesFrameOutput 验证接管索引切片的 FrameOwned 与复制版 Frame 输出逐字节一致，
// 且校验口径相同（含透明槽限制、索引越界、尾部像素缓冲）。
func TestFrameOwnedMatchesFrameOutput(t *testing.T) {
	copied := buildOwnedGIF(t, false)
	owned := buildOwnedGIF(t, true)
	if !bytes.Equal(copied, owned) {
		t.Fatalf("FrameOwned 输出与 Frame 不一致：%d vs %d 字节", len(copied), len(owned))
	}
	// 非连续（带行尾余量）退回复制，仍与复制版一致。
	enc := mustEncoder(t)
	padded := &image.Paletted{Pix: make([]byte, 3*12), Stride: 12, Rect: image.Rect(0, 0, 2, 3), Palette: ownedTestPalette()}
	for y := 0; y < 3; y++ {
		for x := 0; x < 2; x++ {
			padded.Pix[y*12+x] = uint8((x + y) % 3)
		}
	}
	if err := enc.FrameOwned(padded, 0); err != nil {
		t.Fatalf("非连续帧不应失败：%v", err)
	}
	if _, err := enc.Finish(100); err != nil {
		t.Fatalf("收尾失败：%v", err)
	}

	if err := mustEncoder(t).FrameOwned(nil, 0); code(err) != "BAD_FRAME" {
		t.Fatalf("空帧应 BAD_FRAME：%v", err)
	}
	badIndex := frameOf(2, 3, color.Palette{redOpaque}, constantFill(5))
	if err := mustEncoder(t).FrameOwned(badIndex, 0); code(err) != "BAD_FRAME" {
		t.Fatalf("越界索引应 BAD_FRAME：%v", err)
	}
	twoTrans := color.Palette{transparent, transparent}
	double := frameOf(2, 3, twoTrans, constantFill(0))
	if err := mustEncoder(t).FrameOwned(double, 0); code(err) != "BAD_PALETTE" {
		t.Fatalf("双透明槽应 BAD_PALETTE：%v", err)
	}
	truncated := &image.Paletted{Pix: make([]byte, 3), Stride: 2, Rect: image.Rect(0, 0, 2, 3), Palette: ownedTestPalette()}
	if err := mustEncoder(t).FrameOwned(truncated, 0); code(err) != "BAD_FRAME" {
		t.Fatalf("截断像素缓冲应 BAD_FRAME：%v", err)
	}
}

func mustEncoder(t *testing.T) *Encoder {
	t.Helper()
	enc, err := NewEncoder(Config{Width: 2, Height: 3, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

// TestFrameOwnedTakesOwnershipOnlyForContiguousFrames 验证所有权边界：
// FrameOwned 对连续全幅接管索引切片（不复制）、调色板仍克隆；非连续退回复制；Frame 始终复制。
func TestFrameOwnedTakesOwnershipOnlyForContiguousFrames(t *testing.T) {
	const w, h = 4, 3
	pal := color.Palette{redOpaque, blueOpaque}
	owned, err := NewEncoder(Config{Width: w, Height: h, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	frame := frameOf(w, h, pal, func(x, y int) uint8 { return uint8((x + y) % 2) })
	if err := owned.FrameOwned(frame, 0); err != nil {
		t.Fatal(err)
	}
	if owned.held == nil || &owned.held.pix[0] != &frame.Pix[0] {
		t.Fatal("FrameOwned 对连续全幅应直接接管索引切片，不再复制")
	}
	if len(owned.held.palette) != len(pal) || &owned.held.palette[0] == &frame.Palette[0] {
		t.Fatal("FrameOwned 仍应克隆调色板，避免调用方后改影响已入帧")
	}
	// 接管后再改原切片（调用方已交出所有权）会直接反映到待写出的帧，证明没有隐藏副本。
	frame.Pix[0] = 1
	if owned.held.pix[0] != 1 {
		t.Fatal("接管切片后 held.pix 应指向同一份索引")
	}

	copying, err := NewEncoder(Config{Width: w, Height: h, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	frame2 := frameOf(w, h, pal, constantFill(0))
	if err := copying.Frame(frame2, 0); err != nil {
		t.Fatal(err)
	}
	if copying.held == nil || &copying.held.pix[0] == &frame2.Pix[0] {
		t.Fatal("Frame 应复制索引，不与调用方切片共享")
	}

	paddedEnc, err := NewEncoder(Config{Width: w, Height: h, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	padded := &image.Paletted{Pix: make([]byte, h*8), Stride: 8, Rect: image.Rect(0, 0, w, h), Palette: pal}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			padded.Pix[y*8+x] = uint8(x % 2)
		}
	}
	if err := paddedEnc.FrameOwned(padded, 0); err != nil {
		t.Fatalf("非连续帧应退回复制后成功：%v", err)
	}
	if paddedEnc.held == nil || &paddedEnc.held.pix[0] == &padded.Pix[0] {
		t.Fatal("非连续帧 FrameOwned 应退回复制，不能直接接管带行间隙的切片")
	}
	if _, err := paddedEnc.Finish(100); err != nil {
		t.Fatalf("非连续帧收尾失败：%v", err)
	}
}

func ownedBenchFrame(w, h int) *image.Paletted {
	pal := color.Palette{redOpaque, greenOpaque, blueOpaque, yellow}
	frame := image.NewPaletted(image.Rect(0, 0, w, h), pal)
	for i := range frame.Pix {
		frame.Pix[i] = byte(i % 4)
	}
	return frame
}

// BenchmarkFrameCopy800x600 原来每帧再复制一份 480KB 索引缓冲。
func BenchmarkFrameCopy800x600(b *testing.B) {
	const w, h = 800, 600
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		enc, err := NewEncoder(Config{Width: w, Height: h, MaxBytes: 40 << 20})
		if err != nil {
			b.Fatal(err)
		}
		for f := 0; f < 3; f++ {
			if err := enc.Frame(ownedBenchFrame(w, h), f*100); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// BenchmarkFrameOwned800x600 新帧归调用方所有：连续全幅直接接管，不再复制索引缓冲。
func BenchmarkFrameOwned800x600(b *testing.B) {
	const w, h = 800, 600
	frames := []*image.Paletted{ownedBenchFrame(w, h), ownedBenchFrame(w, h), ownedBenchFrame(w, h)}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		enc, err := NewEncoder(Config{Width: w, Height: h, MaxBytes: 40 << 20})
		if err != nil {
			b.Fatal(err)
		}
		for f := 0; f < 3; f++ {
			// 基准里每轮重新建新帧，模拟量化器每帧产出的新 Paletted。
			frame := image.NewPaletted(image.Rect(0, 0, w, h), frames[f].Palette)
			copy(frame.Pix, frames[f].Pix)
			if err := enc.FrameOwned(frame, f*100); err != nil {
				b.Fatal(err)
			}
		}
	}
}
