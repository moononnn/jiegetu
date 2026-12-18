//go:build windows

package main

import (
	"strings"
	"syscall"
	"unsafe"
)

// WebView2 在屏幕共享期间会单独弹一个「… is sharing your screen（Stop sharing / Hide）」
// 提示窗（属于 WebView2 自己的进程）。WebView2 没有提供关掉它的接口：ScreenCaptureStarting
// 只能拦下整次共享。这里在录制期间按窗口隐藏它：枚举顶层可见窗，只动 msedgewebview2.exe
// 的窗（我们的浮条等窗口属于自己进程，不会被碰）。

var (
	shareBarUser32               = syscall.NewLazyDLL("user32.dll")
	shareBarEnumWindows          = shareBarUser32.NewProc("EnumWindows")
	shareBarGetWindowThreadPID   = shareBarUser32.NewProc("GetWindowThreadProcessId")
	shareBarIsWindowVisible      = shareBarUser32.NewProc("IsWindowVisible")
	shareBarShowWindow           = shareBarUser32.NewProc("ShowWindow")
	shareBarGetWindowText        = shareBarUser32.NewProc("GetWindowTextW")
	shareBarGetClassName         = shareBarUser32.NewProc("GetClassNameW")
	shareBarKernel32             = syscall.NewLazyDLL("kernel32.dll")
	shareBarOpenProcess          = shareBarKernel32.NewProc("OpenProcess")
	shareBarQueryFullProcessName = shareBarKernel32.NewProc("QueryFullProcessImageNameW")
	shareBarCloseHandle          = shareBarKernel32.NewProc("CloseHandle")

	shareBarHidden int
	shareBarInfo   string
)

const swHide = 0

var shareBarEnumProc = syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
	if v, _, _ := shareBarIsWindowVisible.Call(hwnd); v == 0 {
		return 1
	}
	var pid uint32
	_, _, _ = shareBarGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 || !isWebView2Image(pid) {
		return 1
	}
	_, _, _ = shareBarShowWindow.Call(hwnd, swHide)
	shareBarHidden++
	if shareBarInfo == "" {
		shareBarInfo = windowCaption(hwnd)
	}
	return 1
})

// windowCaption 取窗口标题与类名，只用于诊断。
func windowCaption(hwnd uintptr) string {
	tbuf := make([]uint16, 300)
	n, _, _ := shareBarGetWindowText.Call(hwnd, uintptr(unsafe.Pointer(&tbuf[0])), uintptr(len(tbuf)))
	cbuf := make([]uint16, 200)
	m, _, _ := shareBarGetClassName.Call(hwnd, uintptr(unsafe.Pointer(&cbuf[0])), uintptr(len(cbuf)))
	return syscall.UTF16ToString(tbuf[:n]) + "|" + syscall.UTF16ToString(cbuf[:m])
}

// isWebView2Image 判断 pid 是不是 WebView2 的浏览器进程（msedgewebview2.exe）。
func isWebView2Image(pid uint32) bool {
	const processQueryLimitedInformation = 0x1000
	h, _, _ := shareBarOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if h == 0 {
		return false
	}
	defer shareBarCloseHandle.Call(h)
	buf := make([]uint16, 600)
	n := uint32(len(buf))
	r, _, _ := shareBarQueryFullProcessName.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	if r == 0 || n == 0 {
		return false
	}
	return strings.HasSuffix(strings.ToLower(syscall.UTF16ToString(buf[:n])), `\msedgewebview2.exe`)
}

// hideWebViewSharingBar 藏掉当前可见的 WebView2 顶层窗，返回藏了几个以及第一个窗的标题|类名。
func hideWebViewSharingBar() (int, string) {
	shareBarHidden, shareBarInfo = 0, ""
	_, _, _ = shareBarEnumWindows.Call(shareBarEnumProc, 0)
	return shareBarHidden, shareBarInfo
}
