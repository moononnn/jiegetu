package main

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"io"
	"os"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
)

// stubDiagFile 把诊断写进临时文件，测试结束后恢复全局记录器。
func stubDiagFile(t *testing.T) func() []map[string]any {
	t.Helper()
	previous := diag
	file, err := os.CreateTemp(t.TempDir(), "diag-*.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	diag = &diagLog{file: file, day: time.Now().Format("2006-01-02"), budget: 200}
	t.Cleanup(func() {
		_ = file.Close()
		diag = previous
	})
	return func() []map[string]any {
		t.Helper()
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(file)
		if err != nil {
			t.Fatal(err)
		}
		var events []map[string]any
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if line == "" {
				continue
			}
			var event map[string]any
			if err := json.Unmarshal([]byte(line), &event); err != nil {
				t.Fatalf("诊断行不是 JSON：%q：%v", line, err)
			}
			events = append(events, event)
		}
		return events
	}
}

// stubSelectionTimers 把两个超时覆盖为短时限并接管主线程投递：测试在调用方
// 显式执行返回的回调，模拟主线程处理且避免在测试里真的等 12 秒或建 GUI。
func stubSelectionTimers(t *testing.T, ready, firstFrame time.Duration) chan func() {
	t.Helper()
	previousRun := selectionRunOnMain
	previousReady, previousFirst := selectionReadyTimeout, selectionFirstFrameTimeout
	selectionReadyTimeout, selectionFirstFrameTimeout = ready, firstFrame
	mainCalls := make(chan func(), 8)
	selectionRunOnMain = func(fn func()) { mainCalls <- fn }
	t.Cleanup(func() {
		selectionRunOnMain = previousRun
		selectionReadyTimeout, selectionFirstFrameTimeout = previousReady, previousFirst
	})
	return mainCalls
}

// TestParallelPlainCaptureOverlapsWindowAndSharesFrame 不启动 GUI：
// 假后台取帧在隐藏窗建好时仍阻塞，证明两件事重叠；页面 Init 等待期间
// 调用方（主线程）继续交付帧，证明等帧不占主线程；交付后会话与协议直出
// 都引用同一份像素，没有复制帧。
func TestParallelPlainCaptureOverlapsWindowAndSharesFrame(t *testing.T) {
	readDiag := stubDiagFile(t)
	started := make(chan struct{})
	release := make(chan struct{})
	frame := synthFrame(6, 4)
	initialScreens := append([]image.Rectangle(nil), frame.Screens...)
	regionsCh := make(chan []windowRegion, 1)
	regionsCh <- []windowRegion{{bounds: image.Rect(0, 0, 2, 2)}}

	openCalled := false
	overlapped := false
	job, err := startParallelSelectionCapture(
		func() *selectionCaptureJob {
			return startSelectionCaptureJob(func(ctx context.Context) (*desktopFrame, <-chan []windowRegion, error) {
				close(started)
				select {
				case <-release:
					return frame, regionsCh, nil
				case <-ctx.Done():
					return nil, nil, ctx.Err()
				}
			})
		},
		func(j *selectionCaptureJob) error {
			openCalled = true
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				return errors.New("后台取帧没有启动")
			}
			select {
			case <-j.done:
				return errors.New("后台取帧在隐藏窗建好前已经结束，无法证明重叠")
			default:
				overlapped = true
			}
			return nil
		},
	)
	if err != nil {
		t.Fatalf("并行调度失败：%v", err)
	}
	if !openCalled || !overlapped {
		t.Fatalf("openCalled=%v overlapped=%v", openCalled, overlapped)
	}

	live := &webSelectionSession{done: make(chan struct{}), frameReady: make(chan struct{})}
	shell := &webShell{sel: live}
	svc := &selectionService{shell: shell}
	type initResult struct {
		init selectionInit
		err  error
	}
	initCh := make(chan initResult, 1)
	go func() {
		init, initErr := svc.Init()
		initCh <- initResult{init, initErr}
	}()

	select {
	case result := <-initCh:
		t.Fatalf("帧还没到 Init 就返回了：%+v / %v", result.init, result.err)
	case <-time.After(20 * time.Millisecond):
	}
	beforeFrame := readDiag()
	sawEnter, sawInit := false, false
	for _, event := range beforeFrame {
		switch event["event"] {
		case "selection-init-enter":
			sawEnter = true
			if _, ok := event["ms"].(float64); !ok {
				t.Fatalf("selection-init-enter 缺累计 ms：%+v", event)
			}
			if len(event) != 3 {
				t.Fatalf("selection-init-enter 只该带 ms 与固定字段：%+v", event)
			}
		case "selection-init":
			sawInit = true
		}
	}
	if !sawEnter || sawInit {
		t.Fatalf("等帧前应只有 selection-init-enter：enter=%v init=%v", sawEnter, sawInit)
	}

	close(release)
	select {
	case <-job.done:
	case <-time.After(2 * time.Second):
		t.Fatal("后台取帧没有结束")
	}
	if job.err != nil {
		t.Fatalf("后台取帧失败：%v", job.err)
	}
	if err := deliverPendingFrame(live, job, initialScreens); err != nil {
		t.Fatalf("交付帧失败：%v", err)
	}
	select {
	case result := <-initCh:
		if result.err != nil {
			t.Fatalf("Init 等待帧失败：%v", result.err)
		}
		if result.init.WindowFrame.Width != 6 || result.init.WindowFrame.Height != 4 {
			t.Fatalf("Init 窗口尺寸 = %+v", result.init.WindowFrame)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("帧交付后 Init 没有放行")
	}

	if live.frame != frame {
		t.Fatal("会话没有直接持有后台返回的同一帧对象")
	}
	img := frame.Image
	data, w, h := live.frameRGBA()
	if w != 6 || h != 4 || len(data) != len(img.Pix) {
		t.Fatalf("直出帧尺寸 = %dx%d，%d 字节", w, h, len(data))
	}
	if live.frame.Image != img || unsafe.SliceData(data) != unsafe.SliceData(img.Pix) || &data[0] != &img.Pix[0] {
		t.Fatal("冻结帧像素被复制了，没有复用同一块 backing array")
	}
	events := readDiag()
	found := false
	for _, event := range events {
		if event["event"] == "selection-init" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("Init 没留下 selection-init 诊断")
	}
}

