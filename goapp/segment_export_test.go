package main

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo"
)

// stubSegmentDir 把分段导出的目录框换成假的：返回 root，空串表示用户取消。
func stubSegmentDir(t *testing.T, root string) {
	t.Helper()
	prev := pickSegmentDir
	pickSegmentDir = func(*mygo.Window) (string, error) { return root, nil }
	t.Cleanup(func() { pickSegmentDir = prev })
}

func segmentBatchID(t *testing.T, svc *editorService) (string, string) {
	t.Helper()
	started, err := svc.SegmentStart("doc-token")
	if err != nil {
		t.Fatalf("开批失败：%v", err)
	}
	if started["ok"] != true {
		t.Fatalf("开批没有成功：%+v", started)
	}
	batchID, _ := started["batchId"].(string)
	dir, _ := started["dir"].(string)
	if batchID == "" || dir == "" {
		t.Fatalf("开批缺 batchId/dir：%+v", started)
	}
	return batchID, dir
}

func TestPlanSegmentsMatchesOriginal(t *testing.T) {
	cases := []struct {
		width, height, segHeight, overlap, step, total int
		segments                                       [][3]int
	}{
		{100, 100, 200, 20, 180, 1, [][3]int{{0, 0, 100}}},
		{1000, 5000, 2000, 120, 1880, 3, [][3]int{{0, 0, 2000}, {1, 1880, 2000}, {2, 3760, 1240}}},
		{1, 1000, 2, 0, 2, 500, nil},
	}
	for _, c := range cases {
		plan, err := planSegments(c.width, c.height)
		if err != nil {
			t.Fatalf("%dx%d 计划失败：%v", c.width, c.height, err)
		}
		if plan.SegmentHeight != c.segHeight || plan.Overlap != c.overlap || plan.Step != c.step || len(plan.Segments) != c.total {
			t.Fatalf("%dx%d 计划不符：got %+v", c.width, c.height, plan)
		}
		if len(c.segments) > 0 {
			for i, want := range c.segments {
				got := plan.Segments[i]
				if got.Index != want[0] || got.Top != want[1] || got.Height != want[2] {
					t.Fatalf("%dx%d 第 %d 段不符：got %+v", c.width, c.height, i, got)
				}
			}
		}
	}
	// 末段贴底：1×1000 正好 500 段，最后一段 top=998、高 2。
	plan, err := planSegments(1, 1000)
	if err != nil {
		t.Fatalf("窄图计划失败：%v", err)
	}
	last := plan.Segments[len(plan.Segments)-1]
	if last.Top != 998 || last.Height != 2 {
		t.Fatalf("末段不符：%+v", last)
	}
	// 超过 500 段明确报错，不悄悄切几百片。
	if _, err := planSegments(1, 1002); err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("超段数应当报错：%v", err)
	}
	if _, err := planSegments(0, 10); err == nil {
		t.Fatal("零尺寸应当报错")
	}
}

func TestSegmentFileNamePadding(t *testing.T) {
	cases := []struct {
		index, total int
		want         string
	}{
		{0, 1, "01.png"},
		{0, 3, "01.png"},
		{2, 3, "03.png"},
		{0, 10, "01.png"},
		{9, 10, "10.png"},
		{0, 100, "001.png"},
		{99, 100, "100.png"},
		{0, 500, "001.png"},
		{499, 500, "500.png"},
	}
	for _, c := range cases {
		got, err := segmentFileName(c.index, c.total)
		if err != nil {
			t.Fatalf("(%d,%d) 报错：%v", c.index, c.total, err)
		}
		if got != c.want {
			t.Fatalf("(%d,%d) = %s，想要 %s", c.index, c.total, got, c.want)
		}
	}
	if _, err := segmentFileName(3, 3); err == nil {
		t.Fatal("越界序号应当报错")
	}
}

