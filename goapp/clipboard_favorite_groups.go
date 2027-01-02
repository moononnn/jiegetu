package main

import (
	"context"
	"errors"

	"goapp/internal/store"
)

// 收藏分组（收藏页与截图浮层共用）：
// 默认分组不建行，“收藏了但没挂任何自定义分组”就是默认分组；
// 一条收藏可以同时挂多个自定义分组（多对多），取消收藏时一起清掉。

const favoriteCaptureSource = "截个图"

// clipFavoriteRef 是挂在一条记录上的分组（只有 id 和名字）。
type clipFavoriteRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type clipFavoriteGroup struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Count     int64  `json:"count"`
	CreatedAt int64  `json:"createdAt,omitempty"`
}

// clipFavoriteGroupList 是收藏分组清单：自定义分组（带条数）、收藏总数、默认分组条数。
type clipFavoriteGroupList struct {
	Groups  []clipFavoriteGroup `json:"groups"`
	Total   int64               `json:"total"`
	Default int64               `json:"default"`
}

// selectionFavoriteState 是选区浮层里“这张图现在收没收藏、挂了哪些组”。
type selectionFavoriteState struct {
	ID       int64             `json:"id"`
	Favorite bool              `json:"favorite"`
	Groups   []clipFavoriteRef `json:"groups"`
}

func clipFavoriteGroupsFrom(groups []store.FavoriteGroup) []clipFavoriteGroup {
	out := make([]clipFavoriteGroup, 0, len(groups))
	for _, group := range groups {
		out = append(out, clipFavoriteGroup{ID: group.ID, Name: group.Name, Count: group.Count, CreatedAt: group.CreatedAt})
	}
	return out
}

func clipFavoriteRefsFrom(groups []store.FavoriteGroup) []clipFavoriteRef {
	out := make([]clipFavoriteRef, 0, len(groups))
	for _, group := range groups {
		out = append(out, clipFavoriteRef{ID: group.ID, Name: group.Name})
	}
	return out
}

// favoriteGroupsData 读收藏分组清单，不查窗口 token（只给本服务与选区桥内部用）。
func (svc *clipboardService) favoriteGroupsData(ctx context.Context) (clipFavoriteGroupList, error) {
	st, err := svc.db()
	if err != nil {
		return clipFavoriteGroupList{}, err
	}
	groups, err := st.ListFavoriteGroups(ctx)
	if err != nil {
		return clipFavoriteGroupList{}, err
	}
	total, ungrouped, err := st.FavoriteCounts(ctx)
	if err != nil {
		return clipFavoriteGroupList{}, err
	}
	return clipFavoriteGroupList{Groups: clipFavoriteGroupsFrom(groups), Total: total, Default: ungrouped}, nil
}

// favoriteGroupsForRows 一次给一页记录配好各自挂的分组，失败不影响列表本身。
func (svc *clipboardService) favoriteGroupsForRows(ctx context.Context, ids []int64) map[int64][]clipFavoriteRef {
	out := make(map[int64][]clipFavoriteRef)
	if len(ids) == 0 {
		return out
	}
	st, err := svc.db()
	if err != nil {
		return out
	}
	groups, err := st.FavoriteGroupsFor(ctx, ids)
	if err != nil {
		return out
	}
	for id, list := range groups {
		if refs := clipFavoriteRefsFrom(list); len(refs) > 0 {
			out[id] = refs
		}
	}
	return out
}

func (svc *clipboardService) createFavoriteGroupData(ctx context.Context, name string) (clipFavoriteGroup, error) {
	st, err := svc.db()
	if err != nil {
		return clipFavoriteGroup{}, err
	}
	group, err := st.CreateFavoriteGroup(ctx, name)
	if err != nil {
		return clipFavoriteGroup{}, err
	}
	svc.bumpRevision()
	svc.emitState()
	return clipFavoriteGroup{ID: group.ID, Name: group.Name, Count: group.Count, CreatedAt: group.CreatedAt}, nil
}

// favoriteStateOf 读出某条记录的收藏状态与所挂分组。
func (svc *clipboardService) favoriteStateOf(ctx context.Context, id int64) (selectionFavoriteState, error) {
	row, err := svc.getRow(ctx, id)
	if err != nil {
		return selectionFavoriteState{}, err
	}
	if row == nil {
		return selectionFavoriteState{}, errors.New("这条记录已经不在了")
	}
	state := selectionFavoriteState{ID: row.ID, Favorite: row.Favorite, Groups: []clipFavoriteRef{}}
	if len(row.FavGroups) > 0 {
		state.Groups = append(state.Groups, row.FavGroups...)
	}
	return state, nil
}