// TestPendingCaptureCancelReleasesJobAndWait 验证取消会话会取消后台取帧并放行等帧的 Init。
func TestPendingCaptureCancelReleasesJobAndWait(t *testing.T) {
	started := make(chan struct{})
	job := startSelectionCaptureJob(func(ctx context.Context) (*desktopFrame, <-chan []windowRegion, error) {
		close(started)
		<-ctx.Done()
		return nil, nil, ctx.Err()
	})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("后台取帧没有启动")
	}
	live := &webSelectionSession{
		done:         make(chan struct{}),
		frameReady:   make(chan struct{}),
		frameJob:     job,
		captureStart: time.Now(),
	}
	shell := &webShell{sel: live}
	svc := &selectionService{shell: shell}
	initDone := make(chan error, 1)
	go func() {
		_, err := svc.Init()
		initDone <- err
	}()
	select {
	case err := <-initDone:
		t.Fatalf("取消前 Init 不应返回：%v", err)
	case <-time.After(20 * time.Millisecond):
	}
	releaseSelection(live)
	select {
	case err := <-initDone:
		if err == nil {
			t.Fatal("取消后 Init 应报错")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("取消后 Init 仍卡在等帧")
	}
	select {
	case <-job.done:
	case <-time.After(2 * time.Second):
		t.Fatal("取消会话后后台取帧任务没有退出")
	}
	if !errors.Is(job.err, context.Canceled) {
		t.Fatalf("后台取帧错误 = %v，想要 context.Canceled", job.err)
	}
	if !live.closed {
		t.Fatal("会话没有标记关闭")
	}
}

