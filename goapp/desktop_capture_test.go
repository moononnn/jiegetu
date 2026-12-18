package main

import (
	"context"
	"errors"
	"image"
	"strings"
	"testing"
)

func capRect(x, y, w, h int) image.Rectangle { return image.Rect(x, y, x+w, y+h) }

func capFrame(r image.Rectangle, fill byte) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	for i := 0; i+3 < len(img.Pix); i += 4 {
		img.Pix[i] = fill
		img.Pix[i+1] = fill
		img.Pix[i+2] = fill
		img.Pix[i+3] = 255
	}
	return img
}

func TestCaptureDesktopOrderTopologyAndGap(t *testing.T) {
	base := []image.Rectangle{capRect(-100, -50, 10, 10), capRect(0, 0, 10, 10)}
	var calls []image.Rectangle
	var frames []*image.NRGBA
	snapshot := func(_ context.Context, _ string, r image.Rectangle) (*image.NRGBA, error) {
		calls = append(calls, r)
		f := capFrame(r, 0x42)
		frames = append(frames, f)
		return f, nil
	}
	enumCalls := 0
	enumerate := func(context.Context) ([]image.Rectangle, error) {
		enumCalls++
		if enumCalls == 1 {
			return base, nil
		}
		// 之后的枚举换顺序：拓扑比较必须忽略枚举顺序。
		return []image.Rectangle{base[1], base[0]}, nil
	}
	f, err := captureDesktopWith(context.Background(), "helper", enumerate, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if f.Bounds != image.Rect(-100, -50, 10, 10) {
		t.Fatalf("bounds = %v", f.Bounds)
	}
	if f.Image.Bounds() != image.Rect(0, 0, 110, 60) {
		t.Fatalf("本地画布 = %v", f.Image.Bounds())
	}
	if len(calls) != 2 || calls[0] != base[0] || calls[1] != base[1] {
		t.Fatalf("采帧顺序 = %v", calls)
	}
	if enumCalls != len(base)+2 {
		t.Fatalf("枚举次数 = %d，应为 %d", enumCalls, len(base)+2)
	}
	// 屏 1 与世界 (-100,-50) 对齐，屏 2 与世界 (0,0) 对齐。
	i := f.Image.PixOffset(0, 0)
	if f.Image.Pix[i] != 0x42 || f.Image.Pix[i+3] != 0xFF {
		t.Fatalf("屏 1 像素 = %v", f.Image.Pix[i:i+4])
	}
	i = f.Image.PixOffset(100, 50)
	if f.Image.Pix[i] != 0x42 || f.Image.Pix[i+3] != 0xFF {
		t.Fatalf("屏 2 像素 = %v", f.Image.Pix[i:i+4])
	}
	// 空洞（世界 (0,-50)）为不透明黑。
	i = f.Image.PixOffset(100, 0)
	if f.Image.Pix[i] != 0 || f.Image.Pix[i+1] != 0 || f.Image.Pix[i+2] != 0 || f.Image.Pix[i+3] != 255 {
		t.Fatalf("空洞像素 = %v", f.Image.Pix[i:i+4])
	}
	// 与 composeDesktop 的共享 blit 结果逐字节一致。
	want, err := composeDesktop([]desktopTile{{Bounds: base[0], Frame: frames[0]}, {Bounds: base[1], Frame: frames[1]}})
	if err != nil {
		t.Fatal(err)
	}
	if want.Bounds != f.Bounds || string(want.Image.Pix) != string(f.Image.Pix) {
		t.Fatal("captureDesktopWith 与 composeDesktop 结果不一致")
	}
}

func TestCaptureDesktopSnapshotFailureNoOutput(t *testing.T) {
	base := []image.Rectangle{capRect(0, 0, 2, 2), capRect(10, 0, 2, 2)}
	var calls int
	snapshot := func(_ context.Context, _ string, r image.Rectangle) (*image.NRGBA, error) {
		calls++
		if calls == 2 {
			return nil, errors.New("boom")
		}
		return capFrame(r, 0x42), nil
	}
	enumerate := func(context.Context) ([]image.Rectangle, error) { return base, nil }
	f, err := captureDesktopWith(context.Background(), "helper", enumerate, snapshot)
	if err == nil {
		t.Fatal("采帧失败应报错")
	}
	if f != nil {
		t.Fatal("失败不得输出半成图")
	}
	if calls != 2 {
		t.Fatalf("采帧次数 = %d", calls)
	}
}

func TestCaptureDesktopCancelNoOutput(t *testing.T) {
	base := []image.Rectangle{capRect(0, 0, 2, 2), capRect(10, 0, 2, 2)}
	t.Run("调用前已取消", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var enumCalled bool
		f, err := captureDesktopWith(ctx, "helper",
			func(context.Context) ([]image.Rectangle, error) { enumCalled = true; return base, nil },
			func(context.Context, string, image.Rectangle) (*image.NRGBA, error) {
				t.Fatal("取消后不应采帧")
				return nil, nil
			})
		if err == nil || f != nil {
			t.Fatalf("err=%v frame=%v", err, f)
		}
		if enumCalled {
			t.Fatal("取消后不应枚举")
		}
	})
	t.Run("采帧中取消", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var enumCalls int
		enumerate := func(context.Context) ([]image.Rectangle, error) {
			enumCalls++
			return base, nil
		}
		snapshot := func(ctx context.Context, _ string, r image.Rectangle) (*image.NRGBA, error) {
			cancel()
			return nil, ctx.Err()
		}
		f, err := captureDesktopWith(ctx, "helper", enumerate, snapshot)
		if err == nil || f != nil {
			t.Fatalf("err=%v frame=%v", err, f)
		}
		if enumCalls != 2 {
			t.Fatalf("枚举次数 = %d", enumCalls)
		}
	})
}

