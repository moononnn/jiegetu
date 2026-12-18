package gifrecord

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"reflect"
	"testing"
)

func opaquePalette(count int) color.Palette {
	out := make(color.Palette, count)
	for i := range out {
		out[i] = color.RGBA{R: uint8(i * 7), G: uint8(i * 13), B: uint8(i * 29), A: 255}
	}
	return out
}

func mustRoundMask(t *testing.T, width, height int) *RoundMask {
	t.Helper()
	mask, err := NewRoundMask(width, height)
	if err != nil {
		t.Fatal(err)
	}
	return mask
}

func TestRoundMaskRejectsInvalidSize(t *testing.T) {
	for _, size := range []image.Point{{X: -1, Y: 30}, {X: 4097, Y: 1}, {X: 2048, Y: 2048}} {
		if mask, err := NewRoundMask(size.X, size.Y); mask != nil || code(err) != "BAD_SIZE" {
			t.Fatalf("尺寸 %v 应拒绝，得到 %v, %v", size, mask, err)
		}
	}
	if _, _, err := mustRoundMask(t, 1, 1).Apply(nil); code(err) != "BAD_FRAME" {
		t.Fatalf("无裁切也必须匹配遮罩尺寸：%v", err)
	}
}

func TestRoundMaskReusesInputWhenNoCuts(t *testing.T) {
	for _, size := range [][2]int{{1, 1}, {2, 2}, {3, 3}, {10, 10}, {29, 29}} {
		mask := mustRoundMask(t, size[0], size[1])
		if mask.HasCuts() {
			t.Fatalf("%v 小尺寸不该有裁切", size)
		}
		frame := image.NewPaletted(image.Rect(0, 0, size[0], size[1]), opaquePalette(2))
		got, index, err := mask.Apply(frame)
		if err != nil || got != frame || index != -1 {
			t.Fatalf("%v 无裁切应复用输入：%p/%p index=%d err=%v", size, got, frame, index, err)
		}
	}
}

func TestRoundMaskCutPositionsSymmetryAndReuse(t *testing.T) {
	mask := mustRoundMask(t, 240, 240)
	if !mask.HasCuts() || mask.Radius() != 8 {
		t.Fatalf("240×240 radius/cuts = %v/%v", mask.Radius(), mask.HasCuts())
	}
	seen := map[int]int{}
	for _, position := range mask.cuts {
		seen[position]++
		if seen[position] > 1 {
			t.Fatalf("裁切位置重复：%d", position)
		}
	}
	// 四角镜像：每个 cut 的四个对称位置都在。
	count := len(mask.cuts)
	for _, position := range append([]int(nil), mask.cuts...) {
		x, y := position%240, position/240
		pairs := [][2]int{{x, 239 - y}, {239 - x, y}, {239 - x, 239 - y}}
		for _, pair := range pairs {
			if seen[pair[1]*240+pair[0]] == 0 {
				t.Fatalf("缺少镜像裁切 (%d,%d)", pair[0], pair[1])
			}
		}
	}
	if count == 0 {
		t.Fatal("应有裁切")
	}
}

func TestApplyDoesNotMutateCaller(t *testing.T) {
	width, height := 240, 240
	mask := mustRoundMask(t, width, height)
	palette := opaquePalette(3)
	frame := image.NewPaletted(image.Rect(0, 0, width, height), palette)
	for i := range frame.Pix {
		frame.Pix[i] = 1
	}
	beforePalette := append(color.Palette(nil), frame.Palette...)
	beforePix := append([]byte(nil), frame.Pix...)

	out, index, err := mask.Apply(frame)
	if err != nil {
		t.Fatal(err)
	}
	if out == frame {
		t.Fatal("有裁切时必须复制新帧")
	}
	if index != len(palette) {
		t.Fatalf("透明索引 = %d, want %d", index, len(palette))
	}
	if !reflect.DeepEqual(frame.Palette, beforePalette) || !reflect.DeepEqual(frame.Pix, beforePix) {
		t.Fatal("调用方调色板或像素被修改")
	}
	if len(out.Palette) != len(palette)+1 {
		t.Fatalf("新调色板长度 = %d", len(out.Palette))
	}
	transparent := out.Palette[index]
	if _, _, _, alpha := transparent.RGBA(); alpha != 0 {
		t.Fatal("追加色不是全透明")
	}
	for _, position := range mask.cuts {
		if out.Pix[position] != byte(index) {
			t.Fatalf("位置 %d 未设为透明索引", position)
		}
	}
	// 非切角中心保持原索引。
	if out.Pix[height/2*width+width/2] != 1 {
		t.Fatal("中心像素被误改")
	}
}

