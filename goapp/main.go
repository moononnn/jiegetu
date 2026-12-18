package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

const (
	syntheticWidth  = 480
	syntheticHeight = 300
	captureWait     = 15 * time.Second
)

// app 默认显示合成图。只有显式选择取帧模式并点击按钮才采屏。
// 选区只作用于当前冻结帧。
type app struct {
	win     *mygo.Window
	helper  string
	roi     image.Rectangle
	hasROI  bool
	desktop bool
	closing bool
	img     *image.NRGBA
	bmp     *ui.Bitmap
	// Only a real, unedited desktop snapshot can start live capture.
	captureOrigin     desktopCaptureOrigin
	longCaptureActive bool
	editor            *editorPreview
	status            string
	busy              bool
	cancel            context.CancelFunc
	done              chan struct{}

	// 预览绘制盒（窗口 DIPs）与拖拽选区（原始像素半开矩形）。
	boxHandle      ui.Handle
	boxX, boxY     float32
	boxW, boxH     float32
	dragging       bool
	startX, startY float32
	sel            image.Rectangle
	rounded        bool

	// -profile 的本地预览配置；nil 时完全不读不写配置，行为与旧试验一致。
	profile        *previewProfile
	defaultRounded bool
	savingDefault  bool

	// -tray 的试验托盘状态；nil 时窗口按原样关闭。
	tray          *trayController
	trayMessage   string
	quitSequence  bool
	overlayActive bool
	hidePreview   func()
	showPreview   func()

	// -test-hotkey 的隔离实验全局快捷键；nil 时不得触发或清理。
	hotkey           *hotkeyController
	hotkeyMessage    string
	testHotkeyAction func()

	// 便于离屏测试替换；默认走系统对话框与系统剪贴板。
	saveDialog     func() (string, error)
	clipboardWrite func(transfer.Data) error
	postUpdate     func(func())
}

