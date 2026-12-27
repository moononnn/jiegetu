package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"goapp/internal/clipboard"
)

// maintNodeScript 在旧 worker 里重放同一组条目与操作，并导出最终库状态。
// 条目与操作是数据驱动的，Go 侧用同一份 JSON 重放，便于逐字段对拍。
const maintNodeScript = `'use strict';
const fs = require('node:fs');
const path = require('path');
const crypto = require('node:crypto');
const { DatabaseSync } = require('node:sqlite');
const { createStoreCore } = require(process.argv[2]);
const root = process.argv[3];
const inputPath = process.argv[4];
const input = JSON.parse(fs.readFileSync(inputPath, 'utf8'));
let clock = Number(input.now) || 0;
const store = createStoreCore({ root, now: () => clock });
function textBytes(text, terminator) {
  let bytes = Buffer.from(String(text), 'utf16le');
  if (terminator !== false) bytes = Buffer.concat([bytes, Buffer.from([0, 0])]);
  return bytes;
}
const results = [];
const layoutMap = new Map();
function record(name, ok, extra) {
  const item = { op: name, ok: ok };
  if (extra) Object.assign(item, extra);
  results.push(item);
}
for (const e of input.entries || []) {
  clock += Number(e.advance) || 0;
  let entries;
  if (e.format === 'png') entries = [{ key: 'png', bytes: Buffer.from(e.bytesBase64 || '', 'base64') }];
  else if (e.format === 'files') entries = [{ key: 'files', paths: e.paths || [] }];
  else entries = [{ key: 'text', bytes: textBytes(e.text || '', e.terminator) }];
  const r = store.addEntry({ entries, source: e.source || '', sourcePath: e.sourcePath || '' });
  if (Array.isArray(e.tags)) store.setTags(r.id, e.tags);
  if (typeof e.note === 'string' && e.note) store.setNote(r.id, e.note);
  if (e.favorite === true) store.setFavorite(r.id, true);
  if (e.pinned === true) store.setPinned(r.id, true);
}
for (const op of input.ops || []) {
  try {
    if (op.op === 'setText') {
      store.setText(op.id, op.text);
      record('setText', true);
    } else if (op.op === 'delete') {
      store.removeHistory(op.id);
      record('delete', true);
    } else if (op.op === 'cleanup') {
      const r = store.cleanup({
        retentionDays: op.retentionDays,
        maxHistoryItems: op.maxHistoryItems,
        maxStorageBytes: op.maxStorageBytes,
        dryRun: !!op.dryRun,
      });
      record('cleanup', true, { removed: r.removed, ids: r.ids, freedBytes: r.freedBytes, bytes: r.bytes, orphans: r.orphans });
    } else if (op.op === 'layout') {
      store.applyLayout(op.items);
      record('layout', true);
    } else if (op.op === 'setPanel') {
      const r = store.setPanel(op.id, !!op.value);
      record('setPanel', true, { changed: r.changed, panelOrder: r.row ? r.row.panelOrder : 0 });
    } else if (op.op === 'clearPanel') {
      const r = store.setPanel(op.id, false);
      record('clearPanel', true, { changed: r.changed, panelOrder: r.row ? r.row.panelOrder : 0 });
    } else if (op.op === 'readBlob') {
      try {
        const data = store.readBlob(op.hash);
        record('readBlob', true, { size: data.length, sha256: crypto.createHash('sha256').update(data).digest('hex') });
      } catch (e) {
        record('readBlob', false, { code: e.code || '' });
      }
    } else if (op.op === 'setPanelOrder') {
      const next = new Map(layoutMap);
      next.set(Number(op.id), Number(op.order));
      const items = [...next.entries()].map(([id, order]) => ({ id, order }));
      store.applyLayout(items);
      layoutMap.clear();
      for (const it of items) layoutMap.set(it.id, it.order);
      record('setPanelOrder', true, { panelOrder: Number(op.order) });
    } else if (op.op === 'clearPanelOrder') {
      const next = new Map(layoutMap);
      next.delete(Number(op.id));
      const items = [...next.entries()].map(([id, order]) => ({ id, order }));
      store.applyLayout(items);
      layoutMap.clear();
      for (const it of items) layoutMap.set(it.id, it.order);
      record('clearPanelOrder', true);
    } else if (op.op === 'stats') {
      record('stats', true, { stats: store.stats() });
    } else if (op.op === 'sources') {
      record('sources', true, { sources: store.sources() });
    } else if (op.op === 'panel') {
      record('panel', true, { rows: store.panelRows().map(r => ({ id: r.id, panelOrder: r.panelOrder })) });
    } else {
      throw new Error('unknown op ' + op.op);
    }
  } catch (e) {
    record(op.op, false, { code: e.code || '', message: e.message });
  }
}
store.close();
const db = new DatabaseSync(path.join(root, 'clipboard.sqlite'));
const rows = db.prepare('SELECT id, content_key, kind, favorite, pinned, panel_order, created_at, last_used_at, source, text, asset_hash FROM history ORDER BY id').all();
const content = db.prepare('SELECT key, kind FROM content ORDER BY key').all();
const parts = db.prepare('SELECT content_key, format, size, blob_key FROM content_part ORDER BY content_key, format').all();
const blobs = db.prepare('SELECT key, size FROM blob ORDER BY key').all();
db.close();
fs.writeFileSync(inputPath + '.out.json', JSON.stringify({ results, rows, content, parts, blobs }));
`

