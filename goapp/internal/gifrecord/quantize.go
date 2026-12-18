package gifrecord

import (
	"image"
	"image/color"
	"slices"
)

const rgb565KeyCount = 1 << 16

// Quantize 把调用方给定的全幅 NRGBA 截图帧量化成 *image.Paletted。
// 使用确定性的 RGB565 直方图 + 最小中位切分；忽略 alpha（沿用截图语义）。
// maxColors 上限 256；圆角调用方应传 255，给 RoundMask 预留唯一透明槽。
func Quantize(frame *image.NRGBA, maxColors int) (*image.Paletted, error) {
	if maxColors < 1 || maxColors > 256 {
		return nil, coded("BAD_COLORS", "颜色预算须在 1..256 之间")
	}
	if frame == nil {
		return nil, coded("BAD_FRAME", "输入必须是非空的全幅 *image.NRGBA")
	}
	bounds := frame.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if bounds != image.Rect(0, 0, width, height) {
		return nil, coded("BAD_FRAME", "输入必须是 (0,0) 起始的全幅 *image.NRGBA")
	}
	if !validSize(width, height) {
		return nil, coded("BAD_SIZE", "GIF 量化尺寸超出编码限制")
	}
	stride := frame.Stride
	rowBytes := width * 4
	if stride < rowBytes || len(frame.Pix) < rowBytes || (len(frame.Pix)-rowBytes)/stride < height-1 {
		return nil, coded("BAD_FRAME", "NRGBA 像素缓冲不完整")
	}

	counts := make([]int64, rgb565KeyCount)
	sumR := make([]int64, rgb565KeyCount)
	sumG := make([]int64, rgb565KeyCount)
	sumB := make([]int64, rgb565KeyCount)
	for y := 0; y < height; y++ {
		row := frame.Pix[y*stride : y*stride+width*4]
		for x := 0; x < width; x++ {
			offset := x * 4
			r, g, b := row[offset], row[offset+1], row[offset+2]
			key := uint32(r>>3)<<11 | uint32(g>>2)<<5 | uint32(b>>3)
			counts[key]++
			sumR[key] += int64(r)
			sumG[key] += int64(g)
			sumB[key] += int64(b)
		}
	}

	entries := make([]colorEntry, 0, 64)
	for key, count := range counts {
		if count == 0 {
			continue
		}
		entries = append(entries, colorEntry{
			key: uint32(key), count: count,
			sumR: sumR[key], sumG: sumG[key], sumB: sumB[key],
		})
	}
	if len(entries) == 0 {
		return nil, coded("BAD_FRAME", "帧内没有可用像素")
	}

	target := maxColors
	if len(entries) < target {
		target = len(entries)
	}
	boxes := medianCut(entries, target)

	keyIndex := make([]uint16, rgb565KeyCount)
	for index := range keyIndex {
		keyIndex[index] = 0xffff
	}
	palette := make(color.Palette, 0, len(boxes))
	seen := map[uint32]int{}
	for _, box := range boxes {
		representative := box.representative()
		rgbaKey := uint32(representative.R)<<16 | uint32(representative.G)<<8 | uint32(representative.B)
		index, ok := seen[rgbaKey]
		if !ok {
			index = len(palette)
			seen[rgbaKey] = index
			palette = append(palette, representative)
		}
		for _, entry := range box.entries {
			keyIndex[entry.key] = uint16(index)
		}
	}

	out := image.NewPaletted(image.Rect(0, 0, width, height), palette)
	for y := 0; y < height; y++ {
		row := frame.Pix[y*stride : y*stride+width*4]
		outRow := out.Pix[y*out.Stride : y*out.Stride+width]
		for x := 0; x < width; x++ {
			offset := x * 4
			key := uint32(row[offset]>>3)<<11 | uint32(row[offset+1]>>2)<<5 | uint32(row[offset+2]>>3)
			index := keyIndex[key]
			if index == 0xffff {
				return nil, coded("ENCODE_FAILED", "量化索引缺少调色板映射")
			}
			outRow[x] = byte(index)
		}
	}
	return out, nil
}

