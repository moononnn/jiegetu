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
}

var (
	trayMenuStateEvent  = mygo.NewEvent[trayMenuState]("tray-menu:state")
	trayMenuReopenEvent = mygo.NewEvent[trayMenuState]("tray-menu:reopen")
)

// trayMenuHost 是一条快捷菜单的生命周期；只由主线程碰。
type trayMenuHost struct {
	win   *mygo.Window
	ready bool
}

// trayMenuState 组装当前状态；读不到的部分给保守默认。
func (s *webShell) trayMenuState() trayMenuState {
	state := s.profile.state
	clip := state.Clipboard
	return trayMenuState{
		HotkeyLabel:      acceleratorLabel(state.Hotkey),
		HotkeyRegistered: s.hk != nil && (s.lease == nil || s.lease.target != "shot"),
		CanFinishScroll:  s.scroll != nil,
		HasLastFile:      s.lastFile != "",
		ClipboardHotkey:  acceleratorLabel(clip.Hotkey),
		ClipboardEnabled: clip.Enabled,
		ClipboardPaused:  clip.Paused,
	}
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

// trayMenuService 是快捷菜单页（原 window.trayMenu）对应的桥服务。
type trayMenuService struct {
	shell *webShell
}

// State 是页面打开时的第一条请求。
func (svc *trayMenuService) State() trayMenuState { return svc.shell.trayMenuState() }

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
	_ = trayMenuStateEvent.EmitPage(host.win.Page(), shell.trayMenuState())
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
		shell.openSettingsWindow("settings")
	case "help":
		shell.openSettingsWindow("help")
	case "quit":
		shell.markQuitSource("tray-menu")
		shell.quitApp()
	default:
		return nil, fmt.Errorf("未知的菜单动作")
	}
	return map[string]any{"ok": true, "action": action}, nil
}

// Dismiss 由页面在 Esc 或失焦时调用。
func (svc *trayMenuService) Dismiss() bool {
	svc.shell.closeTrayMenu()
	return true
}
