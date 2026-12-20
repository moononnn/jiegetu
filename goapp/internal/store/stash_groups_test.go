package store

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"testing"

	"goapp/internal/clipboard"
)

func stashMembersFor(t *testing.T, texts ...string) []StashMember {
	t.Helper()
	members := make([]StashMember, 0, len(texts))
	for _, text := range texts {
		members = append(members, StashMember{
			Key:     stashKeyForText(text),
			Kind:    "text",
			Preview: text,
		})
	}
	return members
}

func stashKeyForText(text string) string {
	normalized, err := clipboard.NormalizeEntries([]clipboard.Entry{{Key: "text", Bytes: clipboard.EncodeTextBytes(text)}})
	if err != nil {
		return ""
	}
	return clipboard.DedupeKey(normalized)
}

func TestStashGroupCreateUpdateListDelete(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	first, err := st.CreateStashGroup(ctx, stashMembersFor(t, "第一段", "第二段"), 1000)
	if err != nil || first <= 0 {
		t.Fatalf("创建摞记录失败：id=%d err=%v", first, err)
	}
	group, err := st.GetStashGroup(ctx, first)
	if err != nil || group == nil {
		t.Fatalf("读摞记录失败：%+v err=%v", group, err)
	}
	if len(group.Members) != 2 || group.Members[0].Preview != "第一段" || group.CreatedAt != 1000 {
		t.Fatalf("摞记录内容不对：%+v", group)
	}
	if group.Summary != "2 项 · 2 段文字 · 第一段 第二段" {
		t.Fatalf("摘要不对：%q", group.Summary)
	}

	ok, err := st.UpdateStashGroup(ctx, first, stashMembersFor(t, "第一段", "第二段", "第三段"), 2000)
	if err != nil || !ok {
		t.Fatalf("更新摞记录失败：ok=%v err=%v", ok, err)
	}
	group, _ = st.GetStashGroup(ctx, first)
	if len(group.Members) != 3 || group.UpdatedAt != 2000 || group.CreatedAt != 1000 {
		t.Fatalf("更新后不对：%+v", group)
	}

	second, err := st.CreateStashGroup(ctx, stashMembersFor(t, "另一摞"), 3000)
	if err != nil {
		t.Fatal(err)
	}
	list, err := st.ListStashGroups(ctx, StashListFilter{Page: 1})
	if err != nil || list.Total != 2 || len(list.Rows) != 2 || list.Rows[0].ID != second || list.Rows[1].ID != first {
		t.Fatalf("列表应按最近更新倒序：%+v err=%v", list, err)
	}
	searched, err := st.ListStashGroups(ctx, StashListFilter{Query: "第三段"})
	if err != nil || searched.Total != 1 || searched.Rows[0].ID != first {
		t.Fatalf("按成员文字搜索不对：%+v err=%v", searched, err)
	}

	if ok, err := st.UpdateStashGroup(ctx, 99999, stashMembersFor(t, "x"), 4000); err != nil || ok {
		t.Fatalf("更新不存在的摞应返回 false：ok=%v err=%v", ok, err)
	}
	if ok, err := st.DeleteStashGroup(ctx, first); err != nil || !ok {
		t.Fatalf("删除摞记录失败：ok=%v err=%v", ok, err)
	}
	if group, _ := st.GetStashGroup(ctx, first); group != nil {
		t.Fatalf("删后还能读到：%+v", group)
	}
	if ok, _ := st.DeleteStashGroup(ctx, first); ok {
		t.Fatal("重复删除不应再返回 true")
	}
}

func TestStashIndexPrefersNewestGroupAndMatchesAsset(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	textKey := stashKeyForText("同一段")
	oldID, _ := st.CreateStashGroup(ctx, []StashMember{{Key: textKey, Kind: "text", Preview: "同一段"}, {Key: "other", Kind: "text"}}, 1000)
	newID, _ := st.CreateStashGroup(ctx, []StashMember{{Asset: "asset-1", Key: "k1", Kind: "image"}, {Key: textKey, Kind: "text"}}, 2000)

	index, err := st.StashIndex(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if ref, ok := index.Lookup(textKey, ""); !ok || ref.GroupID != newID || ref.Pos != 2 || ref.Count != 2 {
		t.Fatalf("同一内容进两摞应取最近的一摞：%+v ok=%v", ref, ok)
	}
	if ref, ok := index.Lookup("whatever", "asset-1"); !ok || ref.GroupID != newID || ref.Pos != 1 {
		t.Fatalf("图片应按指纹匹配：%+v ok=%v", ref, ok)
	}
	if ref, ok := index.Lookup("other", ""); !ok || ref.GroupID != oldID {
		t.Fatalf("旧摞里独有成员仍归旧摞：%+v ok=%v", ref, ok)
	}
	if _, ok := index.Lookup("missing", "missing-asset"); ok {
		t.Fatal("不在摞里的内容不该有归属")
	}
}

func TestHistoryByAssetOrKey(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	text := recordText(t, st, "找得到我", 1000)
	textKey := stashKeyForText("找得到我")
	row, err := st.HistoryByAssetOrKey(ctx, "", textKey)
	if err != nil || row == nil || row.ID != text.ID {
		t.Fatalf("按内容键找历史失败：%+v err=%v", row, err)
	}
	if row, err := st.HistoryByAssetOrKey(ctx, "", stashKeyForText("没记过")); err != nil || row != nil {
		t.Fatalf("找不到应返回 nil：%+v err=%v", row, err)
	}
	// 图片：按原件指纹匹配，内容键可以是另一组格式算出来的。
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	pngBytes := buf.Bytes()
	res, err := st.Record(ctx, RecordInput{
		Entries: []RecordEntry{
			{Format: "png", Bytes: pngBytes},
			{Format: "text", Bytes: clipboard.EncodeTextBytes("ignored")},
		},
		Now: func() int64 { return 2000 },
	})
	if err != nil {
		t.Fatal(err)
	}
	found, err := st.HistoryByAssetOrKey(ctx, "not-the-real-asset", res.Key)
	if err != nil || found == nil || found.ID != res.ID {
		t.Fatalf("按内容键兜底失败：%+v err=%v", found, err)
	}
}
