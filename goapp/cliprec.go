package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"goapp/internal/clipboard"
	"goapp/internal/store"
)

// 系统剪贴板记录：常驻一个 clipboard-helper.exe --watch 子进程，它监听
// Windows 剪贴板并把每种格式的原样字节写进 spool 目录，只回一行事件；
// Go 这边读事件、把字节交给历史库，随后删掉这份临时 spool。

const clipHelperReplyTimeout = 5 * time.Second

// clipEvent 是 helper 的 clip 事件。
type clipEvent struct {
	V        int    `json:"v"`
	Event    string `json:"event"`
	Seq      int64  `json:"seq"`
	Excluded bool   `json:"excluded"`
	// UserCopy 是 helper 看到「剪贴板主人进程 == 当时前台窗口进程」时给的旁证，
	// 用来区分人手复制与后台程序偷偷写剪贴板；旧 helper 没有这个字段时为 false。
	UserCopy      bool  `json:"userCopy"`
	ForegroundPID int64 `json:"foregroundPid"`
	Source        struct {
		Name string `json:"name"`
		Pid  int64  `json:"pid"`
	} `json:"source"`
	Formats []struct {
		Format string `json:"format"`
		File   string `json:"file"`
		Size   int64  `json:"size"`
	} `json:"formats"`
}

// clipInputRect 是 inputrect 回执里的锚点矩形（物理像素）。
type clipInputRect struct {
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Source string `json:"source"`
}

// clipWindowRect 是目标窗口的物理矩形；输入框没找到时用它做居中兜底。
type clipWindowRect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// clipReply 是命令回执。
type clipReply struct {
	V         int    `json:"v"`
	ID        int64  `json:"id"`
	OK        bool   `json:"ok"`
	Code      string `json:"code"`
	Listening bool   `json:"listening"`
	Event     string `json:"event"`
	Pid       int64  `json:"pid"`
	// 定向粘贴的回执。
	Pasted bool   `json:"pasted"`
	Reason string `json:"reason"`
	// 输入框定位的回执（一撂面板贴到输入框上方用）。
	Window *clipWindowRect `json:"window"`
	Input  *clipInputRect  `json:"input"`
}

// clipHelper 管一个常驻的监听子进程：命令按 id 等回执，事件走回调。
type clipHelper struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	spool string

	mu      sync.Mutex
	nextID  int64
	waiters map[int64]chan clipReply
	stopped bool
	dead    error

	onClip  func(clipEvent)
	onReady func(listening bool)
	onDie   func(error)
}

// newClipHelper 只准备对象，不启动进程。
func newClipHelper(spool string, onClip func(clipEvent), onReady func(bool), onDie func(error)) *clipHelper {
	return &clipHelper{
		spool:   spool,
		waiters: make(map[int64]chan clipReply),
		onClip:  onClip,
		onReady: onReady,
		onDie:   onDie,
	}
}

// start 拉起 helper；失败时返回错误，不留半开进程。
func (h *clipHelper) start(executable string) error {
	if err := os.MkdirAll(h.spool, 0o755); err != nil {
		return fmt.Errorf("剪贴板临时目录不可用：%w", err)
	}
	cmd := hideHelper(exec.Command(executable, "--watch", "--spool", h.spool))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("剪贴板监听没能启动：%w", err)
	}
	h.cmd, h.stdin = cmd, stdin
	go h.readLoop(stdout)
	go func() {
		err := cmd.Wait()
		h.markDead(err)
	}()
	return nil
}

// readLoop 逐行解析 helper 的输出；坏行直接丢弃，不让一次抖动拖垮监听。
func (h *clipHelper) readLoop(stdout io.Reader) {
	reader := bufio.NewReaderSize(stdout, 64*1024)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			h.handleLine(strings.TrimSpace(string(line)))
		}
		if err != nil {
			return
		}
	}
}

