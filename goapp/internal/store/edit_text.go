package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"goapp/internal/clipboard"
)

// editTextMaxBytes 与旧 EDIT_TEXT_MAX 一致（按 UTF-16LE 字节）。
const editTextMaxBytes = 16 * 1024 * 1024

// SetText 把已有 text/link 记录原位改成纯文本。
//
// 契约对齐 main/clipboard-store-worker.cjs:434-481：保留同一 history id 以及备注/标签/
// 收藏/置顶/时间/墙位等字段；新内容键已存在则复用，否则新建 content/part（长文落 blob）；
// 旧内容仍被其它历史引用时不动，只有最后一条引用时才删关联行与 content（只 SQL，不删
// blob 文件、不做对账）。动态状态查询与登记都在同一事务内；坏输入/失败不改历史。
func (s *Store) SetText(ctx context.Context, id int64, value string) error {
	if id <= 0 {
		return errors.New("store: 记录标识无效")
	}
	if trimLegacy(value) == "" {
		return errors.New("store: 不能改成空的")
	}
	bytes := clipboard.EncodeTextBytes(value)
	if len(bytes) > editTextMaxBytes {
		return errors.New("store: 文字太长，改短一点再保存")
	}
	normalized := []clipboard.Normalized{{Key: "text", Size: len(bytes), Bytes: bytes}}
	key := clipboard.DedupeKey(normalized)
	class := clipboard.Classify(normalized)
	preview := previewText(value)
	blobHash := ""
	if len(bytes) > InlineLimit {
		blobHash = hashKey(bytes)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: 开始事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var oldKey, oldKind, oldText string
	err = tx.QueryRowContext(ctx, "SELECT content_key, kind, text FROM history WHERE id = ?", id).Scan(&oldKey, &oldKind, &oldText)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("store: 记录不存在")
	}
	if err != nil {
		return fmt.Errorf("store: 查询记录失败：%w", err)
	}
	if oldKind != "text" && oldKind != "link" {
		return errors.New("store: 只有文字类记录能改内容")
	}
	if value == oldText && oldKind == "text" {
		return nil
	}

	if blobHash != "" {
		if _, err := s.Blobs().Write(ctx, bytes); err != nil {
			return fmt.Errorf("store: 写入私有原件失败：%w", err)
		}
	}

	var exists int64
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM content WHERE key = ?", key).Scan(&exists)
	contentExists := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("store: 查询内容失败：%w", err)
	}
	if !contentExists {
		if _, err := tx.ExecContext(ctx, "INSERT INTO content (key, kind, asset_hash, created_at) VALUES (?, ?, NULL, ?)",
			key, class.Kind, time.Now().UnixMilli()); err != nil {
			return fmt.Errorf("store: 写入 content 失败：%w", err)
		}
		var inline, blobKeyArg any
		if blobHash == "" {
			inline = bytes
		} else {
			blobKeyArg = blobHash
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO content_part (content_key, format, size, inline_bytes, blob_key, paths) VALUES (?, 'text', ?, ?, ?, NULL)",
			key, len(bytes), inline, blobKeyArg); err != nil {
			return fmt.Errorf("store: 写入 content_part 失败：%w", err)
		}
		if blobHash != "" {
			var blobExists int64
			err := tx.QueryRowContext(ctx, "SELECT 1 FROM blob WHERE key = ?", blobHash).Scan(&blobExists)
			if errors.Is(err, sql.ErrNoRows) {
				if _, err := tx.ExecContext(ctx, "INSERT INTO blob (key, size, path) VALUES (?, ?, ?)",
					blobHash, len(bytes), filepath.Join(s.root, BlobDir, blobHash+".bin")); err != nil {
					return fmt.Errorf("store: 写入 blob 行失败：%w", err)
				}
			} else if err != nil {
				return fmt.Errorf("store: 查询 blob 行失败：%w", err)
			}
		}
	}

	if _, err := tx.ExecContext(ctx, "UPDATE history SET content_key = ?, kind = ?, text = ?, preview = ? WHERE id = ?",
		key, class.Kind, value, preview, id); err != nil {
		return fmt.Errorf("store: 更新 history 失败：%w", err)
	}

	if oldKey != key {
		var refs int64
		err := tx.QueryRowContext(ctx, "SELECT 1 FROM history WHERE content_key = ?", oldKey).Scan(&refs)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if _, err := tx.ExecContext(ctx, "DELETE FROM content_part WHERE content_key = ?", oldKey); err != nil {
				return fmt.Errorf("store: 清理旧 content_part 失败：%w", err)
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM content WHERE key = ?", oldKey); err != nil {
				return fmt.Errorf("store: 清理旧 content 失败：%w", err)
			}
		case err != nil:
			return fmt.Errorf("store: 查询旧内容引用失败：%w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: 提交事务失败：%w", err)
	}
	return nil
}
