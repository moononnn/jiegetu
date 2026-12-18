package main

import (
	"image"
	"math"
)

// windowRegion is a frozen snapshot in physical desktop coordinates. Slice order
// is front to back; an app-owned blocked window occludes all rows behind it.
type windowRegion struct {
	bounds, client image.Rectangle
	blocked        bool
	elements       []image.Rectangle // Native and visual elements in priority order.
	// nativeKey/detailRoot 是私有的基准身份与细节根标记，只用于挑选 MSAA 细节目标，
	// 不下发到页面：页面只收 index/bounds/client/新增 regions。
	nativeKey  string
	detailRoot bool
}

// pickWindowRegion matches the old selection page's candidate order. The point
// and output are local original pixels; rows use physical desktop coordinates.
// Viewport dimensions are only used for the legacy 2-DIP client-area threshold.
// The caller suppresses picking during forced manual selection or editing.
func pickWindowRegion(frame image.Rectangle, p image.Point, rows []windowRegion, dipWidth, dipHeight float64) (image.Rectangle, bool) {
	if frame.Empty() || dipWidth <= 0 || dipHeight <= 0 || math.IsNaN(dipWidth) || math.IsNaN(dipHeight) || math.IsInf(dipWidth, 0) || math.IsInf(dipHeight, 0) || !p.In(image.Rectangle{Max: frame.Size()}) {
		return image.Rectangle{}, false
	}
	physical := p.Add(frame.Min)
	sx, sy := dipWidth/float64(frame.Dx()), dipHeight/float64(frame.Dy())
	local := func(r image.Rectangle) (image.Rectangle, bool) { return r.Sub(frame.Min), true }
	for _, row := range rows {
		bounds := row.bounds.Intersect(frame)
		if !physical.In(bounds) {
			continue
		}
		if row.blocked {
			return image.Rectangle{}, false
		}
		var best image.Rectangle
		var bestArea int64
		for _, element := range row.elements {
			r := element.Intersect(bounds)
			if !physical.In(r) {
				continue
			}
			area := int64(r.Dx()) * int64(r.Dy())
			if best.Empty() || area < bestArea {
				best, bestArea = r, area
			}
		}
		if !best.Empty() {
			return local(best)
		}
		client := row.client.Intersect(bounds)
		if physical.In(client) && (math.Abs(float64(client.Min.X-bounds.Min.X))*sx >= 2 ||
			math.Abs(float64(client.Min.Y-bounds.Min.Y))*sy >= 2 ||
			math.Abs(float64(client.Dx()-bounds.Dx()))*sx >= 2 ||
			math.Abs(float64(client.Dy()-bounds.Dy()))*sy >= 2) {
			return local(client)
		}
		return local(bounds)
	}
	return image.Rectangle{}, false
}