func TestCaptureDesktopTopologyChangeNoOutput(t *testing.T) {
	base := []image.Rectangle{capRect(0, 0, 2, 2), capRect(10, 0, 2, 2)}
	changed := []image.Rectangle{capRect(0, 0, 2, 2), capRect(20, 0, 2, 2)}
	t.Run("采帧前变化", func(t *testing.T) {
		var enumCalls int
		enumerate := func(context.Context) ([]image.Rectangle, error) {
			enumCalls++
			if enumCalls == 1 {
				return base, nil
			}
			return changed, nil
		}
		f, err := captureDesktopWith(context.Background(), "helper", enumerate,
			func(context.Context, string, image.Rectangle) (*image.NRGBA, error) {
				t.Fatal("拓扑变化后不应采帧")
				return nil, nil
			})
		if err == nil || f != nil {
			t.Fatalf("err=%v frame=%v", err, f)
		}
	})
	t.Run("采完后变化", func(t *testing.T) {
		var enumCalls int
		enumerate := func(context.Context) ([]image.Rectangle, error) {
			enumCalls++
			if enumCalls == len(base)+2 {
				return changed, nil
			}
			return base, nil
		}
		f, err := captureDesktopWith(context.Background(), "helper", enumerate,
			func(_ context.Context, _ string, r image.Rectangle) (*image.NRGBA, error) {
				return capFrame(r, 0x42), nil
			})
		if err == nil || f != nil {
			t.Fatalf("err=%v frame=%v", err, f)
		}
	})
}

func TestCaptureDesktopBadFrameNoOutput(t *testing.T) {
	base := []image.Rectangle{capRect(0, 0, 2, 2)}
	// 只有一块屏时先被拒绝；这里给两块，让坏帧走到 blit。
	base = []image.Rectangle{capRect(0, 0, 2, 2), capRect(10, 0, 2, 2)}
	enumerate := func(context.Context) ([]image.Rectangle, error) { return base, nil }
	t.Run("尺寸不符", func(t *testing.T) {
		var calls int
		snapshot := func(_ context.Context, _ string, r image.Rectangle) (*image.NRGBA, error) {
			calls++
			return image.NewNRGBA(image.Rect(0, 0, 3, 3)), nil
		}
		f, err := captureDesktopWith(context.Background(), "helper", enumerate, snapshot)
		if err == nil || f != nil {
			t.Fatalf("err=%v frame=%v", err, f)
		}
		if calls != 1 {
			t.Fatalf("坏帧应在首屏即失败，calls=%d", calls)
		}
	})
	t.Run("nil 帧", func(t *testing.T) {
		snapshot := func(context.Context, string, image.Rectangle) (*image.NRGBA, error) {
			return nil, nil
		}
		f, err := captureDesktopWith(context.Background(), "helper", enumerate, snapshot)
		if err == nil || f != nil {
			t.Fatalf("err=%v frame=%v", err, f)
		}
	})
}

