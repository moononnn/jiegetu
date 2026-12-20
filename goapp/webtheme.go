package main

import (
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

// currentTheme 把设置里的 source 与系统状态合成页面要的 themeState。
func currentTheme(source string) themeState {
	if source != "light" && source != "dark" {
		source = "system"
	}
	dark := false
	if source == "dark" {
		dark = true
	} else if source == "system" {
		if light, ok := windowsAppsUseLightTheme(); ok {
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

// watchSystemTheme 在跟随系统时跟随变化；返回的函数解除订阅。
func (s *webShell) watchSystemTheme() func() {
	stop := make(chan struct{})
	go func() {
		last, _ := windowsAppsUseLightTheme()
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				light, ok := windowsAppsUseLightTheme()
				if !ok || light == last {
					continue
				}
				last = light
				next := currentTheme(s.profile.state.Theme)
				s.postToMain(func() {
					s.theme = next
					s.emitStatus()
				})
			}
		}
	}()
	var once bool
	return func() {
		if once {
			return
		}
		once = true
		close(stop)
	}
}
