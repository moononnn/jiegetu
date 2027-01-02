package main

import (
	"context"
	"errors"

	"github.com/egoist/mygo"
)

// —— 选区桥 ——
// MyGo 的服务按名字全局可调：页面叫得出方法名就能调，跟它自己在哪扇窗无关。
// 叠截之后父层选区页还活着，它随手补一句 Commit / Cancel，打到的是同一个
// selectionService，于是父页能把子页那一轮截图做掉。
//
// 桥只补这一道：调用必须来自当前这轮选区窗自己的页面，并且必须在门闩里转发
// （叠截准备、切层期间不放行）。来源窗由 mygo.CallerWindow 从调用上下文里拿；
// 这个上下文是调用方的页面上下文，页面一导航或关窗就被取消。
//
// 桥不嵌入 selectionService：嵌入会把原方法一并提升上来，绕过校验；
// 24 个导出方法在这里逐个手写转发，参数顺序与返回值跟原方法一致。
type selectionBridge struct {
	service *selectionService
}

// selectionBridgeCallerWindow 认调用来源。生产就是 mygo.CallerWindow；
// 测试里换成假的，好在没有真窗口时也能试出「父页调子页」被拒。
var selectionBridgeCallerWindow = mygo.CallerWindow

// errSelectionBridgeRejected 表示这次调用不来自当前这一轮选区页：
// 没有来源窗、来源窗不是当前选区窗、这一轮已经结束，或者叠截正在准备。
// 桥不转发、不写诊断，直接把拒绝交回页面。
var errSelectionBridgeRejected = errors.New("这个窗口不能操作当前这一轮选区")

// shell 返回桥后面的产品壳；桥没接上服务时为 nil。
func (b *selectionBridge) shell() *webShell {
	if b == nil || b.service == nil {
		return nil
	}
	return b.service.shell
}

// begin 校验来源并占住门闩；返回 nil 时调用方必须 defer endSelectionCall。
// 复核交给 webShell.beginSelectionCall：它在自己的锁里对一次当前会话与来源窗，
// 叠截准备期间的调用也一并挡住。
func (b *selectionBridge) begin(ctx context.Context) error {
	win := selectionBridgeCallerWindow(ctx)
	shell := b.shell()
	if win == nil || shell == nil {
		return errSelectionBridgeRejected
	}
	if !shell.beginSelectionCall(win) {
		return errSelectionBridgeRejected
	}
	return nil
}

// beginLive 与 begin 同样校验来源窗并占住门闩，同时把这次调用绑定的会话指针带回去。
// Init/Ready/FirstFrame 后续只操作这个会话：就算期间超时关掉旧会话并开了新会话，
// 旧页面的晚回调也不能打到新会话上。调用方必须 defer endSelectionCall。
func (b *selectionBridge) beginLive(ctx context.Context) (*webSelectionSession, error) {
	win := selectionBridgeCallerWindow(ctx)
	shell := b.shell()
	if win == nil || shell == nil {
		return nil, errSelectionBridgeRejected
	}
	l := &shell.layers
	l.mu.Lock()
	if l.preparing || shell.sel == nil || shell.sel.win != win {
		l.mu.Unlock()
		return nil, errSelectionBridgeRejected
	}
	live := shell.sel
	l.calls++
	l.mu.Unlock()
	return live, nil
}

// Init 交出冻结帧与窗口候选；同一会话只答一次。
func (b *selectionBridge) Init(ctx context.Context) (selectionInit, error) {
	live, err := b.beginLive(ctx)
	if err != nil {
		return selectionInit{}, err
	}
	defer b.shell().endSelectionCall()
	return b.service.initFor(live, ctx)
}

// Ready 表示页面已经画好冻结帧，可以接受鼠标。
func (b *selectionBridge) Ready(ctx context.Context) bool {
	live, err := b.beginLive(ctx)
	if err != nil {
		return false
	}
	defer b.shell().endSelectionCall()
	return b.service.readyFor(live)
}

// FirstFrame 表示窗口显示后页面已经画出首帧，可以解除 DWM cloak。
func (b *selectionBridge) FirstFrame(ctx context.Context) bool {
	live, err := b.beginLive(ctx)
	if err != nil {
		return false
	}
	defer b.shell().endSelectionCall()
	return b.service.firstFrameFor(live)
}

// WindowRegionsBase 等基准窗口候选到齐后整表取回（选区窗先亮，候选晚补）。
func (b *selectionBridge) WindowRegionsBase(ctx context.Context) []regionRow {
	if err := b.begin(ctx); err != nil {
		return nil
	}
	defer b.shell().endSelectionCall()
	return b.service.WindowRegionsBase()
}