func TestCaptureDesktopBudgetBeforeHelper(t *testing.T) {
	// 单屏各自不超预算，但 union 超预算；snapshot 不得被调用。
	base := []image.Rectangle{capRect(-20000, -20000, 100, 100), capRect(20000, 20000, 100, 100)}
	var called bool
	f, err := captureDesktopWith(context.Background(), "helper",
		func(context.Context) ([]image.Rectangle, error) { return base, nil },
		func(context.Context, string, image.Rectangle) (*image.NRGBA, error) {
			called = true
			return nil, nil
		})
	if err == nil || f != nil {
		t.Fatalf("err=%v frame=%v", err, f)
	}
	if called {
		t.Fatal("预算检查必须早于任何 helper")
	}
}

func TestCaptureDesktopRejectsDuplicate(t *testing.T) {
	t.Run("重复 Bounds", func(t *testing.T) {
		base := []image.Rectangle{capRect(0, 0, 10, 10), capRect(0, 0, 10, 10)}
		var called bool
		f, err := captureDesktopWith(context.Background(), "helper",
			func(context.Context) ([]image.Rectangle, error) { return base, nil },
			func(context.Context, string, image.Rectangle) (*image.NRGBA, error) {
				called = true
				return nil, nil
			})
		if err == nil || f != nil {
			t.Fatalf("err=%v frame=%v", err, f)
		}
		if called {
			t.Fatal("重复 Bounds 应在采帧前拒绝")
		}
	})
}

func TestCaptureDesktopUsesCaptureProtocolForEveryScreen(t *testing.T) {
	helper, events := fakeEnv(t, "ok")
	base := []image.Rectangle{capRect(-4, 0, 2, 2), capRect(0, 0, 3, 2)}
	f, err := captureDesktopWith(context.Background(), helper,
		func(context.Context) ([]image.Rectangle, error) { return base, nil },
		func(ctx context.Context, path string, r image.Rectangle) (*image.NRGBA, error) {
			return Capture(ctx, path, r)
		})
	if err != nil || f == nil || f.Bounds != image.Rect(-4, 0, 3, 2) {
		t.Fatalf("err=%v frame=%v", err, f)
	}
	if got := waitFakeRecv(t, events, 2); strings.Count(got, "N") != 2 {
		t.Fatalf("helper 调用=%q", got)
	}
}

func TestCaptureDesktopOneScreenReusesFrame(t *testing.T) {
	base := []image.Rectangle{capRect(0, 0, 10, 10)}
	want := image.NewNRGBA(base[0])
	f, err := captureDesktopWith(context.Background(), "helper",
		func(context.Context) ([]image.Rectangle, error) { return base, nil },
		func(context.Context, string, image.Rectangle) (*image.NRGBA, error) { return want, nil })
	if err != nil || f == nil || f.Image != want || f.Bounds != base[0] {
		t.Fatalf("err=%v frame=%v", err, f)
	}
}

func TestCaptureDesktopCancellationDuringFinalCheck(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	base := []image.Rectangle{capRect(0, 0, 10, 10)}
	f, err := captureDesktopWith(ctx, "helper", func(context.Context) ([]image.Rectangle, error) {
		calls++
		if calls == 3 {
			cancel()
		}
		return base, nil
	}, func(context.Context, string, image.Rectangle) (*image.NRGBA, error) {
		return image.NewNRGBA(base[0]), nil
	})
	if !errors.Is(err, context.Canceled) || f != nil {
		t.Fatalf("err=%v frame=%v", err, f)
	}
}

