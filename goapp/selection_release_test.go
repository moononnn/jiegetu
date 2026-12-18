package main

import (
	"image"
	"sync"
	"testing"
	"time"
)

// TestReleaseSelectionClearsFrameAndLargeRefs 是关窗释放冻结帧的回归：
// releaseSelection 后会话不能再持有整屏像素、窗口候选和后台任务引用。
func TestReleaseSelectionClearsFrameAndLargeRefs(t *testing.T) {
	_, live, _ := newTestShell(t, false)
	job := &selectionCaptureJob{done: make(chan struct{})}
	close(job.done)
	live.mu.Lock()
	live.frameToken = "frame-token"
	live.regions = []windowRegion{{bounds: image.Rect(0, 0, 10, 10)}}
	live.windowRegionBase = []windowRegion{{
		bounds:   image.Rect(0, 0, 20, 20),
		elements: []image.Rectangle{image.Rect(0, 0, 5, 5)},
	}}
	live.windowRegionDetail = []windowRegion{{bounds: image.Rect(0, 0, 30, 30)}}
	live.windowRegionDetailDone = make(chan struct{})
	live.frameJob = job
	live.mu.Unlock()

	releaseSelection(live)

	live.mu.Lock()
	closed := live.closed
	frame := live.frame
	token := live.frameToken
	base := live.windowRegionBase
	detail := live.windowRegionDetail
	regions := live.regions
	detailDone := live.windowRegionDetailDone
	liveJob := live.frameJob
	win := live.win
	live.mu.Unlock()
	if !closed || frame != nil || token != "" || base != nil || detail != nil || regions != nil ||
		detailDone != nil || liveJob != nil || win != nil {
		t.Fatalf("关窗后仍有大引用：closed=%v frame=%v token=%q base=%v detail=%v regions=%v detailDone=%v job=%v win=%v",
			closed, frame != nil, token, base != nil, detail != nil, regions != nil, detailDone != nil, liveJob != nil, win != nil)
	}
	if live.frameSnapshot() != nil {
		t.Fatal("关窗后 frameSnapshot 仍返回冻结帧")
	}
	if data, w, h := live.frameRGBA(); len(data) != 0 || w != 0 || h != 0 {
		t.Fatalf("关窗后仍能直出帧像素：%d 字节 %dx%d", len(data), w, h)
	}
	select {
	case <-live.done:
	default:
		t.Fatal("关窗后 done 没有关闭")
	}
}

// TestReleasedSelectionRejectsLateFrameAndRegionWrites 验证迟到的取帧任务或
// 窗口候选查询不会把冻结帧/候选写回已释放的会话。
func TestReleasedSelectionRejectsLateFrameAndRegionWrites(t *testing.T) {
	_, live, _ := newTestShell(t, false)
	live.mu.Lock()
	live.frameReady = make(chan struct{})
	live.regionsReady = make(chan struct{})
	live.mu.Unlock()
	releaseSelection(live)

	frame := synthFrame(4, 3)
	job := &selectionCaptureJob{done: make(chan struct{}), frame: frame}
	close(job.done)
	if err := deliverPendingFrame(live, job, frame.Screens); err == nil {
		t.Fatal("关窗后的迟到取帧不应交付成功")
	}
	live.mu.Lock()
	gotFrame := live.frame
	live.mu.Unlock()
	if gotFrame != nil {
		t.Fatal("迟到取帧重新挂回了冻结帧")
	}
	select {
	case <-live.frameReady:
		t.Fatal("迟到取帧不应放行 frameReady")
	default:
	}

	regionsCh := make(chan []windowRegion, 1)
	regionsCh <- []windowRegion{{bounds: image.Rect(0, 0, 8, 8)}}
	startSelectionRegions(live, regionsCh, "")
	select {
	case <-live.regionsReady:
	case <-time.After(2 * time.Second):
		t.Fatal("迟到的窗口候选查询没有结束")
	}
	live.mu.Lock()
	gotBase, gotRegions := live.windowRegionBase, live.regions
	live.mu.Unlock()
	if gotBase != nil || gotRegions != nil {
		t.Fatalf("迟到候选写回了已关会话：base=%v regions=%v", gotBase != nil, gotRegions != nil)
	}
}