// maintInput 是对拍输入：条目与操作。
type maintInput struct {
	Now     int64             `json:"now"`
	Entries []maintEntryInput `json:"entries"`
	Ops     []maintOpInput    `json:"ops"`
}

type maintEntryInput struct {
	Format      string   `json:"format"`
	Text        string   `json:"text"`
	Terminator  *bool    `json:"terminator"`
	BytesBase64 string   `json:"bytesBase64"`
	Paths       []string `json:"paths"`
	Source      string   `json:"source"`
	SourcePath  string   `json:"sourcePath"`
	Advance     int64    `json:"advance"`
	Tags        []string `json:"tags"`
	Note        string   `json:"note"`
	Favorite    bool     `json:"favorite"`
	Pinned      bool     `json:"pinned"`
}

type maintOpInput struct {
	Op              string      `json:"op"`
	ID              int64       `json:"id"`
	Text            string      `json:"text"`
	Value           bool        `json:"value"`
	RetentionDays   int         `json:"retentionDays"`
	MaxHistoryItems int         `json:"maxHistoryItems"`
	MaxStorageBytes int64       `json:"maxStorageBytes"`
	DryRun          bool        `json:"dryRun"`
	Items           []maintItem `json:"items"`
	Hash            string      `json:"hash"`
	Order           int         `json:"order"`
}

type maintItem struct {
	ID    int64 `json:"id"`
	Order int   `json:"order"`
}

// maintState 是导出的最终库状态与操作结果，Go 与 Node 两侧同构。
type maintState struct {
	Results []map[string]any `json:"results"`
	Rows    []map[string]any `json:"rows"`
	Content []map[string]any `json:"content"`
	Parts   []map[string]any `json:"parts"`
	Blobs   []map[string]any `json:"blobs"`
}

func runMaintNode(t *testing.T, root string, in maintInput) maintState {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node 不可用，跳过旧 Node 对照")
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
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inputPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "maint.cjs")
	if err := os.WriteFile(script, []byte(maintNodeScript), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, script, worker, root, inputPath).CombinedOutput(); err != nil {
		t.Fatalf("node 重放失败：%v\n%s", err, out)
	}
	raw, err := os.ReadFile(inputPath + ".out.json")
	if err != nil {
		t.Fatal(err)
	}
	var state maintState
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	return state
}

