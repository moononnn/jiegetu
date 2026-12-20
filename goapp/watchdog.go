package main

import (
	"context"
	"os"
	"time"

	"github.com/egoist/mygo"
)

// 卡死兜底：选区窗是一张全屏置顶窗口，选区页一旦不应答，用户会被一张点不动的
// 画面盖住整块屏幕，连退出都点不到。这里在后台定时探一探选区页还活着没有，
// 连续几次都不应答复就强制退出进程，把屏幕让出来。
// 只看“有没有回应”，不看“闲置多久”：选区窗开着等用户框选、长截图等着滚，都不算卡死。
const (
	watchdogTick       = time.Second
	watchdogProbeWait  = 1500 * time.Millisecond
	watchdogMaxStrikes = 8
)

// freezeWatchdog 数连续探测失败的次数；到上限就记诊断并强制退出。
type freezeWatchdog struct {
	strikes int
	limit   int
	probe   func() bool
	record  func(string, map[string]any)
	exit    func(int)
}

// step 执行一次探测；返回 true 表示已经触发强制退出。
func (w *freezeWatchdog) step() bool {
	if w.probe() {
		w.strikes = 0
		return false
	}
	w.strikes++
	if w.strikes < w.limit {
		return false
	}
	if w.record != nil {
		w.record("watchdog-exit", map[string]any{
			"strikes": w.strikes, "limit": w.limit, "probeWaitMs": watchdogProbeWait.Milliseconds(),
		})
	}
	if w.exit != nil {
		w.exit(1)
	}
	return true
}

// startFreezeWatchdog 在后台跑卡死兜底；只在选区会话还在时探测它自己的页面。
func startFreezeWatchdog(shell *webShell) {
	wd := &freezeWatchdog{
		limit:  watchdogMaxStrikes,
		probe:  func() bool { return shell.watchdogProbe(watchdogProbeWait) },
		record: diag.Record,
		exit:   os.Exit,
	}
	go func() {
		ticker := time.NewTicker(watchdogTick)
		defer ticker.Stop()
		for range ticker.C {
			if wd.step() {
				return
			}
		}
	}()
}

// watchdogProbe 探当前选区页还答不答话。Eval 本身要走主线程，所以主循环卡死
// 和选区页卡死都会在这里等不到回包而超时；没有选区会话时屏上没有该兜底的窗，算活着。
func (s *webShell) watchdogProbe(timeout time.Duration) bool {
	page := s.liveSelectionPage()
	if page == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, err := page.EvalContext(ctx, "1")
	return err == nil
}

// liveSelectionPage 取当前选区会话的页面；会话不在或窗口已销毁时返回 nil。
func (s *webShell) liveSelectionPage() *mygo.Page {
	s.layers.mu.Lock()
	live := s.sel
	s.layers.mu.Unlock()
	if live == nil {
		return nil
	}
	live.mu.Lock()
	closed, win := live.closed, live.win
	live.mu.Unlock()
	if closed || win == nil || win.IsDestroyed() {
		return nil
	}
	return win.Page()
}
