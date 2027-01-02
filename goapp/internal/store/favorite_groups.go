package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// 收藏分组：默认分组不建行。“收藏了但不在任何自定义分组里”就是默认分组；
// 自定义分组一行一个名字，一条收藏可以同时挂多个自定义分组（多对多）。
// 取消收藏时一并清掉这条挂的分组（见 SetFavorite），删历史时也一起清。

// favoriteGroupNameMax 是分组名的上限（按 UTF-16 code units，跟标签同一种数法）。
const favoriteGroupNameMax = 20

// 这几个错误文案会原样显示到界面上，不带包前缀。
var (
	ErrFavoriteGroupNameEmpty    = errors.New("分组名不能为空")
	ErrFavoriteGroupNameTooLong  = errors.New("分组名最多 20 个字")
	ErrFavoriteGroupNameReserved = errors.New("「默认」「全部」是留着的名字，换一个吧")
	ErrFavoriteGroupNameTaken    = errors.New("已经有同名的收藏分组了")
	ErrFavoriteGroupNotFound     = errors.New("这个收藏分组已经不在了")
)

// FavoriteGroup 是一个自定义收藏分组。Count 只数收藏中的条目。
type FavoriteGroup struct {
	ID        int64
	Name      string
	Count     int64
	CreatedAt int64
}

func normalizeFavoriteGroupName(name string) (string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", ErrFavoriteGroupNameEmpty
	}
	if utf16Length(trimmed) > favoriteGroupNameMax {
		return "", ErrFavoriteGroupNameTooLong
	}
	if trimmed == "默认" || trimmed == "全部" {
		return "", ErrFavoriteGroupNameReserved
	}
	return trimmed, nil
}

