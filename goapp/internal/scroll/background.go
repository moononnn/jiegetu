package scroll

import (
	"errors"
	"image"
)

// 视口固定背景层：直迁 core/background-model.mjs 的 create/observe/extend/summary。
// 内部帧为 *image.NRGBA，允许局部矩形；模型内部始终按 width×height 本地原点存储。
const (
	staticTolerance     = 3
	agreeTolerance      = 6
	confirmations       = 3
	textureFloor        = 4
	minValidRatio       = .02
	maxBackgroundPixels = 1_000_000
)

type backgroundBand struct {
	start, rows int
}

type backgroundModel struct {
	width, height            int
	data                     []byte // RGBA，本地原点
	valid, streak, blocked   []byte
	validCount, blockedCount int
	observations             int
	edgeData                 []byte
	movingColumns            []byte
	edgeColumns              []byte
	extend                   *backgroundExtendStats
}

type backgroundExtendStats struct {
	processed           bool
	chunks              int
	invalidChunks       int
	movingPixels        int
	maskPixels          int
	targetInvalidPixels int
	sourceInvalidPixels int
	colorMismatchPixels int
}

type backgroundExtendResult struct {
	active bool
	rows   int
	pixels int
}

type backgroundSummary struct {
	enabled       bool
	validPixels   int
	blockedPixels int
	edgeColumns   int
	extend        *backgroundExtendStats
}

type backgroundChunk struct {
	height      int
	frame       *image.NRGBA
	mask        []byte
	sourceStart int
}

// createBackgroundModel 建立空背景层。生产 guard：单帧最多 1M 像素。
func createBackgroundModel(width, height int) (*backgroundModel, error) {
	if width < 1 || height < 1 || width > maxBackgroundPixels/height {
		return nil, errors.New("无效背景模型尺寸或超出像素上限")
	}
	pixels := width * height
	edgeColumns := make([]byte, width)
	for i := range edgeColumns {
		edgeColumns[i] = 1
	}
	return &backgroundModel{
		width: width, height: height,
		data: make([]byte, pixels*4), valid: make([]byte, pixels), streak: make([]byte, pixels),
		blocked: make([]byte, pixels), movingColumns: make([]byte, width), edgeColumns: edgeColumns,
	}, nil
}

func frameIndex(frame *image.NRGBA, x, y int) int {
	return frame.PixOffset(frame.Rect.Min.X+x, frame.Rect.Min.Y+y)
}

func frameSize(frame *image.NRGBA) (int, int) {
	return frame.Rect.Dx(), frame.Rect.Dy()
}

func textureAt(cur []byte, x, y, width, height int) bool {
	q := (y*width + x) * 4
	near, wide := 0, 0
	for distance := 1; distance <= 4; distance += 3 {
		right := (y*width + min(width-1, x+distance)) * 4
		down := (min(height-1, y+distance)*width + x) * 4
		best := 0
		for c := 0; c < 3; c++ {
			best = max(best, absDiff(int(cur[q+c]), int(cur[right+c])))
			best = max(best, absDiff(int(cur[q+c]), int(cur[down+c])))
		}
		if distance == 1 {
			near = best
		}
		wide = max(wide, best)
	}
	return near >= 1 && wide >= textureFloor
}