func TestApplyThroughEncoderDecodeChecksCorners(t *testing.T) {
	const width, height = 240, 240
	mask := mustRoundMask(t, width, height)
	palette := opaquePalette(2)
	encoder, err := NewEncoder(Config{Width: width, Height: height, MaxBytes: 48 * 1024 * 1024})
	if err != nil {
		t.Fatal(err)
	}
	first := image.NewPaletted(image.Rect(0, 0, width, height), palette)
	second := image.NewPaletted(image.Rect(0, 0, width, height), palette)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			index := uint8((x + y) % 2)
			first.SetColorIndex(x, y, index)
			second.SetColorIndex(x, y, 1-index)
		}
	}
	maskedFirst, _, err := mask.Apply(first)
	if err != nil {
		t.Fatal(err)
	}
	maskedSecond, _, err := mask.Apply(second)
	if err != nil {
		t.Fatal(err)
	}
	if err := encoder.Frame(maskedFirst, 0); err != nil {
		t.Fatal(err)
	}
	if err := encoder.Frame(maskedSecond, 100); err != nil {
		t.Fatal(err)
	}
	data, err := encoder.Finish(300)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded.Image) != 2 || decoded.Delay[0] != 10 || decoded.Delay[1] != 20 {
		t.Fatalf("解码 = %d %+v", len(decoded.Image), decoded.Delay)
	}
	transparentIndex := len(palette)
	if got := decoded.Image[0].ColorIndexAt(0, 0); got != uint8(transparentIndex) {
		t.Fatalf("左上角透明索引 = %d, want %d", got, transparentIndex)
	}
	if got := decoded.Image[1].ColorIndexAt(0, 0); got != uint8(transparentIndex) {
		t.Fatalf("第二帧左上角透明索引 = %d", got)
	}
	center := decoded.Image[0].ColorIndexAt(width/2, height/2)
	if center >= uint8(transparentIndex) {
		t.Fatalf("中心不应透明：%d", center)
	}
	if _, _, _, alpha := decoded.Image[0].Palette[transparentIndex].RGBA(); alpha != 0 {
		t.Fatal("解码后透明槽 alpha 非 0")
	}
}

func TestApplyRejectsBadFrames(t *testing.T) {
	mask := mustRoundMask(t, 240, 240)
	offset := image.NewPaletted(image.Rect(1, 0, 241, 240), opaquePalette(2))
	if _, _, err := mask.Apply(offset); code(err) != "BAD_FRAME" {
		t.Fatalf("偏移边界 = %v", err)
	}
	if _, _, err := mask.Apply(nil); code(err) != "BAD_FRAME" {
		t.Fatalf("nil = %v", err)
	}
	empty := image.NewPaletted(image.Rect(0, 0, 240, 240), color.Palette{})
	if _, _, err := mask.Apply(empty); code(err) != "BAD_PALETTE" {
		t.Fatalf("空调色板 = %v", err)
	}
	full := image.NewPaletted(image.Rect(0, 0, 240, 240), opaquePalette(256))
	if _, _, err := mask.Apply(full); code(err) != "BAD_PALETTE" {
		t.Fatalf("256 色无预留 = %v", err)
	}
	transparentInput := opaquePalette(2)
	transparentInput[0] = color.RGBA{}
	withTransparent := image.NewPaletted(image.Rect(0, 0, 240, 240), transparentInput)
	if _, _, err := mask.Apply(withTransparent); code(err) != "BAD_PALETTE" {
		t.Fatalf("输入含透明 = %v", err)
	}
	partial := color.Palette{color.RGBA{R: 255, A: 128}, color.RGBA{B: 255, A: 255}}
	partialFrame := image.NewPaletted(image.Rect(0, 0, 240, 240), partial)
	if _, _, err := mask.Apply(partialFrame); code(err) != "BAD_PALETTE" {
		t.Fatalf("半透明输入 = %v", err)
	}
	truncated := &image.Paletted{Rect: image.Rect(0, 0, 240, 240), Stride: 239,
		Pix: make([]byte, 239*240), Palette: opaquePalette(2)}
	if _, _, err := mask.Apply(truncated); code(err) != "BAD_FRAME" {
		t.Fatalf("缓冲不完整 = %v", err)
	}
}

func TestApplyChecksPixelIndices(t *testing.T) {
	mask := mustRoundMask(t, 240, 240)
	frame := image.NewPaletted(image.Rect(0, 0, 240, 240), opaquePalette(2))
	frame.Pix[0] = 7
	if _, _, err := mask.Apply(frame); code(err) != "BAD_FRAME" {
		t.Fatalf("像素越界 = %v", err)
	}
}
