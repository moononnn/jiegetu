package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/egoist/mygo"
)

// TestFrameRGBAReturnsPreviewPixels 检查原始像素直出：同一布局直接返回，不用重排。
func TestFrameRGBAReturnsPreviewPixels(t *testing.T) {
	frame := synthFrame(4, 3)
	live := &webSelectionSession{frame: frame}
	data, w, h := live.frameRGBA()
	if w != 4 || h != 3 || len(data) != 4*3*4 {
		t.Fatalf("尺寸不对：%dx%d，%d 字节", w, h, len(data))
	}
	if !bytes.Equal(data, frame.Image.Pix) {
		t.Fatal("像素内容不一致")
	}
}

func TestServeSelectionFrameChecksTokenAndOwner(t *testing.T) {
	win := &mygo.Window{}
	frame := synthFrame(4, 3)
	live := &webSelectionSession{frame: frame, win: win, frameToken: "round-token"}
	shell := &webShell{sel: live}
	init, err := (&selectionService{shell: shell}).Init()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		method string
		path   string
		want   int
	}{
		{"正常", http.MethodGet, "mygo://localhost" + init.PixelsURL, 200},
		{"预览正常", http.MethodGet, "mygo://localhost/_capture/selection/round-token/preview.rgba", 200},
		{"预览错 token", http.MethodGet, "mygo://localhost/_capture/selection/other/preview.rgba", 404},
		{"错 token", http.MethodGet, "mygo://localhost/_capture/selection/other/frame.rgba", 404},
		{"错路径", http.MethodGet, "mygo://localhost/_capture/selection/round-token/frame.png", 404},
		{"非 GET", http.MethodPost, "mygo://localhost" + init.PixelsURL, 404},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		shell.serveSelectionFrame(w, r)
		if w.Code != tc.want {
			t.Fatalf("%s：状态 %d，想要 %d", tc.name, w.Code, tc.want)
		}
		if tc.want == 200 {
			if w.Header().Get("Content-Type") != "application/octet-stream" {
				t.Fatalf("%s：回包类型 %s", tc.name, w.Header().Get("Content-Type"))
			}
			want := frame.Image.Pix
			if strings.HasSuffix(tc.path, "/preview.rgba") {
				want = []byte{1, 1, 0x40, 0xFF, 3, 1, 0x40, 0xFF} // 4×3 → 2×1，2×2 面积平均
			}
			if !bytes.Equal(w.Body.Bytes(), want) {
				t.Fatalf("%s：回包不对，%d 字节", tc.name, w.Body.Len())
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("缺少 no-store")
			}
		}
	}
}

// TestSelectionInitOffersPreviewOnlyForLargeFrames 确认半分辨率预览只给大帧，
// 小窗口整帧本来就快，不多绕这一趟。
func TestSelectionInitOffersPreviewOnlyForLargeFrames(t *testing.T) {
	small := &webSelectionSession{frame: synthFrame(4, 3)}
	init, err := (&selectionService{shell: &webShell{sel: small}}).Init()
	if err != nil {
		t.Fatal(err)
	}
	if init.PreviewURL != "" {
		t.Fatalf("小帧不应给预览地址：%q", init.PreviewURL)
	}
	big := &webSelectionSession{frame: synthFrame(1024, 1024)}
	init, err = (&selectionService{shell: &webShell{sel: big}}).Init()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(init.PreviewURL, "/preview.rgba") || !strings.Contains(init.PreviewURL, init.PixelsURL[:strings.LastIndex(init.PixelsURL, "/")]) {
		t.Fatalf("大帧应给同一 token 的预览地址：%q", init.PreviewURL)
	}
}
