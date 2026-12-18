package main

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// —— 定向粘贴 ——
// 呼出剪贴板窗时记下当时的前台窗口；粘贴时把内容复制好、收起窗口，
// 再把焦点还给那个窗口并送一次 Ctrl+V。粘不了就老实说，不假装粘上了。

// clipPasteTarget 是呼出剪贴板窗前的那个窗口。
type clipPasteTarget struct {
	hwnd int
	pid  int
}

// queryForegroundTarget 让 gdi-capture.exe --fg 报一次前台窗口与它的进程号。
// 报的是本进程自己的窗口就当作没有：那说明是先点了剪贴板窗才记的。
func queryForegroundTarget(helper string) (int, int) {
	if helper == "" {
		return 0, 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	out, err := hideHelper(exec.CommandContext(ctx, helper, "--fg")).Output()
	if err != nil {
		return 0, 0
	}
	fields := strings.Fields(string(out))
	if len(fields) != 2 {
		return 0, 0
	}
	hwnd, err1 := strconv.Atoi(fields[0])
	pid, err2 := strconv.Atoi(fields[1])
	if err1 != nil || err2 != nil || hwnd <= 0 || pid <= 0 {
		return 0, 0
	}
	if pid == os.Getpid() {
		return 0, 0
	}
	return hwnd, pid
}

// rememberClipboardTarget 在开剪贴板窗前记下前台窗口。
// --fg 是 gdi-capture.exe 的子命令，不能拿 wgc 取帧组件来问。
func (s *webShell) rememberClipboardTarget() {
	helper, err := s.gdiHelperPath()
	if err != nil {
		return
	}
	hwnd, pid := queryForegroundTarget(helper)
	s.clipTargetMu.Lock()
	s.clipTarget = clipPasteTarget{hwnd: hwnd, pid: pid}
	s.clipTargetMu.Unlock()
}

// clipboardPasteTarget 读回上次记下的窗口。
func (s *webShell) clipboardPasteTarget() clipPasteTarget {
	s.clipTargetMu.Lock()
	defer s.clipTargetMu.Unlock()
	return s.clipTarget
}

// pasteToTarget 收起剪贴板窗、把焦点还给原窗口并送一次 Ctrl+V。
// 返回是否真的粘上、给用户看的话、以及诊断用的原因。
func (svc *clipboardService) pasteToTarget() (bool, string, string) {
	shell := svc.shell
	if shell == nil {
		return false, "已复制，请在目标窗口按 Ctrl+V", "no-shell"
	}
	target := shell.clipboardPasteTarget()
	if target.hwnd <= 0 || target.pid <= 0 {
		return false, "已复制；没有可恢复的前台窗口，请自行粘贴", "no-foreground"
	}
	helper := svc.currentRecorder()
	if helper == nil {
		return false, "已复制；剪贴板记录没在跑，请按 Ctrl+V", "no-service"
	}
	// 先把自己收起来，否则前台还是剪贴板窗，键会打到自己身上。
	_ = svc.hideWindow()
	reply, err := helper.send(map[string]any{"cmd": "paste", "hwnd": target.hwnd, "pid": target.pid})
	if err != nil {
		return false, "已复制；没能自动粘贴，请按 Ctrl+V", "error"
	}
	if reply.Pasted {
		return true, "已粘贴到刚才的窗口", reply.Reason
	}
	return false, "已复制；目标窗口不接受粘贴，请按 Ctrl+V", reply.Reason
}
