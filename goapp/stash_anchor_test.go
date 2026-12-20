package main

import (
	"image"
	"testing"

	"github.com/egoist/mygo"
)

func stashTestDisplays() []stashDisplayInfo {
	return []stashDisplayInfo{
		{
			ID:             1,
			PhysicalBounds: image.Rect(0, 0, 3840, 2160),
			DIPBounds:      mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
			DIPWorkArea:    mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040},
			Scale:          2,
			Primary:        true,
		},
		{
			ID:             2,
			PhysicalBounds: image.Rect(3840, 0, 5760, 1080),
			DIPBounds:      mygo.Rectangle{X: 1920, Y: 0, Width: 960, Height: 540},
			DIPWorkArea:    mygo.Rectangle{X: 1920, Y: 0, Width: 960, Height: 500},
			Scale:          2,
		},
	}
}

func TestStashPhysicalRectToDIPUsesTargetMonitorScale(t *testing.T) {
	displays := stashTestDisplays()
	dip, work, ok := stashPhysicalRectToDIP(image.Rect(1400, 1700, 3000, 1900), displays)
	if !ok {
		t.Fatal("应能匹配主屏")
	}
	if dip != (mygo.Rectangle{X: 700, Y: 850, Width: 800, Height: 100}) {
		t.Fatalf("主屏物理矩形换算不对：%+v", dip)
	}
	if work != displays[0].DIPWorkArea {
		t.Fatalf("应返回主屏工作区：%+v", work)
	}

	// 副屏：物理起点 3840 对应 DIP 起点 1920，不能按主屏原点硬减。
	second, work2, ok := stashPhysicalRectToDIP(image.Rect(4040, 200, 5000, 400), displays)
	if !ok {
		t.Fatal("应能匹配副屏")
	}
	if second != (mygo.Rectangle{X: 2020, Y: 100, Width: 480, Height: 100}) {
		t.Fatalf("副屏物理矩形换算不对：%+v", second)
	}
	if work2 != displays[1].DIPWorkArea {
		t.Fatalf("应返回副屏工作区：%+v", work2)
	}
}

func TestStashPanelPositionSitsAboveInputCentered(t *testing.T) {
	work := mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040}
	anchor := mygo.Rectangle{X: 700, Y: 850, Width: 800, Height: 100}
	x, y := stashPanelPosition(450, 194, anchor, true, mygo.Rectangle{}, false, work)
	if x != 875 {
		t.Fatalf("水平应对齐输入框中心：x=%d", x)
	}
	if y != 646 {
		t.Fatalf("应贴在输入框上方 10 像素：y=%d", y)
	}
	if y+194+stashPanelGap != anchor.Y {
		t.Fatalf("面板底边应紧邻输入框顶边：panelBottom=%d inputTop=%d", y+194, anchor.Y)
	}
}

func TestStashPanelPositionClampsAndFallsBelowWhenNoRoomAbove(t *testing.T) {
	work := mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040}

	// 靠右贴边：不能伸出工作区。
	right := mygo.Rectangle{X: 1700, Y: 850, Width: 300, Height: 100}
	x, _ := stashPanelPosition(450, 194, right, true, mygo.Rectangle{}, false, work)
	if x != 1462 {
		t.Fatalf("右侧应夹回工作区：x=%d", x)
	}

	// 输入框在屏幕顶部：上方放不下，应改放它下方。
	top := mygo.Rectangle{X: 300, Y: 20, Width: 600, Height: 60}
	x, y := stashPanelPosition(450, 194, top, true, mygo.Rectangle{}, false, work)
	if x != 375 || y != 90 {
		t.Fatalf("上方放不下应改放下方：x=%d y=%d", x, y)
	}
}

func TestStashPanelPositionFallbacksCenterOnWindowOrWorkArea(t *testing.T) {
	work := mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040}
	target := mygo.Rectangle{X: 400, Y: 200, Width: 1000, Height: 700}
	x, y := stashPanelPosition(450, 194, mygo.Rectangle{}, false, target, true, work)
	if x != 675 || y != 453 {
		t.Fatalf("没找到输入框时应居中在目标窗口：x=%d y=%d", x, y)
	}
	x, y = stashPanelPosition(450, 194, mygo.Rectangle{}, false, mygo.Rectangle{}, false, work)
	if x != 735 || y != 423 {
		t.Fatalf("连窗口都没有时应居中在工作区：x=%d y=%d", x, y)
	}
}