func runMaintGo(t *testing.T, root string, in maintInput) maintState {
	t.Helper()
	ctx := context.Background()
	st, err := Open(ctx, root)
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}
	defer func() { _ = st.Close() }()
	clock := in.Now
	st.now = func() int64 { return clock }

	for _, e := range in.Entries {
		clock += e.Advance
		var entries []RecordEntry
		switch e.Format {
		case "png":
			data, err := base64.StdEncoding.DecodeString(e.BytesBase64)
			if err != nil {
				t.Fatalf("解码 png 失败：%v", err)
			}
			entries = []RecordEntry{{Format: "png", Bytes: data}}
		case "files":
			entries = []RecordEntry{{Format: "files", Paths: e.Paths}}
		default:
			entries = []RecordEntry{{Format: "text", Bytes: clipboard.EncodeTextBytes(e.Text)}}
		}
		res, err := st.Record(ctx, RecordInput{
			Entries:    entries,
			Source:     e.Source,
			SourcePath: e.SourcePath,
			Now:        func() int64 { return clock },
		})
		if err != nil {
			t.Fatalf("Record 失败：%v", err)
		}
		if len(e.Tags) > 0 {
			if err := st.SetTags(ctx, res.ID, e.Tags); err != nil {
				t.Fatalf("SetTags 失败：%v", err)
			}
		}
		if e.Note != "" {
			if err := st.SetNote(ctx, res.ID, e.Note); err != nil {
				t.Fatalf("SetNote 失败：%v", err)
			}
		}
		if e.Favorite {
			if err := st.SetFavorite(ctx, res.ID, true); err != nil {
				t.Fatalf("SetFavorite 失败：%v", err)
			}
		}
		if e.Pinned {
			if err := st.SetPinned(ctx, res.ID, true); err != nil {
				t.Fatalf("SetPinned 失败：%v", err)
			}
		}
	}

	results := make([]map[string]any, 0, len(in.Ops))
	for _, op := range in.Ops {
		item := map[string]any{"op": op.Op}
		var opErr error
		switch op.Op {
		case "setText":
			opErr = st.SetText(ctx, op.ID, op.Text)
		case "delete":
			opErr = st.Delete(ctx, op.ID)
		case "cleanup":
			var r CleanupResult
			r, opErr = st.Cleanup(ctx, CleanupLimits{
				RetentionDays:   op.RetentionDays,
				MaxHistoryItems: op.MaxHistoryItems,
				MaxStorageBytes: op.MaxStorageBytes,
				DryRun:          op.DryRun,
			})
			if opErr == nil {
				if !op.DryRun {
					item["removed"] = r.Removed
				}
				item["ids"] = r.IDs
				item["freedBytes"] = r.FreedBytes
				item["bytes"] = r.Bytes
				item["orphans"] = r.Orphans
			}
		case "layout":
			opErr = maintApplyLayout(ctx, st, op.Items)
		case "setPanel":
			var changed bool
			var order int
			if op.Value {
				changed, order, opErr = maintSetPanelAuto(ctx, st, op.ID)
			} else {
				changed, order, opErr = maintClearPanel(ctx, st, op.ID)
			}
			if opErr == nil {
				item["changed"] = changed
				item["panelOrder"] = order
			}
		case "clearPanel":
			var changed bool
			var order int
			changed, order, opErr = maintClearPanel(ctx, st, op.ID)
			if opErr == nil {
				item["changed"] = changed
				item["panelOrder"] = order
			}
		case "readBlob":
			var data []byte
			data, opErr = st.ReadBlob(ctx, op.Hash)
			if opErr == nil {
				item["size"] = len(data)
				item["sha256"] = sha256Hex(data)
			}
		case "stats":
			var r StatsResult
			r, opErr = st.Stats(ctx)
			if opErr == nil {
				item["stats"] = map[string]any{
					"history":  r.Total,
					"contents": r.Contents,
					"blobs":    r.Blobs,
					"dbBytes":  r.DBBytes,
					"groups":   r.Groups,
					"pins":     0,
				}
			}
		case "sources":
			var list []SourceCount
			list, opErr = st.Sources(ctx)
			if opErr == nil {
				out := make([]map[string]any, 0, len(list))
				for _, entry := range list {
					out = append(out, map[string]any{"source": entry.Source, "count": entry.Count})
				}
				item["sources"] = out
			}
		case "panel":
			var rows []HistoryRow
			rows, opErr = st.PanelOrdered(ctx)
			if opErr == nil {
				out := make([]map[string]any, 0, len(rows))
				for _, row := range rows {
					out = append(out, map[string]any{"id": row.ID, "panelOrder": row.PanelOrder})
				}
				item["rows"] = out
			}
		case "setPanelOrder":
			opErr = st.SetPanelOrder(ctx, op.ID, op.Order)
			if opErr == nil {
				item["panelOrder"] = op.Order
			}
		case "clearPanelOrder":
			opErr = st.ClearPanelOrder(ctx, op.ID)
		default:
			opErr = errors.New("未知操作")
		}
		if opErr != nil {
			item["ok"] = false
			item["message"] = opErr.Error()
		} else {
			item["ok"] = true
		}
		results = append(results, item)
	}

	return maintState{
		Results: results,
		Rows:    maintDumpRows(t, st),
		Content: maintDumpContent(t, st),
		Parts:   maintDumpParts(t, st),
		Blobs:   maintDumpBlobs(t, st),
	}
}

