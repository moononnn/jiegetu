package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"

	"goapp/internal/settings"
)

func TestScreenshotFileNameMatchesOriginal(t *testing.T) {
	now := time.Date(2026, 12, 10, 22, 41, 3, 726_239_000, time.FixedZone("CST", 8*3600))
	name := screenshotFileName(now, 320, 200)
	if !regexp.MustCompile(`^2026-12-10T14-41-03-726Z_320x200_[0-9a-f]{8}\.png$`).MatchString(name) {
		t.Fatalf("截图文件名不符合原版格式：%s", name)
	}
}

// synthFrame 造一张按坐标着色的冻结帧，便于逐像素核对裁切结果。
func synthFrame(w, h int) *desktopFrame {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i+0] = uint8(x % 256)
			img.Pix[i+1] = uint8(y % 256)
			img.Pix[i+2] = 0x40
			img.Pix[i+3] = 0xFF
		}
	}
	return &desktopFrame{Bounds: image.Rect(0, 0, w, h), Image: img, Screens: []image.Rectangle{image.Rect(0, 0, w, h)}}
}

// TestFirstFrameUncloaksOnlyAfterShown 验证首帧上报的状态约束：窗口还没显示
// 时上报不算，显示后上报才会解除 cloak；没有会话时返回 false。
func TestFirstFrameUncloaksOnlyAfterShown(t *testing.T) {
	live := &webSelectionSession{cloaked: true}
	svc := &selectionService{shell: &webShell{sel: live}}
	if !svc.FirstFrame() {
		t.Fatal("有会话时 FirstFrame 应返回 true")
	}
	live.mu.Lock()
	stillCloaked := live.cloaked
	live.mu.Unlock()
	if !stillCloaked {
		t.Fatal("窗口还没显示就解除了 cloak")
	}
	live.mu.Lock()
	live.revealed = true
	live.revealAt = time.Now()
	live.mu.Unlock()
	svc.FirstFrame()
	deadline := time.Now().Add(2 * time.Second)
	for {
		live.mu.Lock()
		stillCloaked = live.cloaked
		live.mu.Unlock()
		if !stillCloaked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("页面首帧上报后 cloak 没有解除")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if (&selectionService{shell: &webShell{}}).FirstFrame() {
		t.Fatal("没有会话时 FirstFrame 应返回 false")
	}
}

// TestSelectionInitPendingWindowRegions 验证后台候选未到时先返回 pending，
// 到齐后页面可以整表取回。
func TestSelectionInitPendingWindowRegions(t *testing.T) {
	shell, live, _ := newTestShell(t, false)
	live.regionsReady = make(chan struct{})
	svc := &selectionService{shell: shell}
	init, err := svc.Init()
	if err != nil {
		t.Fatal(err)
	}
	if !init.WindowRegionsPending || len(init.WindowRegions) != 0 {
		t.Fatalf("未到齐时应 pending 且为空：%+v", init)
	}
	live.mu.Lock()
	live.windowRegionBase = []windowRegion{{bounds: image.Rect(0, 0, 40, 30)}}
	live.mu.Unlock()
	close(live.regionsReady)
	rows := svc.WindowRegionsBase()
	if len(rows) != 1 || rows[0].Bounds != (frameRect{Width: 40, Height: 30}) {
		t.Fatalf("晚到的基准候选 = %+v", rows)
	}
}

func TestSelectionToPixelsMapsCSSThroughViewport(t *testing.T) {
	frame := synthFrame(3840, 2160)
	// 200% 缩放：视口 1920x1080，CSS 矩形要乘 2 回到原始像素。
	sel, err := selectionToPixels(frameRect{X: 100, Y: 50, Width: 400, Height: 300}, 1920, 1080, frame)
	if err != nil {
		t.Fatalf("换算失败：%v", err)
	}
	if want := image.Rect(200, 100, 1000, 700); sel != want {
		t.Fatalf("换算 %v，想要 %v", sel, want)
	}
	// 超出视口的矩形要被夹到帧内，而不是报错或写越界。
	sel, err = selectionToPixels(frameRect{X: -50, Y: -50, Width: 4000, Height: 3000}, 1920, 1080, frame)
	if err != nil {
		t.Fatalf("越界换算失败：%v", err)
	}
	if want := image.Rect(0, 0, 3840, 2160); sel != want {
		t.Fatalf("越界换算 %v，想要 %v", sel, want)
	}
	// 完全在帧外、或视口尺寸无效时报错。
	if _, err := selectionToPixels(frameRect{X: 5000, Y: 5000, Width: 10, Height: 10}, 1920, 1080, frame); err == nil {
		t.Fatal("完全出界应当报错")
	}
	if _, err := selectionToPixels(frameRect{X: 10, Y: 10, Width: 10, Height: 10}, 0, 0, frame); err == nil {
		t.Fatal("视口尺寸无效应当报错")
	}
}

// newTestShell 造一个不建窗口的产品壳，设置写在临时目录。
func newTestShell(t *testing.T, rounded bool) (*webShell, *webSelectionSession, *[]byte) {
	t.Helper()
	dir := t.TempDir()
	shell := &webShell{
		profile: &previewProfile{file: filepath.Join(dir, "settings.json"), state: settings.Defaults()},
	}
	shell.profile.state.SaveFolder = filepath.Join(dir, "shots")
	shell.profile.state.RoundedOutput = rounded
	frame := synthFrame(400, 300)
	live := &webSelectionSession{frame: frame, rounded: rounded, done: make(chan struct{})}
	shell.sel = live
	var copied []byte
	clipboardWrite = func(data transfer.Data) error {
		payload, err := data.Read(transfer.PNG)
		if err != nil {
			return err
		}
		copied = payload
		return nil
	}
	t.Cleanup(func() {
		clipboardWrite = func(data transfer.Data) error { return mygo.Clipboard.Write(data) }
	})
	return shell, live, &copied
}

func TestCommitCopyCropsAndWritesClipboard(t *testing.T) {
	shell, live, copied := newTestShell(t, false)
	svc := &selectionService{shell: shell}
	result, err := svc.Commit(frameRect{X: 10, Y: 20, Width: 100, Height: 50}, "copy", "", false, 400, 300)
	if err != nil {
		t.Fatalf("提交失败：%v", err)
	}
	if !result.OK || !result.Copied {
		t.Fatalf("回包 %+v", result)
	}
	if len(*copied) == 0 {
		t.Fatal("剪贴板没有收到 PNG")
	}
	if shell.sel != nil {
		t.Fatal("会话应当在复制后结束")
	}
	select {
	case <-live.done:
	default:
		t.Fatal("会话的 done 应当关闭")
	}
}

func TestCommitRoundedClearsCornerPixels(t *testing.T) {
	shell, _, copied := newTestShell(t, true)
	svc := &selectionService{shell: shell}
	result, err := svc.Commit(frameRect{X: 0, Y: 0, Width: 200, Height: 200}, "copy", "", true, 400, 300)
	if err != nil || !result.OK {
		t.Fatalf("提交失败：%+v %v", result, err)
	}
	img, err := png.Decode(bytes.NewReader(*copied))
	if err != nil {
		t.Fatalf("回读 PNG 失败：%v", err)
	}
	nrgba, ok := img.(*image.NRGBA)
	if !ok {
		t.Fatalf("解码得到 %T", img)
	}
	if a := nrgba.Pix[3]; a != 0 {
		t.Fatalf("左上角应当透明，得到 alpha=%d", a)
	}
}

func TestCommitSaveQuickWritesFileAndCopies(t *testing.T) {
	shell, _, copied := newTestShell(t, false)
	svc := &selectionService{shell: shell}
	result, err := svc.Commit(frameRect{X: 0, Y: 0, Width: 120, Height: 80}, "save-quick", "", false, 400, 300)
	if err != nil {
		t.Fatalf("提交失败：%v", err)
	}
	if !result.OK || !result.Saved || result.File == "" {
		t.Fatalf("回包 %+v", result)
	}
	if _, err := os.Stat(result.File); err != nil {
		t.Fatalf("文件没落地：%v", err)
	}
	if !strings.HasSuffix(result.File, ".png") || !strings.Contains(filepath.Base(result.File), "120x80") {
		t.Fatalf("文件名 %q 不符合旧版命名", result.File)
	}
	if len(*copied) == 0 {
		t.Fatal("保存后也要复制一份")
	}
	if shell.lastFile != result.File {
		t.Fatalf("lastFile = %q，想要 %q", shell.lastFile, result.File)
	}
}

func TestCommitSaveCanceledKeepsSession(t *testing.T) {
	shell, _, copied := newTestShell(t, false)
	saveDialogFunc = func(mygo.SaveDialogOptions) (string, error) { return "", nil }
	t.Cleanup(func() { saveDialogFunc = func(o mygo.SaveDialogOptions) (string, error) { return mygo.Dialog.Save(o) } })
	svc := &selectionService{shell: shell}
	result, err := svc.Commit(frameRect{X: 0, Y: 0, Width: 60, Height: 40}, "save", "", false, 400, 300)
	if err != nil {
		t.Fatalf("提交失败：%v", err)
	}
	if !result.Canceled || result.OK {
		t.Fatalf("回包 %+v", result)
	}
	if shell.sel == nil {
		t.Fatal("取消另存后会话应当保留")
	}
	if len(*copied) != 0 {
		t.Fatal("取消时不该复制")
	}
}

func TestCommitRejectsUnsupportedActionAndEndedSession(t *testing.T) {
	shell, _, _ := newTestShell(t, false)
	svc := &selectionService{shell: shell}
	result, err := svc.Commit(frameRect{X: 0, Y: 0, Width: 10, Height: 10}, "edit", "", false, 400, 300)
	if err != nil {
		t.Fatalf("不该报错：%v", err)
	}
	if result.OK || !strings.Contains(result.Message, "还没接") {
		t.Fatalf("回包 %+v", result)
	}
	shell.sel = nil
	if _, err := svc.Commit(frameRect{X: 0, Y: 0, Width: 10, Height: 10}, "copy", "", false, 400, 300); err == nil {
		t.Fatal("没有会话时应当报错")
	}
}

func TestSelectionRejectsGapBetweenDisplays(t *testing.T) {
	frame := synthFrame(400, 300)
	frame.Bounds = image.Rect(-250, 0, 150, 300)
	frame.Screens = []image.Rectangle{image.Rect(-250, 0, -100, 300), image.Rect(0, 0, 150, 300)}
	if _, err := selectionToPixels(frameRect{X: 168, Y: 10, Width: 20, Height: 15}, 400, 300, frame); err == nil {
		t.Error("屏间空白不应输出截图")
	}
	if _, err := selectionToPixels(frameRect{X: 149, Y: 10, Width: 110, Height: 15}, 400, 300, frame); err != nil {
		t.Fatalf("横跨有效屏幕的截图仍应成功：%v", err)
	}
}

func TestSelectionInitReportsFrameAndRegions(t *testing.T) {
	shell, live, _ := newTestShell(t, true)
	live.frame.Bounds = image.Rect(-400, -30, 0, 270)
	live.frame.Screens = []image.Rectangle{live.frame.Bounds}
	live.regions = []windowRegion{
		{bounds: image.Rect(-390, -10, -290, 190), client: image.Rect(-386, 12, -294, 184),
			elements: []image.Rectangle{image.Rect(-370, 29, -320, 59)}},
		{bounds: image.Rect(-200, -30, -140, 30), blocked: true},
	}
	svc := &selectionService{shell: shell}
	init, err := svc.Init()
	if err != nil {
		t.Fatalf("初始化失败：%v", err)
	}
	if !strings.HasPrefix(init.PixelsURL, "/_capture/selection/") || !strings.HasSuffix(init.PixelsURL, "/frame.rgba") {
		t.Fatalf("冻结帧地址 = %q", init.PixelsURL)
	}
	if init.WindowRegionsPending {
		t.Fatal("窗口候选已就绪时不应标记为待补")
	}
	if init.WindowFrame.Width != 400 || init.WindowFrame.Height != 300 {
		t.Fatalf("windowFrame = %+v", init.WindowFrame)
	}
	if !init.RoundedDefault || init.Mode != "desktop" {
		t.Fatalf("init = %+v", init)
	}
	if len(init.WindowRegions) != 2 || !init.WindowRegions[1].Blocked {
		t.Fatalf("窗口候选 = %+v", init.WindowRegions)
	}
	first := init.WindowRegions[0]
	if first.Client == nil || *first.Client != rectToFrameRect(live.regions[0].client) ||
		len(first.Regions) != 1 || first.Regions[0] != rectToFrameRect(live.regions[0].elements[0]) {
		t.Errorf("应向页面传下窗口客户区和控件候选，并保留绝对物理位置：%+v", first)
	}
	if len(init.Screens) != 1 || init.Screens[0] != (frameRect{Width: 400, Height: 300}) {
		t.Errorf("相对冻结图原点的屏幕表 = %+v", init.Screens)
	}
	if _, err := svc.Init(); err == nil {
		t.Fatal("重复初始化应当报错")
	}
}

func TestWindowRegionsDetailedReturnsPatchWithoutPrivateFields(t *testing.T) {
	shell, live, _ := newTestShell(t, false)
	live.regions = []windowRegion{
		{bounds: image.Rect(-10, 0, 90, 80), client: image.Rect(-8, 3, 88, 77), nativeKey: "0000000a:00000001:0000000000000001", detailRoot: true},
		{bounds: image.Rect(200, 0, 300, 80), blocked: true},
	}
	live.windowRegionBase = live.regions
	detail := `[{"nativeKey":"0000000a:00000001:0000000000000001","bounds":{"x":-10,"y":0,"width":100,"height":80},"client":{"x":-8,"y":3,"width":96,"height":74},"regions":[{"x":-5,"y":5,"width":20,"height":16}]}]`
	exe, _ := fakeWindowRegionDetailHelper(t, detail)
	live.startWindowRegionDetail(exe)
	svc := &selectionService{shell: shell}
	patches := svc.WindowRegionsDetailed()
	if len(patches) != 1 || patches[0].Index != 0 {
		t.Fatalf("patches = %+v", patches)
	}
	if patches[0].Client == nil || *patches[0].Client != rectToFrameRect(live.regions[0].client) {
		t.Fatalf("client = %+v", patches[0].Client)
	}
	if len(patches[0].Regions) != 1 || patches[0].Regions[0] != rectToFrameRect(image.Rect(-5, 5, 15, 21)) {
		t.Fatalf("regions = %+v", patches[0].Regions)
	}
	raw, err := json.Marshal(patches)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded) != 1 || strings.Join(sortedKeys(decoded[0]), ",") != "bounds,client,index,regions" {
		t.Fatalf("补丁字段不符页面约定：%s", raw)
	}
	for _, forbidden := range []string{"nativeKey", "detailRoot", "pid", "hwnd", "0000000a"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("补丁泄露私有字段 %q：%s", forbidden, raw)
		}
	}
}