// TestParallelSelectionCaptureCancelsJobWhenOpenFails 验证隐藏窗没建起来时后台取帧被取消。
func TestParallelSelectionCaptureCancelsJobWhenOpenFails(t *testing.T) {
	started := make(chan struct{})
	job, err := startParallelSelectionCapture(
		func() *selectionCaptureJob {
			return startSelectionCaptureJob(func(ctx context.Context) (*desktopFrame, <-chan []windowRegion, error) {
				close(started)
				<-ctx.Done()
				return nil, nil, ctx.Err()
			})
		},
		func(j *selectionCaptureJob) error {
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				return errors.New("后台取帧没有启动")
			}
			return errors.New("选区窗创建失败")
		},
	)
	if err == nil {
		t.Fatal("open 失败应返回错误")
	}
	select {
	case <-job.done:
	case <-time.After(2 * time.Second):
		t.Fatal("open 失败后后台取帧任务没有退出")
	}
	if !errors.Is(job.err, context.Canceled) {
		t.Fatalf("后台取帧错误 = %v，想要 context.Canceled", job.err)
	}
}

// TestCompletePendingSelectionFailureClosesSession 验证后台取帧失败时状态报错、
// 会话关闭、等帧者被放行但不会拿到帧，并留下 capture-error 诊断（不建 GUI 窗口）。
func TestCompletePendingSelectionFailureClosesSession(t *testing.T) {
	readDiag := stubDiagFile(t)
	job := &selectionCaptureJob{
		done:      make(chan struct{}),
		err:       errors.New("取帧失败：模拟失败"),
		regionsCh: make(chan []windowRegion, 1),
	}
	close(job.done)
	live := &webSelectionSession{
		done:         make(chan struct{}),
		frameReady:   make(chan struct{}),
		frameJob:     job,
		captureStart: time.Now(),
	}
	shell := &webShell{sel: live}
	shell.completePendingSelection(live, job, []image.Rectangle{image.Rect(0, 0, 4, 3)}, "")
	if status, isErr := shell.currentStatus(); status != "取帧失败：模拟失败" || !isErr {
		t.Fatalf("失败状态 = %q / %v", status, isErr)
	}
	if shell.sel != nil {
		t.Fatal("失败后当前会话没有清掉")
	}
	live.mu.Lock()
	closed, frameErr := live.closed, live.frameErr
	live.mu.Unlock()
	if !closed || frameErr == nil {
		t.Fatalf("closed=%v frameErr=%v", closed, frameErr)
	}
	select {
	case <-live.done:
	default:
		t.Fatal("失败后 done 没有关闭，等帧的 Init 会被卡住")
	}
	select {
	case <-live.frameReady:
		t.Fatal("取帧失败不应放行 frameReady")
	default:
	}
	// 等 closeSelectionIf 的延迟内存归还收尾，避免它在测试恢复诊断记录器后才写。
	time.Sleep(200 * time.Millisecond)
	found := false
	for _, event := range readDiag() {
		if event["event"] == "capture-error" && event["stage"] == "frame" {
			found = true
		}
	}
	if !found {
		t.Fatal("取帧失败没有留下 capture-error frame 诊断")
	}
}

// TestPendingFrameRejectsFailureAndTopologyChange 验证失败、未完成或拓扑不一致的帧不会挂到会话。
func TestPendingFrameRejectsFailureAndTopologyChange(t *testing.T) {
	frame := synthFrame(4, 3)
	initialScreens := append([]image.Rectangle(nil), frame.Screens...)
	finishedJob := func(frame *desktopFrame, err error) *selectionCaptureJob {
		job := &selectionCaptureJob{
			done:      make(chan struct{}),
			frame:     frame,
			err:       err,
			regionsCh: make(chan []windowRegion, 1),
		}
		close(job.done)
		return job
	}
	live := &webSelectionSession{done: make(chan struct{}), frameReady: make(chan struct{})}

	running := &selectionCaptureJob{done: make(chan struct{})}
	if err := deliverPendingFrame(live, running, initialScreens); err == nil || !strings.Contains(err.Error(), "还没有结束") {
		t.Fatalf("未结束的任务应被拒绝：%v", err)
	}
	if live.frame != nil {
		t.Fatal("未结束的任务挂了帧")
	}

	failed := finishedJob(nil, errors.New("取帧失败：测试"))
	if err := deliverPendingFrame(live, failed, initialScreens); err == nil || !strings.Contains(err.Error(), "取帧失败") {
		t.Fatalf("失败任务应被拒绝：%v", err)
	}
	if live.frame != nil {
		t.Fatal("失败的任务挂了帧")
	}

	changed := []image.Rectangle{image.Rect(0, 0, 8, 3)}
	if err := deliverPendingFrame(live, finishedJob(frame, nil), changed); err == nil || !strings.Contains(err.Error(), "拓扑") {
		t.Fatalf("拓扑变化应被拒绝：%v", err)
	}
	if live.frame != nil {
		t.Fatal("拓扑变化时挂了帧")
	}

	if err := deliverPendingFrame(live, finishedJob(frame, nil), initialScreens); err != nil {
		t.Fatalf("拓扑一致的帧应交付：%v", err)
	}
	if live.frame != frame {
		t.Fatal("交付后会话没有持有同一帧")
	}
	select {
	case <-live.frameReady:
	default:
		t.Fatal("交付后 frameReady 没有放行")
	}
}

