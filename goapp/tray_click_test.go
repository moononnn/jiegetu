package main

import (
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

// fakeTrayTimer 是可手动触发的一次性延时器；Stop 后不再触发。
type fakeTrayTimer struct {
	mu      sync.Mutex
	fn      func()
	fired   bool
	stopped bool
}

func (f *fakeTrayTimer) Stop() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fired || f.stopped {
		return false
	}
	f.stopped = true
	return true
}

func (f *fakeTrayTimer) fire() {
	f.mu.Lock()
	if f.stopped || f.fired {
		f.mu.Unlock()
		return
	}
	f.fired = true
	fn := f.fn
	f.mu.Unlock()
	fn()
}

type trayClickHarness struct {
	shell     *webShell
	timers    []*fakeTrayTimer
	delays    []time.Duration
	opened    []string
	events    func() []map[string]any
	now       time.Time
	mainHit   int
	queueMain bool
	queued    []func()
}

// newTrayClickHarness 装一个假定时器/假主线程/假开窗的壳，假时钟从固定时刻起步。
func newTrayClickHarness(t *testing.T) *trayClickHarness {
	t.Helper()
	events := stubDiagFile(t)
	oldSchedule, oldMain, oldOpen, oldNow := trayScheduleIntent, trayIntentOnMain, trayOpenSettings, trayNow
	t.Cleanup(func() {
		trayScheduleIntent, trayIntentOnMain, trayOpenSettings, trayNow = oldSchedule, oldMain, oldOpen, oldNow
	})
	shell, _ := newWebTrayTestShell(t, "F1")
	h := &trayClickHarness{shell: shell, events: events, now: time.Date(2027, 1, 1, 13, 36, 43, 0, time.UTC)}
	trayNow = func() time.Time { return h.now }
	trayScheduleIntent = func(d time.Duration, fn func()) trayTimer {
		ft := &fakeTrayTimer{fn: fn}
		h.timers = append(h.timers, ft)
		h.delays = append(h.delays, d)
		return ft
	}
	trayIntentOnMain = func(fn func()) {
		if h.queueMain {
			h.queued = append(h.queued, fn)
			return
		}
		h.mainHit++
		fn()
	}
	trayOpenSettings = func(s *webShell) {
		if s != h.shell {
			t.Errorf("开设置窗落到别的壳上：%p", s)
		}
		h.opened = append(h.opened, "settings")
	}
	return h
}

func (h *trayClickHarness) lastTimer() *fakeTrayTimer {
	if len(h.timers) == 0 {
		return nil
	}
	return h.timers[len(h.timers)-1]
}

// drainMain 跑完已经排到主线程的回调，模拟主线程消息循环继续跑。
func (h *trayClickHarness) drainMain() {
	for len(h.queued) > 0 {
		fn := h.queued[0]
		h.queued = h.queued[1:]
		h.mainHit++
		fn()
	}
}

func (h *trayClickHarness) eventsNamed(name string) []map[string]any {
	var got []map[string]any
	for _, ev := range h.events() {
		if ev["event"] == name {
			got = append(got, ev)
		}
	}
	return got
}

// 正常左键：先排一个不超过 40ms 的意图，到期才开设置。
func TestTrayLeftClickOpensSettingsAfterShortIntent(t *testing.T) {
	h := newTrayClickHarness(t)
	h.shell.trayLeftClick()
	if len(h.timers) != 1 {
		t.Fatalf("左键应只排一个一次性意图，排了 %d 个", len(h.timers))
	}
	if d := h.delays[0]; d <= 0 || d > 40*time.Millisecond {
		t.Fatalf("意图等待 = %v，应在（0, 40ms]", d)
	}
	if len(h.opened) != 0 {
		t.Fatal("意图到期前不该开设置")
	}
	h.lastTimer().fire()
	if len(h.opened) != 1 || h.mainHit != 1 {
		t.Fatalf("到期后开设置次数 = %d，回主线程 %d 次", len(h.opened), h.mainHit)
	}
	evs := h.eventsNamed("tray-click")
	if len(evs) != 1 || evs[0]["source"] != "left" {
		t.Fatalf("左键诊断 = %v", evs)
	}
	if got := h.eventsNamed("tray-click-blocked"); len(got) != 0 {
		t.Fatalf("正常左键不该有被拦记录：%v", got)
	}
}