// observeBackground 用一对相邻帧更新背景层；band 非空时返回新增条候选掩码。
func observeBackground(model *backgroundModel, previous, current *image.NRGBA, band *backgroundBand, checkBudget func(string)) ([]byte, error) {
	if model == nil || previous == nil || current == nil {
		return nil, errors.New("背景观察参数为空")
	}
	pw, ph := frameSize(previous)
	cw, ch := frameSize(current)
	if pw != model.width || ph != model.height || cw != model.width || ch != model.height ||
		!completeRows(previous, model.width, model.height) || !completeRows(current, model.width, model.height) {
		return nil, errors.New("背景观察帧尺寸或像素不完整")
	}
	start, rows := 0, 0
	if band != nil {
		start = max(0, min(model.height, band.start))
		rows = max(0, min(model.height-start, band.rows))
	}
	var mask []byte
	if rows > 0 {
		mask = make([]byte, rows*model.width)
	}
	if model.observations == 0 {
		model.data = normalizeFrame(previous)
		model.edgeData = normalizeFrame(previous)
	}
	model.observations++
	if checkBudget != nil {
		checkBudget("background-observe")
	}
	pixels := model.width * model.height
	stable := make([]byte, pixels)
	var counts [4096]int
	prev, cur := normalizeFrame(previous), normalizeFrame(current)
	rowBlock := max(1, model.width*32)
	nextCheck := rowBlock
	for i := 0; i < pixels; i++ {
		if checkBudget != nil && i >= nextCheck {
			checkBudget("background-observe")
			nextCheck += rowBlock
		}
		q := i * 4
		stable[i] = boolByte(absDiff(int(prev[q]), int(cur[q])) <= staticTolerance &&
			absDiff(int(prev[q+1]), int(cur[q+1])) <= staticTolerance &&
			absDiff(int(prev[q+2]), int(cur[q+2])) <= staticTolerance)
		if stable[i] == 0 {
			model.movingColumns[i%model.width] = 1
		}
	}
	// 整列始终静止的外侧连续带。
	for x := 0; x < model.width; x++ {
		if checkBudget != nil && x%32 == 0 {
			checkBudget("background-observe")
		}
		if model.edgeColumns[x] == 0 {
			continue
		}
		minV, maxV := 255, 0
		for y := 0; y < model.height; y++ {
			i := y*model.width + x
			q := i * 4
			if stable[i] == 0 || absDiff(int(cur[q]), int(model.edgeData[q])) > agreeTolerance ||
				absDiff(int(cur[q+1]), int(model.edgeData[q+1])) > agreeTolerance ||
				absDiff(int(cur[q+2]), int(model.edgeData[q+2])) > agreeTolerance {
				model.edgeColumns[x] = 0
				break
			}
			for c := 0; c < 3; c++ {
				minV, maxV = min(minV, int(cur[q+c])), max(maxV, int(cur[q+c]))
				if y > 0 && absDiff(int(cur[q+c]), int(cur[q-model.width*4+c])) > 24 {
					model.edgeColumns[x] = 0
				}
			}
			if model.edgeColumns[x] == 0 {
				break
			}
		}
		if maxV-minV < 8 {
			model.edgeColumns[x] = 0
		}
	}
	for y := 0; y < model.height; y++ {
		if checkBudget != nil && y%32 == 0 {
			checkBudget("background-observe")
		}
		inBand := mask != nil && y >= start && y < start+rows
		clear(counts[:])
		for x := 0; x < model.width; x++ {
			q := (y*model.width + x) * 4
			counts[colorBin(cur[q], cur[q+1], cur[q+2])]++
		}
		for x := 0; x < model.width; x++ {
			i := y*model.width + x
			q := i * 4
			if stable[i] == 0 || model.blocked[i] == 1 || counts[colorBin(cur[q], cur[q+1], cur[q+2])] > model.width/2 {
				model.streak[i] = 0
				continue
			}
			still := true
			for ny := max(0, y-1); still && ny <= min(model.height-1, y+1); ny++ {
				for nx := max(0, x-1); nx <= min(model.width-1, x+1); nx++ {
					if stable[ny*model.width+nx] == 0 {
						still = false
						break
					}
				}
			}
			if !still || !textureAt(cur, x, y, model.width, model.height) {
				model.streak[i] = 0
				continue
			}
			agree := (model.valid[i] == 1 || model.streak[i] > 0) &&
				absDiff(int(model.data[q]), int(cur[q])) <= agreeTolerance &&
				absDiff(int(model.data[q+1]), int(cur[q+1])) <= agreeTolerance &&
				absDiff(int(model.data[q+2]), int(cur[q+2])) <= agreeTolerance
			if model.valid[i] == 1 && !agree {
				model.valid[i] = 0
				model.validCount--
				model.blocked[i] = 1
				model.blockedCount++
				model.streak[i] = 0
				continue
			}
			if inBand {
				mask[(y-start)*model.width+x] = 1
			}
			if model.valid[i] == 1 {
				model.streak[i] = byte(min(255, int(model.streak[i])+1))
			} else if agree {
				model.streak[i] = byte(min(255, int(model.streak[i])+1))
				if model.streak[i] >= confirmations {
					model.valid[i] = 1
					model.validCount++
				}
			} else {
				model.streak[i] = 1
				model.data[q], model.data[q+1], model.data[q+2] = cur[q], cur[q+1], cur[q+2]
			}
		}
	}
	if checkBudget != nil {
		checkBudget("background-observe")
	}
	return mask, nil
}

func colorBin(r, g, b byte) int {
	return int(r>>4)*256 + int(g>>4)*16 + int(b>>4)
}

func boolByte(v bool) byte {
	if v {
		return 1
	}
	return 0
}

// normalizeFrame 把局部矩形帧拷贝成模型本地原点的 RGBA。
func normalizeFrame(frame *image.NRGBA) []byte {
	w, h := frameSize(frame)
	out := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		s := frameIndex(frame, 0, y)
		d := y * w * 4
		copy(out[d:d+w*4], frame.Pix[s:s+w*4])
	}
	return out
}

func continuousEdges(model *backgroundModel) (left, right int, ready bool) {
	cap := model.width * 20 / 100
	if model.observations < confirmations {
		return 0, 0, false
	}
	for left < cap && model.edgeColumns[left] == 1 {
		left++
	}
	for right < cap && model.edgeColumns[model.width-1-right] == 1 {
		right++
	}
	return left, right, left >= 2 && right >= 2 && left+right >= max(4, model.width*3/100)
}