// TestReleasedSelectionRejectsLateWindowRegionDetail 验证关窗后细节查询结果
// 不会再写回 windowRegionDetail，也不能再给已关会话安装新的细节查询。
func TestReleasedSelectionRejectsLateWindowRegionDetail(t *testing.T) {
	live := &webSelectionSession{frame: synthFrame(4, 3), done: make(chan struct{})}
	done := make(chan struct{})
	live.windowRegionDetailDone = done
	releaseSelection(live)

	live.setWindowRegionDetail(done, []windowRegion{{bounds: image.Rect(0, 0, 10, 10)}})
	live.mu.Lock()
	detail := live.windowRegionDetail
	detailDone := live.windowRegionDetailDone
	live.mu.Unlock()
	if detail != nil || detailDone != nil {
		t.Fatalf("关窗后写回了细节结果：detail=%v done=%v", detail != nil, detailDone != nil)
	}

	live.startWindowRegionDetail("ignored")
	live.mu.Lock()
	detailDone = live.windowRegionDetailDone
	cancel := live.detailCancel
	live.mu.Unlock()
	if detailDone != nil || cancel != nil {
		t.Fatalf("关窗后又安装了细节查询：done=%v cancel=%v", detailDone != nil, cancel != nil)
	}
}

// TestSelectionFrameSnapshotSurvivesRelease 验证拿到本地快照的在途读者
// 在 releaseSelection 清空 live.frame 后仍能安全用完自己那份帧引用。
func TestSelectionFrameSnapshotSurvivesRelease(t *testing.T) {
	frame := synthFrame(4, 3)
	live := &webSelectionSession{frame: frame, done: make(chan struct{}), frameToken: "token"}
	snapshot := live.frameSnapshot()
	if snapshot != frame {
		t.Fatal("锁下快照没有拿到当前冻结帧")
	}
	releaseSelection(live)
	if snapshot != frame || snapshot.Image == nil || len(snapshot.Image.Pix) == 0 {
		t.Fatal("关窗释放破坏了在途读者已拿到的帧快照")
	}
	if snapshot.Image.Pix[0] != frame.Image.Pix[0] {
		t.Fatal("在途帧快照像素被改动")
	}
	if live.frameSnapshot() != nil {
		t.Fatal("关窗后新读者不应再拿到冻结帧")
	}
}

