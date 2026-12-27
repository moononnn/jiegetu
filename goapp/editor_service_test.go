package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"

	"goapp/internal/settings"
)

// editorTestShell 造一个挂好选区会话与编辑文档的产品壳，剪贴板与保存都隔离。
func editorTestShell(t *testing.T) (*webShell, *editorDoc) {
	t.Helper()
	dir := t.TempDir()
	shell := &webShell{
		profile: &previewProfile{file: dir + "/settings.json", state: settings.Defaults()},
	}
	shell.profile.state.SaveFolder = dir + "/shots"
	frame := synthFrame(400, 300)
	shell.sel = &webSelectionSession{frame: frame, done: make(chan struct{})}
	doc := &editorDoc{
		token:  "doc-token",
		source: synthFrame(120, 90).Image,
		rect:   image.Rect(10, 10, 130, 100),
		done:   make(chan struct{}),
	}
	shell.editor = doc
	var copied []byte
	clipboardWrite = func(data transfer.Data) error {
		payload, err := data.Read(transfer.PNG)
		if err != nil {
			return err
		}
		copied = append(copied[:0], payload...)
		return nil
	}
	t.Cleanup(func() {
		clipboardWrite = func(data transfer.Data) error { return mygo.Clipboard.Write(data) }
	})
	return shell, doc
}

