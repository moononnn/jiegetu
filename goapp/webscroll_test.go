package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWebScrollUsesOneContinuousSourceAndSkipsDuplicateFrames(t *testing.T) {
	helper, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	received := filepath.Join(t.TempDir(), "commands")
	t.Setenv("GOAPP_FAKE_SCROLL_MODE", "dupe")
	t.Setenv("GOAPP_FAKE_SCROLL_RECV", received)
	source, err := OpenScrollSource(context.Background(), helper, image.Rect(0, 0, 50, 100))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	s := &webShell{scroll: &webScrollSession{token: "scroll", source: source}}
	svc := &selectionService{shell: s}
	if frame, err := svc.NativeFrame("scroll"); err != nil || !frame.Fresh || frame.Width != 50 || frame.Height != 100 {
		t.Fatalf("first frame: %d×%d, fresh=%t, err=%v", frame.Width, frame.Height, frame.Fresh, err)
	}
	if frame, err := svc.NativeFrame("scroll"); err != nil || frame.Fresh || frame.Data != "" {
		t.Fatalf("unchanged frame should be skipped: fresh=%t, err=%v", frame.Fresh, err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	if commands, err := os.ReadFile(received); err != nil || string(commands) != "NNQ" {
		t.Fatalf("expected one process to read both samples and quit, got %q: %v", commands, err)
	}
}

// testPNGDataURL 造一张声明尺寸与实际像素一致的小 PNG data URL。
func testPNGDataURL(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	buf := &bytes.Buffer{}
	if err := png.Encode(buf, img); err != nil {
		t.Fatalf("编码测试 PNG 失败：%v", err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestWebScrollRegionUsesSharedConstraints(t *testing.T) {
	left := image.Rect(-1920, -120, 0, 960)
	right := image.Rect(0, 0, 2560, 1440)
	frame := &desktopFrame{Bounds: left.Union(right), Screens: []image.Rectangle{left, right}}
	for _, tc := range []struct {
		name       string
		local      image.Rectangle
		current    []image.Rectangle
		roi, owner image.Rectangle
		wantErr    string
	}{
		{
			name:    "负原点屏换算成物理绝对坐标",
			local:   image.Rect(80, 70, 760, 430),
			current: []image.Rectangle{right, left},
			roi:     image.Rect(-1840, -50, -1160, 310),
			owner:   left,
		},
		{
			name:    "跨屏选区拒绝",
			local:   image.Rect(1800, 150, 2100, 750),
			current: []image.Rectangle{left, right},
			wantErr: "同一块",
		},
		{
			name:    "小于 48×96 拒绝",
			local:   image.Rect(10, 20, 57, 420),
			current: []image.Rectangle{left, right},
			wantErr: "48 × 96",
		},
		{
			name:    "拓扑过期拒绝",
			local:   image.Rect(80, 70, 760, 430),
			current: []image.Rectangle{left},
			wantErr: "配置已变化",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			roi, owner, err := resolveWebScrollRegion(frame, tc.local, tc.current)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !roi.Empty() || !owner.Empty() {
					t.Fatalf("ROI=%v owner=%v err=%v，想要错误含 %q", roi, owner, err, tc.wantErr)
				}
				return
			}
			if err != nil || roi != tc.roi || owner != tc.owner {
				t.Fatalf("ROI=%v owner=%v err=%v，想要 %v %v", roi, owner, err, tc.roi, tc.owner)
			}
			if got := frameLocalROI(frame.Bounds, roi); got != tc.local {
				t.Fatalf("物理 ROI 回转局部坐标 = %v，想要 %v", got, tc.local)
			}
		})
	}
}

func TestBeginScrollRejectsUnsafeSelectionBeforeOpeningWindows(t *testing.T) {
	old := webScrollDisplays
	webScrollDisplays = func() ([]image.Rectangle, error) {
		return []image.Rectangle{image.Rect(0, 0, 400, 300)}, nil
	}
	t.Cleanup(func() { webScrollDisplays = old })

	shell, _, _ := newTestShell(t, false)
	svc := &selectionService{shell: shell}
	ok, err := svc.BeginScroll(frameRect{X: 10, Y: 10, Width: 20, Height: 20}, 400, 300)
	if ok || err == nil {
		t.Fatalf("小框应被拒绝：ok=%v err=%v", ok, err)
	}
	if !strings.Contains(err.Error(), "48 × 96") {
		t.Fatalf("错误文案 = %q", err)
	}
	if shell.scroll != nil {
		t.Fatal("拒绝后不该留下长截图会话")
	}
}

func TestScrollProgressBuildsBoundedStatus(t *testing.T) {
	session := &webScrollSession{pixels: frameRect{Width: 120, Height: 200}}
	state := map[string]any{
		"height":  float64(320),
		"message": "已对齐 · 上下滚动继续接长",
		"reference": map[string]any{
			"dataUrl": testPNGDataURL(t, 960, 320),
			"width":   float64(960),
			"height":  float64(320),
		},
		"preview": map[string]any{
			"dataUrl":      testPNGDataURL(t, 240, 480),
			"width":        float64(240),
			"height":       float64(480),
			"sourceHeight": float64(320),
		},
		"viewport": map[string]any{"top": float64(10), "height": float64(50), "matched": true},
		"ignored":  map[string]any{"nested": "不该过桥"},
	}
	status, ok := scrollProgressStatus(session, state)
	if !ok {
		t.Fatal("合法进度被丢弃")
	}
	if status.Height != 320 || status.Added != 120 || !status.CanFinish {
		t.Fatalf("顶层字段 = %+v", status)
	}
	if status.Reference == nil || status.Reference.Width != 960 || status.Reference.Height != 320 {
		t.Fatalf("参照 = %+v", status.Reference)
	}
	if status.Preview == nil || status.Preview.Width != 240 || status.Preview.SourceHeight != 320 {
		t.Fatalf("预览 = %+v", status.Preview)
	}
	if status.Viewport == nil || status.Viewport.Top != 10 || status.Viewport.Height != 50 || !status.Viewport.Matched {
		t.Fatalf("视口 = %+v", status.Viewport)
	}

	encoded, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"height", "added", "message", "canFinish", "reference", "preview", "viewport"} {
		if _, exists := fields[key]; !exists {
			t.Errorf("缺少字段 %q：%s", key, encoded)
		}
	}
	if _, exists := fields["ignored"]; exists {
		t.Fatalf("无关 payload 过了桥：%s", encoded)
	}
}

func TestScrollProgressDropsInvalidTopLevelState(t *testing.T) {
	session := &webScrollSession{pixels: frameRect{Width: 120, Height: 200}}
	for _, state := range []map[string]any{
		{"height": 200.5, "message": "小数高度"},
		{"height": 199, "message": "低于种子高度"},
		{"height": 30_001, "message": "超过上限"},
		{"height": "320", "message": "字符串高度"},
		{"height": float64(320)},
		{"height": float64(320), "message": 7},
	} {
		if status, ok := scrollProgressStatus(session, state); ok {
			t.Fatalf("状态 %v 应被丢弃，得到 %+v", state, status)
		}
	}
}

func TestScrollProgressKeepsTrustedImagesOnBadPayload(t *testing.T) {
	trustedRef := &scrollBarReference{DataURL: testPNGDataURL(t, 960, 320), Width: 960, Height: 320}
	trustedPreview := &scrollBarPreview{
		DataURL: testPNGDataURL(t, 240, 480), Width: 240, Height: 480, SourceHeight: 320,
	}
	session := &webScrollSession{
		pixels: frameRect{Width: 120, Height: 200},
		lastStatus: scrollBarStatus{
			Height: 320, Added: 120, Reference: trustedRef, Preview: trustedPreview,
			Viewport: &scrollBarViewport{Top: 10, Height: 50, Matched: true},
		},
	}
	state := map[string]any{
		"height":  float64(320),
		"message": "继续",
		"reference": map[string]any{
			"dataUrl": "data:image/png;base64,AAAA",
			"width":   float64(960),
			"height":  float64(320),
		},
		"preview": map[string]any{
			"dataUrl":      trustedPreview.DataURL,
			"width":        float64(240),
			"height":       float64(480),
			"sourceHeight": float64(999),
		},
	}
	status, ok := scrollProgressStatus(session, state)
	if !ok {
		t.Fatal("合法顶层进度被丢弃")
	}
	if status.Reference != trustedRef || status.Preview != trustedPreview {
		t.Fatalf("坏载荷不该顶掉可信图片：%+v %+v", status.Reference, status.Preview)
	}
	// 视口缺失时沿用旧位置，但来源高度对不上只能报未匹配。
	if status.Viewport == nil || status.Viewport.Matched || status.Viewport.Top != 10 {
		t.Fatalf("视口回退 = %+v", status.Viewport)
	}

	noPreview := &webScrollSession{pixels: session.pixels, lastStatus: session.lastStatus}
	noPreview.lastStatus.Preview = nil
	status, ok = scrollProgressStatus(noPreview, state)
	if !ok {
		t.Fatal("合法顶层进度被丢弃")
	}
	if status.Viewport != nil {
		t.Fatalf("没有同源预览时不应保留位置框：%+v", status.Viewport)
	}
}

func TestScrollProgressGatesViewportMatchOnPreviewSource(t *testing.T) {
	session := &webScrollSession{pixels: frameRect{Width: 120, Height: 200}}
	state := map[string]any{
		"height":  float64(320),
		"message": "继续",
		"preview": map[string]any{
			"dataUrl":      testPNGDataURL(t, 240, 480),
			"width":        float64(240),
			"height":       float64(480),
			"sourceHeight": float64(999),
		},
		"viewport": map[string]any{"top": float64(0), "height": float64(96), "matched": true},
	}
	status, ok := scrollProgressStatus(session, state)
	if !ok {
		t.Fatal("合法顶层进度被丢弃")
	}
	if status.Viewport == nil || status.Viewport.Matched {
		t.Fatalf("预览来源高度不一致时 matched 应为 false：%+v", status.Viewport)
	}
}

func TestScrollProgressRejectsOversizeDataURL(t *testing.T) {
	oversize := "data:image/png;base64," + strings.Repeat("A", scrollReferenceMaxData+1)
	session := &webScrollSession{pixels: frameRect{Width: 120, Height: 200}}
	state := map[string]any{
		"height": float64(320), "message": "继续",
		"reference": map[string]any{"dataUrl": oversize, "width": float64(960), "height": float64(320)},
	}
	status, ok := scrollProgressStatus(session, state)
	if !ok {
		t.Fatal("顶层字段合法就不该整条丢弃")
	}
	if status.Reference != nil {
		t.Fatal("超限 data URL 不该被转发")
	}
}

func TestScrollProgressChecksToken(t *testing.T) {
	shell := &webShell{scroll: &webScrollSession{token: "tok", pixels: frameRect{Width: 48, Height: 96}}}
	svc := &selectionService{shell: shell}
	state := map[string]any{"height": float64(96), "message": "开始"}

	if ok, err := svc.ScrollProgress("other", state); ok || err != nil {
		t.Fatalf("错 token 应静默丢弃：ok=%v err=%v", ok, err)
	}
	ok, err := svc.ScrollProgress("tok", state)
	if !ok || err != nil {
		t.Fatalf("本轮 token 应通过：ok=%v err=%v", ok, err)
	}
	if shell.scroll.lastStatus.Height != 96 || !shell.scroll.lastStatus.CanFinish {
		t.Fatalf("状态未落地：%+v", shell.scroll.lastStatus)
	}
}

func TestPreviewImageRequiresTokenAndReturnsFullOriginal(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 1200, 300))
	for i := range img.Pix {
		img.Pix[i] = uint8(i % 251)
	}
	shell := &webShell{scrollPreview: &webScrollSession{token: "tok", long: img}}
	svc := &selectionService{shell: shell}

	if got, err := svc.PreviewImage("other"); err == nil || got.DataURL != "" {
		t.Fatalf("错 token 应报错：%+v %v", got, err)
	}
	got, err := svc.PreviewImage("tok")
	if err != nil {
		t.Fatal(err)
	}
	// 1200 宽超过浮条缩略上限，原图接口不能给缩小图。
	if got.Width != 1200 || got.Height != 300 {
		t.Fatalf("回包尺寸 = %dx%d", got.Width, got.Height)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(got.DataURL, pngDataURLPrefix))
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	nrgba, ok := decoded.(*image.NRGBA)
	if !ok {
		t.Fatalf("解码类型 = %T", decoded)
	}
	if nrgba.Bounds() != img.Bounds() || !bytes.Equal(nrgba.Pix, img.Pix) {
		t.Fatal("原图像素不一致")
	}
}
