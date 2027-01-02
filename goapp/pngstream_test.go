package main

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/egoist/mygo"
)

func roundedReferencePNG(t *testing.T, src *image.NRGBA) []byte {
	t.Helper()
	copyOf := image.NewNRGBA(image.Rect(0, 0, src.Bounds().Dx(), src.Bounds().Dy()))
	copy(copyOf.Pix, src.Pix)
	applyScreenshotCorners(copyOf)
	var buf bytes.Buffer
	if err := png.Encode(&buf, copyOf); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func roundedTestImage(w, h int, alpha func(x, y int) uint8) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i] = uint8((x*7 + y*13) % 256)
			img.Pix[i+1] = uint8((x*3 + y*5) % 256)
			img.Pix[i+2] = uint8((x + y*2) % 256)
			img.Pix[i+3] = alpha(x, y)
		}
	}
	return img
}

// TestEncodeRoundedPNGMatchesCanonical 验证流式圆角编码与「整张副本 applyScreenshotCorners 后 png.Encode」
// 逐字节一致（含奇数尺寸、半透明/已透明像素），且不改动源长图。
func TestEncodeRoundedPNGMatchesCanonical(t *testing.T) {
	opaque := func(int, int) uint8 { return 255 }
	semitransparent := func(x, y int) uint8 {
		if x+y < 8 {
			return 0
		}
		if x%5 == 0 && y%3 == 0 {
			return uint8(x*3 + y*7)
		}
		return 255
	}
	cases := []struct {
		name  string
		w, h  int
		alpha func(x, y int) uint8
	}{
		{"60x60 opaque", 60, 60, opaque},
		{"61x97 opaque", 61, 97, opaque},
		{"200x120 semitransparent", 200, 120, semitransparent},
		{"31x66 已透明角", 31, 66, semitransparent},
		{"120x1000 长图", 120, 1000, opaque},
		{"3x3 极小", 3, 3, opaque},
		{"1x7 极窄", 1, 7, opaque},
	}
	for _, tc := range cases {
		src := roundedTestImage(tc.w, tc.h, tc.alpha)
		before := append([]byte(nil), src.Pix...)
		var got bytes.Buffer
		if err := encodeRoundedPNG(&got, src); err != nil {
			t.Fatalf("%s：编码失败：%v", tc.name, err)
		}
		want := roundedReferencePNG(t, src)
		if !bytes.Equal(got.Bytes(), want) {
			t.Fatalf("%s：流式圆角 PNG 与规范整张副本编码不一致（got %d vs want %d 字节）", tc.name, got.Len(), len(want))
		}
		if !bytes.Equal(src.Pix, before) {
			t.Fatalf("%s：编码改动了源长图", tc.name)
		}
	}
}

// TestRoundedRowCornersMatchApply 验证逐行四角 alpha 公式与 applyScreenshotCorners 的结果一致。
func TestRoundedRowCornersMatchApply(t *testing.T) {
	for _, size := range [][2]int{{60, 60}, {61, 97}, {31, 66}, {3, 3}, {1, 7}, {24, 49}} {
		w, h := size[0], size[1]
		src := roundedTestImage(w, h, func(x, y int) uint8 { return uint8((x*17 + y*29) % 256) })
		ref := image.NewNRGBA(image.Rect(0, 0, w, h))
		copy(ref.Pix, src.Pix)
		applyScreenshotCorners(ref)
		edge, hits := roundedCornerHits(w, h)
		row := make([]byte, w*4)
		for y := 0; y < h; y++ {
			copy(row, src.Pix[y*w*4:(y+1)*w*4])
			applyRoundedRowCorners(row, y, w, h, edge, hits)
			if !bytes.Equal(row, ref.Pix[y*w*4:(y+1)*w*4]) {
				t.Fatalf("%dx%d 第 %d 行圆角结果不一致", w, h, y)
			}
		}
	}
}

// TestEncodeRoundedPNGAllocsDoNotScaleWithHeight 验证流式编码额外分配不随整图高度增长
// （写入 io.Discard，不把 PNG 结果算进去）：高度翻 8 倍分配仍基本不变。
func TestEncodeRoundedPNGAllocsDoNotScaleWithHeight(t *testing.T) {
	measure := func(h int) uint64 {
		img := roundedTestImage(256, h, func(int, int) uint8 { return 255 })
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		if err := encodeRoundedPNG(io.Discard, img); err != nil {
			t.Fatalf("编码 %d 高失败：%v", h, err)
		}
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	small := measure(512)
	big := measure(4096)
	// 8 倍高度的大图若按整图复制会多出 256×4096×4 ≈ 4MiB；流式只应有常数级行缓冲/压缩器分配。
	if big > small+1<<20 {
		t.Fatalf("圆角编码分配随整图增长得离谱：512 高 %d 字节，4096 高 %d 字节", small, big)
	}
	if big > uint64(256*4096*4)/2 {
		t.Fatalf("圆角编码分配不应接近整图大小：big=%d 图像=%d", big, 256*4096*4)
	}
}

// TestFinishLongRoundedCancelZeroWriteAndRetry 验证圆角长图取消另存零编码零写入，
// 之后可改用非圆角保存，文件/剪贴板一致且切换不回改原长图。
func TestFinishLongRoundedCancelZeroWriteAndRetry(t *testing.T) {
	shell, live, copied := newTestShell(t, false)
	shell.profile.state.SaveFolder = t.TempDir()
	oldDialog := saveDialogFunc
	saveDialogFunc = func(mygo.SaveDialogOptions) (string, error) { return "", nil }
	t.Cleanup(func() { saveDialogFunc = oldDialog })
	long := roundedTestImage(120, 300, func(int, int) uint8 { return 255 })
	before := append([]byte(nil), long.Pix...)

	result, err := shell.finishLongOutput(long, "save", true)
	if err != nil || !result.Canceled || result.OK {
		t.Fatalf("取消另存回包不对：%+v err=%v", result, err)
	}
	if shell.sel == nil {
		t.Fatal("取消另存后长图会话应保留")
	}
	if len(*copied) != 0 {
		t.Fatal("取消另存不应写剪贴板")
	}
	entries, err := os.ReadDir(shell.profile.state.SaveFolder)
	if err == nil && len(entries) > 0 {
		t.Fatalf("取消另存不应写文件：%v", entries)
	}

	// 重试为非圆角另存：输出应与标准编码逐字节一致，源长图仍不变。
	saveDialogFunc = func(mygo.SaveDialogOptions) (string, error) {
		return filepath.Join(shell.profile.state.SaveFolder, "retry.png"), nil
	}
	shell.sel = live
	live.done = make(chan struct{})
	result, err = shell.finishLongOutput(long, "save", false)
	if err != nil || !result.OK || !result.Saved || !result.Copied {
		t.Fatalf("重试非圆角保存失败：%+v err=%v", result, err)
	}
	if !bytes.Equal(long.Pix, before) {
		t.Fatal("圆角取消/非圆角重试改动了原长图")
	}
	saved, err := os.ReadFile(result.File)
	if err != nil {
		t.Fatal(err)
	}
	var canonical bytes.Buffer
	if err := png.Encode(&canonical, long); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, canonical.Bytes()) {
		t.Fatal("非圆角重试输出应与原规范编码一致")
	}
	if !bytes.Equal(saved, *copied) {
		t.Fatal("非圆角重试文件与剪贴板应共用同一份字节")
	}
}
