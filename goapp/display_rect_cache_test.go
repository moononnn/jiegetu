package main

import (
	"errors"
	"image"
	"slices"
	"sync"
	"testing"
	"time"
)

// TestDisplayRectCacheColdFallsBackThenHits 验证首次无缓存时同步枚举一次并写入快照，
// 之后命中不再枚举。
func TestDisplayRectCacheColdFallsBackThenHits(t *testing.T) {
	primary := image.Rect(0, 0, 1920, 1080)
	secondary := image.Rect(1920, 0, 3840, 1080)
	enumerated := 0
	cache := newDisplayRectCache(func() ([]image.Rectangle, error) {
		enumerated++
		return []image.Rectangle{primary, secondary}, nil
	})
	first, err := cache.snapshot()
	if err != nil {
		t.Fatalf("首次快照失败：%v", err)
	}
	if enumerated != 1 {
		t.Fatalf("首次应同步枚举 1 次，实际 %d 次", enumerated)
	}
	if !sameDesktopTopology(first, []image.Rectangle{primary, secondary}) {
		t.Fatalf("首次快照矩形 = %v", first)
	}
	for i := 0; i < 3; i++ {
		hit, err := cache.snapshot()
		if err != nil {
			t.Fatalf("命中快照失败：%v", err)
		}
		if enumerated != 1 {
			t.Fatalf("命中时不应再枚举，第 %d 次后枚举 %d 次", i+1, enumerated)
		}
		if !sameDesktopTopology(hit, []image.Rectangle{primary, secondary}) {
			t.Fatalf("命中快照矩形 = %v", hit)
		}
	}
}

// TestDisplayRectCacheReturnsPrivateCopy 验证改返回值不会污染缓存，缓存也不持有
// 枚举函数自己的切片。
func TestDisplayRectCacheReturnsPrivateCopy(t *testing.T) {
	original := image.Rect(0, 0, 1920, 1080)
	shared := []image.Rectangle{original}
	cache := newDisplayRectCache(func() ([]image.Rectangle, error) { return shared, nil })
	first, err := cache.snapshot()
	if err != nil {
		t.Fatalf("首次快照失败：%v", err)
	}
	first[0] = image.Rect(5, 5, 6, 6)
	if shared[0] != original {
		t.Fatalf("缓存直接保存了枚举返回的切片：%v", shared)
	}
	second, err := cache.snapshot()
	if err != nil {
		t.Fatalf("第二次快照失败：%v", err)
	}
	if len(second) != 1 || second[0] != original {
		t.Fatalf("改写返回值污染了缓存：%v", second)
	}
	second[0] = image.Rect(1, 1, 2, 2)
	third, err := cache.snapshot()
	if err != nil {
		t.Fatalf("第三次快照失败：%v", err)
	}
	if len(third) != 1 || third[0] != original {
		t.Fatalf("再次改写返回值污染了缓存：%v", third)
	}
}

// TestDisplayRectCacheInvalidateRefreshes 验证作废（显示器变化/校验不一致）后
// 下一次快照重新枚举，拿到新拓扑，再之后又是命中。
func TestDisplayRectCacheInvalidateRefreshes(t *testing.T) {
	current := []image.Rectangle{image.Rect(0, 0, 1920, 1080)}
	enumerated := 0
	cache := newDisplayRectCache(func() ([]image.Rectangle, error) {
		enumerated++
		return slices.Clone(current), nil
	})
	if _, err := cache.snapshot(); err != nil {
		t.Fatalf("首次快照失败：%v", err)
	}
	if enumerated != 1 {
		t.Fatalf("首次应枚举 1 次，实际 %d 次", enumerated)
	}
	current = []image.Rectangle{image.Rect(0, 0, 2560, 1440), image.Rect(2560, 0, 4480, 1440)}
	cache.invalidate()
	updated, err := cache.snapshot()
	if err != nil {
		t.Fatalf("作废后快照失败：%v", err)
	}
	if enumerated != 2 {
		t.Fatalf("作废后应重新枚举 1 次（累计 2 次），实际 %d 次", enumerated)
	}
	if !sameDesktopTopology(updated, current) {
		t.Fatalf("作废后快照没有跟上新拓扑：%v", updated)
	}
	if _, err := cache.snapshot(); err != nil {
		t.Fatalf("刷新后快照失败：%v", err)
	}
	if enumerated != 2 {
		t.Fatalf("刷新后应重新命中，实际枚举 %d 次", enumerated)
	}
}

