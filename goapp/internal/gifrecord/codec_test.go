package gifrecord

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"testing"

	"goapp/internal/giftimeline"
)

var (
	redOpaque   = color.RGBA{R: 255, A: 255}
	greenOpaque = color.RGBA{G: 255, A: 255}
	blueOpaque  = color.RGBA{B: 255, A: 255}
	yellow      = color.RGBA{R: 255, G: 255, A: 255}
	transparent = color.RGBA{A: 0}
)

func frameOf(width, height int, palette color.Palette, fill func(x, y int) uint8) *image.Paletted {
	image := image.NewPaletted(image.Rect(0, 0, width, height), palette)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			image.SetColorIndex(x, y, fill(x, y))
		}
	}
	return image
}

func constantFill(index uint8) func(int, int) uint8 {
	return func(int, int) uint8 { return index }
}

func decodeAll(t *testing.T, data []byte) *gif.GIF {
	t.Helper()
	decoded, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("image/gif 解不开：%v", err)
	}
	return decoded
}

type scannedFrame struct {
	local       bool
	transparent bool
	delayCs     int
	index       int
}

func scanGif(t *testing.T, data []byte) (gct bool, loop int, frames []scannedFrame, trailer bool) {
	t.Helper()
	if len(data) < 13 || string(data[:6]) != "GIF89a" {
		t.Fatalf("不是 GIF89a：%q", data)
	}
	packed := data[10]
	gct = packed&0x80 != 0
	cursor := 13
	if gct {
		cursor += 3 * (1 << ((packed & 7) + 1))
	}
	pending := false
	current := scannedFrame{}
	for cursor < len(data) {
		marker := data[cursor]
		cursor++
		switch marker {
		case 0x3b:
			trailer = true
		case 0x21:
			label := data[cursor]
			cursor++
			if label == 0xf9 {
				if cursor+5 > len(data) || data[cursor] != 4 {
					t.Fatal("坏 GCE")
				}
				flags := data[cursor+1]
				current.delayCs = int(data[cursor+2]) | int(data[cursor+3])<<8
				current.transparent = flags&1 != 0
				current.index = len(frames)
				pending = true
				cursor += 5
				if cursor >= len(data) || data[cursor] != 0 {
					t.Fatal("GCE 缺终止符")
				}
				cursor++
				continue
			}
			size := int(data[cursor])
			cursor++
			id := string(data[cursor : cursor+size])
			cursor += size
			start := cursor
			for cursor < len(data) {
				blockSize := int(data[cursor])
				cursor++
				if blockSize == 0 {
					break
				}
				cursor += blockSize
			}
			if label == 0xff && id == "NETSCAPE2.0" && data[start] == 3 && data[start+1] == 1 {
				loop = int(data[start+2]) | int(data[start+3])<<8
			}
		case 0x2c:
			if cursor+9 > len(data) {
				t.Fatal("坏图像描述")
			}
			flags := data[cursor+8]
			current.local = flags&0x80 != 0
			cursor += 9
			if current.local {
				cursor += 3 * (1 << ((flags & 7) + 1))
			}
			if cursor >= len(data) {
				t.Fatal("缺 LZW 头")
			}
			cursor++
			for cursor < len(data) {
				blockSize := int(data[cursor])
				cursor++
				if blockSize == 0 {
					break
				}
				cursor += blockSize
			}
			if !pending {
				t.Fatal("图像前缺 GCE")
			}
			frames = append(frames, current)
			pending = false
			continue
		default:
			t.Fatalf("未知块 0x%02x", marker)
		}
	}
	if !trailer {
		t.Fatal("缺 trailer")
	}
	return gct, loop, frames, trailer
}

