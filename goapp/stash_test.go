package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"

	"goapp/internal/clipboard"
	"goapp/internal/settings"
	"goapp/internal/store"
)

func stashTestPNG(t *testing.T, w, h int, fill color.NRGBA) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, fill)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码测试 PNG 失败：%v", err)
	}
	return buf.Bytes()
}

func newStashTestService(t *testing.T) (*stashService, *[]string, *[]string) {
	t.Helper()
	shell := &webShell{}
	svc := &stashService{shell: shell, now: func() time.Time { return time.Unix(1_700_000_000, 0) }}
	regs := []string{}
	unregs := []string{}
	svc.registerHotkey = func(fn func()) error {
		regs = append(regs, stashPasteAccelerator)
		return nil
	}
	svc.unregisterHotkey = func() { unregs = append(unregs, stashPasteAccelerator) }
	t.Cleanup(func() {
		svc.mu.Lock()
		svc.clearLocked()
		svc.mu.Unlock()
	})
	return svc, &regs, &unregs
}

func stashTextItem(text string) stashItem {
	return stashItem{Kind: stashKindText, Text: text}
}

func TestStashAutoGroupsByGapAndTogglesSelection(t *testing.T) {
	svc, regs, unregs := newStashTestService(t)
	base := time.Unix(1_700_000_000, 0)
	svc.now = func() time.Time { return base }

	svc.observeUserCopy(stashTextItem("第一段"))
	if svc.count() != 1 || len(*regs) != 0 {
		t.Fatalf("第一项不该占 Ctrl+V：count=%d regs=%v", svc.count(), *regs)
	}
	state := svc.state()
	if state.Count != 1 || state.Selected != 1 || state.Items[0].Selected != true {
		t.Fatalf("默认应全勾：%+v", state)
	}

	base = base.Add(10 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("第二段"))
	if svc.count() != 2 || len(*regs) != 1 || (*regs)[0] != "Ctrl+V" {
		t.Fatalf("第二项起应临时注册 Ctrl+V：count=%d regs=%v", svc.count(), *regs)
	}
	state = svc.state()
	if state.Selected != 2 || len(state.Items) != 2 || state.Items[1].Preview != "第二段" {
		t.Fatalf("状态不对：%+v", state)
	}

	secondID := state.Items[1].ID
	if result := svc.Toggle(secondID); !result.OK {
		t.Fatalf("勾选切换失败：%+v", result)
	}
	if got := svc.state(); got.Selected != 1 || got.Items[1].Selected {
		t.Fatalf("取消勾选后状态不对：%+v", got)
	}

	// 间隔超过 30 秒：旧摞作废，新的一项另起一摞，Ctrl+V 注销。
	base = base.Add(31 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("第三段"))
	if svc.count() != 1 || len(*unregs) != 1 {
		t.Fatalf("隔久了应另起一摞并注销热键：count=%d unregs=%v", svc.count(), *unregs)
	}
	if got := svc.state(); got.Items[0].Preview != "第三段" {
		t.Fatalf("新摞应只有第三段：%+v", got)
	}

	// 空闲过期：有计时器时手动触发一次。
	base = base.Add(5 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("第四段"))
	svc.mu.Lock()
	gen := svc.timerGen
	svc.mu.Unlock()
	svc.expire(gen)
	if svc.count() != 0 {
		t.Fatalf("过期后应清空，实际 %d", svc.count())
	}
}

func TestStashRegisterOnlyWhenActiveAndUnregisterOnClear(t *testing.T) {
	svc, regs, unregs := newStashTestService(t)
	svc.observeUserCopy(stashTextItem("a"))
	if len(*regs) != 0 {
		t.Fatal("一项时不该注册")
	}
	svc.observeUserCopy(stashTextItem("b"))
	if len(*regs) != 1 || len(*unregs) != 0 {
		t.Fatalf("两项时应注册一次：regs=%v unregs=%v", *regs, *unregs)
	}
	svc.observeUserCopy(stashTextItem("c"))
	if len(*regs) != 1 {
		t.Fatalf("同一摞继续加项不该重复注册：%v", *regs)
	}
	if result := svc.Clear(); !result.OK || svc.count() != 0 {
		t.Fatalf("清空失败：%+v", result)
	}
	if len(*unregs) != 1 {
		t.Fatalf("清空后应注销 Ctrl+V：%v", *unregs)
	}
}

