package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"goapp/internal/clipboard"
)

// —— 一摞记录 ——
// 一摞（连续复制攒成的一组）成型时记一条，成员是对剪贴板历史的引用：
// Key 是 history.content_key；图片另有 Asset（png 原件 sha256），按图匹配历史行。
// 成员里还带一份 Kind/Preview 快照，单条历史被删后摞记录仍能看出原来是啥。
// 删摞记录不删单条历史；删单条历史不删摞记录里的引用（查不到历史行即视为已删除）。

type StashMember struct {
	Key     string `json:"key"`
	Asset   string `json:"asset,omitempty"`
	Kind    string `json:"kind"`
	Preview string `json:"preview,omitempty"`
}

type StashGroupRow struct {
	ID        int64
	CreatedAt int64
	UpdatedAt int64
	Members   []StashMember
	Summary   string
}

type StashListFilter struct {
	Query    string
	Page     int
	PageSize int
}

type StashListResult struct {
	Rows     []StashGroupRow
	Total    int64
	Page     int
	PageSize int
	Pages    int
	Offset   int
}

// StashRef 是一条历史属于哪一摞、排第几。
type StashRef struct {
	GroupID int64
	Pos     int
	Count   int
}

// StashIndex 供历史列表标注用：内容键与图片指纹各自指向最近的摞。
type StashIndex struct {
	byKey   map[string]StashRef
	byAsset map[string]StashRef
}

func (ix StashIndex) Lookup(key, asset string) (StashRef, bool) {
	if asset != "" {
		if ref, ok := ix.byAsset[asset]; ok {
			return ref, true
		}
	}
	if key != "" {
		if ref, ok := ix.byKey[key]; ok {
			return ref, true
		}
	}
	return StashRef{}, false
}

func stashGroupSummary(members []StashMember) string {
	images, texts, files := 0, 0, 0
	textParts := make([]string, 0, len(members))
	for _, m := range members {
		switch m.Kind {
		case "image":
			images++
		case "files":
			files++
		default:
			texts++
			if p := strings.TrimSpace(m.Preview); p != "" {
				textParts = append(textParts, p)
			}
		}
	}
	parts := make([]string, 0, 4)
	parts = append(parts, fmt.Sprintf("%d 项", len(members)))
	if images > 0 {
		parts = append(parts, fmt.Sprintf("%d 张图片", images))
	}
	if texts > 0 {
		parts = append(parts, fmt.Sprintf("%d 段文字", texts))
	}
	if files > 0 {
		parts = append(parts, fmt.Sprintf("%d 个文件", files))
	}
	summary := strings.Join(parts, " · ")
	if len(textParts) > 0 {
		joined := strings.Join(textParts, " ")
		runes := []rune(joined)
		if len(runes) > 300 {
			joined = string(runes[:300]) + "…"
		}
		summary += " · " + joined
	}
	return summary
}

func encodeStashMembers(members []StashMember) (string, error) {
	if members == nil {
		members = []StashMember{}
	}
	raw, err := json.Marshal(members)
	if err != nil {
		return "", fmt.Errorf("store: 序列化一摞成员失败：%w", err)
	}
	return string(raw), nil
}

func parseStashMembers(raw string) ([]StashMember, error) {
	if strings.TrimSpace(raw) == "" {
		return []StashMember{}, nil
	}
	var members []StashMember
	if err := json.Unmarshal([]byte(raw), &members); err != nil {
		return nil, fmt.Errorf("store: 解析一摞成员失败：%w", err)
	}
	if members == nil {
		members = []StashMember{}
	}
	return members, nil
}