type colorEntry struct {
	key              uint32
	count            int64
	sumR, sumG, sumB int64
}

type colorBox struct {
	entries []colorEntry
	total   int64
}

func medianCut(entries []colorEntry, target int) []colorBox {
	boxes := []colorBox{{entries: entries, total: sumCounts(entries)}}
	for len(boxes) < target {
		best := -1
		for index, box := range boxes {
			if len(box.entries) < 2 || box.total < 2 {
				continue
			}
			if best < 0 || box.total > boxes[best].total {
				best = index
			}
		}
		if best < 0 {
			break
		}
		left, right := splitBox(boxes[best])
		boxes[best] = left
		boxes = append(boxes, right)
	}
	return boxes
}

func sumCounts(entries []colorEntry) int64 {
	var total int64
	for _, entry := range entries {
		total += entry.count
	}
	return total
}

func splitBox(box colorBox) (colorBox, colorBox) {
	entries := box.entries
	minR, maxR := uint32(31), uint32(0)
	minG, maxG := uint32(63), uint32(0)
	minB, maxB := uint32(31), uint32(0)
	for _, entry := range entries {
		r, g, b := decodeKey(entry.key)
		minR, maxR = minUint32(minR, r), maxUint32(maxR, r)
		minG, maxG = minUint32(minG, g), maxUint32(maxG, g)
		minB, maxB = minUint32(minB, b), maxUint32(maxB, b)
	}
	rangeR, rangeG, rangeB := maxR-minR, maxG-minG, maxB-minB
	channel := uint32(0)
	if rangeG >= rangeR && rangeG >= rangeB {
		channel = 1
	}
	if rangeB >= rangeR && rangeB > rangeG {
		channel = 2
	}
	// Each box owns a disjoint subslice; partition in place rather than cloning
	// the histogram entries on every split.
	sorted := entries
	slices.SortFunc(sorted, func(a, b colorEntry) int {
		ri, gi, bi := decodeKey(a.key)
		rj, gj, bj := decodeKey(b.key)
		var vi, vj uint32
		switch channel {
		case 0:
			vi, vj = ri, rj
		case 1:
			vi, vj = gi, gj
		default:
			vi, vj = bi, bj
		}
		if vi != vj {
			return int(vi) - int(vj)
		}
		return int(a.key) - int(b.key)
	})
	half := (box.total + 1) / 2
	var accumulated int64
	splitAt := len(sorted) - 1
	for index, entry := range sorted {
		accumulated += entry.count
		if accumulated >= half {
			splitAt = index + 1
			break
		}
	}
	if splitAt <= 0 {
		splitAt = 1
	}
	if splitAt >= len(sorted) {
		splitAt = len(sorted) - 1
	}
	left := colorBox{entries: sorted[:splitAt]}
	right := colorBox{entries: sorted[splitAt:]}
	left.total = sumCounts(left.entries)
	right.total = sumCounts(right.entries)
	return left, right
}

func (b colorBox) representative() color.RGBA {
	var sumR, sumG, sumB, total int64
	for _, entry := range b.entries {
		sumR += entry.sumR
		sumG += entry.sumG
		sumB += entry.sumB
		total += entry.count
	}
	if total == 0 {
		return color.RGBA{A: 255}
	}
	return color.RGBA{
		R: uint8((sumR + total/2) / total),
		G: uint8((sumG + total/2) / total),
		B: uint8((sumB + total/2) / total),
		A: 255,
	}
}

func decodeKey(key uint32) (uint32, uint32, uint32) {
	return (key >> 11) & 0x1f, (key >> 5) & 0x3f, key & 0x1f
}

func minUint32(a, b uint32) uint32 {
	if a < b {
		return a
	}
	return b
}

func maxUint32(a, b uint32) uint32 {
	if a > b {
		return a
	}
	return b
}