func maintSetPanelAuto(ctx context.Context, st *Store, id int64) (bool, int, error) {
	row, err := st.historyRow(ctx, id)
	if err != nil {
		return false, 0, err
	}
	if row.PanelOrder > 0 {
		return false, int(row.PanelOrder), nil
	}
	if _, ok := clipboard.PanelKindOf(clipboard.PanelRow{Kind: row.Kind, Files: row.Files, Text: row.Text}); !ok {
		return false, 0, errors.New("store: 这条贴不上便签墙")
	}
	used := map[int]bool{}
	rows, err := st.DB().QueryContext(ctx, "SELECT panel_order FROM history WHERE panel_order > 0")
	if err != nil {
		return false, 0, err
	}
	for rows.Next() {
		var order int
		if err := rows.Scan(&order); err != nil {
			rows.Close()
			return false, 0, err
		}
		used[order] = true
	}
	rows.Close()
	order := 0
	for candidate := 1; candidate <= clipboard.PanelMax; candidate++ {
		if !used[candidate] {
			order = candidate
			break
		}
	}
	if order == 0 {
		return false, 0, errors.New("store: 便签墙已满")
	}
	if _, err := st.DB().ExecContext(ctx, "UPDATE history SET panel_order = ? WHERE id = ?", order, id); err != nil {
		return false, 0, err
	}
	return true, order, nil
}

func maintClearPanel(ctx context.Context, st *Store, id int64) (bool, int, error) {
	row, err := st.historyRow(ctx, id)
	if err != nil {
		return false, 0, err
	}
	if row.PanelOrder == 0 {
		return false, 0, nil
	}
	if _, err := st.DB().ExecContext(ctx, "UPDATE history SET panel_order = 0 WHERE id = ?", id); err != nil {
		return false, 0, err
	}
	return true, 0, nil
}

func maintApplyLayout(ctx context.Context, st *Store, items []maintItem) error {
	seen := map[int]bool{}
	for _, it := range items {
		if it.ID <= 0 || it.Order < 1 || it.Order > clipboard.PanelMax {
			return errors.New("store: 便签墙布局无效")
		}
		if seen[it.Order] {
			return errors.New("store: 便签墙布局无效")
		}
		seen[it.Order] = true
	}
	for _, it := range items {
		row, err := st.historyRow(ctx, it.ID)
		if err != nil {
			return err
		}
		if _, ok := clipboard.PanelKindOf(clipboard.PanelRow{Kind: row.Kind, Files: row.Files, Text: row.Text}); !ok {
			return errors.New("store: 这条贴不上便签墙")
		}
	}
	if _, err := st.DB().ExecContext(ctx, "UPDATE history SET panel_order = 0 WHERE panel_order > 0"); err != nil {
		return err
	}
	for _, it := range items {
		if _, err := st.DB().ExecContext(ctx, "UPDATE history SET panel_order = ? WHERE id = ?", it.Order, it.ID); err != nil {
			return err
		}
	}
	return nil
}

func maintDumpRows(t *testing.T, st *Store) []map[string]any {
	t.Helper()
	rows, err := st.DB().QueryContext(context.Background(), "SELECT id, content_key, kind, favorite, pinned, panel_order, created_at, last_used_at, source, text, asset_hash FROM history ORDER BY id")
	if err != nil {
		t.Fatalf("查询 history 失败：%v", err)
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var (
			id, favorite, pinned, panelOrder, createdAt, lastUsedAt int64
			contentKey, kind, source, text                          string
			asset                                                   any
		)
		if err := rows.Scan(&id, &contentKey, &kind, &favorite, &pinned, &panelOrder, &createdAt, &lastUsedAt, &source, &text, &asset); err != nil {
			t.Fatalf("解析 history 失败：%v", err)
		}
		out = append(out, map[string]any{
			"id": id, "content_key": contentKey, "kind": kind,
			"favorite": favorite, "pinned": pinned, "panel_order": panelOrder,
			"created_at": createdAt, "last_used_at": lastUsedAt,
			"source": source, "text": text, "asset_hash": asset,
		})
	}
	return out
}

func maintDumpContent(t *testing.T, st *Store) []map[string]any {
	t.Helper()
	rows, err := st.DB().QueryContext(context.Background(), "SELECT key, kind FROM content ORDER BY key")
	if err != nil {
		t.Fatalf("查询 content 失败：%v", err)
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var key, kind string
		if err := rows.Scan(&key, &kind); err != nil {
			t.Fatalf("解析 content 失败：%v", err)
		}
		out = append(out, map[string]any{"key": key, "kind": kind})
	}
	return out
}

