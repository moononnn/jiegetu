package main

import (
	"errors"
	"fmt"
	"image"
	"math"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// overlayMap 是整窗口 Fill 的绘制盒到原图像素的映射：横纵各自按绘制盒与原图
// 尺寸的比例换算（允许 DPI 舍入让横纵比例不同），端点四舍五入后夹紧。
type overlayMap struct {
	boxW, boxH float32
	imgW, imgH int
}

func (m overlayMap) point(x, y float32) (int, int) {
	return clampRound(x/m.boxW*float32(m.imgW), m.imgW),
		clampRound(y/m.boxH*float32(m.imgH), m.imgH)
}

// overlaySelection 把绘制盒内两点映射成原图局部原点的半开像素矩形；
// 反向拖动取 min/max，两点重合（点击）返回空矩形。
func overlaySelection(m overlayMap, ax, ay, bx, by float32) image.Rectangle {
	if m.boxW <= 0 || m.boxH <= 0 || m.imgW <= 0 || m.imgH <= 0 {
		return image.Rectangle{}
	}
	x0, y0 := m.point(ax, ay)
	x1, y1 := m.point(bx, by)
	if x0 > x1 {
		x0, x1 = x1, x0
	}
	if y0 > y1 {
		y0, y1 = y1, y0
	}
	if x0 == x1 || y0 == y1 {
		return image.Rectangle{}
	}
	return image.Rect(x0, y0, x1, y1)
}

// overlayState 是框选窗口的状态与视图；窗口创建/销毁由 openDesktopOverlay 负责，
// 视图本身可交给 ui.NewTester 离屏测试。
type overlayState struct {
	bmp                  *ui.Bitmap
	imgW                 int
	imgH                 int
	complete             func(image.Rectangle, error)
	desktop              image.Rectangle
	regions              []windowRegion
	hover, downCandidate image.Rectangle

	boxHandle      ui.Handle
	boxW, boxH     float32
	dragging       bool
	startX, startY float32
	sel            image.Rectangle

	win   *mygo.Window
	done  bool
	check func() error
}

func (o *overlayState) mapState() overlayMap {
	return overlayMap{boxW: o.boxW, boxH: o.boxH, imgW: o.imgW, imgH: o.imgH}
}

func (o *overlayState) view(c *ui.Context) {
	// Esc 随时取消整个框选（含拖动中）。
	c.OnWindowShortcut(0, ui.KeyEscape, func() { o.cancel() })
	box := ui.Box(c).Fill().Cursor(ui.CursorCrosshair).Bind(&o.boxHandle)
	if br := o.boxHandle.Bounds(c); br.W > 0 && br.H > 0 {
		o.boxW, o.boxH = br.W, br.H
	}
	box.HandleInput(o.handleInput)
	box.Draw(o.draw)
}

func (o *overlayState) draw(p *ui.Painter, r ui.Rect) {
	// 整窗口 Fill 不留黑边；这里仅显示，导出始终读原始帧。
	p.Image(o.bmp, r, ui.FillBox)
	selection := o.sel
	if !o.dragging && selection.Empty() {
		selection = o.hover
	}
	if selection.Empty() || o.imgW <= 0 || o.imgH <= 0 {
		return
	}
	sx0 := float32(selection.Min.X) / float32(o.imgW) * r.W
	sx1 := float32(selection.Max.X) / float32(o.imgW) * r.W
	sy0 := float32(selection.Min.Y) / float32(o.imgH) * r.H
	sy1 := float32(selection.Max.Y) / float32(o.imgH) * r.H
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

// handleInput 吃下左键 down 后接管移动/抬起；逃出窗的坐标由映射夹紧。
// 捕获取消（Canceled）只清状态、不输出。
func (o *overlayState) handleInput(ev ui.InputEvent) bool {
	if o.done {
		return false
	}
	switch ev.Kind {
	case ui.InputPointerDown:
		if ev.Button != 0 {
			return false
		}
		o.dragging = true
		o.startX, o.startY = ev.X, ev.Y
		o.hover = image.Rectangle{}
		o.downCandidate = o.candidateAt(ev)
		o.sel = o.downCandidate
		return true
	case ui.InputPointerMove:
		if !o.dragging {
			next := o.candidateAt(ev)
			changed := next != o.hover
			o.hover = next
			return changed
		}
		o.moveSelection(ev)
		return true
	case ui.InputPointerUp:
		if !o.dragging {
			return false
		}
		o.dragging = false
		if ev.Canceled {
			o.sel = image.Rectangle{}
			o.finish(image.Rectangle{}, nil)
			return true
		}
		o.moveSelection(ev)
		if o.sel.Empty() {
			o.finish(image.Rectangle{}, nil)
			return true
		}
		if o.check != nil {
			if err := o.check(); err != nil {
				o.finish(image.Rectangle{}, err)
				return true
			}
		}
		o.finish(o.sel, nil)
		return true
	}
	return false
}

func (o *overlayState) candidateAt(ev ui.InputEvent) image.Rectangle {
	if ev.Mods&ui.Shift != 0 || o.boxW <= 0 || o.boxH <= 0 || ev.X < 0 || ev.Y < 0 || ev.X >= o.boxW || ev.Y >= o.boxH {
		return image.Rectangle{}
	}
	// 命中使用像素所在格，而手动裁切的两端仍四舍五入。
	x := int(float64(ev.X) * float64(o.imgW) / float64(o.boxW))
	y := int(float64(ev.Y) * float64(o.imgH) / float64(o.boxH))
	r, _ := pickWindowRegion(o.desktop, image.Pt(x, y), o.regions, float64(o.boxW), float64(o.boxH))
	return r
}

func (o *overlayState) moveSelection(ev ui.InputEvent) {
	const clickSlopDIP = 3
	if !o.downCandidate.Empty() {
		if ev.Mods&ui.Shift == 0 && math.Hypot(float64(ev.X-o.startX), float64(ev.Y-o.startY)) <= clickSlopDIP {
			o.sel = o.downCandidate
			return
		}
		o.downCandidate = image.Rectangle{}
	}
	o.sel = overlaySelection(o.mapState(), o.startX, o.startY, ev.X, ev.Y)
}

// 只在主线程处理。先标记结束，再排队销毁和回传，避免焦点切换的同步回调重入。
func (o *overlayState) finish(rect image.Rectangle, err error) {
	if o.done {
		return
	}
	o.done, o.dragging, o.sel = true, false, rect
	notify := func() {
		if o.complete != nil {
			o.complete(rect, err)
		}
	}
	if w := o.win; w != nil {
		w.Update(func() { w.Destroy(); notify() })
		return
	}
	notify()
}

func (o *overlayState) cancel() { o.finish(image.Rectangle{}, nil) }

// openDesktopOverlay 在主线程调用：创建隐藏的不透明、无框、不可缩放、
// taskbar 隐藏、置顶窗口；显示前用 fitOverlayWindow 校物理客户区，显示后用
// checkOverlayWindow 校验。成功只回调原图局部原点半开 rect；关闭/Esc/失焦/
// 捕获取消回调空 rect。设置期错误直接返回 error，不回调。
func openDesktopOverlay(bmp *ui.Bitmap, bounds image.Rectangle, regions []windowRegion, complete func(image.Rectangle, error)) error {
	if bmp == nil {
		return errors.New("overlay: bmp 为空")
	}
	if bounds.Empty() {
		return errors.New("overlay: 物理 union 为空")
	}
	iw, ih := bmp.Size()
	if iw != bounds.Dx() || ih != bounds.Dy() {
		return errors.New("overlay: 位图尺寸与物理范围不符")
	}
	o := &overlayState{bmp: bmp, imgW: iw, imgH: ih, desktop: bounds, regions: regions, complete: complete}
	w := mygo.NewWindow(mygo.WindowOptions{
		Title:             "截个图跨屏框选",
		Width:             previewWidth,
		Height:            previewHeight,
		UseContentSize:    true,
		Hidden:            true,
		Frameless:         true,
		DisableResize:     true,
		DisableMove:       true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		BackgroundColor:   "#000000",
		Content:           ui.View(o.view),
	})
	o.win = w
	hwnd := w.NativeHandle()
	if hwnd == 0 {
		w.Destroy()
		return errors.New("overlay: 窗口句柄为空")
	}
	if err := fitOverlayWindow(hwnd, bounds); err != nil {
		w.Destroy()
		return fmt.Errorf("overlay: 物理定位失败：%w", err)
	}
	o.check = func() error { return checkOverlayWindow(hwnd, bounds) }
	w.Show()
	if !w.IsVisible() {
		w.Destroy()
		return errors.New("overlay: 选区窗未显示")
	}
	if err := o.check(); err != nil {
		w.Destroy()
		return fmt.Errorf("overlay: 物理客户区校验失败：%w", err)
	}
	checkChange := func() {
		if o.done {
			return
		}
		if err := o.check(); err != nil {
			o.finish(image.Rectangle{}, err)
		}
	}
	w.OnMove(checkChange)
	w.OnResize(checkChange)
	w.OnBlur(func() { o.cancel() })
	w.OnClose(func(*mygo.CloseEvent) { o.cancel() })
	w.OnClosed(func() { o.cancel() })
	w.Focus()
	return nil
}