func TestStashPreviewWorkAreaFollowsPanelOrTargetDisplay(t *testing.T) {
	displays := stashTestDisplays()
	primary := displays[0].DIPWorkArea
	secondary := displays[1].DIPWorkArea

	// 面板被拖到副屏：看图窗盖住副屏工作区。
	panelOnSecond := mygo.Rectangle{X: 2100, Y: 100, Width: 450, Height: 194}
	if got := stashPreviewWorkArea(panelOnSecond, true, stashAnchor{}, displays); got != secondary {
		t.Fatalf("应按面板在副屏取副屏工作区：%+v", got)
	}

	// 面板位置不可用：退回目标窗口所在显示器。
	anchor := stashAnchor{Window: image.Rect(4000, 100, 5000, 500)}
	if got := stashPreviewWorkArea(mygo.Rectangle{}, false, anchor, displays); got != secondary {
		t.Fatalf("应按目标窗口在副屏取副屏工作区：%+v", got)
	}

	// 都没有时回主屏，不落在零尺寸。
	if got := stashPreviewWorkArea(mygo.Rectangle{}, false, stashAnchor{}, displays); got != primary {
		t.Fatalf("应退回主屏工作区：%+v", got)
	}
	if got := stashPreviewWorkArea(mygo.Rectangle{}, false, stashAnchor{}, nil); got.Width <= 0 || got.Height <= 0 {
		t.Fatalf("没有显示信息时也该给可用的兜底尺寸：%+v", got)
	}
}

func TestStashPreviewWindowBoundsFloatsCenteredNotFullScreen(t *testing.T) {
	work := mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040}

	// 普通 800×600 图：窗口按图大小加外框（32×84），居中，不铺满屏。
	small := stashPreviewWindowBounds(work, 800, 600)
	wantSmall := mygo.Rectangle{X: 544, Y: 178, Width: 832, Height: 684}
	if small != wantSmall {
		t.Fatalf("800×600 小窗尺寸/居中不对：%+v，想要 %+v", small, wantSmall)
	}

	// 4K 大图：窗口被夹到上限附近，仍明显小于工作区、有边距、水平垂直居中。
	large := stashPreviewWindowBounds(work, 3840, 2160)
	if large.Width >= work.Width*3/4 || large.Height >= work.Height*3/4 {
		t.Fatalf("看大图窗不该铺满屏幕：%+v", large)
	}
	if large.X <= work.X || large.Y <= work.Y || large.X+large.Width >= work.X+work.Width || large.Y+large.Height >= work.Y+work.Height {
		t.Fatalf("小窗四周应留边距：%+v", large)
	}
	if absInt((large.X+large.Width/2)-(work.X+work.Width/2)) > 1 || absInt((large.Y+large.Height/2)-(work.Y+work.Height/2)) > 1 {
		t.Fatalf("小窗应居中在工作区：%+v", large)
	}

	// 极小图不会缩成邮票，有最小窗口尺寸。
	tiny := stashPreviewWindowBounds(work, 24, 16)
	if tiny.Width != 380 || tiny.Height != 280 {
		t.Fatalf("极小图应有最小窗口：%+v", tiny)
	}
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func TestStashViewRejectsMissingOrNonImage(t *testing.T) {
	svc, _, _ := newStashTestService(t)
	if result := svc.View(999); result.OK || result.Message == "" {
		t.Fatalf("不存在的项应拒绝并说明：%+v", result)
	}
	svc.observeUserCopy(stashTextItem("只有文字"))
	id := svc.state().Items[0].ID
	if result := svc.View(id); result.OK || result.Message == "" {
		t.Fatalf("文字项不该试图打开看图窗：%+v", result)
	}
}

func TestStashPanelBoundsUsesAnchorAndNeverTopLeft(t *testing.T) {
	displays := stashTestDisplays()
	anchor := stashAnchor{
		Valid:  true,
		Rect:   image.Rect(1400, 1700, 3000, 1900),
		Window: image.Rect(0, 0, 3840, 2160),
		Source: "uia-text",
	}
	bounds := stashPanelBounds(450, 194, anchor, displays)
	if bounds != (mygo.Rectangle{X: 875, Y: 646, Width: 450, Height: 194}) {
		t.Fatalf("面板应贴在输入框上方：%+v", bounds)
	}

	// 没有显示信息时也要居中在工作区，不能落在 0,0。
	fallback := stashPanelBounds(450, 194, stashAnchor{}, nil)
	if fallback.X <= 0 || fallback.Y <= 0 {
		t.Fatalf("兜底不应落在左上角：%+v", fallback)
	}
}
