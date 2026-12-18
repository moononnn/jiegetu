package main

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 选区窗首帧保护：WebView2 窗口的网页在窗口显示之后才提交第一帧，Show 到那一帧
// 之间 DWM 显示的是窗口底色（整帧平均色，看起来就是一块灰黑全屏遮罩）。
// 先用 DWMWA_CLOAK 把已显示的逻辑窗口藏起来，等页面报首帧、DWM 合成过这一帧后
// 再取消 cloak；窗口第一次出现在用户面前时就是画好的冻结帧。
//
// DWMWA_CLOAK 只对用户隐藏窗口，窗口对 Win32 仍是可见的且仍由 DWM 合成，
// 所以 WebView2 照常渲染（mygo 对原生界面的首帧也是同样的做法）。

var dwmSetWindowAttribute = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")

const (
	dwmwaCloak = 13 // DWMWA_CLOAK
	// 等 DWM 合成一帧的上下界：DwmFlush 可能立刻返回，也可能一直等桌面有别的变化。
	cloakCompositionMin = time.Second / 120
	cloakCompositionMax = 4 * time.Second / 60
)

// setWindowCloaked 设置或取消 DWMWA_CLOAK；拿不到句柄或系统不支持时返回 false。
func setWindowCloaked(hwnd uintptr, cloaked bool) bool {
	if hwnd == 0 {
		return false
	}
	if err := dwmSetWindowAttribute.Find(); err != nil {
		return false
	}
	value := int32(0)
	if cloaked {
		value = 1
	}
	hr, _, _ := dwmSetWindowAttribute.Call(hwnd, dwmwaCloak, uintptr(unsafe.Pointer(&value)), unsafe.Sizeof(value))
	return hr == 0
}

// waitForDwmComposition 等 DWM 把刚提交的那一帧合成一次，放在后台 goroutine 里跑
// 并有上下界（DwmFlush 在主线程上可能等待长时间不返回）。
func waitForDwmComposition() {
	if err := flushDesktop.Find(); err != nil {
		return
	}
	start := time.Now()
	done := make(chan struct{})
	go func() {
		flushDesktop.Call()
		close(done)
	}()
	timer := time.NewTimer(cloakCompositionMax)
	select {
	case <-done:
	case <-timer.C:
	}
	timer.Stop()
	if d := cloakCompositionMin - time.Since(start); d > 0 {
		time.Sleep(d)
	}
}
