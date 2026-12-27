package store

import (
	"context"
	"reflect"
	"sort"
	"strings"
	"testing"

	"goapp/internal/clipboard"
)

func metaStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func recordMeta(t *testing.T, st *Store, text string, now int64) RecordResult {
	t.Helper()
	res, err := st.RecordText(context.Background(), RecordInput{Bytes: clipboard.EncodeTextBytes(text), Now: func() int64 { return now }})
	if err != nil {
		t.Fatalf("RecordText(%q) 失败：%v", text, err)
	}
	return res
}

func listByID(t *testing.T, st *Store, id int64) HistoryRow {
	t.Helper()
	list, err := st.ListTextHistory(context.Background(), ListFilter{PageSize: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range list.Rows {
		if row.ID == id {
			return row
		}
	}
	t.Fatalf("列表缺少 id=%d", id)
	return HistoryRow{}
}

func sortedTags(row HistoryRow) []string {
	out := append([]string(nil), row.Tags...)
	sort.Strings(out)
	return out
}

func TestSetFavoritePinnedNoteAndList(t *testing.T) {
	st := metaStore(t)
	ctx := context.Background()
	a := recordMeta(t, st, "甲", 100)
	b := recordMeta(t, st, "乙", 200)

	if err := st.SetFavorite(ctx, a.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetPinned(ctx, b.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetNote(ctx, a.ID, "备注甲"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetFavorite(ctx, 9999, true); err == nil {
		t.Fatal("不存在 ID 应拒绝")
	}
	if err := st.SetPinned(ctx, 9999, true); err == nil {
		t.Fatal("不存在 ID 应拒绝")
	}
	if err := st.SetNote(ctx, 9999, "x"); err == nil {
		t.Fatal("不存在 ID 应拒绝")
	}

	list, err := st.ListTextHistory(ctx, ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Rows) != 2 || list.Rows[0].ID != b.ID || !list.Rows[0].Pinned {
		t.Fatalf("置顶排序不符：%+v", list.Rows)
	}
	if list.Rows[1].ID != a.ID || !list.Rows[1].Favorite || list.Rows[1].Note != "备注甲" {
		t.Fatalf("收藏/备注不符：%+v", list.Rows[1])
	}

	fav, err := st.ListTextHistory(ctx, ListFilter{Favorite: true})
	if err != nil {
		t.Fatal(err)
	}
	if fav.Total != 1 || len(fav.Rows) != 1 || fav.Rows[0].ID != a.ID {
		t.Fatalf("favorite 过滤不符：%+v", fav)
	}
}

func TestSetLocked(t *testing.T) {
	st := metaStore(t)
	ctx := context.Background()
	a := recordMeta(t, st, "锁住的条", 100)
	b := recordMeta(t, st, "没锁的条", 200)

	if err := st.SetLocked(ctx, a.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLocked(ctx, 9999, true); err == nil {
		t.Fatal("不存在 ID 应拒绝")
	}
	if got := listByID(t, st, a.ID); !got.Locked {
		t.Fatalf("锁没落库：%+v", got)
	}
	if got := listByID(t, st, b.ID); got.Locked {
		t.Fatalf("没锁的条不该带 locked：%+v", got)
	}
	if err := st.SetLocked(ctx, a.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := listByID(t, st, a.ID); got.Locked {
		t.Fatalf("解锁没落库：%+v", got)
	}
}

func TestSetTags(t *testing.T) {
	st := metaStore(t)
	ctx := context.Background()
	a := recordMeta(t, st, "标签项", 100)

	if err := st.SetTags(ctx, a.ID, []string{" 工作 ", "生活", "工作"}); err != nil {
		t.Fatal(err)
	}
	if got := sortedTags(listByID(t, st, a.ID)); !reflect.DeepEqual(got, []string{"工作", "生活"}) {
		t.Fatalf("去重/trim 后标签不符：%v", got)
	}
	byTag, err := st.ListTextHistory(ctx, ListFilter{Tag: "工作"})
	if err != nil {
		t.Fatal(err)
	}
	if byTag.Total != 1 || len(byTag.Rows) != 1 || byTag.Rows[0].ID != a.ID {
		t.Fatalf("tag 过滤不符：%+v", byTag)
	}

	if err := st.SetTags(ctx, a.ID, make([]string, 21)); err == nil {
		t.Fatal("21 个标签应拒绝")
	}
	if err := st.SetTags(ctx, a.ID, []string{strings.Repeat("x", 41)}); err == nil {
		t.Fatal("41 字标签应拒绝")
	}
	if err := st.SetTags(ctx, a.ID, []string{"   "}); err == nil {
		t.Fatal("纯空白标签应拒绝")
	}
	if err := st.SetTags(ctx, 9999, []string{"x"}); err == nil {
		t.Fatal("不存在 ID 应拒绝")
	}
	if got := sortedTags(listByID(t, st, a.ID)); !reflect.DeepEqual(got, []string{"工作", "生活"}) {
		t.Fatalf("坏输入后旧标签被动：%v", got)
	}
}

func TestSetTagsTxRollbackKeepsOld(t *testing.T) {
	st := metaStore(t)
	ctx := context.Background()
	a := recordMeta(t, st, "回滚", 100)
	if err := st.SetTags(ctx, a.ID, []string{"旧"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`CREATE TRIGGER block_ht BEFORE INSERT ON history_tags BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = st.DB().Exec("DROP TRIGGER block_ht") }()

	if err := st.SetTags(ctx, a.ID, []string{"新"}); err == nil {
		t.Fatal("触发器应让 SetTags 失败")
	}
	if got := sortedTags(listByID(t, st, a.ID)); !reflect.DeepEqual(got, []string{"旧"}) {
		t.Fatalf("回滚后旧标签丢失：%v", got)
	}
}

func TestTouch(t *testing.T) {
	st := metaStore(t)
	ctx := context.Background()
	a := recordMeta(t, st, "旧", 100)
	recordMeta(t, st, "新", 200)

	if err := st.Touch(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	var lastUsed int64
	if err := st.DB().QueryRow("SELECT last_used_at FROM history WHERE id = ?", a.ID).Scan(&lastUsed); err != nil {
		t.Fatal(err)
	}
	if lastUsed <= 200 {
		t.Fatalf("touch 未推进 last_used_at：%d", lastUsed)
	}
	list, err := st.ListTextHistory(ctx, ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if list.Rows[0].ID != a.ID {
		t.Fatalf("touch 后应排最前：%+v", list.Rows)
	}
	if err := st.Touch(ctx, 0); err == nil {
		t.Fatal("id=0 应拒绝")
	}
	if err := st.Touch(ctx, 9999); err == nil {
		t.Fatal("不存在 ID 应拒绝")
	}
}

func TestMetaReopen(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()
	st, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	a := recordMeta(t, st, "持久", 100)
	if err := st.SetFavorite(ctx, a.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetPinned(ctx, a.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetNote(ctx, a.ID, "备注"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetTags(ctx, a.ID, []string{"标签"}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	row := listByID(t, st2, a.ID)
	if !row.Favorite || !row.Pinned || row.Note != "备注" || !reflect.DeepEqual(row.Tags, []string{"标签"}) {
		t.Fatalf("重开后元数据丢失：%+v", row)
	}
}

func TestSetNoteAndTagUTF16Limits(t *testing.T) {
	st := metaStore(t)
	ctx := context.Background()
	a := recordMeta(t, st, "长度", 100)

	if err := st.SetNote(ctx, a.ID, strings.Repeat("😀", 2000)); err != nil {
		t.Fatalf("4000 UTF-16 单位备注应接受：%v", err)
	}
	if err := st.SetNote(ctx, a.ID, strings.Repeat("😀", 2001)); err == nil {
		t.Fatal("4002 UTF-16 单位备注应拒绝")
	}
	if err := st.SetTags(ctx, a.ID, []string{strings.Repeat("😀", 20)}); err != nil {
		t.Fatalf("40 UTF-16 单位标签应接受：%v", err)
	}
	if err := st.SetTags(ctx, a.ID, []string{strings.Repeat("😀", 21)}); err == nil {
		t.Fatal("42 UTF-16 单位标签应拒绝")
	}
}

// Legacy databases allow U+001F in names. Reading into the Go list does not split them.
func TestSetTagsPreservesUnitSeparator(t *testing.T) {
	st := metaStore(t)
	ctx := context.Background()
	a := recordMeta(t, st, "分隔符", 100)
	if err := st.SetTags(ctx, a.ID, []string{"a\x1fb"}); err != nil {
		t.Fatalf("旧端允许 chr31 标签，SetTags 不应拒绝：%v", err)
	}
	if got := listByID(t, st, a.ID).Tags; !reflect.DeepEqual(got, []string{"a\x1fb"}) {
		t.Fatalf("标签被拆成多段：%v", got)
	}
}
