package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// 历史元数据更新：收藏、置顶、备注、标签、Touch。
//
// 契约对齐 main/clipboard-store-worker.cjs:409-431,484-503：只改行为、只返回错误，
// 不回整行；长度按 UTF-16 code units；标签空白 trim、最多 20 个、每个最多 40 字元；
// 备注最多 4000 字元；SetTags 在单个事务里替换，坏输入/失败都不动旧标签。
// 只修改调用方明确传入的 Store。

// SetFavorite 收藏/取消收藏（旧 setFavorite：value === true 才置 1）。
// 取消收藏时一并清掉它挂的自定义分组：收藏没了，组关系也不该留着。
func (s *Store) SetFavorite(ctx context.Context, id int64, value bool) error {
	if id <= 0 {
		return errors.New("store: 记录标识无效")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: 开始收藏事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, "UPDATE history SET favorite = ? WHERE id = ?", value, id)
	if err != nil {
		return fmt.Errorf("store: 更新历史失败：%w", err)
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: 查询更新行数失败：%w", err)
	}
	if changed == 0 {
		return errors.New("store: 记录不存在")
	}
	if !value {
		if _, err := tx.ExecContext(ctx, "DELETE FROM favorite_group_items WHERE history_id = ?", id); err != nil {
			return fmt.Errorf("store: 清除收藏分组关系失败：%w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: 提交收藏事务失败：%w", err)
	}
	return nil
}

// SetPinned 置顶/取消置顶。
func (s *Store) SetPinned(ctx context.Context, id int64, value bool) error {
	return s.setHistoryValue(ctx, "UPDATE history SET pinned = ? WHERE id = ?", id, value)
}

// SetLocked 加锁/取消锁：锁住的条目日常只显示马赛克的糊样，点一下才看得到原文。
func (s *Store) SetLocked(ctx context.Context, id int64, value bool) error {
	return s.setHistoryValue(ctx, "UPDATE history SET locked = ? WHERE id = ?", id, value)
}

func (s *Store) setHistoryValue(ctx context.Context, query string, id int64, value any) error {
	res, err := s.db.ExecContext(ctx, query, value, id)
	if err != nil {
		return fmt.Errorf("store: 更新历史失败：%w", err)
	}
	changed, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: 查询更新行数失败：%w", err)
	}
	if changed == 0 {
		return errors.New("store: 记录不存在")
	}
	return nil
}

// Touch 把最近使用推到当前时间（旧 touch：只更新 last_used_at，不新建条目）。
func (s *Store) Touch(ctx context.Context, id int64) error {
	if id <= 0 {
		return errors.New("store: 记录标识无效")
	}
	return s.setHistoryValue(ctx, "UPDATE history SET last_used_at = ? WHERE id = ?", id, time.Now().UnixMilli())
}

// SetNote 设置备注（旧 setNote：UTF-16 长度 <= 4000，原样保存不 trim）。
func (s *Store) SetNote(ctx context.Context, id int64, text string) error {
	if utf16Length(text) > 4000 {
		return errors.New("store: 备注无效或过长")
	}
	return s.setHistoryValue(ctx, "UPDATE history SET note = ? WHERE id = ?", id, text)
}

// SetTags 用一组标签替换该记录的标签：先校验全部输入，再单个事务删除旧关联并补新关联。
// 坏输入或事务失败都不会清掉旧标签（校验在事务外，失败回滚）。
func (s *Store) SetTags(ctx context.Context, id int64, names []string) error {
	if len(names) > 20 {
		return errors.New("store: 标签无效")
	}
	clean := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		trimmed := trimLegacy(name)
		if trimmed == "" || utf16Length(trimmed) > 40 {
			return errors.New("store: 标签无效")
		}
		if seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		clean = append(clean, trimmed)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: 开始事务失败：%w", err)
	}
	defer tx.Rollback()
	var exists int64
	err = tx.QueryRowContext(ctx, "SELECT id FROM history WHERE id = ?", id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("store: 记录不存在")
	}
	if err != nil {
		return fmt.Errorf("store: 查询记录失败：%w", err)
	}

	if _, err := tx.ExecContext(ctx, "DELETE FROM history_tags WHERE history_id = ?", id); err != nil {
		return fmt.Errorf("store: 清除旧标签失败：%w", err)
	}
	for _, name := range clean {
		var tagID int64
		err := tx.QueryRowContext(ctx, "SELECT id FROM tags WHERE name = ?", name).Scan(&tagID)
		switch {
		case err == nil:
		case errors.Is(err, sql.ErrNoRows):
			res, err := tx.ExecContext(ctx, "INSERT INTO tags (name) VALUES (?)", name)
			if err != nil {
				return fmt.Errorf("store: 新建标签失败：%w", err)
			}
			tagID, err = res.LastInsertId()
			if err != nil {
				return fmt.Errorf("store: 读取新标签 id 失败：%w", err)
			}
		default:
			return fmt.Errorf("store: 查询标签失败：%w", err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO history_tags (history_id, tag_id) VALUES (?, ?)", id, tagID); err != nil {
			return fmt.Errorf("store: 关联标签失败：%w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: 提交事务失败：%w", err)
	}
	return nil
}

// utf16Length 对齐 JS String.length：按 UTF-16 code units 计数。
func utf16Length(value string) int {
	length := 0
	for _, r := range value {
		length++
		if r > 0xffff {
			length++
		}
	}
	return length
}