// WindowRegionsDetailed 取本轮的延迟细节查询结果；没启动、失败或取消时为空。
func (b *selectionBridge) WindowRegionsDetailed(ctx context.Context) []windowRegionPatch {
	if err := b.begin(ctx); err != nil {
		return nil
	}
	defer b.shell().endSelectionCall()
	return b.service.WindowRegionsDetailed()
}

// Commit 处理复制/保存。
func (b *selectionBridge) Commit(ctx context.Context, rect frameRect, action string, longToken string, rounded bool, innerW, innerH float64) (commitResult, error) {
	if err := b.begin(ctx); err != nil {
		return commitResult{}, err
	}
	defer b.shell().endSelectionCall()
	return b.service.Commit(rect, action, longToken, rounded, innerW, innerH)
}

// Diagnostic 收页面报上来的诊断事件。
func (b *selectionBridge) Diagnostic(ctx context.Context, name string, fields map[string]any) bool {
	if err := b.begin(ctx); err != nil {
		return false
	}
	defer b.shell().endSelectionCall()
	return b.service.Diagnostic(name, fields)
}

// Cancel 由页面在 Esc 等出口调用。
func (b *selectionBridge) Cancel(ctx context.Context, reason string) bool {
	if err := b.begin(ctx); err != nil {
		return false
	}
	defer b.shell().endSelectionCall()
	return b.service.Cancel(reason)
}

// RequestExit 处理退出请求：有编辑稿或长图时先问一声。
func (b *selectionBridge) RequestExit(ctx context.Context, token, source string) (bool, error) {
	if err := b.begin(ctx); err != nil {
		return false, err
	}
	defer b.shell().endSelectionCall()
	return b.service.RequestExit(token, source)
}

// EditSource 把选区裁成一份编辑文档并开编辑窗。
func (b *selectionBridge) EditSource(ctx context.Context, rect frameRect, longToken, warning string, innerW, innerH float64) (editorSource, error) {
	if err := b.begin(ctx); err != nil {
		return editorSource{}, err
	}
	defer b.shell().endSelectionCall()
	return b.service.EditSource(rect, longToken, warning, innerW, innerH)
}

// EditState 唤回或丢弃编辑文档。
func (b *selectionBridge) EditState(ctx context.Context, token, action string) (bool, error) {
	if err := b.begin(ctx); err != nil {
		return false, err
	}
	defer b.shell().endSelectionCall()
	return b.service.EditState(token, action)
}

// ReplyExitConfirmation 回退出确认面板的选择。
func (b *selectionBridge) ReplyExitConfirmation(ctx context.Context, id, choice string) (bool, error) {
	if err := b.begin(ctx); err != nil {
		return false, err
	}
	defer b.shell().endSelectionCall()
	return b.service.ReplyExitConfirmation(id, choice)
}

// BeginVideo 开始有声视频录制。
func (b *selectionBridge) BeginVideo(ctx context.Context, rect frameRect, innerW, innerH float64) (map[string]any, error) {
	if err := b.begin(ctx); err != nil {
		return nil, err
	}
	defer b.shell().endSelectionCall()
	return b.service.BeginVideo(rect, innerW, innerH)
}

// CancelVideo 让准备录制阶段的选区页按 Esc 也能退出（等同浮条上的「取消」）。
func (b *selectionBridge) CancelVideo(ctx context.Context) bool {
	if err := b.begin(ctx); err != nil {
		return false
	}
	defer b.shell().endSelectionCall()
	return b.service.CancelVideo()
}

// BeginRecord 开始 GIF 录制。
func (b *selectionBridge) BeginRecord(ctx context.Context, rect frameRect, rounded bool, innerW, innerH float64) (map[string]any, error) {
	if err := b.begin(ctx); err != nil {
		return nil, err
	}
	defer b.shell().endSelectionCall()
	return b.service.BeginRecord(rect, rounded, innerW, innerH)
}

// BeginScroll 开始长截图。
func (b *selectionBridge) BeginScroll(ctx context.Context, rect frameRect, innerW, innerH float64) (bool, error) {
	if err := b.begin(ctx); err != nil {
		return false, err
	}
	defer b.shell().endSelectionCall()
	return b.service.BeginScroll(rect, innerW, innerH)
}

// ScrollConfig 交出长截图配置。
func (b *selectionBridge) ScrollConfig(ctx context.Context) (scrollConfigPayload, error) {
	if err := b.begin(ctx); err != nil {
		return scrollConfigPayload{}, err
	}
	defer b.shell().endSelectionCall()
	return b.service.ScrollConfig()
}

