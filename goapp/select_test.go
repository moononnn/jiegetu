package main

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func TestDrawnImageContain(t *testing.T) {
	x, y, w, h := drawnImage(100, 100, 640, 400)
	if w != 400 || h != 400 || x != 120 || y != 0 {
		t.Fatalf("100x100 in 640x400 = (%v,%v %vx%v)", x, y, w, h)
	}
	x, y, w, h = drawnImage(480, 300, 640, 400)
	if w != 640 || h != 400 || x != 0 || y != 0 {
		t.Fatalf("480x300 in 640x400 = (%v,%v %vx%v)", x, y, w, h)
	}
}

func TestSelectionRectMapping(t *testing.T) {
	if r := selectionRect(100, 100, 0, 0, 100, 100, 10, 10, 40, 60); r != image.Rect(10, 10, 40, 60) {
		t.Fatalf("正向 = %v", r)
	}
	if r := selectionRect(100, 100, 0, 0, 100, 100, 40, 60, 10, 10); r != image.Rect(10, 10, 40, 60) {
		t.Fatalf("反向 = %v", r)
	}
	if r := selectionRect(100, 100, 0, 0, 100, 100, 10.4, 10.5, 39.6, 60.4); r != image.Rect(10, 11, 40, 60) {
		t.Fatalf("取整 = %v", r)
	}
	if r := selectionRect(100, 100, 0, 0, 100, 100, -20, -5, 200, 150); r != image.Rect(0, 0, 100, 100) {
		t.Fatalf("夹紧 = %v", r)
	}
	if r := selectionRect(100, 100, 0, 0, 100, 100, 30, 30, 30, 30); !r.Empty() {
		t.Fatalf("点击应为空：%v", r)
	}
}

func TestSelectionLetterboxNotPixels(t *testing.T) {
	// 100x50 图在 200x200 盒里 contain：200x100，y=50；上下黑边不算像素。
	r := selectionRect(100, 50, 0, 50, 200, 100, 0, 0, 200, 200)
	if r != image.Rect(0, 0, 100, 50) {
		t.Fatalf("黑边映射 = %v", r)
	}
	if r := selectionRect(100, 50, 0, 50, 200, 100, 0, 0, 0, 50); !r.Empty() {
		t.Fatalf("黑边点击应为空：%v", r)
	}
}

func TestCropImagePixels(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 4, 3))
	for y := 0; y < 3; y++ {
		for x := 0; x < 4; x++ {
			i := src.PixOffset(x, y)
			src.Pix[i+0] = uint8(x * 10)
			src.Pix[i+1] = uint8(y * 20)
			src.Pix[i+2] = 0x33
			src.Pix[i+3] = 0xff
		}
	}
	dst, err := cropImage(src, image.Rect(1, 1, 3, 2))
	if err != nil {
		t.Fatal(err)
	}
	if dst.Bounds() != image.Rect(0, 0, 2, 1) {
		t.Fatalf("bounds = %v", dst.Bounds())
	}
	i := dst.PixOffset(0, 0)
	if dst.Pix[i] != 10 || dst.Pix[i+1] != 20 {
		t.Fatalf("左像素 = %v", dst.Pix[i:i+4])
	}
	i = dst.PixOffset(1, 0)
	if dst.Pix[i] != 20 || dst.Pix[i+1] != 20 {
		t.Fatalf("右像素 = %v", dst.Pix[i:i+4])
	}
	dst, err = cropImage(src, image.Rect(-5, -5, 100, 100))
	if err != nil {
		t.Fatal(err)
	}
	if dst.Bounds() != image.Rect(0, 0, 4, 3) {
		t.Fatalf("越界相交 bounds = %v", dst.Bounds())
	}
}

func TestSavePNGExclusive(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.png")
	src := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	for i := range src.Pix {
		src.Pix[i] = byte(i + 1)
	}
	if err := savePNGExclusive(path, src); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dec, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if dec.Bounds() != src.Bounds() {
		t.Fatalf("解码 bounds = %v", dec.Bounds())
	}
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			want := nrgbaAt(t, src, x, y)
			got := nrgbaAt(t, dec, x, y)
			if want != got {
				t.Fatalf("像素 (%d,%d) = %v，应为 %v", x, y, got, want)
			}
		}
	}
	if err := savePNGExclusive(path, src); err == nil {
		t.Fatal("已存在文件应拒绝覆盖")
	}
	bad := image.NewNRGBA(image.Rect(0, 0, 0, 0))
	badPath := filepath.Join(dir, "bad.png")
	if err := savePNGExclusive(badPath, bad); err == nil {
		t.Fatal("空图应编码失败")
	}
	if _, err := os.Stat(badPath); !os.IsNotExist(err) {
		t.Fatalf("编码失败应清理本次文件，stat err = %v", err)
	}
}

