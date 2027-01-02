package main

import (
	"errors"
	"image"
	"strings"
	"testing"

	"github.com/egoist/mygo"
)

type videoBarGuardStubs struct {
	outer        image.Rectangle
	boundsErr    error
	protectErr   error
	protectCalls int
}

// stubVideoBarGuard 替换外框读取与 WDA 补保护，测试不碰真实窗口/系统亲和。
func stubVideoBarGuard(t *testing.T, st *videoBarGuardStubs) {
	t.Helper()
	oldOuter, oldProtect, oldHandle := videoBarOuterBounds, videoBarProtect, videoBarWindowHandle
	videoBarOuterBounds = func(*mygo.Window) (image.Rectangle, error) {
		if st.boundsErr != nil {
			return image.Rectangle{}, st.boundsErr
		}
		return st.outer, nil
	}
	videoBarProtect = func(uintptr) error {
		st.protectCalls++
		return st.protectErr
	}
	videoBarWindowHandle = func(*mygo.Window) uintptr { return 0x1234 }
	t.Cleanup(func() {
		videoBarOuterBounds, videoBarProtect, videoBarWindowHandle = oldOuter, oldProtect, oldHandle
	})
}

// assertGuardDiagKeys 只允许策略字段，绝不带位置/尺寸数值。
func assertGuardDiagKeys(t *testing.T, event map[string]any, wantStage, wantPolicy string) {
	t.Helper()
	if event["event"] != "video-bar-guard" {
		t.Fatalf("诊断事件 = %v，想要 video-bar-guard", event["event"])
	}
	if event["stage"] != wantStage || event["policy"] != wantPolicy {
		t.Fatalf("诊断 stage/policy = %v/%v，想要 %s/%s", event["stage"], event["policy"], wantStage, wantPolicy)
	}
	allowed := map[string]bool{"event": true, "stage": true, "policy": true, "result": true, "ts": true}
	for key := range event {
		if !allowed[key] {
			t.Fatalf("诊断带了不该有的字段 %q：%v", key, event)
		}
	}
}

func lastGuardDiag(t *testing.T, readDiag func() []map[string]any) map[string]any {
	t.Helper()
	events := readDiag()
	for i := len(events) - 1; i >= 0; i-- {
		if events[i]["event"] == "video-bar-guard" {
			return events[i]
		}
	}
	t.Fatal("没有 video-bar-guard 诊断")
	return nil
}

// 安全分离判定：只有留足间隙才算；贴边、相交 1px、全屏、空外框都不算。
func TestVideoBarSafelyOutsideROI(t *testing.T) {
	roi := image.Rect(220, 190, 1050, 910)
	cases := []struct {
		name  string
		outer image.Rectangle
		roi   image.Rectangle
		want  bool
	}{
		{"下方留 8px", image.Rect(220, 918, 740, 970), roi, true},
		{"贴边 0px", image.Rect(220, 910, 740, 962), roi, false},
		{"只留 1px", image.Rect(220, 911, 740, 963), roi, false},
		{"留够 2px", image.Rect(220, 912, 740, 964), roi, true},
		{"相交 1px", image.Rect(220, 909, 740, 961), roi, false},
		{"全屏选区里的浮条", image.Rect(710, 980, 1230, 1032), image.Rect(0, 0, 1920, 1040), false},
		{"上方留 8px", image.Rect(220, 130, 740, 182), roi, true},
		{"右侧留 8px", image.Rect(1058, 190, 1578, 242), roi, true},
		{"负坐标安全分离", image.Rect(-792, 100, -272, 152), image.Rect(-1800, 100, -800, 900), true},
		{"负坐标相交", image.Rect(-810, 100, -290, 152), image.Rect(-1800, 100, -800, 900), false},
		{"空外框", image.Rectangle{}, roi, false},
		{"空 ROI", image.Rect(220, 918, 740, 970), image.Rectangle{}, false},
		{"250% 小工作区退回原点压到选区", image.Rect(0, 0, 1300, 130), image.Rect(100, 100, 900, 500), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := videoBarSafelyOutsideROI(c.outer, c.roi); got != c.want {
				t.Fatalf("safelyOutside(%v, %v) = %v，想要 %v", c.outer, c.roi, got, c.want)
			}
		})
	}
}

