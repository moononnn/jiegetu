package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"goapp/internal/clipboard"
	"goapp/internal/settings"
	"goapp/internal/store"
)

func newStashRecordTestShell(t *testing.T) (*webShell, *stashService, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	state := settings.Defaults()
	state.Clipboard.Enabled = true
	shell := &webShell{profile: &previewProfile{file: filepath.Join(dir, "settings.json"), state: state}}
	clip := shell.clipboard()
	svc := &stashService{shell: shell, now: func() time.Time { return time.Unix(1_700_000_000, 0) }}
	shell.stash = svc
	svc.registerHotkey = func(func()) error { return nil }
	svc.unregisterHotkey = func() {}
	t.Cleanup(func() {
		svc.mu.Lock()
		svc.clearLocked()
		svc.mu.Unlock()
	})
	st, err := clip.db()
	if err != nil {
		t.Fatalf("打开临时剪贴板库失败：%v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return shell, svc, st
}

func TestStashRecordFollowsStack(t *testing.T) {
	_, svc, st := newStashRecordTestShell(t)
	ctx := context.Background()
	base := time.Unix(1_700_000_000, 0)
	svc.now = func() time.Time { return base }

	svc.observeUserCopy(stashTextItem("第一段"))
	if list, _ := st.ListStashGroups(ctx, store.StashListFilter{}); list.Total != 0 {
		t.Fatalf("只有一项还不算摞，不该落记录：%+v", list)
	}

	base = base.Add(5 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("第二段"))
	list, err := st.ListStashGroups(ctx, store.StashListFilter{})
	if err != nil || list.Total != 1 || len(list.Rows) != 1 {
		t.Fatalf("第二项进来应记一条摞记录：%+v err=%v", list, err)
	}
	first := list.Rows[0]
	if len(first.Members) != 2 || first.Members[0].Key != stashKeyOfText("第一段") || first.Members[1].Key != stashKeyOfText("第二段") {
		t.Fatalf("成员引用不对：%+v", first.Members)
	}
	if first.Members[0].Kind != "text" || first.Members[0].Preview != "第一段" {
		t.Fatalf("成员快照不对：%+v", first.Members[0])
	}

	base = base.Add(5 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("第三段"))
	list, _ = st.ListStashGroups(ctx, store.StashListFilter{})
	if list.Total != 1 || len(list.Rows[0].Members) != 3 || list.Rows[0].ID != first.ID {
		t.Fatalf("第三项应更新同一条记录：%+v", list)
	}

	// 用户点清空：摞记录删掉，单条历史不动。
	svc.Clear()
	list, _ = st.ListStashGroups(ctx, store.StashListFilter{})
	if list.Total != 0 {
		t.Fatalf("清空后摞记录应删掉：%+v", list)
	}
}

func TestStashRecordKeptOnExpireAndNewStackCreatesNew(t *testing.T) {
	_, svc, st := newStashRecordTestShell(t)
	ctx := context.Background()
	base := time.Unix(1_700_000_000, 0)
	svc.now = func() time.Time { return base }

	svc.observeUserCopy(stashTextItem("旧一"))
	base = base.Add(5 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("旧二"))
	list, _ := st.ListStashGroups(ctx, store.StashListFilter{})
	if list.Total != 1 {
		t.Fatalf("先要有一条摞记录：%+v", list)
	}
	oldID := list.Rows[0].ID

	svc.mu.Lock()
	gen := svc.timerGen
	svc.mu.Unlock()
	svc.expire(gen)
	if svc.count() != 0 {
		t.Fatal("过期后内存里的摞应清空")
	}
	list, _ = st.ListStashGroups(ctx, store.StashListFilter{})
	if list.Total != 1 || list.Rows[0].ID != oldID {
		t.Fatalf("过期只收面板，摞记录应留着：%+v", list)
	}

	base = base.Add(10 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("新一"))
	base = base.Add(5 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("新二"))
	list, _ = st.ListStashGroups(ctx, store.StashListFilter{})
	if list.Total != 2 || list.Rows[0].ID == oldID {
		t.Fatalf("新的一摞应另起一条记录：%+v", list)
	}
	if len(list.Rows[0].Members) != 2 || list.Rows[0].Members[0].Preview != "新一" {
		t.Fatalf("新摞成员不对：%+v", list.Rows[0])
	}
}

func TestStashRecordTracksEditedTextAndRecordsHistory(t *testing.T) {
	_, svc, st := newStashRecordTestShell(t)
	ctx := context.Background()
	base := time.Unix(1_700_000_000, 0)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("第一段"))
	base = base.Add(5 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("第二段"))
	id := svc.state().Items[1].ID
	if err := svc.replaceText(id, "改过的第二段"); err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListStashGroups(ctx, store.StashListFilter{})
	if list.Total != 1 || len(list.Rows[0].Members) != 2 {
		t.Fatalf("摞记录不对：%+v", list)
	}
	changed := list.Rows[0].Members[1]
	if changed.Key != stashKeyOfText("改过的第二段") || changed.Preview != "改过的第二段" {
		t.Fatalf("编辑后的成员引用没更新：%+v", changed)
	}
	row, err := st.HistoryByAssetOrKey(ctx, "", changed.Key)
	if err != nil || row == nil {
		t.Fatalf("编辑后的文字应记进历史：row=%+v err=%v", row, err)
	}
	if row.Kind != "text" || row.Text != "改过的第二段" {
		t.Fatalf("历史内容不对：%+v", row)
	}
}

func TestClipboardListsStashesAndMarksMembers(t *testing.T) {
	shell, svc, st := newStashRecordTestShell(t)
	ctx := context.Background()
	clip := shell.clipboard()
	// 先把两段文字写进历史（与一摞成员同一内容键）。
	for _, text := range []string{"第一段", "第二段"} {
		if _, err := st.Record(ctx, store.RecordInput{
			Entries: []store.RecordEntry{{Format: "text", Bytes: clipboard.EncodeTextBytes(text)}},
			Source:  "QQ",
		}); err != nil {
			t.Fatal(err)
		}
	}
	base := time.Unix(1_700_000_000, 0)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("第一段"))
	base = base.Add(5 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("第二段"))

	stashes, err := clip.List(map[string]any{"kind": "stash"})
	if err != nil {
		t.Fatal(err)
	}
	if len(stashes.Stashes) != 1 || stashes.Total != 1 {
		t.Fatalf("一摞分类应列出一条：%+v", stashes)
	}
	group := stashes.Stashes[0]
	if group.Count != 2 || len(group.Members) != 2 || group.Members[0].HistoryID == 0 || group.Members[0].Deleted {
		t.Fatalf("摞成员应关联到历史行：%+v", group)
	}
	if group.Members[0].Kind != "text" || group.Members[0].Preview != "第一段" {
		t.Fatalf("成员信息不对：%+v", group.Members[0])
	}

	rows, err := clip.List(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	marked := 0
	for _, row := range rows.Rows {
		if row.StashID == group.ID {
			marked++
			if row.StashCount != 2 || row.StashPos < 1 || row.StashPos > 2 {
				t.Fatalf("标注位置不对：%+v", row)
			}
		}
	}
	if marked != 2 {
		t.Fatalf("两条历史都应标成属于这一摞：%+v", rows.Rows)
	}

	// 删单条历史：摞记录还在，对应成员标成已删除。
	if _, err := clip.Remove(map[string]any{"id": float64(group.Members[0].HistoryID)}); err != nil {
		t.Fatal(err)
	}
	stashes, _ = clip.List(map[string]any{"kind": "stash"})
	if len(stashes.Stashes) != 1 || stashes.Stashes[0].Missing != 1 || !stashes.Stashes[0].Members[0].Deleted {
		t.Fatalf("删单条后摞成员应标灰：%+v", stashes.Stashes)
	}
}

func TestStashRecordFollowsEditedHistoryText(t *testing.T) {
	shell, svc, st := newStashRecordTestShell(t)
	ctx := context.Background()
	clip := shell.clipboard()
	for _, text := range []string{"第一段", "第二段"} {
		if _, err := st.Record(ctx, store.RecordInput{
			Entries: []store.RecordEntry{{Format: "text", Bytes: clipboard.EncodeTextBytes(text)}},
			Source:  "QQ",
		}); err != nil {
			t.Fatal(err)
		}
	}
	base := time.Unix(1_700_000_000, 0)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("第一段"))
	base = base.Add(5 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("第二段"))
	stashes, _ := clip.List(map[string]any{"kind": "stash"})
	historyID := stashes.Stashes[0].Members[0].HistoryID
	if historyID == 0 {
		t.Fatal("成员应关联到历史行")
	}
	if _, err := clip.SetText(map[string]any{"id": float64(historyID), "value": "改过的第一段"}); err != nil {
		t.Fatal(err)
	}
	stashes, _ = clip.List(map[string]any{"kind": "stash"})
	group := stashes.Stashes[0]
	if group.Missing != 0 || group.Members[0].Deleted {
		t.Fatalf("改文字后摞成员不该断链：%+v", group)
	}
	if group.Members[0].Preview != "改过的第一段" {
		t.Fatalf("成员预览应更新：%+v", group.Members[0])
	}
	if !strings.Contains(group.Summary, "改过的第一段") {
		t.Fatalf("摘要应跟着变：%q", group.Summary)
	}
}

