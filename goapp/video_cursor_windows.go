package main

import (
	"syscall"
	"unsafe"
)

var (
	user32DLL        = syscall.NewLazyDLL("user32.dll")
	kernel32DLL      = syscall.NewLazyDLL("kernel32.dll")
	getCursorPosProc = user32DLL.NewProc("GetCursorPos")
	setCursorPosProc = user32DLL.NewProc("SetCursorPos")
	sendInputProc    = user32DLL.NewProc("SendInput")
	windowAtPoint    = user32DLL.NewProc("WindowFromPoint")
	rootWindow       = user32DLL.NewProc("GetAncestor")
	getUILanguage    = kernel32DLL.NewProc("GetUserDefaultUILanguage")

	setForegroundWindowProc = user32DLL.NewProc("SetForegroundWindow")
	getForegroundWindowProc = user32DLL.NewProc("GetForegroundWindow")
)

// foregroundWindow 返回当前前台窗口句柄（诊断用：看模拟点击前后谁在前台）。
func foregroundWindow() uintptr {
	h, _, _ := getForegroundWindowProc.Call()
	return h
}

// userUILanguage 返回界面语言标签；主语言 ID 为中文时给 zh-CN。
func userUILanguage() string {
	langid, _, _ := getUILanguage.Call()
	if langid == 0 {
		return ""
	}
	primary := langid & 0x3ff
	if primary == 0x04 {
		return "zh-CN"
	}
	return "en-US"
}

type winPoint struct {
	X int32
	Y int32
}

// getCursorPos 读当前光标位置（物理像素）；失败时返回 ok=false。
func getCursorPos() (int, int, bool) {
	var point winPoint
	ret, _, _ := getCursorPosProc.Call(uintptr(unsafe.Pointer(&point)))
	if ret == 0 {
		return 0, 0, false
	}
	return int(point.X), int(point.Y), true
}

const (
	inputMouse    = 0
	mouseLeftDown = 0x0002
	mouseLeftUp   = 0x0004
)

type mouseInput struct {
	dx        int32
	dy        int32
	mouseData uint32
	dwFlags   uint32
	time      uint32
	dwExtra   uintptr
}

type inputEvent struct {
	kind uint32
	_    uint32
	data [32]byte
}

// Click only the recorder window. If it is hidden, closed, moved or covered,
// do not click another window at the old coordinates.
func clickRecorder(hwnd uintptr) bool {
	clicked := false
	_ = withLocalWindowPixels(hwnd, func() error {
		bounds, err := overlayClientBounds(hwnd)
		if err != nil || bounds.Empty() {
			return err
		}
		x, y := bounds.Min.X+bounds.Dx()/2, bounds.Min.Y+bounds.Dy()/2
		// On Windows x64, POINT is passed as one 64-bit value.
		point := uintptr(uint64(uint32(x)) | uint64(uint32(y))<<32)
		ownsPoint := func() bool {
			target, _, _ := windowAtPoint.Call(point)
			root, _, _ := rootWindow.Call(target, 2) // GA_ROOT
			return target == hwnd || root == hwnd
		}
		px, py, ok := getCursorPos()
		if !ok || !ownsPoint() {
			return nil
		}
		if ret, _, _ := setCursorPosProc.Call(uintptr(x), uintptr(y)); ret == 0 {
			return nil
		}
		defer setCursorPosProc.Call(uintptr(px), uintptr(py))
		if !ownsPoint() {
			return nil
		}
		// 录制小窗平时不是前台：先试一下把它提到前台再点，免得第一次点击被当成“激活窗”吃掉。
		_, _, _ = setForegroundWindowProc.Call(hwnd)
		var events [2]inputEvent
		for i, flags := range [2]uint32{mouseLeftDown, mouseLeftUp} {
			events[i].kind = inputMouse
			(*mouseInput)(unsafe.Pointer(&events[i].data[0])).dwFlags = flags
		}
		n, _, _ := sendInputProc.Call(2, uintptr(unsafe.Pointer(&events[0])), unsafe.Sizeof(events[0]))
		clicked = n == 2
		if n == 1 {
			_, _, _ = sendInputProc.Call(1, uintptr(unsafe.Pointer(&events[1])), unsafe.Sizeof(events[1]))
		}
		return nil
	})
	return clicked
}
