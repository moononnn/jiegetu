package main

import (
	"context"

	"goapp/internal/clipboard"
	"goapp/internal/store"
)

// —— 一摞落进剪贴板历史 ——
// 一摞成型（第二项进来）就在 stash_groups 记一条，成员是对剪贴板历史单条的引用：
// 文字/文件用 content_key，图片另带原件 sha256（监听记录可能是多格式，按图认更稳）。
// 之后每增减一项、编辑一项都同步更新同一条；过期只收面板，记录留着；
// 用户点「清空」才删记录（单条历史不动）。剪贴板记录关闭时不写。

func (svc *stashService) stashHistoryEnabled() bool {
	if svc == nil || svc.shell == nil {
		return false
	}
	clip := svc.shell.clipboard()
	if clip == nil {
		return false
	}
	return clip.clipboardSettings().Enabled
}

func stashMemberPreview(item *stashItem) string {
	switch item.Kind {
	case stashKindText:
		return stashTextPreview(item.Text)
	case stashKindFiles:
		return stashFilesPreview(item.Files)
	default:
		return "图片"
	}
}

// syncStashRecord 把当前这一摞同步到历史：没成型不写，成型后新建或更新同一条。
// 写库不占 svc.mu；写完回写行号前核对摞没被清掉/换掉（gen 没变）。
func (svc *stashService) syncStashRecord() {
	if svc == nil || !svc.stashHistoryEnabled() {
		return
	}
	clip := svc.shell.clipboard()
	st, err := clip.db()
	if err != nil {
		return
	}
	svc.recordMu.Lock()
	defer svc.recordMu.Unlock()
	svc.mu.Lock()
	if len(svc.items) < 2 {
		svc.mu.Unlock()
		return
	}
	gen := svc.gen
	recordID := svc.recordID
	members := make([]store.StashMember, 0, len(svc.items))
	for _, item := range svc.items {
		members = append(members, store.StashMember{
			Key: item.Key, Asset: item.Asset, Kind: item.Kind, Preview: stashMemberPreview(item),
		})
	}
	svc.mu.Unlock()
	ctx := context.Background()
	now := svc.timeNow().UnixMilli()
	if recordID > 0 {
		if ok, err := st.UpdateStashGroup(ctx, recordID, members, now); err == nil && ok {
			return
		}
		// 记录在历史里被删了或更新失败：下面新建一条。
	}
	id, err := st.CreateStashGroup(ctx, members, now)
	if err != nil {
		return
	}
	svc.mu.Lock()
	if svc.gen == gen && len(svc.items) >= 2 {
		svc.recordID = id
	}
	svc.mu.Unlock()
	clip.bumpRevision()
	clip.emitState()
}

// deleteStashRecordLocked 删一条摞记录（调用方持有 recordMu）；单条历史不动。
func (svc *stashService) deleteStashRecordLocked(id int64) {
	if id <= 0 || svc == nil || svc.shell == nil {
		return
	}
	clip := svc.shell.clipboard()
	if clip == nil {
		return
	}
	st, err := clip.db()
	if err != nil {
		return
	}
	if ok, err := st.DeleteStashGroup(context.Background(), id); err == nil && ok {
		clip.bumpRevision()
		clip.emitState()
	}
}

// recordStashEdited 把编辑后的文字/图片记进剪贴板历史，好让摞成员按内容键找回它。
func (svc *stashService) recordStashEdited(kind, text string, png []byte) {
	if svc == nil || !svc.stashHistoryEnabled() {
		return
	}
	clip := svc.shell.clipboard()
	st, err := clip.db()
	if err != nil {
		return
	}
	var entries []store.RecordEntry
	switch kind {
	case stashKindText:
		entries = []store.RecordEntry{{Format: "text", Bytes: clipboard.EncodeTextBytes(text)}}
	case stashKindImage:
		entries = []store.RecordEntry{{Format: "png", Bytes: png}}
	default:
		return
	}
	if _, err := st.Record(context.Background(), store.RecordInput{
		Entries: entries, Source: "截个图", QuotaLimit: clip.clipboardSettings().MaxStorageBytes,
	}); err != nil {
		return
	}
	clip.bumpRevision()
	clip.emitState()
}
