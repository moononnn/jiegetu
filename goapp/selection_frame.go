package main

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
)

// 选区冻结帧走进程内资源协议直传原始 RGBA 像素：
// mygo://localhost/_capture/selection/<token>/frame.rgba
// 免掉整帧 PNG 编码和 base64 过桥；页面 fetch 回来用 ImageData 直接画进 canvas。
// 像素顺序就是 helper 给的 RGBA（image.NRGBA 的 Pix 布局），不用换色、不用拷贝。

func (s *webSelectionSession) frameRGBA() ([]byte, int, int) {
	if s == nil {
		return nil, 0, 0
	}
	s.mu.Lock()
	frame := s.frame
	s.mu.Unlock()
	if frame == nil || frame.Image == nil {
		return nil, 0, 0
	}
	img := frame.Image
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 1 || h < 1 {
		return nil, 0, 0
	}
	rowBytes := w * 4
	start := img.PixOffset(b.Min.X, b.Min.Y)
	if img.Stride == rowBytes && len(img.Pix)-start == rowBytes*h {
		return img.Pix[start:], w, h
	}
	buf := make([]byte, rowBytes*h)
	for y := 0; y < h; y++ {
		copy(buf[y*rowBytes:], img.Pix[start+y*img.Stride:start+y*img.Stride+rowBytes])
	}
	return buf, w, h
}

// 整帧像素达到这个体积才先送半分辨率预览：小窗口本来就读得快，
// 多绕这一趟不划算；4K 整帧 33 MB，预览只有 8 MB。
const selectionPreviewMinBytes = 4 << 20

// previewRGBA 把冻结帧按 2×2 面积平均缩成半分辨率 RGBA。
// 选区页先拿这张小得多的图把窗口亮出来，高清整帧到了再换上去。
func (s *webSelectionSession) previewRGBA() ([]byte, int, int) {
	data, w, h := s.frameRGBA()
	rowBytes := w * 4
	pw, ph := w/2, h/2
	if pw < 1 || ph < 1 || len(data) < rowBytes*h {
		return nil, 0, 0
	}
	out := make([]byte, pw*ph*4)
	for y := 0; y < ph; y++ {
		top := data[(2*y)*rowBytes:]
		bottom := data[(2*y+1)*rowBytes:]
		dst := out[y*pw*4 : (y+1)*pw*4]
		for x := 0; x < pw; x++ {
			t0, t1 := top[8*x:8*x+4], top[8*x+4:8*x+8]
			b0, b1 := bottom[8*x:8*x+4], bottom[8*x+4:8*x+8]
			d := dst[4*x : 4*x+4]
			d[0] = uint8((uint16(t0[0]) + uint16(t1[0]) + uint16(b0[0]) + uint16(b1[0]) + 2) >> 2)
			d[1] = uint8((uint16(t0[1]) + uint16(t1[1]) + uint16(b0[1]) + uint16(b1[1]) + 2) >> 2)
			d[2] = uint8((uint16(t0[2]) + uint16(t1[2]) + uint16(b0[2]) + uint16(b1[2]) + 2) >> 2)
			d[3] = 255
		}
	}
	return out, pw, ph
}

// serveSelectionFrame 只认当前选区会话的冻结帧 token 和它自己的窗口。
// frame.rgba 给原始像素，preview.rgba 给半分辨率预览。
func (s *webShell) serveSelectionFrame(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || r.URL.Hostname() != "localhost" {
		http.NotFound(w, r)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/_capture/selection/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[0] == "" || (parts[1] != "frame.rgba" && parts[1] != "preview.rgba") {
		http.NotFound(w, r)
		return
	}
	s.layers.mu.Lock()
	live := s.sel
	s.layers.mu.Unlock()
	if live == nil {
		http.NotFound(w, r)
		return
	}
	live.mu.Lock()
	closed, token, win := live.closed, live.frameToken, live.win
	live.mu.Unlock()
	if closed || token == "" || parts[0] != token || win == nil {
		http.NotFound(w, r)
		return
	}
	if caller := mygo.CallerWindow(r.Context()); caller != nil && caller != win {
		http.NotFound(w, r)
		return
	}
	data := []byte(nil)
	event := "selection-frame"
	if parts[1] == "preview.rgba" {
		data, _, _ = live.previewRGBA()
		event = "selection-preview"
	} else {
		data, _, _ = live.frameRGBA()
	}
	if len(data) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
	diag.Record(event, map[string]any{"bytes": len(data), "ms": live.sinceCapture()})
}
