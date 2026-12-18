package main

import (
	"image"
	"math"
	"testing"
)

type testRGBA [4]byte

func testTile(w, h, x, y int, fill func(x, y int) testRGBA) desktopTile {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for yy := 0; yy < h; yy++ {
		for xx := 0; xx < w; xx++ {
			c := fill(xx, yy)
			i := img.PixOffset(xx, yy)
			copy(img.Pix[i:i+4], c[:])
		}
	}
	return desktopTile{Bounds: image.Rect(x, y, x+w, y+h), Frame: img}
}

func solid(c testRGBA) func(x, y int) testRGBA {
	return func(x, y int) testRGBA { return c }
}

func TestComposeDesktopPixelForPixel(t *testing.T) {
	a := testTile(3, 2, -5, -3, func(x, y int) testRGBA {
		return testRGBA{uint8(x), uint8(y), 0xAA, 0xFF}
	})
	b := testTile(2, 2, 0, 0, solid(testRGBA{0x11, 0x22, 0x33, 0xFF}))
	f, err := composeDesktop([]desktopTile{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if f.Bounds != image.Rect(-5, -3, 2, 2) {
		t.Fatalf("bounds = %v", f.Bounds)
	}
	if f.Image.Bounds() != image.Rect(0, 0, 7, 5) {
		t.Fatalf("本地画布 bounds = %v", f.Image.Bounds())
	}
	for wy := -3; wy < 2; wy++ {
		for wx := -5; wx < 2; wx++ {
			var want testRGBA = testRGBA{0, 0, 0, 255}
			switch {
			case wx >= -5 && wx < -2 && wy >= -3 && wy < -1:
				j := a.Frame.PixOffset(wx+5, wy+3)
				copy(want[:], a.Frame.Pix[j:j+4])
			case wx >= 0 && wx < 2 && wy >= 0 && wy < 2:
				j := b.Frame.PixOffset(wx, wy)
				copy(want[:], b.Frame.Pix[j:j+4])
			}
			i := f.Image.PixOffset(wx+5, wy+3)
			var got testRGBA
			copy(got[:], f.Image.Pix[i:i+4])
			if got != want {
				t.Fatalf("世界 (%d,%d) = %v，应为 %v", wx, wy, got, want)
			}
		}
	}
}

func TestComposeDesktopVerticalAndGap(t *testing.T) {
	a := testTile(10, 100, 0, 0, solid(testRGBA{0x11, 0, 0, 0xFF}))
	b := testTile(10, 100, 20, 0, solid(testRGBA{0x22, 0, 0, 0xFF}))
	f, err := composeDesktop([]desktopTile{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if f.Bounds != image.Rect(0, 0, 30, 100) {
		t.Fatalf("bounds = %v", f.Bounds)
	}
	for y := 0; y < 100; y++ {
		for x := 10; x < 20; x++ {
			i := f.Image.PixOffset(x, y)
			if f.Image.Pix[i] != 0 || f.Image.Pix[i+1] != 0 || f.Image.Pix[i+2] != 0 || f.Image.Pix[i+3] != 255 {
				t.Fatalf("缝隙 (%d,%d) 应为不透明黑：%v", x, y, f.Image.Pix[i:i+4])
			}
		}
	}
	i := f.Image.PixOffset(0, 0)
	if f.Image.Pix[i] != 0x11 || f.Image.Pix[i+3] != 0xFF {
		t.Fatalf("左屏像素 = %v", f.Image.Pix[i:i+4])
	}
	i = f.Image.PixOffset(20, 99)
	if f.Image.Pix[i] != 0x22 || f.Image.Pix[i+3] != 0xFF {
		t.Fatalf("右屏像素 = %v", f.Image.Pix[i:i+4])
	}
}

func TestComposeDesktopOverlapLaterWins(t *testing.T) {
	a := testTile(2, 2, 0, 0, solid(testRGBA{0x11, 0, 0, 0xFF}))
	b := testTile(2, 2, 1, 1, solid(testRGBA{0x22, 0, 0, 0xFF}))
	f, err := composeDesktop([]desktopTile{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if f.Bounds != image.Rect(0, 0, 3, 3) {
		t.Fatalf("bounds = %v", f.Bounds)
	}
	cases := []struct {
		x, y int
		want byte
	}{
		{0, 0, 0x11}, {1, 0, 0x11}, {0, 1, 0x11},
		{1, 1, 0x22}, {2, 1, 0x22}, {1, 2, 0x22}, {2, 2, 0x22},
		{2, 0, 0x00}, {0, 2, 0x00},
	}
	for _, tc := range cases {
		i := f.Image.PixOffset(tc.x, tc.y)
		if f.Image.Pix[i] != tc.want {
			t.Fatalf("(%d,%d) = %#x，应为 %#x", tc.x, tc.y, f.Image.Pix[i], tc.want)
		}
		if tc.want == 0 && f.Image.Pix[i+3] != 255 {
			t.Fatalf("(%d,%d) 缝隙 alpha = %#x", tc.x, tc.y, f.Image.Pix[i+3])
		}
	}
}

func TestComposeDesktopBudget(t *testing.T) {
	if _, err := composeDesktop([]desktopTile{{Bounds: image.Rect(0, 0, 6001, 6001)}}); err == nil {
		t.Fatal("单屏 6001x6001 应超预算")
	}
	a := testTile(100, 100, -20000, -20000, solid(testRGBA{1, 2, 3, 255}))
	b := testTile(100, 100, 20000, 20000, solid(testRGBA{1, 2, 3, 255}))
	if _, err := composeDesktop([]desktopTile{a, b}); err == nil {
		t.Fatal("union 超出预算应拒绝")
	}
}

func TestComposeDesktopOverflow(t *testing.T) {
	minInt, maxInt := math.MinInt, math.MaxInt
	t1 := testTile(1, 1, minInt, 0, solid(testRGBA{1, 2, 3, 255}))
	t2 := testTile(1, 1, maxInt-1, 0, solid(testRGBA{1, 2, 3, 255}))
	if _, err := composeDesktop([]desktopTile{t1, t2}); err == nil {
		t.Fatal("极值坐标 union 溢出应拒绝")
	}
	overflow := desktopTile{
		Bounds: image.Rectangle{Min: image.Pt(minInt, 0), Max: image.Pt(0, 1)},
		Frame:  image.NewNRGBA(image.Rect(0, 0, 1, 1)),
	}
	if _, err := composeDesktop([]desktopTile{overflow}); err == nil {
		t.Fatal("单屏宽度溢出应拒绝")
	}
}

func TestComposeDesktopMalformed(t *testing.T) {
	_two := func() *image.NRGBA { return image.NewNRGBA(image.Rect(0, 0, 2, 2)) }
	cases := []struct {
		name  string
		tiles []desktopTile
	}{
		{"空 tiles", nil},
		{"nil frame", []desktopTile{{Bounds: image.Rect(0, 0, 2, 2), Frame: nil}}},
		{"帧尺寸不符", []desktopTile{{Bounds: image.Rect(0, 0, 2, 2), Frame: image.NewNRGBA(image.Rect(0, 0, 3, 2))}}},
		{"帧原点非零", []desktopTile{{Bounds: image.Rect(0, 0, 2, 2), Frame: image.NewNRGBA(image.Rect(1, 1, 3, 3))}}},
		{"零宽", []desktopTile{{Bounds: image.Rect(0, 0, 0, 5), Frame: image.NewNRGBA(image.Rect(0, 0, 1, 5))}}},
		{"负宽", []desktopTile{{Bounds: image.Rectangle{Min: image.Pt(5, 0), Max: image.Pt(0, 5)}, Frame: _two()}}},
		{"stride 过小", []desktopTile{{Bounds: image.Rect(0, 0, 2, 2), Frame: &image.NRGBA{Pix: make([]byte, 16), Stride: 7, Rect: image.Rect(0, 0, 2, 2)}}}},
		{"stride 负", []desktopTile{{Bounds: image.Rect(0, 0, 2, 2), Frame: &image.NRGBA{Pix: make([]byte, 16), Stride: -1, Rect: image.Rect(0, 0, 2, 2)}}}},
		{"像素过短", []desktopTile{{Bounds: image.Rect(0, 0, 2, 2), Frame: &image.NRGBA{Pix: make([]byte, 15), Stride: 8, Rect: image.Rect(0, 0, 2, 2)}}}},
		{"stride 极值不溢出", []desktopTile{{Bounds: image.Rect(0, 0, 2, 2), Frame: &image.NRGBA{Pix: make([]byte, 16), Stride: math.MaxInt, Rect: image.Rect(0, 0, 2, 2)}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := composeDesktop(tc.tiles); err == nil {
				t.Fatal("应拒绝")
			}
		})
	}
}

func TestComposeDesktopAcceptsLargerStride(t *testing.T) {
	pix := make([]byte, 16+8) // stride 16，最后一行没有填充
	for i := range pix {
		pix[i] = 0xEE
	}
	copy(pix[0:4], []byte{0x11, 0x12, 0x13, 0xFF})
	copy(pix[16:20], []byte{0x21, 0x22, 0x23, 0xFF})
	frame := &image.NRGBA{Pix: pix, Stride: 16, Rect: image.Rect(0, 0, 2, 2)}
	f, err := composeDesktop([]desktopTile{{Bounds: image.Rect(0, 0, 2, 2), Frame: frame}})
	if err != nil {
		t.Fatal(err)
	}
	i := f.Image.PixOffset(0, 0)
	if string(f.Image.Pix[i:i+4]) != string(pix[0:4]) {
		t.Fatalf("第 0 行 = %v", f.Image.Pix[i:i+4])
	}
	i = f.Image.PixOffset(0, 1)
	if string(f.Image.Pix[i:i+4]) != string(pix[16:20]) {
		t.Fatalf("第 1 行 = %v", f.Image.Pix[i:i+4])
	}
}