func TestSingleStaticFrame(t *testing.T) {
	encoder, err := NewEncoder(Config{Width: 2, Height: 2, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if err := encoder.Frame(frameOf(2, 2, color.Palette{redOpaque}, constantFill(0)), 0); err != nil {
		t.Fatal(err)
	}
	data, err := encoder.Finish(500)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(data, []byte("GIF89a")) || data[len(data)-1] != 0x3b {
		t.Fatal("头/trailer 不对")
	}
	if !bytes.Contains(data, []byte("NETSCAPE2.0")) {
		t.Fatal("缺少无限循环扩展")
	}
	gct, loop, frames, _ := scanGif(t, data)
	if !gct || loop != 0 || len(frames) != 1 || frames[0].delayCs != 50 ||
		frames[0].transparent || frames[0].local {
		t.Fatalf("结构 = gct:%v loop:%d frames:%+v", gct, loop, frames)
	}
	decoded := decodeAll(t, data)
	if len(decoded.Image) != 1 || decoded.Delay[0] != 50 {
		t.Fatalf("解码 = %d %+v", len(decoded.Image), decoded.Delay)
	}
	if got := decoded.Image[0].At(0, 0); got != (color.RGBA{R: 255, A: 255}) {
		t.Fatalf("颜色 = %v", got)
	}
	timeline, err := giftimeline.Parse(data)
	if err != nil || timeline.DurationMs != 500 || len(timeline.Frames) != 1 {
		t.Fatalf("giftimeline.Parse = %+v,%v", timeline, err)
	}
}

func TestChangingFramesUseLocalPalette(t *testing.T) {
	encoder, _ := NewEncoder(Config{Width: 4, Height: 4, MaxBytes: 1 << 20})
	if err := encoder.Frame(frameOf(4, 4, color.Palette{redOpaque, blueOpaque}, constantFill(0)), 0); err != nil {
		t.Fatal(err)
	}
	if err := encoder.Frame(frameOf(4, 4, color.Palette{greenOpaque, yellow}, constantFill(1)), 300); err != nil {
		t.Fatal(err)
	}
	data, err := encoder.Finish(1000)
	if err != nil {
		t.Fatal(err)
	}
	_, _, frames, _ := scanGif(t, data)
	if len(frames) != 2 || frames[0].delayCs != 30 || frames[1].delayCs != 70 {
		t.Fatalf("delay = %+v", frames)
	}
	if frames[0].local || !frames[1].local {
		t.Fatalf("首帧应用 GCT、后续用局部调色板：%+v", frames)
	}
	decoded := decodeAll(t, data)
	if len(decoded.Image) != 2 || decoded.Delay[0] != 30 || decoded.Delay[1] != 70 {
		t.Fatalf("解码 = %+v", decoded.Delay)
	}
	if got := decoded.Image[0].At(0, 0); got != (color.RGBA{R: 255, A: 255}) {
		t.Fatalf("第一帧颜色 = %v", got)
	}
	if got := decoded.Image[1].At(0, 0); got != (color.RGBA{R: 255, G: 255, A: 255}) {
		t.Fatalf("第二帧局部调色板颜色 = %v", got)
	}
}

func TestRoundingDoesNotAccumulate(t *testing.T) {
	encoder, _ := NewEncoder(Config{Width: 4, Height: 4, MaxBytes: 1 << 20})
	for index := 0; index < 4; index++ {
		fill := uint8(0)
		if index%2 == 1 {
			fill = 1
		}
		if err := encoder.Frame(frameOf(4, 4, color.Palette{redOpaque, blueOpaque}, constantFill(fill)), index*100); err != nil {
			t.Fatal(err)
		}
	}
	data, err := encoder.Finish(400)
	if err != nil {
		t.Fatal(err)
	}
	_, _, frames, _ := scanGif(t, data)
	want := []int{10, 10, 10, 10}
	for i, frame := range frames {
		if frame.delayCs != want[i] {
			t.Fatalf("delay = %+v", frames)
		}
	}
}

func TestSameTimestampKeepsMinimumDelay(t *testing.T) {
	encoder, _ := NewEncoder(Config{Width: 2, Height: 2, MaxBytes: 1 << 20})
	if err := encoder.Frame(frameOf(2, 2, color.Palette{redOpaque}, constantFill(0)), 0); err != nil {
		t.Fatal(err)
	}
	if err := encoder.Frame(frameOf(2, 2, color.Palette{blueOpaque}, constantFill(0)), 0); err != nil {
		t.Fatal(err)
	}
	data, err := encoder.Finish(100)
	if err != nil {
		t.Fatal(err)
	}
	_, _, frames, _ := scanGif(t, data)
	if len(frames) != 2 || frames[0].delayCs != 1 || frames[1].delayCs != 9 {
		t.Fatalf("delay = %+v", frames)
	}
	total := 0
	for _, frame := range frames {
		total += frame.delayCs
	}
	if total != 10 {
		t.Fatalf("总时长 = %dcs", total)
	}
}

func TestFinishWithoutFramesAndStateRules(t *testing.T) {
	encoder, _ := NewEncoder(Config{Width: 2, Height: 2, MaxBytes: 1 << 20})
	if data, err := encoder.Finish(100); err == nil || data != nil {
		t.Fatalf("空 finish 应拒绝：%+v,%v", data, err)
	} else if code(err) != "NO_FRAMES" {
		t.Fatalf("code = %v", err)
	}
	if err := encoder.Frame(frameOf(2, 2, color.Palette{redOpaque}, constantFill(0)), 0); err != nil {
		t.Fatal(err)
	}
	if data, err := encoder.Finish(100); err != nil || data == nil {
		t.Fatalf("正常 finish = %v,%v", data, err)
	}
	if err := encoder.Frame(frameOf(2, 2, color.Palette{blueOpaque}, constantFill(0)), 200); code(err) != "FINISHED" {
		t.Fatalf("结束后加帧 = %v", err)
	}
	if data, err := encoder.Finish(300); err == nil || data != nil || code(err) != "FINISHED" {
		t.Fatalf("重复 finish = %v,%v", data, err)
	}
	encoder.Cancel() // 结束后取消是空操作，不该 panic。
}

func TestCancelPoisonState(t *testing.T) {
	encoder, _ := NewEncoder(Config{Width: 2, Height: 2, MaxBytes: 1 << 20})
	encoder.Cancel()
	encoder.Cancel()
	if err := encoder.Frame(frameOf(2, 2, color.Palette{redOpaque}, constantFill(0)), 0); code(err) != "CANCELLED" {
		t.Fatalf("取消后加帧 = %v", err)
	}
	if data, err := encoder.Finish(100); err == nil || data != nil || code(err) != "CANCELLED" {
		t.Fatalf("取消后 finish = %v,%v", data, err)
	}
}

func TestConfigBoundaries(t *testing.T) {
	badSizes := [][2]int{{0, 2}, {2, 0}, {-2, 2}, {4097, 1}, {1, 4097}, {4096, 4097}, {2000, 2001}, {2048, 2048}}
	for _, size := range badSizes {
		if _, err := NewEncoder(Config{Width: size[0], Height: size[1], MaxBytes: 1024}); code(err) != "BAD_SIZE" {
			t.Fatalf("%v 应 BAD_SIZE，得到 %v", size, err)
		}
	}
	for _, maxBytes := range []int{0, -1, 48*1024*1024 + 1} {
		if _, err := NewEncoder(Config{Width: 2, Height: 2, MaxBytes: maxBytes}); code(err) != "BAD_MAX_BYTES" {
			t.Fatalf("maxBytes=%d 应 BAD_MAX_BYTES，得到 %v", maxBytes, err)
		}
	}
	if _, err := NewEncoder(Config{Width: 4096, Height: 976, MaxBytes: 1024}); err != nil {
		t.Fatal(err)
	}
	if _, err := NewEncoder(Config{Width: 2000, Height: 2000, MaxBytes: 1024}); err != nil {
		t.Fatal(err)
	}
}

func TestFrameValidation(t *testing.T) {
	encoder, _ := NewEncoder(Config{Width: 2, Height: 2, MaxBytes: 1 << 20})
	if err := encoder.Frame(nil, 0); code(err) != "BAD_FRAME" {
		t.Fatalf("nil 帧 = %v", err)
	}
	offset := image.NewPaletted(image.Rect(1, 0, 3, 2), color.Palette{redOpaque})
	if err := encoder.Frame(offset, 0); code(err) != "BAD_FRAME" {
		t.Fatalf("偏移边界 = %v", err)
	}
	doubleTransparent := color.Palette{transparent, color.RGBA{R: 1, A: 0}}
	if err := encoder.Frame(frameOf(2, 2, doubleTransparent, constantFill(0)), 0); code(err) != "BAD_PALETTE" {
		t.Fatalf("双透明 = %v", err)
	}
	partial := color.Palette{color.RGBA{R: 255, A: 128}}
	if err := encoder.Frame(frameOf(2, 2, partial, constantFill(0)), 0); code(err) != "BAD_PALETTE" {
		t.Fatalf("半透明 = %v", err)
	}
	single := color.Palette{redOpaque}
	badIndex := frameOf(2, 2, single, constantFill(0))
	badIndex.Pix[0] = 1
	if err := encoder.Frame(badIndex, 0); code(err) != "BAD_FRAME" {
		t.Fatalf("索引越界 = %v", err)
	}
	truncated := &image.Paletted{Rect: image.Rect(0, 0, 2, 2), Stride: 1, Pix: []byte{0, 0}, Palette: color.Palette{redOpaque}}
	if err := encoder.Frame(truncated, 0); code(err) != "BAD_FRAME" {
		t.Fatalf("缓冲不完整 = %v", err)
	}
}

func TestFrameLargeStrideAndLastRowWithoutPadding(t *testing.T) {
	encoder, _ := NewEncoder(Config{Width: 2, Height: 2, MaxBytes: 1024})
	img := &image.Paletted{Rect: image.Rect(0, 0, 2, 2), Stride: 1 << 62, Pix: []byte{0, 0, 0, 0}, Palette: color.Palette{redOpaque}}
	if err := encoder.Frame(img, 0); code(err) != "BAD_FRAME" {
		t.Fatalf("极大 stride = %v", err)
	}
	img.Stride = 3
	img.Pix = []byte{0, 0, 255, 0, 0}
	if err := encoder.Frame(img, 0); err != nil {
		t.Fatalf("末行不要求填充：%v", err)
	}
}

func TestTimeBounds(t *testing.T) {
	encoder, _ := NewEncoder(Config{Width: 2, Height: 2, MaxBytes: 1 << 20})
	if err := encoder.Frame(frameOf(2, 2, color.Palette{redOpaque}, constantFill(0)), 100); err != nil {
		t.Fatal(err)
	}
	bad := []int{-1, 30001}
	for _, value := range bad {
		if err := encoder.Frame(frameOf(2, 2, color.Palette{blueOpaque}, constantFill(0)), value); code(err) != "BAD_ELAPSED" {
			t.Fatalf("elapsed %d = %v", value, err)
		}
	}
	if err := encoder.Frame(frameOf(2, 2, color.Palette{blueOpaque}, constantFill(0)), 99); code(err) != "TIME_BACKWARDS" {
		t.Fatalf("回退 = %v", err)
	}
	if data, err := encoder.Finish(31001); err == nil || data != nil || code(err) != "BAD_ELAPSED" {
		t.Fatalf("finish 越界 = %v,%v", data, err)
	}
	if data, err := encoder.Finish(99); err == nil || data != nil || code(err) != "TIME_BACKWARDS" {
		t.Fatalf("finish 回退 = %v,%v", data, err)
	}
	data, err := encoder.Finish(31000)
	if err != nil {
		t.Fatal(err)
	}
	_, _, frames, _ := scanGif(t, data)
	if len(frames) != 1 || frames[0].delayCs != 3100 {
		t.Fatalf("单帧到 31000ms = %+v", frames)
	}
}

func TestMaxBytesRejectsWithoutHalfOutput(t *testing.T) {
	encoder, _ := NewEncoder(Config{Width: 2, Height: 2, MaxBytes: 48})
	if err := encoder.Frame(frameOf(2, 2, color.Palette{redOpaque}, constantFill(0)), 0); err != nil {
		t.Fatal(err)
	}
	if data, err := encoder.Finish(100); err == nil || data != nil || code(err) != "MAX_BYTES" {
		t.Fatalf("超预算 = %v,%v", data, err)
	}
	if err := encoder.Frame(frameOf(2, 2, color.Palette{blueOpaque}, constantFill(0)), 200); err == nil {
		t.Fatalf("失败后状态应保持拒绝：%v", err)
	}
}

func TestRoundedTransparentFramePreserved(t *testing.T) {
	palette := color.Palette{redOpaque, greenOpaque, transparent}
	masked := func(index uint8) func(int, int) uint8 {
		return func(x, y int) uint8 {
			if x == 0 && y == 0 {
				return 2
			}
			return index
		}
	}
	encoder, _ := NewEncoder(Config{Width: 24, Height: 24, MaxBytes: 1 << 20})
	if err := encoder.Frame(frameOf(24, 24, palette, masked(0)), 0); err != nil {
		t.Fatal(err)
	}
	if err := encoder.Frame(frameOf(24, 24, palette, masked(1)), 100); err != nil {
		t.Fatal(err)
	}
	data, err := encoder.Finish(300)
	if err != nil {
		t.Fatal(err)
	}
	_, _, frames, _ := scanGif(t, data)
	if len(frames) != 2 || !frames[0].transparent || !frames[1].transparent ||
		frames[0].delayCs != 10 || frames[1].delayCs != 20 {
		t.Fatalf("透明帧结构 = %+v", frames)
	}
	decoded := decodeAll(t, data)
	if len(decoded.Image) != 2 {
		t.Fatalf("解码帧数 = %d", len(decoded.Image))
	}
	if got := decoded.Image[0].ColorIndexAt(0, 0); got != 2 {
		t.Fatalf("圆角透明索引 = %d", got)
	}
	if _, _, _, alpha := decoded.Image[0].Palette[2].RGBA(); alpha != 0 {
		t.Fatalf("解码后透明色 alpha 非 0")
	}
	if _, err := giftimeline.Parse(data); err != nil {
		t.Fatalf("透明输出应能被 giftimeline.Parse 读取：%v", err)
	}
}

func TestFrameLimit512(t *testing.T) {
	encoder, _ := NewEncoder(Config{Width: 1, Height: 1, MaxBytes: 48 * 1024 * 1024})
	palette := color.Palette{redOpaque, blueOpaque}
	for index := 0; index < maxFrames; index++ {
		fill := uint8(0)
		if index%2 == 1 {
			fill = 1
		}
		if err := encoder.Frame(frameOf(1, 1, palette, constantFill(fill)), index*10); err != nil {
			t.Fatalf("第 %d 帧：%v", index, err)
		}
	}
	if err := encoder.Frame(frameOf(1, 1, palette, constantFill(0)), maxFrames*10); code(err) != "FRAME_LIMIT" {
		t.Fatalf("第 513 帧应拒绝，得到 %v", err)
	}
	data, err := encoder.Finish(maxFrames * 10)
	if err != nil {
		t.Fatal(err)
	}
	_, _, frames, _ := scanGif(t, data)
	if len(frames) != maxFrames {
		t.Fatalf("帧数 = %d", len(frames))
	}
	if _, err := giftimeline.Parse(data); err != nil {
		t.Fatalf("512 帧导出应可被 giftimeline.Parse 读取：%v", err)
	}
}

func code(err error) string {
	if err == nil {
		return ""
	}
	if typed, ok := err.(*Error); ok {
		return typed.Code
	}
	return "OTHER"
}
