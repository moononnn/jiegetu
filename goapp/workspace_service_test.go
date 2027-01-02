package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"goapp/internal/settings"
	"goapp/internal/store"
)

func workspaceTestShell(t *testing.T) (*webShell, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	shell := &webShell{profile: &previewProfile{file: filepath.Join(dir, "settings.json"), state: settings.Defaults()}}
	prev := activeClipboardService
	clip := newClipboardService(shell)
	st, err := clip.db()
	if err != nil {
		t.Fatalf("打开临时剪贴板库失败：%v", err)
	}
	t.Cleanup(func() {
		activeClipboardService = prev
		if clip.store != nil {
			_ = clip.store.Close()
			clip.store = nil
		}
	})
	return shell, st
}

func workspaceProbeDoc(title string) []byte {
	masks := make([]any, 0, 200)
	for i := 0; i < 200; i++ {
		masks = append(masks, map[string]any{"id": "m", "x": i, "y": i * 2, "w": 40, "h": 30, "text": strings.Repeat("批注", 4)})
	}
	doc := map[string]any{
		"schemaVersion": 1,
		"id":            "grp_cache_test",
		"title":         title,
		"revision":      0,
		"images": []any{map[string]any{
			"id": "i1", "name": "图1", "assetHash": "asset-1", "width": 800, "height": 600,
		}},
		"masks":     masks,
		"notes":     []any{},
		"relations": []any{},
		"comment":   strings.Repeat("说明", 200),
		"view":      map[string]any{"panX": 0, "panY": 0, "zoom": 1},
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	return encoded
}

// TestWorkspaceStateReadsDBEveryCallAndSaveViewIsNotRetained 验证批注组不再长期缓存已解码文档：
// 每次 state() 都读库重新解码（上次返回的文档被改不影响下次），别处更新能读到；
// 保存成功只在当次推送里用刚校验过的同版本文档拼状态，不保留该文档引用；冲突与引用校验不变。
func TestWorkspaceStateReadsDBEveryCallAndSaveViewIsNotRetained(t *testing.T) {
	shell, st := workspaceTestShell(t)
	ctx := context.Background()
	if _, err := st.CreateGroup(ctx, "grp_cache_test", "初版", workspaceProbeDoc("初版"), []string{"asset-1"}); err != nil {
		t.Fatalf("建组失败：%v", err)
	}
	svc := &workspaceService{shell: shell}
	record := &workspaceRecord{
		svc:      svc,
		groupID:  "grp_cache_test",
		token:    "ws-token",
		revision: 1,
		sizes:    map[string]store.ImageSize{"asset-1": {W: 800, H: 600}},
	}
	shell.rememberWorkspace(record)

	state, err := record.state()
	if err != nil || state["title"] != "初版" {
		t.Fatalf("读初版状态失败：title=%v err=%v", state["title"], err)
	}
	if state["revision"].(int64) != 1 {
		t.Fatalf("版本号应为 1：%v", state["revision"])
	}
	// 上一次返回的解码文档被改动，不应影响下一次（每次都从库里重新解码，不共享/不长期缓存）。
	state["document"].(map[string]any)["title"] = "被外部改了"
	state, err = record.state()
	if err != nil || state["title"] != "初版" {
		t.Fatalf("state() 应返回独立解码结果：title=%v err=%v", state["title"], err)
	}

	// 别处保存出一版：库里新文档总能读到，不依赖任何缓存失效。
	if _, err := st.SaveGroup(ctx, "grp_cache_test", 1, "外部改版", workspaceProbeDoc("外部改版"), []string{"asset-1"}); err != nil {
		t.Fatalf("外部保存失败：%v", err)
	}
	state, err = record.state()
	if err != nil || state["title"] != "外部改版" {
		t.Fatalf("应读到外部改版：title=%v err=%v", state["title"], err)
	}
	// 顶层 revision 仍沿用原语义（本窗口最后确认的版本）。
	if state["revision"].(int64) != 1 {
		t.Fatalf("顶层 revision 应保持原语义：%v", state["revision"])
	}

	// 并发冲突不跳过：记录还停在旧基线时保存必须被拒。
	if _, err := svc.Save(map[string]any{
		"token":        "ws-token",
		"baseRevision": float64(1),
		"document":     map[string]any{"id": "grp_cache_test", "title": "旧基线"},
	}); err == nil || !strings.Contains(err.Error(), "别处更新过") {
		t.Fatalf("过期基线应被拒：%v", err)
	}

	record.mu.Lock()
	record.revision = 2
	record.mu.Unlock()
	// 引用校验不跳过：当前组之外的原件仍然拒绝。
	if _, err := svc.Save(map[string]any{
		"token":        "ws-token",
		"baseRevision": float64(2),
		"document": map[string]any{
			"id": "grp_cache_test", "title": "坏引用",
			"images": []any{map[string]any{"id": "i1", "assetHash": "foreign"}},
		},
	}); err == nil || !strings.Contains(err.Error(), "之外的原件") {
		t.Fatalf("组外原件应被拒：%v", err)
	}

	// 正常保存：保存当次推送用刚存的文档，但不保留引用；调用方过后改自己的文档也不影响后续 state()。
	doc := map[string]any{
		"id": "grp_cache_test", "title": "本地改版",
		"images":  []any{map[string]any{"id": "i1", "assetHash": "asset-1", "width": 800, "height": 600}},
		"comment": strings.Repeat("本地", 200),
	}
	saved, err := svc.Save(map[string]any{
		"token":        "ws-token",
		"baseRevision": float64(2),
		"document":     doc,
	})
	if err != nil {
		t.Fatalf("正常保存失败：%v", err)
	}
	if saved["revision"].(int64) != 3 {
		t.Fatalf("保存后版本应为 3：%v", saved["revision"])
	}
	doc["title"] = "保存后改调用方文档"
	after, err := record.state()
	if err != nil || after["title"] != "本地改版" || after["revision"].(int64) != 3 {
		t.Fatalf("保存后状态应为库里新版本（不保留调用方/旧缓存文档）：title=%v revision=%v err=%v", after["title"], after["revision"], err)
	}
	// 落库文档与返回文档一致：库里版本 3，标题为本地改版。
	row, err := st.GetGroup(ctx, "grp_cache_test")
	if err != nil || row.Revision != 3 || row.Title != "本地改版" {
		t.Fatalf("落库内容不对：%+v err=%v", row, err)
	}
}
