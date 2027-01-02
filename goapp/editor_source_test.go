package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo"

	"goapp/internal/settings"
)

func editorSourceTestShell(t *testing.T) (*webShell, *editorDoc) {
	t.Helper()
	dir := t.TempDir()
	shell := &webShell{profile: &previewProfile{file: filepath.Join(dir, "settings.json"), state: settings.Defaults()}}
	doc := &editorDoc{
		token:  "edit-token",
		source: synthFrame(4, 3).Image,
		rect:   image.Rect(0, 0, 4, 3),
		win:    &mygo.Window{},
		done:   make(chan struct{}),
	}
	shell.editor = doc
	return shell, doc
}

func TestServeEditorSourceStreamsPNG(t *testing.T) {
	shell, doc := editorSourceTestShell(t)
	url := "mygo://localhost" + editorSourceURL("edit-token")
	if !strings.HasSuffix(editorSourceURL("t"), "/source.png") {
		t.Fatalf("原图路由应是流式 PNG 地址：%s", editorSourceURL("t"))
	}
	for _, tc := range []struct {
		name   string
		method string
		path   string
		want   int
	}{
		{"正常", http.MethodGet, url, 200},
		{"错 token", http.MethodGet, "mygo://localhost/_capture/editor/other/source.png", 404},
		{"错路径", http.MethodGet, "mygo://localhost/_capture/editor/edit-token/source.rgba", 404},
		{"非 GET", http.MethodPost, url, 404},
	} {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		shell.serveEditorSource(w, r)
		if w.Code != tc.want {
			t.Fatalf("%s：状态 %d，想要 %d", tc.name, w.Code, tc.want)
		}
		if tc.want != 200 {
			continue
		}
		if w.Header().Get("Content-Type") != "image/png" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("回包头不对：%v", w.Header())
		}
		if w.Header().Get("Content-Length") != "" {
			t.Fatalf("流式回包不应先算整包长度：%q", w.Header().Get("Content-Length"))
		}
		var want bytes.Buffer
		if err := encodePNG(&want, doc.source); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(w.Body.Bytes(), want.Bytes()) {
			t.Fatalf("回包应等于文档原图的规范 PNG（%d vs %d 字节）", w.Body.Len(), want.Len())
		}
		dec, err := png.Decode(bytes.NewReader(w.Body.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		if dec.Bounds() != doc.source.Bounds() {
			t.Fatalf("解码尺寸不符：%v", dec.Bounds())
		}
		for y := 0; y < 3; y++ {
			for x := 0; x < 4; x++ {
				if got, want := nrgbaAt(t, dec, x, y), doc.source.NRGBAAt(x, y); got != want {
					t.Fatalf("像素 (%d,%d) 不一致：%v vs %v", x, y, got, want)
				}
			}
		}
	}

	// 文档关闭（done 关闭）或已换文档：过期地址拒绝。
	close(doc.done)
	w := httptest.NewRecorder()
	shell.serveEditorSource(w, httptest.NewRequest(http.MethodGet, url, nil))
	if w.Code != 404 {
		t.Fatalf("文档关闭后应 404，实际 %d", w.Code)
	}
	shell2, _ := editorSourceTestShell(t)
	shell2.editor = nil
	w = httptest.NewRecorder()
	shell2.serveEditorSource(w, httptest.NewRequest(http.MethodGet, url, nil))
	if w.Code != 404 {
		t.Fatalf("文档已清掉应 404，实际 %d", w.Code)
	}
	// 已换成另一份 token 的文档，旧地址失效。
	shell3, doc3 := editorSourceTestShell(t)
	doc3.token = "new-token"
	w = httptest.NewRecorder()
	shell3.serveEditorSource(w, httptest.NewRequest(http.MethodGet, url, nil))
	if w.Code != 404 {
		t.Fatalf("换文档后旧地址应 404，实际 %d", w.Code)
	}
}

type discardResponseWriter struct {
	header http.Header
	status int
	bytes  int
}

func (w *discardResponseWriter) Header() http.Header { return w.header }
func (w *discardResponseWriter) WriteHeader(code int) {
	w.status = code
}
func (w *discardResponseWriter) Write(p []byte) (int, error) {
	w.bytes += len(p)
	return len(p), nil
}

// TestServeEditorSourceStreamsWithoutFullCopy 验证 4K 级原图直出时 Go 侧不复制整图、
// 也不先攒整份 PNG：写出总量等于编码体积，额外分配只有编码器常数级缓冲；原图不被改动。
func TestServeEditorSourceStreamsWithoutFullCopy(t *testing.T) {
	measure := func(h int) (uint64, int) {
		const w = 320
		img := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				i := img.PixOffset(x, y)
				img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = uint8(x%256), uint8(y%256), 0x40, 255
			}
		}
		before := append([]byte(nil), img.Pix...)
		doc := &editorDoc{token: "big-token", source: img, rect: image.Rect(0, 0, w, h), win: &mygo.Window{}, done: make(chan struct{})}
		shell := &webShell{editor: doc}
		req := httptest.NewRequest(http.MethodGet, "mygo://localhost"+editorSourceURL("big-token"), nil)
		runtime.GC()
		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		out := &discardResponseWriter{header: make(http.Header)}
		shell.serveEditorSource(out, req)
		runtime.ReadMemStats(&m1)
		if out.status != 0 && out.status != http.StatusOK {
			t.Fatalf("%dpx 高：状态不对：%d", h, out.status)
		}
		if out.bytes < 1000 {
			t.Fatalf("%dpx 高：没写出 PNG 内容：%d 字节", h, out.bytes)
		}
		if !bytes.Equal(img.Pix, before) {
			t.Fatal("直出改动了文档原图")
		}
		return m1.TotalAlloc - m0.TotalAlloc, w * h * 4
	}
	small, _ := measure(512)
	big, bigImage := measure(4096)
	// 高度 8 倍时若整图复制/整张 PNG 缓冲会多出数 MB；流式只应有常数级行缓冲/压缩器分配。
	if big > small+512<<10 {
		t.Fatalf("直出分配随整图高度增长：512px 高 %d 字节，4096px 高 %d 字节", small, big)
	}
	if big >= uint64(bigImage)/2 {
		t.Fatalf("直出不应分配接近整图大小的内存：alloc=%d 图像=%d 字节", big, bigImage)
	}
}

