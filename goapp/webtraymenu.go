package main

import (
	_ "embed"
	"errors"
	"fmt"
	"time"

	"github.com/egoist/mygo"
)

//go:embed webtraymenu.js
var webTrayMenuPreloadScript string

// —— 托盘快捷菜单 ——
// 原版是一扇 296 宽的无边框自绘小窗，从托盘图标旁边弹出，点外面收起。
// MyGo 的 Flyout 正好锚定托盘图标、失焦即关，行为跟系统菜单一致。

// trayMenuState 是页面要的最小状态：快捷键文案、能否完成长截图、有没有上一张，
// 以及剪贴板入口的副标题与相位。不含任何路径或历史内容。
type trayMenuState struct {
	HotkeyLabel      string `json:"hotkeyLabel"`
	HotkeyRegistered bool   `json:"hotkeyRegistered"`
	CanFinishScroll  bool   `json:"canFinishScroll"`
	HasLastFile      bool   `json:"hasLastFile"`
	ClipboardHotkey  string `json:"clipboardHotkey"`
	ClipboardEnabled bool   `json:"clipboardEnabled"`
	ClipboardPaused  bool   `json:"clipboardPaused"`
	// Recording 为真时首项换成「停止录制」：此刻正有可停的视频（recording/paused）或 GIF（recording）录制。
	Recording bool `json:"recording"`
}

var (
	trayMenuStateEvent  = mygo.NewEvent[trayMenuState]("tray-menu:state")
	trayMenuReopenEvent = mygo.NewEvent[trayMenuState]("tray-menu:reopen")
)

// trayMenuHost 是一条快捷菜单的生命周期；只由主线程碰。
type trayMenuHost struct {
	win   *mygo.Window
	ready bool
	// recording 是这扇菜单拿到的状态所绑定的录制会话；点「停止录制」只停这一场。
	recording trayRecordingBinding
}

// trayRecordingBinding 是一次状态快照看见的录制会话。只记会话指针，动作前复核它仍是同一个、仍在可停相位。
type trayRecordingBinding struct {
	video *videoSession
	gif   *webGIFSession
}

// trayMenuState 组装当前状态；读不到的部分给保守默认。
func (s *webShell) trayMenuState() trayMenuState {
	state, _ := s.trayMenuSnapshot()
	return state
}

// trayMenuSnapshot 同时给出页面状态和它绑定的录制会话，两者出自同一次读取。
func (s *webShell) trayMenuSnapshot() (trayMenuState, trayRecordingBinding) {
	state := s.profile.state
	clip := state.Clipboard
	video, gif := s.trayRecordingSession()
	return trayMenuState{
		HotkeyLabel:      acceleratorLabel(state.Hotkey),
		HotkeyRegistered: s.hk != nil && (s.lease == nil || s.lease.target != "shot"),
		CanFinishScroll:  s.scroll != nil,
		HasLastFile:      s.lastFile != "",
		ClipboardHotkey:  acceleratorLabel(clip.Hotkey),
		ClipboardEnabled: clip.Enabled,
		ClipboardPaused:  clip.Paused,
		Recording:        video != nil || gif != nil,
	}, trayRecordingBinding{video: video, gif: gif}
}

// trayRecordingSession 找此刻能「停止录制」的那场录制：视频只在 recording/paused，
// GIF 只在 recording；准备、收尾、预览、出错都不给停，也不把会话交出去。
func (s *webShell) trayRecordingSession() (video *videoSession, gif *webGIFSession) {
	if v := s.video; v != nil {
		v.mu.Lock()
		closed, mode := v.closed, v.mode
		v.mu.Unlock()
		if !closed && (mode == "recording" || mode == "paused") {
			video = v
		}
	}
	if video != nil {
		return video, nil
	}
	if g := s.gif; g != nil {
		g.mu.Lock()
		mode := g.mode
		g.mu.Unlock()
		if mode == "recording" {
			gif = g
		}
	}
	return nil, gif
}

// toggleTrayMenu 供托盘右键调用：开着就收起，没开就按当前状态弹出来。
func (s *webShell) toggleTrayMenu() {
	if s.trayMenu != nil {
		s.closeTrayMenu()
		return
	}
	// 右键托盘图标时系统可能先把菜单当「点外面」关掉，再送来这次右键；
	// 刚关掉的 350ms 内不再重开，避免一按就闪一下又开。
	if !s.trayMenuClosedAt.IsZero() && time.Since(s.trayMenuClosedAt) < 350*time.Millisecond {
		return
	}
	s.openTrayMenu()
}

// openTrayMenu 建一扇新的快捷菜单，先不显示，等页面报到 ready 再亮。
func (s *webShell) openTrayMenu() {
	if s.trayNative == nil || s.trayMenu != nil {
		return
	}
	win := mygo.NewFlyout(mygo.FlyoutOptions{
		Tray:       s.trayNative,
		Placement:  mygo.PlacementBottom,
		Gap:        6,
		Width:      296,
		Height:     348,
		FitContent: true,
		MinHeight:  200,
		MaxHeight:  620,
		Focusable:  true,
		Shadow:     true,
		Hidden:     true,
		URL:        "/renderer/tray-menu.html",
		Page: mygo.PageOptions{
			PreloadScript: webTrayMenuPreloadScript,
		},
	})
	if win == nil {
		return
	}
	host := &trayMenuHost{win: win}
	s.trayMenu = host
	clear := func() {
		if s.trayMenu == host {
			s.trayMenu = nil
			s.trayMenuClosedAt = time.Now()
		}
	}
	win.OnClose(func(e *mygo.CloseEvent) { clear() })
	win.OnClosed(func() { clear() })
	// 页面迟迟不报到 ready 就别留一扇看不见的窗：8 秒后自行收掉。
	go func() {
		time.Sleep(8 * time.Second)
		if s.trayMenu == host && !host.ready {
			s.closeTrayMenu()
		}
	}()
}

