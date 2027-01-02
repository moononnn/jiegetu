package main

import "github.com/egoist/mygo"

// 页面事件：名与原 preload 里的 ipcRenderer 通道一致，负载按页面需要的形状编码。

type shotState struct {
	Message          string           `json:"message"`
	Error            bool             `json:"error"`
	Hotkey           string           `json:"hotkey"`
	HotkeyLabel      string           `json:"hotkeyLabel"`
	HotkeyRegistered bool             `json:"hotkeyRegistered"`
	HotkeyEditing    bool             `json:"hotkeyEditing"`
	AutoLaunch       bool             `json:"autoLaunch"`
	SaveFolder       string           `json:"saveFolder"`
	Directory        string           `json:"directory"`
	RoundedOutput    bool             `json:"roundedOutput"`
	File             string           `json:"file,omitempty"`
	Theme            themeState       `json:"theme"`
	Clipboard        clipboardSummary `json:"clipboard"`
	Update           updateSummary    `json:"update"`
	// ClipboardMove 只在搬剪贴板历史时有值，页面据此显示进度条。
	ClipboardMove *clipboardMoveProgress `json:"clipboardMove,omitempty"`
}

// clipboardMoveProgress 是搬剪贴板历史的进度（字节）。
type clipboardMoveProgress struct {
	Done    int64 `json:"done"`
	Total   int64 `json:"total"`
	Percent int   `json:"percent"`
}

// clipboardSummary 只给设置页摘要：开关、暂停、快捷键与监听相位，不含历史内容。
type clipboardSummary struct {
	Enabled          bool   `json:"enabled"`
	Paused           bool   `json:"paused"`
	Hotkey           string `json:"hotkey"`
	HotkeyLabel      string `json:"hotkeyLabel"`
	WallHotkey       string `json:"wallHotkey"`
	PauseFullscreen  bool   `json:"pauseFullscreen"`
	StashEnabled     bool   `json:"stashEnabled"`
	HotkeyRegistered bool   `json:"hotkeyRegistered"`
	HotkeyEditing    bool   `json:"hotkeyEditing"`
	Phase            string `json:"phase"`
	// HistoryDir 是剪贴板历史当前存哪；HistoryCustom 为真表示用户改过位置。
	HistoryDir    string `json:"historyDir"`
	HistoryCustom bool   `json:"historyCustom"`
}

// windowState 是设置窗自己的最大化状态，由原生事件推送。
type windowState struct {
	Maximized bool `json:"maximized"`
}

var (
	shotStatusEvent        = mygo.NewEvent[shotState]("shot:status")
	shotFocusSectionEvent  = mygo.NewEvent[string]("shot:focus-section")
	shotWindowStateEvent   = mygo.NewEvent[windowState]("shot:window-state")
	shotFocusSettingsEvent = mygo.NewEvent[struct{}]("shot:focus-settings")
	// 剪辑页的关窗请求：有未导出的改动时先问一声。
	videoEditorCloseEvent = mygo.NewEvent[struct{}]("video-editor:close-requested")
)

func (s *webShell) emitStatus() {
	win := s.settingsWindow()
	if win == nil || win.IsDestroyed() {
		return
	}
	if page := win.Page(); page != nil {
		_ = shotStatusEvent.EmitPage(page, s.state())
	}
}

func (s *webShell) emitFocusSection(section string) {
	win := s.settingsWindow()
	if win == nil || win.IsDestroyed() {
		return
	}
	if page := win.Page(); page != nil {
		_ = shotFocusSectionEvent.EmitPage(page, section)
	}
}

func (s *webShell) emitWindowState() {
	win := s.settingsWindow()
	if win == nil || win.IsDestroyed() {
		return
	}
	if page := win.Page(); page != nil {
		_ = shotWindowStateEvent.EmitPage(page, windowState{Maximized: win.IsMaximized()})
	}
}