// TestDisplayRectCacheEnumerationErrorIsNotCached 验证枚举失败照旧返回错误（走原顺序路径），
// 且失败不会被缓存，下一次还会重新枚举。
func TestDisplayRectCacheEnumerationErrorIsNotCached(t *testing.T) {
	fail := true
	enumerated := 0
	rects := []image.Rectangle{image.Rect(0, 0, 800, 600)}
	cache := newDisplayRectCache(func() ([]image.Rectangle, error) {
		enumerated++
		if fail {
			return nil, errors.New("枚举失败")
		}
		return slices.Clone(rects), nil
	})
	if got, err := cache.snapshot(); err == nil {
		t.Fatalf("枚举失败应返回错误，却拿到 %v", got)
	}
	fail = false
	got, err := cache.snapshot()
	if err != nil {
		t.Fatalf("恢复后快照失败：%v", err)
	}
	if enumerated != 2 {
		t.Fatalf("失败后应重试枚举（累计 2 次），实际 %d 次", enumerated)
	}
	if !sameDesktopTopology(got, rects) {
		t.Fatalf("恢复后快照矩形 = %v", got)
	}
}

// TestDisplayRectCacheConcurrentReadWrite 在 -race 下核对快照读写不竞态。
func TestDisplayRectCacheConcurrentReadWrite(t *testing.T) {
	rects := []image.Rectangle{image.Rect(0, 0, 1920, 1080)}
	cache := newDisplayRectCache(func() ([]image.Rectangle, error) { return slices.Clone(rects), nil })
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				got, err := cache.snapshot()
				if err != nil || !sameDesktopTopology(got, rects) {
					t.Errorf("并发快照失败：%v / %v", got, err)
					return
				}
				if worker%2 == 0 {
					cache.invalidate()
				}
			}
		}(worker)
	}
	wg.Wait()
}

// TestStalePlainDisplayCacheSnapshotRejectedByTopologyCheck 验证缓存快照绕不过真实拓扑校验：
// 处于快照里的旧矩形会被交给取帧结果做比对，真实枚举出的帧屏对不上就拒帧，
// 同时丢掉过期快照，下一次快照重新枚举出真实拓扑。
func TestStalePlainDisplayCacheSnapshotRejectedByTopologyCheck(t *testing.T) {
	_ = stubDiagFile(t)
	previous := plainCaptureDisplayRects
	osRects := []image.Rectangle{image.Rect(0, 0, 1920, 1080)}
	enumerated := 0
	plainCaptureDisplayRects = newDisplayRectCache(func() ([]image.Rectangle, error) {
		enumerated++
		return slices.Clone(osRects), nil
	})
	t.Cleanup(func() { plainCaptureDisplayRects = previous })

	cached, err := plainCaptureDisplayRects.snapshot()
	if err != nil {
		t.Fatalf("首次快照失败：%v", err)
	}
	if enumerated != 1 {
		t.Fatalf("首次应枚举 1 次，实际 %d 次", enumerated)
	}

	// 显示器换了：真实枚举（取帧任务里的）是新拓扑，快照还是旧的。
	fresh := []image.Rectangle{image.Rect(0, 0, 2560, 1440)}
	osRects = fresh
	frame := &desktopFrame{
		Bounds:  fresh[0],
		Image:   image.NewNRGBA(image.Rect(0, 0, 2560, 1440)),
		Screens: slices.Clone(fresh),
	}
	job := &selectionCaptureJob{
		done:      make(chan struct{}),
		frame:     frame,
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
	shell.completePendingSelection(live, job, cached, "")

	live.mu.Lock()
	closed, attached := live.closed, live.frame != nil
	live.mu.Unlock()
	if !closed || attached {
		t.Fatalf("过期快照放行了拓扑不一致的帧：closed=%v attached=%v", closed, attached)
	}
	if status, isErr := shell.currentStatus(); !isErr || status == "" {
		t.Fatalf("拒帧后应报错误状态：%q / %v", status, isErr)
	}

	refreshed, err := plainCaptureDisplayRects.snapshot()
	if err != nil {
		t.Fatalf("拒帧后快照失败：%v", err)
	}
	if enumerated != 2 {
		t.Fatalf("拒帧后应丢掉过期快照并重新枚举（累计 2 次），实际 %d 次", enumerated)
	}
	if !sameDesktopTopology(refreshed, fresh) {
		t.Fatalf("重新枚举的快照不是真实拓扑：%v", refreshed)
	}
	// 等 closeSelectionIf 的延迟内存归还收尾，避免它在测试恢复诊断记录器后才写。
	time.Sleep(200 * time.Millisecond)
}
