package store

import (
	"context"
	"errors"
	"testing"
)

func groupIDsOf(groups []FavoriteGroup) []int64 {
	out := make([]int64, 0, len(groups))
	for _, g := range groups {
		out = append(out, g.ID)
	}
	return out
}

func TestFavoriteGroupCRUDAndListFilter(t *testing.T) {
	st := metaStore(t)
	ctx := context.Background()
	a := recordMeta(t, st, "甲", 100).ID
	b := recordMeta(t, st, "乙", 200).ID
	c := recordMeta(t, st, "丙", 300).ID
	for _, id := range []int64{a, b, c} {
		if err := st.SetFavorite(ctx, id, true); err != nil {
			t.Fatal(err)
		}
	}

	work, err := st.CreateFavoriteGroup(ctx, "  工作  ")
	if err != nil || work.Name != "工作" {
		t.Fatalf("新建分组不对：%+v err=%v", work, err)
	}
	life, err := st.CreateFavoriteGroup(ctx, "生活")
	if err != nil {
		t.Fatal(err)
	}

	// 重名（不分大小写）、空名、过长、保留名都拒。
	if _, err := st.CreateFavoriteGroup(ctx, "工作"); !errors.Is(err, ErrFavoriteGroupNameTaken) {
		t.Fatalf("重名应拒绝，得到 %v", err)
	}
	upper, err := st.CreateFavoriteGroup(ctx, "Work")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateFavoriteGroup(ctx, "work"); !errors.Is(err, ErrFavoriteGroupNameTaken) {
		t.Fatalf("大小写重名应拒绝，得到 %v", err)
	}
	if _, err := st.CreateFavoriteGroup(ctx, "   "); !errors.Is(err, ErrFavoriteGroupNameEmpty) {
		t.Fatalf("空名应拒绝，得到 %v", err)
	}
	if _, err := st.CreateFavoriteGroup(ctx, "一二三四五六七八九十一二三四五六七八九十一"); !errors.Is(err, ErrFavoriteGroupNameTooLong) {
		t.Fatalf("过长应拒绝，得到 %v", err)
	}
	if _, err := st.CreateFavoriteGroup(ctx, "默认"); !errors.Is(err, ErrFavoriteGroupNameReserved) {
		t.Fatalf("保留名应拒绝，得到 %v", err)
	}

	// 多组：甲挂 工作+生活，乙只挂工作，丙不挂（默认）。
	if err := st.SetFavoriteGroups(ctx, a, []int64{work.ID, life.ID, work.ID}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetFavoriteGroups(ctx, b, []int64{work.ID}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetFavoriteGroups(ctx, c, []int64{9999}); !errors.Is(err, ErrFavoriteGroupNotFound) {
		t.Fatalf("不存在的分组应整批拒绝，得到 %v", err)
	}
	// 拒绝后旧关系不动：甲仍是两组，丙仍无组。
	forGroups, err := st.FavoriteGroupsFor(ctx, []int64{a, b, c})
	if err != nil {
		t.Fatal(err)
	}
	if got := groupIDsOf(forGroups[a]); len(got) != 2 || got[0] != work.ID || got[1] != life.ID {
		t.Fatalf("甲的组不对：%v", got)
	}
	if len(forGroups[c]) != 0 {
		t.Fatalf("丙不该有组：%v", forGroups[c])
	}

	// 计数：工作 2（甲、乙）、生活 1（甲）、Work 0。
	groups, err := st.ListFavoriteGroups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, g := range groups {
		counts[g.Name] = g.Count
	}
	if counts["工作"] != 2 || counts["生活"] != 1 || counts["Work"] != 0 {
		t.Fatalf("分组计数不对：%v", counts)
	}
	total, ungrouped, err := st.FavoriteCounts(ctx)
	if err != nil || total != 3 || ungrouped != 1 {
		t.Fatalf("收藏计数不对：total=%d ungrouped=%d err=%v", total, ungrouped, err)
	}

	// 按组筛：工作 → 甲、乙；生活 → 甲；默认 → 丙。
	idsOf := func(filter ListFilter) []int64 {
		t.Helper()
		list, err := st.ListTextHistory(ctx, filter)
		if err != nil {
			t.Fatalf("ListTextHistory(%+v) 失败：%v", filter, err)
		}
		out := make([]int64, 0, len(list.Rows))
		for _, row := range list.Rows {
			out = append(out, row.ID)
		}
		return out
	}
	inGroup := func(ids []int64, want ...int64) bool {
		if len(ids) != len(want) {
			return false
		}
		seen := map[int64]bool{}
		for _, id := range ids {
			seen[id] = true
		}
		for _, id := range want {
			if !seen[id] {
				return false
			}
		}
		return true
	}
	if got := idsOf(ListFilter{PageSize: 100, FavoriteGroup: work.ID}); !inGroup(got, a, b) {
		t.Fatalf("按工作筛出 %v", got)
	}
	if got := idsOf(ListFilter{PageSize: 100, FavoriteGroup: life.ID}); !inGroup(got, a) {
		t.Fatalf("按生活筛出 %v", got)
	}
	if got := idsOf(ListFilter{PageSize: 100, FavoriteGroup: -1}); !inGroup(got, c) {
		t.Fatalf("默认分组应只有丙，得到 %v", got)
	}
	if got := idsOf(ListFilter{PageSize: 100, FavoriteGroup: 0}); !inGroup(got, a, b, c) {
		t.Fatalf("不按组筛应有三条，得到 %v", got)
	}

	// 改名：重复拒、保留名拒、不存在拒，都不改原名。
	if err := st.RenameFavoriteGroup(ctx, work.ID, "生活"); !errors.Is(err, ErrFavoriteGroupNameTaken) {
		t.Fatalf("改成已有名字应拒绝，得到 %v", err)
	}
	if err := st.RenameFavoriteGroup(ctx, work.ID, "全部"); !errors.Is(err, ErrFavoriteGroupNameReserved) {
		t.Fatalf("改成保留名应拒绝，得到 %v", err)
	}
	if err := st.RenameFavoriteGroup(ctx, 9999, "随便"); !errors.Is(err, ErrFavoriteGroupNotFound) {
		t.Fatalf("改不存在分组应拒绝，得到 %v", err)
	}
	if err := st.RenameFavoriteGroup(ctx, work.ID, "项目"); err != nil {
		t.Fatalf("改名失败：%v", err)
	}
	// 改成自己原名（大小写不同也算自己）：允许。
	if err := st.RenameFavoriteGroup(ctx, upper.ID, "WORK"); err != nil {
		t.Fatalf("自己改大小写应允许：%v", err)
	}

	// 删组：只删这层，图和收藏都不动；只挂它的（乙）落回默认。
	if err := st.DeleteFavoriteGroup(ctx, life.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteFavoriteGroup(ctx, life.ID); !errors.Is(err, ErrFavoriteGroupNotFound) {
		t.Fatalf("删不存在分组应报错，得到 %v", err)
	}
	if err := st.DeleteFavoriteGroup(ctx, work.ID); err != nil {
		t.Fatal(err)
	}
	if got := idsOf(ListFilter{PageSize: 100, FavoriteGroup: -1}); !inGroup(got, a, b, c) {
		t.Fatalf("两组都删后全落回默认，得到 %v", got)
	}
	remaining, _ := st.ListFavoriteGroups(ctx)
	if len(remaining) != 1 || remaining[0].Name != "WORK" {
		t.Fatalf("剩余分组不对：%+v", remaining)
	}

	// 取消收藏：挂的组一并清掉，重新收藏回默认。
	if err := st.SetFavoriteGroups(ctx, a, []int64{upper.ID}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetFavorite(ctx, a, false); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListFavoriteGroups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range list {
		if g.ID == upper.ID && g.Count != 0 {
			t.Fatalf("取消收藏后分组计数应归零：%+v", g)
		}
	}
	if err := st.SetFavorite(ctx, a, true); err != nil {
		t.Fatal(err)
	}
	forGroups, _ = st.FavoriteGroupsFor(ctx, []int64{a})
	if len(forGroups[a]) != 0 {
		t.Fatalf("重新收藏应回到默认，旧分组不该回来：%+v", forGroups[a])
	}

	// 删历史：关联一并清掉，不挡删除。
	if err := st.SetFavoriteGroups(ctx, b, []int64{upper.ID}); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(ctx, b); err != nil {
		t.Fatalf("删历史失败：%v", err)
	}
	var orphans int64
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM favorite_group_items WHERE history_id = ?", b).Scan(&orphans); err != nil {
		t.Fatal(err)
	}
	if orphans != 0 {
		t.Fatalf("删历史后分组关系应清掉，还剩 %d 条", orphans)
	}
}
