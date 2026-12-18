package main

import (
	"github.com/egoist/mygo"
)

const (
	trayIconID   = "jiegetu-go-preview"
	trayToolTip  = "截个图 Go 试验版"
	trayMenuOpen = "打开预览"
	trayMenuQuit = "退出"
)

// 纯策略：UI 状态机测试直接覆盖这些判定，不创建系统托盘。
func trayBusyBlocks(busy, cancelSet bool) bool { return busy && !cancelSet }

func trayQuitBlocked(overlayActive, savingDefault, busy, cancelSet bool) bool {
	return overlayActive || savingDefault || trayBusyBlocks(busy, cancelSet)
}

func trayMayRestore(overlayActive, busy, closing bool) bool {
	return !overlayActive && !busy && !closing
}

// trayIcon 是 *mygo.Tray 的最小接口；生产用真托盘，测试注入假图标。
type trayIcon interface {
	OnClick(fn func()) func()
	OnRightClick(fn func()) func()
	Destroy()
}

var (
	newTrayIcon = func(opts mygo.TrayOptions) (trayIcon, error) {
		tray, err := mygo.NewTray(opts)
		if err != nil {
			return nil, err
		}
		return tray, nil
	}
	popupTrayMenu  = func(menu *mygo.Menu) { menu.Popup(nil) }
	requestAppQuit = func() { mygo.App.Quit() }
)

type trayController struct {
	icon trayIcon
	menu *mygo.Menu
}

// setupTray 仅在显式 -tray 时调用；未启用连 newTrayIcon 都不会执行。
func setupTray(a *app, enabled bool) (*trayController, error) {
	if !enabled {
		return nil, nil
	}
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{ID: "tray-open", Label: trayMenuOpen, Click: func(*mygo.MenuItem, *mygo.Window) {
			a.restorePreviewFromTray()
		}},
		{ID: "tray-quit", Label: trayMenuQuit, Click: func(*mygo.MenuItem, *mygo.Window) {
			a.requestQuitFromTray()
		}},
	})
	icon, err := newTrayIcon(mygo.TrayOptions{ID: trayIconID, ToolTip: trayToolTip})
	if err != nil {
		return nil, err
	}
	ctl := &trayController{icon: icon, menu: menu}
	icon.OnClick(func() { a.restorePreviewFromTray() })
	icon.OnRightClick(func() { popupTrayMenu(menu) })
	return ctl, nil
}

func (c *trayController) Destroy() {
	if c == nil || c.icon == nil {
		return
	}
	icon := c.icon
	c.icon = nil
	icon.Destroy()
}

// beginOverlay 记录屏上框选进行中，返回的函数必须在这条出口路径上调用。
func (a *app) beginOverlay() func() {
	a.overlayActive = true
	return func() { a.overlayActive = false }
}

// beforeQuit 在 App.Quit 的退出序列开头统一把关；被拒绝时清掉序列标记，
// 让后续点窗口关闭仍可走托盘隐藏而不是永久卡在退出态。
func (a *app) beforeQuit(e *mygo.QuitEvent) {
	a.quitSequence = true
	if !e.SessionEnding && trayQuitBlocked(a.overlayActive, a.savingDefault, a.busy, a.cancel != nil) {
		e.PreventDefault()
		a.quitSequence = false
		return
	}
	a.closing = true
	if a.cancel != nil {
		a.cancel()
		<-a.done
	}
}

// windowClose 只在没有退出序列运行时决定「隐藏还是关窗」；
// 托盘就绪才隐藏，忙碌输出期间一律保持窗口可见。
func (a *app) windowClose(e *mygo.CloseEvent) {
	if a.quitSequence {
		return
	}
	if trayBusyBlocks(a.busy, a.cancel != nil) {
		e.PreventDefault()
		return
	}
	if a.tray != nil {
		e.PreventDefault()
		if a.hidePreview != nil {
			a.hidePreview()
		}
		return
	}
	a.closing = true
	if a.cancel != nil {
		a.cancel()
	}
}

// restorePreviewFromTray 供左键与菜单「打开预览」共用：取帧、屏上框选或
// 退出中都不把预览重新显示，避免把预览带进画面或重入采集。
func (a *app) restorePreviewFromTray() {
	if a.tray == nil {
		return
	}
	if !trayMayRestore(a.overlayActive, a.busy, a.closing) {
		a.status = "正在取帧或输出，暂不显示预览"
		return
	}
	if a.showPreview != nil {
		a.showPreview()
	}
}

// requestQuitFromTray 明确经 App.Quit；有未完成的有副作用输出时拒绝。
func (a *app) requestQuitFromTray() {
	if trayQuitBlocked(a.overlayActive, a.savingDefault, a.busy, a.cancel != nil) {
		a.status = "正在框选或输出，暂不能退出"
		return
	}
	requestAppQuit()
}
