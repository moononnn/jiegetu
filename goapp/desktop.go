package main

import (
	"errors"
	"fmt"
	"image"
	"math"
)

// 跨屏普通截图的无重采样合成（对齐 core/desktop-frame.cjs 的 createDesktopFrame
// 与 blitDesktopFrame）：物理 union 画布 + 逐屏原始像素 blit。
// 只做几何校验与字节搬运：不缩放、不推断镜像、不缓存整屏帧。
const desktopBytesPerPixel = 4

// desktopTile 是一块物理屏：Bounds 是物理矩形（半开，坐标可为负），
// Frame 是局部原点 (0,0) 的原始 NRGBA 像素，尺寸必须与 Bounds 一致。
type desktopTile struct {
	Bounds image.Rectangle
	Frame  *image.NRGBA
}

// desktopFrame 是合成结果，调用约定：
// Image 的本地原点对应当前世界坐标 Bounds.Min，即 Image.Bounds() 恒为
// (0,0,union 宽,union 高)；Bounds 是物理 union（半开，可负）。
// 缝隙与未覆盖区域为不透明黑（RGB 0，A 255）。像素保持 NRGBA 原字节顺序。
type desktopFrame struct {
	Bounds  image.Rectangle
	Image   *image.NRGBA
	Screens []image.Rectangle // 真实取帧时记录；纯像素合成不需要。
}

// desktopPlan 是一组物理屏矩形的并集计划：union 为物理半开矩形，
// w/h 为本地画布尺寸。预算整组校验在 buildDesktopPlan 里完成。
type desktopPlan struct {
	union image.Rectangle
	w, h  int
}

// buildDesktopPlan 校验整组屏矩形并算出 union；重复 Bounds 一律拒绝。
// 调用方应在拉起任何 helper 前调用它，以便整组预算在采帧前被检查。
func buildDesktopPlan(rects []image.Rectangle) (*desktopPlan, error) {
	if len(rects) == 0 {
		return nil, errors.New("desktop: 屏矩形不能为空")
	}
	seen := make(map[image.Rectangle]struct{}, len(rects))
	for i, r := range rects {
		w, h, err := rectSize(r)
		if err != nil {
			return nil, fmt.Errorf("desktop: rects[%d]：%w", i, err)
		}
		if err := checkDesktopBudget(w, h); err != nil {
			return nil, fmt.Errorf("desktop: rects[%d]：%w", i, err)
		}
		if _, dup := seen[r]; dup {
			return nil, fmt.Errorf("desktop: 重复的物理屏矩形 %v", r)
		}
		seen[r] = struct{}{}
	}
	minX, minY := rects[0].Min.X, rects[0].Min.Y
	maxX, maxY := rects[0].Max.X, rects[0].Max.Y
	for _, r := range rects[1:] {
		if r.Min.X < minX {
			minX = r.Min.X
		}
		if r.Min.Y < minY {
			minY = r.Min.Y
		}
		if r.Max.X > maxX {
			maxX = r.Max.X
		}
		if r.Max.Y > maxY {
			maxY = r.Max.Y
		}
	}
	unionW, ok := spanSize(minX, maxX)
	if !ok {
		return nil, errors.New("desktop: union 宽度溢出")
	}
	unionH, ok := spanSize(minY, maxY)
	if !ok {
		return nil, errors.New("desktop: union 高度溢出")
	}
	if err := checkDesktopBudget(unionW, unionH); err != nil {
		return nil, fmt.Errorf("desktop: union：%w", err)
	}
	return &desktopPlan{
		union: image.Rectangle{Min: image.Pt(minX, minY), Max: image.Pt(maxX, maxY)},
		w:     unionW,
		h:     unionH,
	}, nil
}

// canvas 分配本地原点画布，缝隙先填不透明黑。
func (p *desktopPlan) canvas() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, p.w, p.h))
	for i := desktopBytesPerPixel - 1; i < len(img.Pix); i += desktopBytesPerPixel {
		img.Pix[i] = 255
	}
	return img
}

// checkDesktopFrame 校验帧与物理矩形一致、stride 不畸形、像素够（末行可无填充）。
func checkDesktopFrame(frame *image.NRGBA, w, h int) error {
	if frame == nil {
		return errors.New("帧为空")
	}
	if frame.Bounds() != image.Rect(0, 0, w, h) {
		return fmt.Errorf("帧范围 %v 与物理矩形 %dx%d 不符", frame.Bounds(), w, h)
	}
	rowBytes := w * desktopBytesPerPixel
	if frame.Stride < rowBytes {
		return errors.New("帧 stride 畸形")
	}
	// 末行可以没有填充；以除法验证偏移，拒绝 stride 乘法溢出。
	if len(frame.Pix) < rowBytes || (len(frame.Pix)-rowBytes)/frame.Stride < h-1 {
		return errors.New("帧像素长度不足")
	}
	return nil
}