// 开录前：只有确认安全分离才不设 WDA；位置不明、相交、全屏都保留原 exclude 校验。
func TestPrepareVideoBarGuard(t *testing.T) {
	t.Run("安全分离不设 WDA", func(t *testing.T) {
		readDiag := stubDiagFile(t)
		st := &videoBarGuardStubs{outer: image.Rect(220, 918, 740, 970)}
		stubVideoBarGuard(t, st)
		session := &videoSession{mode: "starting", rect: frameRect{X: 220, Y: 190, Width: 830, Height: 720}}
		shell := &webShell{}
		if err := shell.prepareVideoBarGuard(session, &mygo.Window{}); err != nil {
			t.Fatalf("安全分离不该报错：%v", err)
		}
		if st.protectCalls != 0 {
			t.Fatalf("安全分离时不该设 WDA，调用 %d 次", st.protectCalls)
		}
		if session.barProtected {
			t.Fatal("没设 WDA 不该标记已保护")
		}
		assertGuardDiagKeys(t, lastGuardDiag(t, readDiag), "start", "outside-roi")
	})

	t.Run("相交保留原 WDA 校验", func(t *testing.T) {
		readDiag := stubDiagFile(t)
		st := &videoBarGuardStubs{outer: image.Rect(220, 910, 740, 962)} // 贴边
		stubVideoBarGuard(t, st)
		session := &videoSession{mode: "starting", rect: frameRect{X: 220, Y: 190, Width: 830, Height: 720}}
		shell := &webShell{}
		if err := shell.prepareVideoBarGuard(session, &mygo.Window{}); err != nil {
			t.Fatalf("补 WDA 成功应放行：%v", err)
		}
		if st.protectCalls != 1 || !session.barProtected {
			t.Fatalf("应设一次 WDA 并标记，calls=%d protected=%v", st.protectCalls, session.barProtected)
		}
		event := lastGuardDiag(t, readDiag)
		assertGuardDiagKeys(t, event, "start", "overlap")
		if event["result"] != "protected" {
			t.Fatalf("诊断 result = %v，想要 protected", event["result"])
		}
	})

	t.Run("位置不明保留原 WDA 校验", func(t *testing.T) {
		readDiag := stubDiagFile(t)
		st := &videoBarGuardStubs{boundsErr: errors.New("读不到外框")}
		stubVideoBarGuard(t, st)
		session := &videoSession{mode: "starting", rect: frameRect{X: 0, Y: 0, Width: 400, Height: 300}}
		shell := &webShell{}
		if err := shell.prepareVideoBarGuard(session, &mygo.Window{}); err != nil {
			t.Fatalf("补 WDA 成功应放行：%v", err)
		}
		if st.protectCalls != 1 || !session.barProtected {
			t.Fatalf("位置不明应退回 WDA，calls=%d protected=%v", st.protectCalls, session.barProtected)
		}
		assertGuardDiagKeys(t, lastGuardDiag(t, readDiag), "start", "unknown")
	})

	t.Run("全屏无空间保留原 WDA 校验", func(t *testing.T) {
		st := &videoBarGuardStubs{outer: image.Rect(710, 980, 1230, 1032)}
		stubVideoBarGuard(t, st)
		session := &videoSession{mode: "starting", rect: frameRect{X: 0, Y: 0, Width: 1920, Height: 1040}}
		shell := &webShell{}
		if err := shell.prepareVideoBarGuard(session, &mygo.Window{}); err != nil {
			t.Fatalf("全屏时应补 WDA 成功：%v", err)
		}
		if st.protectCalls != 1 || !session.barProtected {
			t.Fatalf("全屏应设 WDA，calls=%d protected=%v", st.protectCalls, session.barProtected)
		}
	})

	t.Run("250% 小工作区压到选区保留原 WDA", func(t *testing.T) {
		st := &videoBarGuardStubs{outer: image.Rect(0, 0, 1300, 130)}
		stubVideoBarGuard(t, st)
		session := &videoSession{mode: "starting", rect: frameRect{X: 100, Y: 100, Width: 800, Height: 400}}
		shell := &webShell{}
		if err := shell.prepareVideoBarGuard(session, &mygo.Window{}); err != nil {
			t.Fatalf("250%% 应补 WDA 成功：%v", err)
		}
		if st.protectCalls != 1 || !session.barProtected {
			t.Fatalf("250%% 应设 WDA，calls=%d protected=%v", st.protectCalls, session.barProtected)
		}
	})

	t.Run("负坐标如实按几何判定", func(t *testing.T) {
		st := &videoBarGuardStubs{outer: image.Rect(-792, 100, -272, 152)}
		stubVideoBarGuard(t, st)
		session := &videoSession{mode: "starting", rect: frameRect{X: -1800, Y: 100, Width: 1000, Height: 800}}
		shell := &webShell{}
		if err := shell.prepareVideoBarGuard(session, &mygo.Window{}); err != nil {
			t.Fatalf("负坐标安全分离不该报错：%v", err)
		}
		if st.protectCalls != 0 {
			t.Fatalf("负坐标安全分离不该设 WDA，calls=%d", st.protectCalls)
		}
	})

	t.Run("补 WDA 失败不开录", func(t *testing.T) {
		readDiag := stubDiagFile(t)
		st := &videoBarGuardStubs{outer: image.Rect(220, 910, 740, 962), protectErr: errors.New("wda set failed")}
		stubVideoBarGuard(t, st)
		session := &videoSession{mode: "starting", rect: frameRect{X: 220, Y: 190, Width: 830, Height: 720}}
		shell := &webShell{}
		err := shell.prepareVideoBarGuard(session, &mygo.Window{})
		if err == nil || !errors.Is(err, errVideoBarGuard) {
			t.Fatalf("校验失败应返回原错误，得到 %v", err)
		}
		if st.protectCalls != 1 || session.barProtected {
			t.Fatalf("失败后不该标记已保护，calls=%d protected=%v", st.protectCalls, session.barProtected)
		}
		event := lastGuardDiag(t, readDiag)
		assertGuardDiagKeys(t, event, "start", "overlap")
		if event["result"] != "protect-failed" {
			t.Fatalf("诊断 result = %v，想要 protect-failed", event["result"])
		}
	})

	t.Run("没有浮条窗不开录", func(t *testing.T) {
		st := &videoBarGuardStubs{outer: image.Rect(220, 918, 740, 970)}
		stubVideoBarGuard(t, st)
		session := &videoSession{mode: "starting", rect: frameRect{X: 220, Y: 190, Width: 830, Height: 720}}
		shell := &webShell{}
		err := shell.prepareVideoBarGuard(session, nil)
		if err == nil || !errors.Is(err, errVideoBarGuard) {
			t.Fatalf("没有浮条窗应报原错误，得到 %v", err)
		}
		if st.protectCalls != 0 {
			t.Fatal("没有窗时不该尝试 WDA")
		}
	})
}

