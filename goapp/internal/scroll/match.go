package scroll

import (
	"math"
	"sort"
)

// 前景匹配：直迁 core/scroll.mjs 的 hasStationaryBackground/patchError/
// foregroundProbe/foregroundScore/rowPatchError/foregroundFixedEdge/
// foregroundMatches/detectShift/estimateMotion。阈值与旧版一致，不缩短。

// shiftHistory 只承载 detectShift 需要的独立见证信息，不接会话。
type shiftHistory struct {
	previous *frameFingerprint
	shift    int
	hasShift bool
}

type foregroundProbeResult struct {
	shifted []byte
	lists   [][]int
}

type foregroundScoreResult struct {
	shift         int
	error         float64
	coverage      float64
	matches       int
	movingRows    int
	movingColumns int
	rowGroups     int
	columnGroups  int
	columnStart   int
	columnEnd     int
}

type foregroundSuspect struct {
	edge            string
	y               int
	columns         []int
	detailed        bool
	minimum         int
	profileStart    int
	hasProfileStart bool
}

// hasStationaryBackground 只在存在分散、平滑且同坐标稳定底纹时启用前景投票。
func hasStationaryBackground(a, b frameFingerprint) bool {
	if a.background == nil || b.background == nil {
		return false
	}
	points, rows := 0, 0
	vertical := map[int]struct{}{}
	sides := map[int]struct{}{}
	step := max(1, a.height/80)
	for y := 3; y < a.height-3; y += step {
		rowPoints := 0
		for c := 0; c < 4; c++ {
			i := y*4 + c
			if absDiff(int(a.background[i]), int(b.background[i])) > 2 ||
				a.backgroundDetail[i] > 8 || b.backgroundDetail[i] > 8 {
				continue
			}
			rng := absDiff(int(a.background[i-12]), int(a.background[i+12]))
			if rng < 2 || rng > 32 {
				continue
			}
			rowPoints++
			points++
			vertical[y*4/a.height] = struct{}{}
			side := 0
			if c >= 2 {
				side = 1
			}
			sides[side] = struct{}{}
		}
		if rowPoints > 0 {
			rows++
		}
	}
	return points >= 24 && rows >= 6 && len(vertical) >= 2 && len(sides) == 2
}

func patchError(a, b frameFingerprint, ay, by, column int) float64 {
	if ay-1 < 0 || ay+1 >= a.height || by-1 < 0 || by+1 >= b.height {
		return math.NaN()
	}
	sum := 0
	minA, maxA, minB, maxB := 255, 0, 255, 0
	baseA := int(a.rows[ay*columns+column])
	baseB := int(b.rows[by*columns+column])
	for dy := -1; dy <= 1; dy++ {
		for dc := -1; dc <= 1; dc++ {
			valueA := int(a.rows[(ay+dy)*columns+column+dc])
			valueB := int(b.rows[(by+dy)*columns+column+dc])
			sum += absDiff(valueA-baseA, valueB-baseB)
			minA, maxA = min(minA, valueA), max(maxA, valueA)
			minB, maxB = min(minB, valueB), max(maxB, valueB)
		}
	}
	contrast := min(maxA-minA, maxB-minB)
	return (float64(sum) / 9) * 96 / float64(max(96, contrast))
}

// foregroundProbe 每对帧只算一次与位移无关的候选列资格。
func foregroundProbe(a, b frameFingerprint) foregroundProbeResult {
	cells := a.height * columns
	shifted := make([]byte, cells)
	lists := make([][]int, a.height)
	for y := 0; y < a.height; y++ {
		list := []int{}
		for c := 1; c < columns-1; c += 2 {
			i := y*columns + c
			value, left, right := int(b.rows[i]), int(b.rows[i-1]), int(b.rows[i+1])
			if (value-left)*(value-right) <= 0 || min(absDiff(value, left), absDiff(value, right)) < 12 ||
				b.detail[i] < 12 || absDiff(int(a.rows[i]), value) < 12 {
				continue
			}
			list = append(list, c)
		}
		lists[y] = list
	}
	for i := 0; i < cells; i++ {
		if a.detail[i] >= 12 && absDiff(int(a.rows[i]), int(b.rows[i])) >= 12 {
			shifted[i] = 1
		}
	}
	return foregroundProbeResult{shifted: shifted, lists: lists}
}

