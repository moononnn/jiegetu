package main

import (
	"context"
	_ "embed"
	"fmt"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// —— 叠截准备期的父页 Escape ——
//
// 叠截时父层窗口还亮着，子层要么还在取帧、要么窗口建好了但页面还在加载、没报
// Ready。这段准备期里父页自己的 Esc 语义（退出预览、关 GIF 预览、退出编辑稿）都还
// 不该生效；可这时按 Esc 的人想撤的正是这次还没起来的叠加。
//
// 做法不加全局键、也不改共享 renderer：预载脚本在页面里留一个 __jiegeNestedEscape
// 钩子并订阅 nested-escape:signal，压栈之后由 armNestedEscape 给父页发一条 arm 信号，
// 页面才在 window 捕获阶段装一个临时 keydown，只截那一下 Escape；
// Ready 之前 disarm 把键还给页面，没挂起的时候一个键都不碰。
// 页面脚本只回一句话 nestedEscape.Cancel(token)：来源窗就是父页自己，别处调不动。
//
// 信号走 MyGo 事件而不是 EvalContext：事件只排队不阻塞，也不用在主线程上等页面回话。
//
// 取消只置标志，不在回调里关窗：收子窗、收层一律留给 webShell 在取帧返回或收兵时
// 按 canceled 做。

// nestedEscapePreload 是给选区/编辑/GIF 窗预载前拼接的通用预载脚本：
// 只定义 __jiegeNestedEscape 钩子并订阅信号，页面自己的按键逻辑一行不动。
//
//go:embed nested_escape_preload.js
var nestedEscapePreload string

// nestedEscapeSignal 是发给父页的准备期信号：装（arm）还是摘（disarm）。
// 序号让页面丢掉迟到的旧信号；token 让页面和主进程认的是同一次挂起。
type nestedEscapeSignal struct {
	Stage string `json:"stage"`
	Seq   int    `json:"seq"`
	Token string `json:"token"`
}

var nestedEscapeSignalEvent = mygo.NewEvent[nestedEscapeSignal]("nested-escape:signal")

// nestedEscapeState 记一次「叠截准备期」挂起。零值可用，放进 webShell 的值字段即可。
// 同一时刻只有一次挂起：新的一次会顶掉旧的，旧挂起的 disarm/canceled 自动失效。
type nestedEscapeState struct {
	mu       sync.Mutex
	seq      int
	token    string
	parent   captureWindow
	armed    bool // 父页上正装着监听，也只有这时才收取消
	canceled bool // 这次挂起已经收到取消
}

// nestedEscapeToken 给每次挂起一个只对这次有效的名字；页面把它原样交给 Cancel。
func nestedEscapeToken(seq int) string {
	return fmt.Sprintf("ne%d-%x", seq, time.Now().UnixNano())
}

// armNestedEscape 让父页临时截下 Escape；必须在压栈（suspendCapture）成功之后调，
// 传的就是压进栈里的那扇可见父窗。返回的 disarm 用来在子窗 Ready/超时/关闭前把键
// 还给页面，可以重复调用；canceled 只报这次挂起有没有收到取消，disarm 之后仍然有效，
// 供调用方收回子层。压栈没成功、父窗不是当前最顶的挂起父，或者正在退出时，
// 两个返回值都是空的。
func (s *webShell) armNestedEscape(parent captureWindow) (disarm func(), canceled func() bool) {
	disarm, canceled = func() {}, func() bool { return false }
	if s == nil || parent == nil || s.quitting || s.closing {
		return disarm, canceled
	}
	// 只给当前最顶的挂起父装：没压进栈的窗口不是这次叠截的父层，不该截它的键。
	if top := s.nestedEscapeTopParent(); top == nil || top != parent {
		return disarm, canceled
	}
	n := &s.nestedEscape
	n.mu.Lock()
	n.seq++
	seq, token := n.seq, nestedEscapeToken(n.seq)
	n.token, n.parent, n.armed, n.canceled = token, parent, true, false
	n.mu.Unlock()
	nestedEscapeSend(parent, nestedEscapeSignal{Stage: "arm", Seq: seq, Token: token})
	return func() { s.disarmNestedEscape(seq) }, func() bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		return n.seq == seq && n.canceled
	}
}