// 录起来后被系统移位/缩放：安全就只记策略；不安全单向补 WDA；补不上就安全停止。
func TestRecheckVideoBarGuardOnShift(t *testing.T) {
	t.Run("移到安全位置不保护", func(t *testing.T) {
		readDiag := stubDiagFile(t)
		st := &videoBarGuardStubs{outer: image.Rect(220, 918, 740, 970)}
		stubVideoBarGuard(t, st)
		session := &videoSession{mode: "recording", indicatorWin: &mygo.Window{}, rect: frameRect{X: 220, Y: 190, Width: 830, Height: 720}}
		shell := &webShell{video: session}
		shell.recheckVideoBarGuard(session)
		if st.protectCalls != 0 || session.barProtected || session.mode != "recording" {
			t.Fatalf("安全位置不该保护/停止，calls=%d protected=%v mode=%q", st.protectCalls, session.barProtected, session.mode)
		}
		assertGuardDiagKeys(t, lastGuardDiag(t, readDiag), "shift", "outside-roi")
	})

	t.Run("移进 ROI 单向补保护且之后不重复", func(t *testing.T) {
		readDiag := stubDiagFile(t)
		st := &videoBarGuardStubs{outer: image.Rect(220, 500, 740, 552)} // 压进 ROI
		stubVideoBarGuard(t, st)
		session := &videoSession{mode: "recording", indicatorWin: &mygo.Window{}, rect: frameRect{X: 220, Y: 190, Width: 830, Height: 720}}
		shell := &webShell{video: session}
		shell.recheckVideoBarGuard(session)
		if st.protectCalls != 1 || !session.barProtected {
			t.Fatalf("移进 ROI 应补一次 WDA，calls=%d protected=%v", st.protectCalls, session.barProtected)
		}
		if session.mode != "recording" || shell.video != session {
			t.Fatalf("补保护成功不该停止录制，mode=%q", session.mode)
		}
		event := lastGuardDiag(t, readDiag)
		assertGuardDiagKeys(t, event, "shift", "overlap")
		if event["result"] != "protected" {
			t.Fatalf("诊断 result = %v，想要 protected", event["result"])
		}
		// 再移出去、再移回来：已单向补过，不撤也不重复设。
		st.outer = image.Rect(220, 918, 740, 970)
		shell.recheckVideoBarGuard(session)
		st.outer = image.Rect(220, 500, 740, 552)
		shell.recheckVideoBarGuard(session)
		if st.protectCalls != 1 || !session.barProtected || session.mode != "recording" {
			t.Fatalf("保护应单向不重复，calls=%d protected=%v mode=%q", st.protectCalls, session.barProtected, session.mode)
		}
	})

	t.Run("暂停中移进 ROI 也补保护", func(t *testing.T) {
		st := &videoBarGuardStubs{outer: image.Rect(220, 500, 740, 552)}
		stubVideoBarGuard(t, st)
		session := &videoSession{mode: "paused", indicatorWin: &mygo.Window{}, rect: frameRect{X: 220, Y: 190, Width: 830, Height: 720}}
		shell := &webShell{video: session}
		shell.recheckVideoBarGuard(session)
		if st.protectCalls != 1 || !session.barProtected || session.mode != "paused" {
			t.Fatalf("暂停中移进 ROI 应补保护但不停止，calls=%d protected=%v mode=%q", st.protectCalls, session.barProtected, session.mode)
		}
	})

	t.Run("读数不明也补保护", func(t *testing.T) {
		st := &videoBarGuardStubs{boundsErr: errors.New("gone")}
		stubVideoBarGuard(t, st)
		session := &videoSession{mode: "recording", indicatorWin: &mygo.Window{}, rect: frameRect{X: 220, Y: 190, Width: 830, Height: 720}}
		shell := &webShell{video: session}
		shell.recheckVideoBarGuard(session)
		if st.protectCalls != 1 || !session.barProtected || session.mode != "recording" {
			t.Fatalf("读数不明应补 WDA，calls=%d protected=%v mode=%q", st.protectCalls, session.barProtected, session.mode)
		}
	})

	t.Run("补保护失败安全停止录制", func(t *testing.T) {
		readDiag := stubDiagFile(t)
		st := &videoBarGuardStubs{outer: image.Rect(220, 500, 740, 552), protectErr: errors.New("wda denied")}
		stubVideoBarGuard(t, st)
		session := &videoSession{mode: "recording", indicatorWin: &mygo.Window{}, rect: frameRect{X: 220, Y: 190, Width: 830, Height: 720}}
		shell := &webShell{video: session}
		shell.recheckVideoBarGuard(session)
		if st.protectCalls != 1 {
			t.Fatalf("应尝试一次补保护，calls=%d", st.protectCalls)
		}
		if session.mode != "saving" {
			t.Fatalf("补保护失败应走原 stop 安全收尾，mode=%q 想要 saving", session.mode)
		}
		if shell.video != session {
			t.Fatal("安全停止不该丢掉会话/退出")
		}
		event := lastGuardDiag(t, readDiag)
		assertGuardDiagKeys(t, event, "shift", "overlap")
		if event["result"] != "protect-failed" {
			t.Fatalf("诊断 result = %v，想要 protect-failed", event["result"])
		}
	})

	t.Run("准备阶段补保护失败按失败收起", func(t *testing.T) {
		st := &videoBarGuardStubs{outer: image.Rect(220, 500, 740, 552), protectErr: errors.New("wda denied")}
		stubVideoBarGuard(t, st)
		session := &videoSession{mode: "starting", indicatorWin: &mygo.Window{}, rect: frameRect{X: 220, Y: 190, Width: 830, Height: 720}}
		shell := &webShell{video: session}
		shell.recheckVideoBarGuard(session)
		if session.mode != "failed" {
			t.Fatalf("准备阶段补保护失败应收成 failed，mode=%q", session.mode)
		}
		if st.protectCalls != 1 {
			t.Fatalf("应尝试一次补保护，calls=%d", st.protectCalls)
		}
	})

	t.Run("编辑交接后移位不再插手", func(t *testing.T) {
		st := &videoBarGuardStubs{outer: image.Rect(220, 500, 740, 552), protectErr: errors.New("wda denied")}
		stubVideoBarGuard(t, st)
		session := &videoSession{mode: "editing", indicatorWin: &mygo.Window{}, rect: frameRect{X: 220, Y: 190, Width: 830, Height: 720}}
		shell := &webShell{video: nil}
		shell.recheckVideoBarGuard(session)
		if st.protectCalls != 0 || session.mode != "editing" {
			t.Fatalf("编辑交接后不该补保护/停止，calls=%d mode=%q", st.protectCalls, session.mode)
		}
	})

	t.Run("收尾与未保存阶段不再核验", func(t *testing.T) {
		for _, mode := range []string{"saving", "unsaved", "failed"} {
			st := &videoBarGuardStubs{outer: image.Rect(220, 500, 740, 552), protectErr: errors.New("wda denied")}
			stubVideoBarGuard(t, st)
			session := &videoSession{mode: mode, indicatorWin: &mygo.Window{}, rect: frameRect{X: 220, Y: 190, Width: 830, Height: 720}}
			shell := &webShell{video: session}
			shell.recheckVideoBarGuard(session)
			if st.protectCalls != 0 || session.mode != mode || session.barProtected {
				t.Fatalf("%s 阶段不该再保护/停止，calls=%d mode=%q", mode, st.protectCalls, session.mode)
			}
		}
	})
}

