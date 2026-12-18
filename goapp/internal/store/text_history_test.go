package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"goapp/internal/clipboard"
)

func openTextStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func recordText(t *testing.T, st *Store, text string, now int64) RecordResult {
	t.Helper()
	res, err := st.RecordText(context.Background(), RecordInput{
		Bytes: clipboard.EncodeTextBytes(text),
		Now:   func() int64 { return now },
	})
	if err != nil {
		t.Fatalf("RecordText(%q) 失败：%v", text, err)
	}
	return res
}

func countSQL(t *testing.T, st *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := st.DB().QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("count 失败：%v", err)
	}
	return n
}

func TestRecordTextStoresContentAndHistory(t *testing.T) {
	st := openTextStore(t)
	raw := clipboard.EncodeTextBytes("你好 world")
	res, err := st.RecordText(context.Background(), RecordInput{
		Bytes: raw, Source: "probe", SourcePath: `C:\x\y.txt`, Now: func() int64 { return 1000 },
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Duplicate || res.ID != 1 || res.Key == "" {
		t.Fatalf("录制结果异常：%+v", res)
	}

	var kind string
	var asset sql.NullString
	var createdAt int64
	if err := st.DB().QueryRow("SELECT kind, asset_hash, created_at FROM content WHERE key = ?", res.Key).Scan(&kind, &asset, &createdAt); err != nil {
		t.Fatal(err)
	}
	if kind != "text" || asset.Valid || createdAt != 1000 {
		t.Fatalf("content 不符：kind=%q asset=%v created=%d", kind, asset, createdAt)
	}

	var format string
	var size int
	var inline []byte
	var blobKey, paths sql.NullString
	if err := st.DB().QueryRow("SELECT format, size, inline_bytes, blob_key, paths FROM content_part WHERE content_key = ?", res.Key).
		Scan(&format, &size, &inline, &blobKey, &paths); err != nil {
		t.Fatal(err)
	}
	if format != "text" || size != len(raw) || !bytes.Equal(inline, raw) || blobKey.Valid || paths.Valid {
		t.Fatalf("content_part 不符：format=%q size=%d blobKey=%v paths=%v", format, size, blobKey, paths)
	}

	var text, preview, files, thumb, backup, note, source, sourcePath string
	var width, height, favorite, pinned, lastUsed int64
	if err := st.DB().QueryRow(`SELECT text, preview, files, width, height, thumb_hash, backup_hash, note, favorite, pinned, last_used_at, source, source_path
		FROM history WHERE id = ?`, res.ID).
		Scan(&text, &preview, &files, &width, &height, &thumb, &backup, &note, &favorite, &pinned, &lastUsed, &source, &sourcePath); err != nil {
		t.Fatal(err)
	}
	if text != "你好 world" || preview != "你好 world" || files != "[]" || width != 0 || height != 0 ||
		thumb != "" || backup != "" || note != "" || favorite != 0 || pinned != 0 || lastUsed != 1000 ||
		source != "probe" || sourcePath != `C:\x\y.txt` {
		t.Fatalf("history 不符：text=%q preview=%q files=%q lastUsed=%d source=%q", text, preview, files, lastUsed, source)
	}

	list, err := st.ListTextHistory(context.Background(), ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if list.Total != 1 || len(list.Rows) != 1 {
		t.Fatalf("列表不符：%+v", list)
	}
	row := list.Rows[0]
	if row.ID != res.ID || row.Kind != "text" || row.Text != "你好 world" || row.Preview != "你好 world" ||
		row.Source != "probe" || row.SourcePath != `C:\x\y.txt` || row.ThumbHash != nil || row.BackupHash != nil ||
		row.AssetHash != nil || row.Favorite || row.Pinned || row.Files == nil || len(row.Files) != 0 ||
		row.Tags == nil || len(row.Tags) != 0 {
		t.Fatalf("列表行不符：%+v", row)
	}
}

func TestRecordTextDuplicateUpdatesSourceAndTime(t *testing.T) {
	st := openTextStore(t)
	first, err := st.RecordText(context.Background(), RecordInput{Bytes: clipboard.EncodeTextBytes("dup text"), Source: "src-a", Now: func() int64 { return 1000 }})
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.RecordText(context.Background(), RecordInput{Bytes: clipboard.EncodeTextBytes("dup text"), Source: "src-b", SourcePath: "path-b", Now: func() int64 { return 2000 }})
	if err != nil {
		t.Fatal(err)
	}
	if !second.Duplicate || second.ID != first.ID || second.Key != first.Key {
		t.Fatalf("重复结果异常：first=%+v second=%+v", first, second)
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM content"); n != 1 {
		t.Fatalf("content 数=%d", n)
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM content_part"); n != 1 {
		t.Fatalf("content_part 数=%d", n)
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM history"); n != 1 {
		t.Fatalf("history 数=%d", n)
	}
	var source, sourcePath string
	var lastUsed, created int64
	if err := st.DB().QueryRow("SELECT source, source_path, last_used_at, created_at FROM history WHERE id = ?", first.ID).Scan(&source, &sourcePath, &lastUsed, &created); err != nil {
		t.Fatal(err)
	}
	if source != "src-b" || sourcePath != "path-b" || lastUsed != 2000 || created != 1000 {
		t.Fatalf("重复更新不符：source=%q sourcePath=%q lastUsed=%d created=%d", source, sourcePath, lastUsed, created)
	}
}

func TestRecordTextClassifiesLink(t *testing.T) {
	st := openTextStore(t)
	text := recordText(t, st, "plain text", 100)
	link := recordText(t, st, "https://example.com/a?b=1", 200)
	if text.Key == link.Key {
		t.Fatalf("文本与链接去重键相同")
	}

	var textKind, linkKind string
	if err := st.DB().QueryRow("SELECT kind FROM history WHERE id = ?", text.ID).Scan(&textKind); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow("SELECT kind FROM history WHERE id = ?", link.ID).Scan(&linkKind); err != nil {
		t.Fatal(err)
	}
	if textKind != "text" || linkKind != "link" {
		t.Fatalf("分类不符：text=%q link=%q", textKind, linkKind)
	}

	onlyLink, err := st.ListTextHistory(context.Background(), ListFilter{Kind: "link"})
	if err != nil {
		t.Fatal(err)
	}
	if onlyLink.Total != 1 || len(onlyLink.Rows) != 1 || onlyLink.Rows[0].ID != link.ID {
		t.Fatalf("link 过滤不符：%+v", onlyLink)
	}
	onlyText, err := st.ListTextHistory(context.Background(), ListFilter{Kind: "text"})
	if err != nil {
		t.Fatal(err)
	}
	if onlyText.Total != 1 || len(onlyText.Rows) != 1 || onlyText.Rows[0].ID != text.ID {
		t.Fatalf("text 过滤不符：%+v", onlyText)
	}
	all, err := st.ListTextHistory(context.Background(), ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if all.Total != 2 || all.Rows[0].ID != link.ID || all.Rows[1].ID != text.ID {
		t.Fatalf("最近排序不符：%+v", all.Rows)
	}
}

func TestRecordLargeTextUsesBlob(t *testing.T) {
	st := openTextStore(t)
	// EncodeTextBytes 会补 2 字节终止符：32767 字 = 65536 字节（恰好内联），
	// 40000 字 = 80002 字节（旧版走 blob）。
	exact := strings.Repeat("a", 32767)
	over := strings.Repeat("b", 40000)
	rawExact := clipboard.EncodeTextBytes(exact)
	rawOver := clipboard.EncodeTextBytes(over)
	if len(rawExact) != InlineLimit {
		t.Fatalf("边界字节数=%d, want %d", len(rawExact), InlineLimit)
	}

	resExact, err := st.RecordText(context.Background(), RecordInput{Bytes: rawExact, Now: func() int64 { return 1 }})
	if err != nil {
		t.Fatalf("恰好内联上限应内联接受：%v", err)
	}
	resOver, err := st.RecordText(context.Background(), RecordInput{Bytes: rawOver, Now: func() int64 { return 2 }})
	if err != nil {
		t.Fatalf("超内联上限应走 blob：%v", err)
	}

	var format string
	var size int
	var inline sql.Null[[]byte]
	var blobKey sql.NullString
	if err := st.DB().QueryRow("SELECT format, size, inline_bytes, blob_key FROM content_part WHERE content_key = ?", resExact.Key).Scan(&format, &size, &inline, &blobKey); err != nil {
		t.Fatal(err)
	}
	if !inline.Valid || !bytes.Equal(inline.V, rawExact) || blobKey.Valid {
		t.Fatalf("内联部分不符：inline.Valid=%v blobKey=%v", inline.Valid, blobKey)
	}
	if err := st.DB().QueryRow("SELECT format, size, inline_bytes, blob_key FROM content_part WHERE content_key = ?", resOver.Key).Scan(&format, &size, &inline, &blobKey); err != nil {
		t.Fatal(err)
	}
	if inline.Valid || !blobKey.Valid || blobKey.String != sha256Hex(rawOver) || size != len(rawOver) {
		t.Fatalf("blob 部分不符：inline.Valid=%v blobKey=%v size=%d", inline.Valid, blobKey, size)
	}
	var blobSize int64
	if err := st.DB().QueryRow("SELECT size FROM blob WHERE key = ?", blobKey.String).Scan(&blobSize); err != nil {
		t.Fatal(err)
	}
	if blobSize != int64(len(rawOver)) {
		t.Fatalf("blob 行大小不符：%d", blobSize)
	}

	content, err := st.ContentOf(context.Background(), resOver.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(content.Parts) != 1 || content.Parts[0].BlobKey != blobKey.String || !bytes.Equal(content.Parts[0].Bytes, rawOver) {
		t.Fatalf("ContentOf 读回不符：%+v", content.Parts)
	}
}

func TestRecordTextEmptyRejected(t *testing.T) {
	st := openTextStore(t)
	if _, err := st.RecordText(context.Background(), RecordInput{Bytes: nil, Now: func() int64 { return 1 }}); err == nil {
		t.Fatal("nil 字节应拒绝")
	}
	if _, err := st.RecordText(context.Background(), RecordInput{Bytes: []byte{}, Now: func() int64 { return 1 }}); err == nil {
		t.Fatal("空字节应拒绝")
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM history"); n != 0 {
		t.Fatalf("拒绝后 history 数=%d", n)
	}
}

func TestRecordTextRollbackLeavesNoPartialRows(t *testing.T) {
	st := openTextStore(t)
	if _, err := st.DB().Exec(`CREATE TRIGGER block_history BEFORE INSERT ON history BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = st.DB().Exec("DROP TRIGGER block_history") }()

	_, err := st.RecordText(context.Background(), RecordInput{Bytes: clipboard.EncodeTextBytes("rollback me"), Now: func() int64 { return 1 }})
	if err == nil {
		t.Fatal("触发器应让写入失败")
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM content"); n != 0 {
		t.Fatalf("回滚后 content 数=%d", n)
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM content_part"); n != 0 {
		t.Fatalf("回滚后 content_part 数=%d", n)
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM history"); n != 0 {
		t.Fatalf("回滚后 history 数=%d", n)
	}
}

func TestRecordTextPreservesTextAndBytes(t *testing.T) {
	st := openTextStore(t)
	text := "line1\r\nline2\r😀"
	raw := clipboard.EncodeTextBytes(text)
	res, err := st.RecordText(context.Background(), RecordInput{Bytes: raw, Now: func() int64 { return 1 }})
	if err != nil {
		t.Fatal(err)
	}
	var gotText, gotPreview string
	var inline []byte
	if err := st.DB().QueryRow("SELECT h.text, h.preview, p.inline_bytes FROM history h JOIN content_part p ON p.content_key = h.content_key WHERE h.id = ?", res.ID).
		Scan(&gotText, &gotPreview, &inline); err != nil {
		t.Fatal(err)
	}
	if gotText != text {
		t.Fatalf("原文不符：%q want %q", gotText, text)
	}
	if gotPreview != "line1\nline2\n😀" {
		t.Fatalf("摘要不符：%q", gotPreview)
	}
	if !bytes.Equal(inline, raw) {
		t.Fatal("原始字节被改动")
	}

	// 尾部额外终止符：旧解码会去掉成对的 0x00 0x00，原字节仍原样落库。
	extra := append(clipboard.EncodeTextBytes("tail"), 0, 0)
	res2, err := st.RecordText(context.Background(), RecordInput{Bytes: extra, Now: func() int64 { return 2 }})
	if err != nil {
		t.Fatal(err)
	}
	var text2 string
	var inline2 []byte
	if err := st.DB().QueryRow("SELECT h.text, p.inline_bytes FROM history h JOIN content_part p ON p.content_key = h.content_key WHERE h.id = ?", res2.ID).
		Scan(&text2, &inline2); err != nil {
		t.Fatal(err)
	}
	if text2 != "tail" {
		t.Fatalf("尾部终止符解码不符：%q", text2)
	}
	if !bytes.Equal(inline2, extra) {
		t.Fatal("带尾部终止符的原始字节被改动")
	}
}

func TestRecordTextSameTextDifferentBytesIsDifferent(t *testing.T) {
	st := openTextStore(t)
	a := recordText(t, st, "same", 100)
	extra := append(clipboard.EncodeTextBytes("same"), 0, 0)
	b, err := st.RecordText(context.Background(), RecordInput{Bytes: extra, Now: func() int64 { return 200 }})
	if err != nil {
		t.Fatal(err)
	}
	if a.Key == b.Key || b.Duplicate {
		t.Fatalf("字节不同应是不同内容：a=%s b=%s dup=%v", a.Key, b.Key, b.Duplicate)
	}
}

func TestListOrderingPaginationAndFilters(t *testing.T) {
	st := openTextStore(t)
	ids := make([]int64, 0, 5)
	for i := 0; i < 5; i++ {
		res := recordText(t, st, "item"+string(rune('a'+i)), int64((i+1)*100))
		ids = append(ids, res.ID)
	}
	link := recordText(t, st, "https://example.com/", 600)

	all, err := st.ListTextHistory(context.Background(), ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if all.Total != 6 || all.Page != 1 || all.PageSize != 50 || all.Pages != 1 || all.Offset != 0 {
		t.Fatalf("默认分页不符：%+v", all)
	}
	if all.Rows[0].ID != link.ID {
		t.Fatalf("最近排序首行应为链接：%+v", all.Rows[0])
	}

	page1, err := st.ListTextHistory(context.Background(), ListFilter{Page: 1, PageSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	// 旧版 pageWindow 的 pages/offset 固定按 PAGE_SIZE=50 算，pageSize 只改 LIMIT。
	if page1.Total != 6 || page1.Page != 1 || page1.PageSize != 2 || page1.Pages != 1 || page1.Offset != 0 {
		t.Fatalf("page1 分页不符：%+v", page1)
	}
	if len(page1.Rows) != 2 || page1.Rows[0].LastUsedAt != 600 || page1.Rows[1].LastUsedAt != 500 {
		t.Fatalf("page1 行不符：%+v", page1.Rows)
	}

	last, err := st.ListTextHistory(context.Background(), ListFilter{Page: 99, PageSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	if last.Page != 1 || last.Offset != 0 || len(last.Rows) != 2 {
		t.Fatalf("越界页未夹回：%+v", last)
	}

	// 收藏过滤：直接改库设置 favorite，验证只读过滤。
	if _, err := st.DB().Exec("UPDATE history SET favorite = 1 WHERE id = ?", ids[0]); err != nil {
		t.Fatal(err)
	}
	fav, err := st.ListTextHistory(context.Background(), ListFilter{Favorite: true})
	if err != nil {
		t.Fatal(err)
	}
	if fav.Total != 1 || len(fav.Rows) != 1 || fav.Rows[0].ID != ids[0] {
		t.Fatalf("favorite 过滤不符：%+v", fav)
	}

	// kind 过滤。
	onlyLink, err := st.ListTextHistory(context.Background(), ListFilter{Kind: "link"})
	if err != nil {
		t.Fatal(err)
	}
	if onlyLink.Total != 1 || onlyLink.Rows[0].ID != link.ID {
		t.Fatalf("link 过滤不符：%+v", onlyLink)
	}
	onlyText, err := st.ListTextHistory(context.Background(), ListFilter{Kind: "text"})
	if err != nil {
		t.Fatal(err)
	}
	if onlyText.Total != 5 {
		t.Fatalf("text 过滤不符：%+v", onlyText)
	}
}

func TestListSourceAndTagFilters(t *testing.T) {
	st := openTextStore(t)
	a := recordText(t, st, "alpha", 100)
	b := recordText(t, st, "beta", 200)
	if _, err := st.DB().Exec("UPDATE history SET source = '工作' WHERE id = ?", a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec("UPDATE history SET source = '聊天' WHERE id = ?", b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec("INSERT INTO tags (name) VALUES ('工作')"); err != nil {
		t.Fatal(err)
	}
	var tagID int64
	if err := st.DB().QueryRow("SELECT id FROM tags WHERE name = '工作'").Scan(&tagID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec("INSERT INTO history_tags (history_id, tag_id) VALUES (?, ?)", a.ID, tagID); err != nil {
		t.Fatal(err)
	}

	bySource, err := st.ListTextHistory(context.Background(), ListFilter{Source: "工作"})
	if err != nil {
		t.Fatal(err)
	}
	if bySource.Total != 1 || len(bySource.Rows) != 1 || bySource.Rows[0].ID != a.ID {
		t.Fatalf("source 过滤不符：%+v", bySource)
	}
	byTag, err := st.ListTextHistory(context.Background(), ListFilter{Tag: "工作"})
	if err != nil {
		t.Fatal(err)
	}
	if byTag.Total != 1 || len(byTag.Rows) != 1 || byTag.Rows[0].ID != a.ID {
		t.Fatalf("tag 过滤不符：%+v", byTag)
	}
	if len(byTag.Rows) != 1 || len(byTag.Rows[0].Tags) != 1 || byTag.Rows[0].Tags[0] != "工作" {
		t.Fatalf("tag 解析不符：%+v", byTag.Rows[0].Tags)
	}
}

func TestListQueryEscaping(t *testing.T) {
	st := openTextStore(t)
	recordText(t, st, "100% sure", 100)
	recordText(t, st, "1000 sure", 200)
	recordText(t, st, "a_b", 300)
	recordText(t, st, "axb", 400)
	recordText(t, st, `back\slash`, 500)

	cases := []struct {
		query string
		want  int
	}{
		{"100%", 1},
		{"a_b", 1},
		{`back\slash`, 1},
		{"sure", 2},
	}
	for _, tc := range cases {
		got, err := st.ListTextHistory(context.Background(), ListFilter{Query: tc.query})
		if err != nil {
			t.Fatalf("query %q 失败：%v", tc.query, err)
		}
		if got.Total != int64(tc.want) {
			t.Fatalf("query %q total=%d, want %d", tc.query, got.Total, tc.want)
		}
	}
	// BOM/纯空白查询按旧版视为空查询，不过滤。
	gotAll, err := st.ListTextHistory(context.Background(), ListFilter{Query: "\ufeff"})
	if err != nil {
		t.Fatal(err)
	}
	if gotAll.Total != 5 {
		t.Fatalf("BOM 查询 total=%d, want 5", gotAll.Total)
	}
}

func TestListRejectsInvalidKind(t *testing.T) {
	st := openTextStore(t)
	if _, err := st.ListTextHistory(context.Background(), ListFilter{Kind: "bogus"}); err == nil {
		t.Fatal("无效 kind 应报错")
	}
}

func TestReopenReadsRecordedText(t *testing.T) {
	root := t.TempDir()
	st, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecordText(context.Background(), RecordInput{Bytes: clipboard.EncodeTextBytes("持久化"), Now: func() int64 { return 1 }}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	list, err := st2.ListTextHistory(context.Background(), ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if list.Total != 1 || len(list.Rows) != 1 || list.Rows[0].Text != "持久化" {
		t.Fatalf("重开后未读到：%+v", list)
	}
}

type nodeRecorded struct {
	ID        int64  `json:"id"`
	Key       string `json:"key"`
	Duplicate bool   `json:"duplicate"`
}

type nodeRow struct {
	ID         int64    `json:"id"`
	Kind       string   `json:"kind"`
	Source     string   `json:"source"`
	SourcePath string   `json:"sourcePath"`
	Text       string   `json:"text"`
	Preview    string   `json:"preview"`
	Files      []string `json:"files"`
	Width      int64    `json:"width"`
	Height     int64    `json:"height"`
	ThumbHash  *string  `json:"thumbHash"`
	BackupHash *string  `json:"backupHash"`
	Note       string   `json:"note"`
	Favorite   bool     `json:"favorite"`
	Pinned     bool     `json:"pinned"`
	PanelOrder int64    `json:"panelOrder"`
	CreatedAt  int64    `json:"createdAt"`
	LastUsedAt int64    `json:"lastUsedAt"`
	AssetHash  *string  `json:"assetHash"`
	Tags       []string `json:"tags"`
}

type nodeListed struct {
	Recorded []nodeRecorded `json:"recorded"`
	Listed   struct {
		Rows     []nodeRow `json:"rows"`
		Total    int64     `json:"total"`
		Page     int       `json:"page"`
		PageSize int       `json:"pageSize"`
		Pages    int       `json:"pages"`
		Offset   int       `json:"offset"`
	} `json:"listed"`
}

const oldNodeSynthScript = `const fs = require('node:fs');
const { createStoreCore } = require(process.argv[2]);
const root = process.argv[3];
const inputPath = process.argv[4];
const entries = JSON.parse(fs.readFileSync(inputPath, 'utf8'));
const store = createStoreCore({ root });
const recorded = [];
for (const e of entries) {
  let bytes = Buffer.from(e.text, 'utf16le');
  if (e.terminator !== false) bytes = Buffer.concat([bytes, Buffer.from([0, 0])]);
  const r = store.addEntry({ entries: [{ key: 'text', bytes }], source: e.source || '', sourcePath: e.sourcePath || '' });
  recorded.push({ id: r.id, key: r.key, duplicate: r.duplicate });
  if (Array.isArray(e.tags)) store.setTags(r.id, e.tags);
  if (typeof e.note === 'string' && e.note) store.setNote(r.id, e.note);
  if (e.favorite === true) store.setFavorite(r.id, true);
  if (e.pinned === true) store.setPinned(r.id, true);
}
const listed = store.list({});
store.close();
fs.writeFileSync(inputPath + '.out.json', JSON.stringify({ recorded, listed }));
`

func synthOldNodeDB(t *testing.T, root string, entries []map[string]any) nodeListed {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node 不可用，跳过旧 Node 形态对照")
	}
	worker, err := filepath.Abs(filepath.Join("..", "..", "..", "main", "clipboard-store-worker.cjs"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(worker); err != nil {
		t.Skipf("旧 worker 不存在：%v", err)
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "input.json")
	data, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, data, 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "synth.cjs")
	if err := os.WriteFile(script, []byte(oldNodeSynthScript), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, script, worker, root, input)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node 合成旧库失败：%v\n%s", err, out)
	}
	raw, err := os.ReadFile(input + ".out.json")
	if err != nil {
		t.Fatal(err)
	}
	var result nodeListed
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func assertNodeRowMatches(t *testing.T, got HistoryRow, want nodeRow) {
	t.Helper()
	if got.ID != want.ID || got.Kind != want.Kind || got.Source != want.Source || got.SourcePath != want.SourcePath ||
		got.Text != want.Text || got.Preview != want.Preview || got.Note != want.Note ||
		got.Width != want.Width || got.Height != want.Height || got.PanelOrder != want.PanelOrder ||
		got.CreatedAt != want.CreatedAt || got.LastUsedAt != want.LastUsedAt ||
		got.Favorite != want.Favorite || got.Pinned != want.Pinned {
		t.Fatalf("行字段不符\ngot  %+v\nwant %+v", got, want)
	}
	if !reflect.DeepEqual(got.Files, want.Files) {
		t.Fatalf("files 不符：got %v want %v", got.Files, want.Files)
	}
	if !reflect.DeepEqual(got.Tags, want.Tags) {
		t.Fatalf("tags 不符：got %v want %v", got.Tags, want.Tags)
	}
	if (got.ThumbHash == nil) != (want.ThumbHash == nil) || (got.BackupHash == nil) != (want.BackupHash == nil) ||
		(got.AssetHash == nil) != (want.AssetHash == nil) {
		t.Fatalf("可空字段不符：got thumb=%v backup=%v asset=%v", got.ThumbHash, got.BackupHash, got.AssetHash)
	}
}

func TestListAfterAddingLegacyColumnsUsesNamedOrder(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(root, DBFile))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(oldSchemaSQL); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r := recordText(t, s, "中文", 23)
	result, err := s.ListTextHistory(ctx, ListFilter{})
	if err != nil || len(result.Rows) != 1 || result.Rows[0].ID != r.ID || result.Rows[0].Text != "中文" || result.Rows[0].CreatedAt != 23 {
		t.Fatalf("legacy list=%+v err=%v", result, err)
	}
}

func TestListReadsOldNodeShape(t *testing.T) {
	root := t.TempDir()
	entries := []map[string]any{
		{"text": "hello world", "source": "probe", "sourcePath": `C:\x\y.txt`, "tags": []string{"tag1", "tag2"}, "note": "a note"},
		{"text": "https://example.com/a?b=1", "source": "probe", "favorite": true},
		{"text": "line1\r\nline2\r\n" + strings.Repeat("字", 2100), "source": "长"},
	}
	synth := synthOldNodeDB(t, root, entries)

	st, err := Open(context.Background(), root)
	if err != nil {
		t.Fatalf("打开旧 Node 库失败：%v", err)
	}
	defer st.Close()

	list, err := st.ListTextHistory(context.Background(), ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if list.Total != synth.Listed.Total || len(list.Rows) != len(synth.Listed.Rows) {
		t.Fatalf("总数不符：got %d rows=%d, want %d rows=%d", list.Total, len(list.Rows), synth.Listed.Total, len(synth.Listed.Rows))
	}
	if list.Page != synth.Listed.Page || list.PageSize != synth.Listed.PageSize || list.Pages != synth.Listed.Pages || list.Offset != synth.Listed.Offset {
		t.Fatalf("分页字段不符：got %+v", list)
	}
	for i := range synth.Listed.Rows {
		assertNodeRowMatches(t, list.Rows[i], synth.Listed.Rows[i])
	}

	onlyLink, err := st.ListTextHistory(context.Background(), ListFilter{Kind: "link"})
	if err != nil {
		t.Fatal(err)
	}
	if onlyLink.Total != 1 || onlyLink.Rows[0].Kind != "link" {
		t.Fatalf("旧库 link 过滤不符：%+v", onlyLink)
	}
	byTag, err := st.ListTextHistory(context.Background(), ListFilter{Tag: "tag1"})
	if err != nil {
		t.Fatal(err)
	}
	if byTag.Total != 1 || len(byTag.Rows[0].Tags) != 2 {
		t.Fatalf("旧库 tag 过滤不符：%+v", byTag)
	}
}

func TestRecordTextPreviewAndKeyMatchOldNode(t *testing.T) {
	root := t.TempDir()
	text := "line1\r\nline2\r\n" + strings.Repeat("字", 2100)
	synth := synthOldNodeDB(t, root, []map[string]any{{"text": text, "source": "对照"}})
	if len(synth.Recorded) != 1 || len(synth.Listed.Rows) != 1 {
		t.Fatalf("Node 对照输出异常：%+v", synth)
	}

	st := openTextStore(t)
	res, err := st.RecordText(context.Background(), RecordInput{Bytes: clipboard.EncodeTextBytes(text), Source: "对照", Now: func() int64 { return 1 }})
	if err != nil {
		t.Fatal(err)
	}
	if res.Key != synth.Recorded[0].Key {
		t.Fatalf("去重键与旧版不符：got %s want %s", res.Key, synth.Recorded[0].Key)
	}
	var preview, storedText string
	if err := st.DB().QueryRow("SELECT preview, text FROM history WHERE id = ?", res.ID).Scan(&preview, &storedText); err != nil {
		t.Fatal(err)
	}
	if preview != synth.Listed.Rows[0].Preview {
		t.Fatalf("摘要与旧版不符：got %q... want %q...", preview[:20], synth.Listed.Rows[0].Preview[:20])
	}
	if storedText != synth.Listed.Rows[0].Text {
		t.Fatalf("原文与旧版不符")
	}
}

// testPNG 构造最小合法 PNG 头（签名 + IHDR 长度/类型 + 宽高），不编码真图。
func testPNG(width, height uint32) []byte {
	data := make([]byte, 33)
	data[0] = 0x89
	data[1], data[2], data[3] = 'P', 'N', 'G'
	binary.BigEndian.PutUint32(data[8:12], 13)
	copy(data[12:16], "IHDR")
	binary.BigEndian.PutUint32(data[16:20], width)
	binary.BigEndian.PutUint32(data[20:24], height)
	return data
}

func TestRecordPNGBlobAndReadsBack(t *testing.T) {
	st := openTextStore(t)
	png := testPNG(2, 3)
	res, err := st.Record(context.Background(), RecordInput{
		Entries: []RecordEntry{{Format: "png", Bytes: png}},
		Source:  "截图", Now: func() int64 { return 1 },
	})
	if err != nil {
		t.Fatal(err)
	}

	var kind string
	var asset sql.NullString
	if err := st.DB().QueryRow("SELECT kind, asset_hash FROM content WHERE key = ?", res.Key).Scan(&kind, &asset); err != nil {
		t.Fatal(err)
	}
	if kind != "image" {
		t.Fatalf("kind=%q want image", kind)
	}
	if !asset.Valid || asset.String != sha256Hex(png) {
		t.Fatalf("asset_hash=%v want %s", asset, sha256Hex(png))
	}
	var width, height int64
	if err := st.DB().QueryRow("SELECT width, height FROM history WHERE id = ?", res.ID).Scan(&width, &height); err != nil {
		t.Fatal(err)
	}
	if width != 2 || height != 3 {
		t.Fatalf("width=%d height=%d", width, height)
	}

	var format string
	var blobKey sql.NullString
	var inline sql.Null[[]byte]
	if err := st.DB().QueryRow("SELECT format, blob_key, inline_bytes FROM content_part WHERE content_key = ?", res.Key).Scan(&format, &blobKey, &inline); err != nil {
		t.Fatal(err)
	}
	if format != "png" || !blobKey.Valid || blobKey.String != sha256Hex(png) || inline.Valid {
		t.Fatalf("content_part 不符：format=%q blobKey=%v inline=%v", format, blobKey, inline.Valid)
	}

	content, err := st.ContentOf(context.Background(), res.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(content.Parts) != 1 || content.Parts[0].BlobKey != sha256Hex(png) || !bytes.Equal(content.Parts[0].Bytes, png) {
		t.Fatalf("ContentOf 读回不符：%+v", content.Parts)
	}
	if content.Kind != "image" || content.AssetHash == nil || *content.AssetHash != sha256Hex(png) {
		t.Fatalf("Content 元数据不符：%+v", content)
	}
}

func TestRecordDIBBlobAndReadsBack(t *testing.T) {
	st := openTextStore(t)
	asset := strings.Repeat("c", 64)
	large := bytes.Repeat([]byte{0xAB}, 70000)
	res, err := st.Record(context.Background(), RecordInput{
		Entries:   []RecordEntry{{Format: "dib", Bytes: large}},
		AssetHash: asset, Now: func() int64 { return 1 },
	})
	if err != nil {
		t.Fatal(err)
	}
	var kind string
	var storedAsset sql.NullString
	if err := st.DB().QueryRow("SELECT kind, asset_hash FROM content WHERE key = ?", res.Key).Scan(&kind, &storedAsset); err != nil {
		t.Fatal(err)
	}
	if kind != "image" || !storedAsset.Valid || storedAsset.String != asset {
		t.Fatalf("kind=%q asset=%v", kind, storedAsset)
	}
	var width, height int64
	if err := st.DB().QueryRow("SELECT width, height FROM history WHERE id = ?", res.ID).Scan(&width, &height); err != nil {
		t.Fatal(err)
	}
	if width != 0 || height != 0 {
		t.Fatalf("dib 不应解析出尺寸：%d x %d", width, height)
	}
	content, err := st.ContentOf(context.Background(), res.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(content.Parts) != 1 || content.Parts[0].Format != "dib" || content.Parts[0].BlobKey != sha256Hex(large) || !bytes.Equal(content.Parts[0].Bytes, large) {
		t.Fatalf("dib 读回不符：%+v", content.Parts)
	}

	// 小 DIB（<= 内联阈值）按旧版内联。
	small := bytes.Repeat([]byte{0xCD}, 1000)
	resSmall, err := st.Record(context.Background(), RecordInput{
		Entries: []RecordEntry{{Format: "dib", Bytes: small}}, Now: func() int64 { return 2 },
	})
	if err != nil {
		t.Fatal(err)
	}
	var inline sql.Null[[]byte]
	var blobKey sql.NullString
	if err := st.DB().QueryRow("SELECT inline_bytes, blob_key FROM content_part WHERE content_key = ?", resSmall.Key).Scan(&inline, &blobKey); err != nil {
		t.Fatal(err)
	}
	if !inline.Valid || !bytes.Equal(inline.V, small) || blobKey.Valid {
		t.Fatalf("小 DIB 应内联：inline=%v blobKey=%v", inline.Valid, blobKey.Valid)
	}
}

func TestRecordUnsupportedFormatRejected(t *testing.T) {
	st := openTextStore(t)
	for _, format := range []string{"gif", "bogus", "text "} {
		if _, err := st.Record(context.Background(), RecordInput{Entries: []RecordEntry{{Format: format, Bytes: []byte("x")}}}); err == nil {
			t.Fatalf("格式 %q 应拒绝", format)
		}
	}
	// files 只接受路径，不接受字节。
	if _, err := st.Record(context.Background(), RecordInput{Entries: []RecordEntry{{Format: "files", Bytes: []byte("x"), Paths: []string{`C:\a`}}}}); err == nil {
		t.Fatal("files 带字节应拒绝")
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM content"); n != 0 {
		t.Fatalf("拒绝后 content 数=%d", n)
	}
}

func TestRecordBadPNGHeaderRejected(t *testing.T) {
	st := openTextStore(t)
	bad := testPNG(1, 1)
	bad[12] = 'X'
	if _, err := st.Record(context.Background(), RecordInput{Entries: []RecordEntry{{Format: "png", Bytes: bad}}}); err == nil {
		t.Fatal("坏 PNG 头应拒绝")
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM content"); n != 0 {
		t.Fatalf("拒绝后 content 数=%d", n)
	}
}

func TestRecordImageAssetHash(t *testing.T) {
	st := openTextStore(t)
	png := testPNG(1, 1)
	asset := strings.Repeat("d", 64)
	res, err := st.Record(context.Background(), RecordInput{
		Entries: []RecordEntry{{Format: "png", Bytes: png}}, AssetHash: asset, Now: func() int64 { return 1 },
	})
	if err != nil {
		t.Fatal(err)
	}
	var contentAsset, historyAsset sql.NullString
	if err := st.DB().QueryRow("SELECT asset_hash FROM content WHERE key = ?", res.Key).Scan(&contentAsset); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow("SELECT asset_hash FROM history WHERE id = ?", res.ID).Scan(&historyAsset); err != nil {
		t.Fatal(err)
	}
	if !contentAsset.Valid || contentAsset.String != asset || !historyAsset.Valid || historyAsset.String != asset {
		t.Fatalf("asset_hash 未保留：content=%v history=%v", contentAsset, historyAsset)
	}
	if _, err := st.Record(context.Background(), RecordInput{
		Entries: []RecordEntry{{Format: "png", Bytes: testPNG(1, 1)}}, AssetHash: "XYZ",
	}); err == nil {
		t.Fatal("非法 asset_hash 应拒绝")
	}
}

func TestRecordQuotaRejected(t *testing.T) {
	st := openTextStore(t)
	first := bytes.Repeat([]byte("a"), 70000)
	if _, err := st.Record(context.Background(), RecordInput{
		Entries: []RecordEntry{{Format: "text", Bytes: first}}, QuotaLimit: 70000, Now: func() int64 { return 1 },
	}); err != nil {
		t.Fatalf("首条应接受：%v", err)
	}
	second := bytes.Repeat([]byte("b"), 80000)
	_, err := st.Record(context.Background(), RecordInput{
		Entries: []RecordEntry{{Format: "text", Bytes: second}}, QuotaLimit: 70000, Now: func() int64 { return 2 },
	})
	if err == nil {
		t.Fatal("超配额应拒绝")
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM content"); n != 1 {
		t.Fatalf("拒绝后 content 数=%d", n)
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM blob"); n != 1 {
		t.Fatalf("拒绝后 blob 数=%d", n)
	}
	if _, err := os.Stat(filepath.Join(st.Root(), BlobDir, sha256Hex(second)+".bin")); err == nil {
		t.Fatal("超配额不应写文件")
	}
}

func TestRecordBlobRowConflict(t *testing.T) {
	st := openTextStore(t)
	data := bytes.Repeat([]byte("x"), 70000)
	key := sha256Hex(data)
	if _, err := st.DB().Exec("INSERT INTO blob (key, size, path) VALUES (?, 1, 'x')", key); err != nil {
		t.Fatal(err)
	}
	_, err := st.Record(context.Background(), RecordInput{
		Entries: []RecordEntry{{Format: "text", Bytes: data}}, Now: func() int64 { return 1 },
	})
	if err == nil {
		t.Fatal("blob 行冲突应拒绝")
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM content"); n != 0 {
		t.Fatalf("冲突后 content 数=%d", n)
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM history"); n != 0 {
		t.Fatalf("冲突后 history 数=%d", n)
	}
	if _, err := os.Stat(filepath.Join(st.Root(), BlobDir, key+".bin")); err == nil {
		t.Fatal("冲突应在落盘前报错，不应写文件")
	}
}

func TestRecordRollbackLeavesBlobFileUnreferenced(t *testing.T) {
	st := openTextStore(t)
	data := bytes.Repeat([]byte("z"), 70000)
	key := sha256Hex(data)
	if _, err := st.DB().Exec(`CREATE TRIGGER block_history BEFORE INSERT ON history BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = st.DB().Exec("DROP TRIGGER block_history") }()

	_, err := st.Record(context.Background(), RecordInput{
		Entries: []RecordEntry{{Format: "text", Bytes: data}}, Now: func() int64 { return 1 },
	})
	if err == nil {
		t.Fatal("触发器应让写入失败")
	}
	if _, err := os.Stat(filepath.Join(st.Root(), BlobDir, key+".bin")); err != nil {
		t.Fatalf("失败后文件应留待对账：%v", err)
	}
	for _, table := range []string{"content", "content_part", "blob", "history"} {
		if n := countSQL(t, st, "SELECT COUNT(*) FROM "+table); n != 0 {
			t.Fatalf("回滚后 %s 数=%d", table, n)
		}
	}
}

const oldNodeBlobSynthScript = `const fs = require('node:fs');
const { createStoreCore } = require(process.argv[2]);
const root = process.argv[3];
const inputPath = process.argv[4];
const entries = JSON.parse(fs.readFileSync(inputPath, 'utf8'));
const store = createStoreCore({ root });
const recorded = [];
for (const e of entries) {
  const bytes = Buffer.from(e.hex, 'hex');
  const r = store.addEntry({ entries: [{ key: e.key, bytes }], source: e.source || '' });
  recorded.push({ id: r.id, key: r.key, duplicate: r.duplicate });
}
store.close();
fs.writeFileSync(inputPath + '.out.json', JSON.stringify(recorded));
`

type nodeBlobRecord struct {
	ID        int64  `json:"id"`
	Key       string `json:"key"`
	Duplicate bool   `json:"duplicate"`
}

func synthOldNodeBlobs(t *testing.T, root string, items []map[string]any) []nodeBlobRecord {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node 不可用，跳过旧 Node blob 对照")
	}
	worker, err := filepath.Abs(filepath.Join("..", "..", "..", "main", "clipboard-store-worker.cjs"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(worker); err != nil {
		t.Skipf("旧 worker 不存在：%v", err)
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "input.json")
	data, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, data, 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "synth.cjs")
	if err := os.WriteFile(script, []byte(oldNodeBlobSynthScript), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, script, worker, root, input).CombinedOutput(); err != nil {
		t.Fatalf("node 合成旧库失败：%v\n%s", err, out)
	}
	raw, err := os.ReadFile(input + ".out.json")
	if err != nil {
		t.Fatal(err)
	}
	var recs []nodeBlobRecord
	if err := json.Unmarshal(raw, &recs); err != nil {
		t.Fatal(err)
	}
	return recs
}

func TestContentOfReadsOldNodeBlob(t *testing.T) {
	root := t.TempDir()
	largeText := strings.Repeat("大", 40000)
	largeHex := hex.EncodeToString(clipboard.EncodeTextBytes(largeText))
	pngHex := hex.EncodeToString(testPNG(4, 5))
	recs := synthOldNodeBlobs(t, root, []map[string]any{
		{"key": "text", "hex": largeHex, "source": "旧库"},
		{"key": "png", "hex": pngHex, "source": "旧库"},
	})
	if len(recs) != 2 {
		t.Fatalf("Node 录制结果异常：%+v", recs)
	}

	st, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	largeRaw := clipboard.EncodeTextBytes(largeText)
	contentText, err := st.ContentOf(context.Background(), recs[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(contentText.Parts) != 1 || contentText.Parts[0].BlobKey != sha256Hex(largeRaw) || !bytes.Equal(contentText.Parts[0].Bytes, largeRaw) {
		t.Fatalf("旧库大文本 part 不符：%+v", contentText.Parts)
	}

	png := testPNG(4, 5)
	contentPNG, err := st.ContentOf(context.Background(), recs[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(contentPNG.Parts) != 1 || contentPNG.Parts[0].BlobKey != sha256Hex(png) || !bytes.Equal(contentPNG.Parts[0].Bytes, png) {
		t.Fatalf("旧库 PNG part 不符：%+v", contentPNG.Parts)
	}
}

func TestReopenFullReadBack(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	st, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	inline := clipboard.EncodeTextBytes("内联")
	large := clipboard.EncodeTextBytes(strings.Repeat("大", 40000))
	png := testPNG(6, 7)
	r1, err := st.Record(ctx, RecordInput{Entries: []RecordEntry{{Format: "text", Bytes: inline}}, Now: func() int64 { return 1 }})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := st.Record(ctx, RecordInput{Entries: []RecordEntry{{Format: "text", Bytes: large}}, Now: func() int64 { return 2 }})
	if err != nil {
		t.Fatal(err)
	}
	r3, err := st.Record(ctx, RecordInput{Entries: []RecordEntry{{Format: "png", Bytes: png}}, Now: func() int64 { return 3 }})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	c1, err := st2.ContentOf(ctx, r1.ID)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := st2.ContentOf(ctx, r2.ID)
	if err != nil {
		t.Fatal(err)
	}
	c3, err := st2.ContentOf(ctx, r3.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(c1.Parts) != 1 || !bytes.Equal(c1.Parts[0].Bytes, inline) || c1.Parts[0].BlobKey != "" {
		t.Fatalf("重开内联读回不符：%+v", c1.Parts)
	}
	if len(c2.Parts) != 1 || !bytes.Equal(c2.Parts[0].Bytes, large) || c2.Parts[0].BlobKey != sha256Hex(large) {
		t.Fatalf("重开大文本读回不符：%+v", c2.Parts)
	}
	if len(c3.Parts) != 1 || !bytes.Equal(c3.Parts[0].Bytes, png) || c3.Parts[0].BlobKey != sha256Hex(png) {
		t.Fatalf("重开 PNG 读回不符：%+v", c3.Parts)
	}
}

func TestRecordConcurrentSameKey(t *testing.T) {
	st := openTextStore(t)
	data := clipboard.EncodeTextBytes("并发同键")
	const n = 12
	type attempt struct {
		res RecordResult
		err error
	}
	attempts := make([]attempt, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			attempts[i].res, attempts[i].err = st.Record(context.Background(), RecordInput{
				Entries: []RecordEntry{{Format: "text", Bytes: data}}, Now: func() int64 { return int64(i + 1) },
			})
		}(i)
	}
	wg.Wait()
	ids := make(map[int64]bool)
	duplicates := 0
	for i := range attempts {
		if attempts[i].err != nil {
			t.Fatalf("并发录制 %d 失败：%v", i, attempts[i].err)
		}
		ids[attempts[i].res.ID] = true
		if attempts[i].res.Duplicate {
			duplicates++
		}
	}
	if len(ids) != 1 {
		t.Fatalf("同 key 应只有一个 history id：%v", ids)
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM content"); n != 1 {
		t.Fatalf("content 数=%d", n)
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM content_part"); n != 1 {
		t.Fatalf("content_part 数=%d", n)
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM history"); n != 1 {
		t.Fatalf("history 数=%d", n)
	}
	if duplicates != n-1 {
		t.Fatalf("重复数=%d, want %d", duplicates, n-1)
	}
}

func TestRecordQuotaTwoEntriesExceedTogether(t *testing.T) {
	st := openTextStore(t)
	first := bytes.Repeat([]byte("a"), 70000)
	second := bytes.Repeat([]byte("b"), 70000)
	if _, err := st.Record(context.Background(), RecordInput{
		Entries: []RecordEntry{{Format: "text", Bytes: first}}, QuotaLimit: 100000, Now: func() int64 { return 1 },
	}); err != nil {
		t.Fatalf("首条应接受：%v", err)
	}
	_, err := st.Record(context.Background(), RecordInput{
		Entries: []RecordEntry{{Format: "text", Bytes: second}}, QuotaLimit: 100000, Now: func() int64 { return 2 },
	})
	if err == nil {
		t.Fatal("各自可放但合计超配额应拒绝")
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM content"); n != 1 {
		t.Fatalf("拒绝后 content 数=%d", n)
	}
	if _, err := os.Stat(filepath.Join(st.Root(), BlobDir, sha256Hex(second)+".bin")); err == nil {
		t.Fatal("超配额不应写第二条文件")
	}
}

func TestRecordQuotaConcurrentOnlyOneFits(t *testing.T) {
	st := openTextStore(t)
	a := bytes.Repeat([]byte("a"), 70000)
	b := bytes.Repeat([]byte("b"), 70000)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, data := range [][]byte{a, b} {
		wg.Add(1)
		go func(i int, data []byte) {
			defer wg.Done()
			_, errs[i] = st.Record(context.Background(), RecordInput{
				Entries: []RecordEntry{{Format: "text", Bytes: data}}, QuotaLimit: 100000, Now: func() int64 { return int64(i + 1) },
			})
		}(i, data)
	}
	wg.Wait()
	success := 0
	for _, err := range errs {
		if err == nil {
			success++
		}
	}
	if success != 1 {
		t.Fatalf("并发下应只有一条成功，实际 %d", success)
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM content"); n != 1 {
		t.Fatalf("content 数=%d", n)
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM blob"); n != 1 {
		t.Fatalf("blob 数=%d", n)
	}
}

func seedContentRow(t *testing.T, st *Store, key, kind, format string, size int64, inline []byte, blobKey string) int64 {
	t.Helper()
	ctx := context.Background()
	if _, err := st.DB().ExecContext(ctx, "INSERT INTO content (key, kind, asset_hash, created_at) VALUES (?, ?, NULL, 1)", key, kind); err != nil {
		t.Fatal(err)
	}
	var inlineArg, blobArg any
	if inline != nil {
		inlineArg = inline
	}
	if blobKey != "" {
		blobArg = blobKey
	}
	if _, err := st.DB().ExecContext(ctx, "INSERT INTO content_part (content_key, format, size, inline_bytes, blob_key, paths) VALUES (?, ?, ?, ?, ?, NULL)", key, format, size, inlineArg, blobArg); err != nil {
		t.Fatal(err)
	}
	res, err := st.DB().ExecContext(ctx, "INSERT INTO history (content_key, kind, source, source_path, text, preview, files, width, height, thumb_hash, backup_hash, created_at, last_used_at) VALUES (?, ?, '', '', '', '', '[]', 0, 0, '', '', 1, 1)", key, kind)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestContentOfIgnoresBlobPath(t *testing.T) {
	st := openTextStore(t)
	data := bytes.Repeat([]byte("p"), 70000)
	ref, err := st.Blobs().Write(context.Background(), data)
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	fakePath := filepath.Join(outside, "evil.bin")
	if err := os.WriteFile(fakePath, []byte("evil"), 0o600); err != nil {
		t.Fatal(err)
	}
	const key = "k1"
	id := seedContentRow(t, st, key, "text", "text", int64(len(data)), nil, ref.Key)
	if _, err := st.DB().Exec("INSERT INTO blob (key, size, path) VALUES (?, ?, ?)", ref.Key, len(data), fakePath); err != nil {
		t.Fatal(err)
	}
	content, err := st.ContentOf(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(content.Parts) != 1 || content.Parts[0].BlobKey != ref.Key || !bytes.Equal(content.Parts[0].Bytes, data) {
		t.Fatalf("应忽略伪 path 按 key 读回：%+v", content.Parts)
	}
}

func TestContentOfRejectsCorruptInlineSize(t *testing.T) {
	st := openTextStore(t)
	const key = "k2"
	id := seedContentRow(t, st, key, "text", "text", 5, []byte("abc"), "")
	if _, err := st.ContentOf(context.Background(), id); err == nil {
		t.Fatal("内联长度与声明不符应报错")
	}
}

func TestContentOfRejectsOversizedInlineEvenWhenSizeMatches(t *testing.T) {
	st := openTextStore(t)
	oversize := bytes.Repeat([]byte{'x'}, InlineLimit+1)
	id := seedContentRow(t, st, "oversized-inline", "text", "text", int64(len(oversize)), oversize, "")
	if content, err := st.ContentOf(context.Background(), id); err == nil || len(content.Parts) != 0 {
		t.Fatalf("超限内联应报错且不返回部分内容：%v", err)
	}
}

func TestContentOfRejectsCorruptBlobSize(t *testing.T) {
	st := openTextStore(t)
	data := bytes.Repeat([]byte("q"), 70000)
	ref, err := st.Blobs().Write(context.Background(), data)
	if err != nil {
		t.Fatal(err)
	}

	const key = "k3"
	id := seedContentRow(t, st, key, "text", "text", int64(len(data)), nil, ref.Key)
	if _, err := st.DB().Exec("INSERT INTO blob (key, size, path) VALUES (?, ?, ?)", ref.Key, len(data)+1, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ContentOf(context.Background(), id); err == nil {
		t.Fatal("blob 行大小不符应报错")
	}

	data2 := bytes.Repeat([]byte("r"), 70000)
	ref2, err := st.Blobs().Write(context.Background(), data2)
	if err != nil {
		t.Fatal(err)
	}
	const key2 = "k4"
	id2 := seedContentRow(t, st, key2, "text", "text", int64(len(data2))+1, nil, ref2.Key)
	if _, err := st.DB().Exec("INSERT INTO blob (key, size, path) VALUES (?, ?, ?)", ref2.Key, len(data2), "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ContentOf(context.Background(), id2); err == nil {
		t.Fatal("part 声明大小不符应报错")
	}
}

type nodeContentPart struct {
	Format  string   `json:"format"`
	Size    int64    `json:"size"`
	Bytes   *string  `json:"bytes"`
	BlobKey *string  `json:"blobKey"`
	Paths   []string `json:"paths"`
}

type nodeContent struct {
	Key       string            `json:"key"`
	Kind      string            `json:"kind"`
	AssetHash *string           `json:"assetHash"`
	Parts     []nodeContentPart `json:"parts"`
}

type nodeListPage struct {
	Rows     []nodeRow `json:"rows"`
	Total    int64     `json:"total"`
	Page     int       `json:"page"`
	PageSize int       `json:"pageSize"`
	Pages    int       `json:"pages"`
	Offset   int       `json:"offset"`
}

type nodeEntrySynth struct {
	Recorded []nodeRecorded         `json:"recorded"`
	Listed   nodeListPage           `json:"listed"`
	Contents map[string]nodeContent `json:"contents"`
}

const oldNodeEntrySynthScript = `const fs = require('node:fs');
const { createStoreCore } = require(process.argv[2]);
const root = process.argv[3];
const inputPath = process.argv[4];
const items = JSON.parse(fs.readFileSync(inputPath, 'utf8'));
const store = createStoreCore({ root });
const recorded = [];
for (const e of items) {
  let entry;
  if (e.key === 'files') entry = { key: 'files', paths: e.paths };
  else if (e.hex !== undefined) entry = { key: e.key, bytes: Buffer.from(e.hex, 'hex') };
  else {
    let b = Buffer.from(e.text, 'utf16le');
    if (e.terminator !== false) b = Buffer.concat([b, Buffer.from([0, 0])]);
    entry = { key: e.key || 'text', bytes: b };
  }
  const r = store.addEntry({ entries: [entry], source: e.source || '', sourcePath: e.sourcePath || '' });
  recorded.push({ id: r.id, key: r.key, duplicate: r.duplicate });
}
const listed = store.list({});
const contents = {};
for (const r of recorded) {
  try {
    const c = store.contentOf(r.id);
    for (const part of c.parts) if (part.bytes) part.bytes = Buffer.from(part.bytes).toString('base64');
    contents[String(r.id)] = c;
  } catch (e) { contents[String(r.id)] = { error: String(e) }; }
}
store.close();
fs.writeFileSync(inputPath + '.out.json', JSON.stringify({ recorded, listed, contents }));
`

func synthOldNodeEntries(t *testing.T, root string, items []map[string]any) nodeEntrySynth {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node 不可用，跳过旧 Node 多格式对照")
	}
	worker, err := filepath.Abs(filepath.Join("..", "..", "..", "main", "clipboard-store-worker.cjs"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(worker); err != nil {
		t.Skipf("旧 worker 不存在：%v", err)
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "input.json")
	data, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, data, 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "synth.cjs")
	if err := os.WriteFile(script, []byte(oldNodeEntrySynthScript), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, script, worker, root, input).CombinedOutput(); err != nil {
		t.Fatalf("node 合成旧库失败：%v\n%s", err, out)
	}
	raw, err := os.ReadFile(input + ".out.json")
	if err != nil {
		t.Fatal(err)
	}
	var result nodeEntrySynth
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestRecordHTMLRTFFiles(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	html := []byte(`<p>hello <b>world</b></p>`)
	rtf := []byte(`{\rtf1\ansi Hello \par World}`)
	paths := []string{`C:\a.txt`, `D:\b.png`}

	rHTML, err := st.Record(ctx, RecordInput{Entries: []RecordEntry{{Format: "html", Bytes: html}}, Source: "网页", Now: func() int64 { return 1 }})
	if err != nil {
		t.Fatal(err)
	}
	rRTF, err := st.Record(ctx, RecordInput{Entries: []RecordEntry{{Format: "rtf", Bytes: rtf}}, Now: func() int64 { return 2 }})
	if err != nil {
		t.Fatal(err)
	}
	rFiles, err := st.Record(ctx, RecordInput{Entries: []RecordEntry{{Format: "files", Paths: paths}}, Source: "资源管理器", Now: func() int64 { return 3 }})
	if err != nil {
		t.Fatal(err)
	}

	var kindHTML, kindRTF, kindFiles string
	if err := st.DB().QueryRow("SELECT kind FROM content WHERE key = ?", rHTML.Key).Scan(&kindHTML); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow("SELECT kind FROM content WHERE key = ?", rRTF.Key).Scan(&kindRTF); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow("SELECT kind FROM content WHERE key = ?", rFiles.Key).Scan(&kindFiles); err != nil {
		t.Fatal(err)
	}
	if kindHTML != "text" || kindRTF != "text" || kindFiles != "files" {
		t.Fatalf("分类不符：html=%q rtf=%q files=%q", kindHTML, kindRTF, kindFiles)
	}

	var format string
	var size int
	var inline sql.Null[[]byte]
	var blobKey, pathsCol sql.NullString
	if err := st.DB().QueryRow("SELECT format, size, inline_bytes, blob_key, paths FROM content_part WHERE content_key = ?", rHTML.Key).Scan(&format, &size, &inline, &blobKey, &pathsCol); err != nil {
		t.Fatal(err)
	}
	if format != "html" || size != len(html) || !inline.Valid || !bytes.Equal(inline.V, html) || blobKey.Valid || pathsCol.Valid {
		t.Fatalf("html part 不符：format=%q inline=%v blob=%v paths=%v", format, inline.Valid, blobKey, pathsCol)
	}
	if err := st.DB().QueryRow("SELECT format, size, inline_bytes, blob_key, paths FROM content_part WHERE content_key = ?", rFiles.Key).Scan(&format, &size, &inline, &blobKey, &pathsCol); err != nil {
		t.Fatal(err)
	}
	if format != "files" || inline.Valid || blobKey.Valid || !pathsCol.Valid {
		t.Fatalf("files part 不符：format=%q inline=%v blob=%v paths=%v", format, inline.Valid, blobKey, pathsCol.Valid)
	}

	cHTML, err := st.ContentOf(ctx, rHTML.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(cHTML.Parts) != 1 || cHTML.Parts[0].Format != "html" || !bytes.Equal(cHTML.Parts[0].Bytes, html) {
		t.Fatalf("ContentOf html 不符：%+v", cHTML.Parts)
	}
	cRTF, err := st.ContentOf(ctx, rRTF.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(cRTF.Parts) != 1 || cRTF.Parts[0].Format != "rtf" || !bytes.Equal(cRTF.Parts[0].Bytes, rtf) {
		t.Fatalf("ContentOf rtf 不符：%+v", cRTF.Parts)
	}
	cFiles, err := st.ContentOf(ctx, rFiles.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(cFiles.Parts) != 1 || cFiles.Parts[0].Format != "files" || !reflect.DeepEqual(cFiles.Parts[0].Paths, paths) {
		t.Fatalf("ContentOf files 不符：%+v", cFiles.Parts)
	}

	var filesJSON string
	if err := st.DB().QueryRow("SELECT files FROM history WHERE id = ?", rFiles.ID).Scan(&filesJSON); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(parseFilesJSON(filesJSON), paths) {
		t.Fatalf("history.files 不符：%s", filesJSON)
	}
}

func TestRecordFilesLimits(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	if _, err := st.Record(ctx, RecordInput{Entries: []RecordEntry{{Format: "files", Paths: []string{`C:\a`, ""}}}}); err == nil {
		t.Fatal("空路径项应拒绝")
	}
	if _, err := st.Record(ctx, RecordInput{Entries: []RecordEntry{{Format: "files", Paths: []string{"C:\\a\x00b"}}}}); err == nil {
		t.Fatal("NUL 路径应拒绝")
	}
	many := make([]string, clipboard.MaxFileItems+1)
	for i := range many {
		many[i] = `C:\a`
	}
	if _, err := st.Record(ctx, RecordInput{Entries: []RecordEntry{{Format: "files", Paths: many}}}); err == nil {
		t.Fatal("超计数上限应拒绝")
	}
	long := strings.Repeat("a", clipboard.MaxFileChars+1)
	if _, err := st.Record(ctx, RecordInput{Entries: []RecordEntry{{Format: "files", Paths: []string{long}}}}); err == nil {
		t.Fatal("超字符总量上限应拒绝")
	}
	if n := countSQL(t, st, "SELECT COUNT(*) FROM content"); n != 0 {
		t.Fatalf("拒绝后 content 数=%d", n)
	}
}

func seedFilesPart(t *testing.T, st *Store, key string, size int64, paths any) int64 {
	t.Helper()
	ctx := context.Background()
	if _, err := st.DB().ExecContext(ctx, "INSERT INTO content (key, kind, asset_hash, created_at) VALUES (?, 'files', NULL, 1)", key); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, "INSERT INTO content_part (content_key, format, size, inline_bytes, blob_key, paths) VALUES (?, 'files', ?, NULL, NULL, ?)", key, size, paths); err != nil {
		t.Fatal(err)
	}
	res, err := st.DB().ExecContext(ctx, "INSERT INTO history (content_key, kind, source, source_path, text, preview, files, width, height, thumb_hash, backup_hash, created_at, last_used_at) VALUES (?, 'files', '', '', '', '', '[]', 0, 0, '', '', 1, 1)", key)
	if err != nil {
		t.Fatal(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestRecordAndContentRejectMismatchedPathFormat(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	if _, err := st.Record(ctx, RecordInput{Entries: []RecordEntry{{Format: "html", Paths: []string{"foo.txt"}}}}); err == nil {
		t.Fatal("HTML 不能悄悄归一成文件格式")
	}
	id := seedFilesPart(t, st, "wrong-format", 8, `["foo.txt"]`)
	if _, err := st.DB().Exec("UPDATE content_part SET format = 'text' WHERE content_key = ?", "wrong-format"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ContentOf(ctx, id); err == nil {
		t.Fatal("文本记录不能持有文件路径负载")
	}
}

func TestContentOfLegalFiles(t *testing.T) {
	st := openTextStore(t)
	paths := []string{`C:\a.txt`, `D:\b.png`}
	var chars int64
	for _, item := range paths {
		chars += int64(utf8.RuneCountInString(item) + 1)
	}
	encoded, err := json.Marshal(paths)
	if err != nil {
		t.Fatal(err)
	}
	id := seedFilesPart(t, st, "legal", chars, string(encoded))
	content, err := st.ContentOf(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if len(content.Parts) != 1 || content.Parts[0].Format != "files" || !reflect.DeepEqual(content.Parts[0].Paths, paths) {
		t.Fatalf("合法 files 读回不符：%+v", content.Parts)
	}
	if content.Kind != "files" {
		t.Fatalf("kind=%q", content.Kind)
	}
}

func TestContentOfRejectsCorruptFiles(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()

	tooMany := "[" + strings.Repeat(`"a",`, clipboard.MaxFileItems) + `"a"]`
	longJSON := strings.Repeat("a", filesJSONInlineLimit+1)

	cases := []struct {
		name  string
		size  int64
		paths any
	}{
		{"坏 JSON", 10, "{not json"},
		{"null", 10, "null"},
		{"空列表", 10, "[]"},
		{"空项", 10, `["C:\a",""]`},
		{"NUL 项", 10, `["C:\a` + "\\u0000" + `b"]`},
		{"计数上限", 10, tooMany},
		{"长度不符", 100, `["C:\a.txt"]`},
		{"超内联上限", 10, longJSON},
	}
	for i, tc := range cases {
		key := "bad" + strconv.Itoa(i)
		id := seedFilesPart(t, st, key, tc.size, tc.paths)
		if _, err := st.ContentOf(ctx, id); err == nil {
			t.Fatalf("%s 应报错", tc.name)
		}
	}

	// 与内联互斥
	id := seedFilesPart(t, st, "mutexInline", 9, `["C:\a.txt"]`)
	if _, err := st.DB().Exec("UPDATE content_part SET inline_bytes = x'616263' WHERE content_key = ?", "mutexInline"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ContentOf(ctx, id); err == nil {
		t.Fatal("paths 与内联互斥应报错")
	}

	// 与 blob 互斥
	id = seedFilesPart(t, st, "mutexBlob", 9, `["C:\a.txt"]`)
	if _, err := st.DB().Exec("UPDATE content_part SET blob_key = ? WHERE content_key = ?", strings.Repeat("a", 64), "mutexBlob"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ContentOf(ctx, id); err == nil {
		t.Fatal("paths 与 blob 互斥应报错")
	}
}

func nodePartBlobKey(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func nodePartBytes(t *testing.T, p *string) []byte {
	t.Helper()
	if p == nil {
		return nil
	}
	data, err := base64.StdEncoding.DecodeString(*p)
	if err != nil {
		t.Fatalf("base64 解码失败：%v", err)
	}
	return data
}

func assertNodeContentMatches(t *testing.T, got Content, want nodeContent) {
	t.Helper()
	if got.Key != want.Key || got.Kind != want.Kind {
		t.Fatalf("元数据不符 got=%+v want=%+v", got, want)
	}
	if len(got.Parts) != len(want.Parts) {
		t.Fatalf("部分数不符 got=%d want=%d", len(got.Parts), len(want.Parts))
	}
	for i := range want.Parts {
		gp, wp := got.Parts[i], want.Parts[i]
		if gp.Format != wp.Format || gp.Size != wp.Size || gp.BlobKey != nodePartBlobKey(wp.BlobKey) {
			t.Fatalf("部分 %d 头部不符 got=%+v want=%+v", i, gp, wp)
		}
		if !reflect.DeepEqual(gp.Paths, wp.Paths) {
			t.Fatalf("部分 %d 路径不符 got=%v want=%v", i, gp.Paths, wp.Paths)
		}
		if !bytes.Equal(gp.Bytes, nodePartBytes(t, wp.Bytes)) {
			t.Fatalf("部分 %d 字节不符", i)
		}
	}
}

func TestRecordFormatsMatchOldNode(t *testing.T) {
	root := t.TempDir()
	text := "hello world"
	html := `<p>hello <b>world</b></p>`
	rtf := `{\rtf1\ansi Hello \par World}`
	paths := []string{`C:\a.txt`, `D:\b.png`}
	items := []map[string]any{
		{"key": "text", "text": text, "source": "对照"},
		{"key": "html", "hex": hex.EncodeToString([]byte(html)), "source": "对照"},
		{"key": "rtf", "hex": hex.EncodeToString([]byte(rtf)), "source": "对照"},
		{"key": "files", "paths": paths, "source": "对照"},
	}
	synth := synthOldNodeEntries(t, root, items)
	if len(synth.Recorded) != 4 {
		t.Fatalf("Node 录制结果异常：%+v", synth.Recorded)
	}

	// 方向一：Node 合成旧库 → Go 读回。
	st, err := Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	list, err := st.ListTextHistory(context.Background(), ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if list.Total != 4 || len(list.Rows) != 4 {
		t.Fatalf("列表不符：%+v", list)
	}
	byID := make(map[int64]HistoryRow)
	for _, row := range list.Rows {
		byID[row.ID] = row
	}
	for _, want := range synth.Listed.Rows {
		got, ok := byID[want.ID]
		if !ok {
			t.Fatalf("缺少 id=%d", want.ID)
		}
		if got.Kind != want.Kind || got.Text != want.Text || got.Preview != want.Preview || !reflect.DeepEqual(got.Files, want.Files) {
			t.Fatalf("id=%d 列表不符 got=%+v want=%+v", want.ID, got, want)
		}
	}
	for key, want := range synth.Contents {
		id, err := strconv.ParseInt(key, 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		got, err := st.ContentOf(context.Background(), id)
		if err != nil {
			t.Fatalf("ContentOf %s 失败：%v", key, err)
		}
		assertNodeContentMatches(t, got, want)
	}

	// 方向二：Go 录制 → 与 Node 的 key/分类/摘要/路径/字节对照。
	st2 := openTextStore(t)
	entries := []RecordEntry{
		{Format: "text", Bytes: clipboard.EncodeTextBytes(text)},
		{Format: "html", Bytes: []byte(html)},
		{Format: "rtf", Bytes: []byte(rtf)},
		{Format: "files", Paths: paths},
	}
	for i, entry := range entries {
		res, err := st2.Record(context.Background(), RecordInput{Entries: []RecordEntry{entry}, Source: "对照", Now: func() int64 { return int64(i + 1) }})
		if err != nil {
			t.Fatal(err)
		}
		if res.Key != synth.Recorded[i].Key {
			t.Fatalf("第 %d 条去重键不符：got %s want %s", i, res.Key, synth.Recorded[i].Key)
		}
		content, err := st2.ContentOf(context.Background(), res.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := synth.Contents[strconv.FormatInt(synth.Recorded[i].ID, 10)]
		assertNodeContentMatches(t, content, want)
	}
}