func newTestApp(t *testing.T) (*app, *ui.Tester, <-chan func()) {
	t.Helper()
	a := &app{
		img:    syntheticImage(syntheticWidth, syntheticHeight),
		boxW:   previewWidth,
		boxH:   previewHeight,
		status: "测试",
	}
	a.bmp = ui.NewBitmap(a.img)
	a.saveDialog = func() (string, error) { return "", nil }
	a.clipboardWrite = func(transfer.Data) error { return nil }
	queue := make(chan func(), 4)
	a.postUpdate = func(fn func()) { queue <- fn }
	tt := ui.NewTester(a.view, 720, 560)
	tt.Frame()
	return a, tt, queue
}

func TestPreviewDragSelection(t *testing.T) {
	a, tt, _ := newTestApp(t)
	tt.Press(a.boxX+128, a.boxY+100)
	tt.Move(a.boxX+256, a.boxY+200)
	tt.Release(a.boxX+256, a.boxY+200)
	tt.Frame()
	want := image.Rect(96, 75, 192, 150)
	if a.sel != want {
		t.Fatalf("sel = %v，应为 %v", a.sel, want)
	}
}

func TestPreviewReverseDragAndClick(t *testing.T) {
	a, tt, _ := newTestApp(t)
	tt.Press(a.boxX+256, a.boxY+200)
	tt.Move(a.boxX+128, a.boxY+100)
	tt.Release(a.boxX+128, a.boxY+100)
	tt.Frame()
	if want := (image.Rect(96, 75, 192, 150)); a.sel != want {
		t.Fatalf("反拖 sel = %v，应为 %v", a.sel, want)
	}
	// 点击不落选区。
	tt.Press(a.boxX+128, a.boxY+100)
	tt.Release(a.boxX+128, a.boxY+100)
	tt.Frame()
	if !a.sel.Empty() {
		t.Fatalf("点击不应有选区：%v", a.sel)
	}
}

