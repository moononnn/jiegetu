package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"

	"goapp/internal/store"
)

// clipRecSelfCheck 是开发期自检：打开记录、写入一条标记文本、等监听把
// 它记进隔离库，只读库里的最新几行然后退出。它只动开发用的隔离库与
// 系统剪贴板（写入一条无害标记），不读任何已有剪贴板内容之外的隐私数据。
func (s *webShell) clipRecSelfCheck() {
	logPath := filepath.Join(os.TempDir(), "jiegetu-cliprec-selfcheck.log")
	_ = os.Remove(logPath)
	say := func(format string, args ...any) {
		line := time.Now().Format("15:04:05.000") + " " + fmt.Sprintf(format, args...) + "\n"
		f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		_, _ = f.WriteString(line)
		_ = f.Close()
	}
	go func() {
		time.Sleep(1 * time.Second)
		s.postToMain(func() {
			next := s.profile.state
			next.Clipboard.Enabled = true
			next.Clipboard.Paused = false
			if err := s.saveSettings(next); err != nil {
				say("写设置失败：%v", err)
				mygo.App.Quit()
				return
			}
			say("设置已开启记录")
			if err := s.clipboard().startRecorder(); err != nil {
				say("起监听失败：%v", err)
				mygo.App.Quit()
				return
			}
			say("监听已开始")
		})
		time.Sleep(3 * time.Second)
		// 用子进程写剪贴板：本进程的 OLE 句柄会与监听自己撞车，真实场景也是别的程序来写。
		// 剪贴板偶发被占，重试几次再算失败。
		wrote := false
		for attempt := 0; attempt < 8 && !wrote; attempt++ {
			cmd := exec.Command("pwsh", "-NoProfile", "-Command", "Set-Clipboard -Value 'jiegetu-cliprec-selfcheck-标记'")
			if err := cmd.Run(); err == nil {
				wrote = true
				break
			}
			time.Sleep(400 * time.Millisecond)
		}
		if wrote {
			say("已通过子进程写入标记文本")
		} else {
			say("写剪贴板失败：连续重试都没成功")
		}
		time.Sleep(3 * time.Second)
		s.postToMain(func() {
			svc := s.clipboard()
			st, err := svc.db()
			if err != nil {
				say("打开库失败：%v", err)
			} else {
				result, err := st.ListTextHistory(context.Background(), store.ListFilter{PageSize: 5})
				if err != nil {
					say("列表失败：%v", err)
				} else {
					say("共 %d 条", result.Total)
					for i, row := range result.Rows {
						if i >= 3 {
							break
						}
						say("第%d行 kind=%s source=%s preview=%q", i+1, row.Kind, row.Source, row.Preview)
					}
				}
			}
			svc.stopRecorder()
			say("已收监听，退出")
			mygo.App.Quit()
		})
	}()
}