// blitDesktopTile 把一屏原始帧按行搬进 union 画布；后传屏覆盖先传屏由调用顺序决定。
func blitDesktopTile(canvas *image.NRGBA, union image.Rectangle, rect image.Rectangle, frame *image.NRGBA) error {
	w, h, err := rectSize(rect)
	if err != nil {
		return err
	}
	if err := checkDesktopFrame(frame, w, h); err != nil {
		return err
	}
	if rect.Min.X < union.Min.X || rect.Min.Y < union.Min.Y ||
		rect.Max.X > union.Max.X || rect.Max.Y > union.Max.Y {
		return fmt.Errorf("帧矩形 %v 超出 union %v", rect, union)
	}
	dx := rect.Min.X - union.Min.X
	dy := rect.Min.Y - union.Min.Y
	rowBytes := w * desktopBytesPerPixel
	for row := 0; row < h; row++ {
		s := row * frame.Stride
		d := canvas.PixOffset(dx, dy+row)
		copy(canvas.Pix[d:d+rowBytes], frame.Pix[s:s+rowBytes])
	}
	return nil
}

// composeDesktop 按传入顺序把多块物理屏合成一张本地原点 NRGBA 画布：
// 后传入的 tile 覆盖先传入的。所有坏尺寸、极值/溢出、帧与物理矩形不符、
// 畸形 Pix/stride 都在分配画布前拒绝。
func composeDesktop(tiles []desktopTile) (*desktopFrame, error) {
	if len(tiles) == 0 {
		return nil, errors.New("desktop: tiles 不能为空")
	}
	rects := make([]image.Rectangle, len(tiles))
	for i, tile := range tiles {
		w, h, err := rectSize(tile.Bounds)
		if err != nil {
			return nil, fmt.Errorf("desktop: tiles[%d].Bounds：%w", i, err)
		}
		if err := checkDesktopBudget(w, h); err != nil {
			return nil, fmt.Errorf("desktop: tiles[%d]：%w", i, err)
		}
		if err := checkDesktopFrame(tile.Frame, w, h); err != nil {
			return nil, fmt.Errorf("desktop: tiles[%d].Frame：%w", i, err)
		}
		rects[i] = tile.Bounds
	}
	plan, err := buildDesktopPlan(rects)
	if err != nil {
		return nil, err
	}
	img := plan.canvas()
	for i, tile := range tiles {
		if err := blitDesktopTile(img, plan.union, tile.Bounds, tile.Frame); err != nil {
			return nil, fmt.Errorf("desktop: tiles[%d]：%w", i, err)
		}
	}
	return &desktopFrame{Bounds: plan.union, Image: img}, nil
}

// rectSize 返回矩形宽高，拒绝非正尺寸与溢出。
func rectSize(r image.Rectangle) (int, int, error) {
	if r.Max.X < r.Min.X || r.Max.Y < r.Min.Y {
		return 0, 0, fmt.Errorf("矩形尺寸非正：%v", r)
	}
	w, ok := spanSize(r.Min.X, r.Max.X)
	if !ok {
		return 0, 0, fmt.Errorf("矩形宽度溢出：%v", r)
	}
	h, ok := spanSize(r.Min.Y, r.Max.Y)
	if !ok {
		return 0, 0, fmt.Errorf("矩形高度溢出：%v", r)
	}
	if w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("矩形尺寸非正：%v", r)
	}
	return w, h, nil
}

// spanSize 返回 end-start（要求 start<=end）。用 uint64 做差，避免 int 溢出；
// 结果超过 int 范围时 ok=false。
func spanSize(start, end int) (int, bool) {
	if end < start {
		return 0, false
	}
	d := uint64(end) - uint64(start)
	if d > uint64(math.MaxInt) {
		return 0, false
	}
	return int(d), true
}

func checkDesktopBudget(w, h int) error {
	if w <= 0 || h <= 0 {
		return errors.New("尺寸必须为正")
	}
	if w > captureMaxPixels/h {
		return fmt.Errorf("像素数超出预算 %d", captureMaxPixels)
	}
	return nil
}
