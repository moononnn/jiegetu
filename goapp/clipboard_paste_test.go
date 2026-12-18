package main

import (
	"os"
	"path/filepath"
	"testing"

	"goapp/internal/settings"
)

// 没记到前台窗口时，粘贴要老实说没粘上，而不是假装成功。
func TestPasteToTargetWithoutForeground(t *testing.T) {
	shell := &webShell{profile: &previewProfile{state: settings.Defaults()}}
	svc := newClipboardService(shell)
	pasted, message, reason := svc.pasteToTarget()
	if pasted {
		t.Fatal("没有前台窗口时不该报粘贴成功")
	}
	if reason != "no-foreground" {
		t.Fatalf("原因 = %q，想要 no-foreground", reason)
	}
	if message == "" {
		t.Fatal("应该给一句能看懂的提示")
	}
}

// 只收标量字段，字符串截短，多余字段丢掉。
func TestDiagFieldsKeepsScalarsOnly(t *testing.T) {
	got := diagFields(map[string]any{
		"width":  float64(800),
		"ok":     true,
		"name":   "拖动",
		"nested": map[string]any{"a": 1},
		"list":   []any{1, 2},
	})
	if _, ok := got["nested"]; ok {
		t.Error("嵌套对象不该进诊断")
	}
	if _, ok := got["list"]; ok {
		t.Error("数组不该进诊断")
	}
	if got["width"] != float64(800) || got["ok"] != true || got["name"] != "拖动" {
		t.Errorf("标量字段丢了：%+v", got)
	}
	long := diagFields(map[string]any{"message": string(make([]byte, 500))})
	if s, _ := long["message"].(string); len(s) > 200 {
		t.Errorf("长字符串没截短：%d", len(s))
	}
}

// 前台窗口的解析：两段数字才算，否则当作没记到。
func TestQueryForegroundTargetRejectsBadHelper(t *testing.T) {
	if hwnd, pid := queryForegroundTarget(""); hwnd != 0 || pid != 0 {
		t.Fatal("没有组件时应该返回 0")
	}
	if hwnd, pid := queryForegroundTarget(`C:\不存在\gdi-capture.exe`); hwnd != 0 || pid != 0 {
		t.Fatal("组件跑不起来时应该返回 0")
	}
}

// 记前台窗口问的是 gdi-capture.exe 的 --fg；拿 wgc 取帧组件去问永远记不到，
// 粘贴就只剩「请自行粘贴」。
func TestRememberClipboardTargetUsesGdiHelper(t *testing.T) {
	root := t.TempDir()
	native := filepath.Join(root, "native")
	if err := os.MkdirAll(native, 0o755); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(native, "gdi-capture.exe"), data, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOAPP_FAKE_FG", "1")
	shell := &webShell{root: root}
	shell.rememberClipboardTarget()
	target := shell.clipboardPasteTarget()
	if target.hwnd != 1234 || target.pid != 5678 {
		t.Fatalf("前台窗口没记到：%+v", target)
	}
}
