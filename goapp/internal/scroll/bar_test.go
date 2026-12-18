package scroll

import (
	"image"
	"math"
	"testing"
)

func TestValidRegionPhysicalBounds(t *testing.T) {
	monitor := image.Rect(-8000, -4000, 0, 0)
	cases := []struct {
		r     image.Rectangle
		valid bool
	}{
		{image.Rect(-48, -96, 0, 0), true},
		{image.Rect(-47, -96, 0, 0), false},
		{image.Rect(-48, -95, 0, 0), false},
		{image.Rect(-48, -96, 1, 1), false},
		{image.Rect(-4000, -4000, 0, 0), true},
		{image.Rect(-4001, -4000, 0, 0), false},
		{image.Rectangle{}, false},
	}
	for _, c := range cases {
		if got := ValidRegion(c.r, monitor); got != c.valid {
			t.Errorf("%v: got %t, want %t", c.r, got, c.valid)
		}
	}
}

func TestOutsideBarUsesPhysicalWorkArea(t *testing.T) {
	cases := []struct {
		name            string
		work, roi, want image.Rectangle
		scale           float64
	}{
		{"right preferred", image.Rect(0, 0, 1920, 1040), image.Rect(100, 150, 900, 800), image.Rect(910, 150, 1150, 670), 1},
		{"left at 175 percent and negative origin", image.Rect(-1920, -400, 0, 640), image.Rect(-650, -340, -100, 400), image.Rect(-1088, -340, -668, 570), 1.75},
		{"bottom short fallback", image.Rect(0, 0, 600, 450), image.Rect(0, 0, 600, 320), image.Rect(0, 330, 440, 426), 1},
		{"full screen", image.Rect(0, 40, 1920, 1080), image.Rect(0, 0, 1920, 1080), image.Rectangle{}, 1},
		{"no fit near taskbar", image.Rect(-1920, 0, 0, 1000), image.Rect(-1920, 0, 0, 905), image.Rectangle{}, 1},
		{"invalid scale", image.Rect(0, 0, 1920, 1080), image.Rect(0, 0, 800, 300), image.Rectangle{}, math.NaN()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := OutsideBar(c.work, c.roi, c.scale)
			if got != c.want {
				t.Fatalf("got %v, want %v", got, c.want)
			}
			if !got.Empty() && (!got.In(c.work) || got.Overlaps(c.roi)) {
				t.Fatal("bar crosses capture/work-area boundary")
			}
		})
	}
}
