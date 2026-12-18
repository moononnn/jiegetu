package scroll

import (
	"image"
	"testing"
)

func testHash(a, b int) uint32 {
	x := int32(a+7) * 17389
	y := int32(b+13) * 31337
	return uint32(x ^ y)
}

func solidFrame(width, height int, value ...int) *image.NRGBA {
	v := 0
	if len(value) > 0 {
		v = value[0]
	}
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = byte(v), byte(v), byte(v), 255
	}
	return img
}

func paintPixel(frame *image.NRGBA, x, y, value int) {
	i := frame.PixOffset(x, y)
	frame.Pix[i], frame.Pix[i+1], frame.Pix[i+2] = byte(value), byte(value), byte(value)
}

func clampByte(v int) byte {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return byte(v)
}

// texturedPage 对应 test/background-model.test.mjs 的匿名程序化页面。
func texturedPage(offset, width, height, left, right int, fixed, smooth bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			wallpaper := y
			if !fixed {
				wallpaper = y + offset
			}
			var value int
			if smooth {
				value = 80 + ((x+wallpaper)%100+100)%100
			} else {
				base := 215
				if (x+wallpaper)&1 == 1 {
					base = 45
				}
				value = base + int(testHash(x, wallpaper)%24) - 12
			}
			p := y + offset
			block := p / 18
			if x >= left && x < right {
				glyph := testHash(block, (x-left)/5)%5 < 2 && x%6 < 4
				if glyph {
					value = 32
				} else {
					value = 246
				}
			}
			i := img.PixOffset(x, y)
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = clampByte(value), clampByte(value), clampByte(value), 255
		}
	}
	return img
}

func TestMirrorAndSourceRows(t *testing.T) {
	height := 60
	if got := mirrorSourceRow(height, height); got != height-1 {
		t.Fatalf("mirrorSourceRow(height) = %d", got)
	}
	if got := mirrorSourceRow(height+1, height); got != height-2 {
		t.Fatalf("mirrorSourceRow(height+1) = %d", got)
	}
	if got := backgroundSourceRow(height, height); got != height-2 {
		t.Fatalf("backgroundSourceRow(height) = %d", got)
	}
	if got := backgroundSourceRow(height, height, 40); got != height-2 {
		t.Fatalf("顶栏不应影响底部源行：%d", got)
	}
	if got := backgroundSourceRow(2*height-1, height, 40); got != 40 {
		t.Fatalf("真顶栏时应避开顶部：%d", got)
	}
}

