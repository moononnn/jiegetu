package main

import (
	"image"
	"runtime"
	"testing"
)

// 模拟迟到回调仍持有会话的情形。只量 Go 堆，不把运行时波动作为通过门槛。
func TestSelectionRelease4KHeap(t *testing.T) {
	heap := func() int64 {
		runtime.GC()
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		return int64(stats.HeapAlloc)
	}
	base := heap()
	live := &webSelectionSession{frame: &desktopFrame{Image: image.NewNRGBA(image.Rect(0, 0, 3840, 2160))}}
	open := heap()
	releaseSelection(live)
	closed := heap()
	runtime.KeepAlive(live)
	t.Logf("4K Go heap delta: open %.2f MiB, closed %.2f MiB", float64(open-base)/(1<<20), float64(closed-base)/(1<<20))
	if live.frame != nil {
		t.Fatal("closed session retained the 4K frame")
	}
}
