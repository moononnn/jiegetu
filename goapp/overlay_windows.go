package main

import (
	"errors"
	"fmt"
	"image"
	"math"
	"os"
	"runtime"
	"unsafe"
)

var (
	getOverlayWindowPID   = displayUser32.NewProc("GetWindowThreadProcessId")
	getOverlayWindowRect  = displayUser32.NewProc("GetWindowRect")
	getOverlayClientRect  = displayUser32.NewProc("GetClientRect")
	overlayClientToScreen = displayUser32.NewProc("ClientToScreen")
	setOverlayWindowPos   = displayUser32.NewProc("SetWindowPos")
	overlayIsVisible      = displayUser32.NewProc("IsWindowVisible")
)

// fitOverlayWindow 只调整尚未显示的本进程选区窗。跨 DPI 迁移可能改变边框，
// 因此至多再校正一次，最终以读回的物理客户区为准。
func fitOverlayWindow(hwnd uintptr, target image.Rectangle) error {
	if err := validateROI(target, captureMaxPixels); err != nil {
		return err
	}
	return withLocalWindowPixels(hwnd, func() error {
		if visible, _, _ := overlayIsVisible.Call(hwnd); visible != 0 {
			return errors.New("不能调整已显示的选区窗")
		}
		for attempt := 0; attempt < 2; attempt++ {
			client, err := overlayClientBounds(hwnd)
			if err != nil {
				return err
			}
			if client == target {
				return nil
			}
			var current monitorRect
			if ok, _, err := getOverlayWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&current))); ok == 0 {
				return fmt.Errorf("读取选区窗口边界：%w", err)
			}
			wanted, err := outerForOverlayClient(monitorRectImage(current), client, target)
			if err != nil {
				return err
			}
			const noZOrder, noActivate, noOwnerZOrder = 0x0004, 0x0010, 0x0200
			if ok, _, err := setOverlayWindowPos.Call(hwnd, 0, uintptr(wanted.Min.X), uintptr(wanted.Min.Y), uintptr(wanted.Dx()), uintptr(wanted.Dy()), noZOrder|noActivate|noOwnerZOrder); ok == 0 {
				return fmt.Errorf("设置物理选区窗口边界：%w", err)
			}
		}
		return verifyOverlayClient(hwnd, target)
	})
}

func checkOverlayWindow(hwnd uintptr, target image.Rectangle) error {
	return withLocalWindowPixels(hwnd, func() error { return verifyOverlayClient(hwnd, target) })
}

func verifyOverlayClient(hwnd uintptr, target image.Rectangle) error {
	got, err := overlayClientBounds(hwnd)
	if err != nil {
		return err
	}
	if got != target {
		return fmt.Errorf("选区窗口实际边界 %v 与截图 %v 不一致", got, target)
	}
	return nil
}

func withLocalWindowPixels(hwnd uintptr, fn func() error) error {
	var pid uint32
	thread, _, _ := getOverlayWindowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if thread == 0 || pid != uint32(os.Getpid()) {
		return errors.New("窗口已关闭或不属于本进程")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := setThreadDPI.Find(); err != nil {
		return err
	}
	previous, _, err := setThreadDPI.Call(^uintptr(3)) // Per-Monitor Aware V2
	if previous == 0 {
		return fmt.Errorf("设置窗口物理坐标上下文：%w", err)
	}
	defer setThreadDPI.Call(previous)
	return fn()
}

func overlayClientBounds(hwnd uintptr) (image.Rectangle, error) {
	var r monitorRect
	if ok, _, err := getOverlayClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 {
		return image.Rectangle{}, fmt.Errorf("读取选区客户区：%w", err)
	}
	var origin struct{ x, y int32 }
	if ok, _, err := overlayClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&origin))); ok == 0 {
		return image.Rectangle{}, fmt.Errorf("读取选区窗物理原点：%w", err)
	}
	bounds := monitorRectImage(r).Add(image.Pt(int(origin.x), int(origin.y)))
	if bounds.Empty() {
		return image.Rectangle{}, errors.New("选区客户区为空")
	}
	return bounds, nil
}

func monitorRectImage(r monitorRect) image.Rectangle {
	return image.Rectangle{Min: image.Pt(int(r.left), int(r.top)), Max: image.Pt(int(r.right), int(r.bottom))}
}

func outerForOverlayClient(outer, client, target image.Rectangle) (image.Rectangle, error) {
	if outer.Empty() || client.Empty() || !client.In(outer) || target.Empty() {
		return image.Rectangle{}, errors.New("选区客户区或边框尺寸异常")
	}
	result := image.Rectangle{Min: target.Min.Add(outer.Min.Sub(client.Min)), Max: target.Max.Add(outer.Max.Sub(client.Max))}
	if result.Min.X < math.MinInt32 || result.Min.Y < math.MinInt32 ||
		result.Max.X > math.MaxInt32 || result.Max.Y > math.MaxInt32 ||
		result.Dx() > math.MaxInt32 || result.Dy() > math.MaxInt32 {
		return image.Rectangle{}, errors.New("选区窗物理边界超出 Win32 范围")
	}
	return result, nil
}