// closeTrayMenu 收起并销毁当前菜单；没有就什么都不做。
func (s *webShell) closeTrayMenu() {
	host := s.trayMenu
	if host == nil {
		return
	}
	s.trayMenu = nil
	s.trayMenuClosedAt = time.Now()
	if host.win != nil && !host.win.IsDestroyed() {
		host.win.Close()
	}
}

// trayMenuSettings 是菜单里「设置/帮助」的落地入口；测试替换掉，免得真建窗。
var trayMenuSettings = func(shell *webShell, section string) { _ = shell.openSettingsWindow(section) }

// trayMenuService 是快捷菜单页（原 window.trayMenu）对应的桥服务。
type trayMenuService struct {
	shell *webShell
}

// State 是页面打开时的第一条请求。顺手把这扇菜单的状态与录制会话绑在一起。
func (svc *trayMenuService) State() trayMenuState {
	shell := svc.shell
	state, bound := shell.trayMenuSnapshot()
	if host := shell.trayMenu; host != nil {
		host.recording = bound
	}
	return state
}

// Ready 由页面在状态落到 DOM 后调用：这时才显示，避免先露一块白底。
func (svc *trayMenuService) Ready() bool {
	shell := svc.shell
	host := shell.trayMenu
	if host == nil || host.win == nil {
		return false
	}
	if host.ready {
		return true
	}
	host.ready = true
	state, bound := shell.trayMenuSnapshot()
	host.recording = bound
	_ = trayMenuStateEvent.EmitPage(host.win.Page(), state)
	if host.win.IsDestroyed() {
		return false
	}
	host.win.Show()
	host.win.Focus()
	return true
}

// Action 执行菜单动作。先把回包送回去，再延时收窗，避免页面在等回包时被关掉。
func (svc *trayMenuService) Action(action string) (map[string]any, error) {
	shell := svc.shell
	host := shell.trayMenu
	if host == nil || !host.ready {
		return nil, errors.New("快捷菜单已关闭")
	}
	win := host.win
	defer func() {
		go func() {
			time.Sleep(40 * time.Millisecond)
			if win != nil && !win.IsDestroyed() {
				win.Close()
			}
		}()
	}()
	switch action {
	case "capture":
		shell.triggerCapture()
	case "stop-recording":
		if err := shell.stopBoundRecording(host.recording); err != nil {
			return nil, err
		}
	case "finish-scroll":
		if shell.scroll == nil {
			return nil, errors.New("当前没有可完成的长截图")
		}
		if _, err := (&scrollBarService{shell: shell}).Finish(); err != nil {
			return nil, err
		}
	case "clipboard":
		shell.openClipboardWindow()
	case "open-folder":
		if err := (&shotService{shell: shell}).OpenDirectory(); err != nil {
			return nil, err
		}
	case "open-last":
		if err := (&shotService{shell: shell}).OpenLast(); err != nil {
			return nil, err
		}
	case "settings":
		diag.Record("tray-menu", map[string]any{"action": "settings"})
		trayMenuSettings(shell, "settings")
	case "help":
		diag.Record("tray-menu", map[string]any{"action": "help"})
		trayMenuSettings(shell, "help")
	case "quit":
		shell.markQuitSource("tray-menu")
		shell.quitApp()
	default:
		return nil, fmt.Errorf("未知的菜单动作")
	}
	return map[string]any{"ok": true, "action": action}, nil
}

// stopBoundRecording 停止菜单状态绑定的那一场录制。菜单摆着时录制可能已结束、
// 换成新的一轮或进入收尾：先复核还是同一个会话、仍在可停相位，再复用原停止入口
// （视频 videoService 的 stop，GIF gifService 的 stop）；只停，不取消、不退出。
func (shell *webShell) stopBoundRecording(bound trayRecordingBinding) error {
	if bound.video != nil {
		session := bound.video
		if shell.video != session {
			return errors.New("录制已经结束")
		}
		session.mu.Lock()
		closed, mode := session.closed, session.mode
		session.mu.Unlock()
		if closed || (mode != "recording" && mode != "paused") {
			return errors.New("录制已经结束")
		}
		_, err := (&videoService{shell: shell}).Action("stop", nil)
		return err
	}
	if bound.gif != nil {
		session := bound.gif
		if shell.gif != session {
			return errors.New("录制已经结束")
		}
		session.mu.Lock()
		mode := session.mode
		session.mu.Unlock()
		if mode != "recording" {
			return errors.New("录制已经结束")
		}
		_, err := (&gifService{shell: shell}).Action("stop")
		return err
	}
	return errors.New("当前没有可停止的录制")
}

// Dismiss 由页面在 Esc 或失焦时调用。
func (svc *trayMenuService) Dismiss() bool {
	svc.shell.closeTrayMenu()
	return true
}