// NativeFrame 取一张原生帧给长截图预览。
func (b *selectionBridge) NativeFrame(ctx context.Context, token string) (nativeFramePayload, error) {
	if err := b.begin(ctx); err != nil {
		return nativeFramePayload{}, err
	}
	defer b.shell().endSelectionCall()
	return b.service.NativeFrame(token)
}

// ScrollReady 表示长截图预览页已经就绪。
func (b *selectionBridge) ScrollReady(ctx context.Context, token string) (bool, error) {
	if err := b.begin(ctx); err != nil {
		return false, err
	}
	defer b.shell().endSelectionCall()
	return b.service.ScrollReady(token)
}

// ScrollProgress 收长截图的滚动进度。
func (b *selectionBridge) ScrollProgress(ctx context.Context, token string, state map[string]any) (bool, error) {
	if err := b.begin(ctx); err != nil {
		return false, err
	}
	defer b.shell().endSelectionCall()
	return b.service.ScrollProgress(token, state)
}

// ScrollFinishing 表示长截图正在收尾。
func (b *selectionBridge) ScrollFinishing(ctx context.Context, token string) (bool, error) {
	if err := b.begin(ctx); err != nil {
		return false, err
	}
	defer b.shell().endSelectionCall()
	return b.service.ScrollFinishing(token)
}

// ScrollResult 交出拼好的长图。
func (b *selectionBridge) ScrollResult(ctx context.Context, token, pngBase64, warning string, checkRegions any) (bool, error) {
	if err := b.begin(ctx); err != nil {
		return false, err
	}
	defer b.shell().endSelectionCall()
	return b.service.ScrollResult(token, pngBase64, warning, checkRegions)
}

// ScrollError 报长截图失败。
func (b *selectionBridge) ScrollError(ctx context.Context, token, message, reason string) (bool, error) {
	if err := b.begin(ctx); err != nil {
		return false, err
	}
	defer b.shell().endSelectionCall()
	return b.service.ScrollError(token, message, reason)
}

// PreviewReady 表示长图预览已经画好。
func (b *selectionBridge) PreviewReady(ctx context.Context, token string) (bool, error) {
	if err := b.begin(ctx); err != nil {
		return false, err
	}
	defer b.shell().endSelectionCall()
	return b.service.PreviewReady(token)
}

// PreviewImage 取长图预览像素。
func (b *selectionBridge) PreviewImage(ctx context.Context, token string) (previewImagePayload, error) {
	if err := b.begin(ctx); err != nil {
		return previewImagePayload{}, err
	}
	defer b.shell().endSelectionCall()
	return b.service.PreviewImage(token)
}

// FavoriteGroups 取收藏分组清单（选区页收藏菜单用）。
func (b *selectionBridge) FavoriteGroups(ctx context.Context) (clipFavoriteGroupList, error) {
	if err := b.begin(ctx); err != nil {
		return clipFavoriteGroupList{}, err
	}
	defer b.shell().endSelectionCall()
	return b.service.FavoriteGroups()
}

// FavoriteCreateGroup 在选区页新建一个收藏分组。
func (b *selectionBridge) FavoriteCreateGroup(ctx context.Context, name string) (clipFavoriteGroup, error) {
	if err := b.begin(ctx); err != nil {
		return clipFavoriteGroup{}, err
	}
	defer b.shell().endSelectionCall()
	return b.service.FavoriteCreateGroup(name)
}

// FavoriteCapture 把本轮成图记进历史并标收藏。
func (b *selectionBridge) FavoriteCapture(ctx context.Context, rect frameRect, longToken string, rounded bool, innerW, innerH float64) (selectionFavoriteState, error) {
	if err := b.begin(ctx); err != nil {
		return selectionFavoriteState{}, err
	}
	defer b.shell().endSelectionCall()
	return b.service.FavoriteCapture(rect, longToken, rounded, innerW, innerH)
}

// FavoriteSet 收藏或取消收藏这张图（按历史 id）。
func (b *selectionBridge) FavoriteSet(ctx context.Context, id int64, value bool) (selectionFavoriteState, error) {
	if err := b.begin(ctx); err != nil {
		return selectionFavoriteState{}, err
	}
	defer b.shell().endSelectionCall()
	return b.service.FavoriteSet(id, value)
}

// FavoriteSetGroups 整组替换这张图挂的自定义分组。
func (b *selectionBridge) FavoriteSetGroups(ctx context.Context, id int64, groupIDs any) (selectionFavoriteState, error) {
	if err := b.begin(ctx); err != nil {
		return selectionFavoriteState{}, err
	}
	defer b.shell().endSelectionCall()
	return b.service.FavoriteSetGroups(id, groupIDs)
}