func maintDumpParts(t *testing.T, st *Store) []map[string]any {
	t.Helper()
	rows, err := st.DB().QueryContext(context.Background(), "SELECT content_key, format, size, blob_key FROM content_part ORDER BY content_key, format")
	if err != nil {
		t.Fatalf("查询 content_part 失败：%v", err)
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var (
			contentKey, format string
			size               int64
			blobKey            any
		)
		if err := rows.Scan(&contentKey, &format, &size, &blobKey); err != nil {
			t.Fatalf("解析 content_part 失败：%v", err)
		}
		out = append(out, map[string]any{"content_key": contentKey, "format": format, "size": size, "blob_key": blobKey})
	}
	return out
}

func maintDumpBlobs(t *testing.T, st *Store) []map[string]any {
	t.Helper()
	rows, err := st.DB().QueryContext(context.Background(), "SELECT key, size FROM blob ORDER BY key")
	if err != nil {
		t.Fatalf("查询 blob 失败：%v", err)
	}
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var key string
		var size int64
		if err := rows.Scan(&key, &size); err != nil {
			t.Fatalf("解析 blob 失败：%v", err)
		}
		out = append(out, map[string]any{"key": key, "size": size})
	}
	return out
}

func maintNormalized(state maintState) maintState {
	raw, err := json.Marshal(state)
	if err != nil {
		panic(err)
	}
	var out maintState
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(err)
	}
	return out
}

func maintResultProjection(item map[string]any) map[string]any {
	op, _ := item["op"].(string)
	out := map[string]any{"op": op, "ok": item["ok"]}
	switch op {
	case "cleanup":
		for _, key := range []string{"removed", "ids", "freedBytes", "bytes", "orphans"} {
			out[key] = item[key]
		}
	case "setPanelOrder":
		out["panelOrder"] = item["panelOrder"]
	case "setPanel", "clearPanel":
		out["changed"] = item["changed"]
		out["panelOrder"] = item["panelOrder"]
	case "readBlob":
		if ok, _ := item["ok"].(bool); ok {
			out["size"] = item["size"]
			out["sha256"] = item["sha256"]
		}
	case "stats":
		stats, _ := item["stats"].(map[string]any)
		for _, key := range []string{"history", "contents", "blobs", "groups", "pins"} {
			out[key] = stats[key]
		}
	case "sources":
		out["sources"] = item["sources"]
	case "panel":
		out["rows"] = item["rows"]
	}
	return out
}

func assertMaintEqual(t *testing.T, want, got maintState) {
	t.Helper()
	want = maintNormalized(want)
	got = maintNormalized(got)
	if !reflect.DeepEqual(want.Rows, got.Rows) {
		t.Fatalf("history 状态不符\nwant %+v\ngot  %+v", want.Rows, got.Rows)
	}
	if !reflect.DeepEqual(want.Content, got.Content) {
		t.Fatalf("content 状态不符\nwant %+v\ngot  %+v", want.Content, got.Content)
	}
	if !reflect.DeepEqual(want.Parts, got.Parts) {
		t.Fatalf("content_part 状态不符\nwant %+v\ngot  %+v", want.Parts, got.Parts)
	}
	if !reflect.DeepEqual(want.Blobs, got.Blobs) {
		t.Fatalf("blob 状态不符\nwant %+v\ngot  %+v", want.Blobs, got.Blobs)
	}
	wantResults := make([]map[string]any, 0, len(want.Results))
	for _, item := range want.Results {
		wantResults = append(wantResults, maintResultProjection(item))
	}
	gotResults := make([]map[string]any, 0, len(got.Results))
	for _, item := range got.Results {
		gotResults = append(gotResults, maintResultProjection(item))
	}
	if !reflect.DeepEqual(wantResults, gotResults) {
		t.Fatalf("操作结果不符\nwant %+v\ngot  %+v", wantResults, gotResults)
	}
}

func TestDeleteMatchesOldNode(t *testing.T) {
	in := maintInput{
		Now: 1000,
		Entries: []maintEntryInput{
			{Text: "共享", Source: "S1", Advance: 100},
			{Text: "乙", Source: "S2", Advance: 100},
			{Text: "丙", Source: "S1", Advance: 100, Favorite: true},
		},
		Ops: []maintOpInput{
			{Op: "setText", ID: 2, Text: "共享"},
			{Op: "delete", ID: 1},
			{Op: "delete", ID: 99},
			{Op: "stats"},
			{Op: "sources"},
		},
	}
	want := runMaintNode(t, t.TempDir(), in)
	got := runMaintGo(t, t.TempDir(), in)
	assertMaintEqual(t, want, got)
}

