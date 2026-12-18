package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestNestedEscapeClosesOnlyLoadingChild(t *testing.T) {
	stubNestedEscapeSend(t)
	stubNestedEscapeRunOnMain(t)
	s, root, _ := newTestShell(t, false)
	parent := &fakeClipWindow{shown: true}
	stubNestedEscapeCaller(t, func(context.Context) captureWindow { return parent })
	s.layers.preparing = true
	if err := s.suspendCapture(parent); err != nil {
		t.Fatal(err)
	}
	disarm, canceled := s.armNestedEscape(parent)
	child := &webSelectionSession{disarmEscape: disarm, escapeCanceled: canceled, readyTimer: time.NewTimer(time.Minute)}
	s.sel, s.layers.preparing = child, false
	token := activeNestedEscapeToken(s)
	svc := &nestedEscapeService{shell: s}
	if !svc.Cancel(context.Background(), token) || !child.closed || s.sel != root || root.closed || !parent.focused {
		t.Fatal("Escape did not restore the original selection")
	}
	if svc.Cancel(context.Background(), token) || s.sel != root {
		t.Fatal("stale cancellation affected parent")
	}
}

// stubNestedEscapeSend 换掉信号投递，记下装了哪几条；测完恢复。
// 真正的投递要真窗口才谈得上，这里只核对「什么时候装、什么时候摘、装的是哪一次」。
func stubNestedEscapeSend(t *testing.T) *[]nestedEscapeSignal {
	t.Helper()
	var sent []nestedEscapeSignal
	previous := nestedEscapeSend
	nestedEscapeSend = func(parent captureWindow, signal nestedEscapeSignal) {
		sent = append(sent, signal)
	}
	t.Cleanup(func() { nestedEscapeSend = previous })
	return &sent
}

// stubNestedEscapeCaller 换掉来源识别。
func stubNestedEscapeCaller(t *testing.T, fn func(context.Context) captureWindow) {
	t.Helper()
	previous := nestedEscapeCallerWindow
	nestedEscapeCallerWindow = fn
	t.Cleanup(func() { nestedEscapeCallerWindow = previous })
}

// stubNestedEscapeRunOnMain 让「回主线程复核」在测试里同步跑。
func stubNestedEscapeRunOnMain(t *testing.T) {
	t.Helper()
	previous := nestedEscapeRunOnMain
	nestedEscapeRunOnMain = func(fn func()) { fn() }
	t.Cleanup(func() { nestedEscapeRunOnMain = previous })
}

// activeNestedEscapeToken 读当前挂起的 token。
func activeNestedEscapeToken(s *webShell) string {
	s.nestedEscape.mu.Lock()
	defer s.nestedEscape.mu.Unlock()
	return s.nestedEscape.token
}

// newNestedEscapeRig 造一个「父层已经压进栈、子层还在加载」的壳。
func newNestedEscapeRig(t *testing.T) (*webShell, *fakeClipWindow) {
	t.Helper()
	s, _, _ := newTestShell(t, false)
	s.sel = nil // 准备期：子层会话还没接上来，父层挂在栈顶
	parent := &fakeClipWindow{shown: true}
	s.layers.parents = []captureParent{{visible: parent}}
	return s, parent
}

// TestNestedEscapePreloadEmbedded 确认通用预载真的编进来了：钩子名与订阅的信号名对得上。
func TestNestedEscapePreloadEmbedded(t *testing.T) {
	for _, want := range []string{"__jiegeNestedEscape", "nested-escape:signal", "nestedEscape.Cancel", "arm(seq, token)", "disarm(seq, token)"} {
		if !strings.Contains(nestedEscapePreload, want) {
			t.Fatalf("预载脚本缺 %q", want)
		}
	}
	if nestedEscapeSignalEvent.Name() != "nested-escape:signal" {
		t.Fatalf("事件名 %q 与预载订阅的不一致", nestedEscapeSignalEvent.Name())
	}
}

// TestNestedEscapeCancelOnlyFromTopVisibleParent 只有当前最顶挂起父自己的页面、
// 它此刻还亮着、token 对得上时才认；认得之后重发拒收，Ready（disarm）之后一律拒收。
func TestNestedEscapeCancelOnlyFromTopVisibleParent(t *testing.T) {
	sent := stubNestedEscapeSend(t)
	stubNestedEscapeRunOnMain(t)
	s, parent := newNestedEscapeRig(t)
	stranger := &fakeClipWindow{shown: true}
	caller := parent
	stubNestedEscapeCaller(t, func(context.Context) captureWindow { return caller })

	disarm, canceled := s.armNestedEscape(parent)
	if canceled() {
		t.Fatal("刚挂起就报已取消")
	}
	token := activeNestedEscapeToken(s)
	if token == "" {
		t.Fatal("挂起没有 token")
	}
	if len(*sent) != 1 || (*sent)[0].Stage != "arm" || (*sent)[0].Token != token || (*sent)[0].Seq == 0 {
		t.Fatalf("挂起没有把 arm 信号交给父页：%+v", *sent)
	}

	svc := &nestedEscapeService{shell: s}
	ctx := context.Background()

	if svc.Cancel(ctx, "") || svc.Cancel(ctx, token+"x") {
		t.Fatal("token 不对也认了取消")
	}
	caller = stranger
	if svc.Cancel(ctx, token) {
		t.Fatal("别的窗能取消这次叠加")
	}
	caller = parent
	parent.hidden = true
	if svc.Cancel(ctx, token) {
		t.Fatal("父页已经看不见还能取消")
	}
	parent.hidden = false

	if !svc.Cancel(ctx, token) {
		t.Fatal("父页自己的取消没被接受")
	}
	if !canceled() {
		t.Fatal("取消只置标志，没有置上")
	}
	if svc.Cancel(ctx, token) {
		t.Fatal("同一次挂起重发取消还认")
	}

	// Ready/超时/关闭前 disarm：键还回去，之后再来的取消一律拒收。
	disarm()
	disarm()
	if last := (*sent)[len(*sent)-1]; last.Stage != "disarm" || last.Token != token {
		t.Fatalf("disarm 没有把摘信号交给父页：%+v", last)
	}
	if svc.Cancel(ctx, activeNestedEscapeToken(s)) {
		t.Fatal("disarm 之后还收取消")
	}
	if !canceled() {
		t.Fatal("disarm 清掉了已经发生的取消标志")
	}
}