// encodeTestPNG 造一张纯色 PNG 的 base64，模拟编辑页交出的成图。
func encodeTestPNG(t *testing.T, w, h int) string {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 10, G: 20, B: 30, A: 255})
		}
	}
	buf := &bytes.Buffer{}
	if err := png.Encode(buf, img); err != nil {
		t.Fatalf("编码失败：%v", err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestEditorCommitRejectsWrongTokenAndBadBytes(t *testing.T) {
	shell, _ := editorTestShell(t)
	svc := &editorService{shell: shell}
	if _, err := svc.Commit("copy", map[string]any{"token": "other", "png": encodeTestPNG(t, 4, 4)}); err == nil {
		t.Fatal("token 不符应当报错")
	}
	if _, err := svc.Commit("copy", map[string]any{"token": "doc-token", "png": "not-base64"}); err == nil {
		t.Fatal("坏编码应当报错")
	}
	if _, err := svc.Commit("copy", map[string]any{"token": "doc-token", "png": base64.StdEncoding.EncodeToString([]byte("hello"))}); err == nil {
		t.Fatal("非 PNG 应当报错")
	}
	if _, err := svc.Commit("edit", map[string]any{"token": "doc-token", "png": encodeTestPNG(t, 4, 4)}); err == nil {
		t.Fatal("未知动作应当报错")
	}
}

func TestEditorReadyRequiresToken(t *testing.T) {
	shell, doc := editorTestShell(t)
	svc := &editorService{shell: shell}
	if ok, _ := svc.Ready("doc-token"); !ok || !doc.ready {
		t.Fatal("正确 token 应当就绪")
	}
	if ok, err := svc.Ready("other"); ok || err == nil {
		t.Fatal("错误 token 应当报错")
	}
}

func TestEditorOpenFailedDropsDoc(t *testing.T) {
	shell, _ := editorTestShell(t)
	svc := &editorService{shell: shell}
	if ok, _ := svc.OpenFailed("doc-token", "解码失败"); !ok {
		t.Fatal("应当接受打开失败")
	}
	if shell.editor != nil {
		t.Fatal("打开失败后文档应当清掉")
	}
}

func TestEditSourceCropsFrame(t *testing.T) {
	dir := t.TempDir()
	shell := &webShell{profile: &previewProfile{file: dir + "/settings.json", state: settings.Defaults()}}
	frame := synthFrame(400, 300)
	shell.sel = &webSelectionSession{frame: frame, rounded: true, done: make(chan struct{})}
	opened := 0
	openEditorWindowFunc = func(s *webShell, doc *editorDoc) error {
		opened++
		return nil
	}
	t.Cleanup(func() { openEditorWindowFunc = (*webShell).openEditorWindow })
	svc := &selectionService{shell: shell}
	source, err := svc.EditSource(frameRect{X: 10, Y: 10, Width: 60, Height: 40}, "", "", 400, 300)
	if err != nil {
		t.Fatalf("打开编辑源失败：%v", err)
	}
	if source.Width != 60 || source.Height != 40 {
		t.Fatalf("文档尺寸 %dx%d", source.Width, source.Height)
	}
	if shell.editor == nil || shell.editor.token != source.Token {
		t.Fatal("编辑文档没有挂上")
	}
	if !shell.editor.rounded {
		t.Fatal("默认圆角应当跟随设置")
	}
	if opened != 1 {
		t.Fatalf("编辑窗应当只开一次，实际 %d", opened)
	}
	// 同一次截图再点编辑：复用同一份文档，不重裁。
	again, err := svc.EditSource(frameRect{X: 0, Y: 0, Width: 10, Height: 10}, "", "", 400, 300)
	if err != nil || again.Token != source.Token {
		t.Fatalf("应当复用文档：%+v %v", again, err)
	}
}

func TestEditSourceUsesWholeLongImage(t *testing.T) {
	dir := t.TempDir()
	shell := &webShell{profile: &previewProfile{file: dir + "/settings.json", state: settings.Defaults()}}
	frame := synthFrame(400, 300)
	shell.sel = &webSelectionSession{frame: frame, rounded: true, done: make(chan struct{})}
	long := image.NewNRGBA(image.Rect(0, 0, 240, 4200))
	shell.scrollPreview = &webScrollSession{token: "long-token", long: long}
	opened := 0
	openEditorWindowFunc = func(s *webShell, doc *editorDoc) error {
		opened++
		return nil
	}
	t.Cleanup(func() { openEditorWindowFunc = (*webShell).openEditorWindow })
	svc := &selectionService{shell: shell}
	if _, err := svc.EditSource(frameRect{X: 10, Y: 10, Width: 60, Height: 40}, "stale-token", "", 400, 300); err == nil {
		t.Fatal("长图 token 不符应当报错")
	}
	if shell.editor != nil || opened != 0 {
		t.Fatal("长图 token 不符不应建文档或开窗")
	}
	source, err := svc.EditSource(frameRect{X: 10, Y: 10, Width: 60, Height: 40}, "long-token", "仅保留已接部分", 400, 300)
	if err != nil {
		t.Fatalf("打开长图编辑源失败：%v", err)
	}
	if source.Width != 240 || source.Height != 4200 {
		t.Fatalf("长图编辑文档应是整张长图，实际 %dx%d", source.Width, source.Height)
	}
	if shell.editor == nil || shell.editor.source != long {
		t.Fatal("编辑文档应指向拼好的长图")
	}
	if shell.editor.rounded {
		t.Fatal("长图编辑不应默认圆角")
	}
	if opened != 1 {
		t.Fatalf("编辑窗应当只开一次，实际 %d", opened)
	}
}

func TestEditStateDiscardClearsDoc(t *testing.T) {
	shell, _ := editorTestShell(t)
	svc := &selectionService{shell: shell}
	if ok, err := svc.EditState("doc-token", "discard"); !ok || err != nil {
		t.Fatalf("discard 失败：%v", err)
	}
	if shell.editor != nil {
		t.Fatal("discard 后应当清掉文档")
	}
	if _, err := svc.EditState("doc-token", "open"); err == nil || !strings.Contains(err.Error(), "失效") {
		t.Fatalf("文档已清时应当报失效：%v", err)
	}
}

func TestEditorCloseEndsRoundInsteadOfReturningToSelection(t *testing.T) {
	shell, _ := editorTestShell(t)
	svc := &editorService{shell: shell}
	ok, err := svc.Close(map[string]any{"token": "doc-token"})
	if !ok || err != nil {
		t.Fatalf("关闭编辑窗失败：%v", err)
	}
	if shell.editor != nil || shell.sel != nil {
		t.Fatalf("关闭编辑窗后应结束整轮截图，不再留选区页：editor=%v sel=%v", shell.editor, shell.sel)
	}
}
