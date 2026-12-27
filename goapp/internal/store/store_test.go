package store

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// oldSchemaSQL 是升级前的版本：history 没有 thumb_hash/backup_hash/panel_order
// 三列，其余与 schemaSQL 一致。
const oldSchemaSQL = `
CREATE TABLE IF NOT EXISTS content (
  key TEXT PRIMARY KEY,
  kind TEXT NOT NULL,
  asset_hash TEXT,
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS content_part (
  content_key TEXT NOT NULL,
  format TEXT NOT NULL,
  size INTEGER NOT NULL,
  inline_bytes BLOB,
  blob_key TEXT,
  paths TEXT,
  PRIMARY KEY (content_key, format)
);
CREATE TABLE IF NOT EXISTS blob (
  key TEXT PRIMARY KEY,
  size INTEGER NOT NULL,
  path TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS history (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  content_key TEXT NOT NULL,
  kind TEXT NOT NULL,
  asset_hash TEXT,
  source TEXT NOT NULL DEFAULT '',
  source_path TEXT NOT NULL DEFAULT '',
  text TEXT NOT NULL DEFAULT '',
  preview TEXT NOT NULL DEFAULT '',
  files TEXT NOT NULL DEFAULT '',
  width INTEGER NOT NULL DEFAULT 0,
  height INTEGER NOT NULL DEFAULT 0,
  note TEXT NOT NULL DEFAULT '',
  favorite INTEGER NOT NULL DEFAULT 0,
  pinned INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  last_used_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS history_recent ON history (pinned DESC, last_used_at DESC);
CREATE INDEX IF NOT EXISTS history_content ON history (content_key);
CREATE INDEX IF NOT EXISTS history_asset ON history (asset_hash);
CREATE TABLE IF NOT EXISTS tags (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE
);
CREATE TABLE IF NOT EXISTS history_tags (
  history_id INTEGER NOT NULL,
  tag_id INTEGER NOT NULL,
  PRIMARY KEY (history_id, tag_id)
);
CREATE TABLE IF NOT EXISTS groups (
  id TEXT PRIMARY KEY,
  title TEXT NOT NULL,
  revision INTEGER NOT NULL,
  document TEXT NOT NULL,
  updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS group_assets (
  group_id TEXT NOT NULL,
  asset_hash TEXT NOT NULL,
  PRIMARY KEY (group_id, asset_hash)
);
`

