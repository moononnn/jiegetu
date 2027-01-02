package main

import (
	"context"
	"strings"
	"testing"
)

func TestClipboardFavoriteGroupsFlow(t *testing.T) {
	svc, st, _ := newTestClipboardService(t)
	ctx := context.Background()
	a := recordText(t, st, "第一条", "QQ")
	b := recordText(t, st, "第二条", "QQ")

	if _, err := svc.Favorite(map[string]any{"id": float64(a), "value": true}); err != nil {
		t.Fatalf("收藏失败：%v", err)
	}
	if _, err := svc.CreateFavoriteGroup(map[string]any{"name": "  "}); err == nil || !strings.Contains(err.Error(), "不能为空") {
		t.Fatalf("空分组名应拒绝：%v", err)
	}
	work, err := svc.CreateFavoriteGroup(map[string]any{"name": "工作"})
	if err != nil || work.ID <= 0 || work.Name != "工作" {
		t.Fatalf("新建分组失败：%+v err=%v", work, err)
	}
	if _, err := svc.CreateFavoriteGroup(map[string]any{"name": "工作"}); err == nil || !strings.Contains(err.Error(), "同名") {
		t.Fatalf("重名分组应拒绝：%v", err)
	}
	material, err := svc.CreateFavoriteGroup(map[string]any{"name": "素材"})
	if err != nil {
		t.Fatalf("新建第二个分组失败：%v", err)
	}

	list, err := svc.FavoriteGroups(map[string]any{})
	if err != nil || list.Total != 1 || list.Default != 1 || len(list.Groups) != 2 {
		t.Fatalf("初始收藏分组清单不对：%+v err=%v", list, err)
	}

	// 进组即收藏：b 还没收藏，设组后变收藏并挂上两组。
	row, err := svc.SetFavoriteGroups(map[string]any{"id": float64(b), "groupIds": []any{float64(work.ID), float64(material.ID)}})
	if err != nil || row == nil || !row.Favorite || len(row.FavGroups) != 2 {
		t.Fatalf("设组后行不对：%+v err=%v", row, err)
	}
	if row.FavGroups[0].Name != "工作" || row.FavGroups[1].Name != "素材" {
		t.Fatalf("行内分组名不对：%+v", row.FavGroups)
	}

	// 多组筛选：工作/素材都含 b；默认只有 a。
	inGroup := func(id int64) []int64 {
		t.Helper()
		res, err := svc.List(map[string]any{"favorite": true, "group": float64(id)})
		if err != nil {
			t.Fatalf("按组筛选失败：%v", err)
		}
		out := make([]int64, 0, len(res.Rows))
		a := 0
		for _, r := range res.Rows {
			out = append(out, r.ID)
			if id > 0 && len(r.FavGroups) == 0 {
				a++
			}
		}
		if a > 0 {
			t.Fatalf("按自定义组筛出的行应带 favGroups：%+v", res.Rows)
		}
		return out
	}
	if got := inGroup(work.ID); len(got) != 1 || got[0] != b {
		t.Fatalf("工作分组应只有 b，得到 %v", got)
	}
	if got := inGroup(-1); len(got) != 1 || got[0] != a {
		t.Fatalf("默认分组应只有 a，得到 %v", got)
	}
	all, err := svc.List(map[string]any{"favorite": true})
	if err != nil || len(all.Rows) != 2 {
		t.Fatalf("全部收藏应有两条：%+v err=%v", all, err)
	}

	list, _ = svc.FavoriteGroups(map[string]any{})
	if list.Groups[0].Count != 1 || list.Groups[1].Count != 1 || list.Total != 2 || list.Default != 1 {
		t.Fatalf("多组计数不对：%+v", list)
	}

	// 改名：重复拒、成功后排到新名字。
	if _, err := svc.RenameFavoriteGroup(map[string]any{"id": float64(work.ID), "name": "素材"}); err == nil {
		t.Fatal("改成已有分组名应拒绝")
	}
	if _, err := svc.RenameFavoriteGroup(map[string]any{"id": float64(work.ID), "name": "项目"}); err != nil {
		t.Fatalf("改名失败：%v", err)
	}
	list, _ = svc.FavoriteGroups(map[string]any{})
	if list.Groups[0].Name != "项目" {
		t.Fatalf("改名后清单不对：%+v", list.Groups)
	}

	// 删组：b 的收藏还在，只剩“素材”；a 仍在默认。
	if _, err := svc.DeleteFavoriteGroup(map[string]any{"id": float64(work.ID)}); err != nil {
		t.Fatalf("删组失败：%v", err)
	}
	row, _ = svc.Get(map[string]any{"id": float64(b)})
	if row == nil || !row.Favorite || len(row.FavGroups) != 1 || row.FavGroups[0].Name != "素材" {
		t.Fatalf("删组后 b 应只剩素材组：%+v", row)
	}

	// 取消收藏：挂的组一起摘掉。
	if _, err := svc.Favorite(map[string]any{"id": float64(b), "value": false}); err != nil {
		t.Fatalf("取消收藏失败：%v", err)
	}
	row, _ = svc.Get(map[string]any{"id": float64(b)})
	if row == nil || row.Favorite || len(row.FavGroups) != 0 {
		t.Fatalf("取消收藏后应无分组：%+v", row)
	}
	list, _ = svc.FavoriteGroups(map[string]any{})
	if list.Groups[0].Count != 0 || list.Total != 1 || list.Default != 1 {
		t.Fatalf("取消收藏后计数不对：%+v", list)
	}

	// 非法筛选值报错。
	if _, err := svc.List(map[string]any{"favorite": true, "group": "工作"}); err == nil {
		t.Fatal("字符串分组筛选应报错")
	}
	_ = ctx
}