func TestWindowRegionsDetailedWithoutTargets(t *testing.T) {
	shell, live, _ := newTestShell(t, false)
	live.regions = []windowRegion{{bounds: image.Rect(0, 0, 10, 10)}}
	live.windowRegionBase = live.regions
	live.startWindowRegionDetail("")
	svc := &selectionService{shell: shell}
	if patches := svc.WindowRegionsDetailed(); patches != nil {
		t.Fatalf("patches = %+v", patches)
	}
}

func TestWindowRegionsDetailedQueryFailureKeepsBase(t *testing.T) {
	shell, live, _ := newTestShell(t, false)
	live.regions = []windowRegion{{bounds: image.Rect(0, 0, 100, 80), client: image.Rect(0, 0, 100, 80), nativeKey: "0000000a:00000001:0000000000000001", detailRoot: true}}
	live.windowRegionBase = live.regions
	exe, _ := fakeWindowRegionDetailHelper(t, `not-json`)
	live.startWindowRegionDetail(exe)
	svc := &selectionService{shell: shell}
	if patches := svc.WindowRegionsDetailed(); patches != nil {
		t.Fatalf("patches = %+v", patches)
	}
	init, err := svc.Init()
	if err != nil {
		t.Fatal(err)
	}
	if len(init.WindowRegions) != 1 || len(init.WindowRegions[0].Regions) != 0 {
		t.Fatalf("基准候选应保持不变：%+v", init.WindowRegions)
	}
}

func TestWindowRegionsDetailedStopsAfterClose(t *testing.T) {
	shell, live, _ := newTestShell(t, false)
	live.regions = []windowRegion{{bounds: image.Rect(0, 0, 100, 80), client: image.Rect(0, 0, 100, 80), nativeKey: "0000000a:00000001:0000000000000001", detailRoot: true}}
	live.windowRegionBase = live.regions
	exe, _ := fakeWindowRegionDetailHelper(t, `[]`)
	t.Setenv("GOAPP_FAKE_WR_DELAY_MS", "3000")
	live.startWindowRegionDetail(exe)
	shell.closeSelection("test")
	svc := &selectionService{shell: shell}
	if patches := svc.WindowRegionsDetailed(); patches != nil {
		t.Fatalf("patches = %+v", patches)
	}
}
