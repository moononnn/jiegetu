package main

import (
	"context"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	"goapp/internal/clipboard"
	"goapp/internal/settings"
	"goapp/internal/store"
)

// recTestService 造一个挂在临时目录上的剪贴板服务，监听用一个只带 spool 的壳。
func recTestService(t *testing.T) (*clipboardService, *clipHelper) {
	t.Helper()
	dir := t.TempDir()
	shell := &webShell{profile: &previewProfile{file: filepath.Join(dir, "settings.json"), state: settings.Defaults()}}
	shell.profile.state.Clipboard.Enabled = true
	svc := newClipboardService(shell)
	t.Cleanup(func() {
		if svc.store != nil {
			_ = svc.store.Close()
			svc.store = nil
		}
	})
	spool := filepath.Join(dir, "spool")
	if err := os.MkdirAll(spool, 0o755); err != nil {
		t.Fatalf("建 spool 失败：%v", err)
	}
	helper := newClipHelper(spool, svc.recordClipEvent, nil, nil)
	return svc, helper
}

// writeSpool 在 spool 目录里放一份格式字节，返回事件里那一项。
func writeSpool(t *testing.T, helper *clipHelper, name string, data []byte) (string, int64) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(helper.spool, name), data, 0o644); err != nil {
		t.Fatalf("写 spool 失败：%v", err)
	}
	return name, int64(len(data))
}

func makeClipEvent(name, file string, size int64) clipEvent {
	ev := clipEvent{Seq: 1, Event: "clip"}
	ev.Source.Name = "explorer"
	ev.Formats = append(ev.Formats, struct {
		Format string `json:"format"`
		File   string `json:"file"`
		Size   int64  `json:"size"`
	}{Format: name, File: file, Size: size})
	return ev
}

// countRows 读库里的总条数。
func countRows(t *testing.T, svc *clipboardService) (int64, []store.HistoryRow) {
	t.Helper()
	st, err := svc.db()
	if err != nil {
		t.Fatalf("打开库失败：%v", err)
	}
	result, err := st.ListTextHistory(context.Background(), store.ListFilter{PageSize: 10})
	if err != nil {
		t.Fatalf("列表失败：%v", err)
	}
	return result.Total, result.Rows
}

func TestRecordClipEventWritesTextRow(t *testing.T) {
	svc, helper := recTestService(t)
	svc.rec = helper
	text := []byte{0xe4, 0xbd, 0xa0, 0xe5, 0xa5, 0xbd, 0x00, 0x00} // "你好" 的 UTF-16LE
	file, size := writeSpool(t, helper, "clip-1.txt", text)
	svc.recordClipEvent(makeClipEvent("text", file, size))

	total, rows := countRows(t, svc)
	if total != 1 || len(rows) != 1 {
		t.Fatalf("应当记下一条，实际 %d 条", total)
	}
	if rows[0].Source != "explorer" || rows[0].Kind != "text" {
		t.Fatalf("行内容 %+v", rows[0])
	}
	// spool 用过就该清掉，不堆临时文件。
	if _, err := os.Stat(filepath.Join(helper.spool, file)); !os.IsNotExist(err) {
		t.Fatalf("spool 文件应当被删除：%v", err)
	}
}

func TestRecordClipEventSkipsExcludedPausedAndUnknown(t *testing.T) {
	svc, helper := recTestService(t)
	svc.rec = helper
	file, size := writeSpool(t, helper, "clip-2.txt", []byte("x\x00"))
	excluded := makeClipEvent("text", file, size)
	excluded.Excluded = true
	svc.recordClipEvent(excluded)

	unknownFile, unknownSize := writeSpool(t, helper, "clip-3.bin", []byte("abc"))
	svc.recordClipEvent(makeClipEvent("weird-format", unknownFile, unknownSize))

	// 暂停时不记。
	svc.shell.profile.state.Clipboard.Paused = true
	pausedFile, pausedSize := writeSpool(t, helper, "clip-4.txt", []byte("y\x00"))
	svc.recordClipEvent(makeClipEvent("text", pausedFile, pausedSize))

	if total, _ := countRows(t, svc); total != 0 {
		t.Fatalf("不该记任何一条，实际 %d 条", total)
	}
}