func TestPreviewEscapeAndCancel(t *testing.T) {
	a, tt, _ := newTestApp(t)
	tt.Press(a.boxX+128, a.boxY+100)
	tt.Move(a.boxX+256, a.boxY+200)
	tt.Release(a.boxX+256, a.boxY+200)
	tt.Frame()
	if a.sel.Empty() {
		t.Fatal("拖选不应为空")
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if !a.sel.Empty() {
		t.Fatalf("Esc 后应为空：%v", a.sel)
	}

	tt.Press(a.boxX+128, a.boxY+100)
	tt.Move(a.boxX+256, a.boxY+200)
	tt.CancelPress()
	tt.Frame()
	if !a.sel.Empty() {
		t.Fatalf("取消后应为空：%v", a.sel)
	}
	// Esc 在拖动中也必须取消：后续抬起不能让旧选区复活。
	tt.Press(a.boxX+128, a.boxY+100)
	tt.Move(a.boxX+256, a.boxY+200)
	tt.Key(0, ui.KeyEscape)
	tt.Release(a.boxX+256, a.boxY+200)
	tt.Frame()
	if a.dragging || !a.sel.Empty() {
		t.Fatalf("Esc 后抬起复活了选区：%v", a.sel)
	}
}

func TestExportAndCopyButtons(t *testing.T) {
	a, tt, queue := newTestApp(t)
	tt.Press(a.boxX+128, a.boxY+100)
	tt.Move(a.boxX+256, a.boxY+200)
	tt.Release(a.boxX+256, a.boxY+200)
	tt.Frame()
	want, err := cropImage(a.img, a.sel)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "sel.png")
	a.saveDialog = func() (string, error) { return path, nil }
	if err := tt.Click("导出 PNG"); err != nil {
		t.Fatal(err)
	}
	a.exportPNG() // 同一输出未回执时，第二次请求必须被拦下。
	waitFor(t, queue, "导出完成", func() bool { return strings.Contains(a.status, "已导出：") })
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dec, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if dec.Bounds() != want.Bounds() {
		t.Fatalf("导出 bounds = %v，应为 %v", dec.Bounds(), want.Bounds())
	}
	for y := 0; y < want.Bounds().Dy(); y++ {
		for x := 0; x < want.Bounds().Dx(); x++ {
			if nrgbaAt(t, dec, x, y) != nrgbaAt(t, want, x, y) {
				t.Fatalf("导出像素 (%d,%d) 不符", x, y)
			}
		}
	}

	var got transfer.Data
	a.clipboardWrite = func(d transfer.Data) error { got = d; return nil }
	if err := tt.Click("复制 PNG"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, queue, "复制完成", func() bool { return a.status == "已复制 PNG" })
	data, err := got.Read(transfer.PNG)
	if err != nil {
		t.Fatalf("剪贴板无 PNG：%v", err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, data) {
		t.Fatal("同一个选区的导出 PNG 与写入剪贴板之前的 PNG 字节不同")
	}

	a.clipboardWrite = func(transfer.Data) error { return errTestClipboard }
	if err := tt.Click("复制 PNG"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, queue, "复制失败反馈", func() bool { return a.status == "复制失败：剪贴板不可用" })
}

var errTestClipboard = errors.New("剪贴板不可用")

func TestScreenScopeButtonsRequireDesktopMode(t *testing.T) {
	a, tt, queue := newTestApp(t)
	if _, ok := tt.Find("截取此屏"); ok {
		t.Fatal("默认合成预览不能出现屏幕采集入口")
	}
	a.configureCapture(fakeHelperPath(t), "", true)
	tt.Frame()
	for _, label := range []string{"截取此屏", "截取全桌面"} {
		r, ok := tt.Find(label)
		if !ok || r.W <= 0 || r.H <= 0 || r.X+r.W > 720 || r.Y+r.H > 560 {
			t.Fatalf("%s 不在可点击窗口内：%v", label, r)
		}
	}
	if len(queue) != 0 || a.busy {
		t.Fatal("只有实际点按钮才安排采集")
	}
}

func TestNewFrameClearsSelection(t *testing.T) {
	a, tt, queue := newTestApp(t)
	tt.Press(a.boxX+128, a.boxY+100)
	tt.Move(a.boxX+256, a.boxY+200)
	tt.Release(a.boxX+256, a.boxY+200)
	tt.Frame()
	if a.sel.Empty() {
		t.Fatal("拖选不应为空")
	}
	exe := fakeHelperPath(t)
	t.Setenv("GOAPP_FAKE_HELPER", "ok")
	t.Setenv("GOAPP_FAKE_RECV", filepath.Join(t.TempDir(), "recv.bin"))
	t.Setenv("GOAPP_FAKE_PIDFILE", filepath.Join(t.TempDir(), "pid.txt"))
	a.helper = exe
	a.hasROI = true
	a.roi = image.Rect(0, 0, 2, 2)
	a.startCapture()
	waitFor(t, queue, "新帧到达", func() bool { return a.status != "取帧中…" && a.status != "测试" })
	if !a.sel.Empty() {
		t.Fatalf("新帧后选区应清空：%v", a.sel)
	}
}

func nrgbaAt(t *testing.T, img image.Image, x, y int) color.NRGBA {
	t.Helper()
	return color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
}

func TestRoundScreenshotFormulaAndCenter(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 60, 60))
	for y := 0; y < 60; y++ {
		for x := 0; x < 60; x++ {
			i := src.PixOffset(x, y)
			src.Pix[i+0] = 10
			src.Pix[i+1] = 20
			src.Pix[i+2] = 30
			src.Pix[i+3] = 255
		}
	}
	got, err := prepareScreenshot(src, src.Bounds(), true)
	if err != nil {
		t.Fatal(err)
	}
	center := got.NRGBAAt(30, 30)
	if center.R != 10 || center.G != 20 || center.B != 30 || center.A != 255 {
		t.Fatalf("中心 = %v", center)
	}
	// 半径 = min(24, 60/30) = 2；角 (0,0) 4×4 命中 6 → A=96，RGB 不变。
	for _, p := range []image.Point{{0, 0}, {59, 0}, {0, 59}, {59, 59}} {
		c := got.NRGBAAt(p.X, p.Y)
		if c.R != 10 || c.G != 20 || c.B != 30 || c.A != 96 {
			t.Fatalf("角 %v = %v", p, c)
		}
	}
	if src.NRGBAAt(0, 0).A != 255 {
		t.Fatal("原图被修改")
	}
}

func TestRoundScreenshotSemiTransparentAndClear(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 60, 60))
	for y := 0; y < 60; y++ {
		for x := 0; x < 60; x++ {
			i := src.PixOffset(x, y)
			src.Pix[i+0] = 200
			src.Pix[i+1] = 100
			src.Pix[i+2] = 50
			src.Pix[i+3] = 128
		}
	}
	got, err := prepareScreenshot(src, src.Bounds(), true)
	if err != nil {
		t.Fatal(err)
	}
	c := got.NRGBAAt(0, 0) // (128*6+8)/16 = 48
	if c.A != 48 || c.R != 200 || c.G != 100 || c.B != 50 {
		t.Fatalf("半透明角 = %v", c)
	}

	clear := image.NewNRGBA(image.Rect(0, 0, 60, 60))
	for y := 0; y < 60; y++ {
		for x := 0; x < 60; x++ {
			i := clear.PixOffset(x, y)
			clear.Pix[i+0] = 200
			clear.Pix[i+1] = 100
			clear.Pix[i+2] = 50
			clear.Pix[i+3] = 0
		}
	}
	gotClear, err := prepareScreenshot(clear, clear.Bounds(), true)
	if err != nil {
		t.Fatal(err)
	}
	c = gotClear.NRGBAAt(0, 0)
	if c.A != 0 || c.R != 0 || c.G != 0 || c.B != 0 {
		t.Fatalf("A=0 角应清 RGB：%v", c)
	}
	c = gotClear.NRGBAAt(30, 30) // hits=16，跳过，RGB 保留
	if c.A != 0 || c.R != 200 || c.G != 100 || c.B != 50 {
		t.Fatalf("A=0 中心应保留 RGB：%v", c)
	}
}

