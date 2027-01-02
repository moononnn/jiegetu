package main

import (
	_ "embed"
	"strings"
	"time"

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
	icon.OnClick(func() { shell.trayLeftClick() })
	icon.OnRightClick(func() { shell.trayRightClick() })
	return ctl, nil
}

// 托盘一次点击混发的防串触：同一次点击里若短时间混进右键与左键/通知点击
// （任一顺序），右键优先——右键立刻开关快捷菜单，左键和通知只排一个可取消的
// 短暂开设置意图，右键在它落地前到达就把它作废。只用一个一次性定时器（一帧到
// 40ms 内），没有常驻轮询，正常单击左键照旧开设置。

// trayClickWindow 是混发合并窗口，也是左键/通知意图的等待上限。
const trayClickWindow = 40 * time.Millisecond

// trayTimer 是一次性延时器；测试换成可手动触发的假定时器。
type trayTimer interface{ Stop() bool }

// 托盘意图的延时、回主线程与落地入口；测试分别替换，免得真等 40ms 或真开窗。
var (
	trayScheduleIntent = func(d time.Duration, fn func()) trayTimer { return time.AfterFunc(d, fn) }
	trayIntentOnMain   = mygo.RunOnMain
	trayOpenSettings   = func(s *webShell) { _ = s.openSettingsWindow("settings") }
	trayNow            = time.Now
)

// trayClickGuard 记托盘点击的短暂意图；只由主线程碰：托盘回调与通知点击都在
// 主线程，到期回调只负责把落地判断交回主线程。
type trayClickGuard struct {
	seq     uint64
	pending bool
	source  string
	timer   trayTimer
	rightAt time.Time
}

// trayLeftClick 是托盘左键：不立刻开设置，先排一个可被右键取消的意图。
func (s *webShell) trayLeftClick() { s.traySettingsIntent("left") }

// trayNoticeClick 是通知点击：与左键同类，也走可取消意图，右键优先。
func (s *webShell) trayNoticeClick() { s.traySettingsIntent("notice") }

func (s *webShell) traySettingsIntent(source string) {
	g := &s.trayClicks
	if !g.rightAt.IsZero() && trayNow().Sub(g.rightAt) < trayClickWindow {
		diag.Record("tray-click-blocked", map[string]any{"source": source, "by": "right"})
		return
	}
	if g.pending {
		return
	}
	g.seq++
	seq := g.seq
	g.pending, g.source = true, source
	g.timer = trayScheduleIntent(trayClickWindow, func() { s.trayIntentDue(seq) })
	diag.Record("tray-click", map[string]any{"source": source})
}

// trayIntentDue 由延时器在别的线程回调：只把落地判断交回主线程。
// 到期到主线程真正执行之间若右键先到，回调内复查 pending/seq 就能取消掉。
func (s *webShell) trayIntentDue(seq uint64) {
	trayIntentOnMain(func() { s.trayIntentLanded(seq) })
}

// trayIntentLanded 在主线程落地：没被右键作废才收起已开的快捷菜单并开设置。
func (s *webShell) trayIntentLanded(seq uint64) {
	g := &s.trayClicks
	if !g.pending || g.seq != seq {
		return
	}
	g.pending, g.timer, g.source = false, nil, ""
	if s.quitting {
		return
	}
	// MyGo 的 Flyout 在指针落回托盘图标时不自动收，单独左键/通知开设置时手动收起。
	s.closeTrayMenu()
	trayOpenSettings(s)
}

// trayRightClick 是托盘右键：取消还没落地的左键/通知意图，立刻开关快捷菜单。
func (s *webShell) trayRightClick() {
	g := &s.trayClicks
	g.rightAt = trayNow()
	cancelled := ""
	if g.pending {
		cancelled = g.source
		g.seq++
		if g.timer != nil {
			g.timer.Stop()
		}
		g.pending, g.timer, g.source = false, nil, ""
	}
	diag.Record("tray-click", map[string]any{"source": "right"})
	if cancelled != "" {
		diag.Record("tray-click-blocked", map[string]any{"source": cancelled, "by": "right"})
	}
	s.toggleTrayMenu()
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