// ListFavoriteGroups 列出全部自定义分组（按新建顺序），带各自的收藏条数。
func (s *Store) ListFavoriteGroups(ctx context.Context) ([]FavoriteGroup, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT g.id, g.name, g.created_at,
		(SELECT COUNT(*) FROM favorite_group_items fgi JOIN history h ON h.id = fgi.history_id
		 WHERE fgi.group_id = g.id AND h.favorite = 1)
		FROM favorite_groups g ORDER BY g.id`)
	if err != nil {
		return nil, fmt.Errorf("store: 查询收藏分组失败：%w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]FavoriteGroup, 0)
	for rows.Next() {
		var group FavoriteGroup
		if err := rows.Scan(&group.ID, &group.Name, &group.CreatedAt, &group.Count); err != nil {
			return nil, fmt.Errorf("store: 解析收藏分组失败：%w", err)
		}
		out = append(out, group)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 遍历收藏分组失败：%w", err)
	}
	return out, nil
}

// CreateFavoriteGroup 新建一个收藏分组；名字先 trim，重名（不分大小写）拒绝。
func (s *Store) CreateFavoriteGroup(ctx context.Context, name string) (FavoriteGroup, error) {
	clean, err := normalizeFavoriteGroupName(name)
	if err != nil {
		return FavoriteGroup{}, err
	}
	var exists int64
	err = s.db.QueryRowContext(ctx, "SELECT 1 FROM favorite_groups WHERE name = ?", clean).Scan(&exists)
	switch {
	case err == nil:
		return FavoriteGroup{}, ErrFavoriteGroupNameTaken
	case errors.Is(err, sql.ErrNoRows):
	default:
		return FavoriteGroup{}, fmt.Errorf("store: 查询收藏分组失败：%w", err)
	}
	now := s.now()
	result, err := s.db.ExecContext(ctx, "INSERT INTO favorite_groups (name, created_at) VALUES (?, ?)", clean, now)
	if err != nil {
		if strings.Contains(strings.ToUpper(err.Error()), "UNIQUE") {
			return FavoriteGroup{}, ErrFavoriteGroupNameTaken
		}
		return FavoriteGroup{}, fmt.Errorf("store: 新建收藏分组失败：%w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return FavoriteGroup{}, fmt.Errorf("store: 读取新收藏分组 id 失败：%w", err)
	}
	return FavoriteGroup{ID: id, Name: clean, Count: 0, CreatedAt: now}, nil
}

// RenameFavoriteGroup 改分组名；查无此组、重名都拒，原名不变。
func (s *Store) RenameFavoriteGroup(ctx context.Context, id int64, name string) error {
	if id <= 0 {
		return ErrFavoriteGroupNotFound
	}
	clean, err := normalizeFavoriteGroupName(name)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: 开始改名事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var exists int64
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM favorite_groups WHERE id = ?", id).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrFavoriteGroupNotFound
	}
	if err != nil {
		return fmt.Errorf("store: 查询收藏分组失败：%w", err)
	}
	var other int64
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM favorite_groups WHERE name = ? AND id <> ?", clean, id).Scan(&other)
	switch {
	case err == nil:
		return ErrFavoriteGroupNameTaken
	case errors.Is(err, sql.ErrNoRows):
	default:
		return fmt.Errorf("store: 查询收藏分组失败：%w", err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE favorite_groups SET name = ? WHERE id = ?", clean, id); err != nil {
		if strings.Contains(strings.ToUpper(err.Error()), "UNIQUE") {
			return ErrFavoriteGroupNameTaken
		}
		return fmt.Errorf("store: 改收藏分组名失败：%w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: 提交改名事务失败：%w", err)
	}
	return nil
}

// DeleteFavoriteGroup 删掉一个自定义分组：只删这层分组与它的关联，
// 收藏和历史都不动；原来只挂这个分组的收藏自动落回默认分组。
func (s *Store) DeleteFavoriteGroup(ctx context.Context, id int64) error {
	if id <= 0 {
		return ErrFavoriteGroupNotFound
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: 开始删除分组事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(ctx, "DELETE FROM favorite_groups WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("store: 删除收藏分组失败：%w", err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: 查询删除行数失败：%w", err)
	}
	if changed == 0 {
		return ErrFavoriteGroupNotFound
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM favorite_group_items WHERE group_id = ?", id); err != nil {
		return fmt.Errorf("store: 清除收藏分组关联失败：%w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: 提交删除分组事务失败：%w", err)
	}
	return nil
}

// SetFavoriteGroups 用 groupIDs 整组替换这条收藏挂的自定义分组。
// groupIDs 为空表示不挂任何自定义分组（落回默认分组）；传了不存在的分组整批拒绝、旧关系不动。
func (s *Store) SetFavoriteGroups(ctx context.Context, historyID int64, groupIDs []int64) error {
	if historyID <= 0 {
		return errors.New("记录标识无效")
	}
	unique := make([]int64, 0, len(groupIDs))
	seen := make(map[int64]bool, len(groupIDs))
	for _, id := range groupIDs {
		if id <= 0 {
			return ErrFavoriteGroupNotFound
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: 开始设置分组事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()
	var exists int64
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM history WHERE id = ?", historyID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("记录不存在")
	}
	if err != nil {
		return fmt.Errorf("store: 查询记录失败：%w", err)
	}
	for _, id := range unique {
		var groupID int64
		err := tx.QueryRowContext(ctx, "SELECT id FROM favorite_groups WHERE id = ?", id).Scan(&groupID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFavoriteGroupNotFound
		}
		if err != nil {
			return fmt.Errorf("store: 查询收藏分组失败：%w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM favorite_group_items WHERE history_id = ?", historyID); err != nil {
		return fmt.Errorf("store: 清除旧分组关系失败：%w", err)
	}
	now := s.now()
	for _, id := range unique {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO favorite_group_items (group_id, history_id, added_at) VALUES (?, ?, ?)", id, historyID, now); err != nil {
			return fmt.Errorf("store: 写入收藏分组关系失败：%w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: 提交分组关系事务失败：%w", err)
	}
	return nil
}

// FavoriteGroupsFor 一次取一批历史行各自挂的自定义分组（按分组新建顺序）；
// 没挂的 id 不出现在返回的 map 里。
func (s *Store) FavoriteGroupsFor(ctx context.Context, historyIDs []int64) (map[int64][]FavoriteGroup, error) {
	out := make(map[int64][]FavoriteGroup)
	if len(historyIDs) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(historyIDs))
	args := make([]any, len(historyIDs))
	for i, id := range historyIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `SELECT fgi.history_id, g.id, g.name, g.created_at
		FROM favorite_group_items fgi JOIN favorite_groups g ON g.id = fgi.group_id
		WHERE fgi.history_id IN (`+strings.Join(placeholders, ",")+`)
		ORDER BY g.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: 查询收藏分组关系失败：%w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var historyID int64
		var group FavoriteGroup
		if err := rows.Scan(&historyID, &group.ID, &group.Name, &group.CreatedAt); err != nil {
			return nil, fmt.Errorf("store: 解析收藏分组关系失败：%w", err)
		}
		out[historyID] = append(out[historyID], group)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 遍历收藏分组关系失败：%w", err)
	}
	return out, nil
}

// FavoriteCounts 返回收藏总数与默认分组（没挂任何自定义分组）的条数。
func (s *Store) FavoriteCounts(ctx context.Context) (total int64, ungrouped int64, err error) {
	if err = s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM history WHERE favorite = 1").Scan(&total); err != nil {
		return 0, 0, fmt.Errorf("store: 统计收藏失败：%w", err)
	}
	if err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM history h
		WHERE h.favorite = 1 AND NOT EXISTS (SELECT 1 FROM favorite_group_items fgi WHERE fgi.history_id = h.id)`).Scan(&ungrouped); err != nil {
		return 0, 0, fmt.Errorf("store: 统计默认分组失败：%w", err)
	}
	return total, ungrouped, nil
}