func main() {
	var helper, roiStr string
	showDisplays := flag.Bool("displays", false, "仅输出物理显示器边界，不开窗口、不截图")
	profileMode := flag.Bool("profile", false, "启用本地预览配置（UserConfigDir\\Jiegetu-Go-Preview）")
	trayMode := flag.Bool("tray", false, "启用隔离试验托盘（截个图 Go 试验版）")
	testHotkeyMode := flag.Bool("test-hotkey", false, "启用实验全局快捷键 Ctrl+Alt+F12（需 -tray 与 -desktop -helper）")
	flag.StringVar(&helper, "helper", "", "WGC helper 的绝对路径；留空则只预览合成图，不取帧")
	flag.StringVar(&roiStr, "roi", "", "单屏物理 ROI：x,y,width,height")
	fullDesktop := flag.Bool("desktop", false, "启用屏幕取帧按钮；需要 -helper，不可与 -roi 同用")
	webMode := flag.Bool("web", true, "产品壳（默认）：原前端 + WebView2；用 -web=false 回到原生对照版")
	nativeMode := flag.Bool("native", false, "回到原生对照版：旧的取帧预览窗测试入口")
	uiRoot := flag.String("ui", "", "前端根目录（含 renderer/）；留空则从当前目录向上找")
	capturePage := flag.String("capture-page", "", "开发用：启动后把设置窗截成 PNG 存到这个路径，然后退出")
	selfCheck := flag.Bool("capture-selfcheck", false, "开发用：真截一帧桌面，只读选区页状态后退出，不写像素")
	editorCheck := flag.Bool("editor-selfcheck", false, "开发用：真截一帧后开编辑窗，只读页面状态后退出")
	clipCheck := flag.String("clipboard-selfcheck", "", "开发用：打开剪贴板历史窗，把窗口自身截图存到这个路径后退出")
	clipRecCheck := flag.Bool("cliprec-selfcheck", false, "开发用：打开剪贴板记录，写入一条标记文本并核对已落库")
	clipHelper := flag.String("clip-helper", "", "开发用：显式指定 clipboard-helper.exe")
	recordHelper := flag.String("record-helper", "", "开发用：显式指定 wgc-record.exe")
	scrollCheck := flag.Bool("scroll-selfcheck", false, "开发用：起一次长截图，验证遮罩/浮条/采样后取消")
	gifCheck := flag.Bool("gif-selfcheck", false, "开发用：录两秒 GIF，核对生成的字节后取消")
	wsCheck := flag.Bool("ws-selfcheck", false, "开发用：造一组批注组、开窗、存一版，核对版本号后退出")
	videoCheck := flag.Bool("video-selfcheck", false, "开发用：只开不显示的录制页，核对模块与桥是否在位")
	allowAutoStart := flag.Bool("allow-autostart", false, "允许开发版写开机自启；发行版由安装路径判定")
	quitOnly := flag.Bool("quit", false, "请已在运行的截个图正常退出；没在运行时直接退出")
	flag.Parse()
	if *showDisplays {
		displays, err := physicalDisplays()
		if err != nil {
			log.Fatal(err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(displays); err != nil {
			log.Fatal(err)
		}
		return
	}
	// 静默采屏的浏览器开关必须在第一个 WebView2 环境创建之前写好。
	ensureSilentScreenCapture()
	if *webMode && !*nativeMode {
		root := strings.TrimSpace(*uiRoot)
		if root == "" {
			cwd, _ := os.Getwd()
			exe, _ := os.Executable()
			var err error
			root, err = defaultWebRoot(cwd, exe)
			if err != nil {
				log.Fatal(err)
			}
		}
		// 任何自检、试验都不碰产品目录。
		isolateProfile = *profileMode || *selfCheck || *editorCheck || *clipRecCheck || *scrollCheck || *gifCheck || *wsCheck || *videoCheck || *clipCheck != "" || *capturePage != ""
		quitRequest = *quitOnly
		if err := runWebShell(root, *allowAutoStart, *capturePage, *selfCheck, *editorCheck, *clipCheck, *clipRecCheck, *scrollCheck, *gifCheck, *wsCheck, *videoCheck, helper, *clipHelper, *recordHelper); err != nil {
			log.Fatal(err)
		}
		return
	}

	a := &app{boxW: previewWidth, boxH: previewHeight}
	if *profileMode {
		p, err := newPreviewProfile(true)
		if err != nil {
			log.Print(err)
		} else if p != nil {
			a.profile = p
			a.defaultRounded = p.state.RoundedOutput
		}
	}
	a.configureCapture(helper, roiStr, *fullDesktop)
	a.saveDialog = func() (string, error) {
		return mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      a.win,
			Title:       "导出 PNG",
			DefaultPath: "selection.png",
			Filters:     []mygo.FileFilter{{Name: "PNG 图片", Extensions: []string{"png"}}},
		})
	}
	a.clipboardWrite = func(d transfer.Data) error { return mygo.Clipboard.Write(d) }
	mygo.App.WhenReady(func() {
		mygo.App.OnBeforeQuit(a.beforeQuit)
		mygo.App.OnQuitCanceled(func() { a.quitSequence, a.closing = false, false })
		a.img = syntheticImage(syntheticWidth, syntheticHeight)
		a.bmp = ui.NewBitmap(a.img)
		a.win = mygo.NewWindow(mygo.WindowOptions{
			Title:   "MyGo 取帧预览",
			Width:   720,
			Height:  560,
			Content: ui.View(a.view),
		})
		a.postUpdate = func(fn func()) { a.win.Update(fn) }
		a.hidePreview = func() {
			if a.win != nil {
				a.win.Hide()
			}
		}
		a.showPreview = func() {
			if a.win != nil {
				if a.win.IsMinimized() {
					a.win.Restore()
				}
				a.win.Show()
				a.win.Focus()
			}
		}
		a.win.OnClose(func(e *mygo.CloseEvent) { a.windowClose(e) })
		stopWatchingDisplays := mygo.Screen.OnDisplaysChanged(func() {
			if a.longCaptureActive && a.cancel != nil {
				a.cancel()
			}
		})
		mygo.App.OnQuit(stopWatchingDisplays)
		ctl, err := setupTray(a, *trayMode)
		if err != nil {
			a.trayMessage = "托盘创建失败，仍可直接关闭窗口：" + err.Error()
		} else if ctl != nil {
			a.tray = ctl
			mygo.App.OnQuit(func() { ctl.Destroy() })
		}
		a.setupTestHotkey(*testHotkeyMode)
	})
	runErr := mygo.App.Run()
	if a.tray != nil {
		a.tray.Destroy()
	}
	if a.hotkey != nil {
		a.hotkey.cleanup()
	}
	if runErr != nil {
		log.Fatal(runErr)
	}
}