// disarmNestedEscape 摘掉父页监听并封住这次挂起：Ready 之后（以及超时、关闭）
// 一律不再收取消。重复调用、被后一次挂起顶掉都无害；已经取消过的标志不清。
func (s *webShell) disarmNestedEscape(seq int) {
	n := &s.nestedEscape
	n.mu.Lock()
	if n.seq != seq || !n.armed {
		n.mu.Unlock()
		return
	}
	signal := nestedEscapeSignal{Stage: "disarm", Seq: seq, Token: n.token}
	parent := n.parent
	n.parent = nil
	n.armed = false
	n.mu.Unlock()
	if parent != nil {
		nestedEscapeSend(parent, signal)
	}
}

// nestedEscapeTopParent 取当前最顶的挂起父窗；没有叠截时为 nil。不持锁调用窗口方法。
func (s *webShell) nestedEscapeTopParent() captureWindow {
	l := &s.layers
	l.mu.Lock()
	defer l.mu.Unlock()
	if n := len(l.parents); n > 0 {
		return l.parents[n-1].visible
	}
	return nil
}

// nestedEscapeService 是页面侧的取消入口，绑定名 nestedEscape。
type nestedEscapeService struct{ shell *webShell }

// nestedEscapeCallerWindow 认调用来源窗。生产就是 mygo.CallerWindow；
// 测试里换成假的，好在没有真窗口时也能试出「别的窗调不动这次挂起」。
var nestedEscapeCallerWindow = func(ctx context.Context) captureWindow {
	if win := mygo.CallerWindow(ctx); win != nil {
		return win
	}
	return nil
}

// nestedEscapeSend 把信号交给父页。生产就是往那扇窗发一条事件：只排队、不阻塞，
// 页面已经导航或关窗时自然落空；装/摘各带序号，迟到的旧信号在页面里被丢弃。
// 测试里换成假的，好核对什么时候装、什么时候摘。
var nestedEscapeSend = func(parent captureWindow, signal nestedEscapeSignal) {
	win, ok := parent.(*mygo.Window)
	if !ok {
		return
	}
	_ = nestedEscapeSignalEvent.Emit(win, signal)
}

// nestedEscapeRunOnMain 把复核与加速交回主线程。生产就是 mygo.RunOnMain；
// 测试里直接同步跑，不依赖真的应用循环。
var nestedEscapeRunOnMain = mygo.RunOnMain

// Cancel 处理父页在准备期按下的 Escape。只有来源就是当前最顶挂起父自己的页面、
// 它此刻还亮着、token 跟这次挂起对得上、而且子层还没 Ready 时才认；
// 认过之后同一次挂起再发一律拒收。取消本身只置标志，不在这里关窗。
func (svc *nestedEscapeService) Cancel(ctx context.Context, token string) bool {
	if svc == nil || svc.shell == nil || ctx == nil {
		return false
	}
	s := svc.shell
	if !s.acceptNestedEscapeCancel(nestedEscapeCallerWindow(ctx), token) {
		return false
	}
	if !s.markNestedEscapeCanceled(token) {
		return false
	}
	// 复核后收回尚在加载的子层。取帧中的取消由取帧返回路径处理。
	nestedEscapeRunOnMain(func() {
		if !s.nestedEscapeCanceling(token) {
			return
		}
		s.cancelLoadingChild()
	})
	return true
}

// acceptNestedEscapeCancel 只认一种来源：当前最顶挂起父自己的页面。
// 它必须还是那一层、还亮着、token 对得上，而且这次挂起还在（Ready 前必须 disarm，
// armed 一落就一律拒绝）。取窗口状态时不持任何一把锁，免得窗口线程回调重入。
func (s *webShell) acceptNestedEscapeCancel(caller captureWindow, token string) bool {
	if caller == nil || token == "" || s.quitting || s.closing {
		return false
	}
	if top := s.nestedEscapeTopParent(); top == nil || top != caller {
		return false
	}
	if caller.IsDestroyed() || !caller.IsVisible() {
		return false
	}
	n := &s.nestedEscape
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.armed && !n.canceled && n.token == token && n.parent == caller
}

// markNestedEscapeCanceled 置一次取消标志；同一个 token 只认第一次。
func (s *webShell) markNestedEscapeCanceled(token string) bool {
	n := &s.nestedEscape
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.armed || n.canceled || n.token != token {
		return false
	}
	n.canceled = true
	return true
}

// nestedEscapeCanceling 复认同一个 token 的那次挂起仍在取消态：已经收兵就不再动手。
func (s *webShell) nestedEscapeCanceling(token string) bool {
	n := &s.nestedEscape
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.armed && n.canceled && n.token == token
}