func TestClipboardPanelCopyJoinsStash(t *testing.T) {
	shell, svc, st := newStashRecordTestShell(t)
	captureClipboardWrite(t)
	ctx := context.Background()
	clip := shell.clipboard()

	// 先有一张截图进摞（本工具里主动复制）。
	svc.observeOwnCopy(testPNGBytes(t, 12, 8))

	// 历史里有一条网址（之前记下来的），用户在历史面板里点复制。
	link := "https://github.com/Return7-T/nano-live2d-studio"
	rec, err := st.Record(ctx, store.RecordInput{
		Entries: []store.RecordEntry{{Format: "text", Bytes: clipboard.EncodeTextBytes(link)}},
		Source:  "截个图",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := clip.Copy(map[string]any{"id": float64(rec.ID)}); err != nil {
		t.Fatalf("复制历史里的网址失败：%v", err)
	}

	state := svc.state()
	if state.Count != 2 || state.Items[1].Kind != stashKindText || state.Items[1].Preview != link {
		t.Fatalf("历史面板里复制的网址应进摞：%+v", state)
	}
	stashes, err := clip.List(map[string]any{"kind": "stash"})
	if err != nil {
		t.Fatal(err)
	}
	if len(stashes.Stashes) != 1 || stashes.Stashes[0].Count != 2 {
		t.Fatalf("摞记录不对：%+v", stashes.Stashes)
	}
	member := stashes.Stashes[0].Members[1]
	if member.Deleted || member.HistoryID == 0 || member.Kind != "link" {
		t.Fatalf("网址成员应关联到原历史行：%+v", member)
	}

	// 在面板里点粘贴（复制并送进目标窗口）也算人手复制；图片记录同样进摞。
	imgID := recordPNG(t, st, "截个图", 8, 8)
	if _, err := clip.Paste(map[string]any{"id": float64(imgID)}); err != nil {
		t.Fatalf("粘贴历史里的图片失败：%v", err)
	}
	state = svc.state()
	if state.Count != 3 || state.Items[2].Kind != stashKindImage {
		t.Fatalf("历史面板里粘贴的图片也应进摞：%+v", state)
	}
}

func TestStashSwitchOffStopsCollectingAndHides(t *testing.T) {
	shell, svc, st := newStashRecordTestShell(t)
	ctx := context.Background()
	clip := shell.clipboard()
	base := time.Unix(1_700_000_000, 0)
	svc.now = func() time.Time { return base }

	svc.observeUserCopy(stashTextItem("第一段"))
	base = base.Add(5 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("第二段"))
	if svc.count() != 2 || !svc.hotkeyOn {
		t.Fatalf("先要有一摞两项并占着热键：count=%d hotkey=%v", svc.count(), svc.hotkeyOn)
	}
	stashes, _ := clip.List(map[string]any{"kind": "stash"})
	if len(stashes.Stashes) != 1 {
		t.Fatalf("先要有一条摞记录：%+v", stashes.Stashes)
	}
	groupID := stashes.Stashes[0].ID

	// 设置里关掉一摞：当前摞收掉、热键注销。
	shell.profile.state.Clipboard.StashEnabled = false
	svc.applyEnabled(false)
	if svc.count() != 0 || svc.hotkeyOn {
		t.Fatalf("关掉后当前摞应清空、热键注销：count=%d hotkey=%v", svc.count(), svc.hotkeyOn)
	}
	// 关掉后复制不再进摞。
	base = base.Add(5 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("关掉后的文字"))
	if svc.count() != 0 {
		t.Fatalf("关掉后不该再收集：%+v", svc.state())
	}
	// 历史里不再列摞，也不能激活；已有摞记录留在库里。
	if list, _ := clip.List(map[string]any{"kind": "stash"}); len(list.Stashes) != 0 {
		t.Fatalf("关掉后一摞分类应为空：%+v", list.Stashes)
	}
	if _, err := clip.ActivateStash(map[string]any{"id": float64(groupID)}); err == nil {
		t.Fatal("关掉后不该能激活摞记录")
	}
	if list, _ := st.ListStashGroups(ctx, store.StashListFilter{}); list.Total != 1 {
		t.Fatalf("关掉不该删库里的摞记录：%+v", list)
	}

	// 重新打开：摞记录又回来。
	shell.profile.state.Clipboard.StashEnabled = true
	stashes, _ = clip.List(map[string]any{"kind": "stash"})
	if len(stashes.Stashes) != 1 || stashes.Stashes[0].ID != groupID {
		t.Fatalf("重新打开后摞记录应回来：%+v", stashes.Stashes)
	}
}

func TestStashGroupActivateAndRemove(t *testing.T) {
	shell, svc, st := newStashRecordTestShell(t)
	ctx := context.Background()
	clip := shell.clipboard()
	for _, text := range []string{"第一段", "第二段"} {
		if _, err := st.Record(ctx, store.RecordInput{
			Entries: []store.RecordEntry{{Format: "text", Bytes: clipboard.EncodeTextBytes(text)}},
			Source:  "QQ",
		}); err != nil {
			t.Fatal(err)
		}
	}
	base := time.Unix(1_700_000_000, 0)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("第一段"))
	base = base.Add(5 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("第二段"))
	stashes, _ := clip.List(map[string]any{"kind": "stash"})
	groupID := stashes.Stashes[0].ID

	// 模拟 3 分钟过期：内存里的摞收掉，再从历史里激活回来。
	svc.mu.Lock()
	gen := svc.timerGen
	svc.mu.Unlock()
	svc.expire(gen)
	if svc.count() != 0 || svc.hotkeyOn {
		t.Fatalf("过期后应没有当前摞和热键：count=%d hotkey=%v", svc.count(), svc.hotkeyOn)
	}
	base = base.Add(time.Minute)
	svc.now = func() time.Time { return base }
	activated, err := clip.ActivateStash(map[string]any{"id": float64(groupID)})
	if err != nil || !activated.OK {
		t.Fatalf("激活失败：%+v err=%v", activated, err)
	}
	state := svc.state()
	if state.Count != 2 || state.Selected != 2 || state.Items[0].Preview != "第一段" || state.Items[1].Preview != "第二段" {
		t.Fatalf("激活后当前摞不对：%+v", state)
	}
	if !svc.hotkeyOn {
		t.Fatal("激活后应重新注册 Ctrl+V")
	}
	list, _ := st.ListStashGroups(ctx, store.StashListFilter{})
	if list.Total != 1 || list.Rows[0].ID != groupID || list.Rows[0].UpdatedAt != base.UnixMilli() {
		t.Fatalf("激活应复用原摞记录并把时间刷到最新：%+v", list)
	}

	// 删单条历史后，摞里只剩一项：激活应拒绝，不留半摞。
	if _, err := clip.Remove(map[string]any{"id": float64(stashes.Stashes[0].Members[1].HistoryID)}); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	gen = svc.timerGen
	svc.mu.Unlock()
	svc.expire(gen)
	if _, err := clip.ActivateStash(map[string]any{"id": float64(groupID)}); err == nil {
		t.Fatal("只剩一项不该激活成功")
	}
	if svc.count() != 0 {
		t.Fatalf("激活失败不该留下半摞：%+v", svc.state())
	}

	// 删摞记录不删单条历史。
	if _, err := clip.RemoveStash(map[string]any{"id": float64(groupID)}); err != nil {
		t.Fatal(err)
	}
	stashes, _ = clip.List(map[string]any{"kind": "stash"})
	if len(stashes.Stashes) != 0 {
		t.Fatalf("删摞后不该还在：%+v", stashes.Stashes)
	}
	rows, _ := clip.List(map[string]any{})
	if rows.Total != 1 {
		t.Fatalf("删摞不该删单条历史：%+v", rows)
	}
	if _, err := clip.RemoveStash(map[string]any{"id": float64(groupID)}); err == nil {
		t.Fatal("重复删摞应报错")
	}
}
