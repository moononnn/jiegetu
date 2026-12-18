package giftimeline

import (
	"encoding/json"
	"reflect"
	"testing"
)

func gifFixture(delays []int, width, height int) []byte {
	out := []byte{'G', 'I', 'F', '8', '9', 'a',
		byte(width & 255), byte(width >> 8), byte(height & 255), byte(height >> 8),
		128, 0, 0,
		0, 0, 0, 255, 255, 255,
	}
	for _, delay := range delays {
		value := delay / 10
		out = append(out, 33, 249, 4, 4, byte(value&255), byte(value>>8), 0, 0,
			44, 0, 0, 0, 0,
			byte(width&255), byte(width>>8), byte(height&255), byte(height>>8),
			0, 2, 2, 68, 1, 0)
	}
	return append(out, 59)
}

func netscapeExtension() []byte {
	return append([]byte{33, 255, 11}, append([]byte("NETSCAPE2.0"), 3, 1, 0, 0, 0)...)
}

func mustParse(t *testing.T, data []byte) Timeline {
	t.Helper()
	timeline, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse 失败：%v", err)
	}
	return timeline
}

func TestParseOwnTimelineAndTrim(t *testing.T) {
	timeline := mustParse(t, gifFixture([]int{500, 1000, 300}, 2, 2))
	if timeline.Width != 2 || timeline.Height != 2 || timeline.DurationMs != 1800 {
		t.Fatalf("解析结果不对：%+v", timeline)
	}
	wantFrames := []Frame{
		{Index: 0, StartMs: 0, DurationMs: 500},
		{Index: 1, StartMs: 500, DurationMs: 1000},
		{Index: 2, StartMs: 1500, DurationMs: 300},
	}
	if !reflect.DeepEqual(timeline.Frames, wantFrames) {
		t.Fatalf("帧序列 = %+v", timeline.Frames)
	}
	cuts, err := Trim(timeline, 200, 1600)
	if err != nil {
		t.Fatal(err)
	}
	wantCuts := []Cut{{Index: 0, ElapsedMs: 0, DurationMs: 300},
		{Index: 1, ElapsedMs: 300, DurationMs: 1000},
		{Index: 2, ElapsedMs: 1300, DurationMs: 100}}
	if !reflect.DeepEqual(cuts, wantCuts) {
		t.Fatalf("Trim = %+v", cuts)
	}
	cuts, _ = Trim(timeline, 500, 1500)
	if !reflect.DeepEqual(cuts, []Cut{{Index: 1, ElapsedMs: 0, DurationMs: 1000}}) {
		t.Fatalf("整帧 Trim = %+v", cuts)
	}
	cuts, _ = Trim(timeline, 0, 1800)
	sum := 0
	for _, cut := range cuts {
		sum += cut.DurationMs
	}
	if sum != 1800 {
		t.Fatalf("全量 Trim 时长 = %d", sum)
	}
}

func TestTransparentBitAllowed(t *testing.T) {
	data := gifFixture([]int{500, 1000}, 2, 2)
	data[22] = 5
	data[25] = 255
	timeline := mustParse(t, data)
	if timeline.DurationMs != 1500 {
		t.Fatalf("透明位不应改时间线：%+v", timeline)
	}
}

func TestSingleFramePartialAndMinimumGrid(t *testing.T) {
	cuts, err := Trim(mustParse(t, gifFixture([]int{1000}, 2, 2)), 200, 700)
	if err != nil || !reflect.DeepEqual(cuts, []Cut{{Index: 0, ElapsedMs: 0, DurationMs: 500}}) {
		t.Fatalf("单帧 partial = %+v,%v", cuts, err)
	}
	cuts, err = Trim(mustParse(t, gifFixture([]int{10}, 2, 2)), 0, 10)
	if err != nil || !reflect.DeepEqual(cuts, []Cut{{Index: 0, ElapsedMs: 0, DurationMs: 10}}) {
		t.Fatalf("最小单帧 = %+v,%v", cuts, err)
	}
}

func TestRejectTruncationTrailerAndEmpty(t *testing.T) {
	base := gifFixture([]int{500, 1000, 300}, 2, 2)
	for i := 0; i < len(base); i++ {
		if _, err := Parse(base[:i]); err == nil {
			t.Fatalf("前缀 %d 应拒绝", i)
		}
	}
	if _, err := Parse(append(append([]byte(nil), base...), 0)); err == nil {
		t.Fatal("trailing byte 应拒绝")
	}
	if _, err := Parse(gifFixture(nil, 2, 2)); err == nil {
		t.Fatal("零帧应拒绝")
	}
}