// 固定非拖拽：浮条窗禁移动/缩放/最大化/最小化/全屏，关阴影；原尺寸与内容尺寸不变。
func TestVideoIndicatorWindowOptionsFixedNonDraggable(t *testing.T) {
	opts := videoIndicatorWindowOptions(12, 34)
	if opts.Width != videoBarWidth || opts.Height != videoBarHeight || opts.X != 12 || opts.Y != 34 {
		t.Fatalf("浮条尺寸/位置被改：%+v", opts)
	}
	if !opts.DisableMove || !opts.DisableResize || !opts.DisableMaximize {
		t.Fatalf("浮条应禁移动/缩放/最大化：%+v", opts)
	}
	if !opts.DisableMinimize || !opts.DisableFullScreen {
		t.Fatalf("固定窗也不该被最小化/全屏：%+v", opts)
	}
	if !opts.DisableShadow {
		t.Fatal("浮条应关系统阴影，视觉像素不出 GetWindowRect")
	}
	if !opts.Frameless || !opts.AlwaysOnTop || !opts.SkipTaskbar || !opts.UseContentSize {
		t.Fatalf("浮条原窗型被改：%+v", opts)
	}
	if opts.URL != "/renderer/video-indicator.html" {
		t.Fatalf("浮条页地址 = %q", opts.URL)
	}
}

