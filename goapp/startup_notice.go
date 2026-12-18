package main

import (
	"github.com/egoist/mygo"
)

// 启动与重复启动的系统提示：正常启动不弹设置窗，只在托盘里冒一条小提示。
// 点提示才去开设置窗。测试里换掉 showSystemNotice，免得真弹系统通知。

var showSystemNotice = func(id, title, body string, onClick func()) error {
	note := mygo.NewNotification(mygo.NotificationOptions{ID: id, Title: title, Body: body})
	if onClick != nil {
		note.OnClick(onClick)
	}
	return note.Show()
}

func (s *webShell) openSettingsFromNotice() {
	mygo.RunOnMain(func() {
		if s.quitting {
			return
		}
		_ = s.openSettingsWindow("settings")
	})
}

// noticeStarted 正常启动后提示一次「截个图已启动」。
func (s *webShell) noticeStarted() {
	go func() {
		if s.quitting {
			return
		}
		_ = showSystemNotice("jiegetu-started", "截个图已启动", "在系统托盘待命，点托盘图标打开设置", s.openSettingsFromNotice)
	}()
}

// noticeAlreadyRunning 已经开着时又双击快捷图标：不弹设置窗，只提示一下。
func (s *webShell) noticeAlreadyRunning() {
	go func() {
		if s.quitting {
			return
		}
		_ = showSystemNotice("jiegetu-running", "截个图已在运行", "在系统托盘待命，点托盘图标打开设置", s.openSettingsFromNotice)
	}()
}
