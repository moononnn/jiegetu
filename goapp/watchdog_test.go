package main

import (
	"testing"
	"time"
)

func TestFreezeWatchdogExitsOnlyAfterConsecutiveMisses(t *testing.T) {
	var exits []int
	var events []string
	wd := &freezeWatchdog{
		limit:  3,
		probe:  func() bool { return false },
		record: func(event string, _ map[string]any) { events = append(events, event) },
		exit:   func(code int) { exits = append(exits, code) },
	}
	if wd.step() || wd.step() || len(exits) != 0 || len(events) != 0 {
		t.Fatalf("没到上限就退出了：exits=%v events=%v strikes=%d", exits, events, wd.strikes)
	}
	if !wd.step() {
		t.Fatal("连续失败到上限应触发强制退出")
	}
	if len(exits) != 1 || exits[0] != 1 {
		t.Fatalf("退出码不对：%v", exits)
	}
	if len(events) != 1 || events[0] != "watchdog-exit" {
		t.Fatalf("诊断事件不对：%v", events)
	}
}

func TestFreezeWatchdogResetsStrikesWhenPageAnswers(t *testing.T) {
	answers := []bool{false, false, true, false, false}
	index := 0
	var exits []int
	wd := &freezeWatchdog{
		limit: 3,
		probe: func() bool { ok := answers[index]; index++; return ok },
		exit:  func(code int) { exits = append(exits, code) },
	}
	for range answers {
		if wd.step() {
			t.Fatalf("应答复后失败计数要清零，不该退出：strikes=%d exits=%v", wd.strikes, exits)
		}
	}
	if wd.strikes != 2 || len(exits) != 0 {
		t.Fatalf("应答后计数应回到 0 再累计为 2：strikes=%d exits=%v", wd.strikes, exits)
	}
}

func TestFreezeWatchdogWithoutSelectionSessionIsNotHung(t *testing.T) {
	shell := &webShell{}
	if !shell.watchdogProbe(50 * time.Millisecond) {
		t.Fatal("没有选区会话时不该判成卡死")
	}
	// 有会话但没有窗口（测试夹具）时也当它活着，不能误杀。
	shell.sel = &webSelectionSession{}
	if !shell.watchdogProbe(50 * time.Millisecond) {
		t.Fatal("没有窗口的选区会话不该判成卡死")
	}
}