func waitMainCallback(t *testing.T, mainCalls <-chan func()) func() {
	t.Helper()
	select {
	case fn := <-mainCalls:
		return fn
	case <-time.After(2 * time.Second):
		t.Fatal("超时回调没有投递到主线程")
		return nil
	}
}

// TestSelectionReadyTimeoutCancelsWithoutShowing 是肉色全屏的回归：即使 Init 已把
// ready 置真，未收到真实页面 Ready 也绝不 Show；到长超时只在主线程取消并提示。
func TestSelectionReadyTimeoutCancelsWithoutShowing(t *testing.T) {
	readDiag := stubDiagFile(t)
	mainCalls := stubSelectionTimers(t, 25*time.Millisecond, time.Hour)
	live := &webSelectionSession{
		frame:        synthFrame(4, 3),
		ready:        true, // init 已结束的标志，不是可 Show 的依据
		done:         make(chan struct{}),
		captureStart: time.Now(),
	}
	shell := &webShell{sel: live}
	shell.revealSelection(live)
	live.mu.Lock()
	revealed, pageReady := live.revealed, live.pageReady
	live.mu.Unlock()
	if revealed || pageReady {
		t.Fatalf("ready 置真但页面未 Ready 时不许亮窗：revealed=%v pageReady=%v", revealed, pageReady)
	}

	shell.armSelectionReadyTimeout(live, false)
	callback := waitMainCallback(t, mainCalls)
	live.mu.Lock()
	stillHidden := !live.revealed && !live.pageReady
	live.mu.Unlock()
	if !stillHidden {
		t.Fatal("Ready 超时前窗口不应已显示或标记页面 Ready")
	}
	callback()
	if shell.sel != nil || !live.closed {
		t.Fatalf("超时后会话没有收回：sel=%v closed=%v", shell.sel, live.closed)
	}
	live.mu.Lock()
	revealed, pageReady = live.revealed, live.pageReady
	live.mu.Unlock()
	if revealed || pageReady {
		t.Fatalf("Ready 超时强制显示了未绘制窗口：revealed=%v pageReady=%v", revealed, pageReady)
	}
	if status, isErr := shell.currentStatus(); status != "截图准备超时，已收回，可重新按 F1。" || !isErr {
		t.Fatalf("超时提示 = %q / %v", status, isErr)
	}
	// 等 closeSelectionIf 的延迟内存归还收尾，避免测试恢复诊断记录器后才写。
	time.Sleep(200 * time.Millisecond)
	sawTimeout := false
	for _, event := range readDiag() {
		if event["event"] == "selection-reveal" {
			t.Fatalf("超时路径不应调用亮窗：%+v", event)
		}
		if event["event"] == "selection-ready-timeout" {
			sawTimeout = true
		}
	}
	if !sawTimeout {
		t.Fatal("没有记录 selection-ready-timeout 诊断")
	}
}