func mustOpen(t *testing.T, root string) *Store {
	t.Helper()
	st, err := Open(context.Background(), root)
	if err != nil {
		t.Fatalf("Open(%q) 失败：%v", root, err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func mustDSN(t *testing.T, root string) string {
	t.Helper()
	dsn, err := dsnFor(root)
	if err != nil {
		t.Fatal(err)
	}
	return dsn
}

func pragmaInt(t *testing.T, db *sql.DB, pragma string) int {
	t.Helper()
	var v int
	if err := db.QueryRow("PRAGMA " + pragma).Scan(&v); err != nil {
		t.Fatalf("PRAGMA %s 失败：%v", pragma, err)
	}
	return v
}

func pragmaText(t *testing.T, db *sql.DB, pragma string) string {
	t.Helper()
	var v string
	if err := db.QueryRow("PRAGMA " + pragma).Scan(&v); err != nil {
		t.Fatalf("PRAGMA %s 失败：%v", pragma, err)
	}
	return v
}

func historyColumns(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	rows, err := db.Query("PRAGMA table_info(history)")
	if err != nil {
		t.Fatalf("PRAGMA table_info(history) 失败：%v", err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var (
			cid    int
			name   string
			typ    string
			notnil int
			dflt   sql.NullString
			pk     int
		)
		if err := rows.Scan(&cid, &name, &typ, &notnil, &dflt, &pk); err != nil {
			t.Fatalf("解析列失败：%v", err)
		}
		out[name] = typ
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("遍历列失败：%v", err)
	}
	return out
}

func TestOpenAppliesSchemaAndColumns(t *testing.T) {
	root := t.TempDir()
	st := mustOpen(t, root)

	for _, table := range []string{"content", "content_part", "blob", "history", "tags", "history_tags", "groups", "group_assets"} {
		var name string
		err := st.DB().QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&name)
		if err != nil {
			t.Fatalf("表 %s 不存在：%v", table, err)
		}
	}
	cols := historyColumns(t, st.DB())
	for _, name := range []string{"thumb_hash", "backup_hash", "panel_order", "locked"} {
		if _, ok := cols[name]; !ok {
			t.Fatalf("history 缺少新列 %s，实际列：%v", name, cols)
		}
	}

	if got, want := pragmaText(t, st.DB(), "journal_mode"), "wal"; !strings.EqualFold(got, want) {
		t.Fatalf("journal_mode = %q, want %q", got, want)
	}
	if got := pragmaInt(t, st.DB(), "synchronous"); got != 1 {
		t.Fatalf("synchronous = %d, want 1 (NORMAL)", got)
	}
	if got := pragmaInt(t, st.DB(), "busy_timeout"); got != busyTimeoutMs {
		t.Fatalf("busy_timeout = %d, want %d", got, busyTimeoutMs)
	}

	if _, err := os.Stat(filepath.Join(root, DBFile)); err != nil {
		t.Fatalf("库文件未落在 root 下：%v", err)
	}
	for _, sub := range []string{"blobs", "pending"} {
		if _, err := os.Stat(filepath.Join(root, sub)); err == nil {
			t.Fatalf("开库不应创建 %s 目录", sub)
		}
	}
}

func TestOpenUpgradesOldSchemaWithoutBackfill(t *testing.T) {
	root := t.TempDir()
	db, err := sql.Open("sqlite", mustDSN(t, root))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(oldSchemaSQL); err != nil {
		t.Fatalf("建老库失败：%v", err)
	}
	if _, err := db.Exec("INSERT INTO history (content_key, kind, created_at, last_used_at) VALUES ('k1', 'text', 1, 2)"); err != nil {
		t.Fatalf("插老数据失败：%v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	st := mustOpen(t, root)
	cols := historyColumns(t, st.DB())
	for _, name := range []string{"thumb_hash", "backup_hash", "panel_order", "locked"} {
		if _, ok := cols[name]; !ok {
			t.Fatalf("升级后仍缺列 %s", name)
		}
	}
	var text, thumb, backup string
	var panelOrder int
	err = st.DB().QueryRow("SELECT text, thumb_hash, backup_hash, panel_order FROM history WHERE content_key='k1'").
		Scan(&text, &thumb, &backup, &panelOrder)
	if err != nil {
		t.Fatalf("读老数据失败：%v", err)
	}
	if text != "" || thumb != "" || backup != "" || panelOrder != 0 {
		t.Fatalf("老数据被改动：text=%q thumb=%q backup=%q panel_order=%d", text, thumb, backup, panelOrder)
	}
}

func TestTransactionBlobRoundtripAndRollback(t *testing.T) {
	root := t.TempDir()
	st := mustOpen(t, root)
	ctx := context.Background()
	payload := []byte{0x00, 0x01, 0x02, 0xff, 0xfe, 0x80, 0x7f}

	tx, err := st.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO content_part (content_key, format, size, inline_bytes) VALUES (?, ?, ?, ?)",
		"keep", "text/plain", len(payload), payload); err != nil {
		t.Fatalf("写入 BLOB 失败：%v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var got []byte
	if err := st.DB().QueryRowContext(ctx, "SELECT inline_bytes FROM content_part WHERE content_key='keep'").Scan(&got); err != nil {
		t.Fatalf("读回 BLOB 失败：%v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("BLOB 不一致：got %v want %v", got, payload)
	}

	tx, err = st.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO content_part (content_key, format, size, inline_bytes) VALUES (?, ?, ?, ?)",
		"rolled", "text/plain", len(payload), payload); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st.DB().QueryRowContext(ctx, "SELECT count(*) FROM content_part WHERE content_key='rolled'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("回滚后仍存在 %d 行", n)
	}
}

func TestReopenKeepsDataAndPragmas(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	st := mustOpen(t, root)
	if _, err := st.DB().ExecContext(ctx, "INSERT INTO content (key, kind, created_at) VALUES ('k', 'text', 1)"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st2 := mustOpen(t, root)
	defer st2.Close()
	var kind string
	if err := st2.DB().QueryRowContext(ctx, "SELECT kind FROM content WHERE key='k'").Scan(&kind); err != nil {
		t.Fatalf("重开后数据丢失：%v", err)
	}
	if got, want := pragmaText(t, st2.DB(), "journal_mode"), "wal"; !strings.EqualFold(got, want) {
		t.Fatalf("重开 journal_mode = %q, want %q", got, want)
	}
	if got := pragmaInt(t, st2.DB(), "synchronous"); got != 1 {
		t.Fatalf("重开 synchronous = %d, want 1", got)
	}
	if got := pragmaInt(t, st2.DB(), "busy_timeout"); got <= 0 || got > busyTimeoutMs {
		t.Fatalf("重开 busy_timeout = %d, 需要在 (0, %d] 内", got, busyTimeoutMs)
	}
}

func TestOpenRejectsBadRoots(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		if _, err := Open(context.Background(), ""); err == nil {
			t.Fatal("空 root 应报错")
		}
	})
	t.Run("relative", func(t *testing.T) {
		if _, err := Open(context.Background(), "relative/dir"); err == nil {
			t.Fatal("相对 root 应报错")
		}
	})
	t.Run("missing", func(t *testing.T) {
		if _, err := Open(context.Background(), filepath.Join(t.TempDir(), "nope")); err == nil {
			t.Fatal("不存在的 root 应报错")
		}
	})
	t.Run("file", func(t *testing.T) {
		root := t.TempDir()
		file := filepath.Join(root, "afile")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(context.Background(), file); err == nil {
			t.Fatal("文件 root 应报错")
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := Open(ctx, t.TempDir()); err == nil {
			t.Fatal("已取消的 ctx 应报错")
		}
	})
	t.Run("db path is dir", func(t *testing.T) {
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, DBFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(context.Background(), root); err == nil {
			t.Fatal("库路径是目录时应报错")
		}
	})
}

func TestOpenRejectsNonregularSidecar(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, DBFile+"-wal"), 0700); err != nil {
		t.Fatal(err)
	}
	if s, err := Open(context.Background(), root); s != nil || err == nil {
		t.Fatalf("坏侧车未被拒绝：%v %v", s, err)
	}
	if _, err := os.Stat(filepath.Join(root, DBFile)); !os.IsNotExist(err) {
		t.Fatalf("校验失败后建立了库：%v", err)
	}
}

func TestOpenSpecialCharRootOpensExactFile(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "截个图 测试#1", "库 目录")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	st := mustOpen(t, root)

	var seq int
	var name, file string
	if err := st.DB().QueryRow("PRAGMA database_list").Scan(&seq, &name, &file); err != nil {
		t.Fatal(err)
	}
	want := filepath.Clean(filepath.Join(root, DBFile))
	if filepath.Clean(file) != want {
		t.Fatalf("打开的文件 = %q, want %q", file, want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("精确路径下没有库文件：%v", err)
	}
	truncated := filepath.Join(base, "截个图 测试")
	if _, err := os.Stat(truncated); err == nil {
		t.Fatalf("# 被当成 fragment，在 %q 生成了文件", truncated)
	}
}

func TestOpenDoesNotTouchPendingOrBlobs(t *testing.T) {
	root := t.TempDir()
	pending := filepath.Join(root, "pending")
	blobs := filepath.Join(root, "blobs")
	if err := os.MkdirAll(pending, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(blobs, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(pending, "sentinel.txt")
	if err := os.WriteFile(sentinel, []byte("keep-me"), 0o600); err != nil {
		t.Fatal(err)
	}
	blobSentinel := filepath.Join(blobs, "keep.bin")
	if err := os.WriteFile(blobSentinel, []byte("blob"), 0o600); err != nil {
		t.Fatal(err)
	}

	st := mustOpen(t, root)
	_ = st.DB()

	data, err := os.ReadFile(sentinel)
	if err != nil {
		t.Fatalf("pending 哨兵被删：%v", err)
	}
	if string(data) != "keep-me" {
		t.Fatalf("pending 哨兵被改：%q", data)
	}
	data, err = os.ReadFile(blobSentinel)
	if err != nil {
		t.Fatalf("blobs 哨兵被删：%v", err)
	}
	if string(data) != "blob" {
		t.Fatalf("blobs 哨兵被改：%q", data)
	}
	entries, err := os.ReadDir(pending)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "sentinel.txt" {
		t.Fatalf("pending 内容被改动：%v", entries)
	}
}

func TestDSNEscapesSpecialChars(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "目录 名", "含#井号", "含问号?") + string(filepath.Separator)
	dsn, err := dsnFor(root)
	if err != nil {
		t.Fatal(err)
	}
	pos := strings.IndexByte(dsn, '?')
	if pos < 0 {
		t.Fatalf("DSN 缺少查询部分：%s", dsn)
	}
	pathPart := dsn[:pos]
	q := dsn[pos+1:]
	if strings.Contains(pathPart, "#") {
		t.Fatalf("路径里的 # 未转义：%s", dsn)
	}
	if strings.Contains(pathPart, "?") {
		t.Fatalf("路径里的 ? 未转义：%s", dsn)
	}
	if !strings.Contains(dsn, "%23") || !strings.Contains(dsn, "%3F") {
		t.Fatalf("DSN 未按 URI 转义：%s", dsn)
	}
	for _, want := range []string{"_pragma=busy_timeout%285000%29", "_pragma=journal_mode%28WAL%29", "_pragma=synchronous%28NORMAL%29"} {
		if !strings.Contains(q, want) {
			t.Fatalf("查询里缺少 %s：%s", want, q)
		}
	}
}
