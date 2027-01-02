package store

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"

	"goapp/internal/clipboard"
)

// TestPrepareRecordMatchesRecordAndKeepsValidation 验证 PrepareRecord 与 Record 同一套校验，
// 产出的键与直接入库一致；零值或残缺的 PreparedRecord 仍被落库拒绝。
func TestPrepareRecordMatchesRecordAndKeepsValidation(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	entries := []RecordEntry{
		{Format: "text", Bytes: clipboard.EncodeTextBytes("同一次事件")},
		{Format: "html", Bytes: []byte("<b>同一次事件</b>")},
	}
	prepared, err := PrepareRecord(entries)
	if err != nil {
		t.Fatalf("PrepareRecord 失败：%v", err)
	}
	if prepared.Key() == "" {
		t.Fatal("校验后的键不该为空")
	}
	res, err := st.Record(ctx, RecordInput{Prepared: &prepared, Source: "测试", Now: func() int64 { return 1000 }})
	if err != nil {
		t.Fatalf("用 Prepared 入库失败：%v", err)
	}
	if res.Key != prepared.Key() || res.Duplicate {
		t.Fatalf("入库键或重复标记不对：res=%+v prepared=%q", res, prepared.Key())
	}
	// 同一负载再走普通入口应判重复、键相同。
	normal, err := st.Record(ctx, RecordInput{Entries: entries, Source: "测试", Now: func() int64 { return 2000 }})
	if err != nil {
		t.Fatalf("普通入库失败：%v", err)
	}
	if normal.Key != prepared.Key() || !normal.Duplicate {
		t.Fatalf("同一负载应得到同一键并判重复：normal=%+v prepared=%q", normal, prepared.Key())
	}

	// 校验规则与原来一致：空、未知格式、files 带字节、文本带路径都报错。
	if _, err := PrepareRecord(nil); err == nil {
		t.Fatal("空输入应报错")
	}
	if _, err := PrepareRecord([]RecordEntry{{Format: "weird", Bytes: []byte("x")}}); err == nil {
		t.Fatal("未知格式应报错")
	}
	if _, err := PrepareRecord([]RecordEntry{{Format: "files", Bytes: []byte("x")}}); err == nil {
		t.Fatal("files 带字节应报错")
	}
	if _, err := PrepareRecord([]RecordEntry{{Format: "text", Paths: []string{"a"}}}); err == nil {
		t.Fatal("文本带路径应报错")
	}

	// 零值或只塞键的 PreparedRecord 不是 PrepareRecord 生成的，落库必须拒绝。
	if _, err := st.Record(ctx, RecordInput{Prepared: &PreparedRecord{}}); err == nil {
		t.Fatal("零值 PreparedRecord 应被拒绝")
	}
	if _, err := st.Record(ctx, RecordInput{Prepared: &PreparedRecord{key: "forged"}}); err == nil {
		t.Fatal("只有键的 PreparedRecord 应被拒绝")
	}
}

// TestRecordPreparedStillValidatesPNGHeader 验证走 Prepared 入口时落库仍做 PNG 头校验。
func TestRecordPreparedStillValidatesPNGHeader(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	prepared, err := PrepareRecord([]RecordEntry{{Format: "png", Bytes: []byte("not-a-png-at-all")}})
	if err != nil {
		t.Fatalf("PrepareRecord 不该在这里失败：%v", err)
	}
	if _, err := st.Record(ctx, RecordInput{Prepared: &prepared}); err == nil {
		t.Fatal("损坏的 PNG 仍应在落库时被拒绝")
	}
}

func batchTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 6, 5))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestHistoryByAssetOrKeyBatchMatchesSingleLookup 验证按组批查与逐项查询结果一致：
// 先指纹后内容键、同指纹取最新、缺失为 nil、顺序不变。
func TestHistoryByAssetOrKeyBatchMatchesSingleLookup(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	firstText := recordText(t, st, "第一批内容", 1000).ID
	secondText := recordText(t, st, "第二批内容", 2000).ID
	imageRes, err := st.Record(ctx, RecordInput{
		Entries: []RecordEntry{{Format: "png", Bytes: batchTestPNG(t)}},
		Source:  "截图",
		Now:     func() int64 { return 3000 },
	})
	if err != nil {
		t.Fatal(err)
	}
	imageAsset := ""
	if imageRes.Key != "" {
		row, err := st.HistoryByAssetOrKey(ctx, "", imageRes.Key)
		if err != nil || row == nil || row.AssetHash == nil {
			t.Fatalf("读取图片行失败：%+v err=%v", row, err)
		}
		imageAsset = *row.AssetHash
	}
	otherKey := stashKeyForText("没记过")

	refs := []StashMember{
		{Key: stashKeyForText("第一批内容"), Kind: "text"},                          // 按内容键命中
		{Asset: imageAsset, Key: stashKeyForText("第二批内容"), Kind: "image"},      // 指纹优先于另一个内容的键
		{Asset: imageAsset, Kind: "image"},                                     // 同指纹重复引用，顺序不变
		{Asset: "missing-asset", Key: stashKeyForText("第二批内容"), Kind: "image"}, // 指纹缺失，退回内容键
		{Asset: "missing-asset", Key: otherKey, Kind: "image"},                 // 两边都缺
		{Key: "", Kind: "text"},                                                // 键为空也按缺失
		{Key: stashKeyForText("第一批内容"), Kind: "text"},                          // 重复键
	}
	batch, err := st.HistoryByAssetOrKeyBatch(ctx, refs)
	if err != nil {
		t.Fatalf("批查失败：%v", err)
	}
	if len(batch) != len(refs) {
		t.Fatalf("批查长度 %d，想要 %d", len(batch), len(refs))
	}
	for i, ref := range refs {
		want, err := st.HistoryByAssetOrKey(ctx, ref.Asset, ref.Key)
		if err != nil {
			t.Fatalf("逐项查第 %d 项失败：%v", i, err)
		}
		got := batch[i]
		if (want == nil) != (got == nil) {
			t.Fatalf("第 %d 项缺失性不一致：want=%v got=%v", i, want, got)
		}
		if want == nil {
			continue
		}
		if want.ID != got.ID || want.ContentKey != got.ContentKey {
			t.Fatalf("第 %d 项不一致：want=%+v got=%+v", i, want, got)
		}
	}
	if batch[0] == nil || batch[0].ID != firstText {
		t.Fatalf("第 0 项应按内容键命中第一条：%+v", batch[0])
	}
	if batch[1] == nil || batch[1].AssetHash == nil || *batch[1].AssetHash != imageAsset || batch[1].ID != imageRes.ID {
		t.Fatalf("第 1 项应优先按指纹命中：%+v", batch[1])
	}
	if batch[2] == nil || batch[2].ID != batch[1].ID {
		t.Fatalf("重复指纹引用应得到同一行：%+v", batch[2])
	}
	if batch[3] == nil || batch[3].ID != secondText {
		t.Fatalf("指纹缺失应退回内容键：%+v", batch[3])
	}
	if batch[4] != nil || batch[5] != nil {
		t.Fatalf("都缺的成员应为 nil：%+v %+v", batch[4], batch[5])
	}
	if batch[6] == nil || batch[6].ID != firstText {
		t.Fatalf("重复键应得到同一行：%+v", batch[6])
	}

	// 空入参：返回空切片，不报错。
	empty, err := st.HistoryByAssetOrKeyBatch(ctx, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("空批查应返回空结果：len=%d err=%v", len(empty), err)
	}
}

// TestHistoryByAssetOrKeyBatchChunked 验证超过单次 IN 变量上限时按块查询仍能全部命中。
func TestHistoryByAssetOrKeyBatchChunked(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	const count = stashHistoryLookupChunk + 5
	refs := make([]StashMember, 0, count)
	wantIDs := make(map[string]int64, count)
	for i := 0; i < count; i++ {
		text := "分块测试-" + string(rune('A'+i%26)) + string(rune('a'+i/26%26)) + string(rune('0'+i%10)) + "-" + string(rune('0'+i/10%10)) + string(rune('0'+i/100%10))
		res := recordText(t, st, text, int64(1000+i))
		refs = append(refs, StashMember{Key: res.Key, Kind: "text"})
		wantIDs[res.Key] = res.ID
	}
	batch, err := st.HistoryByAssetOrKeyBatch(ctx, refs)
	if err != nil {
		t.Fatalf("分块批查失败：%v", err)
	}
	if len(batch) != len(refs) {
		t.Fatalf("批查长度 %d，想要 %d", len(batch), len(refs))
	}
	for i, ref := range refs {
		if batch[i] == nil || batch[i].ID != wantIDs[ref.Key] {
			t.Fatalf("第 %d 项分块后未命中：%+v", i, batch[i])
		}
	}
}

