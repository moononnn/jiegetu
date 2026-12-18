package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"goapp/internal/clipboard"
)

type historySnapshot struct {
	ContentKey, Kind, Text, Preview, Note      string
	Favorite, Pinned, Created, LastUsed, Panel int64
}

func snapshotHistory(t *testing.T, st *Store, id int64) historySnapshot {
	t.Helper()
	var s historySnapshot
	err := st.DB().QueryRow(`SELECT content_key, kind, text, preview, note, favorite, pinned, created_at, last_used_at, panel_order
		FROM history WHERE id = ?`, id).
		Scan(&s.ContentKey, &s.Kind, &s.Text, &s.Preview, &s.Note, &s.Favorite, &s.Pinned, &s.Created, &s.LastUsed, &s.Panel)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSetTextBasicAndPreserveMeta(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	r := recordText(t, st, "原文", 100)
	if err := st.SetNote(ctx, r.ID, "备注"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetTags(ctx, r.ID, []string{"标签"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetFavorite(ctx, r.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetPinned(ctx, r.ID, true); err != nil {
		t.Fatal(err)
	}
	before := snapshotHistory(t, st, r.ID)

	if err := st.SetText(ctx, r.ID, "新文"); err != nil {
		t.Fatal(err)
	}
	after := snapshotHistory(t, st, r.ID)
	if after.ContentKey == before.ContentKey {
		t.Fatal("应换新内容键")
	}
	if after.Kind != "text" || after.Text != "新文" || after.Preview != "新文" {
		t.Fatalf("文本未更新：%+v", after)
	}
	if after.Note != "备注" || after.Favorite != 1 || after.Pinned != 1 ||
		after.Created != before.Created || after.LastUsed != before.LastUsed || after.Panel != before.Panel {
		t.Fatalf("备注/标签/收藏/时间/墙位应保留：before=%+v after=%+v", before, after)
	}
	var n int
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM content WHERE key = ?", before.ContentKey).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("旧 content 应清理")
	}
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM content_part WHERE content_key = ?", before.ContentKey).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("旧 content_part 应清理")
	}
	row := listByID(t, st, r.ID)
	if !reflect.DeepEqual(row.Tags, []string{"标签"}) {
		t.Fatalf("标签应保留：%v", row.Tags)
	}
}

func TestSetTextNoOp(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	r := recordText(t, st, "不变", 100)
	before := snapshotHistory(t, st, r.ID)
	var contentCount int
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM content").Scan(&contentCount); err != nil {
		t.Fatal(err)
	}
	if err := st.SetText(ctx, r.ID, "不变"); err != nil {
		t.Fatal(err)
	}
	after := snapshotHistory(t, st, r.ID)
	if after.ContentKey != before.ContentKey || after.Text != before.Text {
		t.Fatalf("同值同 kind 应无操作：before=%+v after=%+v", before, after)
	}
	var afterCount int
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM content").Scan(&afterCount); err != nil {
		t.Fatal(err)
	}
	if afterCount != contentCount {
		t.Fatal("无操作不应新建 content")
	}
}

func TestSetTextKindChange(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	r := recordText(t, st, "plain", 100)
	if err := st.SetText(ctx, r.ID, "https://example.com/a"); err != nil {
		t.Fatal(err)
	}
	if got := snapshotHistory(t, st, r.ID).Kind; got != "link" {
		t.Fatalf("改成链接后 kind=%q", got)
	}
	r2 := recordText(t, st, "https://example.com/b", 200)
	if err := st.SetText(ctx, r2.ID, "plain now"); err != nil {
		t.Fatal(err)
	}
	if got := snapshotHistory(t, st, r2.ID).Kind; got != "text" {
		t.Fatalf("链接改成文本后 kind=%q", got)
	}
}

func TestSetTextLargeBlob(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	r := recordText(t, st, "短", 100)
	big := strings.Repeat("大", 40000)
	raw := clipboard.EncodeTextBytes(big)
	if err := st.SetText(ctx, r.ID, big); err != nil {
		t.Fatal(err)
	}
	var blobKey sql.NullString
	var inline sql.Null[[]byte]
	if err := st.DB().QueryRow(`SELECT p.blob_key, p.inline_bytes FROM content_part p
		JOIN history h ON h.content_key = p.content_key WHERE h.id = ?`, r.ID).Scan(&blobKey, &inline); err != nil {
		t.Fatal(err)
	}
	if !blobKey.Valid || blobKey.String != sha256Hex(raw) || inline.Valid {
		t.Fatalf("长文应落 blob：blobKey=%v inline=%v", blobKey, inline.Valid)
	}
	var size int64
	if err := st.DB().QueryRow("SELECT size FROM blob WHERE key = ?", blobKey.String).Scan(&size); err != nil {
		t.Fatal(err)
	}
	if size != int64(len(raw)) {
		t.Fatalf("blob 行大小不符：%d", size)
	}
	content, err := st.ContentOf(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(content.Parts) != 1 || content.Parts[0].BlobKey != sha256Hex(raw) || !bytes.Equal(content.Parts[0].Bytes, raw) {
		t.Fatalf("长文读回不符：%+v", content.Parts)
	}
}

func TestSetTextSharedContent(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	r := recordText(t, st, "共享", 100)
	var contentKey string
	if err := st.DB().QueryRow("SELECT content_key FROM history WHERE id = ?", r.ID).Scan(&contentKey); err != nil {
		t.Fatal(err)
	}
	res, err := st.DB().Exec(`INSERT INTO history (content_key, kind, source, source_path, text, preview, files, width, height, thumb_hash, backup_hash, created_at, last_used_at)
		VALUES (?, 'text', '', '', '共享', '共享', '[]', 0, 0, '', '', 200, 200)`, contentKey)
	if err != nil {
		t.Fatal(err)
	}
	otherID, err := res.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}

	if err := st.SetText(ctx, r.ID, "改一"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM content WHERE key = ?", contentKey).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("共享时不应清理旧 content")
	}
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM content_part WHERE content_key = ?", contentKey).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n == 0 {
		t.Fatal("共享时不应清理旧 content_part")
	}

	if err := st.SetText(ctx, otherID, "改二"); err != nil {
		t.Fatal(err)
	}
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM content WHERE key = ?", contentKey).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("最后一条引用改走后应清理旧 content")
	}
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM content_part WHERE content_key = ?", contentKey).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("最后一条引用改走后应清理旧 content_part")
	}
}
func TestSetTextRejectsBadInput(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	r := recordText(t, st, "原文", 100)
	pngRes, err := st.Record(ctx, RecordInput{Entries: []RecordEntry{{Format: "png", Bytes: testPNG(1, 1)}}, Now: func() int64 { return 200 }})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetText(ctx, pngRes.ID, "x"); err == nil {
		t.Fatal("图片记录应拒绝")
	}
	if err := st.SetText(ctx, r.ID, "   "); err == nil {
		t.Fatal("纯空白应拒绝")
	}
	if err := st.SetText(ctx, 0, "x"); err == nil {
		t.Fatal("id=0 应拒绝")
	}
	if err := st.SetText(ctx, 9999, "x"); err == nil {
		t.Fatal("不存在 ID 应拒绝")
	}

	exact := strings.Repeat("a", (editTextMaxBytes-2)/2)
	if err := st.SetText(ctx, r.ID, exact); err != nil {
		t.Fatalf("恰好上限应接受：%v", err)
	}
	over := strings.Repeat("a", (editTextMaxBytes-2)/2+1)
	if err := st.SetText(ctx, r.ID, over); err == nil {
		t.Fatal("超上限应拒绝")
	}
	if got := snapshotHistory(t, st, r.ID).Text; got != exact {
		t.Fatalf("失败/拒绝后历史被改：len=%d", len(got))
	}
}

