package main

import (
	"errors"
	"image"
)

// Browser auto-selection is only allowed on one verified monitor.
func videoRegion(frame *desktopFrame, local image.Rectangle, current []image.Rectangle) (image.Rectangle, image.Rectangle, error) {
	if len(current) <= 1 {
		return browserVideoRegion(frame, local, current)
	}
	if frame == nil || !sameDesktopTopology(frame.Screens, current) {
		return image.Rectangle{}, image.Rectangle{}, errors.New("显示器配置已变化，请重新截图")
	}
	roi := local.Add(frame.Bounds.Min)
	var owner image.Rectangle
	for _, screen := range current {
		if roi.In(screen) {
			if !owner.Empty() {
				return image.Rectangle{}, image.Rectangle{}, errors.New("无法唯一确定视频选区所在屏幕")
			}
			owner = screen
		}
	}
	if roi.Empty() || owner.Empty() {
		return image.Rectangle{}, image.Rectangle{}, errors.New("视频选区须完整落在同一块显示器内")
	}
	return roi, owner, nil
}

func browserVideoRegion(frame *desktopFrame, local image.Rectangle, current []image.Rectangle) (image.Rectangle, image.Rectangle, error) {
	if frame == nil || len(frame.Screens) == 0 || !sameDesktopTopology(frame.Screens, current) {
		return image.Rectangle{}, image.Rectangle{}, errors.New("显示器配置已变化，请重新截图")
	}
	if len(current) != 1 {
		return image.Rectangle{}, image.Rectangle{}, errors.New("多屏录像不能使用浏览器自动选屏")
	}
	owner := current[0]
	roi := local.Add(frame.Bounds.Min)
	if roi.Empty() || !roi.In(owner) {
		return image.Rectangle{}, image.Rectangle{}, errors.New("视频选区须完整落在同一块显示器内")
	}
	return roi, owner, nil
}
