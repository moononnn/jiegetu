package scroll

import (
	"crypto/sha256"
	"fmt"
	"image"
	"image/color"
	"math"
	"testing"
)

func TestFingerprintMatchesElectron(t *testing.T) {
	// Hashes from core/scroll.mjs at caf19ea: rows, ranges, detail, background, backgroundDetail in that order.
	for _, tc := range []struct {
		w, h int
		hash string
	}{
		{16, 48, "225417dfa7dba4b71f404b38e061a58250f1b06528e4b74618f3d4533d173ac4"},
		{37, 63, "894e3b38fe1858c6a1d96178dfd09fca5bab28a043927fb64f5018e755afa68e"},
		{127, 94, "0683632c405014ebe00719cb61a2411778a3b6b99432d887104a3fe8b7257a1d"},
	} {
		t.Run(fmt.Sprintf("%dx%d", tc.w, tc.h), func(t *testing.T) {
			// Use a padded, nonzero-origin subframe; sample x/y are local just like the packed JS fixture.
			bounds := image.Rect(3, 2, 3+tc.w, 2+tc.h)
			canvas := image.NewNRGBA(image.Rect(0, 0, bounds.Max.X+5, bounds.Max.Y))
			for y := 0; y < tc.h; y++ {
				for x := 0; x < tc.w; x++ {
					canvas.SetNRGBA(x+3, y+2, color.NRGBA{R: byte(x*37 + y*11 + x*y), G: byte(x*3 + y*67), B: byte(x*23 + y*5 + x*y*7), A: 255})
				}
			}
			frame := canvas.SubImage(bounds).(*image.NRGBA)
			f, err := fingerprint(frame)
			if err != nil || f.width != tc.w || f.height != tc.h {
				t.Fatalf("尺寸 %dx%d, err=%v", f.width, f.height, err)
			}
			h := sha256.New()
			for _, b := range [][]byte{f.rows, f.ranges, f.detail, f.background, f.backgroundDetail} {
				_, _ = h.Write(b)
			}
			if got := fmt.Sprintf("%x", h.Sum(nil)); got != tc.hash {
				t.Fatalf("got %s; want %s", got, tc.hash)
			}
		})
	}
}

func TestFingerprintRejectsInvalidFrames(t *testing.T) {
	for i, f := range []*image.NRGBA{
		nil,
		image.NewNRGBA(image.Rect(0, 0, 15, 48)),
		image.NewNRGBA(image.Rect(0, 0, 16, 47)),
		{Rect: image.Rect(0, 0, 4001, 4000)},
		{Rect: image.Rect(0, 0, 16, 48), Stride: 64, Pix: make([]byte, 64*48-1)},
		{Rect: image.Rect(0, 0, 16, 48), Stride: math.MaxInt, Pix: make([]byte, 64*48)},
	} {
		if _, err := fingerprint(f); err == nil {
			t.Errorf("frame %d should be rejected", i)
		}
	}
}
