package store

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"goapp/internal/clipboard"
)

const (
	// InlineLimit 与 main/clipboard-store-worker.cjs 的 INLINE_LIMIT 一致。
	InlineLimit = 64 * 1024
	// DefaultQuotaLimit 与旧 worker 默认配额一致。
	DefaultQuotaLimit int64 = 2 * 1024 * 1024 * 1024
	// emptyFilesJSON 对应旧版 filesOf 为空时的 JSON.stringify([])。
	emptyFilesJSON = "[]"
	// filesJSONInlineLimit 是 CF_HDROP 路径 JSON 的内联长度上限：size 按 rune 计
	// （每项 +1），JSON 最坏把每个 rune 转义成 \uXXXX（6 字节），再留每项引号/逗号
	// 与方括号余量。
	filesJSONInlineLimit = 6*clipboard.MaxFileChars + 4*clipboard.MaxFileItems + 4
)

// listKinds 与旧 core/clipboard-model.cjs 的 KINDS 一致。
var listKinds = map[string]bool{"text": true, "link": true, "image": true, "files": true}

// supportedRecordFormats 是本刀支持的录制格式：CF_UNICODETEXT 文本、HTML、RTF、
// CF_HDROP 文件列表、PNG、DIB。
var supportedRecordFormats = map[string]bool{"text": true, "html": true, "rtf": true, "files": true, "png": true, "dib": true}

// RecordEntry 是一个录制项：格式 + 原始字节或路径。
//
// files 只带 Paths（不读取路径指向的真实文件）；其余格式只带 Bytes。
type RecordEntry struct {
	Format string
	Bytes  []byte
	Paths  []string
}

// RecordInput 是录制输入。
//
// Entries 为多格式输入；Bytes 是单条 CF_UNICODETEXT 快捷方式（与 Entries 二选一，
// Entries 优先）。Prepared 是已经过 PrepareRecord 校验归一的同一批负载，给了就不再
// 重复归一与哈希（字段不导出，不能自制）。Source/SourcePath 原样保留。AssetHash 是
// 可选图片原件指纹，空则按 PNG 字节计算。QuotaLimit 为存储配额，<=0 用 DefaultQuotaLimit。
type RecordInput struct {
	Entries    []RecordEntry
	Bytes      []byte
	Prepared   *PreparedRecord
	Source     string
	SourcePath string
	AssetHash  string
	QuotaLimit int64
	Now        func() int64
}

// PreparedRecord 是按录制规则完整校验、归一好的负载。字段不导出，只能由 PrepareRecord
// 生成；调用方拿不到也伪造不了内容键，落库时仍会拒绝零值。
type PreparedRecord struct {
	normalized []clipboard.Normalized
	key        string
	class      clipboard.Class
}

// Key 返回这次负载的内容去重键（与入库 content_key 相同）。
func (p PreparedRecord) Key() string { return p.key }

func (p PreparedRecord) valid() bool { return len(p.normalized) > 0 && p.key != "" }

// PrepareRecord 用与 Record 完全相同的规则校验 entries。同一份剪贴板负载在落库前
// 需要内容键（自复制过滤、一摞成员）时先调它，再把结果交给 Record 走 RecordInput.Prepared。
func PrepareRecord(entries []RecordEntry) (PreparedRecord, error) {
	if len(entries) == 0 {
		return PreparedRecord{}, errors.New("store: 录制内容为空")
	}
	raw := make([]clipboard.Entry, 0, len(entries))
	for _, entry := range entries {
		if !supportedRecordFormats[entry.Format] {
			return PreparedRecord{}, fmt.Errorf("store: 本版本不支持格式 %q", entry.Format)
		}
		if entry.Format == "files" && (entry.Bytes != nil || entry.Paths == nil) {
			return PreparedRecord{}, errors.New("store: files 仅支持路径")
		}
		if entry.Format != "files" && (entry.Paths != nil || entry.Bytes == nil) {
			return PreparedRecord{}, fmt.Errorf("store: %s 仅支持字节负载", entry.Format)
		}
		raw = append(raw, clipboard.Entry{Key: entry.Format, Bytes: entry.Bytes, Paths: entry.Paths})
	}
	normalized, err := clipboard.NormalizeEntries(raw)
	if err != nil {
		return PreparedRecord{}, fmt.Errorf("store: 负载无效：%w", err)
	}
	return PreparedRecord{
		normalized: normalized,
		key:        clipboard.DedupeKey(normalized),
		class:      clipboard.Classify(normalized),
	}, nil
}