// A portable executable must use its own frontend and helpers, even when
// launched from a different build's working directory. -ui overrides this.
func defaultWebRoot(cwd, exe string) (string, error) {
	if exe != "" {
		root := filepath.Dir(exe)
		if info, err := os.Stat(filepath.Join(root, "renderer", "index.html")); err == nil && !info.IsDir() {
			return root, nil
		}
	}
	if cwd != "" {
		if root, err := detectRepositoryRoot(cwd); err == nil {
			return root, nil
		}
	}
	if exe != "" {
		return detectRepositoryRoot(filepath.Dir(exe))
	}
	return "", errors.New("找不到前端目录（renderer/index.html）")
}

func (a *app) configureCapture(helper, roiText string, desktop bool) {
	a.helper = strings.TrimSpace(helper)
	a.roi, a.hasROI, a.desktop = image.Rectangle{}, false, false
	roiText = strings.TrimSpace(roiText)
	if desktop && roiText != "" {
		a.status = "-desktop 和 -roi 不能同时使用"
		return
	}
	if !desktop && roiText == "" {
		a.status = "未指定采集范围：仅合成预览，不取帧"
		return
	}
	if err := validateHelperPath(a.helper); err != nil {
		a.status = "helper 无效：" + err.Error()
		return
	}
	if desktop {
		a.desktop = true
		a.status = "拖到想截的屏，再点「截取此屏」；也可以截全桌面"
		return
	}
	roi, err := parseROI(roiText)
	if err == nil {
		err = validateROI(roi, captureMaxPixels)
	}
	if err != nil {
		a.status = "ROI 无效：" + err.Error()
		return
	}
	a.roi, a.hasROI = roi, true
	a.status = fmt.Sprintf("就绪：物理选区 %v，点击「取帧」", roi)
}

func parseROI(s string) (image.Rectangle, error) {
	parts := strings.Split(strings.TrimSpace(s), ",")
	if len(parts) != 4 {
		return image.Rectangle{}, fmt.Errorf("格式应为 x,y,width,height：%s", s)
	}
	var v [4]int
	for i, part := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil {
			return image.Rectangle{}, fmt.Errorf("第 %d 项不是整数：%s", i+1, part)
		}
		v[i] = n
	}
	if v[2] < 1 || v[3] < 1 {
		return image.Rectangle{}, fmt.Errorf("宽高必须为正：%s", s)
	}
	if v[0] < -captureMaxCoord || v[0] > captureMaxCoord || v[1] < -captureMaxCoord || v[1] > captureMaxCoord ||
		v[2] > captureMaxCoord-v[0] || v[3] > captureMaxCoord-v[1] {
		return image.Rectangle{}, fmt.Errorf("ROI 坐标超出边界：%s", s)
	}
	return image.Rect(v[0], v[1], v[0]+v[2], v[1]+v[3]), nil
}

// syntheticImage 造一张本地合成图，只用于默认预览，不采屏。
func syntheticImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i+0] = uint8(x * 255 / (w - 1))
			img.Pix[i+1] = uint8(y * 255 / (h - 1))
			img.Pix[i+2] = 128
			img.Pix[i+3] = 255
		}
	}
	return img
}

