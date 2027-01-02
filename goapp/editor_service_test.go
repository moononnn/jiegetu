package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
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

// TestEditorCommitSaveQuickEncodesOnceAndKeepsOutput 验证编辑器保存并复制只做一次规范编码，
// 仍完整解码校验输入 PNG，透明像素与原输出语义不变。
func TestEditorCommitSaveQuickEncodesOnceAndKeepsOutput(t *testing.T) {
	shell, _ := editorTestShell(t)
	// 带透明像素的编辑结果：角落 alpha=0，其余不透明。
	img := image.NewNRGBA(image.Rect(0, 0, 64, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 64; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i+0], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = uint8(x*4), uint8(y*4), 0x50, 0xFF
		}
	}
	img.SetNRGBA(0, 0, color.NRGBA{R: 200, G: 100, B: 50, A: 0})
	var raw bytes.Buffer
	if err := png.Encode(&raw, img); err != nil {
		t.Fatal(err)
	}
	encodes := countPNGEncodes(t)
	svc := &editorService{shell: shell}
	result, err := svc.Commit("save-quick", map[string]any{
		"token": "doc-token",
		"png":   base64.StdEncoding.EncodeToString(raw.Bytes()),
	})
	if err != nil || !result.OK || !result.Saved || !result.Copied {
		t.Fatalf("编辑保存失败：%+v %v", result, err)
	}
	if *encodes != 1 {
		t.Fatalf("编辑保存并复制应只编码一次，实际 %d 次", *encodes)
	}
	saved, err := os.ReadFile(result.File)
	if err != nil {
		t.Fatal(err)
	}
	// 规范输出：与对完整解码后的图直接 png.Encode 的字节完全一致。
	var canonical bytes.Buffer
	if err := png.Encode(&canonical, img); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, canonical.Bytes()) {
		t.Fatal("编辑输出应保持原规范 PNG 编码语义")
	}
	dec, err := png.Decode(bytes.NewReader(saved))
	if err != nil {
		t.Fatal(err)
	}
	if c := nrgbaAt(t, dec, 0, 0); c.A != 0 || c.R != 200 || c.G != 100 || c.B != 50 {
		t.Fatalf("透明像素应原样保留：%+v", c)
	}
	if c := nrgbaAt(t, dec, 10, 5); c.A != 255 {
		t.Fatalf("不透明像素被改了：%+v", c)
	}
}

// TestEditorCommitCopyAndRejectCorrupt 验证编辑复制同样只编码一次，
// 损坏的 PNG 仍然整体拒绝（不拿只读头当校验）。
func TestEditorCommitCopyEncodesOnceAndRejectsCorrupt(t *testing.T) {
	shell, _ := editorTestShell(t)
	svc := &editorService{shell: shell}
	encodes := countPNGEncodes(t)
	raw := encodeTestPNG(t, 40, 30)
	result, err := svc.Commit("copy", map[string]any{"token": "doc-token", "png": raw})
	if err != nil || !result.OK || !result.Copied {
		t.Fatalf("编辑复制失败：%+v %v", result, err)
	}
	if *encodes != 1 {
		t.Fatalf("编辑复制应只编码一次，实际 %d 次", *encodes)
	}

	// 头看起来像 PNG（签名 + IHDR），但数据块损坏：必须完整解码失败而拒绝。
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		t.Fatal(err)
	}
	broken := append([]byte(nil), decoded...)
	for i := len(broken) / 2; i < len(broken)/2+16 && i < len(broken); i++ {
		broken[i] ^= 0xFF
	}
	shell2, _ := editorTestShell(t)
	svc2 := &editorService{shell: shell2}
	if _, err := svc2.Commit("copy", map[string]any{"token": "doc-token", "png": base64.StdEncoding.EncodeToString(broken)}); err == nil {
		t.Fatal("损坏的 PNG 必须被拒绝")
	}
}
