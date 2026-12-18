package store

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"strings"
	"testing"
)

func TestGroupCreateAndGet(t *testing.T) {
	st := mustOpen(t, t.TempDir())
	ctx := context.Background()
	doc := []byte(`{"schemaVersion":1,"id":"g1","title":"标题"}`)
	hashes := []string{"hash_b", "hash_a"}

	rev, err := st.CreateGroup(ctx, "g1", "标题", doc, hashes)
	if err != nil {
		t.Fatal(err)
	}
	if rev != 1 {
		t.Fatalf("revision = %d, want 1", rev)
	}

	row, err := st.GetGroup(ctx, "g1")
	if err != nil {
		t.Fatal(err)
	}
	if row.ID != "g1" || row.Title != "标题" || row.Revision != 1 {
		t.Fatalf("row = %+v", row)
	}
	if !bytes.Equal(row.Document, doc) {
		t.Fatalf("document 未原样保存：%q", row.Document)
	}
	if row.UpdatedAt <= 0 {
		t.Fatalf("updated_at 应为毫秒时间戳：%d", row.UpdatedAt)
	}

	got, err := st.GroupAssetHashes(ctx, "g1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "hash_a" || got[1] != "hash_b" {
		t.Fatalf("hashes 去重排序不符：%v", got)
	}
}

