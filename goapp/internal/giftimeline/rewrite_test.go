package giftimeline

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"strings"
	"testing"
)

func encodeOpaqueGif(t *testing.T, delays []int, transparent bool) []byte {
	t.Helper()
	palette := color.Palette{
		color.RGBA{R: 255, A: 255},
		color.RGBA{G: 255, A: 255},
		color.RGBA{B: 255, A: 255},
	}
	if transparent {
		palette = append(palette, color.RGBA{A: 0})
	}
	images := make([]*image.Paletted, 0, len(delays))
	for index := range delays {
		frame := image.NewPaletted(image.Rect(0, 0, 2, 2), palette)
		// 每帧只填一个颜色索引，解码后能直接看出选了哪一源帧。
		colorIndex := uint8(index % (len(palette) - boolToInt(transparent)))
		for y := 0; y < 2; y++ {
			for x := 0; x < 2; x++ {
				frame.SetColorIndex(x, y, colorIndex)
			}
		}
		images = append(images, frame)
	}
	disposals := make([]byte, len(delays))
	for i := range disposals {
		disposals[i] = gif.DisposalNone
	}
	encoded := &gif.GIF{
		Config:    image.Config{ColorModel: palette, Width: 2, Height: 2},
		Image:     images,
		Delay:     delays,
		Disposal:  disposals,
		LoopCount: 0,
	}
	var buffer bytes.Buffer
	if err := gif.EncodeAll(&buffer, encoded); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func decodeGif(t *testing.T, data []byte) *gif.GIF {
	t.Helper()
	decoded, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("DecodeAll 失败：%v", err)
	}
	return decoded
}

func TestRewriteIdentityKeepsBytes(t *testing.T) {
	data := encodeOpaqueGif(t, []int{50, 100, 30}, false)
	timeline, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	cuts, err := Trim(timeline, 0, timeline.DurationMs)
	if err != nil {
		t.Fatal(err)
	}
	out, err := RewriteOpaqueCuts(data, cuts)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, out) {
		t.Fatal("同一时间线原样导出不应改字节")
	}
	decoded := decodeGif(t, out)
	if len(decoded.Image) != 3 || decoded.Delay[0] != 50 || decoded.Delay[1] != 100 || decoded.Delay[2] != 30 {
		t.Fatalf("解码帧/时长不对：%d %+v", len(decoded.Image), decoded.Delay)
	}
	if !strings.Contains(string(out), "NETSCAPE2.0") {
		t.Fatal("合法循环扩展被丢掉")
	}
}

func TestRewriteTrimmedFramesAndColors(t *testing.T) {
	data := encodeOpaqueGif(t, []int{50, 100, 30}, false)
	timeline, _ := Parse(data)
	cuts, _ := Trim(timeline, 200, 1600)
	out, err := RewriteOpaqueCuts(data, cuts)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > len(data) {
		t.Fatal("导出不应比原文件更大")
	}
	decoded := decodeGif(t, out)
	if len(decoded.Image) != 3 {
		t.Fatalf("帧数 = %d", len(decoded.Image))
	}
	wantDelays := []int{30, 100, 10}
	for i, want := range wantDelays {
		if decoded.Delay[i] != want {
			t.Fatalf("第 %d 帧 delay = %d, want %d", i, decoded.Delay[i], want)
		}
	}
	wantIndexes := []uint8{0, 1, 2}
	for i, want := range wantIndexes {
		if index := decoded.Image[i].ColorIndexAt(0, 0); index != want {
			t.Fatalf("第 %d 帧颜色索引 = %d, want %d", i, index, want)
		}
	}
}

func TestRewriteAfterRemoveUsesSourceFrames(t *testing.T) {
	data := encodeOpaqueGif(t, []int{50, 100, 30, 20}, false)
	timeline, _ := Parse(data)
	next, err := Remove(timeline, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	cuts, err := Trim(next, 0, next.DurationMs)
	if err != nil {
		t.Fatal(err)
	}
	out, err := RewriteOpaqueCuts(data, cuts)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) >= len(data) {
		t.Fatal("整帧删除后导出应更小")
	}
	decoded := decodeGif(t, out)
	if len(decoded.Image) != 3 {
		t.Fatalf("帧数 = %d", len(decoded.Image))
	}
	wantDelays := []int{100, 30, 20}
	wantIndexes := []uint8{1, 2, 0}
	for i := range wantDelays {
		if decoded.Delay[i] != wantDelays[i] {
			t.Fatalf("delay[%d] = %d, want %d", i, decoded.Delay[i], wantDelays[i])
		}
		if got := decoded.Image[i].ColorIndexAt(0, 0); got != wantIndexes[i] {
			t.Fatalf("颜色[%d] = %d, want %d（source index 未回落）", i, got, wantIndexes[i])
		}
	}
	parsed, err := Parse(out)
	if err != nil || parsed.DurationMs != 1500 || len(parsed.Frames) != 3 {
		t.Fatalf("导出结果再解析 = %+v,%v", parsed, err)
	}
}