func TestStashSendKeepsStackAndReactivatesCtrlV(t *testing.T) {
	oldWrite := clipboardWrite
	clipboardWrite = func(data transfer.Data) error { return nil }
	t.Cleanup(func() { clipboardWrite = oldWrite })

	svc, regs, unregs := newStashTestService(t)
	svc.observeUserCopy(stashTextItem("第一段"))
	svc.observeUserCopy(stashTextItem("第二段"))
	if len(*regs) != 1 {
		t.Fatalf("两项时应用注册 Ctrl+V：%v", *regs)
	}

	// 目标为空时送不出去，但这一摞仍要留着，不能因为粘贴失败或成功就清空。
	result := svc.Send()
	state := svc.state()
	if state.Count != 2 || state.Selected != 2 || state.Busy {
		t.Fatalf("粘贴后这一摞应保留且不卡在忙态：result=%+v state=%+v", result, state)
	}
	if len(*unregs) != 1 || len(*regs) != 2 {
		t.Fatalf("发送时先注销、完成后重新注册 Ctrl+V：regs=%v unregs=%v", *regs, *unregs)
	}

	// 只贴最新同样不消耗这一摞。
	_ = svc.SendLatest()
	if svc.count() != 2 || len(*regs) != 3 {
		t.Fatalf("只贴最新后也应保留并重新注册：count=%d regs=%v", svc.count(), *regs)
	}
}

