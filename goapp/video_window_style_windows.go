package main

import (
	"syscall"
)

// 给录制遮罩/叠加层两扇置顶窗补上旧 Electron 版的窗属性：
// 不可激活（WS_EX_NOACTIVATE，对应 Electron 的 focusable:false）与工具窗（WS_EX_TOOLWINDOW）。
// 旧版当年这两样都在，录 B 站网页视频没出过「页面整页冻住」；新版 mygo 建窗默认带的是普通顶层窗，
// 这里在显示之前把它们对齐。
const (
	gwlExStyle     = ^uintptr(19) // GWL_EXSTYLE = -20
	wsExNoActivate = 0x08000000
	wsExToolWindow = 0x00000080
)

var (
	videoWinUser32       = syscall.NewLazyDLL("user32.dll")
	procGetWindowLongPtr = videoWinUser32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtr = videoWinUser32.NewProc("SetWindowLongPtrW")
)

// applyLegacyOverlayStyle 改窗口扩展样式；句柄无效时什么都不做（测试里的伪窗）。
func applyLegacyOverlayStyle(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	ex, _, _ := procGetWindowLongPtr.Call(hwnd, gwlExStyle)
	work := ex | wsExNoActivate | wsExToolWindow
	if work == ex {
		return
	}
	_, _, _ = procSetWindowLongPtr.Call(hwnd, gwlExStyle, work)
}