func TestCleanupRetentionMatchesOldNode(t *testing.T) {
	day := int64(24 * 3600 * 1000)
	in := maintInput{
		Now: 10 * day,
		Entries: []maintEntryInput{
			{Text: "旧一", Source: "A", Advance: 0},
			{Text: "旧二", Source: "A", Advance: day},
			{Text: "旧三", Source: "B", Advance: day},
			{Text: "收藏", Source: "B", Advance: day, Favorite: true},
			{Text: "置顶", Source: "C", Advance: day, Pinned: true},
		},
		Ops: []maintOpInput{
			{Op: "cleanup", RetentionDays: 2},
			{Op: "stats"},
		},
	}
	want := runMaintNode(t, t.TempDir(), in)
	got := runMaintGo(t, t.TempDir(), in)
	assertMaintEqual(t, want, got)
}

func TestLockedSurvivesCleanup(t *testing.T) {
	st := metaStore(t)
	ctx := context.Background()
	locked := recordMeta(t, st, "锁着的旧条", 100)
	plain := recordMeta(t, st, "普通的旧条", 200)
	if err := st.SetLocked(ctx, locked.ID, true); err != nil {
		t.Fatal(err)
	}
	st.now = func() int64 { return 100 * 24 * 3600 * 1000 }
	res, err := st.Cleanup(ctx, CleanupLimits{RetentionDays: 1})
	if err != nil {
		t.Fatal(err)
	}
	if res.Removed != 1 || len(res.IDs) != 1 || res.IDs[0] != plain.ID {
		t.Fatalf("清理只该挑走没锁的那条：%+v", res)
	}
	if got := listByID(t, st, locked.ID); !got.Locked {
		t.Fatalf("锁住的条被清掉了或锁丢了：%+v", got)
	}
}

func TestCleanupMaxItemsMatchesOldNode(t *testing.T) {
	in := maintInput{
		Now: 1000,
		Entries: []maintEntryInput{
			{Text: "一", Source: "A", Advance: 0},
			{Text: "二", Source: "A", Advance: 100},
			{Text: "三", Source: "B", Advance: 100},
			{Text: "四", Source: "B", Advance: 100, Favorite: true},
		},
		Ops: []maintOpInput{
			{Op: "cleanup", MaxHistoryItems: 2},
			{Op: "stats"},
		},
	}
	want := runMaintNode(t, t.TempDir(), in)
	got := runMaintGo(t, t.TempDir(), in)
	assertMaintEqual(t, want, got)
}

func TestCleanupStorageMatchesOldNode(t *testing.T) {
	big := strings.Repeat("字", 70000)
	in := maintInput{
		Now: 1000,
		Entries: []maintEntryInput{
			{Text: big + "一", Source: "A", Advance: 0},
			{Text: big + "二", Source: "A", Advance: 1000},
			{Text: big + "三", Source: "B", Advance: 1000, Favorite: true},
		},
		Ops: []maintOpInput{
			{Op: "cleanup", MaxStorageBytes: 150000},
			{Op: "stats"},
		},
	}
	want := runMaintNode(t, t.TempDir(), in)
	got := runMaintGo(t, t.TempDir(), in)
	assertMaintEqual(t, want, got)
}

func TestCleanupDryRunMatchesOldNode(t *testing.T) {
	in := maintInput{
		Now: 1000,
		Entries: []maintEntryInput{
			{Text: "一", Source: "A", Advance: 0},
			{Text: "二", Source: "A", Advance: 100},
		},
		Ops: []maintOpInput{
			{Op: "cleanup", MaxHistoryItems: 1, DryRun: true},
			{Op: "stats"},
		},
	}
	want := runMaintNode(t, t.TempDir(), in)
	got := runMaintGo(t, t.TempDir(), in)
	assertMaintEqual(t, want, got)
}

func TestStatsSourcesMatchOldNode(t *testing.T) {
	in := maintInput{
		Now: 1000,
		Entries: []maintEntryInput{
			{Text: "一", Source: "beta", Advance: 0},
			{Text: "二", Source: "Alpha", Advance: 100},
			{Text: "三", Source: "beta", Advance: 100},
			{Text: "四", Source: "", Advance: 100},
			{Text: "https://example.com", Source: "Alpha", Advance: 100},
		},
		Ops: []maintOpInput{
			{Op: "stats"},
			{Op: "sources"},
		},
	}
	want := runMaintNode(t, t.TempDir(), in)
	got := runMaintGo(t, t.TempDir(), in)
	assertMaintEqual(t, want, got)
}

