package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"goapp/internal/clipboard"
)

// 历史维护：删除、清理、统计、来源、便签墙格位与原件读取。
//
// 语义对齐 main/clipboard-store-worker.cjs 的 removeHistory、cleanup、stats、
// sources、panelRows、setPanel 与 readBlob。旧版依赖进程内 pin 登记，本包没有
// pin 概念，凡涉及 pin 的保护都不做；其余规则逐条对齐。

// Delete 删除一条历史。
//
// 删标签与历史行；旧内容键若已没有任何历史引用，按 SetText 的引用计数规则删掉
// content_part 与 content（只 SQL，不删 blob 行与文件，交给 Cleanup 对账）。
func (s *Store) Delete(ctx context.Context, id int64) error {
	if id <= 0 {
		return errors.New("store: 记录标识无效")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: 开始删除事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var contentKey string
	err = tx.QueryRowContext(ctx, "SELECT content_key FROM history WHERE id = ?", id).Scan(&contentKey)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("store: 记录不存在")
	}
	if err != nil {
		return fmt.Errorf("store: 查询记录失败：%w", err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM history_tags WHERE history_id = ?", id); err != nil {
		return fmt.Errorf("store: 删除标签关联失败：%w", err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM favorite_group_items WHERE history_id = ?", id); err != nil {
		return fmt.Errorf("store: 删除收藏分组关联失败：%w", err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM history WHERE id = ?", id); err != nil {
		return fmt.Errorf("store: 删除历史失败：%w", err)
	}
	if err := dropUnreferencedContentTx(ctx, tx, contentKey); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: 提交删除事务失败：%w", err)
	}
	return nil
}

// dropUnreferencedContentTx 在事务内：内容键已无历史引用时删掉它的 parts 与 content。
func dropUnreferencedContentTx(ctx context.Context, tx *sql.Tx, contentKey string) error {
	var exists int64
	err := tx.QueryRowContext(ctx, "SELECT 1 FROM history WHERE content_key = ?", contentKey).Scan(&exists)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if _, err := tx.ExecContext(ctx, "DELETE FROM content_part WHERE content_key = ?", contentKey); err != nil {
			return fmt.Errorf("store: 清理 content_part 失败：%w", err)
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM content WHERE key = ?", contentKey); err != nil {
			return fmt.Errorf("store: 清理 content 失败：%w", err)
		}
	case err != nil:
		return fmt.Errorf("store: 查询内容引用失败：%w", err)
	}
	return nil
}

// StatsResult 是 Stats 的返回。
type StatsResult struct {
	Total             int64
	ByKind            map[string]int64
	Contents          int64
	Blobs             int64
	DBBytes           int64
	Groups            int64
	EarliestCreatedAt int64
}

// Stats 汇总历史总数、按 kind 计数、blob 占用、库文件字节与最早记录时间。
func (s *Store) Stats(ctx context.Context) (StatsResult, error) {
	var out StatsResult
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM history").Scan(&out.Total); err != nil {
		return out, fmt.Errorf("store: 统计 history 失败：%w", err)
	}
	out.ByKind = map[string]int64{}
	kindRows, err := s.db.QueryContext(ctx, "SELECT kind, COUNT(*) FROM history GROUP BY kind")
	if err != nil {
		return out, fmt.Errorf("store: 按类型统计失败：%w", err)
	}
	for kindRows.Next() {
		var kind string
		var n int64
		if err := kindRows.Scan(&kind, &n); err != nil {
			kindRows.Close()
			return out, fmt.Errorf("store: 解析类型统计失败：%w", err)
		}
		out.ByKind[kind] = n
	}
	if err := kindRows.Err(); err != nil {
		kindRows.Close()
		return out, fmt.Errorf("store: 遍历类型统计失败：%w", err)
	}
	kindRows.Close()

	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM content").Scan(&out.Contents); err != nil {
		return out, fmt.Errorf("store: 统计 content 失败：%w", err)
	}
	var blobs sql.NullInt64
	if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(SUM(size),0) FROM blob").Scan(&blobs); err != nil {
		return out, fmt.Errorf("store: 统计 blob 失败：%w", err)
	}
	if blobs.Valid {
		out.Blobs = blobs.Int64
	}
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM groups").Scan(&out.Groups); err != nil {
		return out, fmt.Errorf("store: 统计 groups 失败：%w", err)
	}
	var earliest sql.NullInt64
	if err := s.db.QueryRowContext(ctx, "SELECT MIN(created_at) FROM history").Scan(&earliest); err != nil {
		return out, fmt.Errorf("store: 统计最早记录失败：%w", err)
	}
	if earliest.Valid {
		out.EarliestCreatedAt = earliest.Int64
	}
	if info, err := os.Stat(filepath.Join(s.root, DBFile)); err == nil {
		out.DBBytes = info.Size()
	}
	return out, nil
}

