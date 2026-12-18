package main

import (
	"errors"
	"image"
	"slices"

	"goapp/internal/scroll"
)

// desktopCaptureOrigin travels with the unedited preview, without retaining
// an extra copy of its pixels. Synthetic, edited and stitched results have no origin.
type desktopCaptureOrigin struct {
	bounds  image.Rectangle
	screens []image.Rectangle
}

func originOfDesktopFrame(frame *desktopFrame) desktopCaptureOrigin {
	if frame == nil || len(frame.Screens) == 0 {
		return desktopCaptureOrigin{}
	}
	return desktopCaptureOrigin{bounds: frame.Bounds, screens: slices.Clone(frame.Screens)}
}

// resolveScrollRegion converts the frozen image's local selection to a physical
// ROI. Re-enumeration is mandatory: never start a live capture using stale geometry.
func resolveScrollRegion(bounds image.Rectangle, original, current []image.Rectangle, selection image.Rectangle) (image.Rectangle, image.Rectangle, error) {
	if len(original) == 0 || !sameDesktopTopology(original, current) {
		return image.Rectangle{}, image.Rectangle{}, errors.New("显示器配置已变化，请重新截图")
	}
	if bounds.Empty() || selection.Empty() || !selection.In(image.Rect(0, 0, bounds.Dx(), bounds.Dy())) {
		return image.Rectangle{}, image.Rectangle{}, errors.New("长截图需要有效的屏上选区")
	}
	roi := selection.Add(bounds.Min)
	var owner image.Rectangle
	for _, monitor := range current {
		if roi.In(monitor) {
			if !owner.Empty() {
				return image.Rectangle{}, image.Rectangle{}, errors.New("长截图无法确定选区所属的显示器")
			}
			owner = monitor
		}
	}
	if owner.Empty() {
		return image.Rectangle{}, image.Rectangle{}, errors.New("长截图选区须完整落在同一块显示器内")
	}
	if !scroll.ValidRegion(roi, owner) {
		return image.Rectangle{}, image.Rectangle{}, errors.New("长截图选区至少 48 × 96 像素，且不能超过 1600 万像素")
	}
	return roi, owner, nil
}
