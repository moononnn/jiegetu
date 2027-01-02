package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"

	"goapp/internal/clipboard"
	"goapp/internal/store"
)

// —— 一摞 ——
// 最近连续复制（人手复制）或截图的内容自动攒成一摞：至少 2 项、相邻间隔不超过 30 秒。
// 只要摞活着就临时把 Ctrl+V 注册成全局热键；按下去弹便签墙式快捷面板，勾选后
// 「粘贴」把选中的文字/图片/文件送到刚才那个前台窗口。没新动作过几分钟自动过期。
// 后台程序偷偷写剪贴板、本工具自己的写入不进摞；只有来源进程等于当时前台进程的
// 剪贴板事件（helper 的 userCopy 旁证）才算你亲手复制。

const (
	stashMaxItems    = 20
	stashMaxBytes    = 240 << 20
	stashGroupGap    = 30 * time.Second
	stashIdleTimeout = 3 * time.Minute
	// 「先别攒了」按下后，连续这么久没再复制才自动恢复攒摞。
	stashHoldQuiet        = 2 * time.Minute
	stashPasteAccelerator = "Ctrl+V"

	stashPanelWidth     = 450
	stashPanelColumns   = 3
	stashPanelRowsShown = 3
	stashPanelRowHeight = 96
	stashPanelRowGap    = 8
	stashPanelChrome    = 122 // 2 边框 + 上下 12 内边距 + 标题行 22 + 提示行 16 + 底栏 34 + 三处 8 间距

	stashThumbMaxW = 160
	stashThumbMaxH = 100

	stashKindText  = "text"
	stashKindImage = "image"
	stashKindFiles = "files"
)

//go:embed webstashbar.js
var webStashBarPreloadScript string

type stashActionResult struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

type stashSendResult struct {
	OK      bool   `json:"ok"`
	Pasted  bool   `json:"pasted,omitempty"`
	Count   int    `json:"count"`
	Sent    int    `json:"sent,omitempty"`
	Message string `json:"message,omitempty"`
}