func foregroundScore(a, b frameFingerprint, shift int, coarse bool, probe foregroundProbeResult) (*foregroundScoreResult, bool) {
	guard := max(3, a.height*8/100)
	start := max(guard, guard-shift)
	end := min(a.height-guard, a.height-guard-shift)
	if float64(end-start) < float64(a.height)*.25 {
		return nil, false
	}
	step := 1
	if coarse {
		step = max(1, (end-start)/40)
	}
	eligible, matches, sum := 0, 0, 0.0
	rowSet := map[int]struct{}{}
	columnSet := map[int]struct{}{}
	rowGroups := map[int]struct{}{}
	columnGroups := map[int]struct{}{}
	for y := start; y < end; y += step {
		for _, c := range probe.lists[y] {
			old := (y+shift)*columns + c
			if old < 0 || old >= len(probe.shifted) || probe.shifted[old] == 0 {
				continue
			}
			e := patchError(a, b, y+shift, y, c)
			eligible++
			sum += math.Min(e, 40)
			if e <= 6 {
				matches++
				rowSet[y] = struct{}{}
				columnSet[c] = struct{}{}
				rowGroups[min(3, (y-start)*4/(end-start))] = struct{}{}
				columnGroups[c/12] = struct{}{}
			}
		}
	}
	if eligible == 0 {
		return nil, false
	}
	columnStart, columnEnd := math.MaxInt32, math.MinInt32
	if len(columnSet) > 0 {
		for c := range columnSet {
			columnStart, columnEnd = min(columnStart, c), max(columnEnd, c)
		}
	}
	return &foregroundScoreResult{
		shift: shift, error: sum / float64(eligible), coverage: float64(matches) / float64(eligible),
		matches: matches, movingRows: len(rowSet), movingColumns: len(columnSet),
		rowGroups: len(rowGroups), columnGroups: len(columnGroups),
		columnStart: columnStart, columnEnd: columnEnd,
	}, true
}

func rowPatchError(a, b frameFingerprint, y, c int) float64 {
	sum := 0
	for dc := -1; dc <= 1; dc++ {
		cc := max(0, min(columns-1, c+dc))
		i := y*columns + cc
		sum += absDiff(int(a.rows[i]), int(b.rows[i]))
	}
	return float64(sum) / 3
}