func TestCaptureDisplayOnlyTargetAndScreens(t *testing.T) {
	base := []image.Rectangle{capRect(-10, 0, 4, 4), capRect(0, 0, 10, 10), capRect(20, 0, 4, 4)}
	target := base[1]
	var calls []image.Rectangle
	enumCalls := 0
	f, err := captureDisplayWith(context.Background(), "helper", target,
		func(context.Context) ([]image.Rectangle, error) {
			enumCalls++
			return base, nil
		},
		func(_ context.Context, _ string, r image.Rectangle) (*image.NRGBA, error) {
			calls = append(calls, r)
			return capFrame(r, 0x5A), nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if f.Bounds != target {
		t.Fatalf("bounds = %v", f.Bounds)
	}
	if f.Image == nil || f.Image.Bounds() != image.Rect(0, 0, 10, 10) {
		t.Fatalf("image = %v", f.Image)
	}
	if len(f.Screens) != len(base) || !sameDesktopTopology(f.Screens, base) {
		t.Fatalf("screens = %v", f.Screens)
	}
	if len(calls) != 1 || calls[0] != target {
		t.Fatalf("采帧调用 = %v", calls)
	}
	if enumCalls != 2 {
		t.Fatalf("枚举次数 = %d", enumCalls)
	}
}

func TestCaptureDisplayRejectsWrongOrDuplicateTarget(t *testing.T) {
	base := []image.Rectangle{capRect(0, 0, 10, 10), capRect(20, 0, 10, 10)}
	called := false
	snapshot := func(context.Context, string, image.Rectangle) (*image.NRGBA, error) {
		called = true
		return nil, nil
	}
	enumerate := func(context.Context) ([]image.Rectangle, error) { return base, nil }
	if _, err := captureDisplayWith(context.Background(), "helper", capRect(5, 5, 10, 10), enumerate, snapshot); err == nil {
		t.Fatal("不在物理屏中的 target 应拒绝")
	}
	dup := []image.Rectangle{capRect(0, 0, 10, 10), capRect(0, 0, 10, 10)}
	if _, err := captureDisplayWith(context.Background(), "helper", dup[0], func(context.Context) ([]image.Rectangle, error) { return dup, nil }, snapshot); err == nil {
		t.Fatal("重复匹配应拒绝")
	}
	if called {
		t.Fatal("错误选择不应触发采帧")
	}
}

func TestCaptureDisplayCancelNoOutput(t *testing.T) {
	base := []image.Rectangle{capRect(0, 0, 10, 10), capRect(20, 0, 10, 10)}
	target := base[0]
	t.Run("调用前已取消", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var enumCalled bool
		f, err := captureDisplayWith(ctx, "helper", target,
			func(context.Context) ([]image.Rectangle, error) { enumCalled = true; return base, nil },
			func(context.Context, string, image.Rectangle) (*image.NRGBA, error) {
				t.Fatal("取消后不应采帧")
				return nil, nil
			})
		if !errors.Is(err, context.Canceled) || f != nil {
			t.Fatalf("err=%v frame=%v", err, f)
		}
		if enumCalled {
			t.Fatal("取消后不应枚举")
		}
	})
	t.Run("采帧中取消", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var enumCalls int
		f, err := captureDisplayWith(ctx, "helper", target,
			func(context.Context) ([]image.Rectangle, error) { enumCalls++; return base, nil },
			func(ctx context.Context, _ string, r image.Rectangle) (*image.NRGBA, error) {
				cancel()
				return nil, ctx.Err()
			})
		if !errors.Is(err, context.Canceled) || f != nil {
			t.Fatalf("err=%v frame=%v", err, f)
		}
		if enumCalls != 1 {
			t.Fatalf("枚举次数 = %d", enumCalls)
		}
	})
}

func TestCaptureDisplayTopologyChangeNoOutput(t *testing.T) {
	base := []image.Rectangle{capRect(0, 0, 10, 10), capRect(20, 0, 10, 10)}
	changed := []image.Rectangle{capRect(0, 0, 10, 10), capRect(30, 0, 10, 10)}
	var enumCalls int
	f, err := captureDisplayWith(context.Background(), "helper", base[0],
		func(context.Context) ([]image.Rectangle, error) {
			enumCalls++
			if enumCalls == 2 {
				return changed, nil
			}
			return base, nil
		},
		func(context.Context, string, image.Rectangle) (*image.NRGBA, error) {
			return capFrame(image.Rect(0, 0, 10, 10), 0x5A), nil
		})
	if err == nil || f != nil {
		t.Fatalf("err=%v frame=%v", err, f)
	}
}

func TestCaptureDisplayBadFrameNoOutput(t *testing.T) {
	base := []image.Rectangle{capRect(0, 0, 10, 10), capRect(20, 0, 10, 10)}
	target := base[0]
	enumerate := func(context.Context) ([]image.Rectangle, error) { return base, nil }
	t.Run("尺寸不符", func(t *testing.T) {
		f, err := captureDisplayWith(context.Background(), "helper", target, enumerate,
			func(context.Context, string, image.Rectangle) (*image.NRGBA, error) {
				return image.NewNRGBA(image.Rect(0, 0, 3, 3)), nil
			})
		if err == nil || f != nil {
			t.Fatalf("err=%v frame=%v", err, f)
		}
	})
	t.Run("nil 帧", func(t *testing.T) {
		f, err := captureDisplayWith(context.Background(), "helper", target, enumerate,
			func(context.Context, string, image.Rectangle) (*image.NRGBA, error) { return nil, nil })
		if err == nil || f != nil {
			t.Fatalf("err=%v frame=%v", err, f)
		}
	})
}