type fakeVideoBarWatcher struct {
	moves, resizes   int
	moveFn, resizeFn func()
}

func (f *fakeVideoBarWatcher) OnMove(fn func()) func() {
	f.moves++
	f.moveFn = fn
	return func() { f.moveFn = nil }
}

func (f *fakeVideoBarWatcher) OnResize(fn func()) func() {
	f.resizes++
	f.resizeFn = fn
	return func() { f.resizeFn = nil }
}

// 挂移位与缩放两类事件（事件驱动，不轮询），解绑函数可摘掉。
func TestWatchVideoBarShiftRegistersMoveAndResize(t *testing.T) {
	fake := &fakeVideoBarWatcher{}
	calls := 0
	offs := watchVideoBarShift(fake, func() { calls++ })
	if fake.moves != 1 || fake.resizes != 1 || len(offs) != 2 {
		t.Fatalf("应各挂一次 move/resize，moves=%d resizes=%d offs=%d", fake.moves, fake.resizes, len(offs))
	}
	if fake.moveFn == nil || fake.resizeFn == nil {
		t.Fatal("回调没挂上")
	}
	fake.moveFn()
	fake.resizeFn()
	if calls != 2 {
		t.Fatalf("回调次数 = %d，想要 2", calls)
	}
	for _, off := range offs {
		off()
	}
	if fake.moveFn != nil || fake.resizeFn != nil {
		t.Fatal("解绑没摘掉监听")
	}
}