func TestSetTextRollback(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	r := recordText(t, st, "回滚", 100)
	before := snapshotHistory(t, st, r.ID)
	var contentCount int
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM content").Scan(&contentCount); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`CREATE TRIGGER block_content BEFORE INSERT ON content BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = st.DB().Exec("DROP TRIGGER block_content") }()

	if err := st.SetText(ctx, r.ID, "新"); err == nil {
		t.Fatal("触发器应让 SetText 失败")
	}
	after := snapshotHistory(t, st, r.ID)
	if after.ContentKey != before.ContentKey || after.Text != before.Text {
		t.Fatalf("失败后历史被改：before=%+v after=%+v", before, after)
	}
	var afterCount int
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM content").Scan(&afterCount); err != nil {
		t.Fatal(err)
	}
	if afterCount != contentCount {
		t.Fatalf("失败后 content 数变化：%d -> %d", contentCount, afterCount)
	}
}

func TestSetTextReopen(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	st, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	r := recordText(t, st, "原文", 100)
	if err := st.SetText(ctx, r.ID, "新文"); err != nil {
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
	row := listByID(t, st2, r.ID)
	if row.Text != "新文" || row.Preview != "新文" || row.Kind != "text" {
		t.Fatalf("重开后未读回：%+v", row)
	}
	content, err := st2.ContentOf(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(content.Parts) != 1 || !bytes.Equal(content.Parts[0].Bytes, clipboard.EncodeTextBytes("新文")) {
		t.Fatalf("重开后内容不符：%+v", content.Parts)
	}
}

type nodeSetTextGet struct {
	Kind    string `json:"kind"`
	Text    string `json:"text"`
	Preview string `json:"preview"`
}

type nodeSetTextOut struct {
	ID      int64          `json:"id"`
	Key     string         `json:"key"`
	Get     nodeSetTextGet `json:"get"`
	Content nodeContent    `json:"content"`
}

const nodeSetTextScript = `const fs = require('node:fs');
const { createStoreCore } = require(process.argv[2]);
const root = process.argv[3];
const mode = process.argv[4];
const inputPath = process.argv[5];
const input = JSON.parse(fs.readFileSync(inputPath, 'utf8'));
const store = createStoreCore({ root });
function conv(c) { for (const p of c.parts) if (p.bytes) p.bytes = Buffer.from(p.bytes).toString('base64'); return c; }
let out;
if (mode === 'edit') {
  const r = store.addEntry({ entries: [{ key: 'text', bytes: Buffer.from(input.original, 'utf16le') }], source: '对照' });
  store.setText(r.id, input.edited);
  out = { id: r.id, key: r.key, get: store.get(r.id), content: conv(store.contentOf(r.id)) };
} else {
  out = { get: store.get(input.id), content: conv(store.contentOf(input.id)) };
}
store.close();
fs.writeFileSync(inputPath + '.out.json', JSON.stringify(out));
`

func runNodeSetText(t *testing.T, root, mode string, input map[string]any) nodeSetTextOut {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node 不可用，跳过 setText 对照")
	}
	worker, err := filepath.Abs(filepath.Join("..", "..", "..", "main", "clipboard-store-worker.cjs"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(worker); err != nil {
		t.Skipf("旧 worker 不存在：%v", err)
	}
	dir := t.TempDir()
	inputPath := filepath.Join(dir, "input.json")
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inputPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "synth.cjs")
	if err := os.WriteFile(script, []byte(nodeSetTextScript), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, script, worker, root, mode, inputPath).CombinedOutput(); err != nil {
		t.Fatalf("node 失败：%v\n%s", err, out)
	}
	raw, err := os.ReadFile(inputPath + ".out.json")
	if err != nil {
		t.Fatal(err)
	}
	var result nodeSetTextOut
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestSetTextMatchesOldNode(t *testing.T) {
	ctx := context.Background()

	// 方向 A：Node 录制并 setText，Go 读回。
	rootA := t.TempDir()
	outA := runNodeSetText(t, rootA, "edit", map[string]any{"original": "原文", "edited": "改后"})
	stA, err := Open(ctx, rootA)
	if err != nil {
		t.Fatal(err)
	}
	rowA := listByID(t, stA, outA.ID)
	if rowA.Kind != outA.Get.Kind || rowA.Text != outA.Get.Text || rowA.Preview != outA.Get.Preview {
		t.Fatalf("Node setText 后 Go 读不符：got=%+v want=%+v", rowA, outA.Get)
	}
	contentA, err := stA.ContentOf(ctx, outA.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertNodeContentMatches(t, contentA, outA.Content)
	_ = stA.Close()

	// 方向 B：Go 录制并 SetText，Node 读回。
	rootB := t.TempDir()
	stB, err := Open(ctx, rootB)
	if err != nil {
		t.Fatal(err)
	}
	r := recordText(t, stB, "原文", 100)
	if err := stB.SetText(ctx, r.ID, "改后"); err != nil {
		t.Fatal(err)
	}
	outB := runNodeSetText(t, rootB, "read", map[string]any{"id": r.ID})
	if outB.Get.Kind != "text" || outB.Get.Text != "改后" || outB.Get.Preview != "改后" {
		t.Fatalf("Go SetText 后 Node 读不符：%+v", outB.Get)
	}
	_ = stB.Close()
}
