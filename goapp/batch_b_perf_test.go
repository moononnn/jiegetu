package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"goapp/internal/clipboard"
	"goapp/internal/settings"
	"goapp/internal/store"
)

// seedBatchBHistory 造一份较大的历史库：1200 条常规文字 + 几段大文本 + 20 摞记录，
// 供「历史大页/搜索/一摞交互是否仍阻塞」的实测使用（只用临时目录，不碰真实数据）。
func seedBatchBHistory(b *testing.B) (*store.Store, *clipboardService) {
	b.Helper()
	dir := b.TempDir()
	st, err := store.Open(context.Background(), dir)
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	sources := []string{"QQ", "微信", "msedge", "截图"}
	for i := 0; i < 1200; i++ {
		text := fmt.Sprintf("第%d条历史记录 %s 这是一段普通的剪贴板内容，用来模拟日常复制的中文段落。", i, sources[i%len(sources)])
		if i%17 == 0 {
			text = fmt.Sprintf("https://example.com/page/%d?q=%s", i, strings.Repeat("参数", 8))
		}
		if _, err := st.Record(ctx, store.RecordInput{
			Entries: []store.RecordEntry{{Format: "text", Bytes: clipboard.EncodeTextBytes(text)}},
			Source:  sources[i%len(sources)],
			Now:     func() int64 { return int64(1_700_000_000_000 + i*1000) },
		}); err != nil {
			b.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		big := strings.Repeat(fmt.Sprintf("长文本块%d：批注与说明。", i), 12000)
		if _, err := st.Record(ctx, store.RecordInput{
			Entries: []store.RecordEntry{{Format: "text", Bytes: clipboard.EncodeTextBytes(big)}},
			Source:  "大文本",
			Now:     func() int64 { return int64(1_700_100_000_000 + i*1000) },
		}); err != nil {
			b.Fatal(err)
		}
	}
	for g := 0; g < 20; g++ {
		members := make([]store.StashMember, 0, 6)
		for i := 0; i < 6; i++ {
			text := fmt.Sprintf("第%d条历史记录 QQ 这是一段普通的剪贴板内容，用来模拟日常复制的中文段落。", (g*7+i*3)%1200)
			members = append(members, store.StashMember{Key: stashKeyOfText(text), Kind: "text", Preview: text})
		}
		if _, err := st.CreateStashGroup(ctx, members, int64(1_700_200_000_000+g*1000)); err != nil {
			b.Fatal(err)
		}
	}
	shell := &webShell{profile: &previewProfile{file: filepath.Join(dir, "settings.json"), state: settings.Defaults()}}
	prev := activeClipboardService
	svc := newClipboardService(shell)
	svc.store = st
	b.Cleanup(func() {
		activeClipboardService = prev
		svc.store = nil
		_ = st.Close()
	})
	return st, svc
}

// BenchmarkBatchBHistoryListPage 大库翻到第一页（50 条）。
func BenchmarkBatchBHistoryListPage(b *testing.B) {
	st, _ := seedBatchBHistory(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.ListTextHistory(ctx, store.ListFilter{Page: 1, PageSize: 50}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkBatchBHistoryListDeepPage 大库翻到较深的页（OFFSET 500）。
func BenchmarkBatchBHistoryListDeepPage(b *testing.B) {
	st, _ := seedBatchBHistory(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.ListTextHistory(ctx, store.ListFilter{Page: 11, PageSize: 50}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkBatchBHistorySearch 无结果搜索：最坏情况全文 LIKE 扫描。
func BenchmarkBatchBHistorySearch(b *testing.B) {
	st, _ := seedBatchBHistory(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.ListTextHistory(ctx, store.ListFilter{Query: "绝对搜不到的词", Page: 1, PageSize: 50}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkBatchBHistorySearchHit 命中少量结果的搜索。
func BenchmarkBatchBHistorySearchHit(b *testing.B) {
	st, _ := seedBatchBHistory(b)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.ListTextHistory(ctx, store.ListFilter{Query: "第999条历史记录", Page: 1, PageSize: 50}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkBatchBClipboardList 剪贴板面板列表（含一摞归属索引，一摞开启）。
func BenchmarkBatchBClipboardList(b *testing.B) {
	_, svc := seedBatchBHistory(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := svc.List(map[string]any{"page": float64(1), "pageSize": float64(50)}); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkBatchBClipboardStashPage 剪贴板面板「一摞」页（20 摞×6 成员，按组批查）。
func BenchmarkBatchBClipboardStashPage(b *testing.B) {
	_, svc := seedBatchBHistory(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := svc.List(map[string]any{"kind": "stash", "page": float64(1), "pageSize": float64(50)}); err != nil {
			b.Fatal(err)
		}
	}
}