// RewriteStashMemberKey 历史记录改文字后内容键变了：把摞记录里指向旧键的成员改成新键并刷新摘要。
// updated_at 不动，改文字不把旧摞顶到最前。
func (s *Store) RewriteStashMemberKey(ctx context.Context, oldKey, newKey, preview string) error {
	if oldKey == "" || newKey == "" || oldKey == newKey {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: 开始事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, "SELECT id, members FROM stash_groups")
	if err != nil {
		return fmt.Errorf("store: 查询一摞记录失败：%w", err)
	}
	type pending struct {
		id      int64
		members []StashMember
	}
	var updates []pending
	for rows.Next() {
		var (
			id  int64
			raw string
		)
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return fmt.Errorf("store: 解析一摞记录失败：%w", err)
		}
		members, err := parseStashMembers(raw)
		if err != nil {
			rows.Close()
			return err
		}
		changed := false
		for i := range members {
			if members[i].Key == oldKey {
				members[i].Key = newKey
				if preview != "" {
					members[i].Preview = preview
				}
				changed = true
			}
		}
		if changed {
			updates = append(updates, pending{id: id, members: members})
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("store: 遍历一摞记录失败：%w", err)
	}
	rows.Close()
	for _, u := range updates {
		encoded, err := encodeStashMembers(u.members)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE stash_groups SET members = ?, summary = ? WHERE id = ?",
			encoded, stashGroupSummary(u.members), u.id); err != nil {
			return fmt.Errorf("store: 更新一摞记录失败：%w", err)
		}
	}
	return tx.Commit()
}

