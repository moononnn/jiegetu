package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func newBlobStore(t *testing.T) (*BlobStore, string) {
	t.Helper()
	root := t.TempDir()
	bs, err := NewBlobStore(root)
	if err != nil {
		t.Fatalf("NewBlobStore 失败：%v", err)
	}
	return bs, root
}

func writeBlob(t *testing.T, bs *BlobStore, data []byte) BlobRef {
	t.Helper()
	ref, err := bs.Write(context.Background(), data)
	if err != nil {
		t.Fatalf("Write 失败：%v", err)
	}
	return ref
}

func readBlob(t *testing.T, bs *BlobStore, key string) []byte {
	t.Helper()
	data, err := bs.Read(context.Background(), key)
	if err != nil {
		t.Fatalf("Read 失败：%v", err)
	}
	return data
}

func assertNoPartFiles(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, PendingDir))
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".part") {
			t.Fatalf("pending 残留临时文件：%s", entry.Name())
		}
	}
}

// createLink 尝试符号链接/目录联接；本机权限不足时返回 false 由用例跳过。
func createLink(t *testing.T, link, target string) bool {
	t.Helper()
	if err := os.Symlink(target, link); err == nil {
		return true
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err == nil {
		_ = out
		return true
	}
	if out, err := exec.Command("cmd", "/c", "mklink", link, target).CombinedOutput(); err == nil {
		_ = out
		return true
	}
	return false
}

func TestBlobWriteReadRoundtrip(t *testing.T) {
	bs, root := newBlobStore(t)
	data := []byte("hello blob 你好 😀")
	ref := writeBlob(t, bs, data)
	key := sha256Hex(data)
	if ref.Key != key || ref.Size != int64(len(data)) {
		t.Fatalf("BlobRef 不符：%+v want key=%s size=%d", ref, key, len(data))
	}
	wantPath := filepath.Join(root, BlobDir, key+".bin")
	if ref.Path != wantPath {
		t.Fatalf("Path=%q want %q", ref.Path, wantPath)
	}
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("blob 文件不存在：%v", err)
	}
	if got := readBlob(t, bs, ref.Key); !bytes.Equal(got, data) {
		t.Fatalf("读回内容不符")
	}
	assertNoPartFiles(t, root)
}