func TestRejectBadMetadata(t *testing.T) {
	cases := []struct {
		name   string
		mutate func([]byte)
		delays []int
		width  int
		height int
	}{
		{"坏头", func(b []byte) { b[0] = 0 }, []int{500}, 2, 2},
		{"dispose 非 1", func(b []byte) { b[22] = 8 }, []int{500}, 2, 2},
		{"userInput 置位", func(b []byte) { b[22] = 0 }, []int{500}, 2, 2},
		{"零延迟高字节", func(b []byte) { b[23] = 0; b[24] = 0 }, []int{500}, 2, 2},
		{"子帧偏移", func(b []byte) { b[29] = 1 }, []int{500}, 2, 2},
		{"局部颜色表", func(b []byte) { b[38] = 1 }, []int{500}, 2, 2},
		{"零延迟", nil, []int{0}, 2, 2},
		{"超长单帧", nil, []int{31010}, 2, 2},
		{"超帧数", nil, repeatInt(513, 10), 2, 2},
		{"超宽", nil, []int{10}, 4097, 1},
		{"超大面积", nil, []int{10}, 2001, 2000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := gifFixture(tc.delays, tc.width, tc.height)
			if tc.mutate != nil {
				tc.mutate(data)
			}
			if _, err := Parse(data); err == nil {
				t.Fatal("应拒绝")
			}
		})
	}
	if _, err := Parse(make([]byte, MaxBytes+1)); err == nil || err.Error() != "GIF 字节超过限制" {
		t.Fatalf("超大上限错误 = %v", err)
	}
	if _, err := Parse(nil); err == nil || err.Error() != "GIF 字节超过限制" {
		t.Fatalf("空输入错误 = %v", err)
	}
}

func repeatInt(count, value int) []int {
	out := make([]int, count)
	for i := range out {
		out[i] = value
	}
	return out
}

func TestNetscapeLoopExtension(t *testing.T) {
	base := gifFixture([]int{500, 1000, 300}, 2, 2)
	full := append(append(append([]byte(nil), base[:19]...), netscapeExtension()...), base[19:]...)
	if got := mustParse(t, full).DurationMs; got != 1800 {
		t.Fatalf("合法循环扩展被拒：%d", got)
	}
	for _, offset := range []int{21, 33, 34, 35, 37} {
		bad := append([]byte(nil), full...)
		bad[offset] = 255
		if _, err := Parse(bad); err == nil {
			t.Fatalf("扩展偏移 %d 应拒绝", offset)
		}
	}
}

func TestEditsRejectInconsistentTimeline(t *testing.T) {
	bad := Timeline{Width: 2, Height: 2, DurationMs: 40, Frames: []Frame{{StartMs: 0, DurationMs: 10}, {Index: 1, StartMs: 20, DurationMs: 20}}}
	if _, err := Trim(bad, 0, 10); err == nil {
		t.Fatal("断开的时间线不能裁剪")
	}
	if _, err := Remove(bad, 0, 10); err == nil {
		t.Fatal("断开的时间线不能删段")
	}
}

func TestTrimRejectsInvalidRanges(t *testing.T) {
	timeline := mustParse(t, gifFixture([]int{500, 1000, 300}, 2, 2))
	for _, pair := range [][2]int{{0, 0}, {-10, 100}, {0, 1810}, {1, 100}, {0, 101}, {100, 90}} {
		if _, err := Trim(timeline, pair[0], pair[1]); err == nil {
			t.Fatalf("%v 应拒绝", pair)
		}
	}
}

func TestRemoveWholeAndMerge(t *testing.T) {
	timeline := mustParse(t, gifFixture([]int{500, 1000, 300}, 2, 2))
	before := cloneTimeline(timeline)
	next, err := Remove(timeline, 500, 1500)
	if err != nil {
		t.Fatal(err)
	}
	want := Timeline{Width: 2, Height: 2, DurationMs: 800, Frames: []Frame{
		{Index: 0, SourceIndex: 0, StartMs: 0, DurationMs: 500},
		{Index: 1, SourceIndex: 2, StartMs: 500, DurationMs: 300},
	}}
	if !reflect.DeepEqual(next, want) {
		t.Fatalf("删段 = %+v, want %+v", next, want)
	}
	if !reflect.DeepEqual(timeline, before) {
		t.Fatal("传入时间线不得被修改")
	}
	cuts, _ := Trim(next, 0, 800)
	if !reflect.DeepEqual(cuts, []Cut{{Index: 0, ElapsedMs: 0, DurationMs: 500},
		{Index: 2, ElapsedMs: 500, DurationMs: 300}}) {
		t.Fatalf("删后 Trim = %+v", cuts)
	}

	partial, _ := Remove(mustParse(t, gifFixture([]int{1000}, 2, 2)), 300, 500)
	if !reflect.DeepEqual(partial.Frames, []Frame{{Index: 0, SourceIndex: 0, StartMs: 0, DurationMs: 800}}) ||
		partial.DurationMs != 800 {
		t.Fatalf("帧内切口合并 = %+v", partial)
	}
	long, _ := Remove(mustParse(t, gifFixture([]int{5000}, 2, 2)), 1000, 4000)
	if long.DurationMs != 2000 || !reflect.DeepEqual(long.Frames,
		[]Frame{{Index: 0, SourceIndex: 0, StartMs: 0, DurationMs: 2000}}) {
		t.Fatalf("长静止帧合并 = %+v", long)
	}
}

