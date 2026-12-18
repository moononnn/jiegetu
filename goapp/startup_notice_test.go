package main

import (
	"testing"
	"time"
)

type noticeCall struct {
	id    string
	title string
	body  string
}

func stubSystemNotices(t *testing.T) chan noticeCall {
	t.Helper()
	old := showSystemNotice
	calls := make(chan noticeCall, 4)
	showSystemNotice = func(id, title, body string, _ func()) error {
		calls <- noticeCall{id: id, title: title, body: body}
		return nil
	}
	t.Cleanup(func() { showSystemNotice = old })
	return calls
}

func waitNotice(t *testing.T, calls chan noticeCall) noticeCall {
	t.Helper()
	select {
	case call := <-calls:
		return call
	case <-time.After(time.Second):
		t.Fatal("等不到系统提示")
		return noticeCall{}
	}
}

func TestNoticeStarted(t *testing.T) {
	calls := stubSystemNotices(t)
	shell := &webShell{}
	shell.noticeStarted()
	call := waitNotice(t, calls)
	if call.title != "截个图已启动" || call.body == "" {
		t.Fatalf("启动提示 = %+v", call)
	}
}

func TestSecondInstanceOnlyNotifies(t *testing.T) {
	calls := stubSystemNotices(t)
	shell := &webShell{}
	shell.showFromSecondInstance()
	call := waitNotice(t, calls)
	if call.title != "截个图已在运行" {
		t.Fatalf("重复启动提示 = %+v", call)
	}
	if shell.win != nil {
		t.Fatal("重复启动不该开设置窗")
	}
}