// 正常通知点击：与左键同走短意图，来源记 notice。
func TestTrayNoticeClickOpensSettingsAfterShortIntent(t *testing.T) {
	h := newTrayClickHarness(t)
	h.shell.trayNoticeClick()
	if len(h.timers) != 1 || len(h.opened) != 0 {
		t.Fatalf("通知点击应先排意图：timers=%d opened=%d", len(h.timers), len(h.opened))
	}
	h.lastTimer().fire()
	if len(h.opened) != 1 {
		t.Fatalf("通知意图到期后开设置次数 = %d", len(h.opened))
	}
	evs := h.eventsNamed("tray-click")
	if len(evs) != 1 || evs[0]["source"] != "notice" {
		t.Fatalf("通知诊断 = %v", evs)
	}
}

// 左键先到、右键在窗口内到达：右键取消左键意图，只开菜单，不打开设置。
func TestTrayRightClickCancelsPendingLeftIntent(t *testing.T) {
	h := newTrayClickHarness(t)
	h.shell.trayLeftClick()
	timer := h.lastTimer()
	h.now = h.now.Add(10 * time.Millisecond)
	h.shell.trayRightClick()
	timer.fire()
	if len(h.opened) != 0 {
		t.Fatalf("被右键取消的左键不该打开设置：%v", h.opened)
	}
	if len(h.eventsNamed("tray-click")) != 2 {
		t.Fatalf("应记左键与右键两条点击：%v", h.eventsNamed("tray-click"))
	}
	blocked := h.eventsNamed("tray-click-blocked")
	if len(blocked) != 1 || blocked[0]["source"] != "left" || blocked[0]["by"] != "right" {
		t.Fatalf("被拦来源 = %v", blocked)
	}
}

// 通知先到、右键在窗口内到达：同样右键优先，通知意图作废。
func TestTrayRightClickCancelsPendingNoticeIntent(t *testing.T) {
	h := newTrayClickHarness(t)
	h.shell.trayNoticeClick()
	timer := h.lastTimer()
	h.now = h.now.Add(5 * time.Millisecond)
	h.shell.trayRightClick()
	timer.fire()
	if len(h.opened) != 0 {
		t.Fatalf("被右键取消的通知不该打开设置：%v", h.opened)
	}
	blocked := h.eventsNamed("tray-click-blocked")
	if len(blocked) != 1 || blocked[0]["source"] != "notice" || blocked[0]["by"] != "right" {
		t.Fatalf("被拦来源 = %v", blocked)
	}
}

// 右键先到、左键紧跟着来：左键直接被拦，不再排意图。
func TestTrayLeftClickAfterRightWithinWindowBlocked(t *testing.T) {
	h := newTrayClickHarness(t)
	h.shell.trayRightClick()
	h.now = h.now.Add(15 * time.Millisecond)
	h.shell.trayLeftClick()
	if len(h.timers) != 0 || len(h.opened) != 0 {
		t.Fatalf("右键后的左键不该排意图：timers=%d opened=%d", len(h.timers), len(h.opened))
	}
	blocked := h.eventsNamed("tray-click-blocked")
	if len(blocked) != 1 || blocked[0]["source"] != "left" || blocked[0]["by"] != "right" {
		t.Fatalf("被拦来源 = %v", blocked)
	}
}