// RecordResult 是录制结果。
type RecordResult struct {
	ID        int64
	Key       string
	Duplicate bool
}

// HistoryRow 是历史列表的一行，字段与旧 parseRow 一一对应；
// ThumbHash/BackupHash/AssetHash 为空时保持 nil（旧版返回 null）。
type HistoryRow struct {
	ID         int64
	ContentKey string
	Kind       string
	Source     string
	SourcePath string
	Text       string
	Preview    string
	Files      []string
	Width      int64
	Height     int64
	ThumbHash  *string
	BackupHash *string
	AssetHash  *string
	Note       string
	Favorite   bool
	Pinned     bool
	Locked     bool
	PanelOrder int64
	CreatedAt  int64
	LastUsedAt int64
	Tags       []string
}

// ContentPart 是 contentOf 的一个部分：内联字节或 blob key（此处一并解出 Bytes）。
type ContentPart struct {
	Format  string
	Size    int64
	Bytes   []byte
	BlobKey string
	Paths   []string
}

// Content 是 contentOf 的返回。
type Content struct {
	Key       string
	Kind      string
	AssetHash *string
	Parts     []ContentPart
}

// ListFilter 是只读列表的过滤条件，零值表示不过滤。
// FavoriteGroup：0 不按分组筛，-1 只看默认分组（没挂任何自定义分组的收藏），正数是某个自定义分组。
type ListFilter struct {
	Query         string
	Kind          string
	Source        string
	Tag           string
	Favorite      bool
	FavoriteGroup int64
	Page          int
	PageSize      int
}

// ListResult 与旧 list 的返回字段一致：pageSize 是实际使用的每页条数。
type ListResult struct {
	Rows     []HistoryRow
	Total    int64
	Page     int
	PageSize int
	Pages    int
	Offset   int
}