func TestRewriteRejectsTransparentFrames(t *testing.T) {
	data := encodeOpaqueGif(t, []int{50, 100}, true)
	if _, err := Parse(data); err != nil {
		t.Fatalf("透明 GIF 解析应放行：%v", err)
	}
	if _, err := RewriteOpaqueCuts(data, []Cut{{Index: 0, DurationMs: 500}}); err == nil ||
		!strings.Contains(err.Error(), "透明") {
		t.Fatalf("透明帧应拒绝，得到 %v", err)
	}
}

func TestRewriteRejectsBadCuts(t *testing.T) {
	data := gifFixture([]int{500, 1000, 300}, 2, 2)
	base := []Cut{
		{Index: 0, ElapsedMs: 0, DurationMs: 500},
		{Index: 1, ElapsedMs: 500, DurationMs: 1000},
		{Index: 2, ElapsedMs: 1500, DurationMs: 300},
	}
	cases := []struct {
		name string
		cuts []Cut
	}{
		{"空 cuts", nil},
		{"索引越界", []Cut{{Index: 3, DurationMs: 10}}},
		{"负索引", []Cut{{Index: -1, DurationMs: 10}}},
		{"重复索引", []Cut{{Index: 0, ElapsedMs: 0, DurationMs: 500}, {Index: 0, ElapsedMs: 500, DurationMs: 100}}},
		{"乱序", []Cut{{Index: 1, ElapsedMs: 0, DurationMs: 1000}, {Index: 0, ElapsedMs: 1000, DurationMs: 500}}},
		{"elapsed 不连续", []Cut{{Index: 0, ElapsedMs: 10, DurationMs: 500}}},
		{"非 10ms 刻度", []Cut{{Index: 0, ElapsedMs: 0, DurationMs: 25}}},
		{"超过原帧", []Cut{{Index: 0, ElapsedMs: 0, DurationMs: 510}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if out, err := RewriteOpaqueCuts(data, tc.cuts); err == nil || out != nil {
				t.Fatalf("坏 cuts 应拒绝且无输出：%+v,%v", out, err)
			}
		})
	}
	if _, err := RewriteOpaqueCuts(data[:len(data)-1], base); err == nil {
		t.Fatal("坏 GIF 数据应拒绝")
	}
}

func TestRewritePreservesHeaderAndImageBytes(t *testing.T) {
	data := gifFixture([]int{500, 1000}, 2, 2)
	cuts := []Cut{{Index: 1, ElapsedMs: 0, DurationMs: 1000}}
	out, err := RewriteOpaqueCuts(data, cuts)
	if err != nil {
		t.Fatal(err)
	}
	// 头（含全局颜色表）必须逐字节一致。
	_, extensions, spans, err := parseDetailed(data)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out[:headerEnd(extensions, spans)], data[:headerEnd(extensions, spans)]) {
		t.Fatal("GIF 头/全局颜色表被改动")
	}
	if !bytes.HasSuffix(out, []byte{0x3b}) {
		t.Fatal("缺少 trailer")
	}
	// 选中帧的图像描述与 LZW 块必须原样保留。
	wantImage := data[spans[1].image.start:spans[1].image.end]
	if !bytes.Contains(out, wantImage) {
		t.Fatal("选中帧图像字节丢失")
	}
	// delay 字段按 cut 改写（1000ms = 100cs）。
	gceStart := -1
	for i := 0; i+8 <= len(out); i++ {
		if out[i] == 0x21 && out[i+1] == 0xf9 {
			gceStart = i
			break
		}
	}
	if gceStart < 0 || out[gceStart+4] != 100 || out[gceStart+5] != 0 {
		t.Fatalf("delay 未按 cut 改写：gce=%d", gceStart)
	}
}
