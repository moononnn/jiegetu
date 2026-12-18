package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"slices"
)

// captureDesktop 是真实入口：逐屏顺序采帧并合成，不并发、不保留全部源帧。
// 每块屏采帧前与整组采完后重新枚举物理屏并比较拓扑（忽略枚举顺序）；
// 任一失败、取消或拓扑变化都返回 nil，不输出半成图。
func captureDesktop(ctx context.Context, helper string) (*desktopFrame, error) {
	return captureDesktopRetaining(ctx, helper, 0)
}

func captureDesktopRetaining(ctx context.Context, helper string, retained int) (*desktopFrame, error) {
	return captureDesktopStreaming(ctx, helper, retained,
		func(context.Context) ([]image.Rectangle, error) { return physicalDisplayRects() },
		func(ctx context.Context, helper string, r image.Rectangle) (*image.NRGBA, error) {
			return Capture(ctx, helper, r)
		},
		func(ctx context.Context, helper string, r image.Rectangle, dst *image.NRGBA, dx, dy int) error {
			return captureInto(ctx, helper, r, dst, dx, dy)
		})
}

func physicalDisplayRects() ([]image.Rectangle, error) {
	displays, err := physicalDisplays()
	if err != nil {
		return nil, err
	}
	rects := make([]image.Rectangle, len(displays))
	for i, d := range displays {
		rects[i] = d.Bounds
	}
	return rects, nil
}

// desktopEnumerateFunc 返回当前物理屏矩形；desktopSnapshotFunc 采一屏原始帧。
// 两者都是按参数注入，测试用假实现，真实入口用 physicalDisplays/Capture。
type desktopEnumerateFunc func(context.Context) ([]image.Rectangle, error)
type desktopSnapshotFunc func(context.Context, string, image.Rectangle) (*image.NRGBA, error)

// captureDesktopWith 是 captureDesktop 的注入实现。base 为整组物理拓扑，
// 计划与预算在首个 snapshot 之前完成；每块屏前重新枚举并比较拓扑，
// 整组采完后再枚举比较一次。画布只保留当前一屏的源帧。
func captureDesktopWith(ctx context.Context, helper string, enumerate desktopEnumerateFunc, snapshot desktopSnapshotFunc) (*desktopFrame, error) {
	return captureDesktopBudgeted(ctx, helper, 0, enumerate, snapshot)
}

// desktopCaptureIntoFunc 把一屏像素按行直接读入 union 画布的 (dx,dy) 处。
type desktopCaptureIntoFunc func(context.Context, string, image.Rectangle, *image.NRGBA, int, int) error

// captureDesktopStreaming 是真实多屏路径的薄包装。
func captureDesktopStreaming(ctx context.Context, helper string, retained int, enumerate desktopEnumerateFunc, snapshot desktopSnapshotFunc, captureInto desktopCaptureIntoFunc) (*desktopFrame, error) {
	return captureDesktopCore(ctx, helper, retained, enumerate, snapshot, captureInto)
}

// captureDesktopBudgeted 是注入旧路径的薄包装：写入回调为 nil，多屏仍用旧 blit 分支。
func captureDesktopBudgeted(ctx context.Context, helper string, retained int, enumerate desktopEnumerateFunc, snapshot desktopSnapshotFunc) (*desktopFrame, error) {
	return captureDesktopCore(ctx, helper, retained, enumerate, snapshot, nil)
}