// Record 记录一条剪贴板内容：文本/链接、超过内联阈值的大文本、PNG/DIB。
//
// 顺序：先校验全部输入，再按旧契约把原件写到 blobs/，最后在同一 SQL 事务里
// 登记 content/content_part/blob/history。事务失败时文件留在盘上待以后显式对账，
// 本刀不自动删、不扫真实数据。
func (s *Store) Record(ctx context.Context, in RecordInput) (RecordResult, error) {
	var prepared PreparedRecord
	if in.Prepared != nil {
		if !in.Prepared.valid() {
			return RecordResult{}, errors.New("store: 录制负载未校验")
		}
		prepared = *in.Prepared
	} else {
		entries := in.Entries
		if len(entries) == 0 && in.Bytes != nil {
			entries = []RecordEntry{{Format: "text", Bytes: in.Bytes}}
		}
		var err error
		prepared, err = PrepareRecord(entries)
		if err != nil {
			return RecordResult{}, err
		}
	}
	normalized, key, class := prepared.normalized, prepared.key, prepared.class

	var width, height int64
	if png, ok := findFormat(normalized, "png"); ok {
		var err error
		width, height, err = pngSize(png.Bytes)
		if err != nil {
			return RecordResult{}, err
		}
	}
	storedHash, err := resolveStoredHash(in.AssetHash, normalized)
	if err != nil {
		return RecordResult{}, err
	}
	text := previewTextOf(normalized)
	preview := previewText(text)
	clock := in.Now
	if clock == nil {
		clock = func() int64 { return time.Now().UnixMilli() }
	}
	stamp := clock()
	quota := in.QuotaLimit
	if quota <= 0 {
		quota = DefaultQuotaLimit
	}

	// 校验全部输入后再开事务：重复、blob 行大小冲突、配额都在同一 tx 内查。
	// 同 Store 单连接下这些检查与登记串行；不声称跨进程保证。
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return RecordResult{}, fmt.Errorf("store: 开始录制事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	duplicate, err := contentExistsTx(ctx, tx, key)
	if err != nil {
		return RecordResult{}, err
	}

	parts := planParts(normalized)
	if duplicate {
		parts = nil
	} else {
		// SQL blob 行大小冲突必须在落盘前报错。
		for _, part := range parts {
			if part.blobKey == "" {
				continue
			}
			var existingSize int64
			err := tx.QueryRowContext(ctx, "SELECT size FROM blob WHERE key = ?", part.blobKey).Scan(&existingSize)
			switch {
			case err == nil:
				if existingSize != int64(part.size) {
					return RecordResult{}, fmt.Errorf("store: blob 行冲突：key=%s 库内大小 %d, 实际 %d", part.blobKey, existingSize, part.size)
				}
			case errors.Is(err, sql.ErrNoRows):
			default:
				return RecordResult{}, fmt.Errorf("store: 查询 blob 行失败：%w", err)
			}
		}
		newBytes, err := s.newBlobBytesTx(ctx, tx, parts)
		if err != nil {
			return RecordResult{}, err
		}
		stored, err := s.storedBytesTx(ctx, tx)
		if err != nil {
			return RecordResult{}, err
		}
		if stored < 0 || newBytes > quota-stored {
			return RecordResult{}, fmt.Errorf("store: 剪贴板历史已满（已用 %d + 新增 %d > 上限 %d）", stored, newBytes, quota)
		}
	}

	// 文件先于 SQL 引用就位；已存在且正确时 BlobStore 直接复用。
	blobs := s.Blobs()
	for _, part := range parts {
		if part.blobKey == "" {
			continue
		}
		if _, err := blobs.Write(ctx, part.blobData); err != nil {
			return RecordResult{}, fmt.Errorf("store: 写入私有原件失败：%w", err)
		}
	}

	if !duplicate {
		if _, err := tx.ExecContext(ctx, "INSERT INTO content (key, kind, asset_hash, created_at) VALUES (?, ?, ?, ?)",
			key, class.Kind, storedHash, stamp); err != nil {
			return RecordResult{}, fmt.Errorf("store: 写入 content 失败：%w", err)
		}
		for _, part := range parts {
			var blobKeyArg any
			if part.blobKey != "" {
				blobKeyArg = part.blobKey
			}
			var pathsArg any
			if part.paths != nil {
				encoded, _ := json.Marshal(part.paths)
				pathsArg = string(encoded)
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO content_part (content_key, format, size, inline_bytes, blob_key, paths) VALUES (?, ?, ?, ?, ?, ?)",
				key, part.format, part.size, part.inline, blobKeyArg, pathsArg); err != nil {
				return RecordResult{}, fmt.Errorf("store: 写入 content_part 失败：%w", err)
			}
			if part.blobKey == "" {
				continue
			}
			// 大小冲突已在上面的预查排除；此处仅在没有行时登记。
			var existingSize int64
			err := tx.QueryRowContext(ctx, "SELECT size FROM blob WHERE key = ?", part.blobKey).Scan(&existingSize)
			if errors.Is(err, sql.ErrNoRows) {
				if _, err := tx.ExecContext(ctx, "INSERT INTO blob (key, size, path) VALUES (?, ?, ?)",
					part.blobKey, part.size, filepath.Join(s.root, BlobDir, part.blobKey+".bin")); err != nil {
					return RecordResult{}, fmt.Errorf("store: 写入 blob 行失败：%w", err)
				}
			} else if err != nil {
				return RecordResult{}, fmt.Errorf("store: 查询 blob 行失败：%w", err)
			}
		}
	}

	var historyID int64
	err = tx.QueryRowContext(ctx, "SELECT id FROM history WHERE content_key = ?", key).Scan(&historyID)
	if err == nil {
		if _, err := tx.ExecContext(ctx, "UPDATE history SET last_used_at = ?, source = ?, source_path = ? WHERE id = ?",
			stamp, in.Source, in.SourcePath, historyID); err != nil {
			return RecordResult{}, fmt.Errorf("store: 更新 history 失败：%w", err)
		}
		if err := tx.Commit(); err != nil {
			return RecordResult{}, fmt.Errorf("store: 提交录制事务失败：%w", err)
		}
		return RecordResult{ID: historyID, Key: key, Duplicate: true}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return RecordResult{}, fmt.Errorf("store: 查询 history 失败：%w", err)
	}

	filesJSON := emptyFilesJSON
	if files := filesOf(normalized); len(files) > 0 {
		encoded, _ := json.Marshal(files)
		filesJSON = string(encoded)
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO history (content_key, kind, asset_hash, source, source_path, text, preview, files,
	width, height, thumb_hash, backup_hash, note, favorite, pinned, created_at, last_used_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', 0, 0, ?, ?)`,
		key, class.Kind, storedHash, in.Source, in.SourcePath, text, preview, filesJSON, width, height, "", "", stamp, stamp)
	if err != nil {
		return RecordResult{}, fmt.Errorf("store: 写入 history 失败：%w", err)
	}
	id, err := result.LastInsertId()
	if err != nil {
		return RecordResult{}, fmt.Errorf("store: 读取新 history id 失败：%w", err)
	}
	if err := tx.Commit(); err != nil {
		return RecordResult{}, fmt.Errorf("store: 提交录制事务失败：%w", err)
	}
	return RecordResult{ID: id, Key: key, Duplicate: false}, nil
}

// RecordText 是 Record 的文本快捷方式（兼容旧调用）。
func (s *Store) RecordText(ctx context.Context, in RecordInput) (RecordResult, error) {
	return s.Record(ctx, in)
}

// ContentOf 按 history id 读回归档：内联部分直接给字节，blob 部分按 key 读回原始字节。
// 不读取旧库 blob.path；缺失或内容不符时报错。
func (s *Store) ContentOf(ctx context.Context, id int64) (Content, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Content{}, fmt.Errorf("store: 开始内容读取失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var contentKey, kind string
	var asset sql.NullString
	err = tx.QueryRowContext(ctx, "SELECT c.key, c.kind, c.asset_hash FROM content c JOIN history h ON h.content_key = c.key WHERE h.id = ?", id).
		Scan(&contentKey, &kind, &asset)
	if errors.Is(err, sql.ErrNoRows) {
		return Content{}, errors.New("store: 记录内容不存在")
	}
	if err != nil {
		return Content{}, fmt.Errorf("store: 查询 content 失败：%w", err)
	}
	content := Content{Key: contentKey, Kind: kind, Parts: []ContentPart{}}
	if asset.Valid && asset.String != "" {
		value := asset.String
		content.AssetHash = &value
	}

	// CASE 在 SQLite 侧限住内联/路径 JSON 长度：超限整条报错，不静默跳过坏部分。
	rows, err := tx.QueryContext(ctx, `SELECT p.format, p.size, length(p.inline_bytes),
		CASE WHEN length(p.inline_bytes) <= ? THEN p.inline_bytes END,
		p.blob_key, b.size, length(CAST(p.paths AS BLOB)),
		CASE WHEN length(CAST(p.paths AS BLOB)) <= ? THEN p.paths END
		FROM content_part p LEFT JOIN blob b ON b.key = p.blob_key WHERE p.content_key = ?`,
		InlineLimit, filesJSONInlineLimit, contentKey)
	if err != nil {
		return Content{}, fmt.Errorf("store: 查询 content_part 失败：%w", err)
	}
	defer func() { _ = rows.Close() }()
	var total int64
	for rows.Next() {
		var format string
		var size int64
		var inline, paths []byte
		var inlineSize, blobSize, pathsSize sql.NullInt64
		var blobKey sql.NullString
		if err := rows.Scan(&format, &size, &inlineSize, &inline, &blobKey, &blobSize, &pathsSize, &paths); err != nil {
			return Content{}, fmt.Errorf("store: 解析 content_part 失败：%w", err)
		}
		info, err := clipboard.FormatOf(format)
		if err != nil || size < 1 || size > info.Limit || size > clipboard.MaxRawTotal-total {
			return Content{}, fmt.Errorf("store: 归档格式或大小无效：%q %d", format, size)
		}
		total += size

		hasInline := inlineSize.Valid
		hasBlob := blobKey.Valid && blobKey.String != ""
		hasPaths := pathsSize.Valid
		if hasPaths != (format == "files") || (hasInline && (hasBlob || hasPaths)) || (hasBlob && hasPaths) {
			return Content{}, fmt.Errorf("store: content_part 原始负载不互斥：format=%s", format)
		}

		part := ContentPart{Format: format, Size: size, Paths: []string{}}
		switch {
		case hasInline:
			if inlineSize.Int64 != size || int64(len(inline)) != size {
				return Content{}, fmt.Errorf("store: 内联长度或引用无效：format=%s", format)
			}
			part.Bytes = inline // Scan into *[]byte gives an owned copy.
		case hasBlob:
			part.BlobKey = blobKey.String
			if !blobSize.Valid || blobSize.Int64 != size {
				return Content{}, fmt.Errorf("store: blob 行缺失或大小不符：key=%s", blobKey.String)
			}
			blobs := s.Blobs()
			blobs.limit = min(blobs.limit, size)
			data, err := blobs.Read(ctx, blobKey.String)
			if err != nil {
				return Content{}, fmt.Errorf("store: 读取私有原件失败：%w", err)
			}
			if int64(len(data)) != size {
				return Content{}, fmt.Errorf("store: blob 实际长度不符：key=%s 实际 %d, 声明 %d", blobKey.String, len(data), size)
			}
			part.Bytes = data
		case hasPaths:
			if pathsSize.Int64 == 0 {
				return Content{}, fmt.Errorf("store: 路径 JSON 为空：format=%s", format)
			}
			if len(paths) == 0 {
				return Content{}, fmt.Errorf("store: 路径 JSON 超出内联上限：format=%s", format)
			}
			list, err := parseFilesStrict(paths)
			if err != nil {
				return Content{}, fmt.Errorf("store: 路径 JSON 损坏：format=%s %w", format, err)
			}
			var chars int64
			for _, item := range list {
				if item == "" || strings.ContainsRune(item, 0) {
					return Content{}, fmt.Errorf("store: 文件路径无效：format=%s", format)
				}
				chars += int64(utf8.RuneCountInString(item) + 1)
			}
			if len(list) > clipboard.MaxFileItems {
				return Content{}, fmt.Errorf("store: 文件列表超过上限：format=%s", format)
			}
			if chars != size {
				return Content{}, fmt.Errorf("store: 文件列表长度不符：format=%s 实际 %d, 声明 %d", format, chars, size)
			}
			part.Paths = list
		default:
			return Content{}, fmt.Errorf("store: content_part 缺少内容：format=%s", format)
		}
		content.Parts = append(content.Parts, part)
	}
	if err := rows.Err(); err != nil {
		return Content{}, fmt.Errorf("store: 遍历 content_part 失败：%w", err)
	}
	return content, nil
}

// ListTextHistory 是只读列表：按 pinned/last_used_at/id 最近优先，软分页，
// 支持文本查询、kind、source、favorite、tag 过滤；SQL 全用参数。
func (s *Store) ListTextHistory(ctx context.Context, filter ListFilter) (ListResult, error) {
	if filter.Kind != "" && !listKinds[filter.Kind] {
		return ListResult{}, fmt.Errorf("store: 筛选类型无效")
	}

	var where []string
	var args []any
	if like, ok := clipboard.NormalizeQuery(filter.Query); ok {
		like = "%" + like + "%"
		where = append(where, `(h.text LIKE ? ESCAPE '\' OR h.note LIKE ? ESCAPE '\' OR h.source LIKE ? ESCAPE '\' OR h.preview LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like, like)
	}
	if filter.Kind != "" {
		where = append(where, "h.kind = ?")
		args = append(args, filter.Kind)
	}
	if source := trimLegacy(filter.Source); source != "" {
		where = append(where, "h.source LIKE ?")
		args = append(args, "%"+source+"%")
	}
	if filter.Favorite {
		where = append(where, "h.favorite = 1")
	}
	switch {
	case filter.FavoriteGroup < 0:
		where = append(where, "h.favorite = 1 AND NOT EXISTS (SELECT 1 FROM favorite_group_items fgi WHERE fgi.history_id = h.id)")
	case filter.FavoriteGroup > 0:
		where = append(where, "h.favorite = 1 AND EXISTS (SELECT 1 FROM favorite_group_items fgi WHERE fgi.history_id = h.id AND fgi.group_id = ?)")
		args = append(args, filter.FavoriteGroup)
	}
	if tag := trimLegacy(filter.Tag); tag != "" {
		where = append(where, "EXISTS (SELECT 1 FROM history_tags ht JOIN tags t ON t.id = ht.tag_id WHERE ht.history_id = h.id AND t.name = ?)")
		args = append(args, tag)
	}
	clause := ""
	if len(where) > 0 {
		clause = " WHERE " + strings.Join(where, " AND ")
	}

	// 在同一读事务里统计并分页，避免录制同时发生时总数与列表错位。
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ListResult{}, fmt.Errorf("store: 开始历史读取失败：%w", err)
	}
	defer tx.Rollback()
	var total int64
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) AS n FROM history h"+clause, args...).Scan(&total); err != nil {
		return ListResult{}, fmt.Errorf("store: 统计 history 失败：%w", err)
	}
	window, err := clipboard.PageWindow(total, filter.Page)
	if err != nil {
		return ListResult{}, fmt.Errorf("store: 分页失败：%w", err)
	}
	size := filter.PageSize
	if size < 1 || size > 100 {
		size = window.PageSize
	}

	queryArgs := make([]any, 0, len(args)+2)
	queryArgs = append(queryArgs, args...)
	queryArgs = append(queryArgs, size, window.Offset)
	rows, err := tx.QueryContext(ctx, `SELECT h.id, h.content_key, h.kind, h.asset_hash, h.source, h.source_path,
	h.text, h.preview, h.files, h.width, h.height, h.thumb_hash, h.backup_hash, h.panel_order,
	h.note, h.favorite, h.pinned, h.locked, h.created_at, h.last_used_at,
	(SELECT json_group_array(t.name) FROM history_tags ht JOIN tags t ON t.id = ht.tag_id WHERE ht.history_id = h.id) AS tags
	FROM history h`+clause+`
	ORDER BY h.pinned DESC, h.last_used_at DESC, h.id DESC
	LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return ListResult{}, fmt.Errorf("store: 查询 history 失败：%w", err)
	}
	defer func() { _ = rows.Close() }()

	list := make([]HistoryRow, 0)
	for rows.Next() {
		var (
			id, width, height, panelOrder, createdAt, lastUsedAt             int64
			contentKey, kind, source, sourcePath, text, preview, files, note string
			thumb, backup                                                    string
			asset                                                            sql.NullString
			tags                                                             sql.NullString
			favorite, pinned, locked                                         int
		)
		if err := rows.Scan(&id, &contentKey, &kind, &asset, &source, &sourcePath, &text, &preview, &files,
			&width, &height, &thumb, &backup, &panelOrder, &note, &favorite, &pinned, &locked, &createdAt, &lastUsedAt, &tags); err != nil {
			return ListResult{}, fmt.Errorf("store: 解析 history 行失败：%w", err)
		}
		row := HistoryRow{
			ID: id, ContentKey: contentKey, Kind: kind, Source: source, SourcePath: sourcePath,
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
				return ListResult{}, fmt.Errorf("store: 解析标签失败：%w", err)
			}
		}
		list = append(list, row)
	}
	if err := rows.Err(); err != nil {
		return ListResult{}, fmt.Errorf("store: 遍历 history 失败：%w", err)
	}

	return ListResult{Rows: list, Total: total, Page: window.Page, PageSize: size, Pages: window.Pages, Offset: window.Offset}, nil
}

// plannedPart 是录制前规划好的一个 content_part。
type plannedPart struct {
	format   string
	size     int
	inline   []byte
	blobKey  string
	blobData []byte
	paths    []string
}

func findFormat(normalized []clipboard.Normalized, key string) (clipboard.Normalized, bool) {
	for _, item := range normalized {
		if item.Key == key {
			return item, true
		}
	}
	return clipboard.Normalized{}, false
}

// planParts 对齐旧 addEntry：png 一律走 blob；其余超过内联阈值才走 blob。
func planParts(normalized []clipboard.Normalized) []plannedPart {
	parts := make([]plannedPart, 0, len(normalized))
	for _, item := range normalized {
		if item.Paths != nil {
			parts = append(parts, plannedPart{format: item.Key, size: item.Size, paths: item.Paths})
			continue
		}
		if item.Key == "png" || item.Size > InlineLimit {
			parts = append(parts, plannedPart{format: item.Key, size: item.Size, blobKey: hashKey(item.Bytes), blobData: item.Bytes})
			continue
		}
		parts = append(parts, plannedPart{format: item.Key, size: item.Size, inline: item.Bytes})
	}
	return parts
}

func contentExistsTx(ctx context.Context, tx *sql.Tx, key string) (bool, error) {
	var existing string
	err := tx.QueryRowContext(ctx, "SELECT key FROM content WHERE key = ?", key).Scan(&existing)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return false, err
}

// newBlobBytesTx 只统计尚未登记的新 blob 字节（同 hash 只记一次）。
func (s *Store) newBlobBytesTx(ctx context.Context, tx *sql.Tx, parts []plannedPart) (int64, error) {
	counted := make(map[string]bool)
	var total int64
	for _, part := range parts {
		if part.blobKey == "" || counted[part.blobKey] {
			continue
		}
		counted[part.blobKey] = true
		var existing int64
		err := tx.QueryRowContext(ctx, "SELECT size FROM blob WHERE key = ?", part.blobKey).Scan(&existing)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
		total += int64(part.size)
	}
	return total, nil
}

func (s *Store) storedBytesTx(ctx context.Context, tx *sql.Tx) (int64, error) {
	var total sql.NullInt64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(SUM(size),0) AS total FROM blob").Scan(&total); err != nil {
		return 0, err
	}
	if !total.Valid {
		return 0, nil
	}
	return total.Int64, nil
}

// resolveStoredHash 对齐旧 addEntry：有图时优先用调用方 fingerprint，否则按 png 字节算。
func resolveStoredHash(assetHash string, normalized []clipboard.Normalized) (*string, error) {
	hasImage := false
	for _, item := range normalized {
		if item.Key == "png" || item.Key == "dib" {
			hasImage = true
			break
		}
	}
	if !hasImage {
		return nil, nil
	}
	if assetHash != "" {
		if !blobKeyRE.MatchString(assetHash) {
			return nil, errors.New("store: 图片原件指纹无效")
		}
		return &assetHash, nil
	}
	if png, ok := findFormat(normalized, "png"); ok {
		hash := hashKey(png.Bytes)
		return &hash, nil
	}
	return nil, nil
}

// pngSize 只读 PNG 头：签名后的 IHDR 长度/类型与宽高，对齐旧 pngSize。
func pngSize(data []byte) (int64, int64, error) {
	if len(data) < 33 || binary.BigEndian.Uint32(data[8:12]) != 13 || string(data[12:16]) != "IHDR" {
		return 0, 0, errors.New("store: PNG 头无效")
	}
	width := binary.BigEndian.Uint32(data[16:20])
	height := binary.BigEndian.Uint32(data[20:24])
	if width < 1 || height < 1 || width > 30000 || height > 30000 || width*height > 36000000 {
		return 0, 0, errors.New("store: PNG 尺寸超出编辑容量")
	}
	return int64(width), int64(height), nil
}

// previewTextOf 对齐旧 previewTextOf：text 优先，其次 html、rtf；都没有返回空。
func previewTextOf(normalized []clipboard.Normalized) string {
	if text, ok := clipboard.TextOf(normalized, "text"); ok {
		return text
	}
	if html, ok := clipboard.TextOf(normalized, "html"); ok {
		return clipboard.HTMLToText(html)
	}
	if rtf, ok := clipboard.TextOf(normalized, "rtf"); ok {
		return clipboard.RTFToText(rtf)
	}
	return ""
}

func filesOf(normalized []clipboard.Normalized) []string {
	for _, item := range normalized {
		if item.Paths != nil {
			return item.Paths
		}
	}
	return nil
}

// previewText 对齐旧 model.previewOf：换行统一成 \n 后按代码点截断到 2000。
func previewText(text string) string {
	normalized := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	return clipRunes(normalized, clipboard.MaxPreviewChars)
}

func clipRunes(text string, max int) string {
	remaining := max
	for i := range text {
		if remaining == 0 {
			return text[:i]
		}
		remaining--
	}
	return text
}

// trimLegacy 对齐 JS String.prototype.trim：去掉首尾 Unicode 空白与 BOM。
func trimLegacy(value string) string {
	return strings.TrimFunc(value, func(r rune) bool { return r == '\ufeff' || (r != '\u0085' && unicode.IsSpace(r)) })
}

// parseFilesJSON 对齐旧 parseFiles：空值或坏 JSON 返回空数组，元素限字符串。
func parseFilesJSON(value string) []string {
	if value == "" {
		return []string{}
	}
	var list []string
	if err := json.Unmarshal([]byte(value), &list); err != nil {
		return []string{}
	}
	if list == nil {
		return []string{}
	}
	return list
}

// parseFilesStrict 用于 ContentOf：坏 JSON、null、空列表都报错，不接受损坏数据。
func parseFilesStrict(data []byte) ([]string, error) {
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, errors.New("文件列表为空")
	}
	return list, nil
}