func TestCaptureDisplayBudgetBeforeHelper(t *testing.T) {
	target := capRect(0, 0, 6001, 6001)
	var enumCalled, snapCalled bool
	_, err := captureDisplayWith(context.Background(), "helper", target,
		func(context.Context) ([]image.Rectangle, error) { enumCalled = true; return nil, nil },
		func(context.Context, string, image.Rectangle) (*image.NRGBA, error) {
			snapCalled = true
			return nil, nil
		})
	if err == nil {
		t.Fatal("超预算应拒绝")
	}
	if enumCalled || snapCalled {
		t.Fatal("预算校验必须早于枚举和 helper")
	}
}

func TestCaptureDesktopStreamingNegativeGap(t *testing.T) {
	helper, events := fakeEnv(t, "ok")
	base := []image.Rectangle{image.Rect(-5, -3, -1, 1), image.Rect(2, 0, 5, 2)}
	f, err := captureDesktopStreaming(context.Background(), helper, 0,
		func(context.Context) ([]image.Rectangle, error) { return base, nil },
		func(context.Context, string, image.Rectangle) (*image.NRGBA, error) {
			t.Fatal("多屏不应走整帧快照")
			return nil, nil
		},
		func(ctx context.Context, path string, r image.Rectangle, dst *image.NRGBA, dx, dy int) error {
			return captureInto(ctx, path, r, dst, dx, dy)
		})
	if err != nil || f == nil {
		t.Fatalf("err=%v frame=%v", err, f)
	}
	if f.Bounds != image.Rect(-5, -3, 5, 2) {
		t.Fatalf("bounds = %v", f.Bounds)
	}
	if f.Image == nil || f.Image.Bounds() != image.Rect(0, 0, 10, 5) {
		t.Fatalf("画布 = %v", f.Image)
	}
	if !sameDesktopTopology(f.Screens, base) {
		t.Fatalf("screens = %v", f.Screens)
	}
	mk := func(r image.Rectangle) *image.NRGBA {
		frame := image.NewNRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
		copy(frame.Pix, fakePayload(r.Dx(), r.Dy()))
		return frame
	}
	want, err := composeDesktop([]desktopTile{
		{Bounds: base[0], Frame: mk(base[0])},
		{Bounds: base[1], Frame: mk(base[1])},
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(want.Image.Pix) != string(f.Image.Pix) {
		t.Fatal("多屏流式读取结果与 composeDesktop 不一致")
	}
	// 世界 (0,-2) 位于两屏之间的间隙，必须是不透明黑。
	i := f.Image.PixOffset(5, 1)
	if f.Image.Pix[i] != 0 || f.Image.Pix[i+1] != 0 || f.Image.Pix[i+2] != 0 || f.Image.Pix[i+3] != 255 {
		t.Fatalf("间隙像素 = %v", f.Image.Pix[i:i+4])
	}
	if got := waitFakeRecv(t, events, 2); strings.Count(got, "N") != 2 {
		t.Fatalf("helper 调用=%q", got)
	}
}

func TestCaptureDesktopStreamingOneScreenFastPath(t *testing.T) {
	helper, events := fakeEnv(t, "ok")
	base := []image.Rectangle{image.Rect(-4, -2, 0, 1)}
	f, err := captureDesktopStreaming(context.Background(), helper, 0,
		func(context.Context) ([]image.Rectangle, error) { return base, nil },
		func(ctx context.Context, path string, r image.Rectangle) (*image.NRGBA, error) {
			return Capture(ctx, path, r)
		},
		func(context.Context, string, image.Rectangle, *image.NRGBA, int, int) error {
			t.Fatal("单屏不应走逐行写入")
			return nil
		})
	if err != nil || f == nil || f.Bounds != base[0] {
		t.Fatalf("err=%v frame=%v", err, f)
	}
	if f.Image == nil || f.Image.Bounds() != image.Rect(0, 0, 4, 3) {
		t.Fatalf("image = %v", f.Image)
	}
	if string(f.Image.Pix) != string(fakePayload(4, 3)) {
		t.Fatal("单屏快路径像素不符")
	}
	if got := waitFakeRecv(t, events, 1); strings.Count(got, "N") != 1 {
		t.Fatalf("helper 调用=%q", got)
	}
}

func TestCaptureDesktopStreamingShortReadNoOutput(t *testing.T) {
	helper, _ := fakeEnv(t, "short")
	base := []image.Rectangle{image.Rect(-4, 0, -2, 2), image.Rect(0, 0, 3, 2)}
	f, err := captureDesktopStreaming(context.Background(), helper, 0,
		func(context.Context) ([]image.Rectangle, error) { return base, nil },
		func(context.Context, string, image.Rectangle) (*image.NRGBA, error) {
			t.Fatal("多屏不应走整帧快照")
			return nil, nil
		},
		func(ctx context.Context, path string, r image.Rectangle, dst *image.NRGBA, dx, dy int) error {
			return captureInto(ctx, path, r, dst, dx, dy)
		})
	if err == nil || f != nil {
		t.Fatalf("err=%v frame=%v", err, f)
	}
	if !strings.Contains(err.Error(), "像素数据不足") {
		t.Fatalf("err = %v，应含像素数据不足", err)
	}
}

func TestCaptureDesktopStreamingBudgetBeforeHelper(t *testing.T) {
	base := []image.Rectangle{image.Rect(-20000, -20000, -19900, -19900), image.Rect(20000, 20000, 20100, 20100)}
	f, err := captureDesktopStreaming(context.Background(), "helper", 0,
		func(context.Context) ([]image.Rectangle, error) { return base, nil },
		func(context.Context, string, image.Rectangle) (*image.NRGBA, error) {
			t.Fatal("预算拒绝后不应采帧")
			return nil, nil
		},
		func(context.Context, string, image.Rectangle, *image.NRGBA, int, int) error {
			t.Fatal("预算拒绝后不应采帧")
			return nil
		})
	if err == nil || f != nil {
		t.Fatalf("err=%v frame=%v", err, f)
	}
}

var benchmarkDesktopRects = []image.Rectangle{
	image.Rect(-640, 0, 0, 400),
	image.Rect(20, 0, 660, 400),
	image.Rect(680, 0, 1320, 400),
}

func BenchmarkCaptureDesktopMultiOld(b *testing.B) {
	helper, _ := fakeEnv(b, "ok")
	base := benchmarkDesktopRects
	enumerate := func(context.Context) ([]image.Rectangle, error) { return base, nil }
	snapshot := func(ctx context.Context, path string, r image.Rectangle) (*image.NRGBA, error) {
		return Capture(ctx, path, r)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f, err := captureDesktopWith(context.Background(), helper, enumerate, snapshot)
		if err != nil || f == nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCaptureDesktopMultiStreaming(b *testing.B) {
	helper, _ := fakeEnv(b, "ok")
	base := benchmarkDesktopRects
	enumerate := func(context.Context) ([]image.Rectangle, error) { return base, nil }
	snapshot := func(ctx context.Context, path string, r image.Rectangle) (*image.NRGBA, error) {
		return Capture(ctx, path, r)
	}
	stream := func(ctx context.Context, path string, r image.Rectangle, dst *image.NRGBA, dx, dy int) error {
		return captureInto(ctx, path, r, dst, dx, dy)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f, err := captureDesktopStreaming(context.Background(), helper, 0, enumerate, snapshot, stream)
		if err != nil || f == nil {
			b.Fatal(err)
		}
	}
}

func TestCaptureDisplayUsesCaptureProtocol(t *testing.T) {
	helper, events := fakeEnv(t, "ok")
	base := []image.Rectangle{capRect(-4, 0, 2, 2), capRect(0, 0, 3, 2)}
	target := base[1]
	f, err := captureDisplayWith(context.Background(), helper, target,
		func(context.Context) ([]image.Rectangle, error) { return base, nil },
		func(ctx context.Context, path string, r image.Rectangle) (*image.NRGBA, error) {
			return Capture(ctx, path, r)
		})
	if err != nil || f == nil || f.Bounds != target {
		t.Fatalf("err=%v frame=%v", err, f)
	}
	if got := waitFakeRecv(t, events, 1); strings.Count(got, "N") != 1 {
		t.Fatalf("helper 调用=%q", got)
	}
}
