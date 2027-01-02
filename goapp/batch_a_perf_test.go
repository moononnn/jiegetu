package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/transfer"

	"goapp/internal/clipboard"
	"goapp/internal/settings"
	"goapp/internal/store"
)

// perfBatchA4KFrame 造一张 4K 渐变帧（含透明圆角裁切时的常规内容），供本批基准共用。
func perfBatchA4KFrame() *desktopFrame {
	img := image.NewNRGBA(image.Rect(0, 0, 3840, 2160))
	for y := 0; y < 2160; y++ {
		for x := 0; x < 3840; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i+0] = uint8((x * 255) / 3840)
			img.Pix[i+1] = uint8((y * 255) / 2160)
			img.Pix[i+2] = 0x40
			img.Pix[i+3] = 0xFF
		}
	}
	return &desktopFrame{Bounds: image.Rect(0, 0, 3840, 2160), Image: img, Screens: []image.Rectangle{image.Rect(0, 0, 3840, 2160)}}
}

// BenchmarkBatchACommitSaveQuick4K 选区保存并复制（4K 圆角）：校验只编码一次。
func BenchmarkBatchACommitSaveQuick4K(b *testing.B) {
	old := clipboardWrite
	clipboardWrite = func(transfer.Data) error { return nil }
	defer func() { clipboardWrite = old }()
	dir := b.TempDir()
	shell := &webShell{profile: &previewProfile{file: filepath.Join(dir, "settings.json"), state: settings.Defaults()}}
	shell.profile.state.SaveFolder = dir
	frame := perfBatchA4KFrame()
	svc := &selectionService{shell: shell}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		live := &webSelectionSession{frame: frame, rounded: true, done: make(chan struct{})}
		shell.sel = live
		if _, err := svc.Commit(frameRect{X: 0, Y: 0, Width: 1920, Height: 1080}, "save-quick", "", true, 1920, 1080); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkBatchAEditorCommitSaveQuick 编辑器保存并复制（1620×900）。4K 编辑结果 base64
// 太大，这里用同一路径的常规尺寸测单次编码收益。
func BenchmarkBatchAEditorCommitSaveQuick(b *testing.B) {
	dir := b.TempDir()
	shell := &webShell{profile: &previewProfile{file: filepath.Join(dir, "settings.json"), state: settings.Defaults()}}
	shell.profile.state.SaveFolder = dir
	old := clipboardWrite
	clipboardWrite = func(data transfer.Data) error {
		_, err := data.Read(transfer.PNG)
		return err
	}
	defer func() { clipboardWrite = old }()
	img := image.NewNRGBA(image.Rect(0, 0, 1620, 900))
	for y := 0; y < 900; y++ {
		for x := 0; x < 1620; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i+0] = uint8(x % 256)
			img.Pix[i+1] = uint8(y % 256)
			img.Pix[i+2] = 0x40
			img.Pix[i+3] = 0xFF
		}
	}
	var raw bytes.Buffer
	if err := png.Encode(&raw, img); err != nil {
		b.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(raw.Bytes())
	svc := &editorService{shell: shell}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		doc := &editorDoc{token: "doc-token", done: make(chan struct{})}
		shell.editor = doc
		shell.sel = &webSelectionSession{done: make(chan struct{})}
		if _, err := svc.Commit("save-quick", map[string]any{"token": "doc-token", "png": encoded}); err != nil {
			b.Fatal(err)
		}
	}
}

