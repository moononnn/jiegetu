package scroll

import (
	"image"
	"math"
)

// ValidRegion uses physical pixels. The capture helper takes one monitor, not
// the union of the desktop; callers must resolve the owning monitor first.
func ValidRegion(region, monitor image.Rectangle) bool {
	const maxPixels = 16_000_000
	w, h := region.Dx(), region.Dy()
	return w >= 48 && h >= 96 && w <= maxPixels/h && region.In(monitor)
}

// OutsideBar places the capture control in physical pixels. Planned sizes use
// the monitor's scale; geometry never rounds an edge inward into the ROI.
// An empty result asks the caller to choose a protected or no-bar mode; it is
// never permission to place an ordinary control over captured pixels.
func OutsideBar(work, roi image.Rectangle, scale float64) image.Rectangle {
	if work.Empty() || roi.Empty() || !(scale > 0 && scale <= 8) {
		return image.Rectangle{}
	}
	sizes := [...]image.Point{{X: 240, Y: 520}, {X: 240, Y: 400}, {X: 200, Y: 320},
		{X: 800, Y: 400}, {X: 640, Y: 320}, {X: 440, Y: 280}, {X: 440, Y: 180},
		{X: 240, Y: 180}, {X: 440, Y: 96}, {X: 240, Y: 104}}
	toPixels := func(n int) int { return int(math.Round(float64(n) * scale)) }
	gap := int(math.Ceil(10 * scale))
	for _, size := range sizes {
		w, h := toPixels(size.X), toPixels(size.Y)
		if w <= 0 || h <= 0 || w > work.Dx() || h > work.Dy() {
			continue
		}
		x := min(max(roi.Min.X, work.Min.X), work.Max.X-w)
		y := min(max(roi.Min.Y, work.Min.Y), work.Max.Y-h)
		right, left := image.Pt(roi.Max.X+gap, y), image.Pt(roi.Min.X-w-gap, y)
		below, above := image.Pt(x, roi.Max.Y+gap), image.Pt(x, roi.Min.Y-h-gap)
		candidates := [...]image.Point{below, above, right, left}
		if size.X <= 240 && size.Y >= 320 {
			candidates = [...]image.Point{right, left, below, above}
		}
		for _, p := range candidates {
			bar := image.Rectangle{Min: p, Max: p.Add(image.Pt(w, h))}
			if bar.In(work) && !bar.Overlaps(roi) {
				return bar
			}
		}
	}
	return image.Rectangle{}
}
