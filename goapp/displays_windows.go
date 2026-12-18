package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// displayGeometry 是这一刻的物理桌面矩形，不是 MyGo 的 DIP 坐标。
type displayGeometry struct {
	Bounds  image.Rectangle `json:"bounds"`
	Primary bool            `json:"primary"`
}

type monitorRect struct{ left, top, right, bottom int32 }

type monitorInfo struct {
	size          uint32
	monitor, work monitorRect
	flags         uint32
}

var (
	displayUser32       = windows.NewLazySystemDLL("user32.dll")
	enumDisplayMonitors = displayUser32.NewProc("EnumDisplayMonitors")
	getMonitorInfo      = displayUser32.NewProc("GetMonitorInfoW")
	monitorFromWindow   = displayUser32.NewProc("MonitorFromWindow")
	setThreadDPI        = displayUser32.NewProc("SetThreadDpiAwarenessContext")
	flushDesktop        = windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmFlush")

	// 枚举是同步调用。复用单个回调，避免每次枚举都分配一个无法释放的 Go thunk。
	displayEnumMu       sync.Mutex
	displayEnumSink     func(uintptr) uintptr
	displayEnumCallback = syscall.NewCallback(func(monitor, _, _, _ uintptr) uintptr { return displayEnumSink(monitor) })
)

var desktopFlushSlot = make(chan struct{}, 1)

// 等待隐藏之后的合成刷新，再启动取帧。Windows 不承诺刷新整个会话；
// 试验窗不入镜仍须真机对照。超时或取消时不启动取帧，也不堆叠刷新调用。
func waitForDesktopRefresh(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case desktopFlushSlot <- struct{}{}:
	default:
		return errors.New("上次桌面合成刷新尚未结束")
	}
	result := make(chan error, 1)
	go func() {
		defer func() { <-desktopFlushSlot }()
		if err := flushDesktop.Find(); err != nil {
			result <- err
			return
		}
		hr, _, _ := flushDesktop.Call()
		if hr != 0 {
			result <- fmt.Errorf("DwmFlush 失败：0x%08X", uint32(hr))
			return
		}
		result <- nil
	}()
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return fmt.Errorf("等待桌面合成刷新中断：%w", ctx.Err())
	}
}

// windowDisplayBounds 在隐藏试验窗之前调用。窗口跨屏时 Windows 选择覆盖面积最大的屏；
// 窗口完全不在任何屏上时明确失败，不偷偷改截主屏。
func windowDisplayBounds(hwnd uintptr) (image.Rectangle, error) {
	var bounds image.Rectangle
	err := withLocalWindowPixels(hwnd, func() error {
		const defaultToNull = 0
		monitor, _, _ := monitorFromWindow.Call(hwnd, defaultToNull)
		if monitor == 0 {
			return errors.New("试验窗不在可用显示器上")
		}
		display, err := readDisplayGeometry(monitor)
		bounds = display.Bounds
		return err
	})
	return bounds, err
}

func readDisplayGeometry(monitor uintptr) (displayGeometry, error) {
	info := monitorInfo{size: uint32(unsafe.Sizeof(monitorInfo{}))}
	ok, _, err := getMonitorInfo.Call(monitor, uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		return displayGeometry{}, fmt.Errorf("读取显示器边界失败：%w", err)
	}
	bounds := monitorRectImage(info.monitor)
	if bounds.Empty() {
		return displayGeometry{}, errors.New("Windows 返回空显示器边界")
	}
	return displayGeometry{Bounds: bounds, Primary: info.flags&1 != 0}, nil
}

func physicalDisplays() ([]displayGeometry, error) {
	displayEnumMu.Lock()
	defer displayEnumMu.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	const perMonitorAwareV2 = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4)
	if err := setThreadDPI.Find(); err != nil {
		return nil, fmt.Errorf("无法读取物理显示器坐标：%w", err)
	}
	previous, _, err := setThreadDPI.Call(perMonitorAwareV2)
	if previous == 0 {
		return nil, fmt.Errorf("设置线程 DPI 上下文失败：%w", err)
	}
	defer setThreadDPI.Call(previous)

	var out []displayGeometry
	var infoErr error
	displayEnumSink = func(monitor uintptr) uintptr {
		display, err := readDisplayGeometry(monitor)
		if err != nil {
			infoErr = err
			return 0
		}
		out = append(out, display)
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