// TestSelectionTimeoutLateCallbacksDoNotAffectNewSession 验证旧会话的主线程超时
// 回调和旧 FirstFrame/lift 晚到后，都不会关闭、显示或改写已经接替的新会话。
func TestSelectionTimeoutLateCallbacksDoNotAffectNewSession(t *testing.T) {
	readDiag := stubDiagFile(t)
	mainCalls := stubSelectionTimers(t, 25*time.Millisecond, 25*time.Millisecond)
	oldReady := &webSelectionSession{
		frame:        synthFrame(4, 3),
		done:         make(chan struct{}),
		captureStart: time.Now(),
	}
	shell := &webShell{sel: oldReady}
	shell.armSelectionReadyTimeout(oldReady, false)
	oldShown := &webSelectionSession{
		cloaked:      true,
		revealed:     true,
		pageReady:    true,
		done:         make(chan struct{}),
		revealAt:     time.Now(),
		captureStart: time.Now(),
	}
	shell.armSelectionFirstFrameTimeout(oldShown)
	callbacks := []func(){waitMainCallback(t, mainCalls), waitMainCallback(t, mainCalls)}

	releaseSelection(oldReady)
	releaseSelection(oldShown)
	newSession := &webSelectionSession{
		frame:        synthFrame(4, 3),
		done:         make(chan struct{}),
		captureStart: time.Now(),
	}
	shell.sel = newSession
	for _, callback := range callbacks {
		callback()
	}
	shell.revealSelection(oldReady)
	shell.firstFrame(oldShown)
	liftSelectionCloak(oldShown)

	if shell.sel != newSession {
		t.Fatal("旧会话的晚回调替换了当前新会话")
	}
	shell.mu.Lock()
	status, lastErr := shell.status, shell.lastErr
	shell.mu.Unlock()
	if status != "" || lastErr {
		t.Fatalf("旧会话晚回调改写了状态：%q / %v", status, lastErr)
	}
	newSession.mu.Lock()
	closed, revealed, pageReady := newSession.closed, newSession.revealed, newSession.pageReady
	newSession.mu.Unlock()
	if closed || revealed || pageReady {
		t.Fatalf("旧会话晚回调影响了新会话：closed=%v revealed=%v pageReady=%v", closed, revealed, pageReady)
	}
	oldShown.mu.Lock()
	oldCloaked, oldSeen, oldClosed := oldShown.cloaked, oldShown.frameSeen, oldShown.closed
	oldShown.mu.Unlock()
	if !oldClosed || !oldCloaked || oldSeen {
		t.Fatalf("旧会话晚 FirstFrame/lift 改动了旧会话：closed=%v cloaked=%v frameSeen=%v", oldClosed, oldCloaked, oldSeen)
	}
	for _, event := range readDiag() {
		if event["event"] == "selection-reveal" || event["event"] == "selection-ready-timeout" || event["event"] == "selection-first-frame-timeout" {
			t.Fatalf("旧会话晚回调不应留下生效事件：%+v", event)
		}
	}
}

// TestSelectionTimeoutNoOpsWhenAlreadyReadyOrFrameSeen 验证迟到的超时回调在真实
// Ready / FirstFrame 已到后不会误关正常会话。
func TestSelectionTimeoutNoOpsWhenAlreadyReadyOrFrameSeen(t *testing.T) {
	shell := &webShell{}
	ready := &webSelectionSession{frame: synthFrame(4, 3), pageReady: true, done: make(chan struct{})}
	shell.sel = ready
	shell.selectionReadyTimedOut(ready)
	if shell.sel != ready || ready.closed {
		t.Fatal("页面已 Ready 后 Ready 超时仍关闭了会话")
	}
	shown := &webSelectionSession{
		frame: synthFrame(4, 3), pageReady: true, revealed: true, cloaked: true, frameSeen: true,
		revealAt: time.Now(), done: make(chan struct{}),
	}
	shell.sel = shown
	shell.selectionFirstFrameTimedOut(shown)
	if shell.sel != shown || shown.closed {
		t.Fatal("已收到 FirstFrame 后首帧超时仍关闭了会话")
	}
}