// setFavoriteData 收藏/取消收藏一条历史；返回最新状态。取消收藏会清掉它的分组。
func (svc *clipboardService) setFavoriteData(ctx context.Context, id int64, value bool) (selectionFavoriteState, error) {
	st, err := svc.db()
	if err != nil {
		return selectionFavoriteState{}, err
	}
	if err := st.SetFavorite(ctx, id, value); err != nil {
		return selectionFavoriteState{}, err
	}
	svc.bumpRevision()
	svc.emitState()
	return svc.favoriteStateOf(ctx, id)
}

// setFavoriteGroupsData 整组替换一条记录挂的自定义分组；进组即收藏。
func (svc *clipboardService) setFavoriteGroupsData(ctx context.Context, id int64, groupIDs []int64) (selectionFavoriteState, error) {
	st, err := svc.db()
	if err != nil {
		return selectionFavoriteState{}, err
	}
	if err := st.SetFavorite(ctx, id, true); err != nil {
		return selectionFavoriteState{}, err
	}
	if err := st.SetFavoriteGroups(ctx, id, groupIDs); err != nil {
		return selectionFavoriteState{}, err
	}
	svc.bumpRevision()
	svc.emitState()
	return svc.favoriteStateOf(ctx, id)
}

// favoriteCapture 把一张成图写进历史并标成收藏（默认分组）；同一张图已存在就复用那一条。
func (svc *clipboardService) favoriteCapture(ctx context.Context, png []byte) (selectionFavoriteState, error) {
	if len(png) == 0 {
		return selectionFavoriteState{}, errors.New("成图为空，没法收藏")
	}
	st, err := svc.db()
	if err != nil {
		return selectionFavoriteState{}, err
	}
	result, err := st.Record(ctx, store.RecordInput{
		Entries:    []store.RecordEntry{{Format: "png", Bytes: png}},
		Source:     favoriteCaptureSource,
		QuotaLimit: svc.clipboardSettings().MaxStorageBytes,
	})
	if err != nil {
		return selectionFavoriteState{}, err
	}
	if err := st.SetFavorite(ctx, result.ID, true); err != nil {
		return selectionFavoriteState{}, err
	}
	svc.bumpRevision()
	svc.emitState()
	return svc.favoriteStateOf(ctx, result.ID)
}

func favoriteGroupIDsPayload(payload map[string]any, key string) ([]int64, error) {
	raw, exists := payload[key]
	if !exists || raw == nil {
		return []int64{}, nil
	}
	ids, ok := clipInt64Slice(raw)
	if !ok {
		return nil, errors.New("收藏分组参数无效")
	}
	return ids, nil
}

// —— 剪贴板页的桥方法 ——

func (svc *clipboardService) FavoriteGroups(payload map[string]any) (clipFavoriteGroupList, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipFavoriteGroupList{}, err
	}
	return svc.favoriteGroupsData(context.Background())
}

func (svc *clipboardService) CreateFavoriteGroup(payload map[string]any) (clipFavoriteGroup, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipFavoriteGroup{}, err
	}
	name, _ := clipString(payload["name"])
	return svc.createFavoriteGroupData(context.Background(), name)
}

func (svc *clipboardService) RenameFavoriteGroup(payload map[string]any) (clipOK, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipOK{}, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return clipOK{}, store.ErrFavoriteGroupNotFound
	}
	name, _ := clipString(payload["name"])
	st, err := svc.db()
	if err != nil {
		return clipOK{}, err
	}
	if err := st.RenameFavoriteGroup(context.Background(), id, name); err != nil {
		return clipOK{}, err
	}
	svc.bumpRevision()
	svc.emitState()
	return clipOK{OK: true}, nil
}

func (svc *clipboardService) DeleteFavoriteGroup(payload map[string]any) (clipOK, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipOK{}, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return clipOK{}, store.ErrFavoriteGroupNotFound
	}
	st, err := svc.db()
	if err != nil {
		return clipOK{}, err
	}
	if err := st.DeleteFavoriteGroup(context.Background(), id); err != nil {
		return clipOK{}, err
	}
	svc.bumpRevision()
	svc.emitState()
	return clipOK{OK: true}, nil
}

// SetFavoriteGroups 整组替换一条记录挂的自定义分组（空数组回默认分组）；进组即收藏。
func (svc *clipboardService) SetFavoriteGroups(payload map[string]any) (*clipRow, error) {
	if err := svc.authorize(payload, true); err != nil {
		return nil, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return nil, err
	}
	groupIDs, err := favoriteGroupIDsPayload(payload, "groupIds")
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	if _, err := svc.setFavoriteGroupsData(ctx, id, groupIDs); err != nil {
		return nil, err
	}
	return svc.getRow(ctx, id)
}