func TestSegmentBatchWritesNumberedPNGs(t *testing.T) {
	shell, _ := editorTestShell(t)
	root := t.TempDir()
	stubSegmentDir(t, root)
	svc := &editorService{shell: shell}

	batchID, dir := segmentBatchID(t, svc)
	if filepath.Dir(dir) != filepath.Clean(root) {
		t.Fatalf("批次目录应当建在所选目录下：%s", dir)
	}

	begun, err := svc.SegmentBegin(map[string]any{"token": "doc-token", "batchId": batchID, "width": float64(1000), "height": float64(5000)})
	if err != nil {
		t.Fatalf("定计划失败：%v", err)
	}
	if begun["total"] != 3 || begun["segmentHeight"] != 2000 || begun["overlap"] != 120 {
		t.Fatalf("计划回执不符：%+v", begun)
	}

	heights := []int{2000, 2000, 1240}
	names := []string{"01.png", "02.png", "03.png"}
	for i, h := range heights {
		ack, err := svc.SegmentPart(map[string]any{
			"token": "doc-token", "batchId": batchID, "index": float64(i), "png": encodeTestPNG(t, 1000, h),
		})
		if err != nil {
			t.Fatalf("第 %d 段失败：%v", i, err)
		}
		if ack["ok"] != true || ack["written"] != i+1 {
			t.Fatalf("第 %d 段回执不符：%+v", i, ack)
		}
	}

	done, err := svc.SegmentDone(map[string]any{"token": "doc-token", "batchId": batchID})
	if err != nil {
		t.Fatalf("收尾失败：%v", err)
	}
	if done["ok"] != true || done["files"] != 3 || done["dir"] != dir {
		t.Fatalf("收尾回执不符：%+v", done)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读目录失败：%v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("应当只写 3 个文件，实际 %d", len(entries))
	}
	total := 0
	for i, name := range names {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("读 %s 失败：%v", name, err)
		}
		w, h, ok := clipPNGSize(raw)
		if !ok || w != 1000 || h != heights[i] {
			t.Fatalf("%s 头信息不符：%dx%d ok=%v", name, w, h, ok)
		}
		total += len(raw)
	}
	if done["bytes"] != total {
		t.Fatalf("批次字节数 %v ≠ 实际 %d", done["bytes"], total)
	}
}

func TestSegmentBatchRejectsTokenBatchOrderAndPNG(t *testing.T) {
	shell, _ := editorTestShell(t)
	root := t.TempDir()
	stubSegmentDir(t, root)
	svc := &editorService{shell: shell}

	if _, err := svc.SegmentStart("ws-token"); err == nil {
		t.Fatal("别的文档 token 不能开编辑批次")
	}
	batchID, _ := segmentBatchID(t, svc)

	// 计划只信当前文档与当前批次；容量闸与编辑/复制同一条。
	if _, err := svc.SegmentBegin(map[string]any{"token": "ws-token", "batchId": batchID, "width": 1000, "height": 5000}); err == nil {
		t.Fatal("别的 token 不能定计划")
	}
	if _, err := svc.SegmentBegin(map[string]any{"token": "doc-token", "batchId": "nope", "width": 1000, "height": 5000}); err == nil {
		t.Fatal("未知批次不能定计划")
	}
	if _, err := svc.SegmentBegin(map[string]any{"token": "doc-token", "batchId": batchID, "width": 30001, "height": 10}); err == nil {
		t.Fatal("超长边应当被容量闸拒绝")
	}
	if _, err := svc.SegmentBegin(map[string]any{"token": "doc-token", "batchId": batchID, "width": 6001, "height": 6000}); err == nil {
		t.Fatal("超 36M 像素应当被容量闸拒绝")
	}
	if _, err := svc.SegmentBegin(map[string]any{"token": "doc-token", "batchId": batchID, "width": 1000, "height": 5000}); err != nil {
		t.Fatalf("定计划失败：%v", err)
	}
	if _, err := svc.SegmentBegin(map[string]any{"token": "doc-token", "batchId": batchID, "width": 1000, "height": 5000}); err == nil {
		t.Fatal("计划不能重复确定")
	}

	// 序号必须正好接着已写张数。
	if _, err := svc.SegmentPart(map[string]any{"token": "doc-token", "batchId": batchID, "index": float64(1), "png": encodeTestPNG(t, 1000, 2000)}); err == nil {
		t.Fatal("跳号应当拒绝")
	}
	// 不是 PNG、尺寸与计划不符都拒绝。
	if _, err := svc.SegmentPart(map[string]any{"token": "doc-token", "batchId": batchID, "index": float64(0), "png": base64.StdEncoding.EncodeToString([]byte("hello"))}); err == nil {
		t.Fatal("非 PNG 应当拒绝")
	}
	if _, err := svc.SegmentPart(map[string]any{"token": "doc-token", "batchId": batchID, "index": float64(0), "png": encodeTestPNG(t, 5, 5)}); err == nil {
		t.Fatal("尺寸不符应当拒绝")
	}
	// 未写满不能算完成；未知批次 abort 如实回 ok:false。
	if _, err := svc.SegmentDone(map[string]any{"token": "doc-token", "batchId": batchID}); err == nil {
		t.Fatal("没写完不能完成")
	}
	ab, err := svc.SegmentAbort(map[string]any{"token": "doc-token", "batchId": "nope"})
	if err != nil || ab["ok"] != false || ab["written"] != 0 {
		t.Fatalf("未知批次 abort 回执不符：%+v %v", ab, err)
	}
}

