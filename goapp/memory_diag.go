package main

import "runtime"

// recordMemory 把 Go 堆的关键数值写进诊断，用来观察大图操作后内存有没有还回去。
// 单位 MB，只作量级参考，不是 OS 口径的进程内存。
func recordMemory(event string) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	diag.Record(event, map[string]any{
		"heapAllocMB":    int64(m.HeapAlloc >> 20),
		"heapInuseMB":    int64(m.HeapInuse >> 20),
		"heapReleasedMB": int64(m.HeapReleased >> 20),
		"sysMB":          int64(m.Sys >> 20),
	})
}