func (a *app) view(c *ui.Context) {
	if active := a.editor; active != nil {
		c.OnWindowShortcut(0, ui.KeyEscape, active.cancel)
		active.view(c)
		return
	}
	// Esc 清选区；窗口级快捷方式，不需要焦点。
	c.OnWindowShortcut(0, ui.KeyEscape, func() {
		if !a.busy {
			a.dragging = false
			a.sel = image.Rectangle{}
		}
	})
	ui.Column(c).Fill().Padding(16).Gap(12).Children(func() {
		ui.Text(c, "MyGo 取帧预览").FontSize(18).Bold()
		ui.Text(c, a.status).FontSize(12)
		if a.trayMessage != "" {
			ui.Text(c, a.trayMessage).FontSize(11)
		}
		if a.hotkeyMessage != "" {
			ui.Text(c, a.hotkeyMessage).FontSize(11)
		}
		box := ui.Box(c).Width(previewWidth).Height(previewHeight).Bind(&a.boxHandle)
		if br := a.boxHandle.Bounds(c); br.W > 0 && br.H > 0 {
			a.boxX, a.boxY, a.boxW, a.boxH = br.X, br.Y, br.W, br.H
		}
		box.HandleInput(a.handlePreviewInput)
		box.Draw(a.drawPreview)
		hasSel := !a.sel.Empty() && !a.dragging
		ui.Row(c).Gap(8).Children(func() {
			ui.Checkbox(c, &a.rounded, "圆角").Disabled(!hasSel || a.busy)
			if ui.Button(c, "复制 PNG").Disabled(!hasSel || a.busy).Clicked() {
				a.copyPNG()
			}
			if ui.Button(c, "导出 PNG").Disabled(!hasSel || a.busy).Clicked() {
				a.exportPNG()
			}
			if ui.Button(c, "批注遮盖").Disabled(!hasSel || a.busy).Clicked() {
				a.startEditor()
			}
			if len(a.captureOrigin.screens) > 0 && ui.Button(c, "长截图").Disabled(!hasSel || a.busy).Clicked() {
				a.postUpdate(a.startLongCapture)
			}
			label := "取帧"
			if a.desktop {
				if ui.Button(c, "截取此屏").Disabled(a.busy).Clicked() {
					a.postUpdate(a.startCurrentDisplayCapture)
				}
				label = "截取全桌面"
			}
			if ui.Button(c, label).Disabled(a.busy || !(a.hasROI || a.desktop)).Clicked() {
				a.postUpdate(a.startCapture)
			}
		})
		if a.profile != nil {
			ui.Row(c).Gap(8).Children(func() {
				if ui.Toggle(c, &a.defaultRounded, "默认圆角").Disabled(a.busy || a.profile.loadErr != nil).Clicked() {
					a.saveDefaultRounded()
				}
				ui.Text(c, "新选区／新图的初始圆角").FontSize(11)
			})
			if a.profile.loadErr != nil {
				ui.Text(c, "设置读取失败："+a.profile.loadErr.Error()).FontSize(11)
			}
		}
	})
}

// handlePreviewInput 吃下 PointerDown 后，移动和抬起会一直回到这里；
// Canceled 只清状态，不产生选区。
func (a *app) handlePreviewInput(ev ui.InputEvent) bool {
	if a.busy {
		return false
	}
	switch ev.Kind {
	case ui.InputPointerDown:
		if ev.Button != 0 || a.bmp == nil {
			return false
		}
		iw, ih := a.bmp.Size()
		x, y, w, h := drawnImage(iw, ih, a.boxW, a.boxH)
		if ev.X < x || ev.Y < y || ev.X >= x+w || ev.Y >= y+h {
			return false
		}
		a.dragging = true
		a.startX, a.startY = ev.X, ev.Y
		a.sel = image.Rectangle{}
		if a.profile != nil {
			a.rounded = a.initialRounded()
		}
		return true
	case ui.InputPointerMove:
		if !a.dragging {
			return false
		}
		a.sel = a.selectionBetween(a.startX, a.startY, ev.X, ev.Y)
		return true
	case ui.InputPointerUp:
		if !a.dragging {
			return false
		}
		a.dragging = false
		if ev.Canceled {
			a.sel = image.Rectangle{}
			return true
		}
		a.sel = a.selectionBetween(a.startX, a.startY, ev.X, ev.Y)
		return true
	}
	return false
}

// selectionBetween 用当前实际绘制盒把盒内两点映射成原始像素半开矩形。
func (a *app) selectionBetween(ax, ay, bx, by float32) image.Rectangle {
	if a.bmp == nil || a.boxW <= 0 || a.boxH <= 0 {
		return image.Rectangle{}
	}
	iw, ih := a.bmp.Size()
	dx, dy, dw, dh := drawnImage(iw, ih, a.boxW, a.boxH)
	return selectionRect(iw, ih, dx, dy, dw, dh, ax, ay, bx, by)
}