func foregroundFixedEdge(a, b frameFingerprint, shift int, raw shiftResult, columnStart, columnEnd int) []foregroundSuspect {
	inContent := func(c int) bool { return c >= columnStart-1 && c <= columnEnd+1 }
	band := a.height * 18 / 100
	var suspects []foregroundSuspect
	edgeName := func(y int) string {
		if y < band {
			return "顶部"
		}
		return "底部"
	}

	for y := 2; y < a.height; y++ {
		if a.ranges[y] < 16 || b.ranges[y] < 16 {
			continue
		}
		var counts [256]int
		for c := 0; c < columns; c++ {
			counts[b.rows[y*columns+c]]++
		}
		moved := y + shift
		if moved >= a.height {
			moved = y - shift
		}
		if moved < 0 || moved >= a.height {
			continue
		}
		var cols, wide []int
		for c := 0; c < columns; c++ {
			i := y*columns + c
			source := moved*columns + c
			if counts[b.rows[i]] > columns/2 || a.detail[i] < 16 || b.detail[i] < 16 || rowPatchError(a, b, y, c) > 2 {
				continue
			}
			if !(absDiff(int(a.rows[source]), int(b.rows[i])) > 10 || a.detail[source]+8 < b.detail[i]) {
				continue
			}
			wide = append(wide, c)
			left := b.rows[y*columns+max(0, c-1)]
			right := b.rows[y*columns+min(columns-1, c+1)]
			if max(left, b.rows[i], right)-min(left, b.rows[i], right) >= 16 {
				cols = append(cols, c)
			}
		}
		nearEdge := y < band || y >= a.height-band
		var contentColumns []int
		for _, c := range cols {
			if inContent(c) {
				contentColumns = append(contentColumns, c)
			}
		}
		var evidence []int
		if len(wide) >= columns*3/4 {
			evidence = wide
		} else if nearEdge && len(contentColumns) >= 3 &&
			(rowError(a, b, y, y) < 1.5 || len(contentColumns) >= 12) {
			evidence = contentColumns
		}
		if len(evidence) > 0 {
			suspects = append(suspects, foregroundSuspect{
				edge: edgeName(y), y: y, columns: evidence, detailed: true,
				minimum: max(3, (len(evidence)*75+99)/100),
			})
		}
	}

	profileStart, profileRun := 0, 0
	for y := 0; y < a.height; y++ {
		if profileRun == 0 {
			profileStart = y
		}
		var cols []int
		if a.ranges[y] >= 8 && b.ranges[y] >= 8 {
			for c := 0; c < columns; c++ {
				i := y*columns + c
				first := profileStart*columns + c
				if absDiff(int(a.rows[i]), int(b.rows[i])) <= 2 &&
					absDiff(int(a.rows[i]), int(a.rows[first])) <= 2 &&
					absDiff(int(b.rows[i]), int(b.rows[first])) <= 2 {
					cols = append(cols, c)
				}
			}
		}
		if len(cols) >= columns-2 {
			profileRun++
		} else {
			profileRun = 0
		}
		if profileRun >= 16 && y >= a.height-band {
			var counts [256]int
			for c := 0; c < columns; c++ {
				counts[b.rows[y*columns+c]]++
			}
			var evidence []int
			for _, c := range cols {
				if counts[b.rows[y*columns+c]] <= columns/2 {
					evidence = append(evidence, c)
				}
			}
			if len(evidence) >= columns/2 && countColumnGroups(evidence) >= 3 {
				suspects = append(suspects, foregroundSuspect{
					edge: "底部", y: y, columns: evidence, detailed: false,
					profileStart: y - 15, hasProfileStart: true,
					minimum: max(columns/2, len(evidence)-2),
				})
			}
		}
	}

	distances := []int{shift}
	if raw.kind == shiftFixed && raw.shift != shift {
		distances = append(distances, raw.shift)
	}
	for _, distance := range uniqueInts(distances) {
		for _, bandDef := range []struct {
			name       string
			start, end int
		}{
			{"底部", a.height - band, a.height},
			{"顶部", 0, band},
		} {
			for y := bandDef.start; y < bandDef.end; y++ {
				moved := y + distance
				if moved >= a.height {
					moved = y - distance
				}
				if moved < 0 || moved >= a.height || a.ranges[y] < 16 || rowError(a, b, moved, y) <= 10 {
					continue
				}
				var counts [256]int
				for c := 0; c < columns; c++ {
					counts[b.rows[y*columns+c]]++
				}
				var cols []int
				stable := 0
				minA, maxA, minB, maxB := 255, 0, 255, 0
				for c := 0; c < columns; c++ {
					i := y*columns + c
					if c >= columnStart && c <= columnEnd {
						minA, maxA = min(minA, int(a.rows[i])), max(maxA, int(a.rows[i]))
						minB, maxB = min(minB, int(b.rows[i])), max(maxB, int(b.rows[i]))
					}
					if absDiff(int(a.rows[i]), int(b.rows[i])) <= 2 {
						stable++
						if inContent(c) && counts[b.rows[i]] <= columns/2 {
							cols = append(cols, c)
						}
					}
				}
				if stable >= columns-2 && len(cols) > 0 && maxA-minA >= 16 && maxB-minB >= 16 {
					suspects = append(suspects, foregroundSuspect{
						edge: bandDef.name, y: y, columns: cols, detailed: false,
						minimum: max(1, (len(cols)*75+99)/100),
					})
				}
			}
		}
	}
	return suspects
}

