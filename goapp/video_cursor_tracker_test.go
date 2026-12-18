package main

import (
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// 测试二进制可以被当成假追踪 helper 拉起：打印几行后一直活着，直到被停。
func init() {
	if mode := os.Getenv("GOAPP_FAKE_CURSOR_TRACKER"); mode != "" {
		os.Exit(runFakeCursorTracker(mode))
	}
}

func runFakeCursorTracker(mode string) int {
	interval, err := strconv.Atoi(mode)
	if err != nil || interval <= 0 {
		interval = cursorTrackerIntervalMs
	}
	for i := 0; i < 3; i++ {
		line := strconv.Itoa(10+i) + " " + strconv.Itoa(20+i) + " 1 0 0 1 0 0 " +
			strconv.Itoa(i+1) + " 17,83\n"
		_, _ = io.WriteString(os.Stdout, line)
		_ = os.Stdout.Sync()
		time.Sleep(time.Duration(interval) * time.Millisecond)
	}
	if os.Getenv("GOAPP_FAKE_CURSOR_TRACKER_EXIT") != "" {
		return 0
	}
	for {
		time.Sleep(time.Hour)
	}
}

func TestParseCursorLine(t *testing.T) {
	cases := []struct {
		name string
		line string
		want cursorSample
		ok   bool
	}{
		{
			"完整十列",
			"100 200 1 0 0 1 120 -60 7 17,83",
			cursorSample{X: 100, Y: 200, Left: true, Visible: true, WheelV: 120, WheelH: -60,
				Keys: &cursorKeyState{Seq: 7, Held: []int{17, 83}}},
			true,
		},
		{
			"旧版六列没有滚轮与键",
			"100 200 1 0 0 1",
			cursorSample{X: 100, Y: 200, Left: true, Visible: true},
			true,
		},
		{
			"有滚轮没键列",
			"1 2 0 0 0 0 5 6",
			cursorSample{X: 1, Y: 2, WheelV: 5, WheelH: 6},
			true,
		},
		{
			"空按键集合",
			"1 2 0 0 0 1 0 0 3 -",
			cursorSample{X: 1, Y: 2, Visible: true, Keys: &cursorKeyState{Seq: 3, Held: []int{}}},
			true,
		},
		{
			"CRLF 行尾",
			"10 20 0 0 0 1\r",
			cursorSample{X: 10, Y: 20, Visible: true},
			true,
		},
		{
			"键序号非数字就当没键",
			"1 2 0 0 0 1 0 0 x 17",
			cursorSample{X: 1, Y: 2, Visible: true},
			true,
		},
		{"列不够", "1 2 3", cursorSample{}, false},
		{"位置非数字", "a b c d e f", cursorSample{}, false},
		{"空行", "", cursorSample{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseCursorLine(tc.line)
			if ok != tc.ok {
				t.Fatalf("ok = %v, want %v", ok, tc.ok)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("解析 = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestCursorTrackerReadLoopBatchesAndTimes(t *testing.T) {
	input := "10 20 1 0 0 1 0 0 1 17\n" +
		"30 40 0 1 0 1 120 0 2 -\n" +
		"50 60 0 0 1 1 0 0 3 83\n"
	var mu sync.Mutex
	var got []cursorSample
	var ats []int64
	readCursorTrackerOutput(strings.NewReader(input), func(sample cursorSample, at int64) {
		mu.Lock()
		got = append(got, sample)
		ats = append(ats, at)
		mu.Unlock()
	})
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 3 {
		t.Fatalf("应当推 3 拍，实际 %d", len(got))
	}
	// 一次读带三行：时刻按 8ms 倒推，别挤在同一毫秒。
	if ats[1]-ats[0] != cursorTrackerIntervalMs || ats[2]-ats[1] != cursorTrackerIntervalMs {
		t.Fatalf("同块采样时刻没按间隔倒推：%v", ats)
	}
	if got[0].X != 10 || !got[0].Left || got[0].Keys == nil || got[0].Keys.Seq != 1 {
		t.Fatalf("第 1 拍不对：%+v", got[0])
	}
	if got[1].Right != true || got[1].WheelV != 120 {
		t.Fatalf("第 2 拍不对：%+v", got[1])
	}
	if got[2].Middle != true || got[2].Keys == nil || len(got[2].Keys.Held) != 1 || got[2].Keys.Held[0] != 83 {
		t.Fatalf("第 3 拍不对：%+v", got[2])
	}
}

func TestCursorTrackerReadLoopSkipsBadLines(t *testing.T) {
	var mu sync.Mutex
	count := 0
	readCursorTrackerOutput(strings.NewReader("not a line\n10 20 0 0 0 1\n"), func(cursorSample, int64) {
		mu.Lock()
		count++
		mu.Unlock()
	})
	mu.Lock()
	defer mu.Unlock()
	if count != 1 {
		t.Fatalf("坏行该丢掉，只推 1 拍，实际 %d", count)
	}
}

// chunkReader 每次只给一小段，验读循环能把跨读的半行拼回来。
type chunkReader struct {
	data []byte
	max  int
}

func (r *chunkReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := r.max
	if n > len(p) {
		n = len(p)
	}
	if n > len(r.data) {
		n = len(r.data)
	}
	copy(p, r.data[:n])
	r.data = r.data[n:]
	return n, nil
}

func TestCursorTrackerReadLoopAcrossReads(t *testing.T) {
	input := "10 20 0 0 0 1\n30 40 0 0 0 1\n"
	var mu sync.Mutex
	var xs []int
	readCursorTrackerOutput(&chunkReader{data: []byte(input), max: 7}, func(sample cursorSample, _ int64) {
		mu.Lock()
		xs = append(xs, sample.X)
		mu.Unlock()
	})
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(xs, []int{10, 30}) {
		t.Fatalf("跨读拼接 = %v, want [10 30]", xs)
	}
}

func TestVideoSessionPushCursorGuardsClosed(t *testing.T) {
	previous := emitVideoCursor
	t.Cleanup(func() { emitVideoCursor = previous })
	var mu sync.Mutex
	var got []map[string]any
	emitVideoCursor = func(_ *videoSession, payload map[string]any) error {
		mu.Lock()
		got = append(got, payload)
		mu.Unlock()
		return nil
	}

	session := &videoSession{}
	session.pushCursor(cursorSample{X: 1, Y: 2, Left: true,
		Keys: &cursorKeyState{Seq: 3, Held: []int{17, 83}}}, 42)

	mu.Lock()
	if len(got) != 1 {
		t.Fatalf("开着的话该推一拍，实际 %d", len(got))
	}
	first := got[0]
	mu.Unlock()
	if first["x"] != 1 || first["y"] != 2 || first["left"] != true || first["at"] != int64(42) {
		t.Fatalf("负载不对：%+v", first)
	}
	keys, ok := first["keys"].(*cursorKeyState)
	if !ok || keys.Seq != 3 || !reflect.DeepEqual(keys.Held, []int{17, 83}) {
		t.Fatalf("键列不对：%+v", first["keys"])
	}

	session.mu.Lock()
	session.closed = true
	session.mu.Unlock()
	session.pushCursor(cursorSample{X: 9}, 43)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("已关会话不该再推，实际 %d", len(got))
	}
}

func TestEmitVideoCursorSkipsMissingRecorder(t *testing.T) {
	previous := emitVideoCursor
	t.Cleanup(func() { emitVideoCursor = previous })
	// 会话没有录制窗：真的 emitVideoCursor 不该 panic、不该报错。
	if err := emitVideoCursor(&videoSession{}, map[string]any{"x": 1}); err != nil {
		t.Fatalf("没有录制窗时不该报错：%v", err)
	}
}

func TestCursorTrackerProcessLifecycle(t *testing.T) {
	t.Setenv("GOAPP_FAKE_CURSOR_TRACKER", strconv.Itoa(cursorTrackerIntervalMs))
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var samples []cursorSample
	tracker, err := startCursorTracker(exe, cursorTrackerIntervalMs, func(sample cursorSample, _ int64) {
		mu.Lock()
		samples = append(samples, sample)
		mu.Unlock()
	})
	if err != nil {
		t.Fatalf("拉起假 helper 失败：%v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		n := len(samples)
		mu.Unlock()
		if n > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("假 helper 没有产出")
		}
		time.Sleep(10 * time.Millisecond)
	}
	tracker.stop()
	mu.Lock()
	after := len(samples)
	mu.Unlock()
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(samples) != after {
		t.Fatalf("停止后还在推：%d → %d", after, len(samples))
	}
}

func TestCursorTrackerPath(t *testing.T) {
	root := t.TempDir()
	shell := &webShell{root: root}
	if _, err := shell.cursorTrackerPath(); err == nil {
		t.Fatal("没有 helper 时该报错")
	}
	nativeDir := filepath.Join(root, "native")
	if err := os.MkdirAll(nativeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dummy := filepath.Join(nativeDir, "cursor-tracker.exe")
	if err := os.WriteFile(dummy, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := shell.cursorTrackerPath()
	if err != nil {
		t.Fatalf("找到了却报错：%v", err)
	}
	if got != dummy {
		t.Fatalf("路径 = %q, want %q", got, dummy)
	}
}

func TestStartVideoCursorTrackerSkipsClosedSession(t *testing.T) {
	shell := &webShell{root: t.TempDir()}
	session := &videoSession{}
	session.mu.Lock()
	session.closed = true
	session.mu.Unlock()
	shell.startVideoCursorTracker(session)
	if session.tracker != nil {
		t.Fatal("已关会话不该拉起追踪")
	}
}

func TestStopVideoCursorTrackerNilSafe(t *testing.T) {
	shell := &webShell{}
	shell.stopVideoCursorTracker(nil)
	shell.stopVideoCursorTracker(&videoSession{})
}
