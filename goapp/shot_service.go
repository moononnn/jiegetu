package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"

	"github.com/egoist/mygo"

	"goapp/internal/settings"
)

// shotService 是设置页（原 preload 的 window.shot）对应的桥服务。
// 方法名与 webpreload.js 一一对应，返回值形状按原主进程的 IPC 回包。
type shotService struct {
	shell *webShell
}

// state 组装设置页要的完整状态。
func (s *webShell) state() shotState {
	message, isErr := s.currentStatus()
	state := s.profile.state
	editingShot := s.lease != nil && s.lease.target == "shot"
	editingClip := s.lease != nil && s.lease.target == "clipboard"
	registered := s.hk != nil && !editingShot
	// 同一次状态只解析一次保存目录，SaveFolder 与 Directory 共用结果。
	saveFolder := s.resolveSaveFolder()
	return shotState{
		Message:          message,
		Error:            isErr,
		Hotkey:           state.Hotkey,
		HotkeyLabel:      acceleratorLabel(state.Hotkey),
		HotkeyRegistered: registered,
		HotkeyEditing:    s.lease != nil,
		AutoLaunch:       actualAutoLaunch(),
		SaveFolder:       saveFolder,
		Directory:        saveFolder,
		RoundedOutput:    state.RoundedOutput,
		Theme:            currentTheme(state.Theme),
		Clipboard: clipboardSummary{
			Enabled:          state.Clipboard.Enabled,
			Paused:           state.Clipboard.Paused,
			Hotkey:           state.Clipboard.Hotkey,
			HotkeyLabel:      acceleratorLabel(state.Clipboard.Hotkey),
			WallHotkey:       state.Clipboard.WallHotkey,
			PauseFullscreen:  state.Clipboard.PauseFullscreen,
			StashEnabled:     state.Clipboard.StashEnabled,
			HotkeyRegistered: s.clipHk != nil && !editingClip,
			HotkeyEditing:    editingClip,
			Phase:            s.clipboardPhase(),
			HistoryDir:       s.clipboardHistoryDir(),
			HistoryCustom:    s.clipboardHistoryCustom(),
		},
		Update: s.updateSummary(),
		ClipboardMove: s.clipboardMoveNow(),
	}
}

// resolveSaveFolder 优先用设置里的保存文件夹，否则用图片目录下的「截个长」。
func (s *webShell) resolveSaveFolder() string {
	if folder := s.profile.state.SaveFolder; folder != "" {
		return folder
	}
	if trialBuild == "isolated" {
		return filepath.Join(userPicturesDir(), trialProfileDir)
	}
	return filepath.Join(userPicturesDir(), "截个长")
}

// clipboardPhase 读采集服务的真实相位；没服务时按停着算。
func (s *webShell) clipboardPhase() string {
	clip := s.clipboard()
	if clip == nil {
		return "stopped"
	}
	if phase := clip.state().Phase; phase != "" {
		return phase
	}
	return "stopped"
}

// State 是设置页打开时的第一条请求。
func (svc *shotService) State() shotState { return svc.shell.state() }

// WindowState 报告设置窗自己的最大化状态。
func (svc *shotService) WindowState() windowState {
	win := svc.shell.settingsWindow()
	if win == nil || win.IsDestroyed() {
		return windowState{}
	}
	return windowState{Maximized: win.IsMaximized()}
}

// MinimizeWindow 最小化设置窗。
func (svc *shotService) MinimizeWindow() {
	win := svc.shell.settingsWindow()
	if win == nil || win.IsDestroyed() {
		return
	}
	visibleBefore, minimizedBefore := win.IsVisible(), win.IsMinimized()
	win.Minimize()
	diag.Record("settings-minimize", map[string]any{
		"visibleBefore":   visibleBefore,
		"minimizedBefore": minimizedBefore,
		"visibleAfter":    win.IsVisible(),
		"minimizedAfter":  win.IsMinimized(),
	})
}

// ToggleMaximize 在最大化和还原之间切换；状态由原生事件推回页面。
func (svc *shotService) ToggleMaximize() {
	win := svc.shell.settingsWindow()
	if win == nil || win.IsDestroyed() {
		return
	}
	if win.IsMaximized() {
		win.Unmaximize()
		return
	}
	win.Maximize()
}

// CloseWindow 走窗口关闭流程：托盘在就隐藏，不在就真关。
func (svc *shotService) CloseWindow() {
	if win := svc.shell.settingsWindow(); win != nil && !win.IsDestroyed() {
		win.Close()
	}
}