// TestHistoryByAssetOrKeyBatchSameAssetMultiRowLongText 验证同一 asset 多行带长文本时，
// 批查仍按 last_used_at 最新、同时间 id 最大取唯一行，并保留长文本与重复成员顺序。
func TestHistoryByAssetOrKeyBatchSameAssetMultiRowLongText(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	pngBytes := batchTestPNG(t)
	asset := fmt.Sprintf("%064x", 0xabc123)
	longPad := strings.Repeat("长文本附带段落", 200)
	var seq int64 = 1_700_000_000_000
	record := func(text string, stamp int64) RecordResult {
		t.Helper()
		saved := seq
		seq++
		res, err := st.Record(ctx, RecordInput{
			Entries: []RecordEntry{
				{Format: "png", Bytes: pngBytes},
				{Format: "text", Bytes: clipboard.EncodeTextBytes(text)},
			},
			Source:    "测试",
			AssetHash: asset,
			Now:       func() int64 { return stamp },
		})
		if err != nil {
			t.Fatalf("写入第 %d 行失败：%v", saved, err)
		}
		return res
	}
	old := record("旧的一行", 1000)
	newestTime := record("中间 id 但时间最新-"+longPad, 3000)
	_ = record("更晚 id 但时间较早", 2000)
	tieNewestID := record("同时间更大 id-"+longPad, 3000)
	refs := []StashMember{
		{Asset: asset, Key: old.Key, Kind: "image"},        // asset 优先，应取同时间更大 id
		{Asset: asset, Key: newestTime.Key, Kind: "image"}, // asset 重复引用
		{Asset: "缺图", Key: newestTime.Key, Kind: "image"},  // 指纹缺失退回内容键
		{Asset: "缺图", Key: old.Key, Kind: "image"},
		{Asset: "缺图", Key: tieNewestID.Key, Kind: "image"}, // 重复键
	}
	got, err := st.HistoryByAssetOrKeyBatch(ctx, refs)
	if err != nil {
		t.Fatalf("批查失败：%v", err)
	}
	if len(got) != len(refs) {
		t.Fatalf("批查长度 %d，想要 %d", len(got), len(refs))
	}
	for i, ref := range refs {
		want, err := st.HistoryByAssetOrKey(ctx, ref.Asset, ref.Key)
		if err != nil {
			t.Fatalf("逐项查第 %d 项失败：%v", i, err)
		}
		if (want == nil) != (got[i] == nil) {
			t.Fatalf("第 %d 项缺失性不一致：want=%v got=%v", i, want, got[i])
		}
		if want == nil {
			continue
		}
		if got[i].ID != want.ID || got[i].ContentKey != want.ContentKey || got[i].Text != want.Text {
			t.Fatalf("第 %d 项与逐项查不一致：got=%+v want=%+v", i, got[i], want)
		}
	}
	if got[0] == nil || got[0].ID != tieNewestID.ID || got[1] == nil || got[1].ID != tieNewestID.ID {
		t.Fatalf("同 asset 多行应取时间最新且同时间 id 最大：got0=%+v got1=%+v want=%d", got[0], got[1], tieNewestID.ID)
	}
	if got[0].Text != "同时间更大 id-"+longPad {
		t.Fatalf("最新行长文本不完整：len=%d", len(got[0].Text))
	}
	if got[2] == nil || got[2].ID != newestTime.ID || got[4] == nil || got[4].ID != tieNewestID.ID {
		t.Fatalf("缺图回退内容键结果不对：got2=%+v got4=%+v", got[2], got[4])
	}
}

// TestHistoryByAssetOrKeyBatchAssetChunked 验证超过单次变量上限的 asset 列表按块仍全部命中，
// 且每张图同 asset 两行时取较新一行。
func TestHistoryByAssetOrKeyBatchAssetChunked(t *testing.T) {
	st := openTextStore(t)
	ctx := context.Background()
	const count = stashHistoryLookupChunk + 5
	pngBytes := batchTestPNG(t)
	refs := make([]StashMember, 0, count+2)
	wantIDs := make([]int64, 0, count)
	for i := 0; i < count; i++ {
		asset := fmt.Sprintf("%064x", 0x10000+i)
		var lastID int64
		for r := 0; r < 2; r++ {
			text := fmt.Sprintf("分块图片-%03d-行%d", i, r)
			res, err := st.Record(ctx, RecordInput{
				Entries: []RecordEntry{
					{Format: "png", Bytes: pngBytes},
					{Format: "text", Bytes: clipboard.EncodeTextBytes(text)},
				},
				Source:    "测试",
				AssetHash: asset,
				Now:       func() int64 { return int64(2000 + i*10 + r) },
			})
			if err != nil {
				t.Fatalf("写入 asset=%d row=%d 失败：%v", i, r, err)
			}
			lastID = res.ID
		}
		refs = append(refs, StashMember{Asset: asset, Kind: "image"})
		wantIDs = append(wantIDs, lastID)
	}
	// 重复成员与缺失项跨块一起验，顺序不变。
	refs = append(refs,
		StashMember{Asset: fmt.Sprintf("%064x", 0x10000), Kind: "image"},
		StashMember{Asset: "不存在", Key: "也不存在", Kind: "image"},
	)
	wantIDs = append(wantIDs, wantIDs[0], 0)
	got, err := st.HistoryByAssetOrKeyBatch(ctx, refs)
	if err != nil {
		t.Fatalf("分块批查失败：%v", err)
	}
	if len(got) != len(refs) {
		t.Fatalf("批查长度 %d，想要 %d", len(got), len(refs))
	}
	for i, want := range wantIDs {
		if want == 0 {
			if got[i] != nil {
				t.Fatalf("第 %d 项应缺失：%+v", i, got[i])
			}
			continue
		}
		if got[i] == nil || got[i].ID != want {
			t.Fatalf("第 %d 项分块后未命中最新行：got=%+v want=%d", i, got[i], want)
		}
	}
}
