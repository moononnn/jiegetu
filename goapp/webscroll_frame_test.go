package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"testing"
)

// scrollFrameRowReference 是旧实现（长截图 NativeFrame 逐行拼接可见范围）的参考输出：
// 可见范围逐行首尾相接，不带行间填充或尾部字节。
func scrollFrameRowReference(img *image.NRGBA) []byte {
	bounds := img.Bounds()
	raw := make([]byte, 0, bounds.Dx()*bounds.Dy()*4)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		start := img.PixOffset(bounds.Min.X, y)
		raw = append(raw, img.Pix[start:start+bounds.Dx()*4]...)
	}
	return raw
}

func scrollFramePix(n int) []byte {
	pix := make([]byte, n)
	for i := range pix {
		pix[i] = byte((i*37 + 11) & 0xFF)
	}
	return pix
}

func TestScrollFrameExactRGBA(t *testing.T) {
	// 整帧逐字节：与生产取帧同形（Rect 从 0 起、步幅=宽×4、像素恰好 w*h*4）。
	full := &image.NRGBA{Pix: scrollFramePix(6 * 4 * 5), Stride: 6 * 4, Rect: image.Rect(0, 0, 6, 5)}
	// 非零起点：Rect.Min 不为 0，Pix 仍从 Rect.Min 起算。
	offsetOrigin := &image.NRGBA{Pix: scrollFramePix(5 * 4 * 4), Stride: 5 * 4, Rect: image.Rect(9, 7, 14, 11)}
	// 子图：从更大的父图 SubImage 切出，步幅仍是父图步幅，带行间填充，Rect.Min 非零。
	parent := &image.NRGBA{Pix: scrollFramePix(10 * 4 * 8), Stride: 10 * 4, Rect: image.Rect(0, 0, 10, 8)}
	sub := parent.SubImage(image.Rect(3, 2, 8, 6)).(*image.NRGBA)
	// 带 padding：步幅比宽×4 多 4 字节，行尾填充不得混进结果。
	padded := &image.NRGBA{Pix: scrollFramePix(4 * 20 * 3), Stride: 20, Rect: image.Rect(0, 0, 4, 3)}
	// 尾部额外字节：Pix 比可见范围多出 4 字节，结果只能覆盖可见范围。
	trailingPix := append(scrollFramePix(4*4*3), 0xDE, 0xAD, 0xBE, 0xEF)
	trailing := &image.NRGBA{Pix: trailingPix, Stride: 4 * 4, Rect: image.Rect(0, 0, 4, 3)}
	// 单行、步幅为 0：只有一行，不依赖步幅。
	singleRow := &image.NRGBA{Pix: scrollFramePix(3 * 4), Stride: 0, Rect: image.Rect(0, 0, 3, 1)}

	expectedSub := make([]byte, 0, 5*4*4)
	for y := 2; y < 6; y++ {
		for x := 3; x < 8; x++ {
			expectedSub = append(expectedSub, parent.Pix[parent.PixOffset(x, y):parent.PixOffset(x, y)+4]...)
		}
	}
	expectedPadded := make([]byte, 0, 4*4*3)
	for row := 0; row < 3; row++ {
		expectedPadded = append(expectedPadded, padded.Pix[row*20:row*20+16]...)
	}

	for _, tc := range []struct {
		name string
		img  *image.NRGBA
		want []byte
	}{
		{name: "整帧逐字节", img: full, want: scrollFramePix(6 * 4 * 5)},
		{name: "非零起点", img: offsetOrigin, want: scrollFramePix(5 * 4 * 4)},
		{name: "子图", img: sub, want: expectedSub},
		{name: "带padding", img: padded, want: expectedPadded},
		{name: "尾部额外字节", img: trailing, want: scrollFramePix(4 * 4 * 3)},
		{name: "单行步幅0", img: singleRow, want: scrollFramePix(3 * 4)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := append([]byte(nil), tc.img.Pix...)
			got, _, err := scrollFrameExactRGBA(tc.img)
			if err != nil {
				t.Fatalf("合法帧不应报错：%v", err)
			}
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("可见范围字节不一致：got %d 字节，want %d 字节", len(got), len(tc.want))
			}
			if !bytes.Equal(got, scrollFrameRowReference(tc.img)) {
				t.Fatal("结果与旧逐行拼接参考不一致")
			}
			// 编码逐字节核对：base64 后的内容必须与原像素可见范围完全一致，不夹带填充/尾部字节。
			wantB64 := base64.StdEncoding.EncodeToString(tc.want)
			if gotB64 := base64.StdEncoding.EncodeToString(got); gotB64 != wantB64 {
				t.Fatalf("base64 结果不一致：got %d 字符，want %d 字符", len(gotB64), len(wantB64))
			}
			if !bytes.Equal(tc.img.Pix, before) {
				t.Fatal("取字节不得改写原帧像素")
			}
		})
	}
}