func TestBlobWriteReusesCorrectExisting(t *testing.T) {
	bs, root := newBlobStore(t)
	data := []byte("reuse me")
	ref1 := writeBlob(t, bs, data)
	info1, err := os.Stat(ref1.Path)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	ref2 := writeBlob(t, bs, data)
	if ref1.Key != ref2.Key || ref1.Path != ref2.Path {
		t.Fatalf("复用结果不一致：%+v vs %+v", ref1, ref2)
	}
	info2, err := os.Stat(ref2.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(info1, info2) {
		t.Fatal("正确 blob 被重建")
	}
	assertNoPartFiles(t, root)
}

func TestBlobWriteRejectsBadExisting(t *testing.T) {
	bs, root := newBlobStore(t)
	data := []byte("correct content")
	key := sha256Hex(data)
	blobsDir := filepath.Join(root, BlobDir)
	if err := os.MkdirAll(blobsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(blobsDir, key+".bin")

	if err := os.WriteFile(target, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := bs.Write(context.Background(), data); err == nil {
		t.Fatal("大小不符的坏内容应拒绝")
	}
	if got, _ := os.ReadFile(target); string(got) != "short" {
		t.Fatalf("坏文件被替换：%q", got)
	}

	if err := os.WriteFile(target, []byte("wrong content!"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := bs.Write(context.Background(), data); err == nil {
		t.Fatal("同大小坏内容应拒绝")
	}
	if got, _ := os.ReadFile(target); string(got) != "wrong content!" {
		t.Fatalf("坏文件被替换：%q", got)
	}
	assertNoPartFiles(t, root)
}

func TestBlobWriteBudget(t *testing.T) {
	root := t.TempDir()
	bs := &BlobStore{root: root, limit: 8}
	if _, err := bs.Write(context.Background(), []byte("12345678")); err != nil {
		t.Fatalf("预算内应接受：%v", err)
	}
	if _, err := bs.Write(context.Background(), []byte("123456789")); err == nil {
		t.Fatal("超预算应拒绝")
	}
	assertNoPartFiles(t, root)
}

func TestBlobReadBudget(t *testing.T) {
	bs, _ := newBlobStore(t)
	ref := writeBlob(t, bs, []byte("123456789"))
	bs.limit = 8
	if got, err := bs.Read(context.Background(), ref.Key); err == nil || got != nil {
		t.Fatalf("读取超预算应失败且不返回数据：%v, %v", got, err)
	}
}

func TestBlobWriteEmptyRoundtrip(t *testing.T) {
	bs, root := newBlobStore(t)
	ref := writeBlob(t, bs, []byte{})
	if ref.Size != 0 || ref.Key != sha256Hex(nil) {
		t.Fatalf("空 blob ref 不符：%+v", ref)
	}
	if got := readBlob(t, bs, ref.Key); len(got) != 0 {
		t.Fatalf("空 blob 读回不符：%v", got)
	}
	assertNoPartFiles(t, root)
}

func TestBlobKeyValidation(t *testing.T) {
	bs, _ := newBlobStore(t)
	bad := []string{
		"",
		strings.Repeat("a", 63),
		strings.Repeat("a", 65),
		strings.Repeat("A", 64),
		strings.Repeat("g", 64),
		"../" + strings.Repeat("a", 60),
		strings.Repeat("a", 63) + ".bin",
		strings.Repeat("0", 64) + " ",
	}
	for _, key := range bad {
		if _, err := bs.Read(context.Background(), key); err == nil {
			t.Fatalf("非法 key %q 应拒绝", key)
		}
	}
	if _, err := bs.Read(context.Background(), strings.Repeat("a", 64)); err == nil {
		t.Fatal("不存在的 blob 应报错")
	}
}

func TestBlobReadRejectsBadContent(t *testing.T) {
	bs, root := newBlobStore(t)
	key := sha256Hex([]byte("local data"))
	blobsDir := filepath.Join(root, BlobDir)
	if err := os.MkdirAll(blobsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(blobsDir, key+".bin")
	if err := os.WriteFile(target, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := bs.Read(context.Background(), key); err == nil {
		t.Fatal("内容 hash 不符应拒绝")
	}
	if err := os.WriteFile(target, []byte("local data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readBlob(t, bs, key); string(got) != "local data" {
		t.Fatalf("正确内容读回不符：%q", got)
	}
}

func TestBlobWriteDoesNotCleanPending(t *testing.T) {
	bs, root := newBlobStore(t)
	pendingDir := filepath.Join(root, PendingDir)
	if err := os.MkdirAll(pendingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(pendingDir, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeBlob(t, bs, []byte("data"))
	got, err := os.ReadFile(keep)
	if err != nil || string(got) != "keep" {
		t.Fatalf("pending 既有文件被动：%v %q", err, got)
	}
}

func TestBlobWriteConcurrentSameHash(t *testing.T) {
	bs, root := newBlobStore(t)
	data := bytes.Repeat([]byte("x"), 8192)
	const n = 16
	refs := make([]BlobRef, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			refs[i], errs[i] = bs.Write(context.Background(), data)
		}(i)
	}
	wg.Wait()
	for i := range errs {
		if errs[i] != nil {
			t.Fatalf("并发写入 %d 失败：%v", i, errs[i])
		}
	}
	for i := range refs {
		if refs[i].Key != refs[0].Key {
			t.Fatalf("并发 key 不一致：%s vs %s", refs[i].Key, refs[0].Key)
		}
	}
	if got := readBlob(t, bs, refs[0].Key); !bytes.Equal(got, data) {
		t.Fatal("并发写入后内容不符")
	}
	assertNoPartFiles(t, root)
}

func TestBlobWriteTempCleanup(t *testing.T) {
	bs, root := newBlobStore(t)
	writeBlob(t, bs, []byte("ok"))
	assertNoPartFiles(t, root)

	data := []byte("correct content")
	key := sha256Hex(data)
	blobsDir := filepath.Join(root, BlobDir)
	if err := os.MkdirAll(blobsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blobsDir, key+".bin"), []byte("bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := bs.Write(context.Background(), data); err == nil {
		t.Fatal("坏内容应拒绝")
	}
	assertNoPartFiles(t, root)

	small := &BlobStore{root: root, limit: 4}
	if _, err := small.Write(context.Background(), []byte("too big")); err == nil {
		t.Fatal("超预算应拒绝")
	}
	assertNoPartFiles(t, root)
}

func TestBlobDirsRejectLink(t *testing.T) {
	outside := t.TempDir()

	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, PendingDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if !createLink(t, filepath.Join(root, BlobDir), outside) {
		t.Skip("本机权限无法创建链接，跳过")
	}
	bs := &BlobStore{root: root, limit: MaxBlobBytes}
	if _, err := bs.Write(context.Background(), []byte("x")); err == nil {
		t.Fatal("blobs 为指针/重解析点时应拒绝")
	}

	root2 := t.TempDir()
	if err := os.Mkdir(filepath.Join(root2, BlobDir), 0o755); err != nil {
		t.Fatal(err)
	}
	outside2 := t.TempDir()
	if !createLink(t, filepath.Join(root2, PendingDir), outside2) {
		t.Skip("本机权限无法创建链接，跳过")
	}
	bs2 := &BlobStore{root: root2, limit: MaxBlobBytes}
	if _, err := bs2.Write(context.Background(), []byte("x")); err == nil {
		t.Fatal("pending 为指针/重解析点时应拒绝")
	}
}

func TestBlobReadRejectsLinkedTarget(t *testing.T) {
	bs, root := newBlobStore(t)
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "out.bin")
	if err := os.WriteFile(outsideFile, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	key := sha256Hex([]byte("local"))
	blobsDir := filepath.Join(root, BlobDir)
	if err := os.MkdirAll(blobsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(blobsDir, key+".bin")
	if !createLink(t, link, outsideFile) {
		t.Skip("本机权限无法创建文件链接，跳过")
	}
	if _, err := bs.Read(context.Background(), key); err == nil {
		t.Fatal("链接目标应拒绝，且不得读目录外文件")
	}
}

func TestBlobRootValidation(t *testing.T) {
	if _, err := NewBlobStore(""); err == nil {
		t.Fatal("空 root 应拒绝")
	}
	if _, err := NewBlobStore("rel/dir"); err == nil {
		t.Fatal("相对 root 应拒绝")
	}
	if _, err := NewBlobStore(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("不存在 root 应拒绝")
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewBlobStore(file); err == nil {
		t.Fatal("文件 root 应拒绝")
	}

	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if createLink(t, link, real) {
		if _, err := NewBlobStore(link); err == nil {
			t.Fatal("指针/重解析点 root 应拒绝")
		}
	}
}