func TestRecordClipEventRejectsTraversal(t *testing.T) {
	svc, helper := recTestService(t)
	svc.rec = helper
	svc.recordClipEvent(makeClipEvent("text", "../evil.txt", 3))
	if total, _ := countRows(t, svc); total != 0 {
		t.Fatalf("路径穿越的 spool 不该被读，实际 %d 条", total)
	}
}

func TestRecordClipEventDedupesSameContent(t *testing.T) {
	svc, helper := recTestService(t)
	svc.rec = helper
	payload := []byte("同样\x00")
	first, firstSize := writeSpool(t, helper, "clip-5.txt", payload)
	svc.recordClipEvent(makeClipEvent("text", first, firstSize))
	second, secondSize := writeSpool(t, helper, "clip-6.txt", payload)
	svc.recordClipEvent(makeClipEvent("text", second, secondSize))
	if total, _ := countRows(t, svc); total != 1 {
		t.Fatalf("同样内容应当只占一条，实际 %d 条", total)
	}
}

func TestOwnCopyEventDoesNotBumpHistory(t *testing.T) {
	svc, helper := recTestService(t)
	svc.rec = helper
	captureClipboardWrite(t)

	payload := clipboard.EncodeTextBytes("复制的字")
	first, firstSize := writeSpool(t, helper, "clip-own-0.txt", payload)
	svc.recordClipEvent(makeClipEvent("text", first, firstSize))
	total, rows := countRows(t, svc)
	if total != 1 || len(rows) != 1 {
		t.Fatalf("准备一条历史失败：total=%d", total)
	}
	before := rows[0]

	// 从历史里点复制：写进剪贴板；监听进程会把这次写入回传成剪贴板事件。
	if _, err := svc.Copy(map[string]any{"id": float64(rows[0].ID)}); err != nil {
		t.Fatalf("复制失败：%v", err)
	}
	own, ownSize := writeSpool(t, helper, "clip-own-1.txt", payload)
	svc.recordClipEvent(makeClipEvent("text", own, ownSize))

	total, after := countRows(t, svc)
	if total != 1 || len(after) != 1 || after[0].ID != before.ID || after[0].LastUsedAt != before.LastUsedAt {
		t.Fatalf("自己写入回传的事件不该刷新这条：前 %+v 后 %+v", before, after)
	}

	// 过了这个窗口真的再来一次同一内容（不是自己写入）：照旧刷新 last_used_at。
	for time.Now().UnixMilli() <= before.LastUsedAt {
		time.Sleep(time.Millisecond)
	}
	again, againSize := writeSpool(t, helper, "clip-own-2.txt", payload)
	svc.recordClipEvent(makeClipEvent("text", again, againSize))
	_, bumped := countRows(t, svc)
	if len(bumped) != 1 || bumped[0].LastUsedAt <= before.LastUsedAt {
		t.Fatalf("普通重复事件应该刷新 last_used_at：前 %d 后 %d", before.LastUsedAt, bumped[0].LastUsedAt)
	}
}

func TestRecordClipEventFilesAndUserCopyOnly(t *testing.T) {
	svc, helper := recTestService(t)
	svc.rec = helper
	stashSvc := &stashService{shell: svc.shell}
	svc.shell.stash = stashSvc
	t.Cleanup(func() {
		stashSvc.mu.Lock()
		stashSvc.clearLocked()
		stashSvc.mu.Unlock()
	})

	filesFile, filesSize := writeSpool(t, helper, "clip-files.files", []byte("C:\\截图\\a.png\r\nC:\\截图\\b.txt\r\n"))
	ev := makeClipEvent("files", filesFile, filesSize)
	ev.UserCopy = true
	ev.Source.Pid = 999999
	svc.recordClipEvent(ev)

	total, rows := countRows(t, svc)
	if total != 1 || len(rows) != 1 || rows[0].Kind != "files" {
		t.Fatalf("文件列表应记下并归为 files：total=%d rows=%+v", total, rows)
	}
	if stashSvc.count() != 1 {
		t.Fatalf("人手复制的文件应进摞，实际 %d", stashSvc.count())
	}
	state := stashSvc.state()
	if state.Items[0].Kind != stashKindFiles || state.Items[0].Preview != "a.png、b.txt" {
		t.Fatalf("文件卡预览不对：%+v", state.Items[0])
	}

	// 后台程序写剪贴板：userCopy=false，不进摞。
	backgroundFile, backgroundSize := writeSpool(t, helper, "clip-bg.txt", []byte("后台\u0000"))
	bg := makeClipEvent("text", backgroundFile, backgroundSize)
	bg.UserCopy = false
	svc.recordClipEvent(bg)
	if stashSvc.count() != 1 {
		t.Fatalf("后台写入不该进摞，实际 %d", stashSvc.count())
	}
}