// Start 触发一次截图；链路接好后由热键与按钮共用。
func (svc *shotService) Start() string {
	svc.shell.triggerCapture()
	return ""
}

// StartDesktop 与原版一致：先把设置窗收起来再截全桌面。
func (svc *shotService) StartDesktop() string {
	svc.shell.triggerCaptureWithMode(true)
	return ""
}

// RetryHotkey 重试注册当前快捷键。
func (svc *shotService) RetryHotkey() (shotState, error) {
	shell := svc.shell
	if err := shell.registerHotkey(shell.profile.state.Hotkey); err != nil {
		shell.setStatus(fmt.Sprintf("%s 被别的程序占用了（旧版截个图开着也会占），换一个试试", acceleratorLabel(shell.profile.state.Hotkey)), true)
		return shell.state(), nil
	}
	shell.setStatus(fmt.Sprintf("%s 已就绪，松手固定选框，可选择保存或复制，回车默认复制。", acceleratorLabel(shell.profile.state.Hotkey)), false)
	return shell.state(), nil
}

// BeginHotkeyEdit 开始改键：先卸下原热键，失败就把租约作废。
func (svc *shotService) BeginHotkeyEdit() (hotkeyEditReply, error) {
	return svc.shell.beginLease("shot")
}

// BeginClipboardHotkeyEdit 开始改剪贴板历史热键。
func (svc *shotService) BeginClipboardHotkeyEdit() (hotkeyEditReply, error) {
	return svc.shell.beginLease("clipboard")
}

// EndHotkeyEdit 结束租约并恢复原热键；token 不对就不动。
func (svc *shotService) EndHotkeyEdit(token string) (shotState, error) {
	shell := svc.shell
	if lease := shell.lease; lease == nil || lease.token != token {
		return shell.state(), nil
	}
	shell.endHotkeyLease("page")
	return shell.state(), nil
}

// SetHotkey 保存候选快捷键：格式先规范化，冲突或失败保留原键。
func (svc *shotService) SetHotkey(accelerator, token string) (shotState, error) {
	shell := svc.shell
	normalized, ok := settings.NormalizeHotkey(accelerator)
	if !ok {
		return shell.state(), fmt.Errorf("快捷键格式无效")
	}
	if normalized == shell.profile.state.Clipboard.Hotkey {
		return shell.state(), fmt.Errorf("%s 已经留给剪贴板历史，换一个组合", acceleratorLabel(normalized))
	}
	lease := shell.lease
	if lease != nil && (lease.target != "shot" || lease.token != token) {
		return shell.state(), fmt.Errorf("改键已经失效，请重新点「更改」")
	}
	previous := shell.profile.state.Hotkey
	if err := shell.registerHotkey(normalized); err != nil {
		shell.restoreHotkeyAfterFailedSet(previous, lease)
		return shell.state(), fmt.Errorf("%s 被其他程序占用了，换一个试试", acceleratorLabel(normalized))
	}
	next := shell.profile.state
	next.Hotkey = normalized
	if err := shell.saveSettings(next); err != nil {
		_ = shell.registerHotkey(previous)
		return shell.state(), fmt.Errorf("设置没有保存成功，已保留原来的设置")
	}
	shell.lease = nil
	if lease != nil && lease.restore != "" && lease.restore != normalized {
		unregisterGlobalShortcut(lease.restore)
	}
	shell.setStatus(fmt.Sprintf("快捷键已改成 %s。", acceleratorLabel(normalized)), false)
	return shell.state(), nil
}

// SetClipboardHotkey 保存剪贴板历史快捷键：先抢新键再写设置，失败保留原设置与原注册。
func (svc *shotService) SetClipboardHotkey(accelerator, token string) (shotState, error) {
	shell := svc.shell
	normalized, ok := settings.NormalizeClipboardHotkey(accelerator)
	if !ok {
		return shell.state(), fmt.Errorf("剪贴板快捷键必须带 Ctrl／Alt／Shift 修饰键")
	}
	if normalized == shell.profile.state.Hotkey {
		return shell.state(), fmt.Errorf("%s 已经留给截图，换一个组合", acceleratorLabel(normalized))
	}
	lease := shell.lease
	if lease != nil && (lease.target != "clipboard" || lease.token != token) {
		return shell.state(), fmt.Errorf("改键已经失效，请重新点「更改」")
	}
	next := shell.profile.state
	next.Clipboard.Hotkey = normalized
	if err := shell.commitClipboardHotkey(next, lease); err != nil {
		return shell.state(), err
	}
	shell.setStatus(fmt.Sprintf("剪贴板历史快捷键已改成 %s。", acceleratorLabel(normalized)), false)
	return shell.state(), nil
}