func (h *clipHelper) handleLine(line string) {
	if line == "" {
		return
	}
	var head struct {
		ID    int64  `json:"id"`
		Event string `json:"event"`
	}
	if err := json.Unmarshal([]byte(line), &head); err != nil {
		return
	}
	if head.Event == "clip" {
		var ev clipEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return
		}
		if h.onClip != nil {
			h.onClip(ev)
		}
		return
	}
	if head.Event == "ready" {
		var reply clipReply
		_ = json.Unmarshal([]byte(line), &reply)
		if h.onReady != nil {
			h.onReady(reply.Listening)
		}
		// ready 也可能带 id：照常交给等待者。
	}
	if head.ID == 0 {
		return
	}
	var reply clipReply
	if err := json.Unmarshal([]byte(line), &reply); err != nil {
		return
	}
	h.mu.Lock()
	waiter := h.waiters[reply.ID]
	delete(h.waiters, reply.ID)
	h.mu.Unlock()
	if waiter != nil {
		waiter <- reply
	}
}

// send 发一条命令并等回执；超时或进程已死都返回错误。
func (h *clipHelper) send(cmd map[string]any) (clipReply, error) {
	return h.sendTimeout(cmd, clipHelperReplyTimeout)
}

// sendTimeout 是带自定义等待上限的 send：输入框定位是在热键里临时问的，
// 不能让一个卡住的 UIA 调用拖太久。
func (h *clipHelper) sendTimeout(cmd map[string]any, timeout time.Duration) (clipReply, error) {
	if timeout <= 0 {
		timeout = clipHelperReplyTimeout
	}
	h.mu.Lock()
	if h.stopped || h.stdin == nil {
		dead := h.dead
		h.mu.Unlock()
		if dead != nil {
			return clipReply{}, dead
		}
		return clipReply{}, errors.New("剪贴板监听没有启动")
	}
	h.nextID++
	id := h.nextID
	cmd["id"] = id
	waiter := make(chan clipReply, 1)
	h.waiters[id] = waiter
	stdin := h.stdin
	h.mu.Unlock()

	payload, err := json.Marshal(cmd)
	if err != nil {
		return clipReply{}, err
	}
	if _, err := stdin.Write(append(payload, '\n')); err != nil {
		return clipReply{}, fmt.Errorf("剪贴板监听已断开：%w", err)
	}
	select {
	case reply := <-waiter:
		if !reply.OK {
			return reply, fmt.Errorf("剪贴板监听拒绝了这一步：%s", reply.Code)
		}
		return reply, nil
	case <-time.After(timeout):
		h.mu.Lock()
		delete(h.waiters, id)
		h.mu.Unlock()
		return clipReply{}, errors.New("剪贴板监听没有回应")
	}
}

// stop 先请 helper 自己退出，超时就杀；重复调用安全。
func (h *clipHelper) stop() {
	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return
	}
	h.stopped = true
	stdin := h.stdin
	cmd := h.cmd
	h.stdin = nil
	h.mu.Unlock()

	if stdin != nil {
		_, _ = stdin.Write([]byte("{\"id\":0,\"cmd\":\"quit\"}\n"))
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil {
		done := make(chan struct{})
		go func() {
			_, _ = cmd.Process.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(800 * time.Millisecond):
			_ = cmd.Process.Kill()
		}
	}
}

func (h *clipHelper) markDead(err error) {
	h.mu.Lock()
	h.stopped = true
	if err != nil {
		h.dead = fmt.Errorf("剪贴板监听已退出：%w", err)
	} else {
		h.dead = errors.New("剪贴板监听已退出")
	}
	dead := h.dead
	h.mu.Unlock()
	if h.onDie != nil {
		h.onDie(dead)
	}
}

// clipHelperPath 找剪贴板组件：显式路径先试，再看 exe 同级与仓库 native/。
func (s *webShell) clipboardHelperPath() (string, error) {
	var candidates []string
	if override := s.clipboardHelperOverride; override != "" {
		candidates = append(candidates, override)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, "clipboard-helper.exe"), filepath.Join(dir, "native", "clipboard-helper.exe"))
	}
	candidates = append(candidates, filepath.Join(s.root, "native", "clipboard-helper.exe"))
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("找不到 clipboard-helper.exe")
}

// —— 服务侧：起停、暂停、排除名单都与设置联动 ——

