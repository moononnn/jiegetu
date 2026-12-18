package main

import (
	"log"
	"os"
	"time"

	"github.com/egoist/mygo"
)

// clipboardSelfCheck 是开发期自检：打开剪贴板历史窗，把页面截成 PNG，
// 读几个页面状态后退出。截的是本应用自己的窗口，不是桌面。
func (s *webShell) clipWindowWindow() *mygo.Window {
	cw := s.clipboard().window()
	if cw == nil {
		return nil
	}
	if real, ok := cw.api.(*mygo.Window); ok {
		return real
	}
	return nil
}

func (s *webShell) clipboardSelfCheck(path string) {
	go func() {
		time.Sleep(1500 * time.Millisecond)
		s.postToMain(func() {
			if err := s.openClipboardHistory(); err != nil {
				log.Printf("clipboard selfcheck: 打开失败：%v", err)
				mygo.App.Quit()
			}
		})
		time.Sleep(4 * time.Second)
		s.postToMain(func() {
			win := s.clipWindowWindow()
			if win == nil {
				log.Print("clipboard selfcheck: 窗口没有起来")
				mygo.App.Quit()
				return
			}
			for label, js := range map[string]string{
				"标题": "String(document.title)",
				"行数": "String(document.querySelectorAll('[data-id], .clip-row, li').length)",
				"状态": "String(document.body.innerText.slice(0, 120))",
				"可见": "String(document.visibilityState)",
			} {
				value, err := win.Page().Eval(js)
				if err != nil {
					log.Printf("clipboard selfcheck %s: %v", label, err)
					continue
				}
				log.Printf("clipboard selfcheck %s: %v", label, value)
			}
			if path != "" {
				if data, err := win.CapturePage(); err == nil {
					if err := os.WriteFile(path, data, 0o644); err != nil {
						log.Printf("clipboard selfcheck: 写图失败：%v", err)
					} else {
						log.Printf("clipboard selfcheck: 已写入 %s", path)
					}
				} else {
					log.Printf("clipboard selfcheck: 截图失败：%v", err)
				}
			}
			mygo.App.Quit()
		})
	}()
}