func countColumnGroups(columns []int) int {
	groups := map[int]struct{}{}
	for _, c := range columns {
		groups[c/12] = struct{}{}
	}
	return len(groups)
}

func uniqueInts(values []int) []int {
	seen := map[int]struct{}{}
	out := []int{}
	for _, v := range values {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func foregroundMatches(a, b frameFingerprint) []foregroundScoreResult {
	probe := foregroundProbe(a, b)
	limit := a.height * 65 / 100
	var candidates []foregroundScoreResult
	for shift := -limit; shift <= limit; shift++ {
		if shift == 0 {
			continue
		}
		r, ok := foregroundScore(a, b, shift, true, probe)
		if ok && r.matches >= 3 && r.coverage >= .55 && r.error < 14 {
			candidates = append(candidates, *r)
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].error != candidates[j].error {
			return candidates[i].error < candidates[j].error
		}
		return candidates[i].coverage > candidates[j].coverage
	})
	var valid []foregroundScoreResult
	for i, item := range candidates {
		if i >= 8 {
			break
		}
		r, ok := foregroundScore(a, b, item.shift, false, probe)
		if !ok {
			continue
		}
		if r.matches >= max(24, (a.height+9)/10) &&
			r.movingRows >= max(12, (a.height*3+99)/100) &&
			r.movingColumns >= 6 && r.rowGroups >= 3 && r.columnGroups >= 3 &&
			r.coverage >= .8 && r.error <= 6 {
			valid = append(valid, *r)
		}
	}
	sort.SliceStable(valid, func(i, j int) bool {
		if valid[i].error != valid[j].error {
			return valid[i].error < valid[j].error
		}
		return valid[i].coverage > valid[j].coverage
	})
	return valid
}

// detectShift 先取原始行匹配；仅在存在同坐标稳定底纹且原始结果不是
// invalid/still/reverse/uncertain 时启用前景投票。
func detectShift(a, b frameFingerprint, history *shiftHistory) shiftResult {
	raw := detectRawShift(a, b)
	if raw.kind == shiftInvalid || raw.kind == shiftStill || raw.kind == shiftReverse || raw.uncertain || !hasStationaryBackground(a, b) {
		return raw
	}
	valid := foregroundMatches(a, b)
	if len(valid) == 0 {
		if raw.kind == shiftForward {
			return shiftResult{kind: shiftUnmatched, foreground: true, headerRows: noHeaderRows()}
		}
		return raw
	}
	best := valid[0]
	for _, other := range valid {
		if other.shift != best.shift && other.error-best.error < .5 {
			return shiftResult{kind: shiftAmbiguous, foreground: true, headerRows: noHeaderRows()}
		}
	}
	result := shiftResult{
		kind: shiftForward, shift: best.shift, error: best.error, coverage: best.coverage,
		movingRows: best.movingRows, movingColumns: best.movingColumns, foreground: true,
		headerRows: noHeaderRows(),
	}
	if best.shift < 0 {
		result.kind = shiftReverse
	}
	if best.shift > 0 {
		var suspects []foregroundSuspect
		for _, item := range foregroundFixedEdge(a, b, best.shift, raw, best.columnStart, best.columnEnd) {
			if item.edge != "顶部" {
				suspects = append(suspects, item)
			}
		}
		if len(suspects) > 0 {
			var previous *frameFingerprint
			var historyShift int
			var hasHistoryShift bool
			if history != nil {
				previous = history.previous
				historyShift = history.shift
				hasHistoryShift = history.hasShift
			}
			// Frame fingerprints own their rows. A copied header still shares the same sample storage.
			independent := previous != nil && previous.width == a.width && previous.height == a.height &&
				len(previous.rows) > 0 && len(a.rows) > 0 && &previous.rows[0] != &a.rows[0] &&
				hasHistoryShift && historyShift != 0 && historyShift != best.shift
			var witnesses []foregroundScoreResult
			if independent {
				witnesses = foregroundMatches(a, *previous)
			}
			var witness *foregroundScoreResult
			if len(witnesses) > 0 {
				witness = &witnesses[0]
			}
			confirmed := false
			if witness != nil && witness.shift == historyShift {
				confirmed = true
				for _, other := range witnesses {
					if other.shift != witness.shift && other.error-witness.error < .5 {
						confirmed = false
						break
					}
				}
			}
			var persistent *foregroundSuspect
			if confirmed {
				for i := range suspects {
					item := &suspects[i]
					startRow := item.y
					if item.hasProfileStart {
						startRow = item.profileStart
					}
					ok := true
					for y := startRow; y <= item.y; y++ {
						stable := 0
						for _, c := range item.columns {
							i := y*columns + c
							var e float64
							if item.detailed {
								e = rowPatchError(*previous, b, y, c)
							} else {
								e = math.Abs(float64(int(previous.rows[i]) - int(b.rows[i])))
							}
							if e <= 2 && (!item.detailed || previous.detail[i] >= 16) {
								stable++
							}
						}
						if stable < item.minimum {
							ok = false
							break
						}
					}
					if ok {
						persistent = item
						break
					}
				}
			} else {
				persistent = &suspects[0]
			}
			if persistent != nil {
				return shiftResult{
					kind: shiftFixed, shift: best.shift, error: best.error, coverage: best.coverage,
					movingRows: best.movingRows, movingColumns: best.movingColumns, foreground: true,
					edge: persistent.edge, pending: !confirmed, headerRows: noHeaderRows(),
				}
			}
		}
	}
	return result
}

// estimateMotion 只取运动候选，固定边缘不在此处否决。
func estimateMotion(a, b frameFingerprint) shiftResult {
	if a.width != b.width || b.height != a.height {
		return shiftResult{kind: shiftInvalid, headerRows: noHeaderRows()}
	}
	changed := 0
	for i := range a.rows {
		if absDiff(int(a.rows[i]), int(b.rows[i])) > 3 {
			changed++
		}
	}
	if changed == 0 {
		return shiftResult{kind: shiftStill, headerRows: noHeaderRows()}
	}
	raw := detectRawShift(a, b)
	valid := foregroundMatches(a, b)
	var best *foregroundScoreResult
	if len(valid) > 0 {
		best = &valid[0]
	}
	rawScoreError, rawScoreCoverage, rawScoreOk := 0.0, 0.0, false
	if raw.shift != 0 {
		rawScoreError, rawScoreCoverage, rawScoreOk = score(a, b, raw.shift, false)
	}
	rawValid := rawScoreOk && rawScoreError <= 6 && rawScoreCoverage >= .85
	if best != nil {
		for _, other := range valid {
			if other.shift != best.shift && other.error-best.error < .5 {
				return shiftResult{kind: shiftAmbiguous, headerRows: noHeaderRows()}
			}
		}
		if rawValid && raw.shift != best.shift {
			return shiftResult{kind: shiftAmbiguous, conflicting: true, headerRows: noHeaderRows()}
		}
		return shiftResult{kind: shiftMotion, shift: best.shift, error: best.error, foreground: true, headerRows: noHeaderRows()}
	}
	if rawValid {
		return shiftResult{kind: shiftMotion, shift: raw.shift, error: rawScoreError, headerRows: noHeaderRows()}
	}
	if raw.kind == shiftStill {
		return shiftResult{kind: shiftStill, headerRows: noHeaderRows()}
	}
	if raw.kind == shiftAmbiguous {
		return shiftResult{kind: shiftAmbiguous, headerRows: noHeaderRows()}
	}
	return shiftResult{kind: shiftUnmatched, headerRows: noHeaderRows()}
}
