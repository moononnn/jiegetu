package main

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestVideoMaskURLCarriesDisplayAndLocalROI(t *testing.T) {
	display := frameRect{X: -1920, Y: 0, Width: 1920, Height: 1080}
	roi := frameRect{X: -1500, Y: 120, Width: 600, Height: 400}
	href, err := videoMaskURL(display, roi)
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "/renderer/video-mask.html?layout="
	if !strings.HasPrefix(href, prefix) {
		t.Fatalf("URL = %q", href)
	}
	raw, err := url.QueryUnescape(strings.TrimPrefix(href, prefix))
	if err != nil {
		t.Fatal(err)
	}
	var layout struct {
		Frame  frameRect `json:"frame"`
		Pixels frameRect `json:"pixels"`
	}
	if err := json.Unmarshal([]byte(raw), &layout); err != nil {
		t.Fatal(err)
	}
	if layout.Frame != display {
		t.Fatalf("frame = %+v，应为 %+v", layout.Frame, display)
	}
	wantPixels := frameRect{X: 420, Y: 120, Width: 600, Height: 400}
	if layout.Pixels != wantPixels {
		t.Fatalf("pixels = %+v，应为帧内局部 %+v", layout.Pixels, wantPixels)
	}
}

func TestSquareMaskURLUsesScrollMask(t *testing.T) {
	href, err := squareMaskURL(frameRect{X: 0, Y: 0, Width: 1920, Height: 1080}, frameRect{X: 100, Y: 100, Width: 400, Height: 300})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(href, "/renderer/scroll-mask.html?layout=") {
		t.Fatalf("URL = %q", href)
	}
}

func TestVideoMaskURLRejectsInvalidGeometry(t *testing.T) {
	display := frameRect{X: 0, Y: 0, Width: 1920, Height: 1080}
	for _, tc := range []struct {
		name    string
		display frameRect
		roi     frameRect
	}{
		{"空选区", display, frameRect{}},
		{"越过右边", display, frameRect{X: 1800, Y: 100, Width: 200, Height: 200}},
		{"越过上边", display, frameRect{X: 100, Y: -10, Width: 200, Height: 200}},
		{"显示器为空", frameRect{}, frameRect{X: 0, Y: 0, Width: 200, Height: 200}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if href, err := videoMaskURL(tc.display, tc.roi); err == nil || href != "" {
				t.Fatalf("应拒绝：%q", href)
			}
		})
	}
}
