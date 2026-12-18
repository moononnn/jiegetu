package main

import (
	"os"
	"unsafe"

	"github.com/egoist/mygo"
)

var scrollForegroundWindow = displayUser32.NewProc("GetForegroundWindow")

func scrollForegroundTarget() clipPasteTarget {
	hwnd, _, _ := scrollForegroundWindow.Call()
	if hwnd == 0 {
		return clipPasteTarget{}
	}
	var pid uint32
	id, _, _ := getOverlayWindowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if id == 0 || pid == 0 || int(pid) == os.Getpid() {
		return clipPasteTarget{}
	}
	return clipPasteTarget{hwnd: int(hwnd), pid: int(pid)}
}

func checkedScrollTarget(target clipPasteTarget) int {
	if target.hwnd <= 0 || target.pid <= 0 {
		return 0
	}
	var pid uint32
	id, _, _ := getOverlayWindowPID.Call(uintptr(target.hwnd), uintptr(unsafe.Pointer(&pid)))
	if id == 0 || int(pid) != target.pid {
		return 0
	}
	return target.hwnd
}

func canRunWithoutScrollBar(keys *scrollKeyController) bool {
	return keys != nil && keys.finish == scrollFinishAccelerator && keys.cancel == scrollCancelAccelerator
}

func scrollKeysSufficient(noBar, protected bool, keys *scrollKeyController) bool {
	return (!noBar && !protected) || canRunWithoutScrollBar(keys)
}

func confirmNoScrollBar(owner *mygo.Window, protectionFailed bool) bool {
	message := "选区外放不下浮条，要用无浮条模式吗？"
	if protectionFailed {
		message = "无法安全显示浮条，要用无浮条模式吗？"
	}
	result, err := mygo.Dialog.Message(mygo.MessageOptions{
		Parent: owner, Type: mygo.MessageWarning, Title: "长截图浮条",
		Message: message,
		Detail:  "无浮条模式不显示进度。Esc 完成，Ctrl+Alt+Esc 取消。采集时避免菜单或弹窗。",
		Buttons: []string{"无浮条开始", "返回框选"}, DefaultButton: 1, CancelButton: 1,
	})
	return err == nil && result.Button == 0
}
