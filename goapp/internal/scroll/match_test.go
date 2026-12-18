package scroll

import (
	"image"
	"math"
	"testing"
)

func synthWallpaper(offset, w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var v int
			if x < 6 || x >= 58 {
				v = 100 + int(math.Round(15*math.Sin(float64(y)/3)))
			} else {
				v = ((y+offset)*31 + x*17) % 251
				if v < 0 {
					v = 0
				}
			}
			i := img.PixOffset(x, y)
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = byte(v), byte(v), byte(v), 255
		}
	}
	return img
}

func mustFingerprint(t *testing.T, img *image.NRGBA) frameFingerprint {
	t.Helper()
	fp, err := fingerprint(img)
	if err != nil {
		t.Fatal(err)
	}
	return fp
}

// 与旧 core/scroll.mjs 在同一合成帧上对拍（旧算法输出经临时只读导出取得）。
func TestDetectShiftForegroundSynth(t *testing.T) {
	a := mustFingerprint(t, synthWallpaper(0, 64, 120))
	b := mustFingerprint(t, synthWallpaper(20, 64, 120))
	if !hasStationaryBackground(a, b) {
		t.Fatal("应识别出同坐标稳定底纹")
	}
	got := detectShift(a, b, nil)
	if got.kind != shiftForward || got.shift != 20 || !got.foreground {
		t.Fatalf("detectShift = %+v", got)
	}
	if math.Abs(got.error-0.1479147852633852) > 1e-9 || math.Abs(got.coverage-1) > 1e-9 ||
		got.movingRows != 82 || got.movingColumns != 22 {
		t.Fatalf("前景字段 = %+v", got)
	}
	motion := estimateMotion(a, b)
	if motion.kind != shiftMotion || motion.shift != 20 || !motion.foreground ||
		math.Abs(motion.error-0.1479147852633852) > 1e-9 {
		t.Fatalf("estimateMotion = %+v", motion)
	}
}

func TestDetectShiftRawFallback(t *testing.T) {
	a := mustFingerprint(t, synthWallpaper(0, 64, 120))
	if got := detectShift(a, a, nil); got.kind != shiftStill {
		t.Fatalf("同帧 = %+v", got)
	}
	b := mustFingerprint(t, synthWallpaper(-20, 64, 120))
	if got := detectShift(a, b, nil); got.kind != shiftReverse || got.shift != -20 {
		t.Fatalf("反向 = %+v", got)
	}
	c := mustFingerprint(t, synthWallpaper(0, 64, 121))
	if got := detectShift(a, c, nil); got.kind != shiftInvalid {
		t.Fatalf("尺寸不符 = %+v", got)
	}
}

func TestHasStationaryBackground(t *testing.T) {
	a := mustFingerprint(t, synthWallpaper(0, 64, 120))
	b := mustFingerprint(t, synthWallpaper(20, 64, 120))
	if !hasStationaryBackground(a, b) {
		t.Fatal("稳定边纹应判定为可启用前景")
	}
	noiseA := image.NewNRGBA(image.Rect(0, 0, 64, 120))
	noiseB := image.NewNRGBA(image.Rect(0, 0, 64, 120))
	seed := uint32(7)
	next := func() byte {
		seed = (seed*1664525 + 1013904223) >> 8
		return byte(seed)
	}
	for i := 0; i < len(noiseA.Pix); i += 4 {
		v := next()
		noiseA.Pix[i], noiseA.Pix[i+1], noiseA.Pix[i+2], noiseA.Pix[i+3] = v, v, v, 255
	}
	seed = 9
	for i := 0; i < len(noiseB.Pix); i += 4 {
		v := next()
		noiseB.Pix[i], noiseB.Pix[i+1], noiseB.Pix[i+2], noiseB.Pix[i+3] = v, v, v, 255
	}
	nA := mustFingerprint(t, noiseA)
	nB := mustFingerprint(t, noiseB)
	if hasStationaryBackground(nA, nB) {
		t.Fatal("随机噪声不应判定为稳定底纹")
	}
	if got := estimateMotion(nA, nB); got.kind != shiftUnmatched {
		t.Fatalf("噪声 estimateMotion = %+v", got)
	}
}