// TestSelectionFirstFrameTimeoutCancelsWithoutUncloaking 是 Show 后无 FirstFrame 的
// 回归：不许按超时解除 cloak，只在主线程取消会话并提示，cloak 保持到窗口销毁。
func TestSelectionFirstFrameTimeoutCancelsWithoutUncloaking(t *testing.T) {
	readDiag := stubDiagFile(t)
	mainCalls := stubSelectionTimers(t, time.Hour, 25*time.Millisecond)
	previousCloak := selectionSetWindowCloaked
	t.Cleanup(func() { selectionSetWindowCloaked = previousCloak })
	uncloaked := false
	selectionSetWindowCloaked = func(hwnd uintptr, cloaked bool) bool {
		if !cloaked {
			uncloaked = true
		}
		return true
	}
	live := &webSelectionSession{
		frame:        synthFrame(4, 3),
		cloaked:      true,
		revealed:     true,
		pageReady:    true,
		done:         make(chan struct{}),
		revealAt:     time.Now(),
		captureStart: time.Now(),
	}
	shell := &webShell{sel: live}
	shell.armSelectionFirstFrameTimeout(live)
	callback := waitMainCallback(t, mainCalls)
	callback()
	if uncloaked {
		t.Fatal("FirstFrame 缺失时盲目解除了 cloak")
	}
	live.mu.Lock()
	stillCloaked, closed, frameSeen := live.cloaked, live.closed, live.frameSeen
	live.mu.Unlock()
	if !stillCloaked || !closed || frameSeen || shell.sel != nil {
		t.Fatalf("首帧超时后状态不对：cloaked=%v closed=%v frameSeen=%v sel=%v", stillCloaked, closed, frameSeen, shell.sel)
	}
	if status, isErr := shell.currentStatus(); status != "选区页没能显示首帧，已收回，可重新按 F1。" || !isErr {
		t.Fatalf("首帧超时提示 = %q / %v", status, isErr)
	}
	time.Sleep(200 * time.Millisecond)
	sawTimeout := false
	for _, event := range readDiag() {
		if event["event"] == "selection-uncloak" || event["event"] == "selection-uncloak-failed" {
			t.Fatalf("首帧超时不应尝试解除 cloak：%+v", event)
		}
		if event["event"] == "selection-first-frame-timeout" {
			sawTimeout = true
		}
	}
	if !sawTimeout {
		t.Fatal("没有记录 selection-first-frame-timeout 诊断")
	}
}

// TestSelectionFirstFrameTimeoutRestoresNestedParent 验证叠截子层显示后等不到
// FirstFrame 时只收回子层并恢复原来的父选区页，cloak 不被盲目解除。
func TestSelectionFirstFrameTimeoutRestoresNestedParent(t *testing.T) {
	readDiag := stubDiagFile(t)
	mainCalls := stubSelectionTimers(t, time.Hour, 25*time.Millisecond)
	shell, root, _ := newTestShell(t, false)
	parentWindow := &fakeClipWindow{shown: true}
	child := pushTestCapture(t, shell, parentWindow)
	child.mu.Lock()
	child.cloaked = true
	child.revealed = true
	child.pageReady = true
	child.done = make(chan struct{})
	child.revealAt = time.Now()
	child.captureStart = time.Now()
	child.mu.Unlock()
	previousCloak := selectionSetWindowCloaked
	t.Cleanup(func() { selectionSetWindowCloaked = previousCloak })
	uncloaked := false
	selectionSetWindowCloaked = func(hwnd uintptr, cloaked bool) bool {
		if !cloaked {
			uncloaked = true
		}
		return true
	}
	shell.armSelectionFirstFrameTimeout(child)
	callback := waitMainCallback(t, mainCalls)
	callback()
	if uncloaked {
		t.Fatal("叠截子层首帧超时盲目解除了 cloak")
	}
	if shell.sel != root || len(shell.layers.parents) != 0 {
		t.Fatalf("叠截父层没有恢复：sel=root? %v parents=%d", shell.sel == root, len(shell.layers.parents))
	}
	if !parentWindow.IsVisible() || !parentWindow.focused {
		t.Fatal("叠截父窗口没有重新显示并抢回焦点")
	}
	child.mu.Lock()
	stillCloaked, closed := child.cloaked, child.closed
	child.mu.Unlock()
	if !stillCloaked || !closed {
		t.Fatalf("子层收尾状态不对：cloaked=%v closed=%v", stillCloaked, closed)
	}
	if status, isErr := shell.currentStatus(); status != "选区页没能显示首帧，已收回，可重新按 F1。" || !isErr {
		t.Fatalf("叠截首帧超时提示 = %q / %v", status, isErr)
	}
	time.Sleep(200 * time.Millisecond)
	found := false
	for _, event := range readDiag() {
		if event["event"] == "selection-first-frame-timeout" {
			found = true
		}
	}
	if !found {
		t.Fatal("叠截首帧超时没有记录诊断")
	}
}

