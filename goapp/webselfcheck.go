package main

import (
	"log"
	"time"

	"github.com/egoist/mygo"
)

// captureSelfCheck 是开发期的自检：起一次真实截图，等选区页画好冻结帧，
// 只读页面状态（不写任何像素文件），然后退出。它仍会真实采一帧桌面，
// 只在显式传 -capture-selfcheck 时运行。
func (s *webShell) captureSelfCheck() {
	go func() {
		time.Sleep(2 * time.Second)
		s.postToMain(func() { s.startCaptureFlow() })
		time.Sleep(3 * time.Second)
		s.postToMain(func() {
			live := s.sel
			if live == nil || live.win == nil {
				message, isErr := s.currentStatus()
				log.Printf("selfcheck: 选区窗没有起来（%v）状态：%s", isErr, message)
				mygo.App.Quit()
				return
			}
			queries := map[string]string{
				"图片宽度":  "String(document.querySelector('#desktop')?.naturalWidth ?? 0)",
				"图片高度":  "String(document.querySelector('#desktop')?.naturalHeight ?? 0)",
				"提示":    "String(document.querySelector('#hint')?.textContent ?? '')",
				"工具条可见": "String(!document.querySelector('#actions')?.hidden)",
				"视口":    "window.innerWidth + 'x' + window.innerHeight",
			}
			for label, js := range queries {
				value, err := live.win.Page().Eval(js)
				if err != nil {
					log.Printf("selfcheck %s: %v", label, err)
					continue
				}
				log.Printf("selfcheck %s: %v", label, value)
			}
			s.closeSelection("selfcheck")
			mygo.App.Quit()
		})
	}()
}
