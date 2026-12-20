package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
)

//go:embed webwelcome.js
var webWelcomePreloadScript string

// —— 首次运行引导 ——
// 安装器装完（含覆盖升级）后第一次启动问一遍要不要开机自启。
// 便携形态按原版不显示桌面图标选项，也不消费安装版的待问标记。

const (
	welcomeFlagName    = "welcome-done"
	welcomePendingName = "welcome-pending"
	installedMarker    = "jiegetu-go.installed"
)

// welcomeState 是引导页要的三项，字段名与原 preload 一致。
type welcomeState struct {
	Portable        bool `json:"portable"`
	AutoLaunch      bool `json:"autoLaunch"`
	DesktopShortcut bool `json:"desktopShortcut"`
}

// welcomeApplyPayload 是页面点「就这样开始」时回传的两项。
type welcomeApplyPayload struct {
	DesktopShortcut bool `json:"desktopShortcut"`
	AutoLaunch      bool `json:"autoLaunch"`
}

type welcomeService struct {
	shell *webShell
}

func (s *webShell) welcomeFiles() (flag, pending string, err error) {
	root, err := productProfileRoot()
	if err != nil {
		return "", "", err
	}
	return filepath.Join(root, welcomeFlagName), filepath.Join(root, welcomePendingName), nil
}

// installStamp 用 exe 的修改时间认「这一次安装」；覆盖安装会把 exe 换掉。
func installStamp() int64 {
	exe, err := os.Executable()
	if err != nil {
		return 0
	}
	info, err := os.Stat(exe)
	if err != nil {
		return 0
	}
	return info.ModTime().UnixMilli()
}

// maybeOpenWelcome 决定启动时要不要弹引导，弹了返回 true。
func (s *webShell) maybeOpenWelcome() bool {
	// 自检与试验不打扰，一律不弹。
	if isolateProfile {
		return false
	}
	// 开发期要预览界面时无条件打开。
	if os.Getenv("JGC_WELCOME") == "1" {
		s.openWelcome()
		return true
	}
	// 开发版不打扰，与原版 app.isPackaged 一致；发行版才允许写自启。
	if !s.allowAutoLaunch {
		return false
	}
	flag, pending, err := s.welcomeFiles()
	if err != nil {
		return false
	}
	// 安装器留下的待问标记：消费掉它，问一遍。
	if installedWelcome() {
		if _, err := os.Stat(pending); err == nil {
			s.openWelcome()
			return true
		}
	}
	// 问过就不再问。不用 exe 的毫秒时间当指纹：Go 截断、.NET 四舍五入，
	// 同一个文件能差 1 毫秒，结果每次启动都当新安装。
	if _, err := os.Stat(flag); err == nil {
		return false
	}
	s.openWelcome()
	return true
}

// openWelcome 建引导窗；一扇就够，已经开着就抬到前面。
func (s *webShell) openWelcome() {
	if s.welcome != nil {
		if s.welcome.IsMinimized() {
			s.welcome.Restore()
		}
		s.welcome.Show()
		s.welcome.Focus()
		return
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             "截个图",
		Width:             480,
		Height:            524,
		Frameless:         true,
		DisableResize:     true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		BackgroundColor:   "light-dark(#fbf8f2, #17231f)",
		URL:               "/renderer/welcome.html",
		Page: mygo.PageOptions{
			PreloadScript: webWelcomePreloadScript,
		},
	})
	if win == nil {
		return
	}
	s.welcome = win
	win.OnClosed(func() {
		if s.welcome == win {
			s.welcome = nil
		}
		// 引导关掉后也不弹设置窗：进托盘并冒一条已启动提示；没托盘才退回设置窗。
		if !s.quitting {
			if s.tray == nil {
				_ = s.openSettingsWindow("")
				return
			}
			s.noticeStarted()
		}
	})
}

// closeWelcome 关掉引导窗，并保证只关这一扇。
func (s *webShell) closeWelcome() {
	if s.welcome == nil {
		return
	}
	win := s.welcome
	s.welcome = nil
	if !win.IsDestroyed() {
		win.Close()
	}
}

// markWelcomeDone 记下安装位置与这次 exe 的时间，并消费掉待问标记。
func (s *webShell) markWelcomeDone() {
	s.writeWelcomeDone(installedWelcome())
}

func (s *webShell) writeWelcomeDone(installed bool) {
	flag, pending, err := s.welcomeFiles()
	if err != nil {
		return
	}
	exe, _ := os.Executable()
	record := map[string]any{
		"exe":   exe,
		"stamp": installStamp(),
	}
	if data, err := json.Marshal(record); err == nil {
		if dir := filepath.Dir(flag); dir != "" {
			_ = os.MkdirAll(dir, 0o755)
		}
		if err := os.WriteFile(flag, data, 0o644); err == nil && installed {
			_ = os.Remove(pending)
		}
	}
}