// drawPreview 画原始像素图与选区覆盖；等比 contain 的黑边不当选区。
func (a *app) drawPreview(p *ui.Painter, r ui.Rect) {
	if a.bmp == nil {
		return
	}
	iw, ih := a.bmp.Size()
	dx, dy, dw, dh := drawnImage(iw, ih, r.W, r.H)
	p.Image(a.bmp, ui.Rect{X: r.X + dx, Y: r.Y + dy, W: dw, H: dh}, ui.FillBox)
	if a.sel.Empty() {
		return
	}
	sx0 := dx + float32(a.sel.Min.X)/float32(iw)*dw
	sx1 := dx + float32(a.sel.Max.X)/float32(iw)*dw
	sy0 := dy + float32(a.sel.Min.Y)/float32(ih)*dh
	sy1 := dy + float32(a.sel.Max.Y)/float32(ih)*dh
	sel := ui.Rect{X: r.X + sx0, Y: r.Y + sy0, W: sx1 - sx0, H: sy1 - sy0}
	dim := ui.RGBA(0, 0, 0, 0.45)
	if sel.Y > r.Y {
		p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: sel.Y - r.Y}, dim, 0)
	}
	if sel.Y+sel.H < r.Y+r.H {
		p.Fill(ui.Rect{X: r.X, Y: sel.Y + sel.H, W: r.W, H: r.Y + r.H - (sel.Y + sel.H)}, dim, 0)
	}
	if sel.X > r.X {
		p.Fill(ui.Rect{X: r.X, Y: sel.Y, W: sel.X - r.X, H: sel.H}, dim, 0)
	}
	if sel.X+sel.W < r.X+r.W {
		p.Fill(ui.Rect{X: sel.X + sel.W, Y: sel.Y, W: r.X + r.W - (sel.X + sel.W), H: sel.H}, dim, 0)
	}
	p.Stroke(sel, p.Theme().Accent, 0, 1.5)
}

// startCapture 只在主线程被点击回调调用；取帧在后台做，结果回主线程更新。
// 新帧开始时清掉旧选区；失败时保留旧图，只允许重新拖选。
func (a *app) startCapture() { a.startCaptureRequest(image.Rectangle{}) }

func (a *app) startCurrentDisplayCapture() {
	if a.busy || a.closing || !a.desktop || a.win == nil {
		return
	}
	bounds, err := windowDisplayBounds(a.win.NativeHandle())
	if err != nil {
		a.status = "无法确定此屏：" + err.Error()
		return
	}
	a.startCaptureRequest(bounds)
}

// display 非空表示只截这一块物理屏；空值用现有全桌面或显式 ROI 模式。
func (a *app) startCaptureRequest(display image.Rectangle) {
	if a.busy || a.closing || a.editor != nil || a.helper == "" || !(a.hasROI || a.desktop) {
		return
	}
	a.busy = true
	a.dragging = false
	a.sel = image.Rectangle{}
	a.rounded = a.initialRounded()
	a.status = "取帧中…"
	win := a.win
	if win != nil {
		win.Hide()
		if win.IsVisible() {
			a.busy, a.status = false, "预览窗未隐藏，已取消取帧"
			return
		}
	}
	helper, roi, desktop := a.helper, a.roi, a.desktop
	ctx, cancel := context.WithTimeout(context.Background(), captureWait)
	done := make(chan struct{})
	a.cancel, a.done = cancel, done
	go func() {
		var img *image.NRGBA
		var frame *desktopFrame
		var regions []windowRegion
		var err error
		if win != nil {
			err = waitForDesktopRefresh(ctx)
		}
		switch {
		case err != nil:
			// 隐藏后的合成刷新未完成，不能启动采集。
		case desktop:
			// 智能候选仅跟随显式截图，不持久化，也不因读取失败阻挡手动框选。
			candidates := make(chan []windowRegion, 1)
			go func() {
				rows, _ := queryWindowRegions(ctx, helper)
				candidates <- rows
			}()
			if display.Empty() {
				frame, err = captureDesktop(ctx, helper)
			} else {
				frame, err = captureDisplay(ctx, helper, display)
			}
			if err != nil {
				cancel()
			}
			regions = <-candidates // 等已超时/取消的助手回收；候选失败只降级手动。
		default:
			img, err = Capture(ctx, helper, roi)
		}
		cancel()
		close(done)
		a.update(func() {
			a.cancel, a.done = nil, nil
			if a.closing {
				return
			}
			switch {
			case err != nil:
				a.status = "取帧失败：" + err.Error()
			case frame != nil && win != nil:
				a.selectOnDesktop(frame, regions)
				return
			default:
				if frame != nil {
					img, roi = frame.Image, frame.Bounds
				}
				a.img, a.bmp = img, ui.NewBitmap(img)
				a.captureOrigin = originOfDesktopFrame(frame)
				a.status = fmt.Sprintf("已取帧 %d×%d（物理范围 %v）", img.Bounds().Dx(), img.Bounds().Dy(), roi)
			}
			if win != nil {
				win.Show()
			}
		})
	}()
}