// TestReleaseSelectionConcurrentReadersSeeSnapshot 并发读取与关窗一起跑，
// 配合 -race 可检查锁外读 frame 的回归；普通运行也应无 panic 且全部看到一致结果。
func TestReleaseSelectionConcurrentReadersSeeSnapshot(t *testing.T) {
	live := &webSelectionSession{frame: synthFrame(64, 48), done: make(chan struct{})}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 500; j++ {
				if frame := live.frameSnapshot(); frame != nil {
					_ = frame.Image.Bounds()
				}
				data, _, _ := live.frameRGBA()
				if len(data) > 0 && len(data) != 64*48*4 {
					t.Errorf("帧直出长度异常：%d", len(data))
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		releaseSelection(live)
	}()
	wg.Wait()
	if live.frameSnapshot() != nil {
		t.Fatal("并发关窗后仍能拿到冻结帧")
	}
}

// TestReleasedSelectionRejectsNewOperations 验证关窗后编辑、长截图、录制和提交
// 都干净拒绝，不会因为冻结帧已断开而空指针或继续启动会话。
func TestReleasedSelectionRejectsNewOperations(t *testing.T) {
	shell, live, _ := newTestShell(t, false)
	releaseSelection(live)
	svc := &selectionService{shell: shell}
	rect := frameRect{X: 10, Y: 10, Width: 60, Height: 40}
	if _, err := svc.Commit(rect, "copy", "", false, 400, 300); err == nil {
		t.Fatal("关窗后 Commit 仍被接受")
	}
	if _, err := svc.EditSource(rect, "", "", 400, 300); err == nil {
		t.Fatal("关窗后 EditSource 仍被接受")
	}
	if _, err := svc.BeginVideo(rect, 400, 300); err == nil {
		t.Fatal("关窗后 BeginVideo 仍被接受")
	}
	if _, err := svc.BeginRecord(rect, false, 400, 300); err == nil {
		t.Fatal("关窗后 BeginRecord 仍被接受")
	}
	if ok, err := svc.BeginScroll(rect, 400, 300); err == nil || ok {
		t.Fatal("关窗后 BeginScroll 仍被接受")
	}
	if shell.editor != nil || shell.video != nil || shell.gif != nil || shell.scroll != nil {
		t.Fatal("关窗后的操作创建了会话")
	}
}

// TestReleaseSelectionPreservesParentEditorAndLongPreview 验证叠截子层关窗只
// 释放子层冻结帧，父层选区、编辑文档和长图预览仍完整可用。
func TestReleaseSelectionPreservesParentEditorAndLongPreview(t *testing.T) {
	shell, root, _ := newTestShell(t, false)
	rootFrame := root.frame
	doc := &editorDoc{token: "draft", source: synthFrame(12, 10).Image, done: make(chan struct{})}
	preview := &webScrollSession{token: "long", long: image.NewNRGBA(image.Rect(0, 0, 10, 50))}
	shell.editor, shell.scrollPreview = doc, preview
	parentWindow := &fakeClipWindow{shown: true}
	child := pushTestCapture(t, shell, parentWindow)

	shell.closeSelectionIf(child, "cancel")

	child.mu.Lock()
	childClosed, childFrame := child.closed, child.frame
	child.mu.Unlock()
	if !childClosed || childFrame != nil {
		t.Fatalf("子层释放不完整：closed=%v frame=%v", childClosed, childFrame != nil)
	}
	if shell.sel != root || root.closed || root.frameSnapshot() != rootFrame {
		t.Fatal("子层关窗误清了父层选区或冻结帧")
	}
	if shell.editor != doc || shell.scrollPreview != preview {
		t.Fatal("子层关窗误清了父层编辑稿或长图预览")
	}
	if doc.source == nil || len(doc.source.Pix) == 0 {
		t.Fatal("父层编辑文档像素被清掉")
	}
	if preview.long == nil || preview.long.Bounds().Dy() != 50 {
		t.Fatal("父层长图预览被清掉")
	}
	select {
	case <-doc.done:
		t.Fatal("父层编辑文档被关闭")
	default:
	}
	if data, w, h := root.frameRGBA(); w != 400 || h != 300 || len(data) != 400*300*4 {
		t.Fatalf("父层冻结帧不再可读：%dx%d %d 字节", w, h, len(data))
	}
	if !parentWindow.IsVisible() {
		t.Fatal("父层窗口没有恢复显示")
	}
}

// TestDeliverPendingFrameClearsJobReference 记录后台取帧任务的生命周期：
// 交付后会话不再持有 job，关窗后也不持有冻结帧。
func TestDeliverPendingFrameClearsJobReference(t *testing.T) {
	frame := synthFrame(4, 3)
	job := &selectionCaptureJob{done: make(chan struct{}), frame: frame, regionsCh: make(chan []windowRegion, 1)}
	close(job.done)
	live := &webSelectionSession{done: make(chan struct{}), frameReady: make(chan struct{}), frameJob: job}
	if err := deliverPendingFrame(live, job, frame.Screens); err != nil {
		t.Fatalf("交付冻结帧失败：%v", err)
	}
	live.mu.Lock()
	gotFrame, gotJob := live.frame, live.frameJob
	live.mu.Unlock()
	if gotFrame != frame || gotJob != nil {
		t.Fatalf("交付后帧=%v job=%v", gotFrame == frame, gotJob != nil)
	}
	releaseSelection(live)
	live.mu.Lock()
	gotFrame, gotJob = live.frame, live.frameJob
	live.mu.Unlock()
	if gotFrame != nil || gotJob != nil {
		t.Fatalf("关窗后仍持有帧=%v job=%v", gotFrame != nil, gotJob != nil)
	}
}