type stashItemView struct {
	ID       int64  `json:"id"`
	Kind     string `json:"kind"`
	Selected bool   `json:"selected"`
	Preview  string `json:"preview,omitempty"`
	Thumb    string `json:"thumb,omitempty"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
}

type stashState struct {
	Count    int             `json:"count"`
	Selected int             `json:"selected"`
	Busy     bool            `json:"busy,omitempty"`
	Items    []stashItemView `json:"items"`
}

var stashStateEvent = mygo.NewEvent[stashState]("stash:state")

type stashItem struct {
	ID       int64
	Kind     string
	Key      string // 剪贴板历史 content_key；文字/文件成员靠它找回历史行
	Asset    string // 图片原件 sha256；图片成员先按它找回历史行（监听记录可能是多格式）
	Text     string
	PNG      []byte
	Files    []string
	Width    int
	Height   int
	Thumb    string
	Selected bool
}

func (it *stashItem) sizeBytes() int {
	if it == nil {
		return 0
	}
	n := len(it.Text) + len(it.PNG)
	for _, path := range it.Files {
		n += len(path)
	}
	return n
}

// stashService 持有当前这一摞、快捷面板窗口与临时 Ctrl+V 热键。
type stashService struct {
	shell *webShell

	mu           sync.Mutex
	items        []*stashItem
	nextID       int64
	bytes        int
	lastCopy     time.Time
	timer        *time.Timer
	timerGen     uint64
	busy         bool
	editing      bool
	opening      bool
	viewing      bool
	panelVisible bool
	// holdOff 是面板上按了「先别攒了」：清掉摞后先不收新内容，
	// 直到安静 stashHoldQuiet 没再复制才自动恢复（holdGen 作废旧计时）。
	holdOff   bool
	holdTimer *time.Timer
	holdGen   uint64
	// resting 是刚从剪贴板历史点了「复制」：现行这一摞先不拦 Ctrl+V，
	// 让接下来的粘贴走系统剪贴板；摞里的内容不删，下一次新复制或摞被清掉就恢复。
	resting     bool
	target      clipPasteTarget
	anchor      stashAnchor
	win         *mygo.Window
	// winMu 串行化建窗：摞活着的预热与第一次 Ctrl+V 可能同时来。
	winMu       sync.Mutex
	viewWin     *mygo.Window
	viewPayload stashPreviewPayload
	textWin     *mygo.Window
	textEditID  int64
	textPayload stashTextEditorPayload

	// recordMu 串行化摞记录的落库；recordID 是当前这一摞在 stash_groups 里的行号，
	// gen 在摞被清掉/另起时 +1，防止进行中的写库把旧行号写回新摞。
	recordMu sync.Mutex
	recordID int64
	gen      uint64

	hkMu     sync.Mutex
	hotkeyOn bool

	now func() time.Time

	// 单测替换这两个入口，避免真的去动系统热键。
	registerHotkey   func(func()) error
	unregisterHotkey func()
}

func newStashService(shell *webShell) *stashService {
	return &stashService{shell: shell}
}

func (svc *stashService) timeNow() time.Time {
	if svc != nil && svc.now != nil {
		return svc.now()
	}
	return time.Now()
}

func (svc *stashService) count() int {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	return len(svc.items)
}

// enabled 读「一摞」总开关；没有设置来源（测试壳）时按默认开。
func (svc *stashService) enabled() bool {
	if svc == nil || svc.shell == nil || svc.shell.profile == nil {
		return true
	}
	return svc.shell.profile.state.Clipboard.StashEnabled
}

// applyEnabled 响应设置里「一摞」开关的变化：关掉时把当前摞收掉、面板收起、热键注销；
// 已记进历史的摞记录留着，重新打开后下一次复制自然重新攒。
func (svc *stashService) applyEnabled(enabled bool) {
	if svc == nil || enabled {
		return
	}
	svc.mu.Lock()
	svc.clearLocked()
	svc.editing = false
	svc.mu.Unlock()
	svc.hidePanel()
	svc.syncHotkey()
	svc.pushState()
}

// —— 收集 ——

// observeOwnCopy 记录本工具里你主动复制的图（截图复制、编辑复制等）。
// 自己的写入不走剪贴板事件那条路，免得被当成“你从别的程序复制”。
func (svc *stashService) observeOwnCopy(pngBytes []byte) {
	if svc == nil || len(pngBytes) == 0 {
		return
	}
	item := stashItem{Kind: stashKindImage, PNG: append([]byte(nil), pngBytes...), Key: stashKeyOfPNG(pngBytes), Asset: stashAssetOfPNG(pngBytes)}
	if info, ok := inspectStashImage(item.PNG); ok {
		item.Width, item.Height, item.Thumb = info.Width, info.Height, info.Thumb
	} else {
		return
	}
	svc.addIncoming(&item)
}

// observeUserCopy 记录别的程序里由你亲手复制的一项（文字 / 图片 / 文件）。
// 切片数据在这里统一克隆一份，作为入摞的所有权边界：调用方之后不再改这份 item，
// 上游（stashItemFromEntriesWithKey）不再做中间克隆。
func (svc *stashService) observeUserCopy(item stashItem) {
	if svc == nil {
		return
	}
	switch item.Kind {
	case stashKindText:
		if strings.TrimSpace(item.Text) == "" {
			return
		}
	case stashKindFiles:
		if len(item.Files) == 0 {
			return
		}
	case stashKindImage:
		if len(item.PNG) == 0 {
			return
		}
		if item.Thumb == "" {
			info, ok := inspectStashImage(item.PNG)
			if !ok {
				return
			}
			item.Width, item.Height, item.Thumb = info.Width, info.Height, info.Thumb
		}
	default:
		return
	}
	fillStashItemRefs(&item)
	item.PNG = append([]byte(nil), item.PNG...)
	item.Files = append([]string(nil), item.Files...)
	svc.addIncoming(&item)
}

// stashKeyFromEntries 用与剪贴板历史录制完全相同的归一化/去重算法算内容键。
func stashKeyFromEntries(entries []store.RecordEntry) string {
	if len(entries) == 0 {
		return ""
	}
	raw := make([]clipboard.Entry, 0, len(entries))
	for _, entry := range entries {
		raw = append(raw, clipboard.Entry{Key: entry.Format, Bytes: entry.Bytes, Paths: entry.Paths})
	}
	normalized, err := clipboard.NormalizeEntries(raw)
	if err != nil || len(normalized) == 0 {
		return ""
	}
	return clipboard.DedupeKey(normalized)
}

func stashKeyOfPNG(png []byte) string {
	if len(png) == 0 {
		return ""
	}
	return stashKeyFromEntries([]store.RecordEntry{{Format: "png", Bytes: png}})
}

func stashKeyOfText(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return stashKeyFromEntries([]store.RecordEntry{{Format: "text", Bytes: clipboard.EncodeTextBytes(text)}})
}

func stashKeyOfFiles(files []string) string {
	if len(files) == 0 {
		return ""
	}
	return stashKeyFromEntries([]store.RecordEntry{{Format: "files", Paths: files}})
}

func stashAssetOfPNG(png []byte) string {
	if len(png) == 0 {
		return ""
	}
	sum := sha256.Sum256(png)
	return hex.EncodeToString(sum[:])
}

// fillStashItemRefs 给还没带内容键的成员补算键与图片指纹（测试里手工构造的条目走这里）。
func fillStashItemRefs(item *stashItem) {
	if item == nil {
		return
	}
	if item.Kind == stashKindImage && item.Asset == "" {
		item.Asset = stashAssetOfPNG(item.PNG)
	}
	if item.Key != "" {
		return
	}
	switch item.Kind {
	case stashKindText:
		item.Key = stashKeyOfText(item.Text)
	case stashKindImage:
		item.Key = stashKeyOfPNG(item.PNG)
	case stashKindFiles:
		item.Key = stashKeyOfFiles(item.Files)
	}
}

// stashItemFromEntries 从一次剪贴板事件的格式负载里挑一个主要意图；内容键现算。
func stashItemFromEntries(entries []store.RecordEntry) (stashItem, bool) {
	return stashItemFromEntriesWithKey(entries, "")
}

// stashItemFromEntriesWithKey 与 stashItemFromEntries 相同，但可复用调用方已经验证过的
// 内容键（落库同一套归一/去重规则）；key 为空时现算。返回的 PNG/文件切片只借用条目里的
// 那份数据，入摞时的所有权副本由 observeUserCopy 统一建立。
func stashItemFromEntriesWithKey(entries []store.RecordEntry, key string) (stashItem, bool) {
	var text string
	hasText := false
	var pngBytes []byte
	var files []string
	for _, entry := range entries {
		switch entry.Format {
		case "files":
			if len(files) == 0 && len(entry.Paths) > 0 {
				files = entry.Paths
			}
		case "text":
			if !hasText {
				value := clipboard.DecodeTextBytes(entry.Bytes)
				if strings.TrimSpace(value) != "" {
					text = value
					hasText = true
				}
			}
		case "png":
			if len(pngBytes) == 0 && len(entry.Bytes) > 0 {
				pngBytes = entry.Bytes
			}
		}
	}
	if key == "" {
		key = stashKeyFromEntries(entries)
	}
	if len(files) > 0 {
		return stashItem{Kind: stashKindFiles, Files: files, Key: key}, true
	}
	if hasText {
		return stashItem{Kind: stashKindText, Text: text, Key: key}, true
	}
	if len(pngBytes) > 0 {
		info, ok := inspectStashImage(pngBytes)
		if !ok {
			return stashItem{}, false
		}
		return stashItem{Kind: stashKindImage, PNG: pngBytes, Width: info.Width, Height: info.Height, Thumb: info.Thumb, Key: key, Asset: stashAssetOfPNG(pngBytes)}, true
	}
	return stashItem{}, false
}

// addIncoming 往这一摞里加一项：间隔超过 30 秒就丢掉旧摞另起；上限内挤掉最旧的。
func (svc *stashService) addIncoming(item *stashItem) bool {
	if svc == nil || item == nil || item.sizeBytes() > stashMaxBytes || !svc.enabled() {
		return false
	}
	now := svc.timeNow()
	svc.mu.Lock()
	if svc.busy {
		svc.mu.Unlock()
		return false
	}
	if svc.holdOff {
		// 「先别攒了」暂停中：这份不攒；有复制动静就把「安静两分钟」的计时重新算起。
		svc.scheduleHoldResumeLocked()
		svc.mu.Unlock()
		return false
	}
	// 刚在剪贴板历史点过「复制」：那一下先让 Ctrl+V 走正常粘贴；现在来了新复制就恢复拦 Ctrl+V。
	wasResting := svc.resting
	svc.resting = false
	reset := false
	if len(svc.items) > 0 && !svc.editing && now.Sub(svc.lastCopy) > stashGroupGap {
		svc.clearLocked()
		reset = true
	}
	// 连续复制同一份内容：不再占一个新格子，只当又复制了一下，刷新这摞的计时。
	// 中间隔了别的内容（A、B、A）照常保留；隔了 30 秒已经另起新摞，也不在此列。
	if n := len(svc.items); n > 0 {
		if identity := stashDedupeKey(item); identity != "" && identity == stashDedupeKey(svc.items[n-1]) {
			svc.lastCopy = now
			if !svc.editing {
				svc.scheduleExpiryLocked()
			}
			svc.mu.Unlock()
			if wasResting {
				svc.syncHotkey()
			}
			return false
		}
	}
	for len(svc.items) >= stashMaxItems || (len(svc.items) > 0 && svc.bytes+item.sizeBytes() > stashMaxBytes) {
		svc.dropOldestLocked()
	}
	svc.nextID++
	item.ID = svc.nextID
	item.Selected = true
	svc.items = append(svc.items, item)
	svc.bytes += item.sizeBytes()
	svc.lastCopy = now
	if !svc.editing {
		svc.scheduleExpiryLocked()
	}
	panelVisible := svc.panelVisible
	svc.mu.Unlock()

	if reset && panelVisible {
		svc.hidePanel()
	} else if panelVisible {
		svc.relayoutPanel()
	}
	svc.syncHotkey()
	svc.syncStashRecord()
	svc.pushState()
	return true
}

// stashDedupeKey 是相邻去重用的“内容同一性”：看的是摞里实际用的那份内容，
// 不拿 content key 比。同一段网址从浏览器和聊天窗复制，文字一字不差，
// 但带着的 HTML 边框/格式不一样，content key 就不同；拿 Key 比会把同一段当成两项。
// 文字按去首尾空白后的正文，文件按路径表，图片按原件指纹。
func stashDedupeKey(item *stashItem) string {
	if item == nil {
		return ""
	}
	switch item.Kind {
	case stashKindText:
		text := strings.TrimSpace(item.Text)
		if text == "" {
			return ""
		}
		return "text\x00" + text
	case stashKindFiles:
		if len(item.Files) == 0 {
			return ""
		}
		return "files\x00" + strings.Join(item.Files, "\x00")
	case stashKindImage:
		if item.Asset != "" {
			return "image\x00" + item.Asset
		}
		if item.Key != "" {
			return "image\x00" + item.Key
		}
	}
	return ""
}

func (svc *stashService) dropOldestLocked() {
	if len(svc.items) == 0 {
		return
	}
	svc.bytes -= svc.items[0].sizeBytes()
	if svc.bytes < 0 {
		svc.bytes = 0
	}
	svc.items = svc.items[1:]
}

func (svc *stashService) clearLocked() {
	svc.items = nil
	svc.bytes = 0
	svc.resting = false
	svc.timerGen++
	svc.recordID = 0
	svc.gen++
	if svc.timer != nil {
		svc.timer.Stop()
		svc.timer = nil
	}
	svc.stopHoldLocked()
}

// stopHoldLocked 结束「先别攒了」的暂停（调用方持锁）。
func (svc *stashService) stopHoldLocked() {
	svc.holdOff = false
	svc.holdGen++
	if svc.holdTimer != nil {
		svc.holdTimer.Stop()
		svc.holdTimer = nil
	}
}

// scheduleHoldResumeLocked 重排「安静两分钟」的恢复计时（调用方持锁）。
func (svc *stashService) scheduleHoldResumeLocked() {
	svc.holdGen++
	gen := svc.holdGen
	if svc.holdTimer != nil {
		svc.holdTimer.Stop()
	}
	svc.holdTimer = time.AfterFunc(stashHoldQuiet, func() { svc.resumeFromHold(gen) })
}

// resumeFromHold 是安静计时到点：恢复攒摞，下一次复制重新起一摞。
func (svc *stashService) resumeFromHold(gen uint64) {
	if svc == nil {
		return
	}
	svc.mu.Lock()
	if gen != svc.holdGen || !svc.holdOff {
		svc.mu.Unlock()
		return
	}
	svc.holdOff = false
	svc.holdTimer = nil
	svc.mu.Unlock()
	diag.Record("stash-hold-resume", nil)
}

func (svc *stashService) scheduleExpiryLocked() {
	svc.timerGen++
	gen := svc.timerGen
	if svc.timer != nil {
		svc.timer.Stop()
		svc.timer = nil
	}
	if len(svc.items) == 0 || svc.editing {
		return
	}
	svc.timer = time.AfterFunc(stashIdleTimeout, func() { svc.expire(gen) })
}

// expire 是空闲计时器到点：没有新复制、没在编辑/发送就把这一摞收掉。
func (svc *stashService) expire(gen uint64) {
	if svc == nil {
		return
	}
	svc.mu.Lock()
	if gen != svc.timerGen || svc.editing || svc.busy || len(svc.items) == 0 {
		svc.mu.Unlock()
		return
	}
	svc.clearLocked()
	svc.mu.Unlock()
	svc.hidePanel()
	svc.syncHotkey()
	svc.pushState()
}

// —— 临时 Ctrl+V 热键 ——

func (svc *stashService) registerPasteHotkey() error {
	if svc.registerHotkey != nil {
		return svc.registerHotkey(svc.handlePasteHotkey)
	}
	return registerGlobalShortcut(stashPasteAccelerator, mygo.GlobalShortcutOptions{
		Description: "截个图 · 一摞粘贴面板",
	}, svc.handlePasteHotkey)
}

func (svc *stashService) unregisterPasteHotkey() {
	if svc.unregisterHotkey != nil {
		svc.unregisterHotkey()
		return
	}
	unregisterGlobalShortcut(stashPasteAccelerator)
}

// syncHotkey 让 Ctrl+V 的注册状态跟着摞是否活着走：只有 2 项以上、没在编辑/发送才占着。
func (svc *stashService) syncHotkey() {
	if svc == nil || svc.shell == nil {
		return
	}
	svc.mu.Lock()
	want := len(svc.items) >= 2 && !svc.editing && !svc.busy && !svc.viewing && !svc.resting
	svc.mu.Unlock()

	svc.hkMu.Lock()
	defer svc.hkMu.Unlock()
	if want == svc.hotkeyOn {
		return
	}
	if want {
		if err := svc.registerPasteHotkey(); err != nil {
			diag.Record("stash-hotkey-failed", map[string]any{"message": err.Error()})
			return
		}
		svc.hotkeyOn = true
		// 预热隐藏窗只在真实热键路径做（单测把 registerHotkey 换成了桩，不去开真窗）。
		if svc.registerHotkey == nil {
			go svc.prewarmWindow()
		}
		return
	}
	svc.unregisterPasteHotkey()
	svc.hotkeyOn = false
}

// prewarmWindow 在摞活着、热键刚挂上时悄悄把隐藏面板窗建好，
// 免得第一次按 Ctrl+V 还要现等 WebView2 起窗。
func (svc *stashService) prewarmWindow() {
	if svc == nil || svc.shell == nil || svc.shell.quitting {
		return
	}
	if svc.window() != nil {
		return
	}
	svc.ensureWindow()
}

func (svc *stashService) handlePasteHotkey() {
	if svc == nil || svc.shell == nil {
		return
	}
	// 面板已经弹着时再按一下 Ctrl+V：不挑了，直接贴最新那一张（同「只贴最新」），
	// 免得在面板上还要找鼠标。粘贴完面板自己收起，这一摞照旧留着。
	svc.mu.Lock()
	panelUp := svc.panelVisible
	ready := len(svc.items) >= 1 && !svc.busy && !svc.opening && !svc.editing && !svc.viewing
	svc.mu.Unlock()
	if panelUp {
		if ready {
			go svc.SendLatest()
		}
		return
	}
	target := scrollForegroundTarget()
	if target.hwnd <= 0 || target.pid <= 0 {
		// 前台是本工具自己的窗口（面板/选区），不抢这个 Ctrl+V。
		return
	}
	svc.mu.Lock()
	if svc.panelVisible || svc.opening || svc.editing || svc.busy || svc.viewing || len(svc.items) < 2 {
		svc.mu.Unlock()
		return
	}
	svc.opening = true
	svc.mu.Unlock()

	// 问输入框要走 UIA，第一次可能偏冷；先只用便宜的窗口矩形（同窗口有上次锚点就用上次的）占位，
	// 最多等 stashAnchorGrace；等不到就先亮面板，UIA 回来再挪到输入框上方。
	go func() {
		started := time.Now()
		anchorCh := make(chan stashAnchor, 1)
		go func() { anchorCh <- svc.queryPanelAnchor(target) }()

		svc.mu.Lock()
		cached := svc.anchor
		sameHwnd := svc.target.hwnd == target.hwnd
		svc.mu.Unlock()
		guess := windowAnchorOf(target.hwnd)
		if sameHwnd && cached.Valid {
			guess = cached
			guess.Source = "cached"
		} else if sameHwnd && cached.Window.Dx() > 0 && guess.Window.Empty() {
			guess.Window = cached.Window
		}

		anchor := guess
		anchorReady := false
		select {
		case anchor = <-anchorCh:
			anchorReady = true
		case <-time.After(stashAnchorGrace):
		}
		waitMs := time.Since(started).Milliseconds()

		svc.mu.Lock()
		svc.opening = false
		if svc.panelVisible || svc.editing || svc.busy || svc.viewing || len(svc.items) < 2 {
			svc.mu.Unlock()
			return
		}
		svc.target = target
		svc.anchor = anchor
		svc.mu.Unlock()
		svc.showPanel()
		diag.Record("stash-panel-open", map[string]any{
			"ms": waitMs, "anchorReady": anchorReady, "source": anchor.Source,
			"valid": anchor.Valid, "graceMs": stashAnchorGrace.Milliseconds(),
		})
		if !anchorReady {
			go func() {
				late := <-anchorCh
				if !late.Valid && late.Window.Dx() <= 0 {
					return
				}
				svc.mu.Lock()
				stillOpen := svc.panelVisible && !svc.editing && !svc.busy && !svc.viewing
				if stillOpen {
					svc.anchor = late
				}
				svc.mu.Unlock()
				if stillOpen {
					svc.relayoutPanel()
				}
				diag.Record("stash-panel-anchor-late", map[string]any{
					"ms": time.Since(started).Milliseconds(), "source": late.Source, "valid": late.Valid,
				})
			}()
		}
	}()
}

// —— 快捷面板 ——

func (svc *stashService) window() *mygo.Window {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.win != nil && svc.win.IsDestroyed() {
		svc.win = nil
	}
	return svc.win
}

func stashPanelHeight(count int) int {
	rows := (count + stashPanelColumns - 1) / stashPanelColumns
	if rows < 1 {
		rows = 1
	}
	if rows > stashPanelRowsShown {
		rows = stashPanelRowsShown
	}
	return stashPanelChrome + rows*stashPanelRowHeight + (rows-1)*stashPanelRowGap
}

func (svc *stashService) ensureWindow() *mygo.Window {
	svc.winMu.Lock()
	defer svc.winMu.Unlock()
	if win := svc.window(); win != nil {
		return win
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             "截个图 · 一摞",
		Width:             stashPanelWidth,
		Height:            stashPanelHeight(2),
		UseContentSize:    true,
		Frameless:         true,
		Transparent:       true,
		DisableShadow:     true,
		Hidden:            true,
		DisableResize:     true,
		DisableMinimize:   true,
		DisableMaximize:   true,
		DisableFullScreen: true,
		AlwaysOnTop:       true,
		SkipTaskbar:       true,
		BackgroundColor:   "#00000000",
		URL:               "/renderer/stash-bar.html",
		Page: mygo.PageOptions{
			PreloadScript: webStashBarPreloadScript,
			DevTools:      mygo.DevToolsEnabled,
		},
	})
	if win == nil {
		return nil
	}
	svc.mu.Lock()
	svc.win = win
	svc.mu.Unlock()
	if page := win.Page(); page != nil {
		page.OnDOMReady(func() { svc.pushState() })
	}
	win.OnClosed(func() {
		svc.mu.Lock()
		if svc.win == win {
			svc.win = nil
		}
		svc.panelVisible = false
		svc.mu.Unlock()
	})
	// 点了面板外面：等焦点真的走了再收起（刚 Show/Focus 那一下不算）。摞本身留着，再按 Ctrl+V 还能叫出来。
	win.OnBlur(func() {
		go func() {
			time.Sleep(90 * time.Millisecond)
			if win.IsDestroyed() {
				return
			}
			svc.mu.Lock()
			visible := svc.panelVisible
			svc.mu.Unlock()
			if visible && !win.IsFocused() {
				svc.hidePanel()
			}
		}()
	})
	return win
}

func (svc *stashService) placePanel(win *mygo.Window, count int) {
	if win == nil || win.IsDestroyed() {
		return
	}
	height := stashPanelHeight(count)
	svc.mu.Lock()
	anchor := svc.anchor
	svc.mu.Unlock()
	bounds := stashPanelBounds(stashPanelWidth, height, anchor, stashDisplaysSnapshot())
	win.SetBounds(bounds)
	diag.Record("stash-panel-place", map[string]any{
		"x": bounds.X, "y": bounds.Y, "width": bounds.Width, "height": bounds.Height,
		"anchorValid": anchor.Valid, "anchorSource": anchor.Source,
		"anchorW": anchor.Rect.Dx(), "anchorH": anchor.Rect.Dy(),
	})
}

func (svc *stashService) relayoutPanel() {
	win := svc.window()
	if win == nil || win.IsDestroyed() {
		return
	}
	svc.mu.Lock()
	count := len(svc.items)
	visible := svc.panelVisible
	svc.mu.Unlock()
	if visible {
		svc.placePanel(win, count)
	}
}

func (svc *stashService) showPanel() {
	if svc == nil || svc.shell == nil || svc.shell.quitting {
		return
	}
	svc.mu.Lock()
	count := len(svc.items)
	if count == 0 || svc.viewing {
		svc.mu.Unlock()
		return
	}
	svc.mu.Unlock()
	win := svc.ensureWindow()
	if win == nil || win.IsDestroyed() {
		return
	}
	svc.mu.Lock()
	svc.panelVisible = true
	svc.mu.Unlock()
	svc.placePanel(win, count)
	win.Show()
	win.Focus()
	actual := win.Bounds()
	diag.Record("stash-panel-show", map[string]any{"x": actual.X, "y": actual.Y, "width": actual.Width, "height": actual.Height})
	svc.pushState()
}

func (svc *stashService) hidePanel() {
	if svc == nil {
		return
	}
	svc.mu.Lock()
	svc.panelVisible = false
	svc.mu.Unlock()
	if win := svc.window(); win != nil && !win.IsDestroyed() {
		win.Hide()
	}
}

// dismissPanelForCapture 截图前把面板收起来，别把它截进冻结底图；摞本身不动。
func (svc *stashService) dismissPanelForCapture() {
	if svc == nil {
		return
	}
	svc.mu.Lock()
	visible := svc.panelVisible
	svc.mu.Unlock()
	if visible {
		svc.hidePanel()
	}
}

func (svc *stashService) restoreTargetFocus() {
	target := svc.currentTarget()
	if target.hwnd <= 0 || target.pid <= 0 || svc.shell == nil {
		return
	}
	helper := svc.shell.clipboard().currentRecorder()
	if helper == nil {
		return
	}
	_, _ = helper.send(map[string]any{"cmd": "focus", "hwnd": target.hwnd, "pid": target.pid})
}

func (svc *stashService) state() stashState {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	out := stashState{Count: len(svc.items), Busy: svc.busy, Items: make([]stashItemView, 0, len(svc.items))}
	for _, item := range svc.items {
		view := stashItemView{ID: item.ID, Kind: item.Kind, Selected: item.Selected}
		switch item.Kind {
		case stashKindText:
			view.Preview = stashTextPreview(item.Text)
		case stashKindImage:
			view.Thumb = item.Thumb
			view.Width, view.Height = item.Width, item.Height
			if view.Thumb == "" {
				view.Preview = "图片"
			}
		case stashKindFiles:
			view.Preview = stashFilesPreview(item.Files)
		}
		if item.Selected {
			out.Selected++
		}
		out.Items = append(out.Items, view)
	}
	return out
}

func (svc *stashService) pushState() {
	win := svc.window()
	if win == nil || win.IsDestroyed() {
		return
	}
	page := win.Page()
	if page == nil {
		return
	}
	_ = stashStateEvent.EmitPage(page, svc.state())
}

func stashTextPreview(value string) string {
	const maxRunes = 120
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) <= maxRunes {
		return value
	}
	runes := []rune(value)
	return string(runes[:maxRunes]) + "…"
}

func stashFilesPreview(files []string) string {
	if len(files) == 0 {
		return "文件"
	}
	names := make([]string, 0, min(len(files), 2))
	for i, path := range files {
		if i >= 2 {
			break
		}
		name := filepath.Base(path)
		if name == "" || name == "." {
			name = path
		}
		names = append(names, name)
	}
	if len(files) == 1 {
		return names[0]
	}
	if len(files) == 2 {
		return strings.Join(names, "、")
	}
	return names[0] + fmt.Sprintf(" 等 %d 个文件", len(files))
}

// —— 缩略图 ——

type stashImageInfo struct {
	Width  int
	Height int
	Thumb  string
}

func inspectStashImage(data []byte) (stashImageInfo, bool) {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return stashImageInfo{}, false
	}
	bounds := img.Bounds()
	if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
		return stashImageInfo{}, false
	}
	return stashImageInfo{Width: bounds.Dx(), Height: bounds.Dy(), Thumb: makeStashThumb(img)}, true
}

func makeStashThumb(img image.Image) string {
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return ""
	}
	scale := math.Min(float64(stashThumbMaxW)/float64(w), float64(stashThumbMaxH)/float64(h))
	if scale > 1 {
		scale = 1
	}
	tw := int(math.Round(float64(w) * scale))
	th := int(math.Round(float64(h) * scale))
	if tw < 1 {
		tw = 1
	}
	if th < 1 {
		th = 1
	}
	if tw > stashThumbMaxW {
		tw = stashThumbMaxW
	}
	if th > stashThumbMaxH {
		th = stashThumbMaxH
	}
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	for y := 0; y < th; y++ {
		sy := bounds.Min.Y + (y*h)/th
		if sy >= bounds.Max.Y {
			sy = bounds.Max.Y - 1
		}
		for x := 0; x < tw; x++ {
			sx := bounds.Min.X + (x*w)/tw
			if sx >= bounds.Max.X {
				sx = bounds.Max.X - 1
			}
			dst.Set(x, y, img.At(sx, sy))
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

// —— 选中的内容怎么粘 ——

type stashPastePlan struct {
	Text    string
	HasText bool
	Images  [][]byte
	Files   []string
	Sent    int
}

func planStashPaste(items []*stashItem) stashPastePlan {
	var plan stashPastePlan
	texts := make([]string, 0)
	for _, item := range items {
		if item == nil {
			continue
		}
		plan.Sent++
		switch item.Kind {
		case stashKindText:
			texts = append(texts, item.Text)
		case stashKindImage:
			plan.Images = append(plan.Images, item.PNG)
		case stashKindFiles:
			plan.Files = append(plan.Files, item.Files...)
		}
	}
	if len(texts) > 0 {
		plan.HasText = true
		plan.Text = strings.Join(texts, "\n")
	}
	return plan
}

func buildStashTextTransfer(text string) transfer.Data {
	return transfer.New(transfer.NewItem(transfer.Bytes(transfer.Text, []byte(text))))
}

// buildStashFileTransfer 单张图片仍按 PNG 位图发布；多张或文件用临时文件列表。
func buildStashFileTransfer(images [][]byte, files []string) (transfer.Data, error) {
	if len(images) == 1 && len(files) == 0 {
		return transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, images[0]))), nil
	}
	paths := make([]string, 0, len(images)+len(files))
	if len(images) > 0 {
		dir, err := clipMultiCopyDir()
		if err != nil {
			return transfer.Data{}, err
		}
		for _, data := range images {
			path, err := writeClipMultiPNG(dir, data)
			if err != nil {
				return transfer.Data{}, err
			}
			paths = append(paths, path)
		}
	}
	paths = append(paths, files...)
	if len(paths) == 0 {
		return transfer.Data{}, errors.New("这一摞没有可粘贴的文件")
	}
	fileData, err := transfer.FileData(paths...)
	if err != nil {
		return transfer.Data{}, err
	}
	return transfer.New(fileData.Items()...), nil
}

type stashPasteStep struct {
	Data  transfer.Data
	Label string
}

func buildStashPasteSteps(plan stashPastePlan) ([]stashPasteStep, error) {
	steps := make([]stashPasteStep, 0, 2)
	if plan.HasText {
		steps = append(steps, stashPasteStep{Data: buildStashTextTransfer(plan.Text), Label: "文字"})
	}
	if len(plan.Images) > 0 || len(plan.Files) > 0 {
		data, err := buildStashFileTransfer(plan.Images, plan.Files)
		if err != nil {
			return nil, err
		}
		label := "文件"
		if len(plan.Images) > 0 && len(plan.Files) == 0 {
			label = "图片"
		}
		steps = append(steps, stashPasteStep{Data: data, Label: label})
	}
	if len(steps) == 0 {
		return nil, errors.New("没有勾选要粘贴的内容")
	}
	return steps, nil
}

// stashItemFromParts 从一条历史的内容负载里挑一个主意图（与 stashItemFromEntries 同一套顺序：文件 > 文字 > 图片）。
func stashItemFromParts(parts []store.ContentPart) (stashItem, bool) {
	var text string
	hasText := false
	var pngBytes []byte
	var files []string
	for _, part := range parts {
		switch part.Format {
		case "files":
			if len(files) == 0 && len(part.Paths) > 0 {
				files = append([]string(nil), part.Paths...)
			}
		case "text":
			if !hasText {
				value := clipboard.DecodeTextBytes(part.Bytes)
				if strings.TrimSpace(value) != "" {
					text = value
					hasText = true
				}
			}
		case "png":
			if len(pngBytes) == 0 && len(part.Bytes) > 0 {
				pngBytes = append([]byte(nil), part.Bytes...)
			}
		}
	}
	if len(files) > 0 {
		return stashItem{Kind: stashKindFiles, Files: files}, true
	}
	if hasText {
		return stashItem{Kind: stashKindText, Text: text}, true
	}
	if len(pngBytes) > 0 {
		return stashItem{Kind: stashKindImage, PNG: pngBytes}, true
	}
	return stashItem{}, false
}

// pastePlanToTarget 把计划里的内容送进目标窗口。纯一种内容一次粘完；图文混选时
// 先粘文字、再粘图片附件。任何一步没粘上都如实报告并保留最后放到剪贴板的内容。
func (svc *stashService) pastePlanToTarget(target clipPasteTarget, plan stashPastePlan) (pasted bool, message string) {
	if svc == nil || svc.shell == nil {
		return false, "没有可用的粘贴通道"
	}
	return pasteStashPlanToTarget(svc.shell, target, plan)
}

// pasteStashPlanToTarget 是一摞面板与剪贴板历史里「整摞粘贴」共用的发送实现。
func pasteStashPlanToTarget(shell *webShell, target clipPasteTarget, plan stashPastePlan) (pasted bool, message string) {
	if shell == nil {
		return false, "没有可用的粘贴通道"
	}
	steps, err := buildStashPasteSteps(plan)
	if err != nil {
		return false, err.Error()
	}
	var helper *clipHelper
	if target.hwnd > 0 && target.pid > 0 {
		helper = shell.clipboard().currentRecorder()
	}
	// 图文混选分两步粘：先文字再图片/文件。每一步发完 Ctrl+V 后，等目标窗口把这一次粘贴读完
	// 再换剪贴板；换早了第一下也会读到下一份（两张图被贴两次变四张）。
	const stepSettle = 260 * time.Millisecond
	delay := 70 * time.Millisecond
	for index, step := range steps {
		if err := clipboardWrite(step.Data); err != nil {
			return false, "没能放到剪贴板：" + err.Error()
		}
		if helper == nil || target.hwnd <= 0 || target.pid <= 0 {
			return false, "已经放到剪贴板，按 Ctrl+V 粘贴"
		}
		time.Sleep(delay)
		reply, err := helper.send(map[string]any{"cmd": "paste", "hwnd": target.hwnd, "pid": target.pid})
		if err != nil || !reply.Pasted {
			if index > 0 {
				return false, "前面的内容已贴上，剩下的已放到剪贴板，按 Ctrl+V 补上"
			}
			return false, "已经放到剪贴板，按 Ctrl+V 粘贴"
		}
		delay = 140 * time.Millisecond
		if index+1 < len(steps) {
			time.Sleep(stepSettle)
		}
	}
	return true, ""
}

func (svc *stashService) currentTarget() clipPasteTarget {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	return svc.target
}

// —— 给桥用的方法 ——

func (svc *stashService) State() stashState { return svc.state() }

func (svc *stashService) Toggle(id int64) stashActionResult {
	svc.mu.Lock()
	found := false
	for _, item := range svc.items {
		if item.ID == id {
			item.Selected = !item.Selected
			found = true
			break
		}
	}
	svc.mu.Unlock()
	if !found {
		return stashActionResult{OK: false, Message: "这一项已经不在这一摞里了"}
	}
	svc.pushState()
	return stashActionResult{OK: true}
}

// Edit 由面板里的文字卡或图片卡「编辑」按钮调用：收起面板，打开对应的编辑窗；
// 文字改完或取消由文字编辑窗回到面板，图片改完由图片编辑窗「存回一摞」。
func (svc *stashService) Edit(id int64) stashActionResult {
	if svc == nil || svc.shell == nil {
		return stashActionResult{OK: false, Message: "编辑窗还没准备好"}
	}
	svc.mu.Lock()
	if svc.editing || svc.busy {
		svc.mu.Unlock()
		return stashActionResult{OK: false, Message: "先把正在编辑或粘贴的事做完"}
	}
	var target *stashItem
	for _, item := range svc.items {
		if item.ID == id {
			target = item
			break
		}
	}
	if target == nil {
		svc.mu.Unlock()
		return stashActionResult{OK: false, Message: "这一项已经不在这一摞里了"}
	}
	kind := target.Kind
	if kind != stashKindImage && kind != stashKindText {
		svc.mu.Unlock()
		return stashActionResult{OK: false, Message: "这一项不能编辑"}
	}
	if kind == stashKindImage && svc.shell.editor != nil {
		svc.mu.Unlock()
		return stashActionResult{OK: false, Message: "编辑窗正在用，先把那一扇关掉"}
	}
	text := target.Text
	anchor := svc.anchor
	svc.editing = true
	svc.timerGen++
	if svc.timer != nil {
		svc.timer.Stop()
		svc.timer = nil
	}
	svc.panelVisible = false
	svc.mu.Unlock()

	panelBounds, panelOK := svc.capturePanelBounds()
	svc.hidePanel()
	svc.syncHotkey()
	var err error
	if kind == stashKindText {
		err = svc.openStashTextEditor(id, text, panelBounds, panelOK, anchor)
	} else {
		err = svc.shell.openStashEditor(id)
	}
	if err != nil {
		svc.finishEditing(id)
		prefix := "编辑窗没能打开："
		if kind == stashKindText {
			prefix = "文字编辑窗没能打开："
		}
		return stashActionResult{OK: false, Message: prefix + err.Error()}
	}
	return stashActionResult{OK: true}
}

// finishEditing 由编辑窗在取消/存回/打开失败之后调用：恢复这一摞的计时并重新弹面板。
func (svc *stashService) finishEditing(id int64) {
	if svc == nil {
		return
	}
	svc.mu.Lock()
	svc.editing = false
	if len(svc.items) > 0 {
		svc.lastCopy = svc.timeNow()
	}
	svc.mu.Unlock()
	svc.scheduleCurrent()
	if svc.count() == 0 {
		svc.syncHotkey()
		svc.pushState()
		return
	}
	svc.syncHotkey()
	svc.showPanel()
}

func (svc *stashService) scheduleCurrent() {
	svc.mu.Lock()
	svc.scheduleExpiryLocked()
	svc.mu.Unlock()
}

// imageSnapshot 给编辑窗取一张图的 PNG 副本。
func (svc *stashService) imageSnapshot(id int64) ([]byte, error) {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	for _, item := range svc.items {
		if item.ID == id {
			if item.Kind != stashKindImage || len(item.PNG) == 0 {
				return nil, errors.New("这一项不是图片")
			}
			return append([]byte(nil), item.PNG...), nil
		}
	}
	return nil, errors.New("这张图已经不在这一摞里了")
}

// replaceImage 把编辑后的图片换回原来那一项，更新缩略图；不新增一项。
func (svc *stashService) replaceImage(id int64, img *image.NRGBA) error {
	if img == nil {
		return errors.New("编辑结果为空")
	}
	var buf bytes.Buffer
	if err := encodePNG(&buf, img); err != nil {
		return err
	}
	data := buf.Bytes()
	info, ok := inspectStashImage(data)
	if !ok {
		return errors.New("编辑后的图片读不出来")
	}
	svc.mu.Lock()
	var target *stashItem
	for _, item := range svc.items {
		if item.ID == id && item.Kind == stashKindImage {
			target = item
			break
		}
	}
	if target == nil {
		svc.mu.Unlock()
		return errors.New("这张图已经不在这一摞里了")
	}
	svc.bytes -= target.sizeBytes()
	target.PNG = append([]byte(nil), data...)
	target.Width, target.Height, target.Thumb = info.Width, info.Height, info.Thumb
	target.Key = stashKeyOfPNG(data)
	target.Asset = stashAssetOfPNG(data)
	svc.bytes += target.sizeBytes()
	svc.mu.Unlock()
	svc.recordStashEdited(stashKindImage, "", data)
	svc.syncStashRecord()
	svc.pushState()
	return nil
}

func (svc *stashService) Send() stashSendResult { return svc.sendChosen(false) }

// activate 把历史里的一条摞记录恢复成当前一摞：清掉内存里现有的摞（旧记录保留），
// 按顺序装回这些项、全勾、重新计时并注册 Ctrl+V，复用原摞记录行。
func (svc *stashService) activate(items []*stashItem, recordID int64) error {
	if svc == nil {
		return errors.New("一摞还没准备好")
	}
	if len(items) == 0 {
		return errors.New("这一摞没有能激活的内容")
	}
	svc.mu.Lock()
	if svc.busy || svc.editing || svc.viewing {
		svc.mu.Unlock()
		return errors.New("先把正在粘贴或编辑的事做完")
	}
	svc.clearLocked()
	loaded := 0
	for _, item := range items {
		if item == nil {
			continue
		}
		if len(svc.items) >= stashMaxItems || svc.bytes+item.sizeBytes() > stashMaxBytes {
			break
		}
		svc.nextID++
		item.ID = svc.nextID
		item.Selected = true
		svc.items = append(svc.items, item)
		svc.bytes += item.sizeBytes()
		loaded++
	}
	if loaded < 2 {
		svc.clearLocked()
		svc.mu.Unlock()
		return errors.New("这一摞剩下的内容不够两项，激活不了")
	}
	svc.lastCopy = svc.timeNow()
	svc.recordID = recordID
	svc.scheduleExpiryLocked()
	svc.mu.Unlock()
	svc.syncStashRecord()
	svc.syncHotkey()
	svc.pushState()
	return nil
}

// SendLatest 是「只贴最新这条」：不理会勾选，把最后一项送出去；这一摞留着，再按 Ctrl+V 还能叫出面板。
func (svc *stashService) SendLatest() stashSendResult { return svc.sendChosen(true) }

func (svc *stashService) sendChosen(latest bool) stashSendResult {
	svc.mu.Lock()
	if svc.busy {
		svc.mu.Unlock()
		return stashSendResult{OK: false, Message: "正在粘贴，稍等一下"}
	}
	if len(svc.items) == 0 {
		svc.mu.Unlock()
		return stashSendResult{OK: false, Message: "这一摞是空的"}
	}
	chosen := make([]*stashItem, 0, len(svc.items))
	if latest {
		chosen = append(chosen, svc.items[len(svc.items)-1])
	} else {
		for _, item := range svc.items {
			if item.Selected {
				chosen = append(chosen, item)
			}
		}
	}
	if len(chosen) == 0 {
		svc.mu.Unlock()
		return stashSendResult{OK: false, Message: "先勾选要粘贴的内容"}
	}
	plan := planStashPaste(chosen)
	target := svc.target
	svc.busy = true
	svc.timerGen++
	if svc.timer != nil {
		svc.timer.Stop()
		svc.timer = nil
	}
	svc.mu.Unlock()

	// 先把临时 Ctrl+V 热键注销，再让 helper 送 Ctrl+V，免得自己接住自己。
	svc.syncHotkey()
	svc.hidePanel()
	svc.pushState()

	pasted, message := svc.pastePlanToTarget(target, plan)

	// 粘贴完这一摞还留着：再按 Ctrl+V 应该还能叫出面板（粘贴剩下的或再来一次），
	// 只有点「清空」、隔 30 秒又复制新内容另起，或 3 分钟没动静才收掉。
	svc.mu.Lock()
	svc.busy = false
	if len(svc.items) > 0 {
		svc.lastCopy = svc.timeNow()
		svc.scheduleExpiryLocked()
	}
	svc.mu.Unlock()
	svc.syncHotkey()
	svc.pushState()
	if !pasted && message != "" && svc.shell != nil {
		svc.shell.setStatus(message, false)
	}
	result := stashSendResult{OK: true, Pasted: pasted, Count: 0, Sent: plan.Sent, Message: message}
	if !pasted {
		result.OK = false
	}
	return result
}

// Cancel 只是收起面板，这一摞还留着，再按 Ctrl+V 还能叫出来。
func (svc *stashService) Cancel() stashActionResult {
	if svc == nil {
		return stashActionResult{OK: true}
	}
	svc.hidePanel()
	svc.restoreTargetFocus()
	return stashActionResult{OK: true}
}

func (svc *stashService) Clear() stashSendResult {
	svc.recordMu.Lock()
	svc.mu.Lock()
	if svc.busy {
		svc.mu.Unlock()
		svc.recordMu.Unlock()
		return stashSendResult{OK: false, Message: "正在粘贴，稍等一下"}
	}
	if len(svc.items) == 0 {
		svc.mu.Unlock()
		svc.recordMu.Unlock()
		return stashSendResult{OK: true, Count: 0}
	}
	old := svc.recordID
	svc.clearLocked()
	svc.editing = false
	svc.mu.Unlock()
	// 用户主动清空：连历史里这条摞记录一起删（单条历史不动）；过期只收面板、记录留着。
	svc.deleteStashRecordLocked(old)
	svc.recordMu.Unlock()
	svc.hidePanel()
	svc.syncHotkey()
	svc.pushState()
	return stashSendResult{OK: true, Count: 0}
}

// RestForClipboardCopy：剪贴板历史里点了「复制」之后，把 Ctrl+V 先还给系统，
// 别让还在的一摞把它截成弹面板；摞里的内容不删，下一次新的复制或摞被清掉时恢复。
func (svc *stashService) RestForClipboardCopy() {
	if svc == nil {
		return
	}
	svc.mu.Lock()
	if svc.resting || len(svc.items) < 2 {
		svc.mu.Unlock()
		return
	}
	svc.resting = true
	count := len(svc.items)
	svc.mu.Unlock()
	svc.syncHotkey()
	diag.Record("stash-rest", map[string]any{"count": count})
}

// HoldOff 是面板上的「先别攒了」：清掉当前这一摞、把 Ctrl+V 还回去，
// 并暂停攒摞；安静 stashHoldQuiet 没再复制才自动恢复。
func (svc *stashService) HoldOff() stashActionResult {
	if svc == nil {
		return stashActionResult{OK: false, Message: "一摞还没准备好"}
	}
	svc.recordMu.Lock()
	svc.mu.Lock()
	if svc.busy {
		svc.mu.Unlock()
		svc.recordMu.Unlock()
		return stashActionResult{OK: false, Message: "正在粘贴，稍等一下"}
	}
	old := svc.recordID
	svc.clearLocked()
	svc.editing = false
	svc.holdOff = true
	svc.scheduleHoldResumeLocked()
	svc.mu.Unlock()
	// 同清空：这一摞不要了，连历史里这条摞记录一起删（单条历史不动）。
	svc.deleteStashRecordLocked(old)
	svc.recordMu.Unlock()
	svc.hidePanel()
	svc.syncHotkey()
	svc.pushState()
	diag.Record("stash-hold-off", nil)
	return stashActionResult{OK: true}
}
