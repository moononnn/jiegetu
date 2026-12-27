package main

import (
	"image"
	"math"
	"time"
	"unsafe"

	"github.com/egoist/mygo"
)

// 一摞面板跟随输入框定位：热键按下时借常驻剪贴板组件问一下当前焦点输入框的
// 物理矩形（UIA / 光标兜底），再把面板摆到它上方。任何一步拿不到都不乱猜，
// 退回目标窗口或工作区居中，绝不固定在屏幕左上角。
const (
	stashInputRectTimeout = 900 * time.Millisecond
	// stashAnchorGrace 是热键到先亮面板前最多等 UIA 锚点的时长；超过就先用窗口矩形/上次锚点占位。
	stashAnchorGrace      = 150 * time.Millisecond
	stashPanelGap         = 10
	stashPanelMargin      = 8
	stashPreviewChromeW   = 32 // 看大图窗左右边距（CSS 舞台两侧各 16）
	stashPreviewChromeH   = 84 // 看大图窗标题栏 44 + 底栏 40
)

type stashAnchor struct {
	Valid  bool
	Rect   image.Rectangle // 输入框（或光标）物理矩形
	Window image.Rectangle // 目标窗口物理矩形，拿不到输入框时居中兜底用
	Source string
}

type stashDisplayInfo struct {
	ID             int64
	PhysicalBounds image.Rectangle
	DIPBounds      mygo.Rectangle
	DIPWorkArea    mygo.Rectangle
	Scale          float64
	Primary        bool
}

// stashDisplayForRect 找矩形所在显示器：先看中心点命中，再看最大重叠。
func stashDisplayForRect(rect image.Rectangle, displays []stashDisplayInfo) (stashDisplayInfo, bool) {
	if len(displays) == 0 {
		return stashDisplayInfo{}, false
	}
	centerX := rect.Min.X + rect.Dx()/2
	centerY := rect.Min.Y + rect.Dy()/2
	for _, display := range displays {
		bounds := display.PhysicalBounds
		if centerX >= bounds.Min.X && centerX < bounds.Max.X && centerY >= bounds.Min.Y && centerY < bounds.Max.Y {
			return display, true
		}
	}
	best := -1
	bestArea := int64(0)
	for i, display := range displays {
		overlap := rect.Intersect(display.PhysicalBounds)
		if overlap.Dx() > 0 && overlap.Dy() > 0 {
			area := int64(overlap.Dx()) * int64(overlap.Dy())
			if area > bestArea {
				best, bestArea = i, area
			}
		}
	}
	if best >= 0 {
		return displays[best], true
	}
	return displays[0], true
}

// stashPhysicalRectToDIP 把物理像素矩形换算到 MyGo 的 DIP 屏幕坐标，并返回它所在屏的工作区（DIP）。
func stashPhysicalRectToDIP(rect image.Rectangle, displays []stashDisplayInfo) (mygo.Rectangle, mygo.Rectangle, bool) {
	display, ok := stashDisplayForRect(rect, displays)
	if !ok || display.Scale <= 0 || display.DIPBounds.Width <= 0 || display.DIPBounds.Height <= 0 {
		return mygo.Rectangle{}, mygo.Rectangle{}, false
	}
	toDIP := func(px int) int {
		return int(math.Round(float64(px) / display.Scale))
	}
	dip := mygo.Rectangle{
		X:      display.DIPBounds.X + toDIP(rect.Min.X-display.PhysicalBounds.Min.X),
		Y:      display.DIPBounds.Y + toDIP(rect.Min.Y-display.PhysicalBounds.Min.Y),
		Width:  toDIP(rect.Dx()),
		Height: toDIP(rect.Dy()),
	}
	if dip.Width < 1 {
		dip.Width = 1
	}
	if dip.Height < 1 {
		dip.Height = 1
	}
	return dip, display.DIPWorkArea, true
}

func stashClampValue(value, low, high int) int {
	if high < low {
		high = low
	}
	if value < low {
		return low
	}
	if value > high {
		return high
	}
	return value
}

// stashPanelPosition 是纯摆位：优先输入框上方，放不下改下方，再不行收进工作区；
// 没有输入框就居中在目标窗口里，连窗口都没有才居中在工作区。
func stashPanelPosition(width, height int, anchorDIP mygo.Rectangle, anchorOK bool, targetDIP mygo.Rectangle, targetOK bool, work mygo.Rectangle) (int, int) {
	minX := work.X + stashPanelMargin
	maxX := work.X + work.Width - stashPanelMargin - width
	if maxX < minX {
		maxX = minX
	}
	minY := work.Y + stashPanelMargin
	maxY := work.Y + work.Height - stashPanelMargin - height
	if maxY < minY {
		maxY = minY
	}
	if !anchorOK || anchorDIP.Width <= 0 || anchorDIP.Height <= 0 {
		if targetOK && targetDIP.Width > 0 && targetDIP.Height > 0 {
			x := targetDIP.X + targetDIP.Width/2 - width/2
			y := targetDIP.Y + targetDIP.Height/2 - height/2
			return stashClampValue(x, minX, maxX), stashClampValue(y, minY, maxY)
		}
		x := work.X + (work.Width-width)/2
		y := work.Y + (work.Height-height)/2
		return stashClampValue(x, minX, maxX), stashClampValue(y, minY, maxY)
	}
	x := anchorDIP.X + anchorDIP.Width/2 - width/2
	y := anchorDIP.Y - stashPanelGap - height
	if y < minY {
		below := anchorDIP.Y + anchorDIP.Height + stashPanelGap
		if below <= maxY {
			y = below
		} else {
			y = minY
		}
	}
	return stashClampValue(x, minX, maxX), stashClampValue(y, minY, maxY)
}