// 右键先到、通知紧跟着来：同样被拦。
func TestTrayNoticeClickAfterRightWithinWindowBlocked(t *testing.T) {
	h := newTrayClickHarness(t)
	h.shell.trayRightClick()
	h.now = h.now.Add(15 * time.Millisecond)
	h.shell.trayNoticeClick()
	if len(h.timers) != 0 || len(h.opened) != 0 {
		t.Fatalf("右键后的通知不该排意图：timers=%d opened=%d", len(h.timers), len(h.opened))
	}
	blocked := h.eventsNamed("tray-click-blocked")
	if len(blocked) != 1 || blocked[0]["source"] != "notice" || blocked[0]["by"] != "right" {
		t.Fatalf("被拦来源 = %v", blocked)
	}
}

// 过了窗口再左键是正常点击，照常开设置。
func TestTrayLeftClickAfterWindowStillOpens(t *testing.T) {
	h := newTrayClickHarness(t)
	h.shell.trayRightClick()
	h.now = h.now.Add(41 * time.Millisecond)
	h.shell.trayLeftClick()
	if len(h.timers) != 1 {
		t.Fatalf("窗口外的左键应正常排意图，timers=%d", len(h.timers))
	}
	h.lastTimer().fire()
	if len(h.opened) != 1 {
		t.Fatalf("窗口外的左键应打开设置，opened=%v", h.opened)
	}
	if len(h.eventsNamed("tray-click-blocked")) != 0 {
		t.Fatal("窗口外的左键不该记为被拦")
	}
}

// 重复左键只落地一次开设置，不叠多个意图。
func TestTrayLeftClickTwiceKeepsSingleIntent(t *testing.T) {
	h := newTrayClickHarness(t)
	h.shell.trayLeftClick()
	h.shell.trayLeftClick()
	if len(h.timers) != 1 {
		t.Fatalf("连续左键应只留一个意图，timers=%d", len(h.timers))
	}
	h.lastTimer().fire()
	if len(h.opened) != 1 {
		t.Fatalf("连续左键应只开一次设置，opened=%v", h.opened)
	}
}

// 退出中意图到期不开设置窗。
func TestTrayIntentDueRespectsQuitting(t *testing.T) {
	h := newTrayClickHarness(t)
	h.shell.trayLeftClick()
	h.shell.quitting = true
	h.lastTimer().fire()
	if len(h.opened) != 0 {
		t.Fatalf("退出中不该开设置：%v", h.opened)
	}
}

// 托盘接线：左键走可取消意图，右键走右键优先，不直接开窗。
func TestSetupWebTrayWiresGuardedClicks(t *testing.T) {
	h := newTrayClickHarness(t)
	oldNew := newTrayIcon
	defer func() { newTrayIcon = oldNew }()
	var icon *fakeTrayIcon
	newTrayIcon = func(opts mygo.TrayOptions) (trayIcon, error) {
		icon = &fakeTrayIcon{}
		return icon, nil
	}
	if _, err := setupWebTray(h.shell); err != nil {
		t.Fatal(err)
	}
	icon.onLeft()
	if len(h.opened) != 0 || len(h.timers) != 1 {
		t.Fatalf("托盘左键应先排意图：timers=%d opened=%d", len(h.timers), len(h.opened))
	}
	icon.onRight()
	h.lastTimer().fire()
	if len(h.opened) != 0 {
		t.Fatal("左键接右键后右键应优先，不开设置")
	}
	if len(h.eventsNamed("tray-click-blocked")) != 1 {
		t.Fatal("应记一条左键被右键拦下")
	}
}