// TestSelectionReadyRequiresFrameAndMarksOnlyPageReady 验证 Init 的 ready 标记不能
// 代替页面 Ready，且页面 Ready 在没有冻结帧时被拒绝。
func TestSelectionReadyRequiresFrameAndMarksOnlyPageReady(t *testing.T) {
	shell := &webShell{}
	noFrame := &webSelectionSession{ready: true, done: make(chan struct{})}
	shell.sel = noFrame
	svc := &selectionService{shell: shell}
	if svc.Ready() {
		t.Fatal("没有冻结帧时页面 Ready 不应被接受")
	}
	if noFrame.pageReady {
		t.Fatal("没有冻结帧却把 pageReady 置真")
	}
	fresh := &webSelectionSession{frame: synthFrame(4, 3), done: make(chan struct{})}
	shell.sel = fresh
	if !svc.Ready() || !fresh.pageReady {
		t.Fatal("真实页面 Ready 且帧已就绪时应置 pageReady")
	}
}

// TestSelectionPreloadStartDiagnosticAddsHostMs 验证预载开始诊断只留页面标量与
// 宿主累计毫秒，不写 URL、正文或其他内容。
func TestSelectionPreloadStartDiagnosticAddsHostMs(t *testing.T) {
	readDiag := stubDiagFile(t)
	shell, live, _ := newTestShell(t, false)
	live.captureStart = time.Now().Add(-120 * time.Millisecond)
	svc := &selectionService{shell: shell}
	if !svc.Diagnostic("selection-preload-start", map[string]any{"performanceNowMs": 12.5}) {
		t.Fatal("预载开始诊断应被接收")
	}
	var event map[string]any
	for _, candidate := range readDiag() {
		if candidate["event"] == "selection-preload-start" {
			event = candidate
		}
	}
	if event == nil {
		t.Fatal("没有记录 selection-preload-start")
	}
	if event["performanceNowMs"] != 12.5 {
		t.Fatalf("performanceNowMs = %v", event["performanceNowMs"])
	}
	hostMs, ok := event["hostMs"].(float64)
	if !ok || hostMs < 80 {
		t.Fatalf("hostMs = %v，想要 >= 80", event["hostMs"])
	}
	if len(event) != 4 {
		t.Fatalf("selection-preload-start 只该带固定字段和两个时间标量：%+v", event)
	}
}

// TestStaleSelectionCallbacksStayOnTheirSession 验证已经关掉的旧会话被晚到时，
// 旧 Init/Ready/FirstFrame 只判错或落空，不会初始化、显示或标记新的当前会话。
func TestStaleSelectionCallbacksStayOnTheirSession(t *testing.T) {
	old := &webSelectionSession{frame: synthFrame(4, 3), done: make(chan struct{})}
	releaseSelection(old)
	fresh := &webSelectionSession{frame: synthFrame(4, 3), done: make(chan struct{})}
	shell := &webShell{sel: fresh}
	svc := &selectionService{shell: shell}
	if _, err := svc.initFor(old, context.Background()); err == nil {
		t.Fatal("旧会话晚到的 Init 应报错")
	}
	if svc.readyFor(old) {
		t.Fatal("旧会话晚到的 Ready 应被拒绝")
	}
	if svc.firstFrameFor(old) {
		t.Fatal("旧会话晚到的 FirstFrame 应被拒绝")
	}
	fresh.mu.Lock()
	ready, pageReady, revealed := fresh.ready, fresh.pageReady, fresh.revealed
	fresh.mu.Unlock()
	if shell.sel != fresh || fresh.closed || ready || pageReady || revealed {
		t.Fatalf("旧会话回调影响了新会话：closed=%v ready=%v pageReady=%v revealed=%v", fresh.closed, ready, pageReady, revealed)
	}
}