func TestUnwatchVideoBarBoundsRunsOffsAndClears(t *testing.T) {
	session := &videoSession{}
	calls := 0
	session.barWatchOff = []func(){func() { calls++ }, nil, func() { calls++ }}
	shell := &webShell{}
	shell.unwatchVideoBarBounds(session)
	if calls != 2 {
		t.Fatalf("解绑调用次数 = %d，想要 2", calls)
	}
	if session.barWatchOff != nil {
		t.Fatal("解绑列表应清空")
	}
	shell.unwatchVideoBarBounds(session) // 重复调用安全
}

// 没有可读窗口时不假装知道位置：返回错误，交给原 WDA 校验兜底。
func TestReadVideoBarOuterBoundsRejectsUnknownWindow(t *testing.T) {
	if _, err := readVideoBarOuterBounds(nil); err == nil {
		t.Fatal("nil 窗口应报错")
	}
	oldHandle := videoBarWindowHandle
	videoBarWindowHandle = func(*mygo.Window) uintptr { return 0 }
	t.Cleanup(func() { videoBarWindowHandle = oldHandle })
	if _, err := readVideoBarOuterBounds(&mygo.Window{}); err == nil {
		t.Fatal("没有句柄的窗口应报错")
	}
}

// 诊断只记策略原因，绝不带位置、尺寸或原始几何。
func TestVideoBarGuardDiagHasNoPositions(t *testing.T) {
	readDiag := stubDiagFile(t)
	st := &videoBarGuardStubs{outer: image.Rect(220, 500, 740, 552)}
	stubVideoBarGuard(t, st)
	session := &videoSession{mode: "recording", indicatorWin: &mygo.Window{}, rect: frameRect{X: 220, Y: 190, Width: 830, Height: 720}}
	shell := &webShell{video: session}
	shell.recheckVideoBarGuard(session)
	event := lastGuardDiag(t, readDiag)
	raw := strings.Join(keysOf(event), ",")
	for _, banned := range []string{"x", "y", "rect", "roi", "outer", "bounds", "width", "height"} {
		if strings.Contains(","+raw+",", ","+banned+",") {
			t.Fatalf("诊断含敏感位置字段 %q：%v", banned, event)
		}
	}
}

func keysOf(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