// 菜单里显式点「设置/帮助」不走托盘混发防串触，右键后照常执行并留诊断。
func TestTrayMenuSettingsAndHelpNotBlocked(t *testing.T) {
	h := newTrayClickHarness(t)
	oldMenu := trayMenuSettings
	t.Cleanup(func() { trayMenuSettings = oldMenu })
	var sections []string
	trayMenuSettings = func(shell *webShell, section string) {
		if shell != h.shell {
			t.Errorf("菜单设置落到别的壳上：%p", shell)
		}
		sections = append(sections, section)
	}
	h.shell.trayRightClick()
	// 右键后菜单开着（测试里用假宿主代表已开的菜单）。
	h.shell.trayMenu = &trayMenuHost{ready: true}
	svc := &trayMenuService{shell: h.shell}
	h.now = h.now.Add(5 * time.Millisecond)
	if _, err := svc.Action("settings"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Action("help"); err != nil {
		t.Fatal(err)
	}
	if len(sections) != 2 || sections[0] != "settings" || sections[1] != "help" {
		t.Fatalf("菜单显式设置/帮助 = %v", sections)
	}
	evs := h.eventsNamed("tray-menu")
	if len(evs) != 2 || evs[0]["action"] != "settings" || evs[1]["action"] != "help" {
		t.Fatalf("菜单诊断 = %v", evs)
	}
	if len(h.timers) != 0 {
		t.Fatalf("菜单显式设置不该排队：timers=%d", len(h.timers))
	}
}

// 单独左键/通知开设置时，已开的快捷菜单要收起。
func TestTrayLeftClickClosesOpenMenuWhenSettingsOpen(t *testing.T) {
	h := newTrayClickHarness(t)
	h.shell.trayMenu = &trayMenuHost{ready: true}
	h.shell.trayLeftClick()
	h.lastTimer().fire()
	if len(h.opened) != 1 {
		t.Fatalf("左键应开设置，opened=%v", h.opened)
	}
	if h.shell.trayMenu != nil {
		t.Fatal("单独左键开设置时应收起已开的快捷菜单")
	}
}

func TestTrayNoticeClickClosesOpenMenuWhenSettingsOpen(t *testing.T) {
	h := newTrayClickHarness(t)
	h.shell.trayMenu = &trayMenuHost{ready: true}
	h.shell.trayNoticeClick()
	h.lastTimer().fire()
	if len(h.opened) != 1 {
		t.Fatalf("通知应开设置，opened=%v", h.opened)
	}
	if h.shell.trayMenu != nil {
		t.Fatal("通知开设置时应收起已开的快捷菜单")
	}
}

// 意图已到期但还在主线程排队时右键先到：右键取消，落地回调复查后不打开设置。
func TestTrayRightClickCancelsIntentQueuedForMain(t *testing.T) {
	h := newTrayClickHarness(t)
	h.queueMain = true
	h.shell.trayLeftClick()
	h.lastTimer().fire()
	if len(h.queued) != 1 {
		t.Fatalf("到期后应有一个待落地回调排队，queued=%d", len(h.queued))
	}
	if !h.shell.trayClicks.pending {
		t.Fatal("排队期间还没落地，pending 不该提前清掉")
	}
	// 右键抢在主线程跑落地回调之前到达。
	h.shell.trayRightClick()
	h.drainMain()
	if len(h.opened) != 0 {
		t.Fatalf("排队期间被右键取消的左键不该开设置：%v", h.opened)
	}
	blocked := h.eventsNamed("tray-click-blocked")
	if len(blocked) != 1 || blocked[0]["source"] != "left" || blocked[0]["by"] != "right" {
		t.Fatalf("被拦来源 = %v", blocked)
	}
}

// 诊断只带来源/动作，不带路径等隐私字段。
func TestTrayClickDiagHasMinimalFields(t *testing.T) {
	h := newTrayClickHarness(t)
	h.shell.trayLeftClick()
	h.shell.trayRightClick()
	h.shell.trayNoticeClick()
	allowed := map[string]map[string]bool{
		"tray-click":         {"source": true},
		"tray-click-blocked": {"source": true, "by": true},
	}
	for _, ev := range h.events() {
		name, _ := ev["event"].(string)
		fields, ok := allowed[name]
		if !ok {
			t.Fatalf("意外的诊断事件：%v", ev)
		}
		for key := range ev {
			if key == "event" || key == "ts" {
				continue
			}
			if !fields[key] {
				t.Fatalf("%s 多了字段 %q：%v", name, key, ev)
			}
		}
	}
}
