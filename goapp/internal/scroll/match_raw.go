package scroll

import (
	"math"
	"sort"
)

// 原始行匹配：直迁 core/scroll.mjs 的 rowError/score/flatTail/fixedEdge/detectRawShift。
// 不做前景判定，不缩短阈值。正位移为前进，负位移为反向。

type shiftKind string

const (
	shiftInvalid   shiftKind = "invalid"
	shiftStill     shiftKind = "still"
	shiftUnmatched shiftKind = "unmatched"
	shiftAmbiguous shiftKind = "ambiguous"
	shiftReverse   shiftKind = "reverse"
	shiftFixed     shiftKind = "fixed"
	shiftForward   shiftKind = "forward"
	shiftMotion    shiftKind = "motion"
)

// shiftResult 是最小结果类型；headerRows 为 -1 表示没有可确认的顶栏行数。
type shiftResult struct {
	kind       shiftKind
	shift      int
	error      float64
	edge       string
	uncertain  bool
	fixedTop   bool
	headerRows int

	// 前景匹配附加字段；仅 detectShift/estimateMotion 使用。
	foreground    bool
	coverage      float64
	movingRows    int
	movingColumns int
	conflicting   bool
	pending       bool
}

func noHeaderRows() int { return -1 }

func rowError(a, b frameFingerprint, ay, by int) float64 {
	if ay < 0 || ay >= a.height || by < 0 || by >= b.height {
		return math.NaN()
	}
	sum := 0
	baseA, baseB := ay*columns, by*columns
	for c := 0; c < columns; c++ {
		sum += absDiff(int(a.rows[baseA+c]), int(b.rows[baseB+c]))
	}
	return float64(sum) / columns
}

func rangeAt(a frameFingerprint, y int) byte {
	if y < 0 || y >= a.height {
		return 255
	}
	return a.ranges[y]
}

// score 返回 (error, coverage, ok)。coarse 时间隔采样，false 时逐行。
func score(a, b frameFingerprint, shift int, coarse bool) (float64, float64, bool) {
	guard := max(2, a.height*8/100)
	start := max(guard, guard-shift)
	end := min(a.height-guard, a.height-guard-shift)
	if float64(end-start) < float64(a.height)*.25 {
		return 0, 0, false
	}
	step := 1
	if coarse {
		step = max(1, (end-start)/28)
	}
	sum, count, matches := 0.0, 0, 0
	for y := start; y < end; y += step {
		if rangeAt(a, y+shift) < 12 && b.ranges[y] < 12 {
			continue
		}
		e := rowError(a, b, y+shift, y)
		sum += math.Min(e, 40)
		count++
		if e <= 10 {
			matches++
		}
	}
	// 整数样本数必须达到旧版浮点门槛，不能先把门槛向下取整。
	minCount := min(12, (end-start+7)/8)
	if coarse {
		minCount = 4
	}
	if count < minCount {
		return 0, 0, false
	}
	return sum / float64(count), float64(matches) / float64(count), true
}

func flatTail(a frameFingerprint) (int, byte) {
	color := a.rows[(a.height-1)*columns]
	length := 0
	for y := a.height - 1; y >= 0; y-- {
		if a.ranges[y] > 3 || absDiff(int(a.rows[y*columns]), int(color)) > 2 {
			break
		}
		length++
	}
	return length, color
}

// fixedEdge 返回 (edge, uncertain, ok)。
func fixedEdge(a, b frameFingerprint, shift int) (string, bool, bool) {
	tailALen, tailAColor := flatTail(a)
	tailBLen, tailBColor := flatTail(b)
	minFlatBand := max(16, (a.height*5+99)/100)
	if tailALen >= minFlatBand && tailBLen >= minFlatBand && absDiff(int(tailAColor), int(tailBColor)) <= 2 {
		return "底部", true, true
	}
	band := a.height * 18 / 100
	for _, bandDef := range []struct {
		name       string
		start, end int
	}{
		{"底部", a.height - band, a.height},
		{"顶部", 0, band},
	} {
		stationary := 0
		for y := bandDef.start; y < bandDef.end; y++ {
			moved := y + shift
			if moved >= a.height {
				moved = y - shift
			}
			if moved < 0 || moved >= a.height || a.ranges[y] < 16 {
				continue
			}
			if rowError(a, b, y, y) < 1.5 && rowError(a, b, moved, y) > 10 {
				stationary++
			}
		}
		need := 4
		if bandDef.name == "底部" {
			need = 1
		}
		if stationary >= need {
			return bandDef.name, false, true
		}
	}
	return "", false, false
}

