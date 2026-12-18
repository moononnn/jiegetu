package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makePNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 1, G: 2, B: 3, A: 255})
		}
	}
	buf := &bytes.Buffer{}
	if err := png.Encode(buf, img); err != nil {
		t.Fatalf("编码失败：%v", err)
	}
	return buf.Bytes()
}

func TestPNGSizeOfValidatesHeader(t *testing.T) {
	data := makePNG(t, 40, 30)
	w, h, err := pngSizeOf(data)
	if err != nil || w != 40 || h != 30 {
		t.Fatalf("尺寸 %dx%d err=%v", w, h, err)
	}
	if _, _, err := pngSizeOf(data[:20]); err == nil {
		t.Fatal("截断的 PNG 应当报错")
	}
	broken := append([]byte{}, data...)
	broken[1] = 'X'
	if _, _, err := pngSizeOf(broken); err == nil {
		t.Fatal("签名不符应当报错")
	}
	if _, _, err := pngSizeOf(makePNG(t, ocrMaxEdge+1, 10)); err == nil {
		t.Fatal("超宽应当报错")
	}
}

func TestParseOCRReplyMapsFailures(t *testing.T) {
	if _, err := parseOCRReply([]byte(`{"ok":false,"reason":"no-language"}`), 10, 10); err == nil ||
		!strings.Contains(err.Error(), "语言包") {
		t.Fatalf("失败码翻译：%v", err)
	}
	if _, err := parseOCRReply([]byte(`{"ok":false,"reason":"unknown-code"}`), 10, 10); err == nil ||
		err.Error() != ocrSafeFailure {
		t.Fatalf("未知失败码应当给安全文案：%v", err)
	}
	if _, err := parseOCRReply([]byte(`not json`), 10, 10); err == nil {
		t.Fatal("坏 JSON 应当报错")
	}
	if _, err := parseOCRReply([]byte(`{"ok":true,"text":"x","width":9,"height":10}`), 10, 10); err == nil {
		t.Fatal("尺寸不符应当报错")
	}
	long := strings.Repeat("字", ocrMaxTextRunes+1)
	if _, err := parseOCRReply([]byte(`{"ok":true,"text":"`+long+`","width":10,"height":10}`), 10, 10); err == nil {
		t.Fatal("超长文字应当报错")
	}
	result, err := parseOCRReply([]byte(`{"ok":true,"text":"你好","width":10,"height":10,"language":"zh-Hans"}`), 10, 10)
	if err != nil || result.Text != "你好" || result.Language != "zh-Hans" {
		t.Fatalf("正常结果 %+v err=%v", result, err)
	}
}

func TestRecognizeRejectsBeforeRunningHelper(t *testing.T) {
	called := 0
	original := runOCRHelper
	runOCRHelper = func(string, []byte) ([]byte, error) {
		called++
		return []byte(`{"ok":true,"text":"x","width":10,"height":10}`), nil
	}
	t.Cleanup(func() { runOCRHelper = original })
	shell := &webShell{root: t.TempDir()}
	if _, err := shell.recognize(nil, 10, 10); err == nil {
		t.Fatal("空图应当报错")
	}
	data := makePNG(t, 10, 10)
	if _, err := shell.recognize(data, 20, 10); err == nil {
		t.Fatal("声明尺寸不符应当报错")
	}
	if called != 0 {
		t.Fatalf("校验失败时不该调用 helper，实际 %d 次", called)
	}
}

func TestRecognizeParsesHelperOutput(t *testing.T) {
	original := runOCRHelper
	runOCRHelper = func(executable string, payload []byte) ([]byte, error) {
		if executable == "" {
			t.Fatal("helper 路径为空")
		}
		if len(payload) == 0 {
			t.Fatal("没有把 PNG 交给 helper")
		}
		return []byte(`{"ok":true,"text":"识别到的字","width":12,"height":8}`), nil
	}
	t.Cleanup(func() { runOCRHelper = original })
	shell := &webShell{root: t.TempDir()}
	if _, err := shell.recognize(makePNG(t, 12, 8), 12, 8); err == nil {
		t.Fatal("找不到 helper 时应当报缺失")
	}
	// 放一个假的 helper 文件，让路径解析通过（真正执行被替成了桩）。
	helperDir := filepath.Join(shell.root, "native")
	if err := os.MkdirAll(helperDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(helperDir, "ocr-helper.exe"), []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := shell.recognize(makePNG(t, 12, 8), 12, 8)
	if err != nil {
		t.Fatalf("识别失败：%v", err)
	}
	if result.Text != "识别到的字" {
		t.Fatalf("文本 %q", result.Text)
	}
}

func TestCopyTextRejectsEmptyAndLong(t *testing.T) {
	if err := copyTextToClipboard("  "); err == nil {
		t.Fatal("空文字应当报错")
	}
	if err := copyTextToClipboard(strings.Repeat("字", ocrMaxTextRunes+1)); err == nil {
		t.Fatal("超长文字应当报错")
	}
}
