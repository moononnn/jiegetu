package main

import (
	"log"
	"os"
	"time"

	"github.com/egoist/mygo"
)

// capturePageAndQuit 是开发期无头核对：等设置页的 DOM 就绪、画好一帧，
// 再把窗口内容截成 PNG 写到 capturePagePath，然后退出。只读窗口像素。
func (s *webShell) capturePageAndQuit() {
	win := s.settingsWindow()
	if win == nil || win.IsDestroyed() {
		log.Print("capture: 没有设置窗")
		mygo.App.Quit()
		return
	}
	// 冷启动时 WebView2 初始化比固定延时长，等 DOM 就绪再截，避免截到空白页。
	win.Page().OnDOMReady(func() {
		go func() {
			time.Sleep(1500 * time.Millisecond)
			s.postToMain(func() {
				data, err := win.CapturePage()
				if err != nil {
					log.Print("capture: " + err.Error())
				} else if err := os.WriteFile(s.capturePagePath, data, 0o644); err != nil {
					log.Print("capture: " + err.Error())
				} else {
					log.Print("capture: 已写入 " + s.capturePagePath)
				}
				mygo.App.Quit()
			})
		}()
	})
	// 兜底：DOM 一直不就绪也要退出，别把进程挂住。
	go func() {
		time.Sleep(20 * time.Second)
		log.Print("capture: 等 DOM 超时，退出")
		mygo.App.Quit()
	}()
}