func TestSegmentBatchDoesNotOverwriteExistingFile(t *testing.T) {
	shell, _ := editorTestShell(t)
	root := t.TempDir()
	stubSegmentDir(t, root)
	svc := &editorService{shell: shell}

	batchID, dir := segmentBatchID(t, svc)
	if _, err := svc.SegmentBegin(map[string]any{"token": "doc-token", "batchId": batchID, "width": 1000, "height": 5000}); err != nil {
		t.Fatalf("定计划失败：%v", err)
	}
	// 批次目录里已有同名文件（未授权既有文件）：独占创建必须拒写，不能覆盖。
	target := filepath.Join(dir, "01.png")
	sentinel := []byte("keep-me")
	if err := os.WriteFile(target, sentinel, 0o644); err != nil {
		t.Fatalf("预置文件失败：%v", err)
	}
	_, err := svc.SegmentPart(map[string]any{"token": "doc-token", "batchId": batchID, "index": float64(0), "png": encodeTestPNG(t, 1000, 2000)})
	if err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("已存在应当拒绝：%v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("读回失败：%v", err)
	}
	if !bytes.Equal(got, sentinel) {
		t.Fatal("既有文件被改写了")
	}
	// 写盘失败过就成终态，不再收后续段。
	if _, err := svc.SegmentPart(map[string]any{"token": "doc-token", "batchId": batchID, "index": float64(0), "png": encodeTestPNG(t, 1000, 2000)}); err == nil {
		t.Fatal("失败批次不该再收段")
	}
}

func TestSegmentAbortKeepsWrittenFiles(t *testing.T) {
	shell, _ := editorTestShell(t)
	root := t.TempDir()
	stubSegmentDir(t, root)
	svc := &editorService{shell: shell}

	batchID, dir := segmentBatchID(t, svc)
	if _, err := svc.SegmentBegin(map[string]any{"token": "doc-token", "batchId": batchID, "width": 1000, "height": 5000}); err != nil {
		t.Fatalf("定计划失败：%v", err)
	}
	if _, err := svc.SegmentPart(map[string]any{"token": "doc-token", "batchId": batchID, "index": float64(0), "png": encodeTestPNG(t, 1000, 2000)}); err != nil {
		t.Fatalf("写第一段失败：%v", err)
	}
	ab, err := svc.SegmentAbort(map[string]any{"token": "doc-token", "batchId": batchID, "reason": "canceled"})
	if err != nil {
		t.Fatalf("中止失败：%v", err)
	}
	if ab["ok"] != true || ab["written"] != 1 || ab["dir"] != dir || ab["state"] != "aborted" {
		t.Fatalf("中止回执不符：%+v", ab)
	}
	if _, err := os.Stat(filepath.Join(dir, "01.png")); err != nil {
		t.Fatalf("已写文件不该被删：%v", err)
	}
	if _, err := svc.SegmentDone(map[string]any{"token": "doc-token", "batchId": batchID}); err == nil {
		t.Fatal("中止的批次不能算完成")
	}
	// 终态之后可以另开一批，拿到新目录。
	next, err := svc.SegmentStart("doc-token")
	if err != nil || next["ok"] != true || next["dir"] == dir {
		t.Fatalf("终态后应当能开新批：%+v %v", next, err)
	}
}

func TestSegmentStartCanceledThenRefusesActiveBatch(t *testing.T) {
	shell, _ := editorTestShell(t)
	root := t.TempDir()
	prev := pickSegmentDir
	t.Cleanup(func() { pickSegmentDir = prev })
	svc := &editorService{shell: shell}

	pickSegmentDir = func(*mygo.Window) (string, error) { return "", nil }
	res, err := svc.SegmentStart("doc-token")
	if err != nil || res["canceled"] != true {
		t.Fatalf("取消回执不符：%+v %v", res, err)
	}
	if shell.editor.segment != nil {
		t.Fatal("取消不该建批次")
	}

	stubSegmentDir(t, root)
	_, err = svc.SegmentStart("doc-token")
	if err != nil {
		t.Fatalf("开批失败：%v", err)
	}
	if _, err := svc.SegmentStart("doc-token"); err == nil {
		t.Fatal("进行中的批次不该重开")
	}
}
