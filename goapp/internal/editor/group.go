package editor

// groupSpan 是一个历史组的操作区间 [start,end) 与父组 id。
type groupSpan struct {
	start, end, parent int
}

// BeginGroup 开始一个历史组：组内提交的多个操作在撤销/重做时作为一步处理。
// 空组（BeginGroup 与 EndGroup 之间没有提交）不入栈。组可以嵌套，撤销/重做
// 按最外层组整段处理。
func (h *History) BeginGroup() {
	parent := -1
	if n := len(h.open); n > 0 {
		parent = h.open[n-1]
	}
	h.groups = append(h.groups, groupSpan{start: len(h.ops), parent: parent})
	h.open = append(h.open, len(h.groups)-1)
}

// EndGroup 结束最近一个组；没有打开的组或空组时无操作。
func (h *History) EndGroup() {
	if len(h.open) == 0 {
		return
	}
	id := h.open[len(h.open)-1]
	h.open = h.open[:len(h.open)-1]
	g := &h.groups[id]
	if len(h.ops) == g.start {
		g.end = g.start // 空组不入栈
		return
	}
	g.end = len(h.ops)
}

// outermostGroup 返回操作下标 i 所属的最外层组 id；不属于任何组时返回 -1。
func (h *History) outermostGroup(i int) int {
	if i < 0 || i >= len(h.groupOf) {
		return -1
	}
	id := h.groupOf[i]
	if id < 0 {
		return -1
	}
	for h.groups[id].parent >= 0 {
		id = h.groups[id].parent
	}
	return id
}

// truncateRedo 丢掉 cursor 之后的 redo 分支，并同步组信息：被撤销掉的组作废，
// 仍打开的组区间跟随到 cursor。
func (h *History) truncateRedo() {
	if h.cursor >= len(h.ops) {
		return
	}
	clear(h.ops[h.cursor:])
	h.ops = h.ops[:h.cursor]
	clear(h.groupOf[h.cursor:])
	h.groupOf = h.groupOf[:h.cursor]
	for i := range h.groups {
		if h.groups[i].start >= h.cursor {
			h.groups[i].end = h.groups[i].start
			continue
		}
		if h.groups[i].end < 0 || h.groups[i].end > h.cursor {
			h.groups[i].end = h.cursor
		}
	}
	kept := h.open[:0]
	for _, id := range h.open {
		if h.groups[id].start < h.cursor {
			kept = append(kept, id)
		}
	}
	h.open = kept
}
