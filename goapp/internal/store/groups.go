package store

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"regexp"
)

// 批注组存储：只保存原样文档与原件引用，不解析 JSON、不校验引用是否存在。
// 契约对齐 main/clipboard-store-worker.cjs 的 groups/group_assets：修订号 CAS 防覆盖，
// 引用整批替换，读不到或解不出尺寸明确报错而不是静默跳过。

var (
	// ErrGroupNotFound 表示组不存在。
	ErrGroupNotFound = errors.New("store: 批注组不存在")
	// ErrGroupRevisionConflict 表示基线修订号已过期，调用方应重新读取。
	ErrGroupRevisionConflict = errors.New("store: 批注组已在别处更新过")
)

// groupIDRE 与旧 saveGroup 的组标识规则一致。
var groupIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// groupHashRE 允许比 blob 指纹更宽的字符集；长度上限 127，避免无界字符串进库。
var groupHashRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,127}$`)

// GroupRow 是一组批注的存储视图；Document 是调用方 JSON 的原样字节，本层不解析也不重排。
type GroupRow struct {
	ID        string
	Title     string
	Revision  int64
	Document  []byte
	UpdatedAt int64
}

// ImageSize 是原件像素尺寸。
type ImageSize struct{ W, H int }

// GetGroup 读一组；不存在返回 ErrGroupNotFound。
func (s *Store) GetGroup(ctx context.Context, id string) (GroupRow, error) {
	var row GroupRow
	err := s.db.QueryRowContext(ctx, "SELECT id, title, revision, document, updated_at FROM groups WHERE id = ?", id).
		Scan(&row.ID, &row.Title, &row.Revision, &row.Document, &row.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return GroupRow{}, ErrGroupNotFound
	}
	if err != nil {
		return GroupRow{}, fmt.Errorf("store: 读取批注组失败：%w", err)
	}
	return row, nil
}

// GroupAssetHashes 返回组内登记的原件哈希，去重并按升序排列，便于稳定比较与清理判定。
func (s *Store) GroupAssetHashes(ctx context.Context, id string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT DISTINCT asset_hash FROM group_assets WHERE group_id = ? ORDER BY asset_hash ASC", id)
	if err != nil {
		return nil, fmt.Errorf("store: 读取批注组原件失败：%w", err)
	}
	defer func() { _ = rows.Close() }()

	hashes := []string{}
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, fmt.Errorf("store: 解析批注组原件失败：%w", err)
		}
		hashes = append(hashes, hash)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 读取批注组原件失败：%w", err)
	}
	return hashes, nil
}

// SaveGroup 以 baseRevision 为基线覆盖一版：事务内先读当前修订号，不等即冲突且不写。
// 成功后 revision+1、updated_at 取当前毫秒，group_assets 整批替换为去重结果。
func (s *Store) SaveGroup(ctx context.Context, id string, baseRevision int64, title string, document []byte, hashes []string) (int64, error) {
	clean, err := validateGroupInput(id, document, hashes)
	if err != nil {
		return 0, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: 开始批注组事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var current int64
	err = tx.QueryRowContext(ctx, "SELECT revision FROM groups WHERE id = ?", id).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrGroupNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("store: 读取批注组修订号失败：%w", err)
	}
	if current != baseRevision {
		return 0, ErrGroupRevisionConflict
	}

	next := current + 1
	if _, err := tx.ExecContext(ctx, "UPDATE groups SET title = ?, revision = ?, document = ?, updated_at = ? WHERE id = ?",
		title, next, string(document), s.now(), id); err != nil {
		return 0, fmt.Errorf("store: 写入批注组失败：%w", err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM group_assets WHERE group_id = ?", id); err != nil {
		return 0, fmt.Errorf("store: 清理批注组原件失败：%w", err)
	}
	for _, hash := range clean {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO group_assets (group_id, asset_hash) VALUES (?, ?)", id, hash); err != nil {
			return 0, fmt.Errorf("store: 写入批注组原件失败：%w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: 提交批注组失败：%w", err)
	}
	return next, nil
}

// CreateGroup 新建一组（revision=1）；id 已存在直接报错。
func (s *Store) CreateGroup(ctx context.Context, id string, title string, document []byte, hashes []string) (int64, error) {
	clean, err := validateGroupInput(id, document, hashes)
	if err != nil {
		return 0, err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: 开始批注组事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var exists int64
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM groups WHERE id = ?", id).Scan(&exists)
	switch {
	case err == nil:
		return 0, errors.New("store: 批注组已存在")
	case errors.Is(err, sql.ErrNoRows):
		// 不存在，继续新建。
	default:
		return 0, fmt.Errorf("store: 查询批注组失败：%w", err)
	}

	if _, err := tx.ExecContext(ctx, "INSERT INTO groups (id, title, revision, document, updated_at) VALUES (?, ?, 1, ?, ?)",
		id, title, string(document), s.now()); err != nil {
		return 0, fmt.Errorf("store: 写入批注组失败：%w", err)
	}
	for _, hash := range clean {
		if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO group_assets (group_id, asset_hash) VALUES (?, ?)", id, hash); err != nil {
			return 0, fmt.Errorf("store: 写入批注组原件失败：%w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: 提交批注组失败：%w", err)
	}
	return 1, nil
}

// DeleteGroup 删一组并清掉它的原件引用；组不存在按幂等处理，不报错。
func (s *Store) DeleteGroup(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: 开始批注组事务失败：%w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, "DELETE FROM group_assets WHERE group_id = ?", id); err != nil {
		return fmt.Errorf("store: 清理批注组原件失败：%w", err)
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM groups WHERE id = ?", id); err != nil {
		return fmt.Errorf("store: 删除批注组失败：%w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: 提交批注组删除失败：%w", err)
	}
	return nil
}

// AssetSizes 逐张读原件求像素尺寸；任何一张读不到或解不出都整体报错，
// 避免调用方拿到半套尺寸还当完整结果用。错误里带 hash 前 8 位便于定位。
func (s *Store) AssetSizes(ctx context.Context, hashes []string) (map[string]ImageSize, error) {
	blobs := s.Blobs()
	out := make(map[string]ImageSize, len(hashes))
	for _, hash := range hashes {
		short := hash
		if len(short) > 8 {
			short = short[:8]
		}
		data, err := blobs.Read(ctx, hash)
		if err != nil {
			return nil, fmt.Errorf("store: 读取批注组原件 %s 失败：%w", short, err)
		}
		size, err := imageSize(data)
		if err != nil {
			return nil, fmt.Errorf("store: 解析批注组原件 %s 尺寸失败：%w", short, err)
		}
		out[hash] = size
	}
	return out, nil
}

// validateGroupInput 先挡住坏输入再开事务；hashes 去重后保持传入顺序。
func validateGroupInput(id string, document []byte, hashes []string) ([]string, error) {
	if !groupIDRE.MatchString(id) {
		return nil, errors.New("store: 批注组标识无效")
	}
	if len(document) == 0 {
		return nil, errors.New("store: 批注组文档不能为空")
	}
	clean := make([]string, 0, len(hashes))
	seen := make(map[string]bool, len(hashes))
	for _, hash := range hashes {
		if !groupHashRE.MatchString(hash) {
			return nil, errors.New("store: 批注组原件指纹无效")
		}
		if seen[hash] {
			continue
		}
		seen[hash] = true
		clean = append(clean, hash)
	}
	return clean, nil
}

// imageSize 只读文件头：PNG 复用包内 pngSize，JPEG 扫 SOF0/1/2 段，都不解码整图。
func imageSize(data []byte) (ImageSize, error) {
	switch {
	case isPNG(data):
		w, h, err := pngSize(data)
		if err != nil {
			return ImageSize{}, err
		}
		return ImageSize{W: int(w), H: int(h)}, nil
	case isJPEG(data):
		return assetJPEGDimensions(data)
	default:
		return ImageSize{}, errors.New("不是 PNG 或 JPEG")
	}
}

// isPNG 只看签名与 IHDR 位置；具体头校验交给 pngSize，避免两处规则漂移。
func isPNG(data []byte) bool {
	return len(data) >= 24 && data[0] == 0x89 && string(data[1:4]) == "PNG" && string(data[12:16]) == "IHDR"
}

func isJPEG(data []byte) bool {
	return len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8
}

// assetJPEGDimensions 逐段扫描：跳过填充 0xFF 与无长度段，命中 SOF0/1/2 时按精度+高+宽取尺寸。
func assetJPEGDimensions(data []byte) (ImageSize, error) {
	if !isJPEG(data) {
		return ImageSize{}, errors.New("JPEG 头无效")
	}
	for i := 2; i+1 < len(data); {
		if data[i] != 0xff {
			i++
			continue
		}
		marker := data[i+1]
		if marker == 0xff {
			i++
			continue
		}
		// SOI、EOI 与重启标记没有段长。
		if marker == 0xd8 || marker == 0xd9 || (marker >= 0xd0 && marker <= 0xd7) {
			i += 2
			continue
		}
		if i+3 >= len(data) {
			break
		}
		length := int(binary.BigEndian.Uint16(data[i+2 : i+4]))
		if length < 2 || i+2+length > len(data) {
			break
		}
		if marker == 0xc0 || marker == 0xc1 || marker == 0xc2 {
			seg := data[i+4 : i+2+length]
			if len(seg) < 5 {
				break
			}
			return ImageSize{
				W: int(binary.BigEndian.Uint16(seg[3:5])),
				H: int(binary.BigEndian.Uint16(seg[1:3])),
			}, nil
		}
		i += 2 + length
	}
	return ImageSize{}, errors.New("JPEG 缺少 SOF 段")
}
