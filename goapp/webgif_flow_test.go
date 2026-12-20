package main

import (
	"testing"
)

// 点停止后立刻进 finishing：页面马上换成「正在生成 GIF…」，不再停在录制中。
func TestGIFStopEntersFinishing(t *testing.T) {
	s := &webShell{}
	g := &webGIFSession{mode: "recording", finish: make(chan struct{})}
	s.gif = g
	svc := &gifService{shell: s}
	if _, err := svc.Action("stop"); err != nil {
		t.Fatal(err)
	}
	if g.mode != "finishing" {
		t.Fatalf("mode = %q, want finishing", g.mode)
	}
	select {
	case <-g.finish:
	default:
		t.Fatal("stop 要通知采样循环收尾")
	}
}

// 预览先发数据，等页面回 preview-ready 才把浮条撑成面板；只撑一次。
func TestGIFPreviewRevealWaitsForPageReady(t *testing.T) {
	s := &webShell{}
	g := &webGIFSession{mode: "preview", inBar: true}
	s.gif = g
	svc := &gifService{shell: s}
	if g.inBar != true {
		t.Fatal("刚进预览时还在录制浮条里")
	}
	if _, err := svc.Action("preview-ready"); err != nil {
		t.Fatal(err)
	}
	if g.inBar {
		t.Fatal("页面回话后应已撑成预览面板")
	}
	// 编辑完成后再来一次 preview-ready 不能重新摆位。
	g.mode = "preview"
	if _, err := svc.Action("preview-ready"); err != nil {
		t.Fatal(err)
	}
}

// 生成中不允许重录：旧的编码还没结束，重录会抢同一段会话。
func TestGIFRetryRejectedWhileFinishing(t *testing.T) {
	s := &webShell{}
	g := &webGIFSession{mode: "finishing"}
	s.gif = g
	svc := &gifService{shell: s}
	if _, err := svc.Action("retry"); err == nil {
		t.Fatal("finishing 时应拒绝 retry")
	}
}
