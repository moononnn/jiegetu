package main

import (
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// 主题三态：跟随系统 / 浅色 / 深色。系统深浅从 Windows 个人化设置读，
// 变化时推给设置页；页面外观由 MyGo 的 prefers-color-scheme 跟随（浅色/深色强制切换也走这里）。

// windowsAppsUseLightTheme 读的是「应用模式」而不是任务栏颜色。
func windowsAppsUseLightTheme() (bool, bool) {
	value, err := readRegistryDWORD(
		`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`,
		"AppsUseLightTheme",
	)
	if err != nil {
		return true, false
	}
	return value != 0, true
}

// systemThemeLight 读系统当前是否为浅色；测试可替换来隔离注册表。
var systemThemeLight = windowsAppsUseLightTheme

// systemThemePollInterval 是跟随系统时的检查间隔；测试可替换。
var systemThemePollInterval = 3 * time.Second

// currentTheme 把设置里的 source 与系统状态合成页面要的 themeState。
func currentTheme(source string) themeState {
	if source != "light" && source != "dark" {
		source = "system"
	}
	dark := false
	if source == "dark" {
		dark = true
	} else if source == "system" {
		if light, ok := systemThemeLight(); ok {
			dark = !light
		}
	}
	return themeState{Source: source, Dark: dark}
}

// applyNativeThemeSource 是测试可替换的入口：把三态交给 MyGo，让所有页面的 prefers-color-scheme 跟着变。
var applyNativeThemeSource = func(source string) {
	mygo.Theme.SetSource(mygo.ThemeSource(source))
}

func normalizeThemeSource(source string) string {
	if source == "light" || source == "dark" {
		return source
	}
	return "system"
}

// applyNativeTheme 让 WebView2/页面的媒体查询跟随应用设置（而不只是系统）；启动前也可调用。
func applyNativeTheme(source string) {
	applyNativeThemeSource(normalizeThemeSource(source))
}

// postWatchedTheme 把系统主题变化交回主线程刷新设置页；测试可替换。
var postWatchedTheme = func(s *webShell, next themeState) {
	s.postToMain(func() {
		s.theme = next
		s.emitStatus()
	})
}

// setThemeSource 记录当前主题档位快照（配置本身只在主线程读写，监听协程只读这份快照）。
func (s *webShell) setThemeSource(source string) {
	s.themeSource.Store(normalizeThemeSource(source))
}

func (s *webShell) themeSourceValue() string {
	if value, ok := s.themeSource.Load().(string); ok {
		return value
	}
	return "system"
}

// notifyThemeSourceChanged 在主题档位改动后叫醒监听立即核对（切回跟随系统时不用等下一个轮询点）。
func (s *webShell) notifyThemeSourceChanged() {
	if wake := s.themeWake; wake != nil {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

// watchSystemTheme 在跟随系统时跟着系统深浅变化；固定浅色/深色时完全不读注册表（不轮询）。
// 切回跟随系统时通过 notifyThemeSourceChanged 立即核对并同步。返回的函数解除订阅（可重复调用）。
func (s *webShell) watchSystemTheme() func() {
	stop := make(chan struct{})
	wake := make(chan struct{}, 1)
	s.themeWake = wake
	var once sync.Once
	go func() {
		last := false
		haveLast := false
		check := func(force bool) {
			if s.themeSourceValue() != "system" {
				return
			}
			light, ok := systemThemeLight()
			if !ok {
				return
			}
			changed := haveLast && light != last
			haveLast = true
			last = light
			if changed || force {
				postWatchedTheme(s, themeState{Source: "system", Dark: !light})
			}
		}
		check(false)
		ticker := time.NewTicker(systemThemePollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-wake:
				// 刚切回跟随系统：立刻核对并同步，不等轮询。
				check(true)
			case <-ticker.C:
				check(false)
			}
		}
	}()
	return func() {
		once.Do(func() { close(stop) })
	}
}