func TestRoundScreenshotRadiusCap(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 720, 720))
	for i := 3; i < len(src.Pix); i += 4 {
		src.Pix[i] = 255
	}
	got, err := prepareScreenshot(src, src.Bounds(), true)
	if err != nil {
		t.Fatal(err)
	}
	if got.NRGBAAt(0, 0).A != 0 {
		t.Fatalf("半径上限 24 的角应为 0：%v", got.NRGBAAt(0, 0))
	}
	if got.NRGBAAt(23, 23).A != 255 {
		t.Fatalf("edge 内命中 16 应不变：%v", got.NRGBAAt(23, 23))
	}
	if got.NRGBAAt(24, 24).A != 255 {
		t.Fatalf("edge 外应不变：%v", got.NRGBAAt(24, 24))
	}
}

func TestRoundedCheckboxDefaultAndToggle(t *testing.T) {
	a, tt, _ := newTestApp(t)
	if a.rounded {
		t.Fatal("默认应关")
	}
	if err := tt.Click("圆角"); err != nil {
		t.Fatal(err)
	}
	if a.rounded {
		t.Fatal("无选区时不应能开")
	}
	tt.Press(a.boxX+128, a.boxY+100)
	tt.Move(a.boxX+256, a.boxY+200)
	tt.Release(a.boxX+256, a.boxY+200)
	tt.Frame()
	if err := tt.Click("圆角"); err != nil {
		t.Fatal(err)
	}
	if !a.rounded {
		t.Fatal("有选区时点击应开")
	}
}

func TestRoundedExportAndCopyEqual(t *testing.T) {
	a, tt, queue := newTestApp(t)
	tt.Press(a.boxX+128, a.boxY+100)
	tt.Move(a.boxX+256, a.boxY+200)
	tt.Release(a.boxX+256, a.boxY+200)
	tt.Frame()
	if err := tt.Click("圆角"); err != nil {
		t.Fatal(err)
	}
	if !a.rounded {
		t.Fatal("圆角未开")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "rounded.png")
	a.saveDialog = func() (string, error) { return path, nil }
	if err := tt.Click("导出 PNG"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, queue, "导出完成", func() bool { return strings.Contains(a.status, "已导出：") })

	var got transfer.Data
	a.clipboardWrite = func(d transfer.Data) error { got = d; return nil }
	if err := tt.Click("复制 PNG"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, queue, "复制完成", func() bool { return a.status == "已复制 PNG" })

	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := got.Read(transfer.PNG)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, data) {
		t.Fatal("同选区同开关时导出与复制字节不一致")
	}
	dec, err := png.Decode(bytes.NewReader(saved))
	if err != nil {
		t.Fatal(err)
	}
	if nrgbaAt(t, dec, 0, 0).A >= 255 {
		t.Fatalf("裁切角未圆：%v", nrgbaAt(t, dec, 0, 0))
	}
	if nrgbaAt(t, dec, dec.Bounds().Dx()/2, dec.Bounds().Dy()/2).A != 255 {
		t.Fatal("裁切中心不应被圆角改到")
	}
}

func TestNewFrameResetsRounded(t *testing.T) {
	a, _, queue := newTestApp(t)
	a.rounded = true
	exe := fakeHelperPath(t)
	t.Setenv("GOAPP_FAKE_HELPER", "ok")
	t.Setenv("GOAPP_FAKE_RECV", filepath.Join(t.TempDir(), "recv.bin"))
	t.Setenv("GOAPP_FAKE_PIDFILE", filepath.Join(t.TempDir(), "pid.txt"))
	a.helper = exe
	a.hasROI = true
	a.roi = image.Rect(0, 0, 2, 2)
	a.startCapture()
	waitFor(t, queue, "新帧到达", func() bool { return a.status != "取帧中…" && a.status != "测试" })
	if a.rounded {
		t.Fatal("新抓的图应恢复默认关")
	}
}

func waitFor(t *testing.T, queue <-chan func(), what string, cond func() bool) {
	t.Helper()
	select {
	case fn := <-queue:
		fn()
		if !cond() {
			t.Fatalf("错误回执：%s", what)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("等待超时：%s", what)
	}
}
