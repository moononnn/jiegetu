package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

// 退出原因随 beforeQuit 落诊断：没标记归 app-quit，标记过的报标记值（只认第一个），
// 系统关机／注销走 session-end。
func TestBeforeQuitRecordsExitSource(t *testing.T) {
	readEvents := stubDiagFile(t)

	shell, _ := newWebTrayTestShell(t, "F1")
	shell.beforeQuit(&mygo.QuitEvent{})

	marked, _ := newWebTrayTestShell(t, "F1")
	marked.markQuitSource("tray-menu")
	marked.markQuitSource("cli")
	marked.beforeQuit(&mygo.QuitEvent{})

	session, _ := newWebTrayTestShell(t, "F1")
	session.beforeQuit(&mygo.QuitEvent{SessionEnding: true})

	var got []string
	for _, ev := range readEvents() {
		if ev["event"] == "app-quit" {
			got = append(got, fmt.Sprint(ev["source"]))
		}
	}
	want := []string{"app-quit", "tray-menu", "session-end"}
	if len(got) != len(want) {
		t.Fatalf("app-quit 事件 = %v，want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("app-quit 事件 = %v，want %v", got, want)
		}
	}
}

// 子进程用：在隔离配置目录里接上崩溃留痕，然后故意 panic。
func TestCrashTraceChild(t *testing.T) {
	if os.Getenv("JIEGETU_CRASH_TRACE_CHILD") != "1" {
		return
	}
	root := os.Getenv("JIEGETU_CRASH_TRACE_ROOT")
	userConfigDir = func() (string, error) { return root, nil }
	isolateProfile = true
	if _, err := installCrashTrace(); err != nil {
		fmt.Println("install crash trace:", err)
		os.Exit(3)
	}
	panic("boom-crash-trace")
}

// Go 运行时致命输出要真的落进诊断目录的 crash-YYYY-MM-DD.log。
func TestInstallCrashTraceWritesPanicOutput(t *testing.T) {
	root := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashTraceChild$")
	cmd.Env = append(os.Environ(),
		"JIEGETU_CRASH_TRACE_CHILD=1",
		"JIEGETU_CRASH_TRACE_ROOT="+root,
	)
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("子进程应 panic 非零退出；输出：%s", out)
	}
	file := filepath.Join(root, previewProfileDir, "diagnostics", "crash-"+time.Now().Format("2006-01-02")+".log")
	data, readErr := os.ReadFile(file)
	if readErr != nil {
		t.Fatalf("没有崩溃留痕文件 %s：%v；子进程输出：%s", file, readErr, out)
	}
	text := string(data)
	if !strings.Contains(text, "boom-crash-trace") {
		t.Fatalf("崩溃留痕里没有 panic 文案：%q", text)
	}
	if !strings.Contains(text, "截个图") {
		t.Fatalf("崩溃留痕里没有启动头：%q", text)
	}
}