// perfBatchANoisePNG 造一张低复杂度渐変 PNG，体积适中，用于剪贴板事件基准。
func perfBatchANoisePNG(w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i+0] = uint8((x*7 + y*13) % 256)
			img.Pix[i+1] = uint8((x*11 + y*5) % 256)
			img.Pix[i+2] = uint8((x + y*3) % 256)
			img.Pix[i+3] = 0xFF
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// BenchmarkBatchARecordClipEventPNG 剪贴板监听收到一张 PNG（人手复制）：校验键、一摞、落库全路径。
func BenchmarkBatchARecordClipEventPNG(b *testing.B) {
	pngBytes := perfBatchANoisePNG(640, 400)
	dir := b.TempDir()
	shell := &webShell{profile: &previewProfile{file: filepath.Join(dir, "settings.json"), state: settings.Defaults()}}
	shell.profile.state.Clipboard.Enabled = true
	svc := newClipboardService(shell)
	b.Cleanup(func() {
		if svc.store != nil {
			_ = svc.store.Close()
		}
	})
	spool := filepath.Join(dir, "spool")
	if err := os.MkdirAll(spool, 0o755); err != nil {
		b.Fatal(err)
	}
	helper := newClipHelper(spool, svc.recordClipEvent, nil, nil)
	svc.rec = helper
	stashSvc := &stashService{shell: shell}
	stashSvc.registerHotkey = func(func()) error { return nil }
	stashSvc.unregisterHotkey = func() {}
	shell.stash = stashSvc
	b.Cleanup(func() {
		stashSvc.mu.Lock()
		stashSvc.clearLocked()
		stashSvc.mu.Unlock()
	})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		name := fmt.Sprintf("clip-%d.png", i)
		if err := os.WriteFile(filepath.Join(spool, name), pngBytes, 0o644); err != nil {
			b.Fatal(err)
		}
		ev := makeClipEvent("png", name, int64(len(pngBytes)))
		ev.UserCopy = true
		ev.Source.Pid = 999999
		svc.recordClipEvent(ev)
	}
}

// BenchmarkBatchAStashItemFromEntriesPNG 从一次事件负载构造成摞成员（含图片尺寸/缩略图）。
func BenchmarkBatchAStashItemFromEntriesPNG(b *testing.B) {
	entries := []store.RecordEntry{{Format: "png", Bytes: perfBatchANoisePNG(640, 400)}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		item, ok := stashItemFromEntries(entries)
		if !ok || len(item.PNG) == 0 {
			b.Fatal("bad item")
		}
	}
}

// BenchmarkBatchAListStashes 一摞列表：8 摞×10 成员，按组批查历史行。
func BenchmarkBatchAListStashes(b *testing.B) {
	dir := b.TempDir()
	st, err := store.Open(context.Background(), dir)
	if err != nil {
		b.Fatal(err)
	}
	defer st.Close()
	svc := &clipboardService{root: dir, store: st}
	ctx := context.Background()
	for g := 0; g < 8; g++ {
		members := make([]store.StashMember, 0, 10)
		for i := 0; i < 10; i++ {
			text := fmt.Sprintf("group-%d-item-%d", g, i)
			res, err := st.Record(ctx, store.RecordInput{
				Entries: []store.RecordEntry{{Format: "text", Bytes: clipboard.EncodeTextBytes(text)}},
				Source:  "test",
				Now:     func() int64 { return int64(1000 + g*10 + i) },
			})
			if err != nil {
				b.Fatal(err)
			}
			members = append(members, store.StashMember{Key: res.Key, Kind: "text", Preview: text})
		}
		if _, err := st.CreateStashGroup(ctx, members, int64(1000+g)); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := svc.listStashes(ctx, "", 1, 50); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkBatchAWorkspaceState 批注组窗口 state()：版本号一致时复用已解码文档。
func BenchmarkBatchAWorkspaceState(b *testing.B) {
	dir := b.TempDir()
	shell := &webShell{profile: &previewProfile{file: filepath.Join(dir, "settings.json"), state: settings.Defaults()}}
	clip := newClipboardService(shell)
	ctx := context.Background()
	st, err := clip.db()
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		_ = st.Close()
		clip.store = nil
	})
	masks := make([]any, 0, 400)
	for i := 0; i < 400; i++ {
		masks = append(masks, map[string]any{"id": fmt.Sprintf("m%d", i), "x": i, "y": i * 2, "w": 40, "h": 30, "text": strings.Repeat("批注", 6)})
	}
	doc := map[string]any{
		"schemaVersion": 1,
		"id":            "group_probe",
		"title":         "大组",
		"revision":      1,
		"images":        []any{map[string]any{"id": "i1", "name": "图1", "assetHash": "h1", "width": 800, "height": 600}},
		"masks":         masks,
		"notes":         []any{},
		"relations":     []any{},
		"comment":       strings.Repeat("说明", 200),
		"view":          map[string]any{"panX": 0, "panY": 0, "zoom": 1},
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := st.CreateGroup(ctx, "group_probe", "大组", encoded, []string{"h1"}); err != nil {
		b.Fatal(err)
	}
	record := &workspaceRecord{svc: &workspaceService{shell: shell}, groupID: "group_probe", revision: 1, sizes: map[string]store.ImageSize{"h1": {W: 800, H: 600}}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := record.state(); err != nil {
			b.Fatal(err)
		}
	}
}
