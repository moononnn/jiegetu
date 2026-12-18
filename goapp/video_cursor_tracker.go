package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

// 指针追踪：录制期间拉起 native/cursor-tracker.exe，每 8ms 读一行
// 「x y 左 右 中 可见 滚轮纵 滚轮横 键序号 按住键」，转成 video:cursor-push
// 推给这一轮的录制页，让渲染层画光带、点击烟花、滚轮箭头与按键标签。
//
// 只留短期内存：采样逐条推走，不落地、不写日志；停止、取消、保存与退出
// 都会停掉这个进程，也不跨窗口广播。

const (
	cursorTrackerIntervalMs    = 16
	cursorTrackerBackfillLines = 24
)

// cursorKeyState 是当前按住的键：序号每变一次加一，held 是 VK 码列表。
type cursorKeyState struct {
	Seq  int64 `json:"seq"`
	Held []int `json:"held"`
}

// cursorSample 是一拍指针状态；推送时由 cursorPayload 转成页面要的形状。
type cursorSample struct {
	X       int
	Y       int
	Left    bool
	Right   bool
	Middle  bool
	Visible bool
	WheelV  int64
	WheelH  int64
	Keys    *cursorKeyState
}

// parseCursorLine 解析 helper 的一行输出。旧版 helper 没有末尾键列，
// 缺列就只当没有按键信息，位置、点击、滚轮照旧。
func parseCursorLine(line string) (cursorSample, bool) {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) < 6 {
		return cursorSample{}, false
	}
	nums := make([]int, 6)
	for i := range nums {
		value, err := strconv.Atoi(fields[i])
		if err != nil {
			return cursorSample{}, false
		}
		nums[i] = value
	}
	sample := cursorSample{
		X: nums[0], Y: nums[1],
		Left: nums[2] == 1, Right: nums[3] == 1, Middle: nums[4] == 1, Visible: nums[5] == 1,
	}
	if len(fields) >= 8 {
		if value, err := strconv.ParseInt(fields[6], 10, 64); err == nil {
			sample.WheelV = value
		}
		if value, err := strconv.ParseInt(fields[7], 10, 64); err == nil {
			sample.WheelH = value
		}
	}
	if len(fields) >= 10 {
		seq, err := strconv.ParseInt(fields[8], 10, 64)
		if err == nil {
			held := []int{}
			if raw := fields[9]; raw != "" && raw != "-" {
				for _, part := range strings.Split(raw, ",") {
					if vk, err := strconv.Atoi(strings.TrimSpace(part)); err == nil {
						held = append(held, vk)
					}
				}
			}
			sample.Keys = &cursorKeyState{Seq: seq, Held: held}
		}
	}
	return sample, true
}

// videoCursorTarget 是能接收指针推送的窗口：这一轮自己的录制页与叠加层。
// 不写成具体窗口类型，测试才能换伪实现；生产两个窗口都实现了它。
type videoCursorTarget interface {
	Page() *mygo.Page
	IsDestroyed() bool
}