// TestLiftSelectionCloakRecordsActualSuccessMs 验证只有真正成功解除 cloak 才记
// selection-uncloak，并带从亮窗起与从截图起的累计毫秒。
func TestLiftSelectionCloakRecordsActualSuccessMs(t *testing.T) {
	readDiag := stubDiagFile(t)
	previousRun, previousHandle, previousCloak := selectionRunOnMain, selectionWindowHandle, selectionSetWindowCloaked
	t.Cleanup(func() {
		selectionRunOnMain, selectionWindowHandle, selectionSetWindowCloaked = previousRun, previousHandle, previousCloak
	})
	called := false
	selectionRunOnMain = func(fn func()) { fn() }
	selectionWindowHandle = func(*mygo.Window) uintptr { return 42 }
	selectionSetWindowCloaked = func(hwnd uintptr, cloaked bool) bool {
		if cloaked {
			t.Error("解除 cloak 时不应再次 cloak")
			return false
		}
		if hwnd != 42 {
			t.Errorf("hwnd = %d，想要 42", hwnd)
			return false
		}
		called = true
		return true
	}
	live := &webSelectionSession{
		cloaked:      true,
		revealed:     true,
		win:          &mygo.Window{},
		revealAt:     time.Now().Add(-45 * time.Millisecond),
		captureStart: time.Now().Add(-120 * time.Millisecond),
		done:         make(chan struct{}),
	}
	liftSelectionCloak(live)
	if !called {
		t.Fatal("没有真正调用解除 cloak")
	}
	if live.cloaked {
		t.Fatal("解除成功后 cloaked 仍为真")
	}
	var unlock map[string]any
	for _, event := range readDiag() {
		switch event["event"] {
		case "selection-uncloak":
			unlock = event
		case "selection-uncloak-failed":
			t.Fatalf("不应记录解除失败：%+v", event)
		}
	}
	if unlock == nil {
		t.Fatal("解除成功后没有 selection-uncloak 诊断")
	}
	ms, ok := unlock["ms"].(float64)
	if !ok || ms < 20 {
		t.Fatalf("selection-uncloak.ms = %v，想要 >= 20", unlock["ms"])
	}
	totalMs, ok := unlock["totalMs"].(float64)
	if !ok || totalMs < 80 {
		t.Fatalf("selection-uncloak.totalMs = %v，想要 >= 80", unlock["totalMs"])
	}
}

// TestLiftSelectionCloakFailureDoesNotRecordSuccess 验证 DWM 调用失败时不会记成功事件。
func TestLiftSelectionCloakFailureDoesNotRecordSuccess(t *testing.T) {
	readDiag := stubDiagFile(t)
	previousRun, previousHandle, previousCloak := selectionRunOnMain, selectionWindowHandle, selectionSetWindowCloaked
	t.Cleanup(func() {
		selectionRunOnMain, selectionWindowHandle, selectionSetWindowCloaked = previousRun, previousHandle, previousCloak
	})
	selectionRunOnMain = func(fn func()) { fn() }
	selectionWindowHandle = func(*mygo.Window) uintptr { return 42 }
	selectionSetWindowCloaked = func(hwnd uintptr, cloaked bool) bool { return false }
	live := &webSelectionSession{
		cloaked:      true,
		revealed:     true,
		win:          &mygo.Window{},
		revealAt:     time.Now().Add(-10 * time.Millisecond),
		captureStart: time.Now().Add(-20 * time.Millisecond),
		done:         make(chan struct{}),
	}
	liftSelectionCloak(live)
	failed := false
	for _, event := range readDiag() {
		if event["event"] == "selection-uncloak" {
			t.Fatalf("解除失败却记了成功：%+v", event)
		}
		if event["event"] == "selection-uncloak-failed" {
			failed = true
		}
	}
	if !failed {
		t.Fatal("解除失败没有记 selection-uncloak-failed")
	}
}