type rawCandidate struct {
	shift    int
	error    float64
	coverage float64
}

// detectRawShift 复刻旧版原始行匹配。基准帧 a 与待匹配帧 b 必须同尺寸。
func detectRawShift(a, b frameFingerprint) shiftResult {
	if a.width != b.width || a.height != b.height || a.height == 0 {
		return shiftResult{kind: shiftInvalid, headerRows: noHeaderRows()}
	}
	unchanged := 0.0
	for y := 0; y < a.height; y++ {
		unchanged += rowError(a, b, y, y)
	}
	if unchanged/float64(a.height) < .8 {
		return shiftResult{kind: shiftStill, headerRows: noHeaderRows()}
	}
	limit := a.height * 65 / 100
	var candidates []rawCandidate
	for shift := -limit; shift <= limit; shift++ {
		e, coverage, ok := score(a, b, shift, true)
		if ok && e < 12 && coverage >= .75 {
			candidates = append(candidates, rawCandidate{shift, e, coverage})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].error < candidates[j].error })
	var valid []rawCandidate
	for i, item := range candidates {
		if i >= 8 {
			break
		}
		e, coverage, ok := score(a, b, item.shift, false)
		if ok && e <= 6 && coverage >= .85 {
			valid = append(valid, rawCandidate{item.shift, e, coverage})
		}
	}
	sort.SliceStable(valid, func(i, j int) bool { return valid[i].error < valid[j].error })
	if len(valid) == 0 {
		return shiftResult{kind: shiftUnmatched, headerRows: noHeaderRows()}
	}
	best := valid[0]
	for _, other := range valid {
		if absDiff(other.shift, best.shift) >= 1 && other.error-best.error < .5 {
			return shiftResult{kind: shiftAmbiguous, headerRows: noHeaderRows()}
		}
	}
	if best.shift == 0 {
		return shiftResult{kind: shiftStill, headerRows: noHeaderRows()}
	}
	if best.shift < 0 {
		return shiftResult{kind: shiftReverse, shift: best.shift, headerRows: noHeaderRows()}
	}
	edge, uncertain, hasEdge := fixedEdge(a, b, best.shift)
	if hasEdge && edge == "顶部" {
		band := a.height * 18 / 100
		headerEnd := -1
		movingRows := 0
		for y := 0; y < a.height-best.shift; y++ {
			if rowError(a, b, y, y) > 10 && rowError(a, b, y+best.shift, y) <= 6 {
				movingRows++
				if movingRows >= 4 {
					headerEnd = y + 1
					break
				}
			}
		}
		tailAligned := headerEnd >= 0 && a.height-best.shift > headerEnd
		headerStop := a.height
		if headerEnd >= 0 {
			headerStop = headerEnd
		}
		start := max(best.shift+headerStop, a.height-band)
		for y := start; y < a.height; y++ {
			if rowError(a, b, y, y-best.shift) > 8 {
				tailAligned = false
				break
			}
		}
		if tailAligned {
			return shiftResult{kind: shiftForward, shift: best.shift, error: best.error, fixedTop: true, headerRows: headerEnd}
		}
	}
	if hasEdge {
		return shiftResult{kind: shiftFixed, shift: best.shift, edge: edge, uncertain: uncertain, headerRows: noHeaderRows()}
	}
	return shiftResult{kind: shiftForward, shift: best.shift, error: best.error, headerRows: noHeaderRows()}
}