func backgroundReady(model *backgroundModel) bool {
	if model == nil {
		return false
	}
	if _, _, ready := continuousEdges(model); ready {
		return true
	}
	if model.validCount < max(64, int(float64(model.width)*float64(model.height)*minValidRatio)) {
		return false
	}
	rowFloor := max(2, model.width*8/100)
	rows := 0
	for y := 0; y < model.height; y++ {
		count := 0
		for x := 0; x < model.width; x++ {
			if model.valid[y*model.width+x] == 1 {
				count++
			}
		}
		if count >= rowFloor {
			rows++
		}
	}
	return rows >= model.height*50/100
}

// mirrorSourceRow 从视口底部继续往下，再折回来。
func mirrorSourceRow(docRow, height int) int {
	period := max(2, 2*height-2)
	step := ((docRow-height)%period + period) % period
	if step < height {
		return height - 1 - step
	}
	return step - height + 1
}

// backgroundSourceRow 实际采样源行；仅真检测到固定顶栏时避开顶部。
// topGuard 可选，默认 2。
func backgroundSourceRow(docRow, height int, topGuard ...int) int {
	guard := 2
	if len(topGuard) > 0 {
		guard = topGuard[0]
	}
	low := max(1, min(height-4, guard))
	high := height - 2
	return max(low, min(high, mirrorSourceRow(docRow, height)))
}

// extendBackground 把新增条里的背景像素换成连续背景；只写掩码内可信像素。
func extendBackground(chunks []backgroundChunk, model *backgroundModel, seedHeight, topGuard int, checkBudget func(string)) backgroundExtendResult {
	result := backgroundExtendResult{}
	stats := &backgroundExtendStats{chunks: len(chunks)}
	if model != nil {
		model.extend = stats
	}
	if checkBudget != nil {
		checkBudget("background-extend")
	}
	if model == nil || len(chunks) < 2 || seedHeight != model.height {
		return result
	}
	if chunks[0].height != seedHeight || !backgroundReady(model) {
		return result
	}
	result.active = true
	stats.processed = true
	width, height := model.width, model.height
	edgesLeft, edgesRight, edgesReady := continuousEdges(model)
	doc := seedHeight
	for k := 1; k < len(chunks); k++ {
		if checkBudget != nil {
			checkBudget("background-extend")
		}
		chunk := chunks[k]
		if chunk.frame == nil || chunk.mask == nil || chunk.height <= 0 || chunk.height > height ||
			chunk.sourceStart < 0 || chunk.sourceStart > height-chunk.height ||
			len(chunk.mask) != width*chunk.height {
			stats.invalidChunks++
			doc += chunk.height
			continue
		}
		cw, ch := frameSize(chunk.frame)
		if cw != width || ch != chunk.height || !completeRows(chunk.frame, width, chunk.height) {
			stats.invalidChunks++
			doc += chunk.height
			continue
		}
		for r := 0; r < chunk.height; r++ {
			if checkBudget != nil && (doc-seedHeight)%32 == 0 {
				checkBudget("background-extend")
			}
			local := backgroundSourceRow(doc, height, topGuard)
			source := local * width
			rowStart := r * width
			touched := 0
			for x := 0; x < width; x++ {
				target := (chunk.sourceStart+r)*width + x
				edge := edgesReady && (x < edgesLeft || x >= width-edgesRight)
				if model.movingColumns[x] == 1 {
					stats.movingPixels++
					continue
				}
				if !edge && (chunk.mask[rowStart+x] == 0 || model.valid[target] == 0 || model.valid[source+x] == 0) {
					if chunk.mask[rowStart+x] == 0 {
						stats.maskPixels++
					} else if model.valid[target] == 0 {
						stats.targetInvalidPixels++
					} else {
						stats.sourceInvalidPixels++
					}
					continue
				}
				to := frameIndex(chunk.frame, x, r)
				from := (source + x) * 4
				expected := target * 4
				colors := model.data
				if edge {
					colors = model.edgeData
				}
				if absDiff(int(chunk.frame.Pix[to]), int(colors[expected])) > agreeTolerance ||
					absDiff(int(chunk.frame.Pix[to+1]), int(colors[expected+1])) > agreeTolerance ||
					absDiff(int(chunk.frame.Pix[to+2]), int(colors[expected+2])) > agreeTolerance {
					stats.colorMismatchPixels++
					continue
				}
				chunk.frame.Pix[to], chunk.frame.Pix[to+1], chunk.frame.Pix[to+2] = colors[from], colors[from+1], colors[from+2]
				touched++
			}
			if touched > 0 {
				result.rows++
				result.pixels += touched
			}
			doc++
		}
	}
	result.active = result.pixels > 0
	if checkBudget != nil {
		checkBudget("background-extend")
	}
	for i := range chunks {
		chunks[i].mask = nil
	}
	return result
}

func summarizeBackground(model *backgroundModel) backgroundSummary {
	if model == nil {
		return backgroundSummary{}
	}
	left, right, ready := continuousEdges(model)
	edges := 0
	if ready {
		edges = left + right
	}
	return backgroundSummary{
		enabled: true, validPixels: model.validCount, blockedPixels: model.blockedCount,
		edgeColumns: edges, extend: model.extend,
	}
}