// SetTheme 保存主题三态，交给 MyGo 强制切外观，并返回完整设置态（设置页会整包 showState）。
func (svc *shotService) SetTheme(source string) (shotState, error) {
	shell := svc.shell
	switch source {
	case "system", "light", "dark":
	default:
		return shell.state(), fmt.Errorf("主题设置无效")
	}
	next := shell.profile.state
	next.Theme = source
	if err := shell.saveSettings(next); err != nil {
		return shell.state(), fmt.Errorf("设置没有保存成功，已保留原来的设置")
	}
	shell.theme = currentTheme(source)
	shell.setThemeSource(source)
	applyNativeTheme(source)
	shell.notifyThemeSourceChanged()
	return shell.state(), nil
}

// SetRoundedOutput 保存「截图默认带圆角」。
func (svc *shotService) SetRoundedOutput(enabled bool) (shotState, error) {
	shell := svc.shell
	next := shell.profile.state
	next.RoundedOutput = enabled
	if err := shell.saveSettings(next); err != nil {
		return shell.state(), fmt.Errorf("设置没有保存成功，已保留原来的设置")
	}
	return shell.state(), nil
}

// SetStashEnabled 打开或关闭「一摞」：关掉后不再收集新摞，当前摞清掉、面板收起、Ctrl+V 热键注销。
func (svc *shotService) SetStashEnabled(enabled bool) (shotState, error) {
	shell := svc.shell
	next := shell.profile.state
	next.Clipboard.StashEnabled = enabled
	if err := shell.saveSettings(next); err != nil {
		return shell.state(), fmt.Errorf("设置没有保存成功，已保留原来的设置")
	}
	if shell.stash != nil {
		shell.stash.applyEnabled(enabled)
	}
	if clip := shell.clipboard(); clip != nil {
		clip.emitState()
	}
	if enabled {
		shell.setStatus("已开启一摞。", false)
	} else {
		shell.setStatus("已关闭一摞。", false)
	}
	return shell.state(), nil
}

// SetPauseFullscreen 保存「全屏时不呼出」。
func (svc *shotService) SetPauseFullscreen(enabled bool) (shotState, error) {
	shell := svc.shell
	next := shell.profile.state
	next.Clipboard.PauseFullscreen = enabled
	return shell.applyWallSettings(next)
}

// SetWallHotkey 保存便签墙呼出键。
func (svc *shotService) SetWallHotkey(value string) (shotState, error) {
	shell := svc.shell
	normalized, ok := settings.NormalizeWallHotkey(value)
	if !ok {
		return shell.state(), fmt.Errorf("便签墙呼出键认不得：写 Ctrl／Alt／Shift／Super 的组合，或功能键加修饰键")
	}
	next := shell.profile.state
	next.Clipboard.WallHotkey = normalized
	return shell.applyWallSettings(next)
}

func (s *webShell) applyWallSettings(next settings.Settings) (shotState, error) {
	if err := s.saveSettings(next); err != nil {
		return s.state(), fmt.Errorf("设置没有保存成功，已保留原来的设置")
	}
	if err := s.restartWall(); err != nil {
		return s.state(), fmt.Errorf("设置已保存，便签墙未重新启动：%w", err)
	}
	return s.state(), nil
}

// SetClipboardEnabled 打开或关闭剪贴板记录，并按新开关起停采集。
func (svc *shotService) SetClipboardEnabled(enabled bool) (shotState, error) {
	shell := svc.shell
	next := shell.profile.state
	next.Clipboard.Enabled = enabled
	if err := shell.saveSettings(next); err != nil {
		return shell.state(), fmt.Errorf("设置没有保存成功，已保留原来的设置")
	}
	if clip := shell.clipboard(); clip != nil {
		clip.syncRecorder()
	}
	if enabled {
		shell.setStatus("已开启剪贴板记录。", false)
	} else {
		shell.setStatus("已关闭剪贴板记录。", false)
	}
	return shell.state(), nil
}