// captureDesktopCore 是唯一的桌面帧计划/采帧/拓扑循环：
// 单屏始终用 snapshot 整帧快路径；多屏时 captureInto 非 nil 就让 helper 像素
// 按行直接读入 union 画布，nil 则走旧的 snapshot + blitDesktopTile 分支。
// 预算、逐屏拓扑复核、采后复核、取消与失败不出半成图全部保留。
func captureDesktopCore(ctx context.Context, helper string, retained int, enumerate desktopEnumerateFunc, snapshot desktopSnapshotFunc, captureInto desktopCaptureIntoFunc) (*desktopFrame, error) {
	if enumerate == nil || snapshot == nil {
		return nil, errors.New("desktop: 枚举或采帧函数为空")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	base, err := enumerate(ctx)
	if err != nil {
		return nil, fmt.Errorf("desktop: 枚举物理屏失败：%w", err)
	}
	// 整组预算与重复 Bounds 都在这里拒绝，早于任何 helper。
	plan, err := buildDesktopPlan(base)
	if err != nil {
		return nil, err
	}
	if retained < 0 || retained > captureMaxPixels-plan.w*plan.h {
		return nil, fmt.Errorf("叠这一层 %d×%d 会超过 3600 万像素上限（保留层 %d 像素）", plan.w, plan.h, retained)
	}
	for _, rect := range base {
		if err := validateROI(rect, captureMaxPixels); err != nil {
			return nil, err
		}
	}
	multi := len(base) > 1
	var img *image.NRGBA
	if multi {
		img = plan.canvas()
	}
	for i, rect := range base {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		now, err := enumerate(ctx)
		if err != nil {
			return nil, fmt.Errorf("desktop: 屏 %d 采帧前枚举失败：%w", i, err)
		}
		if !sameDesktopTopology(now, base) {
			return nil, fmt.Errorf("desktop: 屏 %d 采帧前物理拓扑变化，已放弃", i)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if multi && captureInto != nil {
			dx := rect.Min.X - plan.union.Min.X
			dy := rect.Min.Y - plan.union.Min.Y
			if err := captureInto(ctx, helper, rect, img, dx, dy); err != nil {
				return nil, fmt.Errorf("desktop: 屏 %d 采帧失败：%w", i, err)
			}
			continue
		}
		frame, err := snapshot(ctx, helper, rect)
		if err != nil {
			return nil, fmt.Errorf("desktop: 屏 %d 采帧失败：%w", i, err)
		}
		if !multi {
			err = checkDesktopFrame(frame, rect.Dx(), rect.Dy())
			img = frame // 单屏无需再分配一张相同大小的画布。
		} else {
			err = blitDesktopTile(img, plan.union, rect, frame)
		}
		if err != nil {
			return nil, fmt.Errorf("desktop: 屏 %d：%w", i, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	now, err := enumerate(ctx)
	if err != nil {
		return nil, fmt.Errorf("desktop: 采完后枚举失败：%w", err)
	}
	if !sameDesktopTopology(now, base) {
		return nil, errors.New("desktop: 采完后物理拓扑变化，已放弃")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &desktopFrame{Bounds: plan.union, Image: img, Screens: slices.Clone(base)}, nil
}

// sameDesktopTopology 比较两组物理矩形，忽略枚举顺序。
func sameDesktopTopology(a, b []image.Rectangle) bool {
	if len(a) != len(b) {
		return false
	}
	counts := make(map[image.Rectangle]int, len(a))
	for _, r := range a {
		counts[r]++
	}
	for _, r := range b {
		counts[r]--
		if counts[r] < 0 {
			return false
		}
	}
	return true
}

// captureDisplay 是真实入口：只采 target 这一屏。target 必须精确匹配当前
// 物理屏矩形（重复匹配明确拒绝）；ROI 预算在枚举和 helper 之前校验，源帧
// 必须是局部原点且尺寸与 target 一致；采前枚举与采后重新枚举比较完整拓扑。
// 返回 Bounds=target、Screens=采前全部物理屏矩形。
func captureDisplay(ctx context.Context, helper string, target image.Rectangle) (*desktopFrame, error) {
	return captureDisplayWith(ctx, helper, target,
		func(context.Context) ([]image.Rectangle, error) { return physicalDisplayRects() },
		func(ctx context.Context, helper string, r image.Rectangle) (*image.NRGBA, error) {
			return Capture(ctx, helper, r)
		})
}

// captureDisplayWith 是 captureDisplay 的注入实现。
func captureDisplayWith(ctx context.Context, helper string, target image.Rectangle, enumerate desktopEnumerateFunc, snapshot desktopSnapshotFunc) (*desktopFrame, error) {
	if enumerate == nil || snapshot == nil {
		return nil, errors.New("desktop: 枚举或采帧函数为空")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// ROI 坐标与像素预算提前校验，早于枚举和任何 helper。
	if err := validateROI(target, captureMaxPixels); err != nil {
		return nil, fmt.Errorf("desktop: 目标屏：%w", err)
	}
	base, err := enumerate(ctx)
	if err != nil {
		return nil, fmt.Errorf("desktop: 枚举物理屏失败：%w", err)
	}
	matched := 0
	for _, r := range base {
		if r == target {
			matched++
		}
	}
	if matched == 0 {
		return nil, fmt.Errorf("desktop: 目标 %v 不在当前物理屏中", target)
	}
	if matched > 1 {
		return nil, fmt.Errorf("desktop: 目标 %v 匹配多块物理屏", target)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	frame, err := snapshot(ctx, helper, target)
	if err != nil {
		return nil, fmt.Errorf("desktop: 目标屏采帧失败：%w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := checkDesktopFrame(frame, target.Dx(), target.Dy()); err != nil {
		return nil, fmt.Errorf("desktop: 目标屏：%w", err)
	}
	after, err := enumerate(ctx)
	if err != nil {
		return nil, fmt.Errorf("desktop: 采完后枚举失败：%w", err)
	}
	if !sameDesktopTopology(after, base) {
		return nil, errors.New("desktop: 采完后物理拓扑变化，已放弃")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &desktopFrame{Bounds: target, Image: frame, Screens: slices.Clone(base)}, nil
}