// startRecorder 按当前设置拉起监听；已经起过就直接返回。
func (svc *clipboardService) startRecorder() error {
	svc.recMu.Lock()
	defer svc.recMu.Unlock()
	if svc.rec != nil {
		return nil
	}
	executable, err := svc.shell.clipboardHelperPath()
	if err != nil {
		svc.setPhase("stopped", false, err)
		return err
	}
	spool := filepath.Join(filepath.Dir(svc.shell.profile.file), "clipboard-spool")
	helper := newClipHelper(spool, svc.recordClipEvent, func(listening bool) {
		if listening {
			svc.setPhase("ready", true, nil)
			return
		}
		svc.setPhase("starting", false, nil)
	}, func(err error) {
		svc.recMu.Lock()
		svc.rec = nil
		svc.recMu.Unlock()
		svc.setPhase("interrupted", false, err)
	})
	if err := helper.start(executable); err != nil {
		svc.setPhase("stopped", false, err)
		return err
	}
	svc.rec = helper
	svc.setPhase("starting", false, nil)
	apps := svc.clipboardSettings().ExcludedApps
	if len(apps) > 0 {
		svc.pushExcludedApps(helper, apps)
	}
	if svc.clipboardSettings().Paused {
		_, _ = helper.send(map[string]any{"cmd": "pause"})
		svc.setPhase("paused", false, nil)
		return nil
	}
	reply, err := helper.send(map[string]any{"cmd": "watch"})
	if err != nil {
		svc.setPhase("interrupted", false, err)
		return err
	}
	// 就绪事件（listening:false）只是进程起来了；watch 回执里的 listening:true
	// 才是真的注册上监听，跟旧版一样到这一步才把相位从 starting 切到 ready。
	if !reply.Listening {
		message := errors.New("剪贴板监听没能启动")
		svc.setPhase("interrupted", false, message)
		return message
	}
	svc.setPhase("ready", true, nil)
	return nil
}

// stopRecorder 关掉监听；退出路上调用，不影响历史数据。
func (svc *clipboardService) stopRecorder() {
	svc.recMu.Lock()
	helper := svc.rec
	svc.rec = nil
	svc.recMu.Unlock()
	if helper != nil {
		helper.stop()
	}
	svc.setPhase("stopped", false, nil)
}

// pushExcludedApps 把完整排除名单推给 helper。
func (svc *clipboardService) pushExcludedApps(helper *clipHelper, apps []string) {
	_, _ = helper.send(map[string]any{"cmd": "exclude", "apps": apps})
}

// setPhase 更新相位并推给页面。
func (svc *clipboardService) setPhase(phase string, listening bool, err error) {
	svc.phaseMu.Lock()
	svc.phase = phase
	svc.listening = listening
	if err != nil {
		svc.phaseError = err.Error()
	} else {
		svc.phaseError = ""
	}
	svc.phaseMu.Unlock()
	svc.emitState()
}

// recordClipEvent 把一次剪贴板事件写进历史库；被排除或读不出来就跳过。
func (svc *clipboardService) recordClipEvent(ev clipEvent) {
	traceClipEvent(ev)
	if ev.Excluded {
		return
	}
	settings := svc.clipboardSettings()
	if !settings.Enabled || settings.Paused {
		return
	}
	helper := svc.currentRecorder()
	if helper == nil {
		return
	}
	entries := make([]store.RecordEntry, 0, len(ev.Formats))
	var spoolFiles []string
	total := int64(0)
	for _, part := range ev.Formats {
		if part.File == "" {
			continue
		}
		if strings.ContainsAny(part.File, "/\\") || strings.Contains(part.File, "..") {
			continue
		}
		full := filepath.Join(helper.spool, part.File)
		data, err := os.ReadFile(full)
		spoolFiles = append(spoolFiles, full)
		if err != nil || len(data) == 0 {
			continue
		}
		format := normalizeSpoolFormat(part.Format)
		if format == "" {
			continue
		}
		if format == "files" {
			paths := splitClipFilePaths(string(data))
			if len(paths) == 0 {
				continue
			}
			total += int64(len(data))
			entries = append(entries, store.RecordEntry{Format: format, Paths: paths})
			continue
		}
		total += int64(len(data))
		entries = append(entries, store.RecordEntry{Format: format, Bytes: data})
	}
	defer func() {
		for _, path := range spoolFiles {
			_ = os.Remove(path)
		}
	}()
	if len(entries) == 0 || total == 0 {
		return
	}
	// 本工具刚从历史里复制/发送的那次写入，监听进程会当剪贴板事件回传；
	// 认出来就跳过，不然同一内容再记一遍会刷新 last_used_at，条目又跳回最上面。
	if key, ok := clipEntriesKey(entries); ok && svc.takeOwnCopy(key) {
		return
	}
	// 「一摞」只收人手复制：来源是当前前台那家程序本身；后台进程或本工具自己的写入不进摞。
	if ev.UserCopy && svc.shell != nil && svc.shell.stash != nil && ev.Source.Pid != int64(os.Getpid()) {
		if item, ok := stashItemFromEntries(entries); ok {
			svc.shell.stash.observeUserCopy(item)
		}
	}
	st, err := svc.db()
	if err != nil {
		return
	}
	ctx := context.Background()
	result, err := st.Record(ctx, store.RecordInput{
		Entries:    entries,
		Source:     sanitizeSource(ev.Source.Name),
		QuotaLimit: settings.MaxStorageBytes,
	})
	if err != nil {
		return
	}
	if !result.Duplicate {
		svc.bumpRevision()
	}
	svc.emitState()
}

