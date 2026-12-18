package main

import (
	"context"
	"image"
	"strings"
	"testing"
)

func TestApplyLongCaptureResult(t *testing.T) {
	a, tt, _ := newTestApp(t)
	original := a.img
	if _, shown := tt.Find("长截图"); shown {
		t.Fatal("合成预览不能开启长截")
	}
	a.sel = image.Rect(4, 6, 160, 180)
	a.captureOrigin = originOfDesktopFrame(&desktopFrame{Bounds: original.Bounds(), Screens: []image.Rectangle{original.Bounds()}})
	tt.Frame()
	if _, shown := tt.Find("长截图"); !shown {
		t.Fatal("桌面预览缺长截入口")
	}
	result := ScrollRunResult{Image: image.NewNRGBA(image.Rect(0, 0, 100, 700)), Interrupted: true}
	prior := a.sel
	a.applyLongCaptureResult(result, context.Canceled)
	if a.img != original || a.sel != prior || !strings.Contains(a.status, "已取消") {
		t.Fatalf("取消改动了源：%v", a.status)
	}
	a.applyLongCaptureResult(result, nil)
	if a.img != result.Image || a.sel != result.Image.Bounds() || len(a.captureOrigin.screens) != 0 || !strings.Contains(a.status, "已拼接部分") {
		t.Fatalf("中断成图状态不符：%v %v", a.sel, a.status)
	}
	tt.Frame()
	if _, shown := tt.Find("长截图"); shown {
		t.Fatal("拼接结果不能作为屏幕坐标源")
	}
}
