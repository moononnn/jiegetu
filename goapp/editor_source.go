package main

import (
	"net/http"
	"strings"

	"github.com/egoist/mygo"
)

// 编辑文档原图走受限资源路由按需直传，直接流式输出 PNG：
// mygo://localhost/_capture/editor/<token>/source.png
// 打开事件只带受限地址与必要元数据，不再把整图 PNG/base64 塞进事件。
// 页面用原图打开路径（img.src）直接解码这个同源 URL：不在 JS 里留整图字符串、ArrayBuffer
// 或临时 canvas；Go 侧 png.Encode 直接把文档原图按行压给 mygo 协议的响应流
// （Windows 由 SchemeBodyWriter 分块背压，管道上限 1MiB），不额外缓存整份 PNG，也不复制原图。

// editorSourceURL 是编辑窗取原图的受限地址（同源、带文档 token）。
func editorSourceURL(token string) string {
	return "/_capture/editor/" + token + "/source.png"
}

type countingResponseWriter struct {
	http.ResponseWriter
	written int
}

func (w *countingResponseWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.written += n
	return n, err
}

// serveEditorSource 只认当前编辑文档的 token 和它自己的窗口；文档关闭/过期/换文档后一律 404。
func (s *webShell) serveEditorSource(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || r.URL.Hostname() != "localhost" {
		http.NotFound(w, r)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/_capture/editor/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] != "source.png" {
		http.NotFound(w, r)
		return
	}
	doc := s.editor
	if doc == nil || doc.token != parts[0] || doc.win == nil || doc.source == nil {
		http.NotFound(w, r)
		return
	}
	if doc.done != nil {
		select {
		case <-doc.done:
			http.NotFound(w, r)
			return
		default:
		}
	}
	if caller := mygo.CallerWindow(r.Context()); caller != nil && caller != doc.win {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "image/png")
	counter := &countingResponseWriter{ResponseWriter: w}
	if err := encodePNG(counter, doc.source); err != nil {
		diag.Record("editor-source-failed", map[string]any{"bytes": counter.written})
		return
	}
	diag.Record("editor-source", map[string]any{"bytes": counter.written})
}
