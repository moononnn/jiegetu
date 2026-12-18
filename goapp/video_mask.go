package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"math"
	"net/url"
	"os"

	"github.com/egoist/mygo"
)

// 录制遮罩：开录后盖住整块显示器，只把选区外压暗，选区那一块留成干净的洞。
// 窗口鼠标穿透、不进任务栏；选区窗（冻结帧）在遮罩亮起后退场，不会进采集画面。
// 遮罩本身没有 3D 特效，只做范围提示；跟着选区走的指针特效仍由叠加层画。

// videoMaskLayout 把显示器与选区（都是物理坐标）转成 scroll-mask 页要的帧内布局。
func videoMaskLayout(display, roi frameRect) (map[string]any, error) {
	if display.Width <= 0 || display.Height <= 0 || roi.Width <= 0 || roi.Height <= 0 {
		return nil, errors.New("录制遮罩几何无效")
	}
	if roi.X < display.X || roi.Y < display.Y ||
		roi.X+roi.Width > display.X+display.Width || roi.Y+roi.Height > display.Y+display.Height {
		return nil, errors.New("录制选区超出显示器")
	}
	local := frameRect{X: roi.X - display.X, Y: roi.Y - display.Y, Width: roi.Width, Height: roi.Height}
	return map[string]any{"frame": display, "pixels": local}, nil
}

// videoMaskURL 给视频录制遮罩页（圆角洞）拼地址；布局不合法就拒绝，不留没有洞的遮罩。
func videoMaskURL(display, roi frameRect) (string, error) {
	return maskURL("/renderer/video-mask.html", display, roi)
}

// squareMaskURL 给 GIF 录制用的方角遮罩页（长截图同款 scroll-mask）拼地址。
func squareMaskURL(display, roi frameRect) (string, error) {
	return maskURL("/renderer/scroll-mask.html", display, roi)
}

func maskURL(page string, display, roi frameRect) (string, error) {
	layout, err := videoMaskLayout(display, roi)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(layout)
	if err != nil {
		return "", err
	}
	return page + "?layout=" + url.QueryEscape(string(raw)), nil
}

// openMaskWindow 按显示器物理矩形建一扇整屏透明遮罩窗，定位、显示并复检。
func openMaskWindow(display, roi frameRect, href string) (*mygo.Window, error) {
	target := image.Rect(display.X, display.Y, display.X+display.Width, display.Y+display.Height)
	scale := videoOverlayScaleFor(target)
	if scale <= 0 {
		scale = 1
	}
	w := int(math.Round(float64(target.Dx()) / scale))
	h := int(math.Round(float64(target.Dy()) / scale))
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             "截个图 · 录制范围",
		Width:             w,
		Height:            h,
		X:                 int(math.Round(float64(target.Min.X) / scale)),
		Y:                 int(math.Round(float64(target.Min.Y) / scale)),
		UseContentSize:    true,
		Hidden:            true,
		Frameless:         true,
		Transparent:       true,
		DisableShadow:     true,
		DisableResize:     true,
		DisableMove:       true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		IgnoreMouseEvents: true,
		URL:               href,
	})
	if win == nil {
		return nil, errors.New("录制遮罩创建失败")
	}
	hwnd := win.NativeHandle()
	if hwnd == 0 {
		win.Destroy()
		return nil, errors.New("录制遮罩句柄为空")
	}
	applyLegacyOverlayStyle(hwnd)
	if err := fitOverlayWindow(hwnd, target); err != nil {
		win.Destroy()
		return nil, fmt.Errorf("录制遮罩定位失败：%w", err)
	}
	// 建好就显示，像长截图遮罩一样：隐藏窗口里加载的页面拿不到有效视口，
	// 遮罩页会直接放弃画压暗板，不能先藏后亮。
	win.ShowInactive()
	if !win.IsVisible() {
		win.Destroy()
		return nil, errors.New("录制遮罩未能显示")
	}
	if err := checkOverlayWindow(hwnd, target); err != nil {
		win.Destroy()
		return nil, fmt.Errorf("录制遮罩上屏范围不一致：%w", err)
	}
	return win, nil
}

// openVideoMask 建视频录制用的圆角遮罩窗。
func (s *webShell) openVideoMask(session *videoSession) (*mygo.Window, error) {
	if session == nil {
		return nil, errors.New("没有录制会话")
	}
	display, roi := session.display, session.rect
	href, err := videoMaskURL(display, roi)
	if err != nil {
		return nil, err
	}
	win, err := openMaskWindow(display, roi, href)
	if err != nil {
		return nil, err
	}
	win.OnClosed(func() {
		session.mu.Lock()
		if session.maskWin == win {
			session.maskWin = nil
		}
		session.mu.Unlock()
	})
	return win, nil
}

// showVideoMask 亮出遮罩（建过就用现成的，没建成就补建一次），并把浮条重新提到遮罩之上。
// 遮罩只做提示：建不起来不挡录制。
func (s *webShell) showVideoMask(session *videoSession) {
	if session == nil {
		return
	}
	// 实验开关：JIEGETU_VIDEO_MASK_OFF=1 时整轮不亮遮罩窗，对照黑屏/滚轮卡住用。
	if os.Getenv("JIEGETU_VIDEO_MASK_OFF") == "1" {
		return
	}
	session.mu.Lock()
	win, closed := session.maskWin, session.closed
	session.mu.Unlock()
	if closed {
		return
	}
	if win == nil || win.IsDestroyed() {
		created, err := s.openVideoMask(session)
		if err != nil {
			diag.Record("video-mask-failed", map[string]any{"error": err.Error()})
			return
		}
		session.mu.Lock()
		if session.closed || session.maskWin != nil {
			session.mu.Unlock()
			created.Update(func() { created.Destroy() })
			return
		}
		session.maskWin = created
		session.mu.Unlock()
		win = created
	} else if !win.IsVisible() {
		win.ShowInactive()
	}
	if bar := session.indicatorWin; bar != nil && !bar.IsDestroyed() && bar != win {
		// 遮罩也是置顶窗，刚显示会压过浮条；再提一次让浮条留在最上面，能看也能点。
		bar.SetAlwaysOnTop(true)
	}
}

// destroyVideoMask 拆掉遮罩：结束、取消、保存与交给剪辑页都走这里。
func (s *webShell) destroyVideoMask(session *videoSession) {
	if session == nil {
		return
	}
	session.mu.Lock()
	win := session.maskWin
	session.maskWin = nil
	session.mu.Unlock()
	if win != nil && !win.IsDestroyed() {
		win.Update(func() {
			if !win.IsDestroyed() {
				win.Destroy()
			}
		})
	}
}

// beginVideoViewfinder 开录那一刻的换景：先亮遮罩，再收起选区窗。
// 顺序反了会闪一下没遮罩的桌面；选区窗带着冻结帧，绝不能留在采集范围里。
func (s *webShell) beginVideoViewfinder(session *videoSession) {
	s.showVideoMask(session)
	s.hideSelectionWindow()
}

// hideSelectionWindow 收起选区窗；可重复调用。
func (s *webShell) hideSelectionWindow() {
	if win := s.sel.window(); win != nil && !win.IsDestroyed() {
		win.Hide()
	}
}
