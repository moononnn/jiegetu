package main

import (
	"errors"
	"image"
	"sync"

	"github.com/egoist/mygo"
)

const maxCaptureParents = 2

type captureWindow interface {
	IsDestroyed() bool
	IsMinimized() bool
	Restore()
	Show()
	Hide()
	Focus()
	IsVisible() bool
}

// 保留原窗口和文档，不从冻结帧重建编辑器。visible 也可能是已从编辑器返回的预览页。
type captureParent struct {
	sel     *webSelectionSession
	editor  *editorDoc
	preview *webScrollSession
	visible captureWindow
	gif     *webGIFSession
	prompt  *exitPrompt
}

type captureLayers struct {
	mu         sync.Mutex
	parents    []captureParent
	preparing  bool
	recovering bool
	calls      int
	waiting    int // 已显示确认面板、仅等待选择的调用，不阻止热键叠截。
}

// 桥调用期间不切层；不持锁调用窗口方法，以免窗口线程回调重入。
func (s *webShell) beginSelectionCall(win *mygo.Window) bool {
	l := &s.layers
	l.mu.Lock()
	defer l.mu.Unlock()
	if win == nil || l.preparing || s.sel == nil || s.sel.win != win {
		return false
	}
	l.calls++
	return true
}

func (s *webShell) beginEditorCall(token string) bool {
	l := &s.layers
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.preparing || s.editor == nil || token == "" || s.editor.token != token {
		return false
	}
	l.calls++
	return true
}

func (s *webShell) endSelectionCall() {
	s.layers.mu.Lock()
	s.layers.calls--
	s.layers.mu.Unlock()
}

func (g *webGIFSession) stablePreview() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.closed && g.edit == nil && (g.mode == "preview" || g.mode == "error")
}

func (s *webShell) nestedTarget() captureWindow {
	live := s.sel
	if live == nil || s.quietUI || s.video != nil || s.videoEditor != nil || s.videoExport != nil || s.scroll != nil || (s.scrollPreview != nil && s.scrollPreview.previewPending) {
		return nil
	}
	live.mu.Lock()
	stable := live.revealed && !live.committing && !live.closed && !live.renderLost
	liveWin := live.win
	live.mu.Unlock()
	s.mu.Lock()
	confirming := s.exitPrompt != nil && !s.exitPrompt.revealed
	s.mu.Unlock()
	if !stable || confirming || liveWin == nil {
		return nil
	}
	if g := s.gif; g != nil {
		if g.win == nil || !g.stablePreview() {
			return nil
		}
		return g.win
	}
	if doc := s.editor; doc != nil {
		if !doc.segmentMu.TryLock() {
			return nil
		}
		batch := doc.segment
		busy := batch != nil && batch.state != "done" && batch.state != "failed" && batch.state != "aborted"
		doc.segmentMu.Unlock()
		if busy || !doc.ready || doc.renderLost.Load() || doc.win == nil || doc.win.IsDestroyed() {
			return nil
		}
		if doc.win.IsVisible() {
			return doc.win
		}
	}
	return liveWin
}

func (s *webShell) suspendCapture(win captureWindow) error {
	l := &s.layers
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.parents) >= maxCaptureParents {
		return errors.New("最多叠 3 层截图，先完成或取消当前这层。")
	}
	if s.sel == nil || l.calls != l.waiting || !l.preparing {
		return errors.New("当前截图还在进行，稍后再试。")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exitPrompt != nil && !s.exitPrompt.revealed {
		return errors.New("退出确认正在处理，请稍后再试。")
	}
	l.parents = append(l.parents, captureParent{sel: s.sel, editor: s.editor, preview: s.scrollPreview, visible: win, gif: s.gif, prompt: s.exitPrompt})
	s.sel, s.editor, s.scrollPreview, s.gif, s.exitPrompt = nil, nil, nil, nil, nil
	return nil
}

func (s *webShell) retainedCapturePixels() (int, error) {
	total := 0
	add := func(img *image.NRGBA) bool {
		if img == nil || checkDesktopBudget(img.Rect.Dx(), img.Rect.Dy()) != nil {
			return false
		}
		total += img.Rect.Dx() * img.Rect.Dy()
		return total < captureMaxPixels
	}
	for _, p := range s.layers.parents {
		if g := p.gif; g != nil && g.mode == "preview" {
			if checkDesktopBudget(g.width, g.height) != nil {
				return 0, errors.New("无法确认 GIF 预览尺寸，已收回这次叠加截图")
			}
			total += g.width * g.height
		}
		frame := p.sel.frameSnapshot()
		if frame == nil || !add(frame.Image) || (p.preview != nil && !add(p.preview.long)) {
			return 0, errors.New("保留截图尺寸无效或已达到 3600 万像素上限，不能继续叠截")
		}
	}
	return total, nil
}

func (p captureParent) lost() bool {
	lost := true
	var win *mygo.Window
	if p.sel != nil {
		p.sel.mu.Lock()
		lost = p.sel.closed || p.sel.renderLost
		win = p.sel.win
		p.sel.mu.Unlock()
	}
	return lost || p.visible.IsDestroyed() || (win != nil && win.IsDestroyed()) || (p.editor != nil && p.editor.renderLost.Load())
}

func (s *webShell) captureParentsAlive() bool {
	for _, p := range s.layers.parents {
		if p.lost() {
			return false
		}
	}
	return true
}

// 子窗确认可见后才藏父窗。失败时调用方只关本层，并恢复原页。
func (s *webShell) hideCaptureParents(live *webSelectionSession) bool {
	for _, p := range s.layers.parents {
		if s.sel != live || p.lost() {
			return false
		}
		p.visible.Hide()
		if p.visible.IsVisible() {
			return false
		}
	}
	return true
}

func (s *webShell) resumeCaptureParent() {
	l := &s.layers
	for {
		l.mu.Lock()
		n := len(l.parents)
		if n == 0 || s.sel != nil {
			l.mu.Unlock()
			return
		}
		p := l.parents[n-1]
		l.parents[n-1] = captureParent{}
		l.parents = l.parents[:n-1]
		l.mu.Unlock()
		if s.quitting || p.lost() {
			keepExitPrompt(p.prompt)
			releaseSelection(p.sel)
			if p.gif != nil {
				s.releaseGIF(p.gif)
			}
			if p.editor != nil {
				releaseEditor(p.editor)
			}
			continue
		}
		l.mu.Lock()
		s.mu.Lock()
		s.sel, s.editor, s.scrollPreview, s.gif, s.exitPrompt = p.sel, p.editor, p.preview, p.gif, p.prompt
		s.mu.Unlock()
		l.mu.Unlock()
		if !recallWindow(p.visible) {
			s.setStatus("原来的截图没能显示，内容还在，按 F1 可再试。", true)
		}
		return
	}
}
