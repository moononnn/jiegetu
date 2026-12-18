package main

import (
	_ "embed"
	"strings"

	"github.com/egoist/mygo"
)

// 产品壳托盘：左键打开设置，右键弹原版自绘快捷菜单。与原版一样，关掉设置窗只隐藏。

const (
	// webTrayToolTipBase 是提示里不随热键变的两段：左键与右键各做什么。
	webTrayToolTipBase = "截个图 · 左键设置 · 右键快捷菜单"
	// webTrayQuitToolTip 对齐原版退出时的提示：退出路上不再报快捷键。
	webTrayQuitToolTip = "截个图 · 正在保存后台记录并退出…"
)

// trayToolTipFor 拼托盘悬停提示，形状对齐原版 main/index.cjs：
// 「截个图 · 左键设置 · 右键快捷菜单 · <键> 截图」。没有键时只留前两段，
// 不编一个用不了的快捷键。
func trayToolTipFor(hotkey string) string {
	label := strings.TrimSpace(acceleratorLabel(hotkey))
	if label == "" {
		return webTrayToolTipBase
	}
	return webTrayToolTipBase + " · " + label + " 截图"
}

// trayIconPNG 是 assets/tray-scroll.png 缩到 32×32 的纸卷图标，与原版托盘同一张。
//
//go:embed assets/tray-scroll-32.png
var trayIconPNG []byte

func setupWebTray(shell *webShell) (*trayController, error) {
	icon, err := newTrayIcon(mygo.TrayOptions{ID: "jiegetu-go", ToolTip: trayToolTipFor(shell.trayCurrentHotkey()), Icon: trayIconPNG})
	if err != nil {
		return nil, err
	}
	ctl := &trayController{icon: icon}
	// 快捷菜单要按这块真实图标锚定位置，所以留住它的具体类型。
	if native, ok := icon.(*mygo.Tray); ok {
		shell.trayNative = native
		// 改键、退出时只认这条真实的写入口；假图标（测试）拿不到就留空。
		shell.trayTip = native.SetToolTip
	}
	icon.OnClick(func() { shell.openSettingsWindow("settings") })
	icon.OnRightClick(func() { shell.toggleTrayMenu() })
	return ctl, nil
}

// trayCurrentHotkey 是当前实际在用的截图键：注册着就用注册的那颗，
// 没注册上（或改键暂停中）退回设置里写的，与原版 currentHotkey 同口径。
func (s *webShell) trayCurrentHotkey() string {
	if s.hk != nil {
		return s.hk.acc
	}
	if s.profile != nil {
		return s.profile.state.Hotkey
	}
	return ""
}

// setTrayToolTipText 只写悬停提示；没有托盘就什么都不做。
func (s *webShell) setTrayToolTipText(tip string) {
	if s.trayTip == nil {
		return
	}
	s.trayTip(tip)
}

// refreshTrayToolTip 按当前截图键重写提示：启动、改键成功与失败后都走这里，
// 改键失败时仍写回还生效的那颗键，不把没抢到的键写上去。
func (s *webShell) refreshTrayToolTip() {
	s.setTrayToolTipText(trayToolTipFor(s.trayCurrentHotkey()))
}