// emitVideoCursor 把一拍指针状态推给这一轮的录制页与叠加层；测试换成伪实现，避免开真窗。
// 逐个 EmitPage，不走广播：别的窗口、别的轮次都收不到。
var emitVideoCursor = func(session *videoSession, payload map[string]any) error {
	if session == nil {
		return nil
	}
	var firstErr error
	for _, target := range videoCursorTargets(session) {
		if err := videoCursorEvent.EmitPage(target.Page(), payload); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// videoCursorTargets 只收集这一轮自己的窗口：先录制页，再叠加层。
// 已销毁的窗口不再收，避免往死页推。
func videoCursorTargets(session *videoSession) []videoCursorTarget {
	session.mu.Lock()
	defer session.mu.Unlock()
	var targets []videoCursorTarget
	if session.recorderWin != nil && !session.recorderWin.IsDestroyed() {
		targets = append(targets, session.recorderWin)
	}
	if session.overlayWin != nil && !session.overlayWin.IsDestroyed() {
		targets = append(targets, session.overlayWin)
	}
	return targets
}

// pushCursor 只往这一轮窗口推（录制页 + 叠加层）：会话已关就丢掉这一拍，不碰别的窗口。
func (s *videoSession) pushCursor(sample cursorSample, at int64) {
	// 实验开关：只拉着追踪进程、不把采样推给页面（对照黑屏/滚轮卡住用）。
	if os.Getenv("JIEGETU_VIDEO_CURSOR_PUSH_OFF") == "1" {
		return
	}
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return
	}
	_ = emitVideoCursor(s, cursorPayload(sample, at))
}

// cursorPayload 组装页面要的形状；at 是主进程测得时刻的 Unix 毫秒。
func cursorPayload(sample cursorSample, at int64) map[string]any {
	payload := map[string]any{
		"x": sample.X, "y": sample.Y,
		"left": sample.Left, "right": sample.Right, "middle": sample.Middle,
		"visible": sample.Visible,
		"wheelV":  sample.WheelV, "wheelH": sample.WheelH,
		"at": at,
	}
	if sample.Keys != nil {
		payload["keys"] = sample.Keys
	}
	return payload
}

// cursorTracker 是拉起来的追踪进程；stop 停进程并等读循环退出。
type cursorTracker struct {
	cmd    *exec.Cmd
	cancel context.CancelFunc
	done   chan struct{}
}

// startCursorTracker 拉起 helper 并开始读它的 stdout。失败不留半开进程。
func startCursorTracker(executable string, interval int, push func(cursorSample, int64)) (*cursorTracker, error) {
	ctx, cancel := context.WithCancel(context.Background())
	cmd := hideHelper(exec.CommandContext(ctx, executable, strconv.Itoa(interval)))
	cmd.Stderr = io.Discard
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	tracker := &cursorTracker{cmd: cmd, cancel: cancel, done: make(chan struct{})}
	go func() {
		readCursorTrackerOutput(stdout, push)
		_ = cmd.Wait()
		close(tracker.done)
	}()
	return tracker, nil
}

// stop 停掉进程并等读循环退出，之后不会再有推送。
func (t *cursorTracker) stop() {
	if t == nil {
		return
	}
	if t.cancel != nil {
		t.cancel()
	}
	if t.cmd != nil && t.cmd.Process != nil {
		_ = t.cmd.Process.Kill()
	}
	<-t.done
}

// readCursorTrackerOutput 逐块读 helper 输出：一次读可能带好几行，
// 每行都是一个独立采样点，按间隔倒推时刻，避免几拍挤在同一毫秒。
func readCursorTrackerOutput(reader io.Reader, push func(cursorSample, int64)) {
	buffer := make([]byte, 0, 64*1024)
	chunk := make([]byte, 32*1024)
	for {
		n, err := reader.Read(chunk)
		if n > 0 {
			buffer = append(buffer, chunk[:n]...)
			lines := bytes.Split(buffer, []byte{'\n'})
			buffer = lines[len(lines)-1]
			rows := lines[:len(lines)-1]
			if len(rows) > cursorTrackerBackfillLines {
				rows = rows[len(rows)-cursorTrackerBackfillLines:]
			}
			now := time.Now().UnixMilli()
			for i, row := range rows {
				sample, ok := parseCursorLine(string(row))
				if !ok {
					continue
				}
				push(sample, now-int64(len(rows)-1-i)*cursorTrackerIntervalMs)
			}
			if len(buffer) > 64*1024 {
				buffer = buffer[:0]
			}
		}
		if err != nil {
			return
		}
	}
}

// startVideoCursorTracker 给这一轮录制拉起指针追踪；找不到 helper 或起不来就静默跳过，
// 录制本身不受影响（渲染层没有指针效果而已）。
func (s *webShell) startVideoCursorTracker(session *videoSession) {
	if session == nil {
		return
	}
	// 实验开关：JIEGETU_VIDEO_CURSOR_OFF=1 时不拉起指针追踪（对照黑屏/滚轮卡住用）。
	if os.Getenv("JIEGETU_VIDEO_CURSOR_OFF") == "1" {
		return
	}
	session.mu.Lock()
	canStart := !session.closed && session.mode == "recording" && session.tracker == nil
	session.mu.Unlock()
	if !canStart {
		return
	}
	executable, err := s.cursorTrackerPath()
	if err != nil {
		return
	}
	tracker, err := startCursorTracker(executable, cursorTrackerIntervalMs, session.pushCursor)
	if err != nil {
		return
	}
	session.mu.Lock()
	if session.closed || (session.mode != "recording" && session.mode != "paused") || session.tracker != nil {
		session.mu.Unlock()
		tracker.stop()
		return
	}
	session.tracker = tracker
	session.mu.Unlock()
}

// stopVideoCursorTracker 停掉这一轮追踪：先摘归属再停，避免停的过程中还往窗口推。
func (s *webShell) stopVideoCursorTracker(session *videoSession) {
	if session == nil {
		return
	}
	session.mu.Lock()
	tracker := session.tracker
	session.tracker = nil
	session.mu.Unlock()
	if tracker != nil {
		tracker.stop()
	}
}

// cursorTrackerPath 找指针追踪组件：exe 同级、exe 同级 native/、仓库 native/。
func (s *webShell) cursorTrackerPath() (string, error) {
	var candidates []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, "cursor-tracker.exe"), filepath.Join(dir, "native", "cursor-tracker.exe"))
	}
	candidates = append(candidates, filepath.Join(s.root, "native", "cursor-tracker.exe"))
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("找不到 cursor-tracker.exe")
}