// The installer leaves this next to the executable. Portable builds omit it.
func installedWelcomeAt(exe string) bool {
	if !filepath.IsAbs(exe) {
		return false
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(exe), installedMarker))
	return err == nil && string(data) == "jiegetu-go-installed-v1\r\n"
}

func installedWelcome() bool {
	exe, err := os.Executable()
	return err == nil && installedWelcomeAt(exe)
}

// State 是引导页打开时的第一条请求。
func (svc *welcomeService) State() welcomeState {
	installed := installedWelcome()
	return welcomeState{
		Portable:        !installed,
		AutoLaunch:      actualAutoLaunch(),
		DesktopShortcut: installed && desktopShortcutExists(),
	}
}

// Apply 记下自启与桌面图标选择并收尾。
func (svc *welcomeService) Apply(payload welcomeApplyPayload) (map[string]any, error) {
	shell := svc.shell
	if err := applyAutoLaunch(shell, payload.AutoLaunch); err != nil {
		return nil, err
	}
	if installedWelcome() && payload.DesktopShortcut {
		if err := setDesktopShortcut(true); err != nil {
			return nil, err
		}
	}
	shell.markWelcomeDone()
	shell.closeWelcome()
	return map[string]any{"ok": true}, nil
}

// Skip 直接关掉也算看过了。
func (svc *welcomeService) Skip() (map[string]any, error) {
	svc.shell.markWelcomeDone()
	svc.shell.closeWelcome()
	return map[string]any{"ok": true}, nil
}

var readAutoLaunch = readRegistryString
var writeAutoLaunch = writeRegistryString

func autoLaunchValueName(exe string) string {
	if installedWelcomeAt(exe) {
		return "Jiegetu.Go.Installed"
	}
	return runValueName
}

func ownsAutoLaunch(exe, command string) bool {
	return strings.EqualFold(strings.TrimSpace(command), `"`+exe+`"`)
}

// 重装保留设置后，只有这份 Go 安装版曾明确启用的项才补写。
// 不沿用日用版的授权，不占用其他安装的同名项，无法读回时不猜测状态。
func (s *webShell) reconcileInstalledLaunch(exe string) error {
	if isolateProfile || !s.allowAutoLaunch || s.profile == nil || s.profile.loadErr != nil ||
		!s.profile.state.AutoLaunch || !s.profile.state.InstalledLaunch || !installedWelcomeAt(exe) {
		return nil
	}
	const name = "Jiegetu.Go.Installed"
	value, err := readAutoLaunch(runKeyPath, name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if ownsAutoLaunch(exe, value) {
		return nil
	}
	if value == "" {
		err = writeAutoLaunch(runKeyPath, name, `"`+exe+`"`)
		actual, readErr := readAutoLaunch(runKeyPath, name)
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return readErr
		}
		if ownsAutoLaunch(exe, actual) {
			return nil
		}
	}
	next := s.profile.state
	next.AutoLaunch, next.InstalledLaunch = false, false
	return errors.Join(errors.New("安装版自启未恢复，请在设置中检查"), err, s.saveSettings(next))
}

func applyAutoLaunch(shell *webShell, enabled bool) error {
	if !shell.allowAutoLaunch || isolateProfile {
		return fmt.Errorf("当前运行方式不写开机自启")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return setAutoLaunchForExe(shell, exe, enabled)
}

func setAutoLaunchForExe(shell *webShell, exe string, enabled bool) error {
	name := autoLaunchValueName(exe)
	previous, err := readAutoLaunch(runKeyPath, name)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("读不到当前开机自启项，未修改：%w", err)
	}
	owned := ownsAutoLaunch(exe, previous)
	if enabled && strings.TrimSpace(previous) != "" && !owned {
		return fmt.Errorf("另一份截个图已使用这个开机启动项，请先到那一版关闭")
	}
	changed := enabled != owned
	if changed {
		var command string
		if enabled {
			command = `"` + exe + `"`
		}
		if err := writeAutoLaunch(runKeyPath, name, command); err != nil {
			return err
		}
	}
	next := shell.profile.state
	next.AutoLaunch = enabled
	next.InstalledLaunch = enabled && name == "Jiegetu.Go.Installed"
	if err := shell.saveSettings(next); err != nil {
		if changed {
			if rollback := writeAutoLaunch(runKeyPath, name, previous); rollback != nil {
				return fmt.Errorf("设置没保存，开机自启项也未能还原：%w", rollback)
			}
		}
		return fmt.Errorf("设置没有保存成功，保留原来的开机自启状态：%w", err)
	}
	return nil
}