func stashDisplaysSnapshot() []stashDisplayInfo {
	monitors, err := enumScrollBarMonitors()
	if err != nil || len(monitors) == 0 {
		return nil
	}
	live := mygo.Screen.Displays()
	out := make([]stashDisplayInfo, 0, len(monitors))
	for _, monitor := range monitors {
		var display mygo.Display
		found := false
		for _, candidate := range live {
			if candidate.ID == int64(monitor.handle) {
				display = candidate
				found = true
				break
			}
		}
		if !found || display.ScaleFactor <= 0 || display.Bounds.Width <= 0 || display.Bounds.Height <= 0 {
			continue
		}
		out = append(out, stashDisplayInfo{
			ID:             int64(monitor.handle),
			PhysicalBounds: monitor.bounds,
			DIPBounds:      display.Bounds,
			DIPWorkArea:    display.WorkArea,
			Scale:          display.ScaleFactor,
			Primary:        display.Primary,
		})
	}
	return out
}

// stashPanelBounds 算出面板的 DIP 外框。没有显示快照时退回居中估算，保证不会落在 0,0。
func stashPanelBounds(width, height int, anchor stashAnchor, displays []stashDisplayInfo) mygo.Rectangle {
	if len(displays) > 0 {
		var work mygo.Rectangle
		var anchorDIP mygo.Rectangle
		anchorOK := false
		if anchor.Valid {
			if dip, workArea, ok := stashPhysicalRectToDIP(anchor.Rect, displays); ok {
				anchorDIP, work, anchorOK = dip, workArea, true
			}
		}
		var targetDIP mygo.Rectangle
		targetOK := false
		if anchor.Window.Dx() > 0 && anchor.Window.Dy() > 0 {
			if dip, workArea, ok := stashPhysicalRectToDIP(anchor.Window, displays); ok {
				targetDIP, targetOK = dip, true
				if !anchorOK {
					work = workArea
				}
			}
		}
		if work.Width <= 0 || work.Height <= 0 {
			for _, display := range displays {
				if display.Primary && display.DIPWorkArea.Width > 0 && display.DIPWorkArea.Height > 0 {
					work = display.DIPWorkArea
					break
				}
			}
		}
		if work.Width <= 0 || work.Height <= 0 {
			work = displays[0].DIPWorkArea
		}
		if work.Width > 0 && work.Height > 0 {
			x, y := stashPanelPosition(width, height, anchorDIP, anchorOK, targetDIP, targetOK, work)
			return mygo.Rectangle{X: x, Y: y, Width: width, Height: height}
		}
	}
	x := (1920 - width) / 2
	y := (1080 - height) / 2
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	return mygo.Rectangle{X: x, Y: y, Width: width, Height: height}
}

// windowAnchorOf 只读目标窗口矩形（Win32 GetWindowRect，不吃 UIA），给面板先占位。
func windowAnchorOf(hwnd int) stashAnchor {
	if hwnd <= 0 {
		return stashAnchor{}
	}
	var r monitorRect
	if ok, _, _ := getOverlayWindowRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&r))); ok == 0 {
		return stashAnchor{}
	}
	rect := monitorRectImage(r)
	if rect.Dx() <= 0 || rect.Dy() <= 0 {
		return stashAnchor{}
	}
	return stashAnchor{Window: rect, Source: "window-rect"}
}

// queryPanelAnchor 问常驻剪贴板组件要当前输入框。失败/旧 helper/没开记录都返回空锚点。
func (svc *stashService) queryPanelAnchor(target clipPasteTarget) stashAnchor {
	if svc == nil || svc.shell == nil || target.hwnd <= 0 || target.pid <= 0 {
		return stashAnchor{}
	}
	helper := svc.shell.clipboard().currentRecorder()
	if helper == nil {
		return stashAnchor{}
	}
	reply, err := helper.sendTimeout(map[string]any{"cmd": "inputrect", "hwnd": target.hwnd, "pid": target.pid}, stashInputRectTimeout)
	if err != nil {
		return stashAnchor{}
	}
	anchor := stashAnchor{}
	if reply.Window != nil && reply.Window.Width > 0 && reply.Window.Height > 0 {
		anchor.Window = image.Rect(reply.Window.X, reply.Window.Y, reply.Window.X+reply.Window.Width, reply.Window.Y+reply.Window.Height)
	}
	if reply.Input != nil && reply.Input.Width > 0 && reply.Input.Height > 0 {
		anchor.Valid = true
		anchor.Rect = image.Rect(reply.Input.X, reply.Input.Y, reply.Input.X+reply.Input.Width, reply.Input.Y+reply.Input.Height)
		anchor.Source = reply.Input.Source
	}
	return anchor
}