func TestPanelMatchesOldNode(t *testing.T) {
	png := base64.StdEncoding.EncodeToString(testPNG(2, 3))
	in := maintInput{
		Now: 5000,
		Entries: []maintEntryInput{
			{Text: "文字格", Source: "S", Advance: 0},
			{Text: "另一格", Source: "S", Advance: 100},
			{Format: "png", BytesBase64: png, Source: "截图", Advance: 100},
			{Format: "files", Paths: []string{`C:\pics\a.png`}, Source: "文件", Advance: 100},
		},
		Ops: []maintOpInput{
			{Op: "layout", Items: []maintItem{{ID: 1, Order: 2}, {ID: 2, Order: 4}}},
			{Op: "panel"},
			{Op: "setPanel", ID: 3, Value: true},
			{Op: "layout", Items: []maintItem{{ID: 1, Order: 2}, {ID: 2, Order: 4}, {ID: 3, Order: 9}}},
			{Op: "clearPanel", ID: 2},
			{Op: "panel"},
		},
	}
	want := runMaintNode(t, t.TempDir(), in)
	got := runMaintGo(t, t.TempDir(), in)
	assertMaintEqual(t, want, got)
}

func TestReadBlobMatchesOldNode(t *testing.T) {
	long := strings.Repeat("字", 70000)
	hash := sha256Hex(clipboard.EncodeTextBytes(long))
	in := maintInput{
		Now: 1000,
		Entries: []maintEntryInput{
			{Text: long, Source: "大", Advance: 0},
		},
		Ops: []maintOpInput{
			{Op: "readBlob", Hash: hash},
			{Op: "readBlob", Hash: strings.Repeat("0", 64)},
			{Op: "readBlob", Hash: "bad"},
		},
	}
	want := runMaintNode(t, t.TempDir(), in)
	got := runMaintGo(t, t.TempDir(), in)
	assertMaintEqual(t, want, got)
}

func TestDeleteEdgeCases(t *testing.T) {
	ctx := context.Background()
	st := openTextStore(t)
	r := recordText(t, st, "内容", 1)
	if err := st.Delete(ctx, 0); err == nil {
		t.Fatal("id=0 应报错")
	}
	if err := st.Delete(ctx, -1); err == nil {
		t.Fatal("负 id 应报错")
	}
	if err := st.Delete(ctx, r.ID+1000); err == nil {
		t.Fatal("不存在的 id 应报错")
	}
	if got := countSQL(t, st, "SELECT COUNT(*) FROM history"); got != 1 {
		t.Fatalf("坏 id 删除动了数据：%d", got)
	}

	big := strings.Repeat("字", 70000)
	bigBytes := clipboard.EncodeTextBytes(big)
	bigRow, err := st.RecordText(ctx, RecordInput{Bytes: bigBytes, Now: func() int64 { return 2 }})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(ctx, bigRow.ID); err != nil {
		t.Fatal(err)
	}
	if got := countSQL(t, st, "SELECT COUNT(*) FROM blob"); got != 1 {
		t.Fatalf("删除历史不应删 blob 行，实际 %d", got)
	}
	blobPath := filepath.Join(st.Root(), BlobDir, sha256Hex(bigBytes)+".bin")
	if _, err := os.Stat(blobPath); err != nil {
		t.Fatalf("删除历史不应删 blob 文件：%v", err)
	}
}

func TestStatsEmptyStore(t *testing.T) {
	st := openTextStore(t)
	stats, err := st.Stats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Total != 0 || len(stats.ByKind) != 0 || stats.Contents != 0 || stats.Blobs != 0 || stats.Groups != 0 || stats.EarliestCreatedAt != 0 {
		t.Fatalf("空库统计不符：%+v", stats)
	}
}

func TestSourcesOrdering(t *testing.T) {
	ctx := context.Background()
	st := openTextStore(t)
	items := []struct {
		text   string
		source string
	}{{"一", "beta"}, {"二", "Alpha"}, {"三", "beta"}, {"四", ""}, {"五", "Alpha"}}
	for _, item := range items {
		_, err := st.RecordText(ctx, RecordInput{Bytes: clipboard.EncodeTextBytes(item.text), Source: item.source, Now: func() int64 { return 1 }})
		if err != nil {
			t.Fatal(err)
		}
	}
	list, err := st.Sources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []SourceCount{{Source: "Alpha", Count: 2}, {Source: "beta", Count: 2}}
	if !reflect.DeepEqual(list, want) {
		t.Fatalf("来源排序不符：got %+v want %+v", list, want)
	}
}

