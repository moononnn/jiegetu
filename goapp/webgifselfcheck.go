package main

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
)

// gifSelfCheck 是开发期自检：真截一帧、起 GIF 录制、录两秒、停止，
// 只核对生成的字节与尺寸（不写文件、不碰剪贴板），然后取消退出。
func (s *webShell) gifSelfCheck() {
	logPath := filepath.Join(os.TempDir(), "jiegetu-gif-selfcheck.log")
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
			live.rememberViewport(innerW, innerH)
			svc := &selectionService{shell: s}
			result, err := svc.BeginRecord(frameRect{X: 300, Y: 300, Width: 400, Height: 300}, false, innerW, innerH)
			if err != nil {
				say("起录制失败：%v", err)
				mygo.App.Quit()
				return
			}
			say("录制就绪：%v", result)
			if session := s.gif; session != nil && session.win != nil {
				if text, err := session.win.Page().Eval("document.body.innerText.slice(0,60)"); err == nil {
					say("浮条内容：%v", text)
				}
			}
		})
		time.Sleep(1 * time.Second)
		s.postToMain(func() {
			if _, err := (&gifService{shell: s}).Action("start"); err != nil {
				say("开始录制失败：%v", err)
			} else {
				say("已开始录制")
			}
		})
		time.Sleep(2500 * time.Millisecond)
		s.postToMain(func() {
			if _, err := (&gifService{shell: s}).Action("stop"); err != nil {
				say("停止失败：%v", err)
			} else {
				say("已请求停止")
			}
		})
		time.Sleep(4 * time.Second)
		s.postToMain(func() {
			session := s.gif
			if session == nil {
				say("会话已经结束")
				mygo.App.Quit()
				return
			}
			payload, size := session.payload()
			say("结果：%d 字节 %dx%d 时长 %dms 头=%s", size, payload.Width, payload.Height, payload.ElapsedMs, payload.Bytes[:8])
			// 再验一次剪辑：两帧纯色重编码，看 finish 能不能出新 GIF。
			svc := &gifService{shell: s}
			if begun, err := svc.Edit("begin", map[string]any{"sourceId": payload.SourceID, "width": payload.Width, "height": payload.Height, "frames": 2, "durationMs": 200}); err != nil {
				say("编辑 begin 失败：%v", err)
			} else {
				token, _ := begun["token"].(string)
				say("编辑 begin 成功：%s", token[:8])
				makeFrame := func(r, g, b uint8) string {
					raw := make([]byte, payload.Width*payload.Height*4)
					for i := 0; i < len(raw); i += 4 {
						raw[i], raw[i+1], raw[i+2], raw[i+3] = r, g, b, 255
					}
					return base64.StdEncoding.EncodeToString(raw)
				}
				_, errFrame := svc.Edit("frame", map[string]any{"token": token, "rgba": makeFrame(220, 40, 60), "elapsedMs": 0})
				_, errFrame2 := svc.Edit("frame", map[string]any{"token": token, "rgba": makeFrame(30, 90, 200), "elapsedMs": 100})
				say("写两帧：%v / %v", errFrame, errFrame2)
				if done, err := svc.Edit("finish", map[string]any{"token": token}); err != nil {
					say("编辑 finish 失败：%v", err)
				} else {
					_, newSize := session.payload()
					say("编辑 finish 成功：%v，新 GIF %d 字节", done, newSize)
				}
			}
			_, _ = (&gifService{shell: s}).Action("cancel")
			mygo.App.Quit()
		})
	}()
}