// ChooseSaveFolder 弹目录选择，成功后存 saveFolder 与 lastSaveFolder。
func (svc *shotService) ChooseSaveFolder() (shotState, error) {
	shell := svc.shell
	parent := shell.settingsWindow()
	if parent != nil && parent.IsDestroyed() {
		parent = nil
	}
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:      parent,
		Title:       "选择截图保存文件夹",
		Directory:   true,
		DefaultPath: shell.resolveSaveFolder(),
	})
	if err != nil {
		return shell.state(), err
	}
	if len(paths) == 0 {
		return shell.state(), nil
	}
	path := paths[0]
	next := shell.profile.state
	next.SaveFolder = path
	next.LastSaveFolder = path
	if err := shell.saveSettings(next); err != nil {
		return shell.state(), fmt.Errorf("设置没有保存成功，已保留原来的设置")
	}
	shell.setStatus("保存文件夹已改成 "+path+"。", false)
	return shell.state(), nil
}

// SetAutoLaunch 写/撤 HKCU Run 项；开发版默认不碰自启，除非显式允许。
func (svc *shotService) SetAutoLaunch(enabled bool) (shotState, error) {
	shell := svc.shell
	if !shell.allowAutoLaunch {
		return shell.state(), fmt.Errorf("开发版不写开机自启，装好之后再开")
	}
	if err := applyAutoLaunch(shell, enabled); err != nil {
		return shell.state(), err
	}
	if enabled {
		shell.setStatus("已开启开机自启。", false)
	} else {
		shell.setStatus("已关闭开机自启。", false)
	}
	return shell.state(), nil
}

// OpenDirectory 在资源管理器里打开保存文件夹。
func (svc *shotService) OpenDirectory() error {
	folder := svc.shell.resolveSaveFolder()
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	return mygo.Shell.OpenPath(folder)
}

// OpenLast 打开上一次截图的文件。
func (svc *shotService) OpenLast() error {
	shell := svc.shell
	if shell.lastFile == "" {
		return fmt.Errorf("还没有截过图")
	}
	return mygo.Shell.OpenPath(shell.lastFile)
}

// OpenClipboard 打开剪贴板历史窗。
func (svc *shotService) OpenClipboard() error {
	svc.shell.openClipboardWindow()
	return nil
}

// Quit 走正常退出流程。
func (svc *shotService) Quit() {
	svc.shell.markQuitSource("page-quit")
	mygo.App.Quit()
}

// hotkeyEditReply 是开始改键的回包，形状对齐原 IPC。
type hotkeyEditReply struct {
	Started bool   `json:"started"`
	Token   string `json:"token"`
	Message string `json:"message,omitempty"`
	Error   bool   `json:"error,omitempty"`
}

// beginLease 生成一次性 token，并先把本应用自己那颗键卸下来，让录入期间按键不被抢走。
// 租约只暂停 target 对应的那颗键，另一颗键保持原样。
func (s *webShell) beginLease(target string) (hotkeyEditReply, error) {
	if s.lease != nil {
		return hotkeyEditReply{Started: true, Token: s.lease.token}, nil
	}
	token := newLeaseToken()
	lease := &hotkeyLease{token: token, target: target}
	if target == "clipboard" {
		if s.clipHk != nil {
			lease.restore = s.clipHk.acc
			lease.wasRegistered = true
			s.clipHk.cleanup()
			s.clipHk = nil
		}
	} else if s.hk != nil {
		lease.restore = s.hk.acc
		lease.wasRegistered = true
		s.hk.cleanup()
		s.hk = nil
	}
	s.lease = lease
	return hotkeyEditReply{Started: true, Token: token}, nil
}

// restoreHotkeyAfterFailedSet 在保存失败时把租约里记着的原键注册回去。
func (s *webShell) restoreHotkeyAfterFailedSet(previous string, lease *hotkeyLease) {
	if lease != nil && lease.restore == "" {
		lease.restore = previous
	}
	if err := s.registerHotkey(previous); err != nil {
		s.setStatus(fmt.Sprintf("原来的快捷键 %s 没能恢复，可能被别的程序占用了。", acceleratorLabel(previous)), true)
	}
}

func newLeaseToken() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "lease"
	}
	return hex.EncodeToString(buf)
}

// actualAutoLaunch only reports a Run entry owned by the executable that is running.
func actualAutoLaunch() bool {
	if trialBuild == "isolated" || isolateProfile {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	value, err := readAutoLaunch(runKeyPath, autoLaunchValueName(exe))
	return err == nil && ownsAutoLaunch(exe, value)
}

// userPicturesDir 返回图片目录；取不到就退回用户主目录。测试可替换以核对调用次数。
var userPicturesDir = func() string {
	if dir, err := os.UserHomeDir(); err == nil {
		return filepath.Join(dir, "Pictures")
	}
	return "."
}