func TestScrollFrameExactRGBARejectsMalformed(t *testing.T) {
	if _, _, err := scrollFrameExactRGBA(nil); err == nil {
		t.Fatal("空帧应报错")
	}
	for _, tc := range []struct {
		name string
		img  *image.NRGBA
	}{
		{name: "像素不够可见范围", img: &image.NRGBA{Pix: scrollFramePix(47), Stride: 16, Rect: image.Rect(0, 0, 4, 3)}},
		{name: "带padding但末行越界", img: &image.NRGBA{Pix: scrollFramePix(55), Stride: 20, Rect: image.Rect(0, 0, 4, 3)}},
		{name: "负步幅", img: &image.NRGBA{Pix: scrollFramePix(32), Stride: -16, Rect: image.Rect(0, 0, 4, 2)}},
		{name: "多行零步幅", img: &image.NRGBA{Pix: scrollFramePix(64), Stride: 0, Rect: image.Rect(0, 0, 4, 2)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := scrollFrameExactRGBA(tc.img); err == nil {
				t.Fatal("不完整/越界帧必须报错，不能静默截短")
			}
		})
	}
	// 空可见范围：与旧实现一致，返回空字节不报错。
	empty := &image.NRGBA{Rect: image.Rect(0, 0, 0, 0)}
	got, _, err := scrollFrameExactRGBA(empty)
	if err != nil || len(got) != 0 {
		t.Fatalf("空可见范围应给空字节：got %d 字节 err=%v", len(got), err)
	}
}

func TestScrollFrameExactRGBAZeroCopyContiguous(t *testing.T) {
	// 连续整帧（ScrollSource.Next 的实际形状，像素区比可见范围多出尾部字节）：零拷贝直取精确可见范围。
	pix := scrollFramePix(6*4*5 + 8)
	full := &image.NRGBA{Pix: pix, Stride: 6 * 4, Rect: image.Rect(0, 0, 6, 5)}
	got, direct, err := scrollFrameExactRGBA(full)
	if err != nil || !direct {
		t.Fatalf("连续整帧应直取不复制：direct=%v err=%v", direct, err)
	}
	if len(got) != 6*4*5 || cap(got) != 6*4*5 {
		t.Fatalf("直取范围必须是精确可见字节：len=%d cap=%d", len(got), cap(got))
	}
	if &got[0] != &pix[0] {
		t.Fatal("连续整帧必须零拷贝借用原帧像素")
	}
	// 非零起点、步幅仍等于宽×4：同属连续，直取。
	origin := &image.NRGBA{Pix: scrollFramePix(5 * 4 * 4), Stride: 5 * 4, Rect: image.Rect(9, 7, 14, 11)}
	gotOrigin, directOrigin, err := scrollFrameExactRGBA(origin)
	if err != nil || !directOrigin || &gotOrigin[0] != &origin.Pix[0] {
		t.Fatalf("非零起点连续帧应直取：direct=%v err=%v", directOrigin, err)
	}
	// 带行间填充、子图：不连续，保留逐行复制，结果是独立精确数组，改它不能碰原帧。
	parent := &image.NRGBA{Pix: scrollFramePix(10 * 4 * 8), Stride: 10 * 4, Rect: image.Rect(0, 0, 10, 8)}
	sub := parent.SubImage(image.Rect(3, 2, 8, 6)).(*image.NRGBA)
	before := append([]byte(nil), parent.Pix...)
	copied, directCopied, err := scrollFrameExactRGBA(sub)
	if err != nil || directCopied {
		t.Fatalf("子图必须走逐行复制：direct=%v err=%v", directCopied, err)
	}
	if len(copied) == 0 || &copied[0] == &sub.Pix[0] || cap(copied) != len(copied) {
		t.Fatal("逐行路径必须交出独立精确数组")
	}
	copied[0] ^= 0xFF
	if !bytes.Equal(parent.Pix, before) {
		t.Fatal("逐行结果必须是独立拷贝，不得改写原帧")
	}
	padded := &image.NRGBA{Pix: scrollFramePix(4 * 20 * 3), Stride: 20, Rect: image.Rect(0, 0, 4, 3)}
	if _, directPadded, err := scrollFrameExactRGBA(padded); err != nil || directPadded {
		t.Fatalf("带填充帧必须走逐行复制：direct=%v err=%v", directPadded, err)
	}
}

func scrollFrameBenchPix(n int) []byte {
	pix := make([]byte, n)
	for i := range pix {
		pix[i] = byte(((i * 31) + (i >> 8)) & 0xFF)
	}
	return pix
}

func benchmarkNativeFrameEncode(b *testing.B, img *image.NRGBA) {
	b.Helper()
	bounds := img.Bounds()
	b.ReportAllocs()
	b.SetBytes(int64(bounds.Dx() * bounds.Dy() * 4))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pix, _, err := scrollFrameExactRGBA(img)
		if err != nil {
			b.Fatal(err)
		}
		if encoded := base64.StdEncoding.EncodeToString(pix); len(encoded) == 0 {
			b.Fatal("编码结果为空")
		}
	}
}

// BenchmarkNativeFrameEncode 量长截图 NativeFrame 每帧同步做的「取可见范围字节 + base64 编码」：
// contiguous 是与 ScrollSource.Next 产出同形的连续整帧（Rect 从 0 起、步幅=宽×4、像素恰好 w*h*4），
// padded 是带行间填充的对照组（走逐行路径，不应因优化变差）。
func BenchmarkNativeFrameEncode(b *testing.B) {
	const w, h = 1280, 960
	contiguous := &image.NRGBA{Pix: scrollFrameBenchPix(w * h * 4), Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
	b.Run("contiguous", func(b *testing.B) { benchmarkNativeFrameEncode(b, contiguous) })
	const padding = 64
	padded := &image.NRGBA{Pix: scrollFrameBenchPix(h * (w*4 + padding)), Stride: w*4 + padding, Rect: image.Rect(0, 0, w, h)}
	b.Run("padded", func(b *testing.B) { benchmarkNativeFrameEncode(b, padded) })
}
