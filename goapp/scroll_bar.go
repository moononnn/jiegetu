package main

import (
	"errors"
	"fmt"
	"image"
	"strings"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"goapp/internal/scroll"
)

// ScrollBarSpec 描述浮条的物理归属：owner 为物理 HWND（0 表示无），
// work 为物理 work area，roi 为物理选区，scale 为该屏 DPI 缩放。
type ScrollBarSpec struct {
	Title string // 控件标题与窗口标题；空值默认“长截图”（GIF 录制服用“GIF 录制”）。
	Owner uintptr
	Work  image.Rectangle
	ROI   image.Rectangle
	Scale float64
}

// ScrollBar 是亮在选区外的长截控制条；完成/取消只回调一次。
type ScrollBar struct {
	state *scrollBarState
	spec  ScrollBarSpec
}

type scrollBarState struct {
	title  string
	status string
	done   bool
	finish func()
	cancel func()
	win    scrollBarWindow

	teardown     func()
	teardownOnce sync.Once
}

// 窗口操作抽象，便于离屏测试注入，不启动真实窗口。
type scrollBarWindow interface {
	NativeHandle() uintptr
	ShowInactive()
	IsVisible() bool
	Destroy()
	Update(func())
}

// scrollBarClosable 是可选的原生外部关闭入口；真实 MyGo 窗口实现它。
// 测试可注入只实现 scrollBarWindow 的 fake，此时不注册外部关闭。
type scrollBarClosable interface {
	OnClose(func(*mygo.CloseEvent)) (off func())
}

var (
	newScrollBarWindow    = func(opts mygo.WindowOptions) scrollBarWindow { return mygo.NewWindow(opts) }
	fitScrollBarWindow    = fitScrollBarWindowImpl
	verifyScrollBarWindow = verifyScrollBarWindowImpl
	scrollBarShow         = func(w scrollBarWindow) { w.ShowInactive() }
	scrollBarVisible      = func(w scrollBarWindow) bool { return w.IsVisible() }
	scrollBarDestroy      = func(w scrollBarWindow) { w.Destroy() }
	scrollBarUpdate       = func(w scrollBarWindow, fn func()) { w.Update(fn) }
)

// openScrollBar 创建隐藏的不透明、无框、不可缩放、taskbar 隐藏、置顶浮条；
// 用 internal/scroll.OutsideBar 计算选区外的物理位置，显示前物理定位，
// 显示后验证真实外框仍在 work 内且不盖 ROI。任何失败立即销毁、返回错误，
// 不做压选区 fallback、不做点击透传遮罩、不注册全局热键。
func openScrollBar(spec ScrollBarSpec, finish func(), cancel func()) (*ScrollBar, error) {
	if spec.Scale <= 0 || spec.Scale > 8 {
		return nil, errors.New("浮条缩放无效")
	}
	bar := scroll.OutsideBar(spec.Work, spec.ROI, spec.Scale)
	if bar.Empty() {
		return nil, errors.New("选区外的 work area 放不下浮条")
	}
	title := strings.TrimSpace(spec.Title)
	if title == "" {
		title = "长截图"
	}
	st := &scrollBarState{title: title, status: "正在准备屏幕流，请稍候…", finish: finish, cancel: cancel}
	w := newScrollBarWindow(mygo.WindowOptions{
		Title:             title,
		Width:             bar.Dx(),
		Height:            bar.Dy(),
		X:                 bar.Min.X,
		Y:                 bar.Min.Y,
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
		Content:           ui.View(st.view),
	})
	st.win = w
	hwnd := w.NativeHandle()
	if hwnd == 0 {
		scrollBarDestroy(w)
		return nil, errors.New("浮条窗口句柄为空")
	}
	if err := fitScrollBarWindow(hwnd, spec.Owner, bar); err != nil {
		scrollBarDestroy(w)
		return nil, fmt.Errorf("浮条物理定位失败：%w", err)
	}
	scrollBarShow(w)
	if !scrollBarVisible(w) {
		scrollBarDestroy(w)
		return nil, errors.New("浮条未显示")
	}
	if err := verifyScrollBarWindow(hwnd, bar, spec.Work, spec.ROI); err != nil {
		scrollBarDestroy(w)
		return nil, fmt.Errorf("浮条物理校验失败：%w", err)
	}
	st.status = "已就绪：滚动接长，完成后点「完成」"
	st.teardown = func() { scrollBarDestroy(w) }
	if closable, ok := w.(scrollBarClosable); ok {
		closable.OnClose(func(*mygo.CloseEvent) { st.complete(false) })
	}
	return &ScrollBar{state: st, spec: spec}, nil
}

// SetStatus 供父代理更新准备态/高度进度；只走窗口更新。Close 后或已结束时为 no-op。
func (b *ScrollBar) SetStatus(status string) {
	if b == nil || b.state == nil {
		return
	}
	st := b.state
	if st.done || st.win == nil {
		return
	}
	scrollBarUpdate(st.win, func() { st.status = status })
}

// Close 幂等销毁，不触发完成/取消回调；之后状态更新为 no-op。
func (b *ScrollBar) Close() {
	if b == nil || b.state == nil {
		return
	}
	if b.state.done {
		return
	}
	b.state.done = true
	b.state.teardownWindow()
}

func (s *scrollBarState) teardownWindow() {
	s.teardownOnce.Do(func() {
		if s.teardown != nil {
			s.teardown()
		}
	})
}

// complete 只触发一次：先回调，再 teardown；teardown 不会再回调，避免循环。
func (s *scrollBarState) complete(finish bool) {
	if s.done {
		return
	}
	s.done = true
	fn := s.cancel
	if finish {
		fn = s.finish
	}
	if fn != nil {
		fn()
	}
	s.teardownWindow()
}

func (s *scrollBarState) view(c *ui.Context) {
	ui.Column(c).Fill().Padding(12).Gap(8).Children(func() {
		ui.Text(c, s.title).FontSize(16).Bold()
		ui.Text(c, s.status).FontSize(12)
		ui.Row(c).Gap(8).Children(func() {
			if ui.Button(c, "完成").Clicked() {
				s.complete(true)
			}
			if ui.Button(c, "取消").Clicked() {
				s.complete(false)
			}
		})
	})
}

// scrollBarPlacementValid 是纯几何判定：浮条在 work 内且不与 ROI 相交。
func scrollBarPlacementValid(bar, work, roi image.Rectangle) bool {
	return !bar.Empty() && bar.In(work) && !bar.Overlaps(roi)
}