func TestObserveRequiresNeighborhoodAndRejectsFlat(t *testing.T) {
	model, err := createBackgroundModel(8, 6)
	if err != nil {
		t.Fatal(err)
	}
	previous := solidFrame(8, 6, 128)
	current := solidFrame(8, 6, 128)
	for x := 0; x < 8; x++ {
		for y := 0; y < 6; y++ {
			v := int(testHash(x, y)%120) + 60
			paintPixel(previous, x, y, v)
			paintPixel(current, x, y, v)
		}
	}
	for _, p := range [][2]int{{3, 3}, {4, 3}, {3, 4}, {4, 4}} {
		paintPixel(previous, p[0], p[1], 246)
		paintPixel(current, p[0], p[1], 246)
	}
	paintPixel(current, 1, 1, 10)
	for round := 1; round <= confirmations; round++ {
		mask, err := observeBackground(model, previous, current, &backgroundBand{start: 0, rows: 6}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(mask) != 48 {
			t.Fatalf("mask len = %d", len(mask))
		}
		if round < confirmations && model.valid[2*8+6] != 0 {
			t.Fatalf("第 %d 次还不该确认", round)
		}
	}
	if model.valid[1*8+1] != 0 || model.valid[2*8+2] != 0 || model.valid[3*8+3] != 0 {
		t.Fatal("运动点、邻域点、纯色纸面不应成为背景")
	}
	if model.valid[2*8+6] != 1 {
		t.Fatal("连续静止且邻域不动的纹理像素应成为背景")
	}
}

func TestObserveConflictInvalidates(t *testing.T) {
	model, err := createBackgroundModel(8, 6)
	if err != nil {
		t.Fatal(err)
	}
	still := solidFrame(8, 6, 150)
	for x := 0; x < 8; x++ {
		for y := 0; y < 6; y++ {
			paintPixel(still, x, y, int(testHash(x, y)%150)+40)
		}
	}
	for round := 0; round < confirmations; round++ {
		if _, err := observeBackground(model, still, still, &backgroundBand{start: 0, rows: 0}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if model.valid[4*8+4] != 1 {
		t.Fatal("连续静止应确认背景")
	}
	changed := solidFrame(8, 6, 150)
	copy(changed.Pix, still.Pix)
	paintPixel(changed, 4, 4, 5)
	if _, err := observeBackground(model, still, changed, &backgroundBand{start: 0, rows: 0}, nil); err != nil {
		t.Fatal(err)
	}
	if model.valid[4*8+4] != 1 {
		t.Fatal("单次移动遮挡应保留历史背景")
	}
	if _, err := observeBackground(model, changed, changed, &backgroundBand{start: 0, rows: 0}, nil); err != nil {
		t.Fatal(err)
	}
	if model.valid[4*8+4] != 0 {
		t.Fatal("同坐标两种静止值应退回待确认")
	}
	if backgroundReady(model) {
		t.Fatal("画幅太小的模型不应启用延展")
	}
}

func TestExtendOnlyMaskedTrustedPixels(t *testing.T) {
	model, err := createBackgroundModel(4, 20)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4*20; i++ {
		model.valid[i] = 1
		model.validCount++
	}
	for y := 0; y < 20; y++ {
		for x := 0; x < 4; x++ {
			i := (y*4 + x) * 4
			model.data[i], model.data[i+1], model.data[i+2] = byte(y+100), byte(y+100), byte(y+100)
		}
	}
	seed := solidFrame(4, 20, 42)
	strip := solidFrame(4, 5, 200)
	mask := make([]byte, 4*5)
	mask[1], mask[2] = 1, 1
	paintPixel(strip, 1, 0, 115)
	chunks := []backgroundChunk{
		{height: 20, frame: seed},
		{height: 5, frame: strip, mask: mask, sourceStart: 15},
	}
	result := extendBackground(chunks, model, 20, 2, nil)
	if !result.active || result.rows != 1 || result.pixels != 1 {
		t.Fatalf("result = %+v", result)
	}
	local := backgroundSourceRow(20, 20)
	if got := strip.Pix[4]; got != byte(local+100) {
		t.Fatalf("掩码内背景像素 = %d，应为 %d", got, local+100)
	}
	if strip.Pix[0] != 200 || strip.Pix[8] != 200 {
		t.Fatal("掩码外或颜色不符的像素必须原样保留")
	}
	if strip.Pix[3] != 255 {
		t.Fatal("alpha 不动")
	}
	if chunks[1].mask != nil {
		t.Fatal("收尾后应释放掩码")
	}
}

func TestExtendStats(t *testing.T) {
	model, err := createBackgroundModel(6, 20)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6*20; i++ {
		model.valid[i] = 1
		model.validCount++
	}
	for y := 0; y < 20; y++ {
		for x := 0; x < 6; x++ {
			i := (y*6 + x) * 4
			model.data[i], model.data[i+1], model.data[i+2] = byte(y+100), byte(y+100), byte(y+100)
		}
	}
	model.movingColumns[5] = 1
	seed := solidFrame(6, 20, 42)
	strip := solidFrame(6, 1, 200)
	mask := make([]byte, 6)
	for _, x := range []int{1, 2, 3, 4} {
		mask[x] = 1
	}
	paintPixel(strip, 3, 0, 130)
	paintPixel(strip, 4, 0, 115)
	target := 15 * 6
	source := backgroundSourceRow(20, 20) * 6
	model.valid[target+1] = 0
	model.validCount--
	model.valid[source+2] = 0
	model.validCount--
	chunks := []backgroundChunk{
		{height: 20, frame: seed},
		{height: 1, frame: strip, mask: mask, sourceStart: 15},
		{height: 4, frame: solidFrame(6, 4)},
	}
	result := extendBackground(chunks, model, 20, 2, nil)
	if !result.active || result.rows != 1 || result.pixels != 1 {
		t.Fatalf("result = %+v", result)
	}
	if strip.Pix[16] != 118 {
		t.Fatalf("唯一写入 = %d", strip.Pix[16])
	}
	if strip.Pix[0] != 200 {
		t.Fatal("拒绝的像素原样保留")
	}
	stats := summarizeBackground(model).extend
	want := backgroundExtendStats{processed: true, chunks: 3, invalidChunks: 1, movingPixels: 1,
		maskPixels: 1, targetInvalidPixels: 1, sourceInvalidPixels: 1, colorMismatchPixels: 1}
	if *stats != want {
		t.Fatalf("stats = %+v，应为 %+v", *stats, want)
	}
	fresh, _ := createBackgroundModel(6, 20)
	if summarizeBackground(fresh).extend != nil {
		t.Fatal("未调用延展不应伪造计数")
	}
	extendBackground([]backgroundChunk{{height: 20, frame: seed}}, fresh, 20, 2, nil)
	if summarizeBackground(fresh).extend.processed {
		t.Fatal("前提不满足必须 processed=false")
	}
}

func TestCreateInitializesEdgeColumns(t *testing.T) {
	m, err := createBackgroundModel(8, 6)
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range m.edgeColumns {
		if v != 1 {
			t.Fatalf("edgeColumns[%d] = %d，应为 1", i, v)
		}
	}
}

func TestCreateBudgetGuard(t *testing.T) {
	if _, err := createBackgroundModel(1001, 1000); err == nil {
		t.Fatal("超过 1M 应拒绝")
	}
	if _, err := createBackgroundModel(1000, 1000); err != nil {
		t.Fatalf("正好 1M 应允许：%v", err)
	}
	if _, err := createBackgroundModel(0, 10); err == nil {
		t.Fatal("零宽应拒绝")
	}
}