func TestEditorOpenPayloadCarriesRestrictedURLNotDataURL(t *testing.T) {
	payload := editorOpenPayload{
		Token:          "edit-token",
		Width:          400,
		Height:         300,
		RoundedDefault: true,
		SourceURL:      editorSourceURL("edit-token"),
		Mode:           "stash",
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "dataUrl") || strings.Contains(text, "data:image") {
		t.Fatalf("打开事件不该再带整图 data URL：%s", text)
	}
	if !strings.Contains(text, `"sourceUrl":"/_capture/editor/edit-token/source.png"`) {
		t.Fatalf("打开事件应带受限取图地址：%s", text)
	}
	if len(raw) > 300 {
		t.Fatalf("打开事件应只剩元数据，实际 %d 字节：%s", len(raw), text)
	}
}

// BenchmarkBatchBEditorPayloadBuild 编辑打开事件只剩元数据后的构包开销（对照旧的 4K PNG+base64）。
func BenchmarkBatchBEditorPayloadBuild(b *testing.B) {
	payload := editorOpenPayload{Token: "edit-token", Width: 3840, Height: 2160, RoundedDefault: true, SourceURL: editorSourceURL("edit-token")}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := json.Marshal(payload)
		if err != nil || len(raw) == 0 {
			b.Fatal("bad payload")
		}
	}
}

// BenchmarkBatchBEditorSourcePNGStream 4K 原图按需流式 PNG 直出：写到丢弃下游，只算编码流式开销。
func BenchmarkBatchBEditorSourcePNGStream(b *testing.B) {
	doc := &editorDoc{token: "t", source: perfBatchA4KFrame().Image, win: &mygo.Window{}, done: make(chan struct{})}
	shell := &webShell{editor: doc}
	req := httptest.NewRequest(http.MethodGet, "mygo://localhost"+editorSourceURL("t"), nil)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out := &discardResponseWriter{header: make(http.Header)}
		shell.serveEditorSource(out, req)
	}
}
