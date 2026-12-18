package main

import (
	"errors"
	"fmt"
	"image"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fitScrollBarWindowImpl 用现有 overlay 的自有 HWND 物理定位把浮条放到目标
// 物理客户区；owner 非零时必须属于本进程。显示前调用，失败即销毁、拒绝采集。
func fitScrollBarWindowImpl(hwnd, owner uintptr, target image.Rectangle) error {
	if owner != 0 {
		var pid uint32
		thread, _, _ := getOverlayWindowPID.Call(owner, uintptr(unsafe.Pointer(&pid)))
		if thread == 0 || pid != uint32(os.Getpid()) {
			return errors.New("owner 窗口不属于本进程")
		}
	}
	return fitOverlayWindow(hwnd, target)
}

// scrollBarOuterBounds 读真实物理外框（含边框），同样在窗口物理坐标上下文中。
func scrollBarOuterBounds(hwnd uintptr) (image.Rectangle, error) {
	var out image.Rectangle
	err := withLocalWindowPixels(hwnd, func() error {
		var r monitorRect
		if ok, _, err := getOverlayWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 {
			return fmt.Errorf("读取浮条外边界：%w", err)
		}
		out = monitorRectImage(r)
		return nil
	})
	return out, err
}

// verifyScrollBarWindowImpl 在 show 后校验：客户区仍等于目标，真实外框仍在
// work 内且不与 ROI 相交。外框含边框，越界按保守拒绝。
func verifyScrollBarWindowImpl(hwnd uintptr, bar, work, roi image.Rectangle) error {
	if err := verifyOverlayClient(hwnd, bar); err != nil {
		return err
	}
	client, err := overlayClientBounds(hwnd)
	if err != nil {
		return err
	}
	if !scrollBarPlacementValid(client, work, roi) {
		return fmt.Errorf("浮条客户区 %v 超出 work %v 或盖住 ROI %v", client, work, roi)
	}
	outer, err := scrollBarOuterBounds(hwnd)
	if err != nil {
		return err
	}
	if !scrollBarPlacementValid(outer, work, roi) {
		return fmt.Errorf("浮条外框 %v 超出 work %v 或盖住 ROI %v", outer, work, roi)
	}
	return nil
}

type scrollBarMonitor struct {
	handle uintptr
	bounds image.Rectangle
	work   image.Rectangle
}

var (
	shcoreDLL     = windows.NewLazySystemDLL("shcore.dll")
	getMonitorDPI = shcoreDLL.NewProc("GetDpiForMonitor")
)

// queryScrollBarWork 用新鲜 Win32 显示器信息定位 owner 所在物理屏：
// 中心命中显示器矩形优先，精确 bounds 次之；随后校验 owner 在该物理屏内，
// 并用该屏句柄的 GetDpiForMonitor 取缩放。无 DPR 猜测。
func queryScrollBarWork(owner image.Rectangle) (work image.Rectangle, scale float64, err error) {
	if owner.Empty() {
		return image.Rectangle{}, 0, errors.New("owner 物理矩形为空")
	}
	monitors, err := enumScrollBarMonitors()
	if err != nil {
		return image.Rectangle{}, 0, err
	}
	center := image.Pt(owner.Min.X+owner.Dx()/2, owner.Min.Y+owner.Dy()/2)
	idx, err := matchScrollBarMonitor(monitors, owner, center)
	if err != nil {
		return image.Rectangle{}, 0, err
	}
	m := monitors[idx]
	if !owner.In(m.bounds) {
		return image.Rectangle{}, 0, fmt.Errorf("owner %v 不在物理屏 %v 内", owner, m.bounds)
	}
	scale, err = scrollBarScaleForHandle(m.handle, center)
	if err != nil {
		return image.Rectangle{}, 0, err
	}
	return m.work, scale, nil
}

// matchScrollBarMonitor 优先用 owner 中心命中的物理矩形，再用精确 bounds。
func matchScrollBarMonitor(monitors []scrollBarMonitor, owner image.Rectangle, center image.Point) (int, error) {
	for i, m := range monitors {
		if rectContainsPoint(m.bounds, center) {
			return i, nil
		}
	}
	for i, m := range monitors {
		if m.bounds == owner {
			return i, nil
		}
	}
	return 0, fmt.Errorf("owner %v 不在任何当前物理屏内", owner)
}

// enumScrollBarMonitors 枚举当前物理屏及其 work area（物理像素）。
func enumScrollBarMonitors() ([]scrollBarMonitor, error) {
	displayEnumMu.Lock()
	defer displayEnumMu.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	const perMonitorAwareV2 = ^uintptr(3)
	if err := setThreadDPI.Find(); err != nil {
		return nil, fmt.Errorf("无法读取物理显示器坐标：%w", err)
	}
	previous, _, err := setThreadDPI.Call(perMonitorAwareV2)
	if previous == 0 {
		return nil, fmt.Errorf("设置窗口物理坐标上下文：%w", err)
	}
	defer setThreadDPI.Call(previous)

	var out []scrollBarMonitor
	var infoErr error
	displayEnumSink = func(handle uintptr) uintptr {
		info := monitorInfo{size: uint32(unsafe.Sizeof(monitorInfo{}))}
		ok, _, err := getMonitorInfo.Call(handle, uintptr(unsafe.Pointer(&info)))
		if ok == 0 {
			infoErr = fmt.Errorf("读取显示器边界失败：%w", err)
			return 0
		}
		out = append(out, scrollBarMonitor{handle: handle, bounds: monitorRectImage(info.monitor), work: monitorRectImage(info.work)})
		return 1
	}
	defer func() { displayEnumSink = nil }()
	ok, _, err := enumDisplayMonitors.Call(0, 0, displayEnumCallback, 0)
	if infoErr != nil {
		return nil, infoErr
	}
	if ok == 0 {
		return nil, fmt.Errorf("枚举显示器失败：%w", err)
	}
	if len(out) == 0 {
		return nil, errors.New("没有可用显示器")
	}
	return out, nil
}

// scrollBarScaleForHandle 用匹配屏句柄读取每显示器 DPI；失败不做猜测。
func scrollBarScaleForHandle(handle uintptr, center image.Point) (float64, error) {
	info := monitorInfo{size: uint32(unsafe.Sizeof(monitorInfo{}))}
	if ok, _, err := getMonitorInfo.Call(handle, uintptr(unsafe.Pointer(&info))); ok == 0 {
		return 0, fmt.Errorf("读取显示器句柄边界失败：%w", err)
	}
	if !rectContainsPoint(monitorRectImage(info.monitor), center) {
		return 0, errors.New("显示器句柄与 owner 中心不符")
	}
	var dpiX, dpiY uint32
	hr, _, err := getMonitorDPI.Call(handle, 0, uintptr(unsafe.Pointer(&dpiX)), uintptr(unsafe.Pointer(&dpiY)))
	if hr != 0 || dpiX == 0 {
		return 0, fmt.Errorf("读取显示器 DPI 失败：0x%08X：%w", uint32(hr), err)
	}
	return scrollBarScaleFromDPI(dpiX), nil
}

func scrollBarScaleFromDPI(dpi uint32) float64 {
	return float64(dpi) / 96
}

func rectContainsPoint(r image.Rectangle, p image.Point) bool {
	return p.X >= r.Min.X && p.X < r.Max.X && p.Y >= r.Min.Y && p.Y < r.Max.Y
}
