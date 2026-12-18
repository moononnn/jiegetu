package main

import (
	"fmt"
	"sort"
)

// 剪辑计划的归一化：照 core/video-edit.mjs 的规则把「删除区间」变成「保留片段」。
// 规则一致：按起点排序、夹到保留范围、相邻 1ms 内合并、每段不少于 1ms、最多 24 段删除。

const videoMaxCuts = 24

type videoSpan struct {
	StartMs int `json:"startMs"`
	EndMs   int `json:"endMs"`
}

type videoEditPlan struct {
	DurationMs int         `json:"durationMs"`
	Spans      []videoSpan `json:"spans"`
	TotalMs    int         `json:"totalMs"`
	NoOp       bool        `json:"noOp"`
}

type videoEditError struct {
	Code    string
	Message string
}

func (e *videoEditError) Error() string { return e.Message }

// normalizeVideoEdit 把页面交上来的剪辑参数变成保留片段。
// startMs/endMs 为空时取 [0, durationMs]；cuts 为删除列表，remove 为旧的单段删除。
func normalizeVideoEdit(durationMs, startMs, endMs int, cuts []videoSpan, remove *videoSpan) (videoEditPlan, error) {
	invalid := func(message string) (videoEditPlan, error) {
		return videoEditPlan{}, &videoEditError{Code: "timeline-invalid", Message: message}
	}
	tooShort := func(message string) (videoEditPlan, error) {
		return videoEditPlan{}, &videoEditError{Code: "timeline-too-short", Message: message}
	}
	if durationMs < 1 {
		return invalid("视频时长必须是正整数毫秒")
	}
	if startMs < 0 || endMs > durationMs || endMs <= startMs {
		return invalid("保留范围无效")
	}
	var requested []videoSpan
	switch {
	case remove != nil && cuts != nil:
		return invalid("不能同时提交单段删除和删除列表")
	case remove != nil:
		if remove.StartMs <= startMs || remove.EndMs >= endMs || remove.EndMs <= remove.StartMs {
			return invalid("删除范围必须位于保留范围内部")
		}
		requested = []videoSpan{{StartMs: remove.StartMs, EndMs: remove.EndMs}}
	case cuts != nil:
		if len(cuts) > videoMaxCuts {
			return videoEditPlan{}, &videoEditError{Code: "timeline-too-many-cuts",
				Message: fmt.Sprintf("一次最多删除 %d 段，请合并相邻的删除区间", videoMaxCuts)}
		}
		for _, cut := range cuts {
			if cut.EndMs <= cut.StartMs {
				return invalid("删除区间无效")
			}
			requested = append(requested, cut)
		}
	}
	// 排序、夹范围、合并（相邻 1ms 内算同一段）。
	sort.SliceStable(requested, func(i, j int) bool {
		if requested[i].StartMs != requested[j].StartMs {
			return requested[i].StartMs < requested[j].StartMs
		}
		return requested[i].EndMs < requested[j].EndMs
	})
	var merged []videoSpan
	for _, cut := range requested {
		from, to := cut.StartMs, cut.EndMs
		if from < startMs {
			from = startMs
		}
		if to > endMs {
			to = endMs
		}
		if to <= from {
			continue
		}
		if len(merged) > 0 {
			last := &merged[len(merged)-1]
			if from <= last.EndMs+1 {
				if to > last.EndMs {
					last.EndMs = to
				}
				continue
			}
		}
		merged = append(merged, videoSpan{StartMs: from, EndMs: to})
	}
	// 剩下的每一段就是保留片段。
	var spans []videoSpan
	cursor := startMs
	for _, cut := range merged {
		if cut.StartMs > cursor {
			spans = append(spans, videoSpan{StartMs: cursor, EndMs: cut.StartMs})
		}
		if cut.EndMs > cursor {
			cursor = cut.EndMs
		}
	}
	if cursor < endMs {
		spans = append(spans, videoSpan{StartMs: cursor, EndMs: endMs})
	}
	if len(spans) == 0 {
		return tooShort("删除后没有保留任何画面，请减少或缩短删除区间")
	}
	for _, span := range spans {
		if span.EndMs-span.StartMs < 1 {
			return tooShort("有一个保留片段太短（至少需要 1 毫秒），请调整起止或删除区间")
		}
	}
	if len(spans) > videoMaxCuts+1 {
		return videoEditPlan{}, &videoEditError{Code: "timeline-too-many-cuts",
			Message: fmt.Sprintf("一次最多删除 %d 段", videoMaxCuts)}
	}
	total := 0
	for _, span := range spans {
		total += span.EndMs - span.StartMs
	}
	noOp := len(spans) == 1 && spans[0].StartMs == 0 && spans[0].EndMs == durationMs
	return videoEditPlan{DurationMs: durationMs, Spans: spans, TotalMs: total, NoOp: noOp}, nil
}