// TestNestedEscapeCancelRejectedAfterSecondLayer 又叠了一层之后，原来那层不再是
// 最顶挂起父，它的 Esc 不能再撤已经不属于它的子层。
func TestNestedEscapeCancelRejectedAfterSecondLayer(t *testing.T) {
	stubNestedEscapeSend(t)
	stubNestedEscapeRunOnMain(t)
	s, parent := newNestedEscapeRig(t)
	stubNestedEscapeCaller(t, func(context.Context) captureWindow { return parent })
	svc := &nestedEscapeService{shell: s}

	s.armNestedEscape(parent)
	token := activeNestedEscapeToken(s)
	s.layers.mu.Lock()
	s.layers.parents = append(s.layers.parents, captureParent{visible: &fakeClipWindow{shown: true}})
	s.layers.mu.Unlock()
	if svc.Cancel(context.Background(), token) {
		t.Fatal("压在下面的父层还能取消新的叠加")
	}
}

// TestNestedEscapeArmRefusedWithoutSuspendedParent 压栈没成、父窗不是最顶挂起父、
// 或者正在退出时，arm 不给页面发信号，也不给取消通道。
func TestNestedEscapeArmRefusedWithoutSuspendedParent(t *testing.T) {
	sent := stubNestedEscapeSend(t)
	cases := []struct {
		name   string
		shell  func(t *testing.T) (*webShell, captureWindow)
		parent func(t *testing.T, s *webShell) captureWindow
	}{
		{
			name:   "没有挂起父",
			shell:  func(t *testing.T) (*webShell, captureWindow) { s, _ := newNestedEscapeRig(t); return s, nil },
			parent: func(t *testing.T, s *webShell) captureWindow { return &fakeClipWindow{shown: true} },
		},
		{
			name:   "传的是另一扇窗",
			shell:  func(t *testing.T) (*webShell, captureWindow) { return newNestedEscapeRig(t) },
			parent: func(t *testing.T, s *webShell) captureWindow { return &fakeClipWindow{shown: true} },
		},
		{
			name: "正在退出",
			shell: func(t *testing.T) (*webShell, captureWindow) {
				s, p := newNestedEscapeRig(t)
				s.quitting = true
				return s, p
			},
			parent: func(t *testing.T, s *webShell) captureWindow { return s.layers.parents[0].visible },
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := tc.shell(t)
			before := len(*sent)
			_, canceled := s.armNestedEscape(tc.parent(t, s))
			if canceled() {
				t.Fatal("没挂上却报已取消")
			}
			if len(*sent) != before {
				t.Fatalf("没挂上还给页面发了信号：%+v", (*sent)[before:])
			}
			s.nestedEscape.mu.Lock()
			armed := s.nestedEscape.armed
			s.nestedEscape.mu.Unlock()
			if armed {
				t.Fatal("没挂上却记成了挂起")
			}
		})
	}
}

// TestNestedEscapeArmSupersedesPrevious 新的一次挂起顶掉旧的：旧闭包失效，
// 旧 disarm 不会把新挂起的监听摘掉。
func TestNestedEscapeArmSupersedesPrevious(t *testing.T) {
	sent := stubNestedEscapeSend(t)
	stubNestedEscapeRunOnMain(t)
	s, parent := newNestedEscapeRig(t)
	stubNestedEscapeCaller(t, func(context.Context) captureWindow { return parent })
	svc := &nestedEscapeService{shell: s}

	firstDisarm, firstCanceled := s.armNestedEscape(parent)
	first := activeNestedEscapeToken(s)
	secondDisarm, secondCanceled := s.armNestedEscape(parent)
	second := activeNestedEscapeToken(s)
	if first == second {
		t.Fatal("两次挂起用了同一个 token")
	}
	if firstCanceled() || secondCanceled() {
		t.Fatal("新挂起被旧状态污染")
	}
	if len(*sent) < 2 || (*sent)[len(*sent)-1].Stage != "arm" || (*sent)[len(*sent)-1].Token != second {
		t.Fatalf("第二次挂起没发 arm 信号：%+v", *sent)
	}
	before := len(*sent)
	firstDisarm()
	if len(*sent) != before {
		t.Fatal("旧 disarm 把新挂起的监听摘了")
	}
	if !svc.Cancel(context.Background(), second) {
		t.Fatal("新挂起的取消没被接受")
	}
	secondDisarm()
	if last := (*sent)[len(*sent)-1]; last.Stage != "disarm" || last.Token != second {
		t.Fatalf("disarm 没把摘信号交给页面：%+v", last)
	}
	// 取消之后 disarm，标志留着；子层收回前还要读它。
	if !secondCanceled() {
		t.Fatal("disarm 清掉了取消标志")
	}
}