func TestRemoveChainedKeepsSources(t *testing.T) {
	timeline := mustParse(t, gifFixture([]int{500, 1000, 300, 200}, 2, 2))
	first, err := Remove(timeline, 0, 500)
	if err != nil {
		t.Fatal(err)
	}
	assertFrames(t, first, [][4]int{{0, 1, 0, 1000}, {1, 2, 1000, 300}, {2, 3, 1300, 200}})
	second, err := Remove(first, 300, 1000)
	if err != nil {
		t.Fatal(err)
	}
	assertFrames(t, second, [][4]int{{0, 1, 0, 300}, {1, 2, 300, 300}, {2, 3, 600, 200}})
	if second.DurationMs != 800 || first.DurationMs != 1500 {
		t.Fatalf("时长 = %d/%d", second.DurationMs, first.DurationMs)
	}
}

func assertFrames(t *testing.T, timeline Timeline, rows [][4]int) {
	t.Helper()
	if len(timeline.Frames) != len(rows) {
		t.Fatalf("帧数 = %d，want %d", len(timeline.Frames), len(rows))
	}
	for i, row := range rows {
		frame := timeline.Frames[i]
		got := [4]int{frame.Index, frame.SourceIndex, frame.StartMs, frame.DurationMs}
		if got != row {
			t.Fatalf("第 %d 帧 = %v, want %v", i, got, row)
		}
	}
}

func TestRemoveBoundariesAndRejections(t *testing.T) {
	timeline := mustParse(t, gifFixture([]int{500, 1000, 300}, 2, 2))
	for _, pair := range [][2]int{{0, 10}, {0, 1790}, {20, 30}, {1700, 1800}} {
		next, err := Remove(timeline, pair[0], pair[1])
		if err != nil {
			t.Fatalf("%v 应放行：%v", pair, err)
		}
		if next.DurationMs != timeline.DurationMs-(pair[1]-pair[0]) {
			t.Fatalf("%v 时长不对", pair)
		}
		sum := 0
		for index, frame := range next.Frames {
			if frame.Index != index || frame.StartMs != sum {
				t.Fatalf("虚拟序号/起点不连续：%+v", next.Frames)
			}
			sum += frame.DurationMs
		}
		if sum != next.DurationMs {
			t.Fatalf("%v 时长求和不对", pair)
		}
	}
	for _, pair := range [][2]int{{0, 0}, {500, 500}, {0, 1800}, {0, 1795}, {100, 90}, {-10, 100}, {0, 1810}, {1, 100}, {0, 101}} {
		if _, err := Remove(timeline, pair[0], pair[1]); err == nil {
			t.Fatalf("%v 应拒绝", pair)
		}
	}
	if _, err := Remove(mustParse(t, gifFixture([]int{10}, 2, 2)), 0, 10); err == nil {
		t.Fatal("删到无剩余应拒绝")
	}
	if _, err := Remove(Timeline{}, 0, 10); err == nil {
		t.Fatal("空时间线应拒绝")
	}
	if got, err := Remove(mustParse(t, gifFixture([]int{1000}, 2, 2)), 0, 990); err != nil || got.DurationMs != 10 {
		t.Fatalf("最小保留 = %+v,%v", got, err)
	}
}

func TestTrimAfterRemoveFallsBackToSource(t *testing.T) {
	timeline := mustParse(t, gifFixture([]int{500, 1000, 300}, 2, 2))
	next, _ := Remove(timeline, 500, 1500)
	if next.Frames[1].Index != 1 || next.Frames[1].SourceIndex != 2 {
		t.Fatalf("sourceIndex 未回落：%+v", next.Frames[1])
	}
	cuts, _ := Trim(next, next.Frames[1].StartMs, next.DurationMs)
	if !reflect.DeepEqual(cuts, []Cut{{Index: 2, ElapsedMs: 0, DurationMs: 300}}) {
		t.Fatalf("Trim 回落 = %+v", cuts)
	}
}

func cloneTimeline(timeline Timeline) Timeline {
	raw, _ := json.Marshal(timeline)
	var copied Timeline
	_ = json.Unmarshal(raw, &copied)
	return copied
}