func TestPanelEdgeCases(t *testing.T) {
	ctx := context.Background()
	st := openTextStore(t)
	a := recordText(t, st, "甲", 1)
	b := recordText(t, st, "乙", 2)
	filesRow, err := st.Record(ctx, RecordInput{
		Entries: []RecordEntry{{Format: "files", Paths: []string{`C:\docs\a.txt`}}},
		Now:     func() int64 { return 3 },
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := st.SetPanelOrder(ctx, a.ID, 0); err == nil {
		t.Fatal("格位 0 应报错")
	}
	if err := st.SetPanelOrder(ctx, a.ID, clipboard.PanelMax+1); err == nil {
		t.Fatal("越界格位应报错")
	}
	if err := st.SetPanelOrder(ctx, a.ID+1000, 1); err == nil {
		t.Fatal("不存在的记录应报错")
	}
	if err := st.SetPanelOrder(ctx, filesRow.ID, 1); err == nil {
		t.Fatal("文件列表贴不上墙")
	}
	if err := st.SetPanelOrder(ctx, a.ID, 2); err != nil {
		t.Fatalf("正常放置失败：%v", err)
	}
	if err := st.SetPanelOrder(ctx, b.ID, 2); err == nil {
		t.Fatal("重复格位应报错")
	}
	if err := st.SetPanelOrder(ctx, b.ID, 3); err != nil {
		t.Fatalf("正常放置失败：%v", err)
	}
	rows, err := st.PanelOrdered(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID != a.ID || rows[0].PanelOrder != 2 || rows[1].ID != b.ID || rows[1].PanelOrder != 3 {
		t.Fatalf("便签墙顺序不符：%+v", rows)
	}
	if err := st.ClearPanelOrder(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.ClearPanelOrder(ctx, a.ID); err != nil {
		t.Fatalf("重复取下应无操作：%v", err)
	}
	if err := st.ClearPanelOrder(ctx, a.ID+1000); err == nil {
		t.Fatal("不存在的记录应报错")
	}
	rows, err = st.PanelOrdered(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != b.ID {
		t.Fatalf("取下后便签墙不符：%+v", rows)
	}
}

func TestReadBlobEdgeCases(t *testing.T) {
	ctx := context.Background()
	st := openTextStore(t)
	big := strings.Repeat("字", 70000)
	bigBytes := clipboard.EncodeTextBytes(big)
	r, err := st.RecordText(ctx, RecordInput{Bytes: bigBytes, Now: func() int64 { return 1 }})
	if err != nil {
		t.Fatal(err)
	}
	var blobKey string
	if err := st.DB().QueryRow("SELECT blob_key FROM content_part WHERE content_key = ?", r.Key).Scan(&blobKey); err != nil {
		t.Fatal(err)
	}
	data, err := st.ReadBlob(ctx, blobKey)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(bigBytes) {
		t.Fatal("ReadBlob 内容不符")
	}
	if got, err := st.ReadBlob(ctx, "bad"); err == nil || got != nil {
		t.Fatalf("非法 key 应报错且不返回数据：%v %v", got, err)
	}
	if got, err := st.ReadBlob(ctx, strings.Repeat("0", 64)); err == nil || got != nil {
		t.Fatalf("缺失 key 应报错且不返回数据：%v %v", got, err)
	}
}

func TestSetPanelOrderMatchesOldNode(t *testing.T) {
	png := base64.StdEncoding.EncodeToString(testPNG(2, 3))
	in := maintInput{
		Now: 5000,
		Entries: []maintEntryInput{
			{Text: "文字格", Source: "S", Advance: 0},
			{Text: "另一格", Source: "S", Advance: 100},
			{Format: "png", BytesBase64: png, Source: "截图", Advance: 100},
			{Format: "files", Paths: []string{`C:\docs\a.txt`}, Source: "文件", Advance: 100},
		},
		Ops: []maintOpInput{
			{Op: "setPanelOrder", ID: 1, Order: 2},
			{Op: "setPanelOrder", ID: 2, Order: 4},
			{Op: "setPanelOrder", ID: 3, Order: 9},
			{Op: "setPanelOrder", ID: 2, Order: 2},
			{Op: "setPanelOrder", ID: 4, Order: 1},
			{Op: "setPanelOrder", ID: 1, Order: 0},
			{Op: "clearPanelOrder", ID: 2},
			{Op: "panel"},
		},
	}
	want := runMaintNode(t, t.TempDir(), in)
	got := runMaintGo(t, t.TempDir(), in)
	assertMaintEqual(t, want, got)
}