func TestGroupSaveIncrementsRevision(t *testing.T) {
	st := mustOpen(t, t.TempDir())
	ctx := context.Background()
	if _, err := st.CreateGroup(ctx, "g", "一", []byte(`{"v":1}`), []string{"a"}); err != nil {
		t.Fatal(err)
	}

	rev, err := st.SaveGroup(ctx, "g", 1, "二", []byte(`{"v":2}`), []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	if rev != 2 {
		t.Fatalf("revision = %d, want 2", rev)
	}
	row, err := st.GetGroup(ctx, "g")
	if err != nil {
		t.Fatal(err)
	}
	if row.Revision != 2 || row.Title != "二" || !bytes.Equal(row.Document, []byte(`{"v":2}`)) {
		t.Fatalf("保存后 row = %+v", row)
	}

	rev, err = st.SaveGroup(ctx, "g", 2, "三", []byte(`{"v":3}`), []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	if rev != 3 {
		t.Fatalf("revision = %d, want 3", rev)
	}
}

func TestGroupSaveRejectsStaleBase(t *testing.T) {
	st := mustOpen(t, t.TempDir())
	ctx := context.Background()
	if _, err := st.CreateGroup(ctx, "g", "原", []byte(`{"v":1}`), []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveGroup(ctx, "g", 1, "新", []byte(`{"v":2}`), []string{"c"}); err != nil {
		t.Fatal(err)
	}

	_, err := st.SaveGroup(ctx, "g", 1, "再写", []byte(`{"v":3}`), []string{"d"})
	if !errors.Is(err, ErrGroupRevisionConflict) {
		t.Fatalf("err = %v, want ErrGroupRevisionConflict", err)
	}

	row, err := st.GetGroup(ctx, "g")
	if err != nil {
		t.Fatal(err)
	}
	if row.Revision != 2 || row.Title != "新" || !bytes.Equal(row.Document, []byte(`{"v":2}`)) {
		t.Fatalf("冲突后原记录被改：%+v", row)
	}
	hashes, err := st.GroupAssetHashes(ctx, "g")
	if err != nil {
		t.Fatal(err)
	}
	if len(hashes) != 1 || hashes[0] != "c" {
		t.Fatalf("冲突后引用被改：%v", hashes)
	}
}

func TestGroupGetNotFound(t *testing.T) {
	st := mustOpen(t, t.TempDir())
	if _, err := st.GetGroup(context.Background(), "missing"); !errors.Is(err, ErrGroupNotFound) {
		t.Fatalf("err = %v, want ErrGroupNotFound", err)
	}
	if _, err := st.SaveGroup(context.Background(), "missing", 0, "t", []byte("{}"), nil); !errors.Is(err, ErrGroupNotFound) {
		t.Fatalf("SaveGroup 不存在 err = %v, want ErrGroupNotFound", err)
	}
}

func TestGroupRejectsBadID(t *testing.T) {
	st := mustOpen(t, t.TempDir())
	ctx := context.Background()
	for _, id := range []string{"", "bad id", "a.b", "中文", strings.Repeat("a", 65)} {
		if _, err := st.CreateGroup(ctx, id, "t", []byte("{}"), nil); err == nil {
			t.Fatalf("CreateGroup id=%q 应被拒绝", id)
		}
		if _, err := st.SaveGroup(ctx, id, 0, "t", []byte("{}"), nil); err == nil {
			t.Fatalf("SaveGroup id=%q 应被拒绝", id)
		}
	}
}

func TestGroupRejectsBadInput(t *testing.T) {
	st := mustOpen(t, t.TempDir())
	ctx := context.Background()
	if _, err := st.CreateGroup(ctx, "g", "t", nil, nil); err == nil {
		t.Fatal("空文档应被拒绝")
	}
	if _, err := st.CreateGroup(ctx, "g", "t", []byte("{}"), []string{""}); err == nil {
		t.Fatal("空 hash 应被拒绝")
	}
	if _, err := st.CreateGroup(ctx, "g", "t", []byte("{}"), []string{strings.Repeat("a", 128)}); err == nil {
		t.Fatal("超长 hash 应被拒绝")
	}
	if _, err := st.CreateGroup(ctx, "g", "t", []byte("{}"), []string{"bad hash"}); err == nil {
		t.Fatal("含空格的 hash 应被拒绝")
	}
}

func TestGroupCreateDuplicateID(t *testing.T) {
	st := mustOpen(t, t.TempDir())
	ctx := context.Background()
	if _, err := st.CreateGroup(ctx, "g", "一", []byte("{}"), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateGroup(ctx, "g", "二", []byte("{}"), nil); err == nil {
		t.Fatal("重复 id 应报错")
	}
}

func TestGroupAssetHashesDedupeAndReplace(t *testing.T) {
	st := mustOpen(t, t.TempDir())
	ctx := context.Background()
	if _, err := st.CreateGroup(ctx, "g", "t", []byte("{}"), []string{"b", "a", "b"}); err != nil {
		t.Fatal(err)
	}
	got, err := st.GroupAssetHashes(ctx, "g")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("去重排序不符：%v", got)
	}

	if _, err := st.SaveGroup(ctx, "g", 1, "t", []byte("{}"), []string{"c", "a"}); err != nil {
		t.Fatal(err)
	}
	got, err = st.GroupAssetHashes(ctx, "g")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "a" || got[1] != "c" {
		t.Fatalf("替换后不符：%v", got)
	}
}

func TestDeleteGroupClearsAssets(t *testing.T) {
	st := mustOpen(t, t.TempDir())
	ctx := context.Background()
	if _, err := st.CreateGroup(ctx, "g", "t", []byte("{}"), []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteGroup(ctx, "g"); err != nil {
		t.Fatal(err)
	}
	hashes, err := st.GroupAssetHashes(ctx, "g")
	if err != nil {
		t.Fatal(err)
	}
	if len(hashes) != 0 {
		t.Fatalf("删除后仍有引用：%v", hashes)
	}
	if _, err := st.GetGroup(ctx, "g"); !errors.Is(err, ErrGroupNotFound) {
		t.Fatalf("err = %v, want ErrGroupNotFound", err)
	}
}

func TestAssetSizesPNG(t *testing.T) {
	st := mustOpen(t, t.TempDir())
	ctx := context.Background()

	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 3, 7))); err != nil {
		t.Fatal(err)
	}
	ref, err := st.Blobs().Write(ctx, buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}

	sizes, err := st.AssetSizes(ctx, []string{ref.Key})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := sizes[ref.Key]
	if !ok {
		t.Fatalf("缺少尺寸：%v", sizes)
	}
	if got.W != 3 || got.H != 7 {
		t.Fatalf("尺寸 = %+v, want 3x7", got)
	}
}

func TestAssetSizesJPEGConstant(t *testing.T) {
	st := mustOpen(t, t.TempDir())
	ctx := context.Background()

	// SOI + SOF0：段长 17、精度 8、高 7、宽 3，随后 3 个分量。
	data := []byte{
		0xff, 0xd8,
		0xff, 0xc0, 0x00, 0x11,
		0x08, 0x00, 0x07, 0x00, 0x03,
		0x03, 0x01, 0x11, 0x00, 0x02, 0x11, 0x01, 0x03, 0x11, 0x01,
	}
	ref, err := st.Blobs().Write(ctx, data)
	if err != nil {
		t.Fatal(err)
	}

	sizes, err := st.AssetSizes(ctx, []string{ref.Key})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := sizes[ref.Key]
	if !ok {
		t.Fatalf("缺少尺寸：%v", sizes)
	}
	if got.W != 3 || got.H != 7 {
		t.Fatalf("尺寸 = %+v, want 3x7", got)
	}
}

func TestAssetSizesRejectsBadHash(t *testing.T) {
	st := mustOpen(t, t.TempDir())
	ctx := context.Background()

	if _, err := st.AssetSizes(ctx, []string{""}); err == nil {
		t.Fatal("空 hash 应报错")
	}

	// 格式合法但不存在的原件也要报错。
	missing := strings.Repeat("0", 64)
	if _, err := st.AssetSizes(ctx, []string{missing}); err == nil {
		t.Fatal("不存在的 hash 应报错")
	}

	ref, err := st.Blobs().Write(ctx, []byte("not an image"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.AssetSizes(ctx, []string{ref.Key})
	if err == nil {
		t.Fatal("坏字节应报错")
	}
	if !strings.Contains(err.Error(), ref.Key[:8]) {
		t.Fatalf("错误应带 hash 前 8 位：%v", err)
	}
}