// selectOnDesktop 在主线程启动遮罩。只有有效选区或定位回退才发布新冻结图。
func (a *app) selectOnDesktop(frame *desktopFrame, regions []windowRegion) {
	win := a.win
	matches := func() bool {
		now, err := physicalDisplayRects()
		return err == nil && sameDesktopTopology(frame.Screens, now)
	}
	if !matches() {
		a.status = "显示器配置已变化，请重新截图"
		win.Show()
		return
	}
	bmp := ui.NewBitmap(frame.Image)
	endOverlay := a.beginOverlay()
	finish := func(selected image.Rectangle, overlayErr error) {
		defer endOverlay()
		if a.closing {
			return
		}
		switch {
		case !matches():
			a.status = "显示器配置已变化，已丢弃这次截图"
		case overlayErr != nil:
			a.img, a.bmp = frame.Image, bmp
			a.captureOrigin = originOfDesktopFrame(frame)
			a.status = "屏上框选未就绪，可在预览里重框：" + overlayErr.Error()
		case selected.Empty():
			a.status = "已取消屏上框选"
		case selected.In(frame.Image.Bounds()):
			a.img, a.bmp, a.sel = frame.Image, bmp, selected
			a.captureOrigin = originOfDesktopFrame(frame)
			a.status = fmt.Sprintf("已选 %d×%d，可复制或导出 PNG", selected.Dx(), selected.Dy())
		default:
			a.status = "屏上选区超出原图，已丢弃这次截图"
		}
		win.Show()
		win.Invalidate()
	}
	if err := openDesktopOverlay(bmp, frame.Bounds, regions, finish); err != nil {
		finish(image.Rectangle{}, err)
	}
}

// exportPNG 只在点击后执行；对话框在后台 goroutine 里等，避免卡住界面。
func (a *app) exportPNG() {
	if a.busy || a.editor != nil || a.dragging || a.sel.Empty() || a.img == nil {
		return
	}
	a.busy, a.status = true, "正在导出…"
	src, sel, dialog, rounded := a.img, a.sel, a.saveDialog, a.rounded
	go func() {
		path, err := dialog()
		if err != nil {
			a.update(func() { a.status = "导出失败：" + err.Error() })
			return
		}
		if path == "" {
			a.update(func() { a.status = "已取消导出" })
			return
		}
		img, err := prepareScreenshot(src, sel, rounded)
		if err != nil {
			a.update(func() { a.status = "导出失败：" + err.Error() })
			return
		}
		if err := savePNGExclusive(path, img); err != nil {
			a.update(func() { a.status = "导出失败：" + err.Error() })
			return
		}
		a.update(func() { a.status = "已导出：" + filepath.Base(path) })
	}()
}

// copyPNG 只把选区原始像素编码成 PNG 交给剪贴板；仅按钮触发。
func (a *app) copyPNG() {
	if a.busy || a.editor != nil || a.dragging || a.sel.Empty() || a.img == nil {
		return
	}
	a.busy, a.status = true, "正在复制…"
	src, sel, write, rounded := a.img, a.sel, a.clipboardWrite, a.rounded
	go func() {
		img, err := prepareScreenshot(src, sel, rounded)
		if err != nil {
			a.update(func() { a.status = "复制失败：" + err.Error() })
			return
		}
		var buf bytes.Buffer
		if err := encodePNG(&buf, img); err != nil {
			a.update(func() { a.status = "复制失败：" + err.Error() })
			return
		}
		data := transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, buf.Bytes())))
		if err := write(data); err != nil {
			a.update(func() { a.status = "复制失败：" + err.Error() })
			return
		}
		a.update(func() { a.status = "已复制 PNG" })
	}()
}

// 把后台结果交给 UI 线程；测试用队列在测试线程应用。
func (a *app) update(fn func()) {
	a.postUpdate(func() { a.busy = false; fn() })
}
