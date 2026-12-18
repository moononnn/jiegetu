package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

const (
	// BlobDir 与 main/clipboard-store-worker.cjs 的 BLOB_DIR 一致。
	BlobDir = "blobs"
	// PendingDir 与 main/clipboard-store-worker.cjs 的 PENDING_DIR 一致。
	PendingDir = "pending"
	// MaxBlobBytes 沿 clipboard 单项图像最大（core/clipboard-model.cjs 的 png/dib limit）。
	MaxBlobBytes int64 = 148 * 1024 * 1024
)

// blobKeyRE 只接受 64 位小写 sha256；拒绝对应路径穿越或任意文件。
var blobKeyRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// BlobRef 描述一个已落盘的私有原件。Path 仅为返回信息，调用方不得当 DB 路径用。
type BlobRef struct {
	Key  string
	Size int64
	Path string
}

// BlobStore 管理可信 root 下的 blobs/ 与 pending/。
type BlobStore struct {
	root  string
	limit int64
}

// NewBlobStore 校验 root（绝对、存在、普通目录）后构造 blob 层。
func NewBlobStore(root string) (*BlobStore, error) {
	if root == "" {
		return nil, errors.New("store: blob root 不能为空")
	}
	if !filepath.IsAbs(root) {
		return nil, fmt.Errorf("store: blob root 必须是绝对路径：%q", root)
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("store: 解析 blob root 失败：%w", err)
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, fmt.Errorf("store: blob root 不可用：%w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, fmt.Errorf("store: blob root 不是普通目录：%q", abs)
	}
	return &BlobStore{root: abs, limit: MaxBlobBytes}, nil
}

// Blobs 返回基于 Store.Root 的 blob 层；Store.Open 已校验该 root。
func (s *Store) Blobs() *BlobStore {
	return &BlobStore{root: s.root, limit: MaxBlobBytes}
}

// Write 把调用方内存中的 blob 落到 blobs/<sha256>.bin。
//
// 已存在且内容正确时直接复用；已存在但内容不符时显式报错，绝不覆盖。
// 写入走 pending 独占临时文件 + 同盘硬链接提交，不覆盖既有文件。
func (b *BlobStore) Write(ctx context.Context, data []byte) (BlobRef, error) {
	if err := ctx.Err(); err != nil {
		return BlobRef{}, err
	}
	if err := b.checkBudget(int64(len(data))); err != nil {
		return BlobRef{}, err
	}
	key := hashKey(data)
	blobsDir, pendingDir, err := b.dirs()
	if err != nil {
		return BlobRef{}, err
	}
	target := filepath.Join(blobsDir, key+".bin")

	info, statErr := os.Lstat(target)
	switch {
	case statErr == nil:
		if err := checkRegular(info, target); err != nil {
			return BlobRef{}, err
		}
		if err := verifyBlobFile(target, int64(len(data)), key); err != nil {
			return BlobRef{}, err
		}
		return BlobRef{Key: key, Size: int64(len(data)), Path: target}, nil
	case errors.Is(statErr, os.ErrNotExist):
		// 目标不存在，继续写。
	default:
		return BlobRef{}, fmt.Errorf("store: 检查 blob 目标失败：%w", statErr)
	}

	tmp, err := os.CreateTemp(pendingDir, key+"-*.part")
	if err != nil {
		return BlobRef{}, fmt.Errorf("store: 创建 blob 临时文件失败：%w", err)
	}
	tempName := tmp.Name()
	// 成功提交后 tempName 与 target 是同一索引的两个名字，删 temp 不影响 target。
	defer func() { _ = os.Remove(tempName) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return BlobRef{}, fmt.Errorf("store: 写入 blob 临时文件失败：%w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return BlobRef{}, fmt.Errorf("store: 同步 blob 临时文件失败：%w", err)
	}
	if err := tmp.Close(); err != nil {
		return BlobRef{}, fmt.Errorf("store: 关闭 blob 临时文件失败：%w", err)
	}

	if err := ctx.Err(); err != nil {
		return BlobRef{}, err
	}
	if err := os.Link(tempName, target); err != nil {
		// 并发下同 hash 可能已被先建好：复核正确就复用，否则报错。
		if verifyErr := verifyBlobFile(target, int64(len(data)), key); verifyErr == nil {
			return BlobRef{Key: key, Size: int64(len(data)), Path: target}, nil
		} else if !errors.Is(verifyErr, os.ErrNotExist) {
			return BlobRef{}, fmt.Errorf("store: 复核 blob 失败：%w", verifyErr)
		}
		return BlobRef{}, fmt.Errorf("store: 提交 blob 失败：%w", err)
	}
	return BlobRef{Key: key, Size: int64(len(data)), Path: target}, nil
}

// Read 按 64 位小写 sha256 读取原件，并校验内容 hash；拒绝对应路径穿越。
func (b *BlobStore) Read(ctx context.Context, key string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !blobKeyRE.MatchString(key) {
		return nil, errors.New("store: blob key 无效")
	}
	blobsDir, err := ensureDir(b.root, BlobDir)
	if err != nil {
		return nil, err
	}
	target := filepath.Join(blobsDir, key+".bin")
	info, err := os.Lstat(target)
	if err != nil {
		return nil, fmt.Errorf("store: 读取 blob 失败：%w", err)
	}
	if err := checkRegular(info, target); err != nil {
		return nil, err
	}
	if err := b.checkBudget(info.Size()); err != nil {
		return nil, err
	}
	file, err := os.Open(target)
	if err != nil {
		return nil, fmt.Errorf("store: 打开 blob 失败：%w", err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, b.limit+1))
	if err != nil {
		return nil, fmt.Errorf("store: 读取 blob 失败：%w", err)
	}
	if err := b.checkBudget(int64(len(data))); err != nil {
		return nil, err
	}
	if hashKey(data) != key {
		return nil, errors.New("store: blob 内容不符：hash 不匹配")
	}
	return data, nil
}

func (b *BlobStore) dirs() (string, string, error) {
	blobsDir, err := ensureDir(b.root, BlobDir)
	if err != nil {
		return "", "", err
	}
	pendingDir, err := ensureDir(b.root, PendingDir)
	if err != nil {
		return "", "", err
	}
	return blobsDir, pendingDir, nil
}

func (b *BlobStore) checkBudget(size int64) error {
	if b.limit <= 0 || size > b.limit {
		return fmt.Errorf("store: blob 大小 %d 超过预算 %d", size, b.limit)
	}
	return nil
}

// ensureDir 返回 root 下的普通目录；已存在时必须不是指针/重解析点，缺失才创建。
func ensureDir(root, name string) (string, error) {
	path := filepath.Join(root, name)
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", fmt.Errorf("store: %s 不是普通目录（可能是指针/重解析点）", path)
		}
		return path, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("store: 检查 %s 失败：%w", path, err)
	}
	if err := os.Mkdir(path, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("store: 创建 %s 失败：%w", path, err)
	}
	info, err = os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("store: 检查 %s 失败：%w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", fmt.Errorf("store: %s 不是普通目录（可能是指针/重解析点）", path)
	}
	return path, nil
}

// checkRegular 拒绝 symlink/重解析点/目录等一切非普通文件。
func checkRegular(info os.FileInfo, path string) error {
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return fmt.Errorf("store: blob 目标不是普通文件（可能是指针/重解析点）：%s", path)
	}
	return nil
}

func verifyBlobFile(path string, size int64, key string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if err := checkRegular(info, path); err != nil {
		return err
	}
	if info.Size() != size {
		return fmt.Errorf("store: blob 内容不符：大小 %d, 期望 %d", info.Size(), size)
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(file, size+1))
	if err != nil {
		return fmt.Errorf("store: 读取 blob 失败：%w", err)
	}
	if n != size || hex.EncodeToString(h.Sum(nil)) != key {
		return errors.New("store: blob 内容不符：hash 不匹配")
	}
	return nil
}

func hashKey(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