func TestStashSecondCtrlVPastesLatestOnly(t *testing.T) {
	oldWrite := clipboardWrite
	var last transfer.Data
	writes := 0
	clipboardWrite = func(data transfer.Data) error { writes++; last = data; return nil }
	t.Cleanup(func() { clipboardWrite = oldWrite })

	svc, _, _ := newStashTestService(t)
	svc.observeUserCopy(stashTextItem("第一段"))
	svc.observeUserCopy(stashTextItem("第二段"))
	svc.mu.Lock()
	svc.panelVisible = true
	svc.mu.Unlock()

	// 面板已经弹着时的第二下 Ctrl+V：只贴最新那一张。
	svc.handlePasteHotkey()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		svc.mu.Lock()
		busy, up := svc.busy, svc.panelVisible
		svc.mu.Unlock()
		if !busy && !up {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	svc.mu.Lock()
	busy, up, count := svc.busy, svc.panelVisible, len(svc.items)
	svc.mu.Unlock()
	if busy || up {
		t.Fatalf("第二下 Ctrl+V 应贴完并收起面板：busy=%v panel=%v", busy, up)
	}
	if writes != 1 {
		t.Fatalf("只贴最新应只写一次剪贴板，实际 %d 次", writes)
	}
	payload, err := last.Read(transfer.Text)
	if err != nil || string(payload) != "第二段" {
		t.Fatalf("第二下 Ctrl+V 应只贴最新那段，得到 %q err=%v", payload, err)
	}
	if count != 2 {
		t.Fatalf("这一摞应照旧留着：%d 项", count)
	}
}

func TestStashCollapsesAdjacentDuplicateButKeepsABA(t *testing.T) {
	svc, regs, _ := newStashTestService(t)
	base := time.Unix(1_700_000_000, 0)
	svc.now = func() time.Time { return base }

	svc.observeUserCopy(stashTextItem("同一个网址"))
	svc.observeUserCopy(stashTextItem("同一个网址"))
	if svc.count() != 1 || len(*regs) != 0 {
		t.Fatalf("连续复制同一内容应只在摞里占一项且不占 Ctrl+V：count=%d regs=%v", svc.count(), *regs)
	}

	// 重复复制也算「刚有动作」：刷新计时，30 秒后接着复制别的仍算同一摞。
	base = base.Add(20 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("同一个网址"))
	base = base.Add(15 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("第二个"))
	if svc.count() != 2 || len(*regs) != 1 {
		t.Fatalf("刷新计时后的下一项应进同一摞：count=%d regs=%v", svc.count(), *regs)
	}

	// A、B、A 中间隔了别的，后面的 A 照常保留。
	base = base.Add(2 * time.Second)
	svc.now = func() time.Time { return base }
	svc.observeUserCopy(stashTextItem("同一个网址"))
	state := svc.state()
	if svc.count() != 3 || len(state.Items) != 3 ||
		state.Items[0].Preview != "同一个网址" || state.Items[1].Preview != "第二个" || state.Items[2].Preview != "同一个网址" {
		t.Fatalf("A、B、A 应保留三项：count=%d items=%+v", svc.count(), state.Items)
	}
}

func TestStashCollapseIgnoresClipboardFormatKey(t *testing.T) {
	svc, regs, _ := newStashTestService(t)
	url := "https://bailian.console.aliyun.com/cn-beijing/costing-balance/overview"
	first := stashTextItem(url)
	first.Key = "76b396268b94aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" // 浏览器复制，带自己的 HTML 边框
	second := stashTextItem(url + "\r\n")
	second.Key = "26e0a61f102fbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" // 从聊天窗复制链接，HTML 不同
	svc.observeUserCopy(first)
	svc.observeUserCopy(second)
	if svc.count() != 1 || len(*regs) != 0 {
		t.Fatalf("同一段文字、不同 HTML 格式的 content key 也应并成一项：count=%d regs=%v", svc.count(), *regs)
	}
}

func TestStashHoldOffClearsStopsCollectingAndResumesAfterQuiet(t *testing.T) {
	svc, regs, unregs := newStashTestService(t)
	svc.observeUserCopy(stashTextItem("第一段"))
	svc.observeUserCopy(stashTextItem("第二段"))
	if svc.count() != 2 || len(*regs) != 1 {
		t.Fatalf("准备失败：count=%d regs=%v", svc.count(), *regs)
	}
	if result := svc.HoldOff(); !result.OK {
		t.Fatalf("先别攒了失败：%+v", result)
	}
	if svc.count() != 0 || len(*unregs) != 1 {
		t.Fatalf("按了先别攒了应清掉这一摞并注销 Ctrl+V：count=%d unregs=%v", svc.count(), *unregs)
	}
	svc.mu.Lock()
	gen1 := svc.holdGen
	svc.mu.Unlock()
	// 暂停中：再复制不收，并把安静计时重新算起。
	svc.observeUserCopy(stashTextItem("暂停中的一段"))
	if svc.count() != 0 {
		t.Fatalf("暂停中不该收进摞，实际 %d", svc.count())
	}
	svc.mu.Lock()
	gen2 := svc.holdGen
	svc.mu.Unlock()
	if gen2 == gen1 {
		t.Fatal("暂停中来了复制应重排安静计时")
	}
	// 旧计时的回调不能提前恢复。
	svc.resumeFromHold(gen1)
	svc.observeUserCopy(stashTextItem("暂停中的另一段"))
	if svc.count() != 0 {
		t.Fatal("旧计时的回调不该提前恢复攒摞")
	}
	svc.mu.Lock()
	gen3 := svc.holdGen
	svc.mu.Unlock()
	// 安静两分钟到点：恢复后下一次复制重新起一摞，先前清掉的不会回来。
	svc.resumeFromHold(gen3)
	svc.observeUserCopy(stashTextItem("恢复后的第一段"))
	if svc.count() != 1 || svc.state().Items[0].Preview != "恢复后的第一段" {
		t.Fatalf("恢复后应重新攒摞：count=%d state=%+v", svc.count(), svc.state())
	}
}

func TestStashRestsAfterClipboardHistoryCopy(t *testing.T) {
	svc, regs, unregs := newStashTestService(t)
	svc.observeUserCopy(stashTextItem("第一段"))
	svc.observeUserCopy(stashTextItem("第二段"))
	if svc.count() != 2 || len(*regs) != 1 {
		t.Fatalf("准备失败：count=%d regs=%v", svc.count(), *regs)
	}
	svc.RestForClipboardCopy()
	if len(*unregs) != 1 || svc.count() != 2 {
		t.Fatalf("历史复制后应注销 Ctrl+V 且不删摞：count=%d unregs=%v", svc.count(), *unregs)
	}
	svc.RestForClipboardCopy()
	if len(*unregs) != 1 {
		t.Fatalf("已经歇着时不该反复注销：unregs=%v", *unregs)
	}
	// 又有新的复制：把一摞叫回来接着拦 Ctrl+V，新项照收。
	svc.observeUserCopy(stashTextItem("第三段"))
	if svc.count() != 3 || len(*regs) != 2 {
		t.Fatalf("新复制后应恢复拦 Ctrl+V：count=%d regs=%v", svc.count(), *regs)
	}
}

func TestStashCapsItemsAndDropsOldest(t *testing.T) {
	svc, _, _ := newStashTestService(t)
	base := time.Unix(1_700_000_000, 0)
	for i := 0; i < stashMaxItems+3; i++ {
		base = base.Add(time.Second)
		svc.now = func() time.Time { return base }
		svc.observeUserCopy(stashTextItem(string(rune('a' + i))))
	}
	if svc.count() != stashMaxItems {
		t.Fatalf("最多 %d 项，实际 %d", stashMaxItems, svc.count())
	}
	state := svc.state()
	if state.Items[0].Preview != "d" {
		t.Fatalf("应挤掉最旧的三项，第一项应是 d：%q", state.Items[0].Preview)
	}
}

func TestStashItemFromEntriesPicksPrimary(t *testing.T) {
	text, ok := stashItemFromEntries([]store.RecordEntry{
		{Format: "text", Bytes: clipboard.EncodeTextBytes("你好")},
		{Format: "html", Bytes: []byte("<p>你好</p>")},
	})
	if !ok || text.Kind != stashKindText || text.Text != "你好" {
		t.Fatalf("文本应取纯文字：%+v", text)
	}

	files, ok := stashItemFromEntries([]store.RecordEntry{
		{Format: "files", Paths: []string{`C:\a.png`, `D:\b.txt`}},
		{Format: "text", Bytes: clipboard.EncodeTextBytes("文字")},
	})
	if !ok || files.Kind != stashKindFiles || len(files.Files) != 2 || files.Files[0] != `C:\a.png` {
		t.Fatalf("文件列表应优先：%+v", files)
	}

	pngBytes := stashTestPNG(t, 24, 16, color.NRGBA{10, 20, 30, 255})
	imageItem, ok := stashItemFromEntries([]store.RecordEntry{{Format: "png", Bytes: pngBytes}})
	if !ok || imageItem.Kind != stashKindImage || imageItem.Width != 24 || imageItem.Height != 16 || !strings.HasPrefix(imageItem.Thumb, "data:image/png;base64,") {
		t.Fatalf("图片应带尺寸与缩略图：%+v", imageItem)
	}

	if _, ok := stashItemFromEntries([]store.RecordEntry{{Format: "html", Bytes: []byte("<p>x</p>")}}); ok {
		t.Fatal("只有 HTML 不单独成项")
	}
}

func TestPlanStashPasteTextImageFiles(t *testing.T) {
	imgA := []byte("png-a")
	imgB := []byte("png-b")

	textPlan := planStashPaste([]*stashItem{
		{Kind: stashKindText, Text: "第一段"},
		{Kind: stashKindText, Text: "第二段"},
	})
	if !textPlan.HasText || textPlan.Text != "第一段\n第二段" || textPlan.Sent != 2 {
		t.Fatalf("多段文字应按换行拼起来：%+v", textPlan)
	}
	steps, err := buildStashPasteSteps(textPlan)
	if err != nil || len(steps) != 1 {
		t.Fatalf("纯文字应一步：steps=%d err=%v", len(steps), err)
	}
	if got, err := steps[0].Data.Read(transfer.Text); err != nil || string(got) != "第一段\n第二段" {
		t.Fatalf("文字负载不对：%q err=%v", got, err)
	}

	// 单张图仍是 PNG 位图。
	single, err := buildStashFileTransfer([][]byte{imgA}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := single.Read(transfer.PNG); err != nil || string(got) != "png-a" {
		t.Fatalf("单图应走位图：%q err=%v", got, err)
	}

	// 多图走临时文件列表。
	multi, err := buildStashFileTransfer([][]byte{imgA, imgB}, nil)
	if err != nil {
		t.Fatal(err)
	}
	files, err := multi.Files()
	if err != nil || len(files) != 2 {
		t.Fatalf("多图应是两个临时文件：%v err=%v", files, err)
	}
	for i, want := range []string{"png-a", "png-b"} {
		got, readErr := os.ReadFile(files[i])
		if readErr != nil || string(got) != want {
			t.Fatalf("第 %d 个临时文件内容应为 %q，得到 %q err=%v", i+1, want, got, readErr)
		}
	}

	// 图文混选：先文字一步，再图片一步。
	mixed := planStashPaste([]*stashItem{
		{Kind: stashKindText, Text: "说明"},
		{Kind: stashKindImage, PNG: imgA},
	})
	mixedSteps, err := buildStashPasteSteps(mixed)
	if err != nil || len(mixedSteps) != 2 {
		t.Fatalf("图文混选应分两步：steps=%d err=%v", len(mixedSteps), err)
	}
	if got, _ := mixedSteps[0].Data.Read(transfer.Text); string(got) != "说明" {
		t.Fatalf("第一步应是文字：%q", got)
	}
	if got, _ := mixedSteps[1].Data.Read(transfer.PNG); string(got) != "png-a" {
		t.Fatalf("第二步应是图片位图：%q", got)
	}

	// 图片和已有文件放一起走文件列表。
	withFile, err := buildStashFileTransfer([][]byte{imgA}, []string{`C:\docs\a.pdf`})
	if err != nil {
		t.Fatal(err)
	}
	fileList, err := withFile.Files()
	if err != nil || len(fileList) != 2 || fileList[1] != `C:\docs\a.pdf` {
		t.Fatalf("图片加文件应合成文件列表：%v err=%v", fileList, err)
	}

	if _, err := buildStashPasteSteps(stashPastePlan{}); err == nil {
		t.Fatal("空选择应报错")
	}
}

func TestStashReplaceTextUpdatesPreviewAndKeepsID(t *testing.T) {
	svc, _, _ := newStashTestService(t)
	svc.observeUserCopy(stashTextItem("第一段"))
	svc.observeUserCopy(stashTextItem("第二段"))
	state := svc.state()
	if state.Count != 2 || len(state.Items) != 2 {
		t.Fatalf("初始这一摞不对：%+v", state)
	}
	firstID, secondID := state.Items[0].ID, state.Items[1].ID
	if result := svc.SaveText(firstID, "新的"); result.OK {
		t.Fatalf("没有打开文字编辑窗时不应接受存回：%+v", result)
	}
	if err := svc.replaceText(firstID, "第一段\r\n改好了"); err != nil {
		t.Fatalf("替换文字失败：%v", err)
	}
	state = svc.state()
	if state.Count != 2 {
		t.Fatalf("存回不应新增项：%+v", state)
	}
	first := state.Items[0]
	if first.ID != firstID || first.Kind != stashKindText || first.Preview != "第一段\n改好了" || !first.Selected {
		t.Fatalf("替换后应保持 id 和勾选、更新预览且换行归一：%+v", first)
	}
	second := state.Items[1]
	if second.ID != secondID || second.Preview != "第二段" {
		t.Fatalf("别的项不应受影响：%+v", second)
	}
	svc.mu.Lock()
	bytesOK := svc.bytes == svc.items[0].sizeBytes()+svc.items[1].sizeBytes()
	svc.mu.Unlock()
	if !bytesOK {
		t.Fatal("替换文字后累计字节数应同步")
	}
	if err := svc.replaceText(firstID, "   \n "); err == nil {
		t.Fatal("纯空白文字应拒绝")
	}
	if err := svc.replaceText(999999, "找不到的项"); err == nil {
		t.Fatal("不存在的 ID 应报错")
	}
	state = svc.state()
	if state.Items[0].Preview != "第一段\n改好了" {
		t.Fatalf("拒绝的编辑不应改掉原文：%+v", state.Items[0])
	}
}

func TestStashTextEditorWindowBoundsCentersAndClamps(t *testing.T) {
	b := stashTextEditorWindowBounds(mygo.Rectangle{X: 100, Y: 50, Width: 1920, Height: 1040})
	if b.Width != 560 || b.Height != 400 || b.X != 780 || b.Y != 370 {
		t.Fatalf("常规工作区应尺寸固定并居中，得到 %+v", b)
	}
	small := stashTextEditorWindowBounds(mygo.Rectangle{X: 0, Y: 0, Width: 400, Height: 300})
	if small.Width != 384 || small.Height != 284 || small.X != 8 || small.Y != 8 {
		t.Fatalf("小工作区应收进边距内，得到 %+v", small)
	}
	fallback := stashTextEditorWindowBounds(mygo.Rectangle{})
	if fallback.Width != 560 || fallback.Height != 400 || fallback.X != 360 || fallback.Y != 160 {
		t.Fatalf("无效工作区应回退到默认并居中，得到 %+v", fallback)
	}
}

func TestStashReplaceImageUpdatesThumbAndKeepsID(t *testing.T) {
	svc, _, _ := newStashTestService(t)
	original := stashTestPNG(t, 20, 12, color.NRGBA{120, 140, 160, 255})
	svc.observeOwnCopy(original)
	firstID := svc.state().Items[0].ID
	svc.observeUserCopy(stashTextItem("第二项"))

	replacement := stashTestPNG(t, 40, 30, color.NRGBA{200, 80, 90, 255})
	img, err := png.Decode(bytes.NewReader(replacement))
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.replaceImage(firstID, nrgbaOf(img)); err != nil {
		t.Fatalf("替换图片失败：%v", err)
	}
	state := svc.state()
	if state.Count != 2 {
		t.Fatalf("存回不应新增项：%+v", state)
	}
	item := state.Items[0]
	if item.ID != firstID || item.Kind != stashKindImage || item.Width != 40 || item.Height != 30 || item.Thumb == "" {
		t.Fatalf("替换后应保持 id 并更新尺寸缩略图：%+v", item)
	}
	snapshot, err := svc.imageSnapshot(firstID)
	if err != nil || len(snapshot) == 0 {
		t.Fatalf("编辑源图应能读出：%v", err)
	}
}

func TestStashPanelHeight(t *testing.T) {
	cases := []struct{ count, want int }{
		{0, 218}, {1, 218}, {2, 218}, {3, 218},
		{4, 322}, {6, 322},
		{7, 426}, {9, 426}, {12, 426},
	}
	for _, tc := range cases {
		if got := stashPanelHeight(tc.count); got != tc.want {
			t.Fatalf("stashPanelHeight(%d) = %d，想要 %d", tc.count, got, tc.want)
		}
	}
}

func TestCopyImageToClipboardObservesStash(t *testing.T) {
	oldWrite := clipboardWrite
	clipboardWrite = func(data transfer.Data) error { return nil }
	t.Cleanup(func() { clipboardWrite = oldWrite })

	shell := &webShell{}
	svc := &stashService{shell: shell}
	shell.stash = svc
	t.Cleanup(func() {
		svc.mu.Lock()
		svc.clearLocked()
		svc.mu.Unlock()
	})
	img := image.NewNRGBA(image.Rect(0, 0, 14, 10))
	if err := shell.copyImageToClipboard(img); err != nil {
		t.Fatalf("复制失败：%v", err)
	}
	state := svc.state()
	if state.Count != 1 || state.Items[0].Kind != stashKindImage || state.Items[0].Width != 14 {
		t.Fatalf("复制成图应自动进摞：%+v", state)
	}
}

func TestEditorStashCommitWritesBackItem(t *testing.T) {
	shell := &webShell{quitting: true}
	svc := &stashService{shell: shell}
	shell.stash = svc
	svc.registerHotkey = func(func()) error { return nil }
	svc.unregisterHotkey = func() {}
	t.Cleanup(func() {
		svc.mu.Lock()
		svc.clearLocked()
		svc.mu.Unlock()
	})
	svc.observeOwnCopy(stashTestPNG(t, 20, 16, color.NRGBA{10, 20, 30, 255}))
	id := svc.state().Items[0].ID

	oldOpen := openEditorWindowFunc
	openEditorWindowFunc = func(s *webShell, doc *editorDoc) error { doc.win = nil; return nil }
	t.Cleanup(func() { openEditorWindowFunc = oldOpen })
	if err := shell.openStashEditor(id); err != nil {
		t.Fatalf("开编辑窗失败：%v", err)
	}
	doc := shell.editor
	if doc == nil || doc.stashItemID != id {
		t.Fatalf("编辑文档应记住一摞项：%+v", doc)
	}
	replacement := stashTestPNG(t, 36, 24, color.NRGBA{200, 120, 80, 255})
	result, err := (&editorService{shell: shell}).Commit("stash", map[string]any{
		"token": doc.token,
		"png":   base64.StdEncoding.EncodeToString(replacement),
	})
	if err != nil || !result.OK {
		t.Fatalf("存回失败：result=%+v err=%v", result, err)
	}
	if shell.editor != nil {
		t.Fatal("存回后应关掉编辑文档")
	}
	state := svc.state()
	if state.Count != 1 || state.Items[0].ID != id || state.Items[0].Width != 36 || state.Items[0].Height != 24 {
		t.Fatalf("存回应替换原图而不新增：%+v", state)
	}
}

func TestEditorStashSaveWritesFileOnlyAndKeepsStack(t *testing.T) {
	shell := &webShell{quitting: true}
	saveDir := t.TempDir()
	shell.profile = &previewProfile{state: settings.Defaults()}
	shell.profile.state.SaveFolder = saveDir
	shell.profile.state.RoundedOutput = true
	svc := &stashService{shell: shell}
	shell.stash = svc
	svc.registerHotkey = func(func()) error { return nil }
	svc.unregisterHotkey = func() {}
	t.Cleanup(func() {
		svc.mu.Lock()
		svc.clearLocked()
		svc.mu.Unlock()
	})
	svc.observeOwnCopy(stashTestPNG(t, 20, 16, color.NRGBA{10, 20, 30, 255}))
	id := svc.state().Items[0].ID

	oldOpen := openEditorWindowFunc
	openEditorWindowFunc = func(s *webShell, doc *editorDoc) error { doc.win = nil; return nil }
	t.Cleanup(func() { openEditorWindowFunc = oldOpen })
	oldWrite := clipboardWrite
	copied := false
	clipboardWrite = func(transfer.Data) error { copied = true; return nil }
	t.Cleanup(func() { clipboardWrite = oldWrite })
	oldDialog := saveDialogFunc
	t.Cleanup(func() { saveDialogFunc = oldDialog })

	// 保存：直接写默认文件夹，不弹框、不写剪贴板、不改这一摞；编辑窗收起。
	if err := shell.openStashEditor(id); err != nil {
		t.Fatalf("开编辑窗失败：%v", err)
	}
	doc := shell.editor
	if doc == nil || doc.stashItemID != id || !doc.rounded {
		t.Fatalf("一摞编辑文档应记住这一项并跟随默认圆角：%+v", doc)
	}
	replacement := stashTestPNG(t, 36, 24, color.NRGBA{200, 120, 80, 255})
	payload := func(d *editorDoc) map[string]any {
		return map[string]any{"token": d.token, "png": base64.StdEncoding.EncodeToString(replacement)}
	}
	result, err := (&editorService{shell: shell}).Commit("save-quick", payload(doc))
	if err != nil || !result.OK || !result.Saved || result.Copied {
		t.Fatalf("一摞保存回包不对：result=%+v err=%v", result, err)
	}
	if _, err := os.Stat(result.File); err != nil {
		t.Fatalf("一摞保存的文件没落地：%v", err)
	}
	if filepath.Dir(result.File) != saveDir {
		t.Fatalf("保存应写进设置里的文件夹，得到 %q", result.File)
	}
	if copied {
		t.Fatal("一摞里的保存不该写剪贴板")
	}
	if shell.editor != nil {
		t.Fatal("保存成功后编辑窗应收起回到一摞")
	}
	state := svc.state()
	if state.Count != 1 || state.Items[0].ID != id || state.Items[0].Width != 20 || state.Items[0].Height != 16 {
		t.Fatalf("保存文件不该改这一摞：%+v", state)
	}

	// 另存：弹框选位置，写入选定路径；同样不写剪贴板、不改这一摞。
	if err := shell.openStashEditor(id); err != nil {
		t.Fatalf("再开编辑窗失败：%v", err)
	}
	doc = shell.editor
	chosen := filepath.Join(t.TempDir(), "另存一张.png")
	saveDialogFunc = func(opts mygo.SaveDialogOptions) (string, error) {
		if opts.Filters == nil || len(opts.Filters) != 1 || opts.Filters[0].Extensions[0] != "png" {
			t.Errorf("另存对话框应仍限制 PNG：%+v", opts)
		}
		return chosen, nil
	}
	result, err = (&editorService{shell: shell}).Commit("save", payload(doc))
	if err != nil || !result.OK || !result.Saved || result.File != chosen {
		t.Fatalf("一摞另存回包不对：result=%+v err=%v", result, err)
	}
	if _, err := os.Stat(chosen); err != nil {
		t.Fatalf("另存的文件没写到选定位：%v", err)
	}
	if copied || shell.editor != nil {
		t.Fatal("一摞另存不该写剪贴板，且成功后应收起编辑窗")
	}

	// 另存取消：编辑保留，不写文件，不写剪贴板。
	if err := shell.openStashEditor(id); err != nil {
		t.Fatalf("第三次开编辑窗失败：%v", err)
	}
	doc = shell.editor
	saveDialogFunc = func(mygo.SaveDialogOptions) (string, error) { return "", nil }
	result, err = (&editorService{shell: shell}).Commit("save", payload(doc))
	if err != nil || result.OK || !result.Canceled {
		t.Fatalf("取消另存应如实返回取消：result=%+v err=%v", result, err)
	}
	if shell.editor != doc || copied {
		t.Fatal("取消另存后编辑应保留，也不该碰剪贴板")
	}
}

func TestStashHotkeyUsesCtrlV(t *testing.T) {
	oldReg, oldUnreg := registerGlobalShortcut, unregisterGlobalShortcut
	var registered, unregistered []string
	registerGlobalShortcut = func(acc string, _ mygo.GlobalShortcutOptions, _ func()) error {
		registered = append(registered, acc)
		return nil
	}
	unregisterGlobalShortcut = func(acc string) { unregistered = append(unregistered, acc) }
	t.Cleanup(func() { registerGlobalShortcut, unregisterGlobalShortcut = oldReg, oldUnreg })

	svc := &stashService{shell: &webShell{}}
	t.Cleanup(func() {
		svc.mu.Lock()
		svc.clearLocked()
		svc.mu.Unlock()
	})
	svc.observeUserCopy(stashTextItem("a"))
	svc.observeUserCopy(stashTextItem("b"))
	if len(registered) != 1 || registered[0] != "Ctrl+V" {
		t.Fatalf("应该注册 Ctrl+V，得到 %v", registered)
	}
	svc.Clear()
	if len(unregistered) != 1 || unregistered[0] != "Ctrl+V" {
		t.Fatalf("应该注销 Ctrl+V，得到 %v", unregistered)
	}
}

// TestStashItemFromEntriesReusesValidatedKeyAndBorrowsBytes 验证构造成员时复用已校验键、
// 不再做中间 PNG 克隆；入摞时由 observeUserCopy 统一克隆，建立所有权边界。
func TestStashItemFromEntriesReusesValidatedKeyAndBorrowsBytes(t *testing.T) {
	entries := []store.RecordEntry{{Format: "png", Bytes: stashTestPNG(t, 64, 48, color.NRGBA{50, 100, 150, 255})}}
	key := stashKeyFromEntries(entries)
	item, ok := stashItemFromEntriesWithKey(entries, key)
	if !ok || item.Kind != stashKindImage || item.Key != key || item.Asset == "" {
		t.Fatalf("复用已验证键构造成员失败：ok=%v item=%+v key=%q", ok, item, key)
	}
	if &item.PNG[0] != &entries[0].Bytes[0] {
		t.Fatal("构造成员时不该先克隆一份 PNG（中间多余拷贝）")
	}
	svc, _, _ := newStashTestService(t)
	svc.observeUserCopy(item)
	if svc.count() != 1 {
		t.Fatalf("应入摞一项，实际 %d", svc.count())
	}
	svc.mu.Lock()
	stored := svc.items[0]
	sameBacking := len(stored.PNG) > 0 && &stored.PNG[0] == &entries[0].Bytes[0]
	snapshot := append([]byte(nil), stored.PNG...)
	svc.mu.Unlock()
	if sameBacking {
		t.Fatal("入摞应保留所有权边界，不能与上游共用同一份字节")
	}
	// 上游（cliprec 读出的 spool 切片）之后被改/丢弃，不应影响已入摞的图片。
	entries[0].Bytes[0] ^= 0xFF
	entries[0].Bytes = nil
	svc.mu.Lock()
	after := append([]byte(nil), svc.items[0].PNG...)
	svc.mu.Unlock()
	if !bytes.Equal(after, snapshot) {
		t.Fatal("上游数据变化影响了已入摞的 PNG")
	}
}
