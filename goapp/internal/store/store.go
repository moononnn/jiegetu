// Package store 打开并初始化剪贴板私有 SQLite 库。
//
// 本包只做开库、schema 与升级：不接主程序，不清理 pending，不创建或重写
// blobs，也不回填历史。调用方必须显式给出一个已存在的绝对隔离目录，
// Open 不会搜索目录，也不会写 root 之外的任何文件。
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	// DBFile 与 main/clipboard-store-worker.cjs 的 DB_FILE 保持一致。
	DBFile = "clipboard.sqlite"
	// busyTimeoutMs 是开库时固定的有界 busy_timeout。
	busyTimeoutMs = 5000
)

// schemaSQL 逐字对齐 main/clipboard-store-worker.cjs 的 SCHEMA。
const schemaSQL = `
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
  thumb_hash TEXT NOT NULL DEFAULT '',
  backup_hash TEXT NOT NULL DEFAULT '',
  panel_order INTEGER NOT NULL DEFAULT 0,
  note TEXT NOT NULL DEFAULT '',
  favorite INTEGER NOT NULL DEFAULT 0,
  pinned INTEGER NOT NULL DEFAULT 0,
  locked INTEGER NOT NULL DEFAULT 0,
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
CREATE TABLE IF NOT EXISTS stash_groups (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  members TEXT NOT NULL DEFAULT '[]',
  summary TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS stash_groups_updated ON stash_groups (updated_at DESC, id DESC);
CREATE TABLE IF NOT EXISTS favorite_groups (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL COLLATE NOCASE UNIQUE,
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS favorite_group_items (
  group_id INTEGER NOT NULL,
  history_id INTEGER NOT NULL,
  added_at INTEGER NOT NULL,
  PRIMARY KEY (group_id, history_id)
);
CREATE INDEX IF NOT EXISTS favorite_group_items_history ON favorite_group_items (history_id);
`

// Store 是一个已打开的剪贴板库。
type Store struct {
	db   *sql.DB
	root string
	now  func() int64
}

// Open 打开 root 下的剪贴板库并应用 schema 与升级。
//
// root 必须是调用方显式给出的、已存在的绝对目录。root 不存在、不是目录或
// 不是绝对路径时 Open 失败返回错误，不会创建或搜索目录。
func Open(ctx context.Context, root string) (*Store, error) {
	if ctx == nil {
		return nil, errors.New("store: 上下文为空")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if root == "" {
		return nil, errors.New("store: root 不能为空")
	}
	if !filepath.IsAbs(root) {
		return nil, fmt.Errorf("store: root 必须是绝对路径：%q", root)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("store: 解析 root 失败：%w", err)
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, fmt.Errorf("store: root 不可用：%w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("store: root 不是目录：%q", abs)
	}

	// 隔离目录里的 SQLite 文件与侧车必须是普通文件，不能通过链接指回日用库。
	for _, suffix := range [...]string{"", "-wal", "-shm", "-journal"} {
		fileInfo, fileErr := os.Lstat(filepath.Join(abs, DBFile+suffix))
		if fileErr == nil {
			if !fileInfo.Mode().IsRegular() {
				return nil, errors.New("store: 剪贴板库及侧车必须是普通文件")
			}
		} else if !errors.Is(fileErr, os.ErrNotExist) {
			return nil, fmt.Errorf("store: 检查库文件失败：%w", fileErr)
		}
	}

	dsn, err := dsnFor(abs)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: 打开数据库失败：%w", err)
	}
	// 单连接串行；PRAGMA 由 DSN 在每条新连接上固定生效。
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("store: 连接数据库失败：%w", err)
	}
	if err := initSchema(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := verifyPragmas(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db, root: abs, now: func() int64 { return time.Now().UnixMilli() }}, nil
}

// DB 返回底层连接池，供调用方在需要时执行查询。
func (s *Store) DB() *sql.DB { return s.db }

// Root 返回 Open 使用的绝对目录。
func (s *Store) Root() string { return s.root }

// Close 关闭数据库。
func (s *Store) Close() error { return s.db.Close() }

// dsnFor 用 file: URI 拼出 DSN：路径整体按 URI 规则转义，? # 空格 中文等
// 都不会被当成查询或 fragment；查询值由代码固定生成，不取自 root。
func dsnFor(root string) (string, error) {
	path := filepath.ToSlash(filepath.Join(root, DBFile))
	uri := url.URL{Scheme: "file", OmitHost: true, Path: path}
	q := uri.Query()
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMs))
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	uri.RawQuery = q.Encode()
	return uri.String(), nil
}

func initSchema(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: 开始 schema 事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, schemaSQL); err != nil {
		return fmt.Errorf("store: 应用 schema 失败：%w", err)
	}
	if err := migrate(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: 提交 schema 失败：%w", err)
	}
	return nil
}

// migrate 对齐 worker 的 3 个 ADD COLUMN 升级：只加列，不回填。
func migrate(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, "PRAGMA table_info(history)")
	if err != nil {
		return fmt.Errorf("store: 读取 history 列失败：%w", err)
	}
	defer func() { _ = rows.Close() }()

	columns := make(map[string]bool)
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
			return fmt.Errorf("store: 解析 history 列失败：%w", err)
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store: 读取 history 列失败：%w", err)
	}

	adds := []struct{ name, ddl string }{
		{"thumb_hash", "ALTER TABLE history ADD COLUMN thumb_hash TEXT NOT NULL DEFAULT ''"},
		{"backup_hash", "ALTER TABLE history ADD COLUMN backup_hash TEXT NOT NULL DEFAULT ''"},
		{"panel_order", "ALTER TABLE history ADD COLUMN panel_order INTEGER NOT NULL DEFAULT 0"},
		// 加锁：锁住的条目在列表里糊住，点一下才显示。旧库靠这条升级列。
		{"locked", "ALTER TABLE history ADD COLUMN locked INTEGER NOT NULL DEFAULT 0"},
	}
	for _, add := range adds {
		if columns[add.name] {
			continue
		}
		if _, err := tx.ExecContext(ctx, add.ddl); err != nil {
			return fmt.Errorf("store: 升级列 %s 失败：%w", add.name, err)
		}
	}
	return nil
}

// verifyPragmas 失败关闭：开库后必须确认为 WAL、synchronous=NORMAL、
// busy_timeout 有界。
func verifyPragmas(ctx context.Context, db *sql.DB) error {
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return fmt.Errorf("store: 读取 journal_mode 失败：%w", err)
	}
	if !strings.EqualFold(mode, "wal") {
		return fmt.Errorf("store: journal_mode=%q, 需要 wal", mode)
	}

	var synchronous int
	if err := db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&synchronous); err != nil {
		return fmt.Errorf("store: 读取 synchronous 失败：%w", err)
	}
	if synchronous != 1 {
		return fmt.Errorf("store: synchronous=%d, 需要 1 (NORMAL)", synchronous)
	}

	var busyTimeout int
	if err := db.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
		return fmt.Errorf("store: 读取 busy_timeout 失败：%w", err)
	}
	if busyTimeout <= 0 || busyTimeout > busyTimeoutMs {
		return fmt.Errorf("store: busy_timeout=%d, 需要在 (0, %d] 内", busyTimeout, busyTimeoutMs)
	}
	return nil
}
