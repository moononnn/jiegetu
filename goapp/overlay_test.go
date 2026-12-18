package main

import (
	"errors"
	"image"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestOverlaySelectionMapping(t *testing.T) {
	// 非等比 DIP 映射：400x100 原图填满 200x100 绘制盒，横纵比例不同。
	m := overlayMap{boxW: 200, boxH: 100, imgW: 400, imgH: 100}
	if r := overlaySelection(m, 0, 0, 200, 100); r != image.Rect(0, 0, 400, 100) {
		t.Fatalf("满盒 = %v", r)
	}
	if r := overlaySelection(m, 50, 25, 150, 75); r != image.Rect(100, 25, 300, 75) {
		t.Fatalf("正向 = %v", r)
	}
	if r := overlaySelection(m, 150, 75, 50, 25); r != image.Rect(100, 25, 300, 75) {
		t.Fatalf("反向 = %v", r)
	}
	if r := overlaySelection(m, -10, -5, 500, 200); r != image.Rect(0, 0, 400, 100) {
		t.Fatalf("逃出窗夹紧 = %v", r)
	}
	if r := overlaySelection(m, 60, 30, 60, 30); !r.Empty() {
		t.Fatalf("点击应为空：%v", r)
	}
	if r := overlaySelection(overlayMap{}, 0, 0, 0, 0); !r.Empty() {
		t.Fatalf("零盒应为空：%v", r)
	}
}

func TestOverlayFinishOnce(t *testing.T) {
	var got []image.Rectangle
	o := &overlayState{}
	o.complete = func(r image.Rectangle, err error) {
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		got = append(got, r)
		o.cancel() // 回预览改变焦点时可同步触发取消，不应重入或卡住。
	}
	o.finish(image.Rect(1, 2, 3, 4), nil)
	o.finish(image.Rect(5, 6, 7, 8), nil)
	if len(got) != 1 || got[0] != image.Rect(1, 2, 3, 4) {
		t.Fatalf("回调次数/内容 = %v", got)
	}
}

func newOverlayTestState(w, h int, complete func(image.Rectangle, error)) (*overlayState, *ui.Tester) {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i] = uint8(x)
			img.Pix[i+1] = uint8(y)
			img.Pix[i+2] = 0x80
			img.Pix[i+3] = 0xFF
		}
	}
	o := &overlayState{
		bmp:      ui.NewBitmap(img),
		imgW:     w,
		imgH:     h,
		boxW:     200,
		boxH:     100,
		complete: complete,
	}
	return o, ui.NewTester(o.view, 200, 100)
}

func TestOverlayViewDragReverseClick(t *testing.T) {
	newTT := func(got *[]image.Rectangle) *ui.Tester {
		_, tt := newOverlayTestState(400, 100, func(r image.Rectangle, err error) {
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			*got = append(*got, r)
		})
		tt.Frame()
		return tt
	}
	t.Run("正向", func(t *testing.T) {
		var got []image.Rectangle
		tt := newTT(&got)
		tt.Press(50, 25)
		tt.Move(150, 75)
		tt.Release(150, 75)
		tt.Frame()
		if len(got) != 1 || got[0] != image.Rect(100, 25, 300, 75) {
			t.Fatalf("正向回调 = %v", got)
		}
	})
	t.Run("反向", func(t *testing.T) {
		var got []image.Rectangle
		tt := newTT(&got)
		tt.Press(150, 75)
		tt.Move(50, 25)
		tt.Release(50, 25)
		tt.Frame()
		if len(got) != 1 || got[0] != image.Rect(100, 25, 300, 75) {
			t.Fatalf("反向回调 = %v", got)
		}
	})
	t.Run("点击", func(t *testing.T) {
		var got []image.Rectangle
		tt := newTT(&got)
		tt.Press(60, 30)
		tt.Release(60, 30)
		tt.Frame()
		if len(got) != 1 || !got[0].Empty() {
			t.Fatalf("点击回调 = %v", got)
		}
	})
}

func TestOverlaySmartWindowClickAndManualOverride(t *testing.T) {
	for _, tc := range []struct {
		name  string
		shift bool
		drag  float32
		want  image.Rectangle
	}{
		{"轻移后点击取候选", false, 2, image.Rect(80, 10, 360, 90)},
		{"拖出阈值后按原像素裁", false, 10, image.Rect(100, 25, 120, 35)},
		{"Shift 时强制手动", true, 2, image.Rect(100, 25, 104, 27)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got image.Rectangle
			o, _ := newOverlayTestState(400, 100, func(r image.Rectangle, err error) {
				if err != nil {
					t.Fatal(err)
				}
				got = r
			})
			o.desktop = image.Rect(-400, 0, 0, 100)
			o.regions = []windowRegion{{bounds: image.Rect(-320, 10, -40, 90)}}
			var mods ui.Modifiers
			if tc.shift {
				mods = ui.Shift
			}
			o.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 50, Y: 25, Mods: mods})
			if !o.hover.Empty() == tc.shift {
				t.Fatalf("hover = %v", o.hover)
			}
			o.handleInput(ui.InputEvent{Kind: ui.InputPointerDown, X: 50, Y: 25, Mods: mods})
			o.handleInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 50 + tc.drag, Y: 25 + tc.drag, Mods: mods})
			o.handleInput(ui.InputEvent{Kind: ui.InputPointerUp, X: 50 + tc.drag, Y: 25 + tc.drag, Mods: mods})
			if got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestOverlayViewEscapeAndCancel(t *testing.T) {
	newState := func(got *[]image.Rectangle) (*overlayState, *ui.Tester) {
		return newOverlayTestState(400, 100, func(r image.Rectangle, err error) {
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			*got = append(*got, r)
		})
	}
	t.Run("Esc 拖动中取消", func(t *testing.T) {
		var got []image.Rectangle
		_, tt := newState(&got)
		tt.Frame()
		tt.Press(50, 25)
		tt.Move(150, 75)
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
		if len(got) != 1 || !got[0].Empty() {
			t.Fatalf("Esc 回调 = %v", got)
		}
	})
	t.Run("捕获取消无输出", func(t *testing.T) {
		var got []image.Rectangle
		_, tt := newState(&got)
		tt.Frame()
		tt.Press(50, 25)
		tt.Move(150, 75)
		tt.CancelPress()
		tt.Frame()
		if len(got) != 1 || !got[0].Empty() {
			t.Fatalf("取消回调 = %v", got)
		}
	})
}

func TestOverlayRejectsSelectionAfterWindowMove(t *testing.T) {
	moved := errors.New("窗口边界已变化")
	var got image.Rectangle
	var gotErr error
	o, tt := newOverlayTestState(400, 100, func(r image.Rectangle, err error) { got, gotErr = r, err })
	o.check = func() error { return moved }
	tt.Frame()
	tt.Press(50, 25)
	tt.Move(150, 75)
	tt.Release(150, 75)
	tt.Frame()
	if !got.Empty() || !errors.Is(gotErr, moved) {
		t.Fatalf("选区=%v err=%v", got, gotErr)
	}
}

func TestOpenDesktopOverlayRejectsBadInput(t *testing.T) {
	if err := openDesktopOverlay(nil, image.Rect(0, 0, 10, 10), nil, nil); err == nil {
		t.Fatal("nil bmp 应报错")
	}
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	if err := openDesktopOverlay(ui.NewBitmap(img), image.Rectangle{}, nil, nil); err == nil {
		t.Fatal("空 bounds 应报错")
	}
}