// CreateStashGroup 记一条新的摞记录，返回 id。
func (s *Store) CreateStashGroup(ctx context.Context, members []StashMember, now int64) (int64, error) {
	if len(members) == 0 {
		return 0, errors.New("store: 一摞不能是空的")
	}
	encoded, err := encodeStashMembers(members)
	if err != nil {
		return 0, err
	}
	result, err := s.db.ExecContext(ctx,
		"INSERT INTO stash_groups (created_at, updated_at, members, summary) VALUES (?, ?, ?, ?)",
		now, now, encoded, stashGroupSummary(members))
	if err != nil {
		return 0, fmt.Errorf("store: 写入一摞记录失败：%w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("store: 读取一摞记录 id 失败：%w", err)
	}
	return id, nil
}

// UpdateStashGroup 更新一条摞记录的成员；记录已经不在时返回 false。
func (s *Store) UpdateStashGroup(ctx context.Context, id int64, members []StashMember, now int64) (bool, error) {
	if id <= 0 {
		return false, errors.New("store: 一摞记录 id 无效")
	}
	if len(members) == 0 {
		return false, errors.New("store: 一摞不能是空的")
	}
	encoded, err := encodeStashMembers(members)
	if err != nil {
		return false, err
	}
	result, err := s.db.ExecContext(ctx,
		"UPDATE stash_groups SET updated_at = ?, members = ?, summary = ? WHERE id = ?",
		now, encoded, stashGroupSummary(members), id)
	if err != nil {
		return false, fmt.Errorf("store: 更新一摞记录失败：%w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: 更新一摞记录失败：%w", err)
	}
	return affected > 0, nil
}

// DeleteStashGroup 删掉一条摞记录；不动历史里的单条。
func (s *Store) DeleteStashGroup(ctx context.Context, id int64) (bool, error) {
	if id <= 0 {
		return false, errors.New("store: 一摞记录 id 无效")
	}
	result, err := s.db.ExecContext(ctx, "DELETE FROM stash_groups WHERE id = ?", id)
	if err != nil {
		return false, fmt.Errorf("store: 删除一摞记录失败：%w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("store: 删除一摞记录失败：%w", err)
	}
	return affected > 0, nil
}

func scanStashGroup(scanner interface{ Scan(...any) error }) (StashGroupRow, error) {
	var (
		row              StashGroupRow
		members, summary string
	)
	if err := scanner.Scan(&row.ID, &row.CreatedAt, &row.UpdatedAt, &members, &summary); err != nil {
		return StashGroupRow{}, err
	}
	parsed, err := parseStashMembers(members)
	if err != nil {
		return StashGroupRow{}, err
	}
	row.Members = parsed
	row.Summary = summary
	return row, nil
}

// GetStashGroup 按 id 读一条摞记录；不存在返回 nil。
func (s *Store) GetStashGroup(ctx context.Context, id int64) (*StashGroupRow, error) {
	row, err := scanStashGroup(s.db.QueryRowContext(ctx,
		"SELECT id, created_at, updated_at, members, summary FROM stash_groups WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("store: 读取一摞记录失败：%w", err)
	}
	return &row, nil
}

// ListStashGroups 按最近更新倒序列出摞记录，可按摘要搜索。
func (s *Store) ListStashGroups(ctx context.Context, filter StashListFilter) (StashListResult, error) {
	where := ""
	var args []any
	if like, ok := clipboard.NormalizeQuery(filter.Query); ok {
		where = ` WHERE summary LIKE ? ESCAPE '\'`
		args = append(args, "%"+like+"%")
	}
	var total int64
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM stash_groups"+where, args...).Scan(&total); err != nil {
		return StashListResult{}, fmt.Errorf("store: 统计一摞记录失败：%w", err)
	}
	window, err := clipboard.PageWindow(total, filter.Page)
	if err != nil {
		return StashListResult{}, fmt.Errorf("store: 分页失败：%w", err)
	}
	size := filter.PageSize
	if size < 1 || size > 100 {
		size = window.PageSize
	}
	queryArgs := append(append([]any(nil), args...), size, window.Offset)
	rows, err := s.db.QueryContext(ctx,
		"SELECT id, created_at, updated_at, members, summary FROM stash_groups"+where+
			" ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?", queryArgs...)
	if err != nil {
		return StashListResult{}, fmt.Errorf("store: 查询一摞记录失败：%w", err)
	}
	defer func() { _ = rows.Close() }()
	list := make([]StashGroupRow, 0)
	for rows.Next() {
		row, err := scanStashGroup(rows)
		if err != nil {
			return StashListResult{}, fmt.Errorf("store: 解析一摞记录失败：%w", err)
		}
		list = append(list, row)
	}
	if err := rows.Err(); err != nil {
		return StashListResult{}, fmt.Errorf("store: 遍历一摞记录失败：%w", err)
	}
	return StashListResult{Rows: list, Total: total, Page: window.Page, PageSize: size, Pages: window.Pages, Offset: window.Offset}, nil
}

// StashIndex 读全部摞记录，算每个内容键/图片指纹最近属于哪一摞。
// 同一内容进过两摞时取最近更新的那一摞。
func (s *Store) StashIndex(ctx context.Context) (StashIndex, error) {
	index := StashIndex{byKey: map[string]StashRef{}, byAsset: map[string]StashRef{}}
	rows, err := s.db.QueryContext(ctx, "SELECT id, members FROM stash_groups ORDER BY updated_at DESC, id DESC")
	if err != nil {
		return index, fmt.Errorf("store: 查询一摞记录失败：%w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			id         int64
			rawMembers string
		)
		if err := rows.Scan(&id, &rawMembers); err != nil {
			return index, fmt.Errorf("store: 解析一摞记录失败：%w", err)
		}
		members, err := parseStashMembers(rawMembers)
		if err != nil {
			return index, err
		}
		for i, member := range members {
			ref := StashRef{GroupID: id, Pos: i + 1, Count: len(members)}
			if member.Asset != "" {
				if _, exists := index.byAsset[member.Asset]; !exists {
					index.byAsset[member.Asset] = ref
				}
			}
			if member.Key != "" {
				if _, exists := index.byKey[member.Key]; !exists {
					index.byKey[member.Key] = ref
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return index, fmt.Errorf("store: 遍历一摞记录失败：%w", err)
	}
	return index, nil
}

const historyMemberColumns = `SELECT h.id, h.content_key, h.kind, h.asset_hash, h.source, h.source_path,
h.text, h.preview, h.files, h.width, h.height, h.thumb_hash, h.backup_hash, h.panel_order,
h.note, h.favorite, h.pinned, h.locked, h.created_at, h.last_used_at
FROM history h `

func scanHistoryMember(scanner interface{ Scan(...any) error }) (*HistoryRow, error) {
	var (
		row                                        HistoryRow
		contentKey, kind, source, sourcePath, text string
		preview, files, note, thumb, backup        string
		asset                                      sql.NullString
		favorite, pinned, locked                   int
	)
	if err := scanner.Scan(&row.ID, &contentKey, &kind, &asset, &source, &sourcePath, &text, &preview, &files,
		&row.Width, &row.Height, &thumb, &backup, &row.PanelOrder, &note, &favorite, &pinned, &locked,
		&row.CreatedAt, &row.LastUsedAt); err != nil {
		return nil, err
	}
	row.ContentKey = contentKey
	row.Kind = kind
	row.Source = source
	row.SourcePath = sourcePath
	row.Text = text
	row.Preview = preview
	row.Files = parseFilesJSON(files)
	row.Note = note
	row.Favorite = favorite == 1
	row.Pinned = pinned == 1
	row.Locked = locked == 1
	row.Tags = []string{}
	if thumb != "" {
		value := thumb
		row.ThumbHash = &value
	}
	if backup != "" {
		value := backup
		row.BackupHash = &value
	}
	if asset.Valid && asset.String != "" {
		value := asset.String
		row.AssetHash = &value
	}
	return &row, nil
}

// HistoryByAssetOrKey 给摞成员找对应的历史行：图片先按原件指纹，找不到再按内容键。
// 找不到返回 nil（成员在历史里已被删）。
func (s *Store) HistoryByAssetOrKey(ctx context.Context, asset, key string) (*HistoryRow, error) {
	if asset != "" {
		row, err := scanHistoryMember(s.db.QueryRowContext(ctx,
			historyMemberColumns+"WHERE h.asset_hash = ? ORDER BY h.last_used_at DESC, h.id DESC LIMIT 1", asset))
		if err == nil {
			return row, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("store: 按图片查历史失败：%w", err)
		}
	}
	if key != "" {
		row, err := scanHistoryMember(s.db.QueryRowContext(ctx,
			historyMemberColumns+"WHERE h.content_key = ? ORDER BY h.id DESC LIMIT 1", key))
		if err == nil {
			return row, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("store: 按内容键查历史失败：%w", err)
		}
	}
	return nil, nil
}

// stashHistoryLookupChunk 限制一次 IN/VALUES 查询的变量数，保持按组批查有界。
const stashHistoryLookupChunk = 200

// HistoryByAssetOrKeyBatch 给一批摞成员找对应历史行，语义与 HistoryByAssetOrKey 相同：
// 先按原件指纹（同指纹取 last_used_at 最新、id 最大），找不到再按内容键（取 id 最大）；
// 缺失给 nil。返回顺序与入参一致；只做按块查询，不建常驻索引。
// 每个键先用参数化 VALUES + 关联索引子查询 ORDER BY ... LIMIT 1 只取唯一目标 ID，
// 再按 ID 取详情，不会把同 asset 的全部历史行（含附带文本）拉回 Go。
func (s *Store) HistoryByAssetOrKeyBatch(ctx context.Context, members []StashMember) ([]*HistoryRow, error) {
	out := make([]*HistoryRow, len(members))
	if len(members) == 0 {
		return out, nil
	}
	assets := make([]string, 0, len(members))
	seenAsset := make(map[string]bool, len(members))
	for _, m := range members {
		if m.Asset == "" || seenAsset[m.Asset] {
			continue
		}
		seenAsset[m.Asset] = true
		assets = append(assets, m.Asset)
	}
	byAsset := make(map[string]*HistoryRow, len(assets))
	for start := 0; start < len(assets); start += stashHistoryLookupChunk {
		end := min(start+stashHistoryLookupChunk, len(assets))
		found, err := s.historyLatestRows(ctx, "asset_hash", assets[start:end])
		if err != nil {
			return nil, err
		}
		for value, row := range found {
			byAsset[value] = row
		}
	}
	keys := make([]string, 0, len(members))
	seenKey := make(map[string]bool, len(members))
	needKey := make([]bool, len(members))
	for i, m := range members {
		if m.Asset != "" {
			if _, ok := byAsset[m.Asset]; ok {
				continue
			}
		}
		needKey[i] = true
		if m.Key == "" || seenKey[m.Key] {
			continue
		}
		seenKey[m.Key] = true
		keys = append(keys, m.Key)
	}
	byKey := make(map[string]*HistoryRow, len(keys))
	for start := 0; start < len(keys); start += stashHistoryLookupChunk {
		end := min(start+stashHistoryLookupChunk, len(keys))
		found, err := s.historyLatestRows(ctx, "content_key", keys[start:end])
		if err != nil {
			return nil, err
		}
		for value, row := range found {
			byKey[value] = row
		}
	}
	for i, m := range members {
		if !needKey[i] {
			out[i] = byAsset[m.Asset]
			continue
		}
		if m.Key != "" {
			out[i] = byKey[m.Key]
		}
	}
	return out, nil
}

// historyLatestRows 按单个键列表取每键唯一最新历史行：先取目标 ID，再按 ID 取详情。
func (s *Store) historyLatestRows(ctx context.Context, column string, values []string) (map[string]*HistoryRow, error) {
	rows := make(map[string]*HistoryRow, len(values))
	if len(values) == 0 {
		return rows, nil
	}
	ids, err := s.historyLatestIDs(ctx, column, values)
	if err != nil {
		return nil, err
	}
	unique := make([]int64, 0, len(ids))
	seen := make(map[int64]bool, len(ids))
	for _, value := range values {
		id, ok := ids[value]
		if !ok || seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	details, err := s.historyRowsByIDs(ctx, unique)
	if err != nil {
		return nil, err
	}
	for _, value := range values {
		id, ok := ids[value]
		if !ok {
			continue
		}
		if row := details[id]; row != nil {
			rows[value] = row
		}
	}
	return rows, nil
}

// historyLatestIDs 用参数化 VALUES + 关联索引子查询为每个键取唯一目标 ID；
// 未命中时目标 ID 为 NULL（不返回该键）。column 只用内部常量。
func (s *Store) historyLatestIDs(ctx context.Context, column string, values []string) (map[string]int64, error) {
	if len(values) == 0 {
		return map[string]int64{}, nil
	}
	order := ""
	switch column {
	case "asset_hash":
		order = "h.last_used_at DESC, h.id DESC"
	case "content_key":
		order = "h.id DESC"
	default:
		return nil, errors.New("store: 批量查询列无效")
	}
	var b strings.Builder
	b.WriteString("WITH wanted(value) AS (VALUES ")
	for i := range values {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString("(?)")
	}
	b.WriteString(") SELECT wanted.value, (SELECT h.id FROM history h WHERE h.")
	b.WriteString(column)
	b.WriteString(" = wanted.value ORDER BY ")
	b.WriteString(order)
	b.WriteString(" LIMIT 1) FROM wanted")
	args := make([]any, len(values))
	for i, value := range values {
		args[i] = value
	}
	rows, err := s.db.QueryContext(ctx, b.String(), args...)
	if err != nil {
		return nil, fmt.Errorf("store: 批量查历史目标失败：%w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]int64, len(values))
	for rows.Next() {
		var value string
		var id sql.NullInt64
		if err := rows.Scan(&value, &id); err != nil {
			return nil, fmt.Errorf("store: 解析历史目标失败：%w", err)
		}
		if id.Valid {
			out[value] = id.Int64
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 遍历历史目标失败：%w", err)
	}
	return out, nil
}

// historyRowsByIDs 只按已确定的目标 ID 取详情，调用方保证 ids 不超过分块上限。
func (s *Store) historyRowsByIDs(ctx context.Context, ids []int64) (map[int64]*HistoryRow, error) {
	out := make(map[int64]*HistoryRow, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, historyMemberColumns+"WHERE h.id IN ("+placeholders+")", args...)
	if err != nil {
		return nil, fmt.Errorf("store: 批量查历史详情失败：%w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		row, err := scanHistoryMember(rows)
		if err != nil {
			return nil, fmt.Errorf("store: 解析历史详情失败：%w", err)
		}
		out[row.ID] = row
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 遍历历史详情失败：%w", err)
	}
	return out, nil
}
