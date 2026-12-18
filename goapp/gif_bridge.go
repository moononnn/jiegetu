package main

import (
	"context"
	"errors"

	"github.com/egoist/mygo"
)

// GIF 浮条在预览期间也可能成为父窗。它的 Action 没有 token，须按来窗判断。
type gifBridge struct{ service *gifService }

func (b *gifBridge) begin(ctx context.Context) error {
	win := mygo.CallerWindow(ctx)
	s := b.service.shell
	s.layers.mu.Lock()
	defer s.layers.mu.Unlock()
	if win == nil || s.layers.preparing || s.gif == nil || s.gif.win != win {
		return errors.New("这扇窗口不能操作当前 GIF")
	}
	s.layers.calls++
	return nil
}

func (b *gifBridge) Ready(ctx context.Context) (gifStatus, error) {
	if err := b.begin(ctx); err != nil {
		return gifStatus{}, err
	}
	defer b.service.shell.endSelectionCall()
	return b.service.Ready()
}

func (b *gifBridge) Action(ctx context.Context, action string) (map[string]any, error) {
	if err := b.begin(ctx); err != nil {
		return nil, err
	}
	defer b.service.shell.endSelectionCall()
	return b.service.Action(action)
}

func (b *gifBridge) Edit(ctx context.Context, action string, payload map[string]any) (map[string]any, error) {
	if err := b.begin(ctx); err != nil {
		return nil, err
	}
	defer b.service.shell.endSelectionCall()
	return b.service.Edit(action, payload)
}