// markOwnCopy 记下本工具刚写进剪贴板的内容键；监听进程回传同内容的事件时跳过。
func (svc *clipboardService) markOwnCopy(keys ...string) {
	now := time.Now().UnixMilli()
	expire := now + 2500
	svc.ownMu.Lock()
	defer svc.ownMu.Unlock()
	if svc.ownCopies == nil {
		svc.ownCopies = make(map[string]int64)
	}
	for key, at := range svc.ownCopies {
		if at < now {
			delete(svc.ownCopies, key)
		}
	}
	for _, key := range keys {
		if key != "" {
			svc.ownCopies[key] = expire
		}
	}
}

// takeOwnCopy 命中一次自己写入对应的剪贴板事件就用掉这个键。
func (svc *clipboardService) takeOwnCopy(key string) bool {
	if key == "" {
		return false
	}
	now := time.Now().UnixMilli()
	svc.ownMu.Lock()
	defer svc.ownMu.Unlock()
	at, ok := svc.ownCopies[key]
	if !ok {
		return false
	}
	delete(svc.ownCopies, key)
	return at >= now
}

// clipEntriesKey 按入库同样的归一规则算内容键，用来认回本工具自己写入的那次事件。
func clipEntriesKey(entries []store.RecordEntry) (string, bool) {
	raw := make([]clipboard.Entry, 0, len(entries))
	for _, entry := range entries {
		raw = append(raw, clipboard.Entry{Key: entry.Format, Bytes: entry.Bytes, Paths: entry.Paths})
	}
	normalized, err := clipboard.NormalizeEntries(raw)
	if err != nil {
		return "", false
	}
	return clipboard.DedupeKey(normalized), true
}

// traceClipEvent 在显式开启调试（JIEGETU_CLIP_TRACE=1）时记一行事件，便于排查监听。
func traceClipEvent(ev clipEvent) {
	if os.Getenv("JIEGETU_CLIP_TRACE") != "1" {
		return
	}
	path := filepath.Join(os.TempDir(), "jiegetu-clip-events.log")
	line := fmt.Sprintf("%s seq=%d excluded=%v source=%s formats=%d\n",
		time.Now().Format("15:04:05.000"), ev.Seq, ev.Excluded, ev.Source.Name, len(ev.Formats))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, _ = f.WriteString(line)
	_ = f.Close()
}

// splitClipFilePaths 把 helper 的 files 负载（UTF-8、每行一个路径、CRLF）还原成路径列表。
func splitClipFilePaths(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(raw, "\n")
	paths := make([]string, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			continue
		}
		paths = append(paths, line)
	}
	return paths
}

// normalizeSpoolFormat 只认历史库认识的几种格式。
func normalizeSpoolFormat(name string) string {
	switch strings.ToLower(name) {
	case "text", "html", "rtf", "png", "dib", "files":
		return strings.ToLower(name)
	default:
		return ""
	}
}

// sanitizeSource 只留进程名的可见字符，限制长度。
func sanitizeSource(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if len(name) > 120 {
		name = name[:120]
	}
	return name
}

func (svc *clipboardService) currentRecorder() *clipHelper {
	svc.recMu.Lock()
	defer svc.recMu.Unlock()
	return svc.rec
}