// SourceCount 是一个来源及其出现次数。
type SourceCount struct {
	Source string
	Count  int64
}

// Sources 按旧版口径列出来源：忽略空来源，按次数降序、来源 NOCASE 升序。
func (s *Store) Sources(ctx context.Context) ([]SourceCount, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT source, COUNT(*) AS n FROM history WHERE source != '' GROUP BY source ORDER BY n DESC, source COLLATE NOCASE")
	if err != nil {
		return nil, fmt.Errorf("store: 查询来源失败：%w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]SourceCount, 0)
	for rows.Next() {
		var item SourceCount
		if err := rows.Scan(&item.Source, &item.Count); err != nil {
			return nil, fmt.Errorf("store: 解析来源失败：%w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 遍历来源失败：%w", err)
	}
	return out, nil
}

// CleanupLimits 是清理条件；零值表示该条件不生效。
type CleanupLimits struct {
	RetentionDays   int
	MaxHistoryItems int
	MaxStorageBytes int64
	DryRun          bool
}

// CleanupResult 是清理结果。
type CleanupResult struct {
	Removed    int
	IDs        []int64
	FreedBytes int64
	Bytes      int64
	Orphans    int
}

type cleanupCandidate struct {
	id         int64
	contentKey string
	assetHash  string
	createdAt  int64
	lastUsedAt int64
}

// Cleanup 按保留天数、条数上限、磁盘上限裁剪历史，并回收因此失去引用的内容与孤儿 blob。
//
// 收藏与置顶项永不删除；加锁的也不进清理候选（日常看不见，清掉就找不回了）。
// 组引用的图片与旧版一样受保护。返回删除条数与真正可回收
// 字节。DryRun 只计算不落刀。
func (s *Store) Cleanup(ctx context.Context, limits CleanupLimits) (CleanupResult, error) {
	var out CleanupResult
	pool, err := s.cleanupCandidates(ctx)
	if err != nil {
		return out, err
	}

	selected := make([]cleanupCandidate, 0)
	selectedIDs := map[int64]bool{}
	add := func(item cleanupCandidate) {
		if selectedIDs[item.id] {
			return
		}
		selectedIDs[item.id] = true
		selected = append(selected, item)
	}

	if limits.RetentionDays > 0 {
		cutoff := s.clock() - int64(limits.RetentionDays)*24*3600*1000
		var expired []cleanupCandidate
		for _, item := range pool {
			if item.createdAt < cutoff {
				expired = append(expired, item)
			}
		}
		sort.Slice(expired, func(i, j int) bool { return expired[i].id < expired[j].id })
		for _, item := range expired {
			add(item)
		}
	}
	if limits.MaxHistoryItems > 0 {
		total, err := s.historyCount(ctx)
		if err != nil {
			return out, err
		}
		rest := restCleanupCandidates(pool, selectedIDs)
		remove := total - int64(len(selected)) - int64(limits.MaxHistoryItems)
		if remove < 0 {
			remove = 0
		}
		if remove > int64(len(rest)) {
			remove = int64(len(rest))
		}
		for _, item := range rest[:remove] {
			add(item)
		}
	}

	if limits.MaxStorageBytes > 0 {
		stored, err := s.storedBytes(ctx)
		if err != nil {
			return out, err
		}
		if stored > limits.MaxStorageBytes {
			rest := restCleanupCandidates(pool, selectedIDs)
			for len(rest) > 0 {
				freed, err := s.reclaimableBytes(ctx, selectedIDs)
				if err != nil {
					return out, err
				}
				if stored-freed <= limits.MaxStorageBytes {
					break
				}
				add(rest[0])
				rest = rest[1:]
			}
		}
	}

	unique := make([]cleanupCandidate, 0, len(selected))
	seen := map[int64]bool{}
	for _, item := range selected {
		if seen[item.id] {
			continue
		}
		seen[item.id] = true
		unique = append(unique, item)
	}
	sort.Slice(unique, func(i, j int) bool { return unique[i].id < unique[j].id })
	freed, err := s.reclaimableBytes(ctx, selectedIDs)
	if err != nil {
		return out, err
	}
	out.Removed = len(unique)
	out.IDs = make([]int64, 0, len(unique))
	for _, item := range unique {
		out.IDs = append(out.IDs, item.id)
	}
	out.FreedBytes = freed
	if limits.DryRun {
		out.Bytes, err = s.storedBytes(ctx)
		if err != nil {
			return out, err
		}
		return out, nil
	}

	for _, item := range unique {
		if _, err := s.db.ExecContext(ctx, "DELETE FROM history_tags WHERE history_id = ?", item.id); err != nil {
			return out, fmt.Errorf("store: 删除标签关联失败：%w", err)
		}
		if _, err := s.db.ExecContext(ctx, "DELETE FROM favorite_group_items WHERE history_id = ?", item.id); err != nil {
			return out, fmt.Errorf("store: 删除收藏分组关联失败：%w", err)
		}
		if _, err := s.db.ExecContext(ctx, "DELETE FROM history WHERE id = ?", item.id); err != nil {
			return out, fmt.Errorf("store: 删除历史失败：%w", err)
		}
	}
	if err := s.dropDeadContent(ctx); err != nil {
		return out, err
	}
	orphans, err := s.reapOrphanBlobs(ctx)
	if err != nil {
		return out, err
	}
	out.Orphans = orphans
	out.Bytes, err = s.storedBytes(ctx)
	if err != nil {
		return out, err
	}
	return out, nil
}

// cleanupCandidates 列出可清理的历史：排除收藏、置顶与组引用图片。
func (s *Store) cleanupCandidates(ctx context.Context) ([]cleanupCandidate, error) {
	groupHashes, err := s.groupHashes(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT id, content_key, asset_hash, created_at, last_used_at, favorite, pinned, locked FROM history")
	if err != nil {
		return nil, fmt.Errorf("store: 读取 history 失败：%w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]cleanupCandidate, 0)
	for rows.Next() {
		var (
			item     cleanupCandidate
			asset    sql.NullString
			favorite int
			pinned   int
			locked   int
		)
		if err := rows.Scan(&item.id, &item.contentKey, &asset, &item.createdAt, &item.lastUsedAt, &favorite, &pinned, &locked); err != nil {
			return nil, fmt.Errorf("store: 解析 history 失败：%w", err)
		}
		// 收藏、置顶、加锁的不进清理候选：锁住的日常看不见，被静悄悄清掉就找不回了。
		if favorite == 1 || pinned == 1 || locked == 1 {
			continue
		}
		if asset.Valid {
			item.assetHash = asset.String
		}
		if item.assetHash != "" && groupHashes[item.assetHash] {
			continue
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 遍历 history 失败：%w", err)
	}
	return out, nil
}

// restCleanupCandidates 返回尚未选中的候选，按最久未用在前、id 升序。
func restCleanupCandidates(pool []cleanupCandidate, selected map[int64]bool) []cleanupCandidate {
	rest := make([]cleanupCandidate, 0, len(pool))
	for _, item := range pool {
		if !selected[item.id] {
			rest = append(rest, item)
		}
	}
	sort.Slice(rest, func(i, j int) bool {
		if rest[i].lastUsedAt != rest[j].lastUsedAt {
			return rest[i].lastUsedAt < rest[j].lastUsedAt
		}
		return rest[i].id < rest[j].id
	})
	return rest
}

// dropDeadContent 删掉已无任何历史引用的 content 及其 parts。
func (s *Store) dropDeadContent(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, "SELECT key FROM content c WHERE NOT EXISTS (SELECT 1 FROM history h WHERE h.content_key = c.key)")
	if err != nil {
		return fmt.Errorf("store: 查询失效内容失败：%w", err)
	}
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return fmt.Errorf("store: 解析失效内容失败：%w", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("store: 遍历失效内容失败：%w", err)
	}
	rows.Close()
	for _, key := range keys {
		if _, err := s.db.ExecContext(ctx, "DELETE FROM content_part WHERE content_key = ?", key); err != nil {
			return fmt.Errorf("store: 清理 content_part 失败：%w", err)
		}
		if _, err := s.db.ExecContext(ctx, "DELETE FROM content WHERE key = ?", key); err != nil {
			return fmt.Errorf("store: 清理 content 失败：%w", err)
		}
	}
	return nil
}

// reapOrphanBlobs 删除不再被任何内容、历史图片、组引用的 blob 行与散落文件。
func (s *Store) reapOrphanBlobs(ctx context.Context) (int, error) {
	referenced, err := s.referencedBlobHashes(ctx)
	if err != nil {
		return 0, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT key FROM blob")
	if err != nil {
		return 0, fmt.Errorf("store: 读取 blob 失败：%w", err)
	}
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return 0, fmt.Errorf("store: 解析 blob 失败：%w", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("store: 遍历 blob 失败：%w", err)
	}
	rows.Close()

	orphans := 0
	for _, key := range keys {
		if referenced[key] {
			continue
		}
		file := filepath.Join(s.root, BlobDir, key+".bin")
		unlinked := false
		if err := os.Remove(file); err == nil {
			unlinked = true
		} else if errors.Is(err, os.ErrNotExist) {
			unlinked = true
		}
		if !unlinked {
			continue
		}
		if _, err := s.db.ExecContext(ctx, "DELETE FROM blob WHERE key = ?", key); err != nil {
			return orphans, fmt.Errorf("store: 删除 blob 行失败：%w", err)
		}
		orphans++
	}

	blobsDir := filepath.Join(s.root, BlobDir)
	entries, err := os.ReadDir(blobsDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return orphans, nil
		}
		return orphans, fmt.Errorf("store: 读取 blobs 目录失败：%w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".bin") {
			continue
		}
		hash := strings.TrimSuffix(name, ".bin")
		if !blobKeyRE.MatchString(hash) {
			continue
		}
		var exists int64
		err := s.db.QueryRowContext(ctx, "SELECT 1 FROM blob WHERE key = ?", hash).Scan(&exists)
		switch {
		case err == nil:
			continue
		case errors.Is(err, sql.ErrNoRows):
		default:
			return orphans, fmt.Errorf("store: 查询 blob 行失败：%w", err)
		}
		if referenced[hash] {
			continue
		}
		if err := os.Remove(filepath.Join(blobsDir, name)); err == nil {
			orphans++
		}
	}
	return orphans, nil
}

// referencedBlobHashes 汇总仍被 content_part、历史图片与组引用的 blob 键。
func (s *Store) referencedBlobHashes(ctx context.Context) (map[string]bool, error) {
	referenced := map[string]bool{}
	add := func(query string) error {
		rows, err := s.db.QueryContext(ctx, query)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var key sql.NullString
			if err := rows.Scan(&key); err != nil {
				return err
			}
			if key.Valid && key.String != "" {
				referenced[key.String] = true
			}
		}
		return rows.Err()
	}
	if err := add("SELECT DISTINCT blob_key AS key FROM content_part WHERE blob_key IS NOT NULL"); err != nil {
		return nil, fmt.Errorf("store: 读取内容 blob 引用失败：%w", err)
	}
	if err := add("SELECT DISTINCT asset_hash AS key FROM history WHERE asset_hash IS NOT NULL"); err != nil {
		return nil, fmt.Errorf("store: 读取图片引用失败：%w", err)
	}
	if err := add("SELECT DISTINCT thumb_hash AS key FROM history WHERE thumb_hash IS NOT NULL AND thumb_hash != ''"); err != nil {
		return nil, fmt.Errorf("store: 读取缩略图引用失败：%w", err)
	}
	if err := add("SELECT DISTINCT backup_hash AS key FROM history WHERE backup_hash IS NOT NULL AND backup_hash != ''"); err != nil {
		return nil, fmt.Errorf("store: 读取备份图引用失败：%w", err)
	}
	groups, err := s.groupHashes(ctx)
	if err != nil {
		return nil, err
	}
	for hash := range groups {
		referenced[hash] = true
	}
	return referenced, nil
}

// groupHashes 返回组资产里出现过的图片指纹。
func (s *Store) groupHashes(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT DISTINCT asset_hash FROM group_assets")
	if err != nil {
		return nil, fmt.Errorf("store: 读取组资产失败：%w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var hash sql.NullString
		if err := rows.Scan(&hash); err != nil {
			return nil, fmt.Errorf("store: 解析组资产失败：%w", err)
		}
		if hash.Valid && hash.String != "" {
			out[hash.String] = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 遍历组资产失败：%w", err)
	}
	return out, nil
}

// reclaimableBytes 计算删除 removeIDs 后真正可回收的 blob 字节：只有引用归零才算。
func (s *Store) reclaimableBytes(ctx context.Context, removeIDs map[int64]bool) (int64, error) {
	aliveContent := map[string]bool{}
	referenced := map[string]bool{}
	rows, err := s.db.QueryContext(ctx, "SELECT id, content_key, asset_hash, thumb_hash, backup_hash FROM history")
	if err != nil {
		return 0, fmt.Errorf("store: 读取 history 失败：%w", err)
	}
	for rows.Next() {
		var (
			id         int64
			contentKey string
			asset      sql.NullString
			thumb      sql.NullString
			backup     sql.NullString
		)
		if err := rows.Scan(&id, &contentKey, &asset, &thumb, &backup); err != nil {
			rows.Close()
			return 0, fmt.Errorf("store: 解析 history 失败：%w", err)
		}
		if removeIDs[id] {
			continue
		}
		aliveContent[contentKey] = true
		for _, value := range []sql.NullString{asset, thumb, backup} {
			if value.Valid && value.String != "" {
				referenced[value.String] = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("store: 遍历 history 失败：%w", err)
	}
	rows.Close()

	parts, err := s.db.QueryContext(ctx, "SELECT content_key, blob_key FROM content_part WHERE blob_key IS NOT NULL")
	if err != nil {
		return 0, fmt.Errorf("store: 读取内容 part 失败：%w", err)
	}
	for parts.Next() {
		var (
			contentKey string
			blobKey    sql.NullString
		)
		if err := parts.Scan(&contentKey, &blobKey); err != nil {
			parts.Close()
			return 0, fmt.Errorf("store: 解析内容 part 失败：%w", err)
		}
		if aliveContent[contentKey] && blobKey.Valid && blobKey.String != "" {
			referenced[blobKey.String] = true
		}
	}
	if err := parts.Err(); err != nil {
		parts.Close()
		return 0, fmt.Errorf("store: 遍历内容 part 失败：%w", err)
	}
	parts.Close()

	groups, err := s.groupHashes(ctx)
	if err != nil {
		return 0, err
	}
	for hash := range groups {
		referenced[hash] = true
	}

	blobs, err := s.db.QueryContext(ctx, "SELECT key, size FROM blob")
	if err != nil {
		return 0, fmt.Errorf("store: 读取 blob 失败：%w", err)
	}
	defer func() { _ = blobs.Close() }()
	var freed int64
	for blobs.Next() {
		var (
			key  string
			size int64
		)
		if err := blobs.Scan(&key, &size); err != nil {
			return 0, fmt.Errorf("store: 解析 blob 失败：%w", err)
		}
		if referenced[key] {
			continue
		}
		freed += size
	}
	if err := blobs.Err(); err != nil {
		return 0, fmt.Errorf("store: 遍历 blob 失败：%w", err)
	}
	return freed, nil
}

func (s *Store) historyCount(ctx context.Context) (int64, error) {
	var n int64
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM history").Scan(&n); err != nil {
		return 0, fmt.Errorf("store: 统计 history 失败：%w", err)
	}
	return n, nil
}

func (s *Store) storedBytes(ctx context.Context) (int64, error) {
	var total sql.NullInt64
	if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(SUM(size),0) FROM blob").Scan(&total); err != nil {
		return 0, fmt.Errorf("store: 统计 blob 失败：%w", err)
	}
	if !total.Valid {
		return 0, nil
	}
	return total.Int64, nil
}

func (s *Store) clock() int64 {
	if s.now != nil {
		return s.now()
	}
	return time.Now().UnixMilli()
}

// panelHistoryColumns 是 PanelOrdered/historyRow 的固定查询列。
const panelHistoryColumns = "SELECT h.id, h.content_key, h.kind, h.asset_hash, h.source, h.source_path, h.text, h.preview, h.files, h.width, h.height, h.thumb_hash, h.backup_hash, h.panel_order, h.note, h.favorite, h.pinned, h.locked, h.created_at, h.last_used_at, (SELECT json_group_array(t.name) FROM history_tags ht JOIN tags t ON t.id = ht.tag_id WHERE ht.history_id = h.id) AS tags"

// PanelOrdered 返回便签墙上的行：panel_order > 0，按格位、id 升序。
func (s *Store) PanelOrdered(ctx context.Context) ([]HistoryRow, error) {
	rows, err := s.db.QueryContext(ctx, panelHistoryColumns+" FROM history h WHERE h.panel_order > 0 ORDER BY h.panel_order, h.id")
	if err != nil {
		return nil, fmt.Errorf("store: 查询便签墙失败：%w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]HistoryRow, 0)
	for rows.Next() {
		row, err := scanHistoryRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 遍历便签墙失败：%w", err)
	}
	return out, nil
}

// SetPanelOrder 把一条记录放到指定格位（1..PanelMax）。
//
// 越界、记录不存在、进不了面板或格位已被占用时报错。旧版没有单格放置接口，
// 这里沿用 applyLayout 的校验：格位必须是 1..9 的整数，且不允许重复。
func (s *Store) SetPanelOrder(ctx context.Context, id int64, order int) error {
	if id <= 0 {
		return errors.New("store: 记录标识无效")
	}
	if order < 1 || order > clipboard.PanelMax {
		return fmt.Errorf("store: 便签墙格位无效：%d", order)
	}
	row, err := s.historyRow(ctx, id)
	if err != nil {
		return err
	}
	if _, ok := clipboard.PanelKindOf(clipboard.PanelRow{Kind: row.Kind, Files: row.Files, Text: row.Text}); !ok {
		return errors.New("store: 这条贴不上便签墙")
	}
	var occupant int64
	err = s.db.QueryRowContext(ctx, "SELECT id FROM history WHERE panel_order = ? AND id != ?", order, id).Scan(&occupant)
	switch {
	case err == nil:
		return fmt.Errorf("store: 便签墙第 %d 格已被占用", order)
	case errors.Is(err, sql.ErrNoRows):
	default:
		return fmt.Errorf("store: 查询格位失败：%w", err)
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE history SET panel_order = ? WHERE id = ?", order, id); err != nil {
		return fmt.Errorf("store: 更新格位失败：%w", err)
	}
	return nil
}

// ClearPanelOrder 把一条记录从便签墙拿下来（panel_order = 0）；本来就不在墙上时无操作。
func (s *Store) ClearPanelOrder(ctx context.Context, id int64) error {
	if id <= 0 {
		return errors.New("store: 记录标识无效")
	}
	var current int64
	err := s.db.QueryRowContext(ctx, "SELECT panel_order FROM history WHERE id = ?", id).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("store: 记录不存在")
	}
	if err != nil {
		return fmt.Errorf("store: 查询记录失败：%w", err)
	}
	if current == 0 {
		return nil
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE history SET panel_order = 0 WHERE id = ?", id); err != nil {
		return fmt.Errorf("store: 更新格位失败：%w", err)
	}
	return nil
}

func (s *Store) historyRow(ctx context.Context, id int64) (HistoryRow, error) {
	row, err := scanHistoryRow(s.db.QueryRowContext(ctx, panelHistoryColumns+" FROM history h WHERE h.id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return HistoryRow{}, errors.New("store: 记录不存在")
	}
	return row, err
}

// scanHistoryRow 把 panelHistoryColumns 的一行解析成 HistoryRow。
func scanHistoryRow(scanner interface{ Scan(dest ...any) error }) (HistoryRow, error) {
	var (
		id, width, height, panelOrder, createdAt, lastUsedAt             int64
		contentKey, kind, source, sourcePath, text, preview, files, note string
		thumb, backup                                                    string
		asset                                                            sql.NullString
		tags                                                             sql.NullString
		favorite, pinned, locked                                              int
	)
	if err := scanner.Scan(&id, &contentKey, &kind, &asset, &source, &sourcePath, &text, &preview, &files,
		&width, &height, &thumb, &backup, &panelOrder, &note, &favorite, &pinned, &locked, &createdAt, &lastUsedAt, &tags); err != nil {
		return HistoryRow{}, err
	}
	row := HistoryRow{
		ID: id, Kind: kind, Source: source, SourcePath: sourcePath,
		Text: text, Preview: preview, Files: parseFilesJSON(files),
		Width: width, Height: height, Note: note,
		Favorite: favorite == 1, Pinned: pinned == 1, Locked: locked == 1,
		PanelOrder: panelOrder, CreatedAt: createdAt, LastUsedAt: lastUsedAt,
		Tags: []string{},
	}
	if thumb != "" {
		row.ThumbHash = &thumb
	}
	if backup != "" {
		row.BackupHash = &backup
	}
	if asset.Valid && asset.String != "" {
		value := asset.String
		row.AssetHash = &value
	}
	if tags.Valid {
		if err := json.Unmarshal([]byte(tags.String), &row.Tags); err != nil {
			return HistoryRow{}, fmt.Errorf("store: 解析标签失败：%w", err)
		}
	}
	return row, nil
}

// ReadBlob 按 64 位小写 sha256 内容键读回归档字节：校验 key、大小上限与内容 hash，
// 缺失、超限或内容不符时报错且不返回半截数据。
func (s *Store) ReadBlob(ctx context.Context, hash string) ([]byte, error) {
	return s.Blobs().Read(ctx, hash)
}
