package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"

	"goapp/internal/clipboard"
	"goapp/internal/settings"
	"goapp/internal/store"
)

// 本文件只用临时目录建库，不读不写真实剪贴板数据。

func newTestClipboardService(t *testing.T) (*clipboardService, *store.Store, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(context.Background(), dir)
	if err != nil {
		t.Fatalf("打开临时库失败：%v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	svc := &clipboardService{root: dir, store: st}
	return svc, st, dir
}

func recordText(t *testing.T, st *store.Store, text, source string) int64 {
	t.Helper()
	return recordAt(t, st, text, source, time.Now().UnixMilli())
}

func recordAt(t *testing.T, st *store.Store, text, source string, now int64) int64 {
	t.Helper()
	result, err := st.Record(context.Background(), store.RecordInput{
		Entries: []store.RecordEntry{{Format: "text", Bytes: clipboard.EncodeTextBytes(text)}},
		Source:  source,
		Now:     func() int64 { return now },
	})
	if err != nil {
		t.Fatalf("写入临时记录失败：%v", err)
	}
	return result.ID
}

func recordPNG(t *testing.T, st *store.Store, source string, width, height int) int64 {
	t.Helper()
	result, err := st.Record(context.Background(), store.RecordInput{
		Entries: []store.RecordEntry{{Format: "png", Bytes: testPNGBytes(t, width, height)}},
		Source:  source,
	})
	if err != nil {
		t.Fatalf("写入临时图片失败：%v", err)
	}
	return result.ID
}

func recordFiles(t *testing.T, st *store.Store, source string, paths ...string) int64 {
	t.Helper()
	result, err := st.Record(context.Background(), store.RecordInput{
		Entries: []store.RecordEntry{{Format: "files", Paths: paths}},
		Source:  source,
	})
	if err != nil {
		t.Fatalf("写入临时文件条目失败：%v", err)
	}
	return result.ID
}

func testPNGBytes(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	var buf bytes.Buffer
	if err := encodePNG(&buf, img); err != nil {
		t.Fatalf("合成临时 PNG 失败：%v", err)
	}
	return buf.Bytes()
}

func captureClipboardWrite(t *testing.T) *transfer.Data {
	t.Helper()
	var captured transfer.Data
	previous := clipboardWrite
	clipboardWrite = func(data transfer.Data) error {
		captured = data
		return nil
	}
	t.Cleanup(func() { clipboardWrite = previous })
	return &captured
}

func TestClipboardListPaginationAndFilters(t *testing.T) {
	svc, st, _ := newTestClipboardService(t)
	first := recordText(t, st, "第一条普通文字", "QQ")
	second := recordText(t, st, "https://example.com/a", "微信")
	third := recordText(t, st, "第三条带备注", "QQ")
	imageID := recordPNG(t, st, "截图", 8, 8)
	_ = imageID

	result, err := svc.List(map[string]any{"page": float64(1)})
	if err != nil {
		t.Fatalf("List 失败：%v", err)
	}
	if result.Total != 4 || result.Page != 1 || result.PageSize != 50 || len(result.Rows) != 4 {
		t.Fatalf("列表字段不对：%+v", result)
	}
	if result.Rows[0].ID != imageID {
		t.Fatalf("最近一条应是刚写的图，得到 %d", result.Rows[0].ID)
	}

	kindRows, err := svc.List(map[string]any{"kind": "link"})
	if err != nil || len(kindRows.Rows) != 1 || kindRows.Rows[0].ID != second {
		t.Fatalf("按网址筛选不对：%+v err=%v", kindRows, err)
	}

	queryRows, err := svc.List(map[string]any{"query": "备注"})
	if err != nil || len(queryRows.Rows) != 1 || queryRows.Rows[0].ID != third {
		t.Fatalf("按查询筛选不对：%+v err=%v", queryRows, err)
	}

	sourceRows, err := svc.List(map[string]any{"source": "QQ"})
	if err != nil || len(sourceRows.Rows) != 2 {
		t.Fatalf("按来源筛选不对：%+v err=%v", sourceRows, err)
	}

	favorite, err := svc.Favorite(map[string]any{"id": float64(first), "value": true})
	if err != nil || favorite == nil || !favorite.Favorite {
		t.Fatalf("收藏没落库：%+v err=%v", favorite, err)
	}
	favRows, err := svc.List(map[string]any{"favorite": true})
	if err != nil || len(favRows.Rows) != 1 || favRows.Rows[0].ID != first {
		t.Fatalf("按收藏筛选不对：%+v err=%v", favRows, err)
	}

	if err := st.SetTags(context.Background(), first, []string{"工作", "模板"}); err != nil {
		t.Fatalf("设置标签失败：%v", err)
	}
	tagRows, err := svc.List(map[string]any{"tag": "工作"})
	if err != nil || len(tagRows.Rows) != 1 || tagRows.Rows[0].ID != first {
		t.Fatalf("按标签筛选不对：%+v err=%v", tagRows, err)
	}
	if got := tagRows.Rows[0].Tags; len(got) != 2 || got[0] != "工作" {
		t.Fatalf("行内标签不对：%v", got)
	}
}

func TestClipboardListDefaultPagination(t *testing.T) {
	svc, st, _ := newTestClipboardService(t)
	for i := 0; i < 60; i++ {
		recordText(t, st, fmt.Sprintf("分页第%02d条", i), "QQ")
	}
	first, err := svc.List(map[string]any{"page": float64(1)})
	if err != nil {
		t.Fatalf("第一页失败：%v", err)
	}
	if first.Total != 60 || first.PageSize != 50 || first.Pages != 2 || len(first.Rows) != 50 {
		t.Fatalf("第一页字段不对：%+v", first)
	}
	second, err := svc.List(map[string]any{"page": float64(2)})
	if err != nil {
		t.Fatalf("第二页失败：%v", err)
	}
	if second.Page != 2 || second.Offset != 50 || len(second.Rows) != 10 {
		t.Fatalf("第二页字段不对：%+v", second)
	}
	clamped, err := svc.List(map[string]any{"page": float64(99)})
	if err != nil || clamped.Page != 2 {
		t.Fatalf("越界页应夹回最后一页：%+v err=%v", clamped, err)
	}
}

func TestClipboardMetadataPersists(t *testing.T) {
	svc, st, _ := newTestClipboardService(t)
	id := recordText(t, st, "要改要删的一条", "QQ")

	note, err := svc.Note(map[string]any{"id": float64(id), "text": "给自己留一句"})
	if err != nil || note == nil || note.Note != "给自己留一句" {
		t.Fatalf("备注没落库：%+v err=%v", note, err)
	}
	tags, err := svc.Tags(map[string]any{"id": float64(id), "tags": []any{"甲", "乙"}})
	if err != nil || len(tags.Tags) != 2 {
		t.Fatalf("标签没落库：%+v err=%v", tags, err)
	}
	pinned, err := svc.Pinned(map[string]any{"id": float64(id), "value": true})
	if err != nil || !pinned.Pinned {
		t.Fatalf("置顶没落库：%+v err=%v", pinned, err)
	}
	edited, err := svc.SetText(map[string]any{"id": float64(id), "value": "改过的新内容"})
	if err != nil || edited.Text != "改过的新内容" || edited.Kind != "text" {
		t.Fatalf("改字没落库：%+v err=%v", edited, err)
	}

	stored, err := svc.Get(map[string]any{"id": float64(id)})
	if err != nil || stored == nil {
		t.Fatalf("Get 失败：%v", err)
	}
	if stored.Note != "给自己留一句" || !stored.Pinned || stored.Text != "改过的新内容" || len(stored.Tags) != 2 {
		t.Fatalf("Get 回来的字段不对：%+v", stored)
	}

	if _, err := svc.Remove(map[string]any{"id": float64(id)}); err != nil {
		t.Fatalf("删除失败：%v", err)
	}
	gone, err := svc.Get(map[string]any{"id": float64(id)})
	if err != nil || gone != nil {
		t.Fatalf("删除后还能读到：%+v err=%v", gone, err)
	}
	list, err := svc.List(map[string]any{})
	if err != nil || list.Total != 0 {
		t.Fatalf("删除后列表不对：%+v err=%v", list, err)
	}
}

func TestClipboardLockedPersists(t *testing.T) {
	svc, st, _ := newTestClipboardService(t)
	id := recordText(t, st, "锁起来的一条", "notepad")

	locked, err := svc.Locked(map[string]any{"id": float64(id), "value": true})
	if err != nil || locked == nil || !locked.Locked {
		t.Fatalf("加锁没落库：%+v err=%v", locked, err)
	}
	got, err := svc.Get(map[string]any{"id": float64(id)})
	if err != nil || got == nil || !got.Locked {
		t.Fatalf("Get 未带 locked：%+v err=%v", got, err)
	}
	list, err := svc.List(map[string]any{})
	if err != nil || len(list.Rows) != 1 || !list.Rows[0].Locked {
		t.Fatalf("列表未带 locked：%+v err=%v", list, err)
	}
	if _, err := svc.Locked(map[string]any{"id": float64(id), "value": "yes"}); err == nil {
		t.Fatal("非布尔 value 应拒绝")
	}
	if _, err := svc.Locked(map[string]any{"id": float64(99999), "value": true}); err == nil {
		t.Fatal("不存在的 ID 应拒绝")
	}
	unlocked, err := svc.Locked(map[string]any{"id": float64(id), "value": false})
	if err != nil || unlocked == nil || unlocked.Locked {
		t.Fatalf("取消锁没落库：%+v err=%v", unlocked, err)
	}
}

func TestClipboardStatsAndSources(t *testing.T) {
	svc, st, _ := newTestClipboardService(t)
	recordText(t, st, "来源甲一", "QQ")
	recordText(t, st, "来源甲二", "QQ")
	recordText(t, st, "来源乙一", "微信")

	stats, err := svc.Stats(map[string]any{})
	if err != nil {
		t.Fatalf("Stats 失败：%v", err)
	}
	if stats.History != 3 || stats.Blobs != 0 || stats.DBBytes <= 0 {
		t.Fatalf("Stats 字段不对：%+v", stats)
	}

	sources, err := svc.Sources(map[string]any{})
	if err != nil || len(sources) != 2 {
		t.Fatalf("Sources 失败：%+v err=%v", sources, err)
	}
	if sources[0].Source != "QQ" || sources[0].Count != 2 {
		t.Fatalf("来源排序不对：%+v", sources)
	}
}

func TestClipboardPanelNineSlots(t *testing.T) {
	svc, st, _ := newTestClipboardService(t)
	texts := make([]int64, 0, 12)
	for i := 0; i < 12; i++ {
		texts = append(texts, recordText(t, st, "便签文字"+string(rune('A'+i)), "QQ"))
	}
	imageID := recordPNG(t, st, "截图", 8, 8)

	if _, err := svc.PanelSet(map[string]any{"id": float64(texts[0]), "value": true}); err != nil {
		t.Fatalf("贴第一张失败：%v", err)
	}
	again, err := svc.PanelSet(map[string]any{"id": float64(texts[0]), "value": true})
	if err != nil || again.Changed {
		t.Fatalf("重复贴应无变化：%+v err=%v", again, err)
	}
	if _, err := svc.PanelSet(map[string]any{"id": float64(texts[1]), "value": true}); err != nil {
		t.Fatalf("贴第二张失败：%v", err)
	}
	off, err := svc.PanelSet(map[string]any{"id": float64(texts[1]), "value": false})
	if err != nil || !off.Changed || off.Row.PanelOrder != 0 {
		t.Fatalf("拿下来没落库：%+v err=%v", off, err)
	}
	offAgain, err := svc.PanelSet(map[string]any{"id": float64(texts[1]), "value": false})
	if err != nil || offAgain.Changed {
		t.Fatalf("重复拿下来应无变化：%+v err=%v", offAgain, err)
	}

	// 目标格被占：PanelImage 要明说，不悄悄覆盖。
	created, err := svc.PanelImage(map[string]any{
		"order": float64(2),
		"bytes": base64.StdEncoding.EncodeToString(testPNGBytes(t, 12, 10)),
	})
	if err != nil || created.Row == nil || created.Row.PanelOrder != 2 {
		t.Fatalf("贴图片失败：%+v err=%v", created, err)
	}
	if _, err := svc.PanelImage(map[string]any{
		"order": float64(2),
		"bytes": base64.StdEncoding.EncodeToString(testPNGBytes(t, 4, 4)),
	}); err == nil || !strings.Contains(err.Error(), "已被占用") {
		t.Fatalf("占用格应报错，得到 %v", err)
	}

	// 现写一句：入库并贴上去，来源记便签墙。
	createdText, err := svc.PanelCreate(map[string]any{"text": "写一句贴上去"})
	if err != nil || createdText.Row == nil || createdText.Row.Source != clipPanelSource {
		t.Fatalf("写一句失败：%+v err=%v", createdText, err)
	}

	// 填满九格：已占 1、2、3，再贴 6 条。
	for i := 2; i < 8; i++ {
		if _, err := svc.PanelSet(map[string]any{"id": float64(texts[i]), "value": true}); err != nil {
			t.Fatalf("贴第 %d 格失败：%v", i+1, err)
		}
	}
	if _, err := svc.PanelSet(map[string]any{"id": float64(imageID), "value": true}); err == nil || !strings.Contains(err.Error(), "便签墙只有") {
		t.Fatalf("满格应拒绝，得到 %v", err)
	}
	if _, err := svc.PanelCreate(map[string]any{"text": "满格后再写"}); err == nil || !strings.Contains(err.Error(), "便签墙只有") {
		t.Fatalf("满格写一句应拒绝，得到 %v", err)
	}
}

func TestClipboardPanelLayoutValidatesBeforeApply(t *testing.T) {
	svc, st, _ := newTestClipboardService(t)
	a := recordText(t, st, "布局甲", "QQ")
	b := recordText(t, st, "布局乙", "QQ")
	filesID := recordFiles(t, st, "资源管理器", `C:\tmp\a.txt`)

	if _, err := svc.PanelSet(map[string]any{"id": float64(a), "value": true}); err != nil {
		t.Fatalf("贴甲失败：%v", err)
	}
	if _, err := svc.PanelSet(map[string]any{"id": float64(b), "value": true}); err != nil {
		t.Fatalf("贴乙失败：%v", err)
	}

	layout, err := svc.PanelLayout(map[string]any{"items": []any{
		map[string]any{"id": float64(b), "order": float64(1)},
		map[string]any{"id": float64(a), "order": float64(2)},
	}})
	if err != nil {
		t.Fatalf("整墙重排失败：%v", err)
	}
	if len(layout.Rows) != 2 || layout.Rows[0].ID != b || layout.Rows[1].ID != a {
		t.Fatalf("重排结果不对：%+v", layout.Rows)
	}

	// 重复格位：先报错，且原布局不动。
	if _, err := svc.PanelLayout(map[string]any{"items": []any{
		map[string]any{"id": float64(a), "order": float64(1)},
		map[string]any{"id": float64(b), "order": float64(1)},
	}}); err == nil {
		t.Fatal("重复格位应报错")
	}
	after, err := svc.PanelList(map[string]any{})
	if err != nil || len(after.Rows) != 2 || after.Rows[0].ID != b {
		t.Fatalf("校验失败后布局被改了：%+v err=%v", after.Rows, err)
	}

	// 贴不上墙的条目：整份拒绝，不动原布局。
	if _, err := svc.PanelLayout(map[string]any{"items": []any{
		map[string]any{"id": float64(filesID), "order": float64(1)},
	}}); err == nil || !strings.Contains(err.Error(), "贴不上") {
		t.Fatalf("文件条目应报贴不上，得到 %v", err)
	}
	if _, err := svc.PanelSet(map[string]any{"id": float64(filesID), "value": true}); err == nil || !strings.Contains(err.Error(), "贴不上") {
		t.Fatalf("文件条目贴墙应报错，得到 %v", err)
	}
	after2, err := svc.PanelList(map[string]any{})
	if err != nil || len(after2.Rows) != 2 || after2.Rows[0].ID != b {
		t.Fatalf("失败布局后原布局被改了：%+v err=%v", after2.Rows, err)
	}
}

func TestClipboardBadPayloads(t *testing.T) {
	svc, st, _ := newTestClipboardService(t)
	id := recordText(t, st, "坏负载对照", "QQ")

	if _, err := svc.Get(map[string]any{"id": "x"}); err == nil {
		t.Fatal("坏 id 应报错")
	}
	if _, err := svc.Get(map[string]any{}); err == nil {
		t.Fatal("缺 id 应报错")
	}
	if _, err := svc.List(map[string]any{"kind": "bogus"}); err == nil {
		t.Fatal("坏筛选类型应报错")
	}
	if _, err := svc.Copy(map[string]any{"id": float64(999999)}); err == nil {
		t.Fatal("不存在的记录应报错")
	}
	if _, err := svc.Favorite(map[string]any{"id": float64(id), "value": "yes"}); err == nil {
		t.Fatal("坏收藏值应报错")
	}
	if _, err := svc.Note(map[string]any{"id": float64(id), "text": strings.Repeat("字", 5000)}); err == nil {
		t.Fatal("超长备注应报错")
	}
	if _, err := svc.Tags(map[string]any{"id": float64(id), "tags": make([]any, 21)}); err == nil {
		t.Fatal("超过 20 个标签应报错")
	}
	if _, err := svc.PanelImage(map[string]any{"order": float64(0), "bytes": base64.StdEncoding.EncodeToString([]byte("x"))}); err == nil {
		t.Fatal("坏格位应报错")
	}
	if _, err := svc.PanelImage(map[string]any{"order": float64(1), "bytes": base64.StdEncoding.EncodeToString([]byte("not png"))}); err == nil {
		t.Fatal("坏图片应报错")
	}
	if _, err := svc.PanelLayout(map[string]any{"items": "x"}); err == nil {
		t.Fatal("坏布局应报错")
	}
}

func TestClipboardCopyWritesTransferData(t *testing.T) {
	svc, st, _ := newTestClipboardService(t)
	captured := captureClipboardWrite(t)

	textID := recordText(t, st, "复制这段话", "QQ")
	result, err := svc.Copy(map[string]any{"id": float64(textID)})
	if err != nil || !result.Copied {
		t.Fatalf("复制失败：%+v err=%v", result, err)
	}
	payload, err := captured.Read(transfer.Text)
	if err != nil || string(payload) != "复制这段话" {
		t.Fatalf("剪贴板文本不对：%q err=%v", payload, err)
	}

	imageID := recordPNG(t, st, "截图", 8, 8)
	if _, err := svc.Copy(map[string]any{"id": float64(imageID)}); err != nil {
		t.Fatalf("复制图片失败：%v", err)
	}
	if _, err := captured.Read(transfer.PNG); err != nil {
		t.Fatalf("剪贴板图片不对：%v", err)
	}

	many, err := svc.CopyMany(map[string]any{"ids": []any{float64(textID), float64(imageID)}})
	if err != nil || !many.Copied {
		t.Fatalf("合并复制失败：%+v err=%v", many, err)
	}
	if many.Texts != 1 || many.Images != 1 || !many.ImagesAsFiles || many.Folder == "" {
		t.Fatalf("合并复制计数不对：%+v", many)
	}
}

func TestClipboardCopyAndPasteKeepPosition(t *testing.T) {
	svc, st, _ := newTestClipboardService(t)
	captureClipboardWrite(t)
	older := recordAt(t, st, "先复制的", "notepad", 1000)
	newer := recordAt(t, st, "后复制的", "notepad", 2000)
	before, err := svc.Get(map[string]any{"id": float64(older)})
	if err != nil || before == nil {
		t.Fatalf("读旧条失败：%v", err)
	}

	if _, err := svc.Copy(map[string]any{"id": float64(older)}); err != nil {
		t.Fatalf("复制失败：%v", err)
	}
	if _, err := svc.CopyMany(map[string]any{"ids": []any{float64(older), float64(newer)}}); err != nil {
		t.Fatalf("合并复制失败：%v", err)
	}
	if _, err := svc.Paste(map[string]any{"id": float64(older)}); err != nil {
		t.Fatalf("发送失败：%v", err)
	}

	list, err := svc.List(map[string]any{})
	if err != nil || len(list.Rows) != 2 {
		t.Fatalf("列表不对：%+v err=%v", list, err)
	}
	if list.Rows[0].ID != newer || list.Rows[1].ID != older {
		t.Fatalf("用过的旧条不该顶到最上：%+v", list.Rows)
	}
	after, err := svc.Get(map[string]any{"id": float64(older)})
	if err != nil || after == nil {
		t.Fatalf("读旧条失败：%v", err)
	}
	if after.LastUsedAt != before.LastUsedAt {
		t.Fatalf("复制/发送不该推进 last_used_at：前 %d 后 %d", before.LastUsedAt, after.LastUsedAt)
	}
}

func TestClipboardHistoryCopyRestsStashHotkey(t *testing.T) {
	svc, st, _ := newTestClipboardService(t)
	captureClipboardWrite(t)
	stash, regs, unregs := newStashTestService(t)
	stash.observeUserCopy(stashTextItem("第一段"))
	stash.observeUserCopy(stashTextItem("第二段"))
	if len(*regs) != 1 {
		t.Fatalf("准备失败：regs=%v", *regs)
	}
	svc.shell = &webShell{stash: stash}
	id := recordText(t, st, "复制这段", "QQ")
	result, err := svc.Copy(map[string]any{"id": float64(id)})
	if err != nil || !result.Copied {
		t.Fatalf("复制失败：%+v err=%v", result, err)
	}
	if len(*unregs) != 1 || stash.count() != 2 {
		t.Fatalf("历史复制后应让 Ctrl+V 还给系统但保留摞：unregs=%v count=%d", *unregs, stash.count())
	}
}

func TestClipboardSettingsPersist(t *testing.T) {
	spy := stubClipboardHotkeys(t)
	svc, st, _ := newTestClipboardService(t)
	_ = st
	dir := t.TempDir()
	file := filepath.Join(dir, "settings.json")
	shell := &webShell{profile: &previewProfile{file: file, state: settings.Defaults()}}
	svc.shell = shell

	updated, err := svc.UpdateClipboard(map[string]any{"patch": map[string]any{
		"retentionDays":   float64(7),
		"maxHistoryItems": float64(200),
		"hotkey":          "Ctrl+Alt+B",
	}})
	if err != nil {
		t.Fatalf("更新设置失败：%v", err)
	}
	if updated.RetentionDays != 7 || updated.MaxHistoryItems != 200 || updated.Hotkey != "Ctrl+Alt+B" {
		t.Fatalf("返回设置不对：%+v", updated)
	}
	onDisk, err := settings.Load(file)
	if err != nil || onDisk.Clipboard.RetentionDays != 7 {
		t.Fatalf("设置没落盘：%+v err=%v", onDisk.Clipboard, err)
	}
	if spy.joined() != "reg:Ctrl+Alt+B" {
		t.Fatalf("剪贴板面板改键应当真的注册：%s", spy.joined())
	}
	spy.regErrs["Ctrl+Alt+K"] = errors.New("occupied")
	if _, err := svc.UpdateClipboard(map[string]any{"patch": map[string]any{"hotkey": "Ctrl+Alt+K", "retentionDays": float64(30)}}); err == nil {
		t.Fatal("冲突时不能报保存成功")
	}
	if current := shell.profile.state.Clipboard; current.RetentionDays != 7 || current.Hotkey != "Ctrl+Alt+B" {
		t.Fatalf("冲突不应部分写入设置：%+v", current)
	}

	if _, err := svc.UpdateClipboard(map[string]any{"patch": map[string]any{"bogus": true}}); err == nil {
		t.Fatal("未知设置项应报错")
	}
	if _, err := svc.UpdateClipboard(map[string]any{"patch": map[string]any{"retentionDays": float64(8)}}); err == nil {
		t.Fatal("不在可选范围的值应报错")
	}

	enabled, err := svc.SetEnabled(map[string]any{"enabled": true})
	if err != nil || !enabled.Enabled || enabled.Paused {
		t.Fatalf("开启记录不对：%+v err=%v", enabled, err)
	}
	paused, err := svc.SetPaused(map[string]any{"paused": true})
	if err != nil || !paused.Paused {
		t.Fatalf("暂停不对：%+v err=%v", paused, err)
	}
}

func TestClipboardCleanupRetention(t *testing.T) {
	svc, st, _ := newTestClipboardService(t)
	oldTime := time.Now().Add(-40 * 24 * time.Hour).UnixMilli()
	oldID := recordAt(t, st, "四十天前的旧记录", "QQ", oldTime)
	recentID := recordText(t, st, "刚写的记录", "微信")

	preview, err := svc.CleanupPreview(map[string]any{})
	if err != nil {
		t.Fatalf("清理预检失败：%v", err)
	}
	if preview.Count != 1 || len(preview.IDs) != 1 || preview.IDs[0] != oldID {
		t.Fatalf("预检结果不对：%+v", preview)
	}

	removed, err := svc.Cleanup(map[string]any{})
	if err != nil || removed.Removed != 1 {
		t.Fatalf("清理结果不对：%+v err=%v", removed, err)
	}
	list, err := svc.List(map[string]any{})
	if err != nil || list.Total != 1 || list.Rows[0].ID != recentID {
		t.Fatalf("清理后列表不对：%+v err=%v", list, err)
	}
}

func TestClipboardStateShape(t *testing.T) {
	svc, _, _ := newTestClipboardService(t)
	state, err := svc.State(map[string]any{})
	if err != nil {
		t.Fatalf("State 失败：%v", err)
	}
	if state.Phase != "stopped" || state.Listening {
		t.Fatalf("采集相位不对：%+v", state)
	}
	if !state.Clipboard.PauseFullscreen || state.Clipboard.Hotkey != "Ctrl+Alt+V" {
		t.Fatalf("默认设置不对：%+v", state.Clipboard)
	}
}

func TestClipboardWindowFakeAndToken(t *testing.T) {
	svc, _, _ := newTestClipboardService(t)
	fake := &fakeClipWindow{}
	token := svc.resetToken()
	if token == "" {
		t.Fatal("token 为空")
	}
	cw := &clipboardWindow{svc: svc, api: fake, token: token}
	svc.setWindow(cw)

	if err := svc.authorize(map[string]any{"token": token}, true); err != nil {
		t.Fatalf("正确 token 被拒：%v", err)
	}
	if err := svc.authorize(map[string]any{"token": "wrong"}, true); err == nil {
		t.Fatal("错误 token 应被拒")
	}
	if err := svc.authorize(map[string]any{}, true); err == nil {
		t.Fatal("缺 token 的严格调用应被拒")
	}
	if err := svc.authorize(map[string]any{}, false); err != nil {
		t.Fatalf("非严格调用缺 token 应放过：%v", err)
	}

	if err := svc.Hide(map[string]any{"token": token}); err != nil {
		t.Fatalf("Hide 失败：%v", err)
	}
	if !fake.hidden {
		t.Fatal("fake 窗口没被收起")
	}
	if err := cw.show(); err != nil {
		t.Fatalf("show 失败：%v", err)
	}
	if fake.hidden || !fake.shown {
		t.Fatalf("show 状态不对：%+v", fake)
	}

	// 页面不可达时，关窗回执超时回退为收起。
	cw.onClose(&mygo.CloseEvent{})
	if !fake.hidden {
		t.Fatal("页面不可达时应回退收起")
	}

	cw.mu.Lock()
	cw.pendingClose = &clipPendingClose{id: 42}
	cw.mu.Unlock()
	acked, err := svc.AckCloseRequest(map[string]any{"id": float64(42), "action": "stay", "token": token})
	if err != nil || !acked.Applied {
		t.Fatalf("回执没被接受：%+v err=%v", acked, err)
	}
	cw.mu.Lock()
	cw.pendingClose = &clipPendingClose{id: 43}
	cw.mu.Unlock()
	acked, err = svc.AckCloseRequest(map[string]any{"id": float64(43), "action": "hide", "token": token})
	if err != nil || !acked.Applied || !fake.hidden {
		t.Fatalf("hide 回执不对：%+v fake=%+v err=%v", acked, fake, err)
	}
	miss, err := svc.AckCloseRequest(map[string]any{"id": float64(99), "action": "stay", "token": token})
	if err != nil || miss.Applied {
		t.Fatalf("旧回执不应生效：%+v err=%v", miss, err)
	}
}

type fakeClipWindow struct {
	shown     bool
	hidden    bool
	focused   bool
	destroyed bool
}

func (f *fakeClipWindow) Show()             { f.shown = true; f.hidden = false }
func (f *fakeClipWindow) Hide()             { f.hidden = true }
func (f *fakeClipWindow) Focus()            { f.focused = true }
func (f *fakeClipWindow) IsMinimized() bool { return false }
func (f *fakeClipWindow) Restore()          {}
func (f *fakeClipWindow) IsVisible() bool   { return f.shown && !f.hidden }
func (f *fakeClipWindow) IsDestroyed() bool { return f.destroyed }
func (f *fakeClipWindow) Destroy()          { f.destroyed = true }
func (f *fakeClipWindow) Update(func())     {}
func (f *fakeClipWindow) Page() *mygo.Page  { return nil }

// —— 剪贴板窗口回收（假窗口 + 可注入定时器，不真等 12 秒） ——

type fakeClipboardTimer struct {
	stopped bool
}

func (t *fakeClipboardTimer) Stop() bool {
	was := !t.stopped
	t.stopped = true
	return was
}

type clipReleaseTimerStub struct {
	durations []time.Duration
	callbacks []func()
	timers    []*fakeClipboardTimer
}

func stubClipReleaseTimers(t *testing.T) *clipReleaseTimerStub {
	t.Helper()
	previous := clipReleaseAfterFunc
	stub := &clipReleaseTimerStub{}
	clipReleaseAfterFunc = func(d time.Duration, fn func()) clipboardTimer {
		timer := &fakeClipboardTimer{}
		stub.durations = append(stub.durations, d)
		stub.callbacks = append(stub.callbacks, fn)
		stub.timers = append(stub.timers, timer)
		return timer
	}
	t.Cleanup(func() { clipReleaseAfterFunc = previous })
	return stub
}

func (s *clipReleaseTimerStub) fire(t *testing.T, index int) {
	t.Helper()
	if index < 0 || index >= len(s.callbacks) {
		t.Fatalf("没有第 %d 个回收定时器：%d", index, len(s.callbacks))
	}
	s.callbacks[index]()
}

// fakeClipLifecycleWindow 模拟原生窗口；Update 把回调排队，测试显式执行来
// 模拟主线程。每个入口都用 TryLock 反查调用方有没有在锁内碰 api。
type fakeClipLifecycleWindow struct {
	shown        bool
	hidden       bool
	destroyed    bool
	destroyCalls int
	updates      []func()
	underLock    bool
	cw           *clipboardWindow
	onDestroy    func()
}

func (f *fakeClipLifecycleWindow) checkUnlocked() {
	if f.cw == nil {
		return
	}
	if !f.cw.mu.TryLock() {
		f.underLock = true
		return
	}
	f.cw.mu.Unlock()
}

func (f *fakeClipLifecycleWindow) Show() {
	f.checkUnlocked()
	f.shown = true
	f.hidden = false
}
func (f *fakeClipLifecycleWindow) Hide()             { f.checkUnlocked(); f.hidden = true }
func (f *fakeClipLifecycleWindow) Focus()            { f.checkUnlocked() }
func (f *fakeClipLifecycleWindow) IsMinimized() bool { f.checkUnlocked(); return false }
func (f *fakeClipLifecycleWindow) Restore()          { f.checkUnlocked() }
func (f *fakeClipLifecycleWindow) IsVisible() bool {
	f.checkUnlocked()
	return f.shown && !f.hidden
}
func (f *fakeClipLifecycleWindow) IsDestroyed() bool {
	f.checkUnlocked()
	return f.destroyed
}
func (f *fakeClipLifecycleWindow) Destroy() {
	f.checkUnlocked()
	f.destroyCalls++
	f.destroyed = true
	if f.onDestroy != nil {
		f.onDestroy()
	}
}
func (f *fakeClipLifecycleWindow) Update(fn func()) {
	f.checkUnlocked()
	f.updates = append(f.updates, fn)
}
func (f *fakeClipLifecycleWindow) Page() *mygo.Page { return nil }

func (f *fakeClipLifecycleWindow) runUpdates() {
	for len(f.updates) > 0 {
		fn := f.updates[0]
		f.updates = f.updates[1:]
		fn()
	}
}

func newClipboardWindowHarness(t *testing.T) (*clipboardService, *clipboardWindow, *fakeClipLifecycleWindow, *clipReleaseTimerStub, string) {
	t.Helper()
	svc, _, _ := newTestClipboardService(t)
	timers := stubClipReleaseTimers(t)
	fake := &fakeClipLifecycleWindow{shown: true}
	token := svc.resetToken()
	cw := &clipboardWindow{svc: svc, api: fake, token: token}
	fake.cw = cw
	svc.setWindow(cw)
	return svc, cw, fake, timers, token
}

func clipVisibilityOf(cw *clipboardWindow) int64 {
	cw.mu.Lock()
	defer cw.mu.Unlock()
	return cw.visibility
}

func clipReleasePayload(token string, visibility int64) map[string]any {
	return map[string]any{"token": token, "visibility": float64(visibility)}
}

func TestClipboardReleaseHiddenDelayedDestroyOnMain(t *testing.T) {
	svc, cw, fake, timers, token := newClipboardWindowHarness(t)
	fake.onDestroy = cw.onClosed

	if err := cw.hide(); err != nil {
		t.Fatalf("hide 失败：%v", err)
	}
	if !fake.hidden {
		t.Fatal("假窗口没被收起")
	}
	visibility := clipVisibilityOf(cw)
	if visibility <= 0 {
		t.Fatalf("隐藏代次应为正数，得到 %d", visibility)
	}
	if cw.statePushAllowed() {
		t.Fatal("隐藏后不应再推状态")
	}

	if err := svc.ReleaseHidden(clipReleasePayload(token, visibility)); err != nil {
		t.Fatalf("ReleaseHidden 失败：%v", err)
	}
	if len(timers.callbacks) != 1 || timers.durations[0] != 12*time.Second {
		t.Fatalf("应安排一次 12 秒延时：durations=%v", timers.durations)
	}
	if fake.destroyed || len(fake.updates) != 0 {
		t.Fatalf("还没到点就销毁了：destroyed=%v updates=%d", fake.destroyed, len(fake.updates))
	}

	timers.fire(t, 0)
	if fake.destroyed {
		t.Fatal("回收必须经 api.Update 切回主线程")
	}
	if len(fake.updates) != 1 {
		t.Fatalf("应排队一个主线程回调：%d", len(fake.updates))
	}
	fake.runUpdates()
	if !fake.destroyed {
		t.Fatal("主线程核对后应销毁窗口")
	}
	if svc.window() != nil {
		t.Fatal("销毁后应清掉当前窗口")
	}
	if fake.underLock {
		t.Fatal("锁内调用了外部窗口 API")
	}
}

func TestClipboardReleaseHiddenAuthorizationAndValidation(t *testing.T) {
	svc, cw, _, timers, token := newClipboardWindowHarness(t)
	if err := cw.hide(); err != nil {
		t.Fatalf("hide 失败：%v", err)
	}
	visibility := clipVisibilityOf(cw)

	if err := svc.ReleaseHidden(map[string]any{"token": "wrong", "visibility": float64(visibility)}); err == nil {
		t.Fatal("错误 token 应被拒")
	}
	if err := svc.ReleaseHidden(map[string]any{"visibility": float64(visibility)}); err == nil {
		t.Fatal("缺 token 应被拒")
	}
	badValues := []any{nil, float64(0), float64(-1), float64(1.5), "1", true, []any{float64(1)}}
	for _, value := range badValues {
		if err := svc.ReleaseHidden(map[string]any{"token": token, "visibility": value}); err == nil {
			t.Fatalf("非正整数代次 %#v 应被拒", value)
		}
	}
	if len(timers.callbacks) != 0 {
		t.Fatalf("无效参数不该安排回收：%d", len(timers.callbacks))
	}

	// 过期代次静默忽略，不安排回收。
	if err := svc.ReleaseHidden(clipReleasePayload(token, visibility+1)); err != nil {
		t.Fatalf("过期代次应静默忽略：%v", err)
	}
	if len(timers.callbacks) != 0 {
		t.Fatal("代次不匹配不该安排回收")
	}

	if err := svc.ReleaseHidden(clipReleasePayload(token, visibility)); err != nil {
		t.Fatalf("正确回执应被接受：%v", err)
	}
	if len(timers.callbacks) != 1 {
		t.Fatalf("应安排一次回收：%d", len(timers.callbacks))
	}
	// 同一代次重复回执不叠第二个定时器。
	if err := svc.ReleaseHidden(clipReleasePayload(token, visibility)); err != nil {
		t.Fatalf("重复回执不应报错：%v", err)
	}
	if len(timers.callbacks) != 1 {
		t.Fatalf("重复回执不该叠定时器：%d", len(timers.callbacks))
	}
}

func TestClipboardReleaseHiddenCancelsOnShowHideAndClose(t *testing.T) {
	t.Run("重开取消", func(t *testing.T) {
		svc, cw, fake, timers, token := newClipboardWindowHarness(t)
		if err := cw.hide(); err != nil {
			t.Fatal(err)
		}
		visibility := clipVisibilityOf(cw)
		if err := svc.ReleaseHidden(clipReleasePayload(token, visibility)); err != nil {
			t.Fatal(err)
		}
		timer := timers.timers[0]
		if err := cw.show(); err != nil {
			t.Fatalf("show 失败：%v", err)
		}
		if !timer.stopped {
			t.Fatal("show 应取消回收定时器")
		}
		if fake.hidden || !fake.shown {
			t.Fatalf("show 后窗口状态不对：%+v", fake)
		}
		timers.fire(t, 0)
		if len(fake.updates) != 0 || fake.destroyed {
			t.Fatal("旧定时器回调不该再生效")
		}
		if !cw.statePushAllowed() {
			t.Fatal("show 后应恢复状态推送")
		}
	})

	t.Run("重复隐藏取消并换新代次", func(t *testing.T) {
		svc, cw, fake, timers, token := newClipboardWindowHarness(t)
		if err := cw.hide(); err != nil {
			t.Fatal(err)
		}
		first := clipVisibilityOf(cw)
		if err := svc.ReleaseHidden(clipReleasePayload(token, first)); err != nil {
			t.Fatal(err)
		}
		firstTimer := timers.timers[0]
		if err := cw.hide(); err != nil {
			t.Fatal(err)
		}
		second := clipVisibilityOf(cw)
		if second == first {
			t.Fatalf("重复隐藏应换新代次：%d → %d", first, second)
		}
		if !firstTimer.stopped {
			t.Fatal("重复隐藏应取消旧定时器")
		}
		timers.fire(t, 0)
		if len(fake.updates) != 0 || fake.destroyed {
			t.Fatal("旧代次回调不该再生效")
		}
		if err := svc.ReleaseHidden(clipReleasePayload(token, first)); err != nil {
			t.Fatal(err)
		}
		if len(timers.callbacks) != 1 {
			t.Fatal("旧代次回执不该安排回收")
		}
		if err := svc.ReleaseHidden(clipReleasePayload(token, second)); err != nil {
			t.Fatal(err)
		}
		if len(timers.callbacks) != 2 {
			t.Fatalf("新代次回执应安排回收：%d", len(timers.callbacks))
		}
		timers.fire(t, 1)
		fake.runUpdates()
		if !fake.destroyed {
			t.Fatal("新代次到点应销毁")
		}
	})

	t.Run("待关闭时不安排", func(t *testing.T) {
		svc, cw, _, timers, token := newClipboardWindowHarness(t)
		if err := cw.hide(); err != nil {
			t.Fatal(err)
		}
		visibility := clipVisibilityOf(cw)
		cw.mu.Lock()
		cw.pendingClose = &clipPendingClose{id: 7}
		cw.mu.Unlock()
		if err := svc.ReleaseHidden(clipReleasePayload(token, visibility)); err != nil {
			t.Fatal(err)
		}
		if len(timers.callbacks) != 0 {
			t.Fatal("有待关闭请求时不该安排回收")
		}
		cw.mu.Lock()
		cw.clearPendingClose()
		cw.mu.Unlock()
		if err := svc.ReleaseHidden(clipReleasePayload(token, visibility)); err != nil {
			t.Fatal(err)
		}
		if len(timers.callbacks) != 1 {
			t.Fatal("清掉待关闭后应能安排回收")
		}
	})

	t.Run("关闭取消", func(t *testing.T) {
		svc, cw, fake, timers, token := newClipboardWindowHarness(t)
		if err := cw.hide(); err != nil {
			t.Fatal(err)
		}
		visibility := clipVisibilityOf(cw)
		if err := svc.ReleaseHidden(clipReleasePayload(token, visibility)); err != nil {
			t.Fatal(err)
		}
		timer := timers.timers[0]
		cw.onClosed()
		if !timer.stopped {
			t.Fatal("关闭应取消回收定时器")
		}
		timers.fire(t, 0)
		if len(fake.updates) != 0 || fake.destroyed {
			t.Fatal("关闭后的旧回调不该再生效")
		}
		if svc.window() != nil {
			t.Fatal("关闭后应清掉当前窗口")
		}
	})

	t.Run("关窗前取消回收", func(t *testing.T) {
		svc, cw, fake, timers, token := newClipboardWindowHarness(t)
		if err := cw.hide(); err != nil {
			t.Fatal(err)
		}
		visibility := clipVisibilityOf(cw)
		if err := svc.ReleaseHidden(clipReleasePayload(token, visibility)); err != nil {
			t.Fatal(err)
		}
		timer := timers.timers[0]
		cw.onClose(&mygo.CloseEvent{})
		if !timer.stopped {
			t.Fatal("onClose 应取消回收定时器")
		}
		timers.fire(t, 0)
		if len(fake.updates) != 0 || fake.destroyed {
			t.Fatal("onClose 后的旧回调不该再生效")
		}
	})
}

func TestClipboardReleaseHiddenMainThreadRecheck(t *testing.T) {
	t.Run("主线程回调前重开", func(t *testing.T) {
		svc, cw, fake, timers, token := newClipboardWindowHarness(t)
		if err := cw.hide(); err != nil {
			t.Fatal(err)
		}
		visibility := clipVisibilityOf(cw)
		if err := svc.ReleaseHidden(clipReleasePayload(token, visibility)); err != nil {
			t.Fatal(err)
		}
		timers.fire(t, 0)
		if len(fake.updates) != 1 {
			t.Fatal("应排队主线程回调")
		}
		if err := cw.show(); err != nil {
			t.Fatalf("show 失败：%v", err)
		}
		fake.runUpdates()
		if fake.destroyed || svc.window() != cw {
			t.Fatal("重开后的窗口被旧回调误毁")
		}
	})

	t.Run("主线程回调前窗口又可见", func(t *testing.T) {
		svc, cw, fake, timers, token := newClipboardWindowHarness(t)
		if err := cw.hide(); err != nil {
			t.Fatal(err)
		}
		visibility := clipVisibilityOf(cw)
		if err := svc.ReleaseHidden(clipReleasePayload(token, visibility)); err != nil {
			t.Fatal(err)
		}
		timers.fire(t, 0)
		fake.hidden = false
		fake.shown = true
		fake.runUpdates()
		if fake.destroyed {
			t.Fatal("可见窗口不该被销毁")
		}
	})

	t.Run("已销毁窗口不重复销毁", func(t *testing.T) {
		svc, cw, fake, timers, token := newClipboardWindowHarness(t)
		if err := cw.hide(); err != nil {
			t.Fatal(err)
		}
		visibility := clipVisibilityOf(cw)
		if err := svc.ReleaseHidden(clipReleasePayload(token, visibility)); err != nil {
			t.Fatal(err)
		}
		timers.fire(t, 0)
		fake.destroyed = true
		fake.runUpdates()
		if fake.destroyCalls != 0 {
			t.Fatalf("已销毁窗口不该再调 Destroy：%d", fake.destroyCalls)
		}
	})
}

func TestClipboardReleaseHiddenStaleCallbackCannotTouchReopenedWindow(t *testing.T) {
	svc, cwA, fakeA, timers, tokenA := newClipboardWindowHarness(t)
	if err := cwA.hide(); err != nil {
		t.Fatal(err)
	}
	visibilityA := clipVisibilityOf(cwA)
	if err := svc.ReleaseHidden(clipReleasePayload(tokenA, visibilityA)); err != nil {
		t.Fatal(err)
	}
	timers.fire(t, 0)
	if len(fakeA.updates) != 1 {
		t.Fatal("应排队 A 的主线程回调")
	}

	tokenB := svc.resetToken()
	fakeB := &fakeClipLifecycleWindow{shown: true}
	cwB := &clipboardWindow{svc: svc, api: fakeB, token: tokenB}
	fakeB.cw = cwB
	svc.setWindow(cwB)

	fakeA.runUpdates()
	if fakeA.destroyed || fakeB.destroyed {
		t.Fatalf("旧回调误毁了窗口：A=%v B=%v", fakeA.destroyed, fakeB.destroyed)
	}
	if svc.window() != cwB {
		t.Fatal("旧回调不该清掉新窗")
	}

	cwA.onClosed()
	if svc.window() != cwB {
		t.Fatal("旧 onClosed 清掉了新窗")
	}
	if fakeB.destroyed {
		t.Fatal("旧 onClosed 不应销毁新窗")
	}
	if err := svc.authorize(map[string]any{"token": tokenA}, true); err == nil {
		t.Fatal("旧 token 不该还能用")
	}
	if err := svc.authorize(map[string]any{"token": tokenB}, true); err != nil {
		t.Fatalf("新 token 应有效：%v", err)
	}
	if err := svc.ReleaseHidden(clipReleasePayload(tokenA, visibilityA)); err == nil {
		t.Fatal("旧 token 的回收回执应被拒")
	}

	if err := cwB.hide(); err != nil {
		t.Fatal(err)
	}
	if err := svc.ReleaseHidden(clipReleasePayload(tokenB, clipVisibilityOf(cwB))); err != nil {
		t.Fatal(err)
	}
	if len(timers.callbacks) != 2 {
		t.Fatalf("新窗应能正常安排回收：%d", len(timers.callbacks))
	}
	timers.fire(t, 1)
	fakeB.runUpdates()
	if !fakeB.destroyed {
		t.Fatal("新窗到点应正常销毁")
	}
}

func TestClipboardReleaseHiddenKeepsRecorderRunning(t *testing.T) {
	svc, helper := recTestService(t)
	svc.rec = helper
	svc.setPhase("ready", true, nil)
	timers := stubClipReleaseTimers(t)
	fake := &fakeClipLifecycleWindow{shown: true}
	token := svc.resetToken()
	cw := &clipboardWindow{svc: svc, api: fake, token: token}
	fake.cw = cw
	fake.onDestroy = cw.onClosed
	svc.setWindow(cw)

	if err := cw.hide(); err != nil {
		t.Fatal(err)
	}
	if err := svc.ReleaseHidden(clipReleasePayload(token, clipVisibilityOf(cw))); err != nil {
		t.Fatal(err)
	}
	timers.fire(t, 0)
	fake.runUpdates()
	if !fake.destroyed {
		t.Fatal("窗口应已回收")
	}

	if err := svc.authorize(map[string]any{"token": token}, true); err == nil {
		t.Fatal("回收后重开前旧窗口凭证仍然有效")
	}
	if svc.currentRecorder() != helper {
		t.Fatal("回收窗口动到了监听器")
	}
	helper.mu.Lock()
	stopped := helper.stopped
	helper.mu.Unlock()
	if stopped {
		t.Fatal("监听器不该被停掉")
	}
	state := svc.state()
	if state.Phase != "ready" || !state.Listening {
		t.Fatalf("监听相位不该变：%+v", state)
	}
	file, size := writeSpool(t, helper, "clip-release.txt", []byte("still\x00"))
	svc.recordClipEvent(makeClipEvent("text", file, size))
	if total, _ := countRows(t, svc); total != 1 {
		t.Fatalf("回收窗口后监听不该受影响，写入 %d 条", total)
	}
	if fake.underLock {
		t.Fatal("回收过程在锁内调用了外部窗口 API")
	}
}

func clipReleaseWithKeep(token string, visibility int64, keep any) map[string]any {
	payload := clipReleasePayload(token, visibility)
	payload["keep"] = keep
	return payload
}

func clipReleaseWithResume(token string, visibility int64, resume any) map[string]any {
	payload := clipReleasePayload(token, visibility)
	payload["resume"] = resume
	return payload
}

func checkResume(t *testing.T, got *clipResume, tab string, page int64, scroll float64, selected *int64) {
	t.Helper()
	if got == nil {
		t.Fatal("应带回恢复位置")
	}
	if got.Tab != tab || got.Page != page || got.ScrollTop != scroll {
		t.Fatalf("恢复字段不对：%+v", got)
	}
	if selected == nil {
		if got.SelectedID != nil {
			t.Fatalf("selectedId 应为 null，得到 %d", *got.SelectedID)
		}
		return
	}
	if got.SelectedID == nil || *got.SelectedID != *selected {
		t.Fatalf("selectedId 不对：%+v", got.SelectedID)
	}
}

// 只有定时回收成功销毁同一窗口后才把恢复位置交给下一扇；下一扇严格匹配 token 才能拿到。
func TestClipboardReleaseHiddenResumeHandoffToNextWindow(t *testing.T) {
	svc, cwA, fakeA, timers, tokenA := newClipboardWindowHarness(t)
	fakeA.onDestroy = cwA.onClosed
	if err := cwA.hide(); err != nil {
		t.Fatal(err)
	}
	visibilityA := clipVisibilityOf(cwA)
	maxSelected := int64(1<<53 - 1)
	resume := map[string]any{
		"tab": "favorite", "page": float64(3), "scrollTop": float64(120.5), "selectedId": float64(maxSelected),
	}
	if err := svc.ReleaseHidden(clipReleaseWithResume(tokenA, visibilityA, resume)); err != nil {
		t.Fatalf("带恢复位置的回执失败：%v", err)
	}
	if len(timers.callbacks) != 1 {
		t.Fatalf("应安排一次回收：%d", len(timers.callbacks))
	}
	if svc.state().Resume != nil {
		t.Fatal("广播状态不该带恢复位置")
	}
	timers.fire(t, 0)
	fakeA.runUpdates()
	if !fakeA.destroyed || svc.window() != nil {
		t.Fatal("窗口应被定时回收")
	}

	tokenB := svc.resetToken()
	fakeB := &fakeClipLifecycleWindow{shown: true}
	cwB := &clipboardWindow{svc: svc, api: fakeB, token: tokenB}
	fakeB.cw = cwB
	svc.setWindow(cwB)

	// 缺 token 的基础 state 仍可用，但不能拿到恢复位置。
	state, err := svc.State(map[string]any{})
	if err != nil {
		t.Fatalf("无 token state 失败：%v", err)
	}
	if state.Resume != nil {
		t.Fatal("缺 token 不该返回恢复位置")
	}
	if _, err := svc.State(map[string]any{"token": "wrong"}); err == nil {
		t.Fatal("错误 token 应被拒")
	}
	if _, err := svc.State(map[string]any{"token": tokenA}); err == nil {
		t.Fatal("旧 token 应被拒")
	}
	if _, err := svc.State(map[string]any{"token": tokenB, "visibility": float64(visibilityA)}); err != nil {
		t.Fatalf("正确 token state 失败：%v", err)
	}

	state, err = svc.State(map[string]any{"token": tokenB})
	if err != nil {
		t.Fatalf("State 失败：%v", err)
	}
	checkResume(t, state.Resume, "favorite", 3, 120.5, &maxSelected)

	// 重复获取不清，返回的是副本。
	state.Resume.SelectedID = nil
	stateAgain, err := svc.State(map[string]any{"token": tokenB})
	if err != nil {
		t.Fatalf("重复 State 失败：%v", err)
	}
	checkResume(t, stateAgain.Resume, "favorite", 3, 120.5, &maxSelected)
	if svc.state().Resume != nil {
		t.Fatal("广播状态不该带恢复位置")
	}

	raw, err := json.Marshal(stateAgain)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	resumeJSON, ok := decoded["resume"].(map[string]any)
	if !ok || len(resumeJSON) != 4 {
		t.Fatalf("resume 应只含 4 个字段：%s", raw)
	}
	if resumeJSON["selectedId"] != float64(maxSelected) {
		t.Fatalf("selectedId 序列化不对：%s", raw)
	}
}

func TestClipboardReleaseHiddenResumeNullAndDefaults(t *testing.T) {
	subtests := []struct {
		name   string
		resume any
		tab    string
		page   int64
		scroll float64
	}{
		{name: "无 resume 默认回收", resume: nil, tab: "history", page: 1, scroll: 0},
		{name: "selectedId null 与面板", resume: map[string]any{"tab": "panel", "page": float64(1), "scrollTop": float64(0), "selectedId": nil}, tab: "panel", page: 1, scroll: 0},
		{name: "边界值", resume: map[string]any{"tab": "groups", "page": float64(clipResumeMaxPage), "scrollTop": float64(clipResumeMaxScrollTop), "selectedId": float64(1)}, tab: "groups", page: clipResumeMaxPage, scroll: clipResumeMaxScrollTop},
		{name: "一摞页签", resume: map[string]any{"tab": "stash", "page": float64(2), "scrollTop": float64(0), "selectedId": nil}, tab: "stash", page: 2, scroll: 0},
	}
	for _, tc := range subtests {
		t.Run(tc.name, func(t *testing.T) {
			svc, cwA, fakeA, timers, tokenA := newClipboardWindowHarness(t)
			fakeA.onDestroy = cwA.onClosed
			if err := cwA.hide(); err != nil {
				t.Fatal(err)
			}
			payload := clipReleasePayload(tokenA, clipVisibilityOf(cwA))
			if tc.resume != nil {
				payload["resume"] = tc.resume
			}
			if err := svc.ReleaseHidden(payload); err != nil {
				t.Fatalf("合法回执失败：%v", err)
			}
			timers.fire(t, 0)
			fakeA.runUpdates()
			if !fakeA.destroyed {
				t.Fatal("窗口应被回收")
			}
			tokenB := svc.resetToken()
			fakeB := &fakeClipLifecycleWindow{shown: true}
			cwB := &clipboardWindow{svc: svc, api: fakeB, token: tokenB}
			fakeB.cw = cwB
			svc.setWindow(cwB)
			state, err := svc.State(map[string]any{"token": tokenB})
			if err != nil {
				t.Fatal(err)
			}
			if tc.resume == nil {
				if state.Resume != nil {
					t.Fatalf("缺省不应带恢复位置：%+v", state.Resume)
				}
				return
			}
			var selected *int64
			if tc.name == "边界值" {
				one := int64(1)
				selected = &one
			}
			checkResume(t, state.Resume, tc.tab, tc.page, tc.scroll, selected)
			if tc.tab == "panel" {
				raw, _ := json.Marshal(state)
				if !strings.Contains(string(raw), `"selectedId":null`) {
					t.Fatalf("null selectedId 应保留字段：%s", raw)
				}
			}
		})
	}
}

func TestClipboardReleaseHiddenResumeValidation(t *testing.T) {
	svc, cw, fake, timers, token := newClipboardWindowHarness(t)
	if err := cw.hide(); err != nil {
		t.Fatal(err)
	}
	visibility := clipVisibilityOf(cw)
	base := func() map[string]any {
		return map[string]any{"tab": "history", "page": float64(1), "scrollTop": float64(0), "selectedId": nil}
	}
	with := func(key string, value any) map[string]any {
		item := base()
		item[key] = value
		return item
	}
	missingSelected := base()
	delete(missingSelected, "selectedId")
	extra := base()
	extra["content"] = "secret"
	bad := []any{
		nil, "history", []any{}, true,
		missingSelected,
		with("tab", "settings"), with("tab", float64(1)), with("tab", nil),
		with("page", float64(0)), with("page", float64(-1)), with("page", float64(1.5)),
		with("page", "1"), with("page", true), with("page", float64(clipResumeMaxPage+1)),
		with("scrollTop", float64(-1)), with("scrollTop", math.NaN()), with("scrollTop", math.Inf(1)),
		with("scrollTop", math.Inf(-1)), with("scrollTop", "0"), with("scrollTop", nil),
		with("scrollTop", float64(clipResumeMaxScrollTop+1)),
		with("selectedId", float64(0)), with("selectedId", float64(-1)), with("selectedId", float64(1.5)),
		with("selectedId", "5"), with("selectedId", true), with("selectedId", float64(clipResumeMaxSelected+1)),
		extra,
	}
	for i, resume := range bad {
		if err := svc.ReleaseHidden(clipReleaseWithResume(token, visibility, resume)); err == nil {
			t.Fatalf("坏恢复位置 #%d 应被拒：%#v", i, resume)
		}
		if len(timers.callbacks) != 0 {
			t.Fatalf("坏恢复位置 #%d 不该安排回收", i)
		}
	}
	if fake.destroyed || !fake.hidden || svc.window() != cw {
		t.Fatal("无效参数不该销毁或改变隐藏窗口")
	}
	// 参数被拒后，同代次正常回执仍能回收。
	if err := svc.ReleaseHidden(clipReleasePayload(token, visibility)); err != nil {
		t.Fatalf("正常回执失败：%v", err)
	}
	if len(timers.callbacks) != 1 {
		t.Fatalf("应安排一次回收：%d", len(timers.callbacks))
	}
}

func TestClipboardReleaseHiddenReopenDiscardsResume(t *testing.T) {
	svc, cw, fake, timers, token := newClipboardWindowHarness(t)
	if err := cw.hide(); err != nil {
		t.Fatal(err)
	}
	first := clipVisibilityOf(cw)
	resume := map[string]any{"tab": "history", "page": float64(2), "scrollTop": float64(30), "selectedId": float64(9)}
	if err := svc.ReleaseHidden(clipReleaseWithResume(token, first, resume)); err != nil {
		t.Fatal(err)
	}
	if err := cw.show(); err != nil {
		t.Fatal(err)
	}
	if !timers.timers[0].stopped {
		t.Fatal("重开应取消回收定时器")
	}
	timers.fire(t, 0)
	if len(fake.updates) != 0 || fake.destroyed {
		t.Fatal("重开后的旧回调不该生效")
	}

	// 重开后换新代次走默认回收，旧恢复位置不应被带过去。
	if err := cw.hide(); err != nil {
		t.Fatal(err)
	}
	second := clipVisibilityOf(cw)
	if second == first {
		t.Fatal("重复隐藏应换新代次")
	}
	if err := svc.ReleaseHidden(clipReleaseWithResume(token, first, resume)); err != nil {
		t.Fatal(err)
	}
	if len(timers.callbacks) != 1 {
		t.Fatal("旧代次回执不该安排回收")
	}
	if err := svc.ReleaseHidden(clipReleasePayload(token, second)); err != nil {
		t.Fatal(err)
	}
	if len(timers.callbacks) != 2 {
		t.Fatalf("新代次应安排回收：%d", len(timers.callbacks))
	}
	timers.fire(t, 1)
	fake.runUpdates()
	if !fake.destroyed {
		t.Fatal("新代次应正常销毁")
	}
	tokenB := svc.resetToken()
	fakeB := &fakeClipLifecycleWindow{shown: true}
	cwB := &clipboardWindow{svc: svc, api: fakeB, token: tokenB}
	fakeB.cw = cwB
	svc.setWindow(cwB)
	state, err := svc.State(map[string]any{"token": tokenB})
	if err != nil {
		t.Fatal(err)
	}
	if state.Resume != nil {
		t.Fatalf("旧回执不应把恢复位置带给下一扇：%+v", state.Resume)
	}
}

func TestClipboardReleaseHiddenResumeStaleCallbackDoesNotHandoff(t *testing.T) {
	svc, cwA, fakeA, timers, tokenA := newClipboardWindowHarness(t)
	if err := cwA.hide(); err != nil {
		t.Fatal(err)
	}
	visibilityA := clipVisibilityOf(cwA)
	resume := map[string]any{"tab": "panel", "page": float64(4), "scrollTop": float64(8), "selectedId": nil}
	if err := svc.ReleaseHidden(clipReleaseWithResume(tokenA, visibilityA, resume)); err != nil {
		t.Fatal(err)
	}
	timers.fire(t, 0)
	if len(fakeA.updates) != 1 {
		t.Fatal("应排队 A 的主线程回调")
	}
	tokenB := svc.resetToken()
	fakeB := &fakeClipLifecycleWindow{shown: true}
	cwB := &clipboardWindow{svc: svc, api: fakeB, token: tokenB}
	fakeB.cw = cwB
	svc.setWindow(cwB)
	fakeA.runUpdates()
	if fakeA.destroyed || fakeB.destroyed || svc.window() != cwB {
		t.Fatal("旧回调不该碰新窗")
	}
	state, err := svc.State(map[string]any{"token": tokenB})
	if err != nil {
		t.Fatal(err)
	}
	if state.Resume != nil {
		t.Fatalf("被跳过的主线程回调不该交接恢复位置：%+v", state.Resume)
	}
}

func TestClipboardReleaseHiddenKeepReasons(t *testing.T) {
	reasons := []string{"search", "filter", "picked", "editing", "busy", "transition", "invalid"}
	for _, reason := range reasons {
		t.Run(reason, func(t *testing.T) {
			svc, cw, fake, timers, token := newClipboardWindowHarness(t)
			if err := cw.hide(); err != nil {
				t.Fatal(err)
			}
			visibility := clipVisibilityOf(cw)
			if err := svc.ReleaseHidden(clipReleaseWithKeep(token, visibility, reason)); err != nil {
				t.Fatalf("保留原因应被接受：%v", err)
			}
			if len(timers.callbacks) != 0 || len(fake.updates) != 0 || fake.destroyed {
				t.Fatal("keep 不应安排销毁")
			}
			// 同代次之后正常回执仍能生效（含 busy 变空闲）。
			if err := svc.ReleaseHidden(clipReleasePayload(token, visibility)); err != nil {
				t.Fatalf("正常回执失败：%v", err)
			}
			if len(timers.callbacks) != 1 {
				t.Fatalf("keep 后应能安排回收：%d", len(timers.callbacks))
			}
		})
	}
}

func TestClipboardReleaseHiddenKeepValidation(t *testing.T) {
	svc, cw, fake, timers, token := newClipboardWindowHarness(t)
	if err := cw.hide(); err != nil {
		t.Fatal(err)
	}
	visibility := clipVisibilityOf(cw)
	badReasons := []any{"", "other", " Search", nil, float64(1), true, []any{"busy"}}
	for i, reason := range badReasons {
		if err := svc.ReleaseHidden(clipReleaseWithKeep(token, visibility, reason)); err == nil {
			t.Fatalf("非法保留原因 #%d 应被拒：%#v", i, reason)
		}
		if len(timers.callbacks) != 0 {
			t.Fatalf("非法保留原因 #%d 不该安排回收", i)
		}
	}
	if err := svc.ReleaseHidden(map[string]any{"token": "wrong", "visibility": float64(visibility), "keep": "busy"}); err == nil {
		t.Fatal("错误 token 的 keep 应被拒")
	}
	if err := svc.ReleaseHidden(map[string]any{"token": token, "visibility": float64(0), "keep": "busy"}); err == nil {
		t.Fatal("错误代次的 keep 应被拒")
	}
	conflict := clipReleaseWithKeep(token, visibility, "busy")
	conflict["resume"] = map[string]any{"tab": "history", "page": float64(1), "scrollTop": float64(0), "selectedId": nil}
	if err := svc.ReleaseHidden(conflict); err == nil {
		t.Fatal("keep 与 resume 同时出现应被拒")
	}
	if len(timers.callbacks) != 0 || fake.destroyed || !fake.hidden {
		t.Fatal("非法 keep 请求不该销毁窗口或安排回收")
	}
	// 非法请求后同代次仍能正常回执；无效代次的 keep 只是通知，不占代次。
	if err := svc.ReleaseHidden(clipReleasePayload(token, visibility)); err != nil {
		t.Fatalf("正常回执失败：%v", err)
	}
	if len(timers.callbacks) != 1 {
		t.Fatalf("应安排一次回收：%d", len(timers.callbacks))
	}
}

// TestClipboardListStashDisabledAndEmptyPage 验证一摞关着或空页时列表照常返回，
// 且不把一摞归属标到条目上。
func TestClipboardListStashDisabledAndEmptyPage(t *testing.T) {
	svc, st, _ := newTestClipboardService(t)
	shell := &webShell{profile: &previewProfile{state: settings.Defaults()}}
	svc.shell = shell
	recordText(t, st, "第一条", "QQ")
	if _, err := st.CreateStashGroup(context.Background(), []store.StashMember{{
		Key: stashKeyOfText("第一条"), Kind: "text", Preview: "第一条",
	}}, 1000); err != nil {
		t.Fatal(err)
	}

	shell.profile.state.Clipboard.StashEnabled = false
	res, err := svc.List(map[string]any{"page": float64(1), "pageSize": float64(10)})
	if err != nil {
		t.Fatalf("一摞关着的列表失败：%v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0].StashID != 0 || res.Rows[0].StashCount != 0 {
		t.Fatalf("一摞关着不该标归属，也不该报错：%+v", res.Rows)
	}
	stashRes, err := svc.List(map[string]any{"kind": "stash"})
	if err != nil || len(stashRes.Stashes) != 0 {
		t.Fatalf("一摞关着时一摞页应为空：%+v err=%v", stashRes.Stashes, err)
	}

	shell.profile.state.Clipboard.StashEnabled = true
	empty, err := svc.List(map[string]any{"query": "查无此条", "page": float64(1), "pageSize": float64(10)})
	if err != nil {
		t.Fatalf("空页列表失败：%v", err)
	}
	if len(empty.Rows) != 0 || empty.Total != 0 {
		t.Fatalf("没有匹配项时应是空页：total=%d rows=%+v", empty.Total, empty.Rows)
	}
}

// TestListStashesBatchKeepsOrderAssetPriorityAndMissing 验证一摞列表按组批查结果：
// 成员顺序不变、指纹优先于内容键、缺失成员仍标已删除，且与逐项查一致。
func TestListStashesBatchKeepsOrderAssetPriorityAndMissing(t *testing.T) {
	svc, st, _ := newTestClipboardService(t)
	ctx := context.Background()
	textA := recordText(t, st, "角色甲", "QQ")
	textB := recordText(t, st, "角色乙", "QQ")
	imageID := recordPNG(t, st, "截图", 10, 10)
	rows, err := st.ListTextHistory(ctx, store.ListFilter{PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	asset := ""
	for _, row := range rows.Rows {
		if row.ID == imageID && row.AssetHash != nil {
			asset = *row.AssetHash
		}
	}
	if asset == "" {
		t.Fatal("图片行应有原件指纹")
	}
	members := []store.StashMember{
		{Asset: asset, Key: stashKeyOfText("角色乙"), Kind: "image"},
		{Key: stashKeyOfText("角色甲"), Kind: "text", Preview: "角色甲"},
		{Key: stashKeyOfText("不存在"), Kind: "text", Preview: "不存在"},
		{Asset: "missing-asset", Key: stashKeyOfText("角色乙"), Kind: "image"},
	}
	if _, err := st.CreateStashGroup(ctx, members, 5000); err != nil {
		t.Fatal(err)
	}
	result, err := svc.listStashes(ctx, "", 1, 20)
	if err != nil {
		t.Fatalf("一摞列表失败：%v", err)
	}
	if len(result.Stashes) != 1 || len(result.Stashes[0].Members) != len(members) {
		t.Fatalf("一摞列表形状不对：%+v", result.Stashes)
	}
	view := result.Stashes[0]
	if view.Missing != 1 {
		t.Fatalf("应恰好缺 1 个成员，实际 %d", view.Missing)
	}
	if view.Members[0].HistoryID != imageID || view.Members[0].Deleted {
		t.Fatalf("首项应指纹优先命图片：%+v", view.Members[0])
	}
	if view.Members[1].HistoryID != textA || view.Members[1].Deleted {
		t.Fatalf("次项应按内容键命中角色甲：%+v", view.Members[1])
	}
	if !view.Members[2].Deleted {
		t.Fatalf("第三项不存在应标已删除：%+v", view.Members[2])
	}
	if view.Members[3].HistoryID != textB || view.Members[3].Deleted {
		t.Fatalf("第四项指纹缺失后应按内容键命中角色乙：%+v", view.Members[3])
	}
	// 与逐项查结果对照（顺序与命中都要一致）。
	for i, m := range members {
		want, err := st.HistoryByAssetOrKey(ctx, m.Asset, m.Key)
		if err != nil {
			t.Fatal(err)
		}
		got := view.Members[i]
		if want == nil {
			if !got.Deleted || got.HistoryID != 0 {
				t.Fatalf("第 %d 项应缺失：%+v", i, got)
			}
			continue
		}
		if got.Deleted || got.HistoryID != want.ID || got.Kind != want.Kind {
			t.Fatalf("第 %d 项与逐项查不一致：got=%+v want=%+v", i, got, want)
		}
	}
}