func TestSelectionFavoriteCaptureAndGrouping(t *testing.T) {
	shell, live, _ := newTestShell(t, false)
	svc := &selectionService{shell: shell}
	clip := shell.clipboard()
	t.Cleanup(func() {
		if clip.store != nil {
			_ = clip.store.Close()
		}
		if activeClipboardService == clip {
			activeClipboardService = nil
		}
	})
	st, err := clip.db()
	if err != nil {
		t.Fatalf("打开剪贴板库失败：%v", err)
	}

	before, err := svc.FavoriteGroups()
	if err != nil || before.Total != 0 || before.Default != 0 || len(before.Groups) != 0 {
		t.Fatalf("空库分组清单不对：%+v err=%v", before, err)
	}
	work, err := svc.FavoriteCreateGroup("工作")
	if err != nil || work.ID <= 0 {
		t.Fatalf("新建收藏分组失败：%+v err=%v", work, err)
	}

	rect := frameRect{X: 10, Y: 20, Width: 100, Height: 50}
	state, err := svc.FavoriteCapture(rect, "", false, 400, 300)
	if err != nil || state.ID <= 0 || !state.Favorite || len(state.Groups) != 0 {
		t.Fatalf("收藏成图失败：%+v err=%v", state, err)
	}
	// 同一张图再收藏一次：复用同一条历史，不重复建。
	again, err := svc.FavoriteCapture(rect, "", false, 400, 300)
	if err != nil || again.ID != state.ID {
		t.Fatalf("同图应复用同一条：first=%d again=%d err=%v", state.ID, again.ID, err)
	}
	var count int
	if err := st.DB().QueryRow("SELECT COUNT(*) FROM history").Scan(&count); err != nil || count != 1 {
		t.Fatalf("历史应只有一条，得到 %d（err=%v）", count, err)
	}
	// 默认分组计数 1，自定义组 0。
	after, _ := svc.FavoriteGroups()
	if after.Total != 1 || after.Default != 1 || after.Groups[0].Count != 0 {
		t.Fatalf("收藏后计数不对：%+v", after)
	}

	// 勾组（多选）：进工作组，默认分组清空。
	grouped, err := svc.FavoriteSetGroups(state.ID, []any{float64(work.ID)})
	if err != nil || !grouped.Favorite || len(grouped.Groups) != 1 || grouped.Groups[0].Name != "工作" {
		t.Fatalf("勾组结果不对：%+v err=%v", grouped, err)
	}
	after, _ = svc.FavoriteGroups()
	if after.Default != 0 || after.Groups[0].Count != 1 {
		t.Fatalf("勾组后计数不对：%+v", after)
	}

	// 传不存在的组：拒绝，旧关系不动。
	if _, err := svc.FavoriteSetGroups(state.ID, []any{float64(9999)}); err == nil {
		t.Fatal("不存在的组应拒绝")
	}
	kept, err := clip.favoriteStateOf(context.Background(), state.ID)
	if err != nil || len(kept.Groups) != 1 || kept.Groups[0].ID != work.ID {
		t.Fatalf("失败后分组应保留原样：%+v err=%v", kept, err)
	}

	// 取消收藏：组一起摘掉；再收藏回默认分组。
	off, err := svc.FavoriteSet(state.ID, false)
	if err != nil || off.Favorite || len(off.Groups) != 0 {
		t.Fatalf("取消收藏结果不对：%+v err=%v", off, err)
	}
	back, err := svc.FavoriteSet(state.ID, true)
	if err != nil || !back.Favorite || len(back.Groups) != 0 {
		t.Fatalf("重新收藏应回默认分组：%+v err=%v", back, err)
	}

	// 会话关掉后收藏失败，不写库。
	live.mu.Lock()
	live.closed = true
	live.mu.Unlock()
	if _, err := svc.FavoriteCapture(rect, "", false, 400, 300); err == nil {
		t.Fatal("会话已结束应拒绝收藏")
	}
}
