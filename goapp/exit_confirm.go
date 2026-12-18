package main

import (
	"errors"
	"time"

	"github.com/egoist/mygo"
)

// —— 退出确认 ——
// 选区里有未保存的长图或编辑稿时，按 Esc / 右键退出先问一声，避免默默丢掉刚做的图。
// 面板由页面画，Go 只发一次事件并等回答；等不到就当保留，不替她做丢弃的决定。

type exitConfirmPayload struct {
	ID   string `json:"id"`
	Open bool   `json:"open"`
}

// exitPrompt 是一次等待中的确认。
type exitPrompt struct {
	id       string
	revealed bool
	answered bool
	choice   chan string
	ready    chan struct{}
}

var exitConfirmationEvent = mygo.NewEvent[exitConfirmPayload]("shot:exit-confirmation")

// askExit 保存中的选区和编辑稿共用原版的同一套确认面板。
func (s *webShell) askExit(win *mygo.Window, source string) bool {
	if win == nil || win.IsDestroyed() || win.Page() == nil {
		return false
	}
	prompt := &exitPrompt{id: newLeaseToken(), choice: make(chan string, 1), ready: make(chan struct{})}
	s.mu.Lock()
	if s.exitPrompt != nil {
		s.mu.Unlock()
		return false
	}
	s.exitPrompt = prompt
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.exitPrompt == prompt {
			s.exitPrompt = nil
		}
		s.mu.Unlock()
		if !win.IsDestroyed() {
			_ = exitConfirmationEvent.EmitPage(win.Page(), exitConfirmPayload{ID: prompt.id, Open: false})
		}
	}()
	if err := exitConfirmationEvent.EmitPage(win.Page(), exitConfirmPayload{ID: prompt.id, Open: true}); err != nil {
		return false
	}
	choice := s.waitExitChoice(prompt)
	diag.Record("capture-exit", map[string]any{"source": source, "choice": choice})
	return choice == "discard"
}

// 只给页面绘制设超时。确认框随父层挂起时，不能替人选择保留或放弃。
func (s *webShell) waitExitChoice(prompt *exitPrompt) string {
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case choice := <-prompt.choice:
		return choice
	case <-timer.C:
		return "keep"
	case <-prompt.ready:
	}
	s.layers.mu.Lock()
	s.layers.waiting++
	s.layers.mu.Unlock()
	choice := <-prompt.choice
	s.layers.mu.Lock()
	s.layers.waiting--
	s.layers.mu.Unlock()
	return choice
}

func (s *webShell) keepCurrentPrompt() {
	s.mu.Lock()
	defer s.mu.Unlock()
	keepExitPrompt(s.exitPrompt)
}

func keepExitPrompt(prompt *exitPrompt) {
	if prompt != nil {
		select {
		case prompt.choice <- "keep":
		default:
		}
	}
}

// ReplyExitConfirmation 由页面回：ready 表示面板画好了，keep/discard 是结果。
func (svc *selectionService) ReplyExitConfirmation(id, choice string) (bool, error) {
	return svc.shell.replyExit(id, choice)
}

func (s *webShell) replyExit(id, choice string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	prompt := s.exitPrompt
	if prompt == nil || prompt.id != id || prompt.answered {
		return false, errors.New("退出确认已失效")
	}
	switch choice {
	case "ready":
		if !prompt.revealed && prompt.ready != nil {
			close(prompt.ready)
		}
		prompt.revealed = true
		return true, nil
	case "keep", "discard":
		if !prompt.revealed {
			return false, errors.New("退出确认尚未就绪")
		}
		select {
		case prompt.choice <- choice:
			prompt.revealed = false
			prompt.answered = true
		default:
		}
		return true, nil
	}
	return false, errors.New("未知的退出选择")
}