func TestNormalizeSpoolFormat(t *testing.T) {
	cases := map[string]string{
		"text": "text", "HTML": "html", "rtf": "rtf", "png": "png", "dib": "dib", "files": "files",
		"unknown": "", "": "",
	}
	for input, want := range cases {
		if got := normalizeSpoolFormat(input); got != want {
			t.Fatalf("%q → %q，想要 %q", input, got, want)
		}
	}
}

func TestSanitizeSourceTrimsAndBounds(t *testing.T) {
	if got := sanitizeSource("  explorer  "); got != "explorer" {
		t.Fatalf("trim：%q", got)
	}
	long := make([]byte, 300)
	for i := range long {
		long[i] = 'a'
	}
	if got := sanitizeSource(string(long)); len(got) != 120 {
		t.Fatalf("长度 %d", len(got))
	}
}

// TestRecordClipEventSharesValidatedKeyWithStash 验证同一次剪贴板事件的图片：
// 历史行与一摞成员用同一个校验过的内容键，且相邻重复事件仍不新增摞成员、历史仍去重。
func TestRecordClipEventSharesValidatedKeyWithStash(t *testing.T) {
	svc, helper := recTestService(t)
	svc.rec = helper
	stashSvc := &stashService{shell: svc.shell}
	svc.shell.stash = stashSvc
	stashSvc.registerHotkey = func(func()) error { return nil }
	stashSvc.unregisterHotkey = func() {}
	t.Cleanup(func() {
		stashSvc.mu.Lock()
		stashSvc.clearLocked()
		stashSvc.mu.Unlock()
	})
	pngBytes := stashTestPNG(t, 32, 24, color.NRGBA{10, 20, 30, 255})
	file, size := writeSpool(t, helper, "clip-key.png", pngBytes)
	ev := makeClipEvent("png", file, size)
	ev.UserCopy = true
	ev.Source.Pid = 999999
	svc.recordClipEvent(ev)
	total, rows := countRows(t, svc)
	if total != 1 || len(rows) != 1 {
		t.Fatalf("应记下一条图片历史，实际 %d", total)
	}
	stashSvc.mu.Lock()
	if len(stashSvc.items) != 1 {
		stashSvc.mu.Unlock()
		t.Fatalf("人手复制的图片应进摞，实际 %d", len(stashSvc.items))
	}
	item := stashSvc.items[0]
	stashSvc.mu.Unlock()
	if item.Key == "" || item.Key != rows[0].ContentKey {
		t.Fatalf("一摞成员应复用同一事件验证过的内容键：item=%q row=%q", item.Key, rows[0].ContentKey)
	}
	if item.Asset == "" || rows[0].AssetHash == nil || item.Asset != *rows[0].AssetHash {
		t.Fatalf("图片原件指纹应一致：item=%q row=%v", item.Asset, rows[0].AssetHash)
	}
	// 相邻重复同内容：历史不进新行、一摞不新增格子（原有去重不被绕过）。
	again, againSize := writeSpool(t, helper, "clip-key-2.png", pngBytes)
	ev2 := makeClipEvent("png", again, againSize)
	ev2.UserCopy = true
	ev2.Source.Pid = 999999
	svc.recordClipEvent(ev2)
	if total, _ := countRows(t, svc); total != 1 {
		t.Fatalf("重复事件不应新增历史，实际 %d 条", total)
	}
	if stashSvc.count() != 1 {
		t.Fatalf("相邻重复不应新增摞成员，实际 %d", stashSvc.count())
	}
}
