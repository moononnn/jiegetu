package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
)

// scrollSelfCheck 是开发期自检：真截一帧、在同一块区域起长截图，
// 验证遮罩/浮条/原生采样是否就位，然后取消退出。它不滚动页面、不写文件。
func (s *webShell) scrollSelfCheck() {
	logPath := filepath.Join(os.TempDir(), "jiegetu-scroll-selfcheck.log")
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
		time.Sleep(2 * time.Second)
		s.postToMain(func() { s.startCaptureFlow() })
		time.Sleep(3 * time.Second)
		s.postToMain(func() {
			live := s.sel
			if live == nil || live.win == nil {
				message, _ := s.currentStatus()
				say("选区窗没起来：%s", message)
				mygo.App.Quit()
				return
			}
			width, _ := live.win.Page().Eval("window.innerWidth")
			height, _ := live.win.Page().Eval("window.innerHeight")
			innerW, _ := width.(float64)
			innerH, _ := height.(float64)
			svc := &selectionService{shell: s}
			ok, err := svc.BeginScroll(frameRect{X: 200, Y: 200, Width: 600, Height: 400}, innerW, innerH)
			if err != nil || !ok {
				say("起长截图失败：%v", err)
				mygo.App.Quit()
				return
			}
			say("长截图已开始，遮罩=%v 浮条=%v", live.frameSnapshot() != nil && s.scroll != nil && s.scroll.mask != nil, s.scroll != nil && s.scroll.bar != nil)
			if session := s.scroll; session != nil {
				if session.mask != nil {
					if ready, err := session.mask.Page().Eval("window.regionMaskReady === true"); err == nil {
						say("遮罩页面就绪：%v", ready)
					} else {
						say("读遮罩状态失败：%v", err)
					}
				}
				if session.bar != nil {
					if text, err := session.bar.Page().Eval("document.body.innerText.slice(0,80)"); err == nil {
						say("浮条内容：%v", text)
					}
				}
			}
		})
		time.Sleep(3 * time.Second)
		s.postToMain(func() {
			session := s.scroll
			if session == nil {
				say("会话已经结束")
				mygo.App.Quit()
				return
			}
			frame, err := (&selectionService{shell: s}).NativeFrame(session.token)
			if err != nil {
				say("采样失败：%v", err)
			} else {
				say("采样成功：%dx%d 数据 %d 字节", frame.Width, frame.Height, len(frame.Data))
			}
			_, _ = (&scrollBarService{shell: s}).Cancel()
			say("已取消长截图")
			time.Sleep(300 * time.Millisecond)
			mygo.App.Quit()
		})
	}()
}
