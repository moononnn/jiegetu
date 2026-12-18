package scroll

import (
	"math"
	"testing"
)

const (
	rawTestWidth  = 16
	rawTestHeight = 96
)

func newRawFrame(rowFn func(y, c int) byte, rangeFn func(y int) byte) frameFingerprint {
	f := frameFingerprint{
		width:  rawTestWidth,
		height: rawTestHeight,
		rows:   make([]byte, rawTestHeight*columns),
		ranges: make([]byte, rawTestHeight),
	}
	for y := 0; y < rawTestHeight; y++ {
		for c := 0; c < columns; c++ {
			f.rows[y*columns+c] = rowFn(y, c)
		}
		f.ranges[y] = rangeFn(y)
	}
	return f
}

func shiftRaw(a frameFingerprint, k int, fill func(y, c int) byte) frameFingerprint {
	return newRawFrame(func(y, c int) byte {
		if s := y + k; s >= 0 && s < rawTestHeight {
			return a.rows[s*columns+c]
		}
		return fill(y, c)
	}, func(y int) byte {
		s := y + k
		if s < 0 {
			s = 0
		}
		if s >= rawTestHeight {
			s = rawTestHeight - 1
		}
		return a.ranges[s]
	})
}

func rawContent() frameFingerprint {
	return newRawFrame(func(y, c int) byte { return byte(y*y*3 + y*13 + c*5) }, func(int) byte { return 200 })
}

func rawFill() func(y, c int) byte {
	return func(y, c int) byte { return byte(y*3 + c*11 + 77) }
}

func assertShift(t *testing.T, got shiftResult, kind shiftKind, shift int, err float64, fixedTop bool, headerRows int) {
	t.Helper()
	if got.kind != kind {
		t.Fatalf("kind = %v，应为 %v", got.kind, kind)
	}
	if got.shift != shift {
		t.Fatalf("shift = %d，应为 %d", got.shift, shift)
	}
	if math.Abs(got.error-err) > 1e-9 {
		t.Fatalf("error = %v，应为 %v", got.error, err)
	}
	if got.fixedTop != fixedTop {
		t.Fatalf("fixedTop = %t", got.fixedTop)
	}
	if got.headerRows != headerRows {
		t.Fatalf("headerRows = %d，应为 %d", got.headerRows, headerRows)
	}
}

// 这些期望值由旧 core/scroll.mjs 的 detectRawShift 在相同合成帧上跑出
// （临时只读导出，不改旧仓源码）。
func TestDetectRawShiftParity(t *testing.T) {
	content := rawContent()
	periodic := newRawFrame(func(y, c int) byte { return byte((y%4)*30 + c*5) }, func(int) byte { return 200 })
	fixedBottomA := newRawFrame(func(y, c int) byte {
		if y < 88 {
			return byte(y*7 + c*5)
		}
		return byte(100 + c*5)
	}, func(int) byte { return 200 })
	fixedBottomB := newRawFrame(func(y, c int) byte {
		if y < 88 {
			return fixedBottomA.rows[(y+8)*columns+c]
		}
		return byte(100 + c*5)
	}, func(int) byte { return 200 })
	fixedTopA := newRawFrame(func(y, c int) byte {
		if y < 8 {
			return byte(100 + c*5)
		}
		return byte(y*7 + c*5)
	}, func(int) byte { return 200 })
	fixedTopB := newRawFrame(func(y, c int) byte {
		if y < 8 {
			return byte(100 + c*5)
		}
		if y < 88 {
			return fixedTopA.rows[(y+8)*columns+c]
		}
		return byte(fixedTopA.rows[y*columns+c] + 50)
	}, func(int) byte { return 200 })
	noisyBase := shiftRaw(content, 5, rawFill())
	noisy11 := newRawFrame(func(y, c int) byte {
		if y >= 7 && y < 18 {
			return byte(noisyBase.rows[y*columns+c] + 40)
		}
		return noisyBase.rows[y*columns+c]
	}, func(int) byte { return 200 })
	noisy12 := newRawFrame(func(y, c int) byte {
		if y >= 7 && y < 19 {
			return byte(noisyBase.rows[y*columns+c] + 40)
		}
		return noisyBase.rows[y*columns+c]
	}, func(int) byte { return 200 })

	t.Run("still", func(t *testing.T) {
		assertShift(t, detectRawShift(content, content), shiftStill, 0, 0, false, -1)
	})
	t.Run("forward", func(t *testing.T) {
		assertShift(t, detectRawShift(content, shiftRaw(content, 5, rawFill())), shiftForward, 5, 0, false, -1)
	})
	t.Run("reverse", func(t *testing.T) {
		got := detectRawShift(content, shiftRaw(content, -5, rawFill()))
		assertShift(t, got, shiftReverse, -5, 0, false, -1)
	})
	t.Run("unmatched", func(t *testing.T) {
		other := newRawFrame(func(y, c int) byte { return byte(y*3 + c*11 + 77) }, func(int) byte { return 200 })
		assertShift(t, detectRawShift(content, other), shiftUnmatched, 0, 0, false, -1)
	})
	t.Run("ambiguous", func(t *testing.T) {
		assertShift(t, detectRawShift(periodic, shiftRaw(periodic, 1, rawFill())), shiftAmbiguous, 0, 0, false, -1)
	})
	t.Run("阈值内临界", func(t *testing.T) {
		assertShift(t, detectRawShift(content, noisy11), shiftForward, 5, 5.714285714285714, false, -1)
	})
	t.Run("阈值外拒绝", func(t *testing.T) {
		assertShift(t, detectRawShift(content, noisy12), shiftUnmatched, 0, 0, false, -1)
	})
	t.Run("固定底", func(t *testing.T) {
		got := detectRawShift(fixedBottomA, fixedBottomB)
		if got.kind != shiftFixed || got.shift != 8 || got.edge != "底部" || got.uncertain {
			t.Fatalf("got %+v", got)
		}
	})
	t.Run("安全顶", func(t *testing.T) {
		assertShift(t, detectRawShift(fixedTopA, fixedTopB), shiftForward, 8, 0.13682432432432431, true, 12)
	})
}

func TestFineScoreRequiresCeilingOfFractionalSampleThreshold(t *testing.T) {
	// With height 67 and a 5-row guard, the 57-row overlap needs at least 57/8 samples.
	f := frameFingerprint{height: 67, rows: make([]byte, 67*columns), ranges: make([]byte, 67)}
	for y := 5; y < 12; y++ {
		f.ranges[y] = 12
	}
	if _, _, ok := score(f, f, 0, false); ok {
		t.Fatal("七行未达到旧版 7.125 门槛")
	}
	f.ranges[12] = 12
	if _, _, ok := score(f, f, 0, false); !ok {
		t.Fatal("八行应通过")
	}
}

func TestDetectRawShiftInvalidSize(t *testing.T) {
	a := rawContent()
	b := newRawFrame(func(y, c int) byte { return byte(y + c) }, func(int) byte { return 200 })
	b.width = 17
	got := detectRawShift(a, b)
	if got.kind != shiftInvalid {
		t.Fatalf("kind = %v", got.kind)
	}
}
