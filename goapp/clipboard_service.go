package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/transfer"

	"goapp/internal/clipboard"
	"goapp/internal/settings"
	"goapp/internal/store"
)

// 剪贴板历史窗的桥服务：页面只调 clipboard.*，这里把动作落到 store 与设置上。
// 采集走常驻的 clipboard-helper 监听，phase 随开关、暂停与断线变化；
// 落库、列表、面板、复制等动作都是真的。

const (
	clipPanelSource = "便签墙"

	clipThumbMaxBytes    = 64 << 20
	clipThumbMaxEdge     = 480
	clipThumbMaxPixels   = 2_000_000
	clipPreviewMaxEdge   = 1600
	clipPreviewMaxPixels = 6_000_000
	clipFullMaxBytes     = 256 << 20
	clipGIFMaxBytes      = 64 << 20
	clipPanelImageMax    = 32 << 20
)

// clipRow 是页面用的历史行，字段与旧 parseRow 一一对应。
type clipRow struct {
	ID         int64    `json:"id"`
	Kind       string   `json:"kind"`
	Source     string   `json:"source"`
	SourcePath string   `json:"sourcePath"`
	Text       string   `json:"text"`
	Preview    string   `json:"preview"`
	Files      []string `json:"files"`
	Width      int64    `json:"width"`
	Height     int64    `json:"height"`
	ThumbHash  *string  `json:"thumbHash"`
	BackupHash *string  `json:"backupHash"`
	Note       string   `json:"note"`
	Favorite   bool     `json:"favorite"`
	Pinned     bool     `json:"pinned"`
	Locked     bool     `json:"locked"`
	PanelOrder int64    `json:"panelOrder"`
	CreatedAt  int64    `json:"createdAt"`
	LastUsedAt int64    `json:"lastUsedAt"`
	AssetHash  *string  `json:"assetHash"`
	Tags       []string `json:"tags"`
	// 下面三个是页面侧的派生信息，旧版在 clip:get / clip:list 上补。
	Animation    bool     `json:"animation,omitempty"`
	MissingFiles []string `json:"missingFiles,omitempty"`
	UsingBackup  bool     `json:"usingBackup,omitempty"`
	// 这条历史属于哪一摞（最近的一摞）、排第几；不在摞里就省略。
	StashID    int64 `json:"stashId,omitempty"`
	StashPos   int   `json:"stashPos,omitempty"`
	StashCount int   `json:"stashCount,omitempty"`
	// 这条收藏挂的自定义收藏分组；没收藏或没挂组就省略（默认分组不自带行）。
	FavGroups []clipFavoriteRef `json:"favGroups,omitempty"`
}

// clipStashMember 是一摞里的成员（对应一条历史）；HistoryID 为 0 表示历史里已被删除。
type clipStashMember struct {
	Kind      string   `json:"kind"`
	Preview   string   `json:"preview,omitempty"`
	Text      string   `json:"text,omitempty"`
	Files     []string `json:"files,omitempty"`
	HistoryID int64    `json:"historyId,omitempty"`
	Deleted   bool     `json:"deleted,omitempty"`
	ThumbHash string   `json:"thumbHash,omitempty"`
	Width     int64    `json:"width,omitempty"`
	Height    int64    `json:"height,omitempty"`
}

// clipStashGroup 是「一摞」分类里的一行。
type clipStashGroup struct {
	ID        int64             `json:"id"`
	CreatedAt int64             `json:"createdAt"`
	UpdatedAt int64             `json:"updatedAt"`
	Summary   string            `json:"summary"`
	Count     int               `json:"count"`
	Missing   int               `json:"missing,omitempty"`
	Members   []clipStashMember `json:"members"`
}

type clipListResult struct {
	Rows     []clipRow        `json:"rows"`
	Stashes  []clipStashGroup `json:"stashes,omitempty"`
	Total    int64            `json:"total"`
	Page     int              `json:"page"`
	PageSize int              `json:"pageSize"`
	Pages    int              `json:"pages"`
	Offset   int              `json:"offset"`
}

type clipSettings struct {
	Enabled         bool     `json:"enabled"`
	Paused          bool     `json:"paused"`
	Hotkey          string   `json:"hotkey"`
	WallHotkey      string   `json:"wallHotkey"`
	PauseFullscreen bool     `json:"pauseFullscreen"`
	StashEnabled    bool     `json:"stashEnabled"`
	RetentionDays   int      `json:"retentionDays"`
	MaxHistoryItems int      `json:"maxHistoryItems"`
	MaxStorageBytes int64    `json:"maxStorageBytes"`
	ExcludedApps    []string `json:"excludedApps"`
}

type clipState struct {
	Clipboard       clipSettings `json:"clipboard"`
	Phase           string       `json:"phase"`
	Listening       bool         `json:"listening"`
	Ready           bool         `json:"ready"`
	HistoryRevision int64        `json:"historyRevision"`
	Resume          *clipResume  `json:"resume,omitempty"`
}

// clipResume 是窗口回收后只交给下一扇窗的轻量恢复位置，不含正文或搜索。
type clipResume struct {
	Tab        string  `json:"tab"`
	Page       int64   `json:"page"`
	ScrollTop  float64 `json:"scrollTop"`
	SelectedID *int64  `json:"selectedId"`
}

const (
	clipResumeMaxPage      = 1_000_000
	clipResumeMaxScrollTop = 1e9
	clipResumeMaxSelected  = int64(1<<53 - 1)
)

type clipStats struct {
	History           int64            `json:"history"`
	Contents          int64            `json:"contents"`
	Blobs             int64            `json:"blobs"`
	DBBytes           int64            `json:"dbBytes"`
	Groups            int64            `json:"groups"`
	Pins              int              `json:"pins"`
	ByKind            map[string]int64 `json:"byKind,omitempty"`
	EarliestCreatedAt int64            `json:"earliestCreatedAt,omitempty"`
}

type clipSource struct {
	Source string `json:"source"`
	Count  int64  `json:"count"`
}

type clipGroup struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Revision  int64  `json:"revision"`
	UpdatedAt int64  `json:"updatedAt"`
}

type clipAnimation struct {
	Bytes  []byte `json:"bytes"`
	Mime   string `json:"mime"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type clipExport struct {
	File    *string `json:"file"`
	Count   int     `json:"count"`
	Skipped []int64 `json:"skipped"`
}

type clipPanelList struct {
	Max  int       `json:"max"`
	Rows []clipRow `json:"rows"`
}

type clipPanelChange struct {
	Row       *clipRow    `json:"row"`
	Changed   bool        `json:"changed"`
	Duplicate bool        `json:"duplicate,omitempty"`
	Exported  *clipExport `json:"exported"`
}

type clipLayoutResult struct {
	Rows     []clipRow   `json:"rows"`
	Exported *clipExport `json:"exported"`
}

type clipCleanupResult struct {
	Removed    int     `json:"removed"`
	IDs        []int64 `json:"ids"`
	Count      int     `json:"count"`
	Orphans    int     `json:"orphans"`
	Bytes      int64   `json:"bytes"`
	FreedBytes int64   `json:"freedBytes"`
}

type clipCopyResult struct {
	OK            bool   `json:"ok"`
	Copied        bool   `json:"copied"`
	Pasted        bool   `json:"pasted"`
	Message       string `json:"message,omitempty"`
	Texts         int    `json:"texts,omitempty"`
	Images        int    `json:"images,omitempty"`
	Files         int    `json:"files,omitempty"`
	ImagesAsFiles bool   `json:"imagesAsFiles,omitempty"`
	Folder        string `json:"folder,omitempty"`
	AsImage       bool   `json:"asImage,omitempty"`
	AsGif         bool   `json:"asGif,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

type clipOK struct {
	OK bool `json:"ok"`
}

type clipAck struct {
	Applied bool   `json:"applied"`
	Action  string `json:"action,omitempty"`
}

// clipboardService 持有懒打开的库、当前窗口 token 与历史修订号。
type clipboardService struct {
	shell *webShell

	mu       sync.Mutex
	root     string
	store    *store.Store
	storeErr error
	token    string
	win      *clipboardWindow
	revision int64

	// 监听子进程与相位（见 cliprec.go）。
	recMu      sync.Mutex
	rec        *clipHelper
	phaseMu    sync.Mutex
	phase      string
	listening  bool
	phaseError string

	// pendingResume 只在定时回收成功销毁上一扇窗后交给下一扇，不落盘。
	pendingResume *clipResume

	// ownCopies 记着本工具刚从历史里写进剪贴板的内容键（值=过期毫秒）。
	// 监听进程会把这次写入当剪贴板事件回传，认出来就跳过，免得把
	// last_used_at 刷成现在、条目又跳回最上面。
	ownMu     sync.Mutex
	ownCopies map[string]int64
}

// activeClipboardService 是产品壳里唯一的服务实例；测试直接构造自己的服务。
var activeClipboardService *clipboardService

func newClipboardService(shell *webShell) *clipboardService {
	svc := &clipboardService{shell: shell}
	activeClipboardService = svc
	return svc
}

// clipboard 返回这个壳对应的剪贴板服务；没建过就建一个。
func (s *webShell) clipboard() *clipboardService {
	if activeClipboardService != nil && activeClipboardService.shell == s {
		return activeClipboardService
	}
	return newClipboardService(s)
}

// clipboardStoreDir 返回剪贴板历史的当前存放目录。
// 日用版可在设置里把它改到别处；预览配置仍用隔离目录，不碰日用那份真实剪贴板数据。
func (s *webShell) clipboardStoreDir() (string, error) {
	if s.profile != nil && s.profile.file != "" && !isolateProfile {
		if custom := strings.TrimSpace(s.profile.state.Clipboard.HistoryDir); custom != "" {
			return custom, nil
		}
	}
	return s.defaultClipboardStoreDir()
}

// defaultClipboardStoreDir 是没改过位置时的默认历史目录。
func (s *webShell) defaultClipboardStoreDir() (string, error) {
	if s.profile != nil && s.profile.file != "" {
		return filepath.Join(filepath.Dir(s.profile.file), "clipboard"), nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("配置目录不可用：%w", err)
	}
	return filepath.Join(dir, previewProfileDir, "clipboard"), nil
}

func (svc *clipboardService) storeRoot() (string, error) {
	if svc.root != "" {
		return svc.root, nil
	}
	if svc.shell == nil {
		return "", errors.New("剪贴板目录不可用")
	}
	return svc.shell.clipboardStoreDir()
}

func (svc *clipboardService) db() (*store.Store, error) {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.store != nil {
		return svc.store, nil
	}
	if svc.storeErr != nil {
		return nil, svc.storeErr
	}
	root, err := svc.storeRoot()
	if err != nil {
		svc.storeErr = err
		return nil, err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		svc.storeErr = err
		return nil, fmt.Errorf("创建剪贴板目录失败：%w", err)
	}
	st, err := store.Open(context.Background(), root)
	if err != nil {
		svc.storeErr = err
		return nil, err
	}
	svc.store = st
	return st, nil
}

func (svc *clipboardService) resetToken() string {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	svc.token = newLeaseToken()
	return svc.token
}

func (svc *clipboardService) currentToken() string {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	return svc.token
}

// authorize 核对窗口 token。strict 为真时，没带 token 也拒绝；为假时只拦
// 带了但不匹配的 token（给初次打开时的 state 留一条路）。
func (svc *clipboardService) authorize(payload map[string]any, strict bool) error {
	want := svc.currentToken()
	if want == "" {
		return nil
	}
	got, _ := payload["token"].(string)
	if got == want {
		return nil
	}
	if strict || got != "" {
		return errors.New("剪贴板窗口已失效")
	}
	return nil
}

func (svc *clipboardService) bumpRevision() {
	svc.mu.Lock()
	svc.revision++
	svc.mu.Unlock()
}

func (svc *clipboardService) revisionValue() int64 {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	return svc.revision
}

func (svc *clipboardService) setWindow(win *clipboardWindow) {
	var handed *clipResume
	svc.mu.Lock()
	svc.win = win
	if win != nil {
		handed = svc.pendingResume
		svc.pendingResume = nil
	}
	svc.mu.Unlock()
	if win != nil {
		win.mu.Lock()
		win.resume = handed
		win.mu.Unlock()
	}
}

// handoffResume 只在轮到当前窗口被定时回收时才把恢复位置留给下一扇。
func (svc *clipboardService) handoffResume(cw *clipboardWindow, resume *clipResume) {
	if cw == nil {
		return
	}
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.win != nil && svc.win != cw {
		return
	}
	if svc.win == cw && svc.token != cw.token {
		return
	}
	svc.pendingResume = cloneClipResume(resume)
}

func cloneClipResume(resume *clipResume) *clipResume {
	if resume == nil {
		return nil
	}
	out := *resume
	if resume.SelectedID != nil {
		id := *resume.SelectedID
		out.SelectedID = &id
	}
	return &out
}

// resumeForState 只有严格匹配当前窗口 token 的 State 才能拿到恢复位置。
func (svc *clipboardService) resumeForState(payload map[string]any) *clipResume {
	want := svc.currentToken()
	if want == "" {
		return nil
	}
	got, _ := payload["token"].(string)
	if got != want {
		return nil
	}
	win := svc.window()
	if win == nil {
		return nil
	}
	win.mu.Lock()
	defer win.mu.Unlock()
	if win.disposed || win.api == nil || win.token != want {
		return nil
	}
	return cloneClipResume(win.resume)
}

// clearWindow 只在当前窗口还是 win 时清空，避免旧窗口的关闭回调清掉新窗。
func (svc *clipboardService) clearWindow(win *clipboardWindow) {
	svc.mu.Lock()
	if svc.win == win {
		svc.win = nil
		// 空 token 供无窗口的内部调用使用，已关闭页面的凭证必须另行作废。
		if svc.token == win.token {
			svc.token = newLeaseToken()
		}
	}
	svc.mu.Unlock()
}

func (svc *clipboardService) window() *clipboardWindow {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	return svc.win
}

// state 组装页面要的完整状态；phase 取自采集服务的实时相位。
func (svc *clipboardService) state() clipState {
	ready := false
	if win := svc.window(); win != nil {
		ready = win.isReady()
	}
	svc.phaseMu.Lock()
	phase, listening := svc.phase, svc.listening
	svc.phaseMu.Unlock()
	if phase == "" {
		phase = "stopped"
	}
	return clipState{
		Clipboard:       clipSettingsOf(svc.clipboardSettings()),
		Phase:           phase,
		Listening:       listening,
		Ready:           ready,
		HistoryRevision: svc.revisionValue(),
	}
}

func (svc *clipboardService) emitState() {
	win := svc.window()
	if win == nil {
		return
	}
	win.pushState()
}

func (svc *clipboardService) clipboardSettings() settings.Clipboard {
	if svc.shell != nil && svc.shell.profile != nil {
		return svc.shell.profile.state.Clipboard
	}
	return settings.Defaults().Clipboard
}

func (svc *clipboardService) hideWindow() error {
	win := svc.window()
	if win == nil {
		return errors.New("剪贴板窗口已关闭")
	}
	return win.hide()
}

func clipSettingsOf(c settings.Clipboard) clipSettings {
	apps := c.ExcludedApps
	if apps == nil {
		apps = []string{}
	}
	return clipSettings{
		Enabled:         c.Enabled,
		Paused:          c.Paused,
		Hotkey:          c.Hotkey,
		WallHotkey:      c.WallHotkey,
		PauseFullscreen: c.PauseFullscreen,
		StashEnabled:    c.StashEnabled,
		RetentionDays:   c.RetentionDays,
		MaxHistoryItems: c.MaxHistoryItems,
		MaxStorageBytes: c.MaxStorageBytes,
		ExcludedApps:    append([]string(nil), apps...),
	}
}

// —— 负载解析 ——

func clipInt64(value any) (int64, bool) {
	switch v := value.(type) {
	case float64:
		if v != math.Trunc(v) || v < math.MinInt64 || v > math.MaxInt64 {
			return 0, false
		}
		return int64(v), true
	case int:
		return int64(v), true
	case int64:
		return v, true
	case json.Number:
		n, err := v.Int64()
		return n, err == nil
	default:
		return 0, false
	}
}

func clipString(value any) (string, bool) {
	text, ok := value.(string)
	return text, ok
}

func clipBool(value any) (bool, bool) {
	b, ok := value.(bool)
	return b, ok
}

func clipStringSlice(value any) ([]string, bool) {
	switch v := value.(type) {
	case []string:
		return append([]string(nil), v...), true
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			text, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, text)
		}
		return out, true
	default:
		return nil, false
	}
}

func clipIDPayload(payload map[string]any, key string) (int64, error) {
	id, ok := clipInt64(payload[key])
	if !ok || id <= 0 {
		return 0, errors.New("记录标识无效")
	}
	return id, nil
}

func clipBoolPayload(payload map[string]any, key string) (bool, error) {
	value, ok := clipBool(payload[key])
	if !ok {
		return false, errors.New("参数无效")
	}
	return value, nil
}

func clipStringPayload(payload map[string]any, key string) (string, error) {
	value, ok := clipString(payload[key])
	if !ok {
		return "", errors.New("参数无效")
	}
	return value, nil
}

func clipBytesPayload(payload map[string]any, key string) ([]byte, error) {
	switch v := payload[key].(type) {
	case string:
		data, err := base64.StdEncoding.DecodeString(v)
		if err != nil {
			return nil, errors.New("图片编码无效")
		}
		return data, nil
	case []byte:
		return append([]byte(nil), v...), nil
	default:
		return nil, errors.New("图片无效")
	}
}

var clipReleaseKeepReasons = map[string]bool{
	"search": true, "filter": true, "picked": true, "editing": true,
	"busy": true, "transition": true, "invalid": true,
}

func clipFiniteNumber(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func clipResumePayload(payload map[string]any) (*clipResume, error) {
	raw, exists := payload["resume"]
	if !exists {
		return nil, nil
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, errors.New("恢复位置无效")
	}
	for key := range obj {
		switch key {
		case "tab", "page", "scrollTop", "selectedId":
		default:
			return nil, errors.New("恢复位置无效")
		}
	}
	tab, ok := clipString(obj["tab"])
	if !ok || (tab != "history" && tab != "favorite" && tab != "groups" && tab != "panel" && tab != "stash") {
		return nil, errors.New("恢复位置无效")
	}
	page, ok := clipInt64(obj["page"])
	if !ok || page <= 0 || page > clipResumeMaxPage {
		return nil, errors.New("恢复位置无效")
	}
	scrollTop, ok := clipFiniteNumber(obj["scrollTop"])
	if !ok || math.IsNaN(scrollTop) || math.IsInf(scrollTop, 0) || scrollTop < 0 || scrollTop > clipResumeMaxScrollTop {
		return nil, errors.New("恢复位置无效")
	}
	selectedRaw, hasSelected := obj["selectedId"]
	if !hasSelected {
		return nil, errors.New("恢复位置无效")
	}
	var selected *int64
	if selectedRaw != nil {
		id, ok := clipInt64(selectedRaw)
		if !ok || id <= 0 || id > clipResumeMaxSelected {
			return nil, errors.New("恢复位置无效")
		}
		selected = &id
	}
	return &clipResume{Tab: tab, Page: page, ScrollTop: scrollTop, SelectedID: selected}, nil
}

// —— 行读取 ——

const clipHistoryColumns = `SELECT h.id, h.content_key, h.kind, h.asset_hash, h.source, h.source_path,
h.text, h.preview, h.files, h.width, h.height, h.thumb_hash, h.backup_hash, h.panel_order,
h.note, h.favorite, h.pinned, h.locked, h.created_at, h.last_used_at,
(SELECT json_group_array(t.name) FROM history_tags ht JOIN tags t ON t.id = ht.tag_id WHERE ht.history_id = h.id) AS tags
FROM history h WHERE h.id = ?`

func parseClipFiles(value string) []string {
	if value == "" {
		return []string{}
	}
	var list []string
	if err := json.Unmarshal([]byte(value), &list); err != nil {
		return []string{}
	}
	if list == nil {
		return []string{}
	}
	return list
}

// queryRow 直接读一行历史。store 没有暴露按 id 的只读接口，这里沿用同一套列。
func (svc *clipboardService) queryRow(ctx context.Context, id int64) (*store.HistoryRow, error) {
	st, err := svc.db()
	if err != nil {
		return nil, err
	}
	var (
		row                                        store.HistoryRow
		contentKey, kind, source, sourcePath, text string
		preview, files, note, thumb, backup        string
		asset                                      sql.NullString
		tags                                       sql.NullString
		favorite, pinned, locked                   int
	)
	err = st.DB().QueryRowContext(ctx, clipHistoryColumns, id).Scan(
		&row.ID, &contentKey, &kind, &asset, &source, &sourcePath, &text, &preview, &files,
		&row.Width, &row.Height, &thumb, &backup, &row.PanelOrder, &note, &favorite, &pinned, &locked,
		&row.CreatedAt, &row.LastUsedAt, &tags)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取历史失败：%w", err)
	}
	row.Kind = kind
	row.ContentKey = contentKey
	row.Source = source
	row.SourcePath = sourcePath
	row.Text = text
	row.Preview = preview
	row.Files = parseClipFiles(files)
	row.Note = note
	row.Favorite = favorite == 1
	row.Pinned = pinned == 1
	row.Locked = locked == 1
	row.Tags = []string{}
	if thumb != "" {
		value := thumb
		row.ThumbHash = &value
	}
	if backup != "" {
		value := backup
		row.BackupHash = &value
	}
	if asset.Valid && asset.String != "" {
		value := asset.String
		row.AssetHash = &value
	}
	if tags.Valid && tags.String != "" {
		if err := json.Unmarshal([]byte(tags.String), &row.Tags); err != nil {
			return nil, fmt.Errorf("解析标签失败：%w", err)
		}
	}
	return &row, nil
}

func clipRowOf(row *store.HistoryRow) clipRow {
	out := clipRow{
		ID: row.ID, Kind: row.Kind, Source: row.Source, SourcePath: row.SourcePath,
		Text: row.Text, Preview: row.Preview, Width: row.Width, Height: row.Height,
		ThumbHash: row.ThumbHash, BackupHash: row.BackupHash, AssetHash: row.AssetHash,
		Note: row.Note, Favorite: row.Favorite, Pinned: row.Pinned, Locked: row.Locked,
		PanelOrder: row.PanelOrder, CreatedAt: row.CreatedAt, LastUsedAt: row.LastUsedAt,
		Files: []string{}, Tags: []string{},
	}
	if row.Files != nil {
		out.Files = append([]string(nil), row.Files...)
	}
	if row.Tags != nil {
		out.Tags = append([]string(nil), row.Tags...)
	}
	return out
}

// decorateRow 补页面要的三样派生信息：GIF 标记、失效文件、是否用副本。
func (svc *clipboardService) decorateRow(row *clipRow) {
	if _, ok := clipboard.GifFileOf(row.Files); ok {
		row.Animation = true
	}
	if len(row.Files) == 0 {
		return
	}
	missing := make([]string, 0)
	for _, file := range row.Files {
		info, err := os.Stat(file)
		if err != nil || !info.Mode().IsRegular() {
			missing = append(missing, file)
		}
	}
	if len(missing) > 0 {
		row.MissingFiles = missing
		row.UsingBackup = row.BackupHash != nil && *row.BackupHash != ""
	}
}

func (svc *clipboardService) getRow(ctx context.Context, id int64) (*clipRow, error) {
	row, err := svc.queryRow(ctx, id)
	if err != nil || row == nil {
		return nil, err
	}
	out := clipRowOf(row)
	svc.decorateRow(&out)
	if out.Favorite {
		if groups := svc.favoriteGroupsForRows(ctx, []int64{id}); len(groups[id]) > 0 {
			out.FavGroups = groups[id]
		}
	}
	return &out, nil
}

// —— 状态与列表 ——

func (svc *clipboardService) State(payload map[string]any) (clipState, error) {
	if err := svc.authorize(payload, false); err != nil {
		return clipState{}, err
	}
	state := svc.state()
	state.Resume = svc.resumeForState(payload)
	return state, nil
}

func (svc *clipboardService) List(payload map[string]any) (clipListResult, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipListResult{}, err
	}
	st, err := svc.db()
	if err != nil {
		return clipListResult{}, err
	}
	query, _ := clipString(payload["query"])
	kind, _ := clipString(payload["kind"])
	source, _ := clipString(payload["source"])
	tag, _ := clipString(payload["tag"])
	favorite, _ := clipBool(payload["favorite"])
	// 收藏分组：0/缺省 = 全部，-1 = 默认分组，正数 = 某个自定义分组。
	var favoriteGroup int64
	if raw, ok := payload["group"]; ok && raw != nil {
		value, valid := clipInt64(raw)
		if !valid {
			return clipListResult{}, errors.New("收藏分组筛选无效")
		}
		favoriteGroup = value
	}
	page, _ := clipInt64(payload["page"])
	pageSize, _ := clipInt64(payload["pageSize"])
	// 「一摞」分类不是历史单条，改查摞记录；开关关着就当作没有。
	if kind == "stash" {
		if !svc.clipboardSettings().StashEnabled {
			return clipListResult{Rows: []clipRow{}, Stashes: []clipStashGroup{}, Page: 1, PageSize: 50, Pages: 1}, nil
		}
		return svc.listStashes(context.Background(), query, int(page), int(pageSize))
	}
	result, err := st.ListTextHistory(context.Background(), store.ListFilter{
		Query: query, Kind: kind, Source: source, Tag: tag, Favorite: favorite, FavoriteGroup: favoriteGroup,
		Page: int(page), PageSize: int(pageSize),
	})
	if err != nil {
		return clipListResult{}, err
	}
	// 一摞关着、或这一页本来就空，不用扫库建索引。
	stashOn := svc.clipboardSettings().StashEnabled
	var index store.StashIndex
	if stashOn && len(result.Rows) > 0 {
		index, _ = st.StashIndex(context.Background())
	}
	rows := make([]clipRow, 0, len(result.Rows))
	rowIDs := make([]int64, 0, len(result.Rows))
	for i := range result.Rows {
		row := clipRowOf(&result.Rows[i])
		if _, ok := clipboard.GifFileOf(row.Files); ok {
			row.Animation = true
		}
		if stashOn {
			asset := ""
			if result.Rows[i].AssetHash != nil {
				asset = *result.Rows[i].AssetHash
			}
			if ref, ok := index.Lookup(result.Rows[i].ContentKey, asset); ok {
				row.StashID, row.StashPos, row.StashCount = ref.GroupID, ref.Pos, ref.Count
			}
		}
		if row.Favorite {
			rowIDs = append(rowIDs, row.ID)
		}
		rows = append(rows, row)
	}
	if len(rowIDs) > 0 {
		groupsByRow := svc.favoriteGroupsForRows(context.Background(), rowIDs)
		for i := range rows {
			if refs := groupsByRow[rows[i].ID]; len(refs) > 0 {
				rows[i].FavGroups = refs
			}
		}
	}
	return clipListResult{
		Rows: rows, Total: result.Total, Page: result.Page,
		PageSize: result.PageSize, Pages: result.Pages, Offset: result.Offset,
	}, nil
}

// listStashes 列出摞记录：成员补上对应历史行的信息，找不到历史行的标成已删除。
func (svc *clipboardService) listStashes(ctx context.Context, query string, page, pageSize int) (clipListResult, error) {
	st, err := svc.db()
	if err != nil {
		return clipListResult{}, err
	}
	res, err := st.ListStashGroups(ctx, store.StashListFilter{Query: query, Page: page, PageSize: pageSize})
	if err != nil {
		return clipListResult{}, err
	}
	groups := make([]clipStashGroup, 0, len(res.Rows))
	for _, g := range res.Rows {
		view := clipStashGroup{ID: g.ID, CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt, Summary: g.Summary, Count: len(g.Members), Members: make([]clipStashMember, 0, len(g.Members))}
		// 每个组整批查一次历史行（按组有界），语义同逐项：先指纹后内容键，缺失仍标已删除。
		found, err := st.HistoryByAssetOrKeyBatch(ctx, g.Members)
		if err != nil {
			found = make([]*store.HistoryRow, len(g.Members))
			for i, m := range g.Members {
				if row, e := st.HistoryByAssetOrKey(ctx, m.Asset, m.Key); e == nil {
					found[i] = row
				}
			}
		}
		for i, m := range g.Members {
			mv := clipStashMember{Kind: m.Kind, Preview: m.Preview}
			row := found[i]
			if row != nil {
				mv.HistoryID = row.ID
				mv.Kind = row.Kind
				if row.Preview != "" {
					mv.Preview = row.Preview
				}
				mv.Text = row.Text
				mv.Files = append([]string(nil), row.Files...)
				if row.ThumbHash != nil {
					mv.ThumbHash = *row.ThumbHash
				}
				mv.Width, mv.Height = row.Width, row.Height
			} else {
				mv.Deleted = true
				view.Missing++
			}
			view.Members = append(view.Members, mv)
		}
		groups = append(groups, view)
	}
	return clipListResult{
		Rows: []clipRow{}, Stashes: groups, Total: res.Total, Page: res.Page,
		PageSize: res.PageSize, Pages: res.Pages, Offset: res.Offset,
	}, nil
}

func (svc *clipboardService) Get(payload map[string]any) (*clipRow, error) {
	if err := svc.authorize(payload, true); err != nil {
		return nil, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return nil, err
	}
	return svc.getRow(context.Background(), id)
}

func (svc *clipboardService) Stats(payload map[string]any) (clipStats, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipStats{}, err
	}
	st, err := svc.db()
	if err != nil {
		return clipStats{}, err
	}
	result, err := st.Stats(context.Background())
	if err != nil {
		return clipStats{}, err
	}
	return clipStats{
		History: result.Total, Contents: result.Contents, Blobs: result.Blobs,
		DBBytes: result.DBBytes, Groups: result.Groups, Pins: 0,
		ByKind: result.ByKind, EarliestCreatedAt: result.EarliestCreatedAt,
	}, nil
}

func (svc *clipboardService) Sources(payload map[string]any) ([]clipSource, error) {
	if err := svc.authorize(payload, true); err != nil {
		return nil, err
	}
	st, err := svc.db()
	if err != nil {
		return nil, err
	}
	items, err := st.Sources(context.Background())
	if err != nil {
		return nil, err
	}
	out := make([]clipSource, 0, len(items))
	for _, item := range items {
		out = append(out, clipSource{Source: item.Source, Count: item.Count})
	}
	return out, nil
}

func (svc *clipboardService) Groups(payload map[string]any) ([]clipGroup, error) {
	if err := svc.authorize(payload, true); err != nil {
		return nil, err
	}
	st, err := svc.db()
	if err != nil {
		return nil, err
	}
	rows, err := st.DB().QueryContext(context.Background(),
		`SELECT id, title, revision, updated_at FROM groups ORDER BY updated_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("查询批注组失败：%w", err)
	}
	defer rows.Close()
	out := make([]clipGroup, 0)
	for rows.Next() {
		var item clipGroup
		if err := rows.Scan(&item.ID, &item.Title, &item.Revision, &item.UpdatedAt); err != nil {
			return nil, fmt.Errorf("解析批注组失败：%w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历批注组失败：%w", err)
	}
	return out, nil
}

// —— 二进制 ——

var clipPNGSignature = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}

func isPNGBytes(data []byte) bool {
	return len(data) >= 8 && bytes.Equal(data[:8], clipPNGSignature)
}

func clipPNGSize(data []byte) (int, int, bool) {
	if len(data) < 24 || !isPNGBytes(data) {
		return 0, 0, false
	}
	if binaryBigEndianUint32(data[8:12]) != 13 || string(data[12:16]) != "IHDR" {
		return 0, 0, false
	}
	width := int(binaryBigEndianUint32(data[16:20]))
	height := int(binaryBigEndianUint32(data[20:24]))
	if width < 1 || height < 1 {
		return 0, 0, false
	}
	return width, height, true
}

func binaryBigEndianUint32(b []byte) uint32 {
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

// decodeClipImage 解 PNG/JPEG/GIF，供预览图与原图转换用。
func decodeClipImage(data []byte) (image.Image, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errors.New("图片解码失败")
	}
	return img, nil
}

// decodeClipPNG 解任意受支持格式并统一编码成 PNG。
func decodeClipPNG(data []byte) ([]byte, error) {
	img, err := decodeClipImage(data)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, errors.New("图片编码失败")
	}
	return buf.Bytes(), nil
}

// scaleClipPNG 按最长边与像素上限等比缩小，再编码 PNG。
func scaleClipPNG(data []byte, maxEdge, maxPixels int) ([]byte, error) {
	img, err := decodeClipImage(data)
	if err != nil {
		return nil, err
	}
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= 0 || height <= 0 {
		return nil, errors.New("图片为空")
	}
	if width > maxEdge || height > maxEdge || width*height > maxPixels {
		scale := math.Min(1, float64(maxEdge)/float64(max(width, height)))
		if float64(width)*float64(height)*scale*scale > float64(maxPixels) {
			scale = math.Min(scale, math.Sqrt(float64(maxPixels)/float64(width*height)))
		}
		nextWidth := max(1, int(math.Round(float64(width)*scale)))
		nextHeight := max(1, int(math.Round(float64(height)*scale)))
		img = scaleClipImage(img, nextWidth, nextHeight)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, errors.New("图片编码失败")
	}
	return buf.Bytes(), nil
}

// scaleClipImage 双线性缩放；缩略图很小，这个精度够用。
// 取样按源图实际类型选路：标准类型直接取 NRGBAAt/RGBAAt 等值类型再 .RGBA()，不经过 color.Color 接口装箱；
// 每通道数学、透明预乘、取整与通用 src.At(...).RGBA() 逐位一致，其它类型仍走通用路径。
func scaleClipImage(src image.Image, width, height int) image.Image {
	dst := image.NewNRGBA(image.Rect(0, 0, width, height))
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= 0 || sh <= 0 {
		return dst
	}
	sample := clipImageSampler(src)
	for y := 0; y < height; y++ {
		fy := (float64(y) + 0.5) * float64(sh) / float64(height)
		y0 := int(math.Floor(fy))
		y1 := y0 + 1
		if y0 >= sh {
			y0 = sh - 1
		}
		if y1 >= sh {
			y1 = sh - 1
		}
		wy := fy - float64(y0)
		for x := 0; x < width; x++ {
			fx := (float64(x) + 0.5) * float64(sw) / float64(width)
			x0 := int(math.Floor(fx))
			x1 := x0 + 1
			if x0 >= sw {
				x0 = sw - 1
			}
			if x1 >= sw {
				x1 = sw - 1
			}
			wx := fx - float64(x0)
			r00, g00, b00, a00 := sample(sb.Min.X+x0, sb.Min.Y+y0)
			r10, g10, b10, a10 := sample(sb.Min.X+x1, sb.Min.Y+y0)
			r01, g01, b01, a01 := sample(sb.Min.X+x0, sb.Min.Y+y1)
			r11, g11, b11, a11 := sample(sb.Min.X+x1, sb.Min.Y+y1)
			lerp := func(a, b, c, d uint32) uint8 {
				top := float64(a)*(1-wx) + float64(b)*wx
				bottom := float64(c)*(1-wx) + float64(d)*wx
				return uint8((top*(1-wy) + bottom*wy) / 256)
			}
			i := dst.PixOffset(x, y)
			dst.Pix[i+0] = lerp(r00, r10, r01, r11)
			dst.Pix[i+1] = lerp(g00, g10, g01, g11)
			dst.Pix[i+2] = lerp(b00, b10, b01, b11)
			dst.Pix[i+3] = lerp(a00, a10, a01, a11)
		}
	}
	return dst
}

// clipImageSampler 给标准图像类型（实际 PNG 解码产物 NRGBA/RGBA/Gray 及各自 16 位版）提供值类型取样函数：
// NRGBAAt(x,y).RGBA() 等与对应的 At(x,y).RGBA() 是同一套标准库公式（含 NRGBA/NRGBA64 的透明预乘），
// 只省掉 color.Color 接口装箱；其余类型（Paletted、YCbCr、自定义 image.Image）仍走通用 src.At(...).RGBA()。
func clipImageSampler(src image.Image) func(x, y int) (r, g, b, a uint32) {
	switch s := src.(type) {
	case *image.NRGBA:
		return func(x, y int) (r, g, b, a uint32) { return s.NRGBAAt(x, y).RGBA() }
	case *image.RGBA:
		return func(x, y int) (r, g, b, a uint32) { return s.RGBAAt(x, y).RGBA() }
	case *image.Gray:
		return func(x, y int) (r, g, b, a uint32) { return s.GrayAt(x, y).RGBA() }
	case *image.NRGBA64:
		return func(x, y int) (r, g, b, a uint32) { return s.NRGBA64At(x, y).RGBA() }
	case *image.RGBA64:
		return func(x, y int) (r, g, b, a uint32) { return s.RGBA64At(x, y).RGBA() }
	case *image.Gray16:
		return func(x, y int) (r, g, b, a uint32) { return s.Gray16At(x, y).RGBA() }
	}
	return func(x, y int) (r, g, b, a uint32) { return src.At(x, y).RGBA() }
}

// sourceBytes 取这条的原件：优先私有 blob，再按路径读图，最后用副本。
func (svc *clipboardService) sourceBytes(ctx context.Context, row *clipRow) ([]byte, error) {
	st, err := svc.db()
	if err != nil {
		return nil, err
	}
	if row.AssetHash != nil && *row.AssetHash != "" {
		if data, err := st.ReadBlob(ctx, *row.AssetHash); err == nil {
			return data, nil
		}
	}
	for _, file := range clipboard.ImageFilesOf(row.Files) {
		data, err := os.ReadFile(file)
		if err == nil && len(data) > 0 {
			return data, nil
		}
	}
	if row.BackupHash != nil && *row.BackupHash != "" {
		if data, err := st.ReadBlob(ctx, *row.BackupHash); err == nil {
			return data, nil
		}
	}
	return nil, errors.New("这张图读不出来，可能原件已经不在了")
}

func (svc *clipboardService) readThumbBlob(hash string) ([]byte, bool) {
	st, err := svc.db()
	if err != nil {
		return nil, false
	}
	data, err := st.ReadBlob(context.Background(), hash)
	if err != nil || len(data) == 0 || len(data) > clipThumbMaxBytes {
		return nil, false
	}
	return data, true
}

func (svc *clipboardService) Thumb(payload map[string]any) ([]byte, error) {
	if err := svc.authorize(payload, true); err != nil {
		return nil, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return nil, err
	}
	row, err := svc.getRow(context.Background(), id)
	if err != nil || row == nil {
		return nil, err
	}
	if row.ThumbHash != nil && *row.ThumbHash != "" {
		if data, ok := svc.readThumbBlob(*row.ThumbHash); ok {
			return data, nil
		}
	}
	source, err := svc.sourceBytes(context.Background(), row)
	if err != nil {
		return nil, nil
	}
	out, err := scaleClipPNG(source, clipThumbMaxEdge, clipThumbMaxPixels)
	if err != nil {
		return nil, nil
	}
	return out, nil
}

func (svc *clipboardService) Image(payload map[string]any) ([]byte, error) {
	if err := svc.authorize(payload, true); err != nil {
		return nil, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return nil, err
	}
	row, err := svc.getRow(context.Background(), id)
	if err != nil || row == nil {
		return nil, err
	}
	source, err := svc.sourceBytes(context.Background(), row)
	if err != nil {
		return nil, nil
	}
	out, err := scaleClipPNG(source, clipPreviewMaxEdge, clipPreviewMaxPixels)
	if err != nil {
		return nil, nil
	}
	return out, nil
}

func (svc *clipboardService) ImageFull(payload map[string]any) ([]byte, error) {
	if err := svc.authorize(payload, true); err != nil {
		return nil, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return nil, err
	}
	row, err := svc.getRow(context.Background(), id)
	if err != nil || row == nil {
		return nil, err
	}
	source, err := svc.sourceBytes(context.Background(), row)
	if err != nil {
		return nil, nil
	}
	if isPNGBytes(source) {
		if len(source) > clipFullMaxBytes {
			return nil, nil
		}
		return source, nil
	}
	out, err := decodeClipPNG(source)
	if err != nil || len(out) > clipFullMaxBytes {
		return nil, nil
	}
	return out, nil
}

func isGIFBytes(data []byte) bool {
	return len(data) >= 13 && string(data[:3]) == "GIF"
}

func (svc *clipboardService) Animation(payload map[string]any) (*clipAnimation, error) {
	if err := svc.authorize(payload, true); err != nil {
		return nil, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return nil, err
	}
	row, err := svc.getRow(context.Background(), id)
	if err != nil || row == nil {
		return nil, err
	}
	file, ok := clipboard.GifFileOf(row.Files)
	if !ok {
		return nil, nil
	}
	data, err := os.ReadFile(file)
	if err != nil || len(data) == 0 || len(data) > clipGIFMaxBytes || !isGIFBytes(data) {
		return nil, nil
	}
	width := int(data[6]) | int(data[7])<<8
	height := int(data[8]) | int(data[9])<<8
	return &clipAnimation{Bytes: data, Mime: "image/gif", Width: width, Height: height}, nil
}

// —— 复制 ——

// contentParts 把一条历史的内容还原成可发布的部分，blob 一并读回。
func (svc *clipboardService) contentParts(ctx context.Context, id int64) ([]store.ContentPart, error) {
	st, err := svc.db()
	if err != nil {
		return nil, err
	}
	content, err := st.ContentOf(ctx, id)
	if err != nil {
		return nil, err
	}
	parts := make([]store.ContentPart, 0, len(content.Parts))
	for _, part := range content.Parts {
		if part.Bytes == nil && part.BlobKey != "" {
			data, err := st.ReadBlob(ctx, part.BlobKey)
			if err != nil {
				return nil, errors.New("这条内容的本机原件已不可读")
			}
			part.Bytes = data
		}
		if part.Format != "files" && (part.Bytes == nil || len(part.Bytes) == 0) {
			return nil, errors.New("这条内容的本机原件已不可读")
		}
		if part.Format == "files" && len(part.Paths) == 0 {
			continue
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return nil, errors.New("这条内容没有可复制的格式")
	}
	return parts, nil
}

func publishClipParts(parts []store.ContentPart) (transfer.Data, error) {
	var items []transfer.Item
	for _, part := range parts {
		switch part.Format {
		case "files":
			data, err := transfer.FileData(part.Paths...)
			if err != nil {
				return transfer.Data{}, err
			}
			items = append(items, data.Items()...)
		case "text":
			items = append(items, transfer.NewItem(transfer.Bytes(transfer.Text, []byte(clipboard.DecodeTextBytes(part.Bytes)))))
		case "html":
			items = append(items, transfer.NewItem(transfer.Bytes(transfer.HTML, part.Bytes)))
		case "rtf":
			items = append(items, transfer.NewItem(transfer.Bytes(transfer.Format("text/rtf"), part.Bytes)))
		case "png":
			items = append(items, transfer.NewItem(transfer.Bytes(transfer.PNG, part.Bytes)))
		case "gif":
			items = append(items, transfer.NewItem(transfer.Bytes(transfer.Format("image/gif"), part.Bytes)))
		default:
			// DIB 等暂不发布：没有别的应用会读，也不该悄悄转成别的格式。
		}
	}
	if len(items) == 0 {
		return transfer.Data{}, errors.New("这条内容没有可复制的格式")
	}
	return transfer.New(items...), nil
}

func (svc *clipboardService) publish(id int64) error {
	data, err := svc.publishID(id)
	if err != nil {
		return err
	}
	return clipboardWrite(data)
}

func (svc *clipboardService) publishID(id int64) (transfer.Data, error) {
	parts, err := svc.contentParts(context.Background(), id)
	if err != nil {
		return transfer.Data{}, err
	}
	return publishClipParts(parts)
}

func clipIsImageFileEntry(row *clipRow) bool {
	if row.Kind != "files" {
		return false
	}
	files := row.Files
	return len(files) == 1 && len(clipboard.ImageFilesOf(files)) == 1
}

func (svc *clipboardService) fileImageBytes(row *clipRow) ([]byte, error) {
	for _, file := range clipboard.ImageFilesOf(row.Files) {
		info, err := os.Stat(file)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > clipFullMaxBytes {
			continue
		}
		data, err := os.ReadFile(file)
		if err == nil && len(data) > 0 {
			return data, nil
		}
	}
	return nil, errors.New("这条的图读不出来了：原文件不在了，也没有可用的副本")
}

func (svc *clipboardService) Copy(payload map[string]any) (clipCopyResult, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipCopyResult{}, err
	}
	result, err := svc.copyOne(payload)
	if err == nil && result.Copied {
		svc.restStashForCopy()
	}
	return result, err
}

// restStashForCopy 让还在的一摞先不拦键：从历史里点「复制」后，接下来的 Ctrl+V 应该正常贴系统剪贴板。
// 只是让 Ctrl+V 歇一会，摞里的内容不动。
func (svc *clipboardService) restStashForCopy() {
	if svc != nil && svc.shell != nil && svc.shell.stash != nil {
		svc.shell.stash.RestForClipboardCopy()
	}
}

// copyOne 真正把一条记录放进剪贴板；授权由调用方做。
func (svc *clipboardService) copyOne(payload map[string]any) (clipCopyResult, error) {
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return clipCopyResult{}, err
	}
	ctx := context.Background()
	row, err := svc.getRow(ctx, id)
	if err != nil {
		return clipCopyResult{}, err
	}
	if row == nil {
		return clipCopyResult{}, errors.New("记录不存在")
	}
	if file, ok := clipboard.GifFileOf(row.Files); ok {
		data, err := os.ReadFile(file)
		if err != nil || len(data) == 0 || len(data) > clipGIFMaxBytes {
			return clipCopyResult{}, errors.New("原 GIF 文件已经不在了，可能被移动或删除；这条历史只剩文件名")
		}
		if !isGIFBytes(data) {
			return clipCopyResult{}, errors.New("这个文件的 GIF 内容读不出来，可能已损坏")
		}
		files, err := transfer.FileData(row.Files...)
		if err != nil {
			return clipCopyResult{}, err
		}
		items := append(files.Items(), transfer.NewItem(transfer.Bytes(transfer.Format("image/gif"), data)))
		if err := clipboardWrite(transfer.New(items...)); err != nil {
			return clipCopyResult{}, err
		}
		svc.markOwnCopy(svc.contentKeyOf(id))
		svc.emitState()
		return clipCopyResult{OK: true, Copied: true, AsGif: true}, nil
	}
	if clipIsImageFileEntry(row) {
		source, err := svc.fileImageBytes(row)
		if err != nil {
			return clipCopyResult{}, err
		}
		pngBytes, err := decodeClipPNG(source)
		if err != nil {
			return clipCopyResult{}, errors.New("这条的图读不出来了：原文件不在了，也没有可用的副本")
		}
		data := transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes)))
		if err := clipboardWrite(data); err != nil {
			return clipCopyResult{}, err
		}
		svc.markOwnCopy(svc.contentKeyOf(id))
		svc.emitState()
		return clipCopyResult{OK: true, Copied: true, AsImage: true}, nil
	}
	data, err := svc.publishID(id)
	if err != nil {
		return clipCopyResult{}, err
	}
	if err := clipboardWrite(data); err != nil {
		return clipCopyResult{}, err
	}
	svc.markOwnCopy(svc.contentKeyOf(id))
	svc.emitState()
	return clipCopyResult{OK: true, Copied: true}, nil
}

// contentKeyOf 取一条历史的内容键，用来认回监听进程回传的本次写入。
func (svc *clipboardService) contentKeyOf(id int64) string {
	row, err := svc.queryRow(context.Background(), id)
	if err != nil || row == nil {
		return ""
	}
	return row.ContentKey
}

func clipMultiCopyDir() (string, error) {
	dir := filepath.Join(os.TempDir(), "jiegetu-multi-copy")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func clipMultiCopyName() string {
	now := time.Now()
	stamp := now.Format("20060102-150405")
	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		return fmt.Sprintf("jiegetu-multi-%s-%08x.png", stamp, now.UnixNano()&0xffffffff)
	}
	return fmt.Sprintf("jiegetu-multi-%s-%s.png", stamp, hex.EncodeToString(suffix)[:8])
}

func writeClipMultiPNG(dir string, data []byte) (string, error) {
	target := filepath.Join(dir, clipMultiCopyName())
	if err := os.WriteFile(target, data, 0o600); err != nil {
		return "", err
	}
	return target, nil
}

func (svc *clipboardService) CopyMany(payload map[string]any) (clipCopyResult, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipCopyResult{}, err
	}
	ids, ok := clipInt64Slice(payload["ids"])
	if !ok || len(ids) == 0 {
		return clipCopyResult{}, errors.New("没有勾选内容")
	}
	if len(ids) > 50 {
		return clipCopyResult{}, errors.New("一次最多合并 50 条")
	}
	paste, _ := clipBool(payload["paste"])
	ctx := context.Background()
	var texts []string
	var images [][]byte
	var filePaths []string
	for _, id := range ids {
		parts, err := svc.contentParts(ctx, id)
		if err != nil {
			continue
		}
		for _, part := range parts {
			switch part.Format {
			case "files":
				for _, path := range part.Paths {
					if path != "" {
						filePaths = append(filePaths, path)
					}
				}
			case "text":
				texts = append(texts, clipboard.DecodeTextBytes(part.Bytes))
			case "png":
				images = append(images, part.Bytes)
			}
		}
	}
	var items []transfer.Item
	if len(texts) > 0 {
		joined := strings.Join(texts, "\n")
		items = append(items, transfer.NewItem(transfer.Bytes(transfer.Text, []byte(joined))))
	}
	imagesAsFiles := len(images) > 0 && !(len(images) == 1 && len(texts) == 0 && len(filePaths) == 0)
	dir := ""
	if !imagesAsFiles && len(images) == 1 {
		items = append(items, transfer.NewItem(transfer.Bytes(transfer.PNG, images[0])))
	} else if imagesAsFiles {
		var err error
		dir, err = clipMultiCopyDir()
		if err != nil {
			return clipCopyResult{}, err
		}
		for _, data := range images {
			path, err := writeClipMultiPNG(dir, data)
			if err != nil {
				return clipCopyResult{}, err
			}
			filePaths = append(filePaths, path)
		}
	}
	if len(filePaths) > 0 {
		files, err := transfer.FileData(filePaths...)
		if err != nil {
			return clipCopyResult{}, err
		}
		items = append(items, files.Items()...)
	}
	if len(items) == 0 {
		return clipCopyResult{}, errors.New("勾选的这些内容没有可复制的格式")
	}
	if err := clipboardWrite(transfer.New(items...)); err != nil {
		return clipCopyResult{}, err
	}
	svc.emitState()
	result := clipCopyResult{
		OK: true, Copied: true, Texts: len(texts), Images: len(images),
		Files: len(filePaths), ImagesAsFiles: imagesAsFiles,
	}
	if result.Copied {
		svc.restStashForCopy()
	}
	if imagesAsFiles && dir != "" {
		result.Folder = dir
	}
	if paste {
		pasted, message, reason := svc.pasteToTarget()
		result.Pasted = pasted
		result.Reason = reason
		result.Message = message
	}
	return result, nil
}

// Paste 把一条记录放进剪贴板，再把焦点还给呼出前那个窗口并送一次 Ctrl+V。
func (svc *clipboardService) Paste(payload map[string]any) (clipCopyResult, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipCopyResult{}, err
	}
	if _, err := clipIDPayload(payload, "id"); err != nil {
		return clipCopyResult{}, err
	}
	result, err := svc.copyOne(payload)
	if err != nil {
		return result, err
	}
	if result.Copied {
		svc.restStashForCopy()
	}
	pasted, message, reason := svc.pasteToTarget()
	result.Pasted = pasted
	result.Reason = reason
	result.Message = message
	return result, nil
}

// —— 一摞记录 ——

// ActivateStash 把历史里的一条摞记录恢复成当前一摞（随时可按 Ctrl+V 弹出面板来贴）。
// 已删除的成员跳过；窗口收起并把焦点还给呼出前的窗口。
func (svc *clipboardService) ActivateStash(payload map[string]any) (clipCopyResult, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipCopyResult{}, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return clipCopyResult{}, err
	}
	ctx := context.Background()
	st, err := svc.db()
	if err != nil {
		return clipCopyResult{}, err
	}
	group, err := st.GetStashGroup(ctx, id)
	if err != nil {
		return clipCopyResult{}, err
	}
	if group == nil {
		return clipCopyResult{}, errors.New("这一摞记录已经不在了")
	}
	if !svc.clipboardSettings().StashEnabled {
		return clipCopyResult{}, errors.New("一摞功能已关闭，可在设置里重新打开")
	}
	shell := svc.shell
	if shell == nil || shell.stash == nil {
		return clipCopyResult{}, errors.New("一摞还没准备好")
	}
	items := make([]*stashItem, 0, len(group.Members))
	missing := 0
	for _, member := range group.Members {
		row, err := st.HistoryByAssetOrKey(ctx, member.Asset, member.Key)
		if err != nil || row == nil {
			missing++
			continue
		}
		parts, err := svc.contentParts(ctx, row.ID)
		if err != nil || len(parts) == 0 {
			missing++
			continue
		}
		item, ok := stashItemFromParts(parts)
		if !ok {
			missing++
			continue
		}
		item.Key = member.Key
		item.Asset = member.Asset
		fillStashItemRefs(&item)
		items = append(items, &item)
	}
	if len(items) == 0 {
		return clipCopyResult{}, errors.New("这一摞的内容都已经不在历史里了")
	}
	if err := shell.stash.activate(items, group.ID); err != nil {
		return clipCopyResult{}, err
	}
	// 激活完就收起剪贴板窗，把焦点还给呼出前的窗口；接下来随时按 Ctrl+V 弹一摞面板。
	target := shell.clipboardPasteTarget()
	_ = svc.hideWindow()
	if target.hwnd > 0 && target.pid > 0 {
		if helper := svc.currentRecorder(); helper != nil {
			_, _ = helper.send(map[string]any{"cmd": "focus", "hwnd": target.hwnd, "pid": target.pid})
		}
	}
	message := ""
	if missing > 0 {
		message = fmt.Sprintf("有 %d 项已经不在历史里了，已跳过", missing)
	}
	return clipCopyResult{OK: true, Message: message}, nil
}

// RemoveStash 只删这条摞记录，里面的单条历史不动。
func (svc *clipboardService) RemoveStash(payload map[string]any) (clipOK, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipOK{}, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return clipOK{}, err
	}
	st, err := svc.db()
	if err != nil {
		return clipOK{}, err
	}
	ok, err := st.DeleteStashGroup(context.Background(), id)
	if err != nil {
		return clipOK{}, err
	}
	if !ok {
		return clipOK{}, errors.New("这一摞记录已经不在了")
	}
	svc.bumpRevision()
	svc.emitState()
	return clipOK{OK: true}, nil
}

func clipInt64Slice(value any) ([]int64, bool) {
	items, ok := value.([]any)
	if !ok {
		if list, ok := value.([]int64); ok {
			return append([]int64(nil), list...), true
		}
		if list, ok := value.([]int); ok {
			out := make([]int64, 0, len(list))
			for _, item := range list {
				out = append(out, int64(item))
			}
			return out, true
		}
		return nil, false
	}
	out := make([]int64, 0, len(items))
	for _, item := range items {
		id, ok := clipInt64(item)
		if !ok {
			return nil, false
		}
		out = append(out, id)
	}
	return out, true
}

// —— 元数据动作 ——

func (svc *clipboardService) Favorite(payload map[string]any) (*clipRow, error) {
	if err := svc.authorize(payload, true); err != nil {
		return nil, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return nil, err
	}
	value, err := clipBoolPayload(payload, "value")
	if err != nil {
		return nil, errors.New("收藏参数无效")
	}
	st, err := svc.db()
	if err != nil {
		return nil, err
	}
	if err := st.SetFavorite(context.Background(), id, value); err != nil {
		return nil, err
	}
	return svc.getRow(context.Background(), id)
}

func (svc *clipboardService) Pinned(payload map[string]any) (*clipRow, error) {
	if err := svc.authorize(payload, true); err != nil {
		return nil, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return nil, err
	}
	value, err := clipBoolPayload(payload, "value")
	if err != nil {
		return nil, errors.New("置顶参数无效")
	}
	st, err := svc.db()
	if err != nil {
		return nil, err
	}
	if err := st.SetPinned(context.Background(), id, value); err != nil {
		return nil, err
	}
	svc.emitState()
	return svc.getRow(context.Background(), id)
}

// Locked 加锁/取消锁：锁住的条目在列表里只显示马赛克的糊样，点一下才看得到原文。
func (svc *clipboardService) Locked(payload map[string]any) (*clipRow, error) {
	if err := svc.authorize(payload, true); err != nil {
		return nil, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return nil, err
	}
	value, err := clipBoolPayload(payload, "value")
	if err != nil {
		return nil, errors.New("加锁参数无效")
	}
	st, err := svc.db()
	if err != nil {
		return nil, err
	}
	if err := st.SetLocked(context.Background(), id, value); err != nil {
		return nil, err
	}
	svc.emitState()
	return svc.getRow(context.Background(), id)
}

func (svc *clipboardService) Note(payload map[string]any) (*clipRow, error) {
	if err := svc.authorize(payload, true); err != nil {
		return nil, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return nil, err
	}
	text, ok := clipString(payload["text"])
	if !ok {
		return nil, errors.New("备注无效")
	}
	st, err := svc.db()
	if err != nil {
		return nil, err
	}
	if err := st.SetNote(context.Background(), id, text); err != nil {
		return nil, err
	}
	return svc.getRow(context.Background(), id)
}

func (svc *clipboardService) SetText(payload map[string]any) (*clipRow, error) {
	if err := svc.authorize(payload, true); err != nil {
		return nil, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return nil, err
	}
	value, ok := clipString(payload["value"])
	if !ok {
		return nil, errors.New("文字内容无效")
	}
	st, err := svc.db()
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	beforeRow, _ := svc.queryRow(ctx, id)
	if err := st.SetText(ctx, id, value); err != nil {
		return nil, err
	}
	// 改文字会换内容键：把摞记录里指向旧键的成员改到新键，不然一摞里那项会变成已删。
	if afterRow, _ := svc.queryRow(ctx, id); beforeRow != nil && afterRow != nil && beforeRow.ContentKey != afterRow.ContentKey {
		_ = st.RewriteStashMemberKey(ctx, beforeRow.ContentKey, afterRow.ContentKey, afterRow.Preview)
	}
	after, err := svc.getRow(ctx, id)
	if err != nil {
		return nil, err
	}
	// 便签墙上的文字格改完，清单要跟着重写，便签墙下次呼出就是新的。
	if after != nil && after.PanelOrder > 0 {
		_, _ = svc.exportPanel()
	}
	svc.emitState()
	return after, nil
}

func (svc *clipboardService) Tags(payload map[string]any) (*clipRow, error) {
	if err := svc.authorize(payload, true); err != nil {
		return nil, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return nil, err
	}
	names, ok := clipStringSlice(payload["tags"])
	if !ok {
		return nil, errors.New("标签无效")
	}
	st, err := svc.db()
	if err != nil {
		return nil, err
	}
	if err := st.SetTags(context.Background(), id, names); err != nil {
		return nil, err
	}
	return svc.getRow(context.Background(), id)
}

func (svc *clipboardService) Remove(payload map[string]any) (clipOK, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipOK{}, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return clipOK{}, err
	}
	st, err := svc.db()
	if err != nil {
		return clipOK{}, err
	}
	if err := st.Delete(context.Background(), id); err != nil {
		return clipOK{}, err
	}
	svc.bumpRevision()
	_, _ = svc.exportPanel()
	svc.emitState()
	return clipOK{OK: true}, nil
}

// —— 设置 ——

func (svc *clipboardService) updateSettings(mutate func(*settings.Settings) error) (clipSettings, error) {
	if svc.shell == nil || svc.shell.profile == nil {
		return clipSettings{}, errors.New("设置不可用")
	}
	next := svc.shell.profile.state
	if err := mutate(&next); err != nil {
		return clipSettings{}, err
	}
	if err := svc.shell.saveSettings(next); err != nil {
		return clipSettings{}, errors.New("设置没有保存成功，已保留原来的设置")
	}
	svc.emitState()
	return clipSettingsOf(next.Clipboard), nil
}

func mergeClipboardPatch(current settings.Clipboard, patch map[string]any) (settings.Clipboard, error) {
	next := current
	if next.ExcludedApps == nil {
		next.ExcludedApps = []string{}
	}
	allowed := map[string]bool{
		"enabled": true, "paused": true, "wallHotkey": true, "pauseFullscreen": true,
		"hotkey": true, "retentionDays": true, "maxHistoryItems": true,
		"maxStorageBytes": true, "excludedApps": true,
	}
	for key := range patch {
		if !allowed[key] {
			return settings.Clipboard{}, errors.New("设置参数无效")
		}
	}
	if value, ok := patch["enabled"]; ok {
		b, good := clipBool(value)
		if !good {
			return settings.Clipboard{}, errors.New("剪贴板开关只接受真假值")
		}
		next.Enabled = b
	}
	if value, ok := patch["paused"]; ok {
		b, good := clipBool(value)
		if !good {
			return settings.Clipboard{}, errors.New("暂停状态只接受真假值")
		}
		next.Paused = b
	}
	if value, ok := patch["wallHotkey"]; ok {
		text, good := clipString(value)
		if !good {
			return settings.Clipboard{}, errors.New("便签墙呼出键认不得")
		}
		normalized, ok := settings.NormalizeWallHotkey(text)
		if !ok {
			return settings.Clipboard{}, errors.New("便签墙呼出键认不得：写 Ctrl／Alt／Shift／Super 的组合，或功能键加修饰键")
		}
		next.WallHotkey = normalized
	}
	if value, ok := patch["pauseFullscreen"]; ok {
		b, good := clipBool(value)
		if !good {
			return settings.Clipboard{}, errors.New("全屏时不呼出只接受真假值")
		}
		next.PauseFullscreen = b
	}
	if value, ok := patch["hotkey"]; ok {
		text, good := clipString(value)
		if !good {
			return settings.Clipboard{}, errors.New("剪贴板快捷键必须带 Ctrl／Alt／Shift 修饰键")
		}
		normalized, ok := settings.NormalizeClipboardHotkey(text)
		if !ok {
			return settings.Clipboard{}, errors.New("剪贴板快捷键必须带 Ctrl／Alt／Shift 修饰键")
		}
		next.Hotkey = normalized
	}
	if value, ok := patch["retentionDays"]; ok {
		days, good := clipInt64(value)
		if !good || !clipChoiceInt(days, []int64{7, 30, 90, 365}) {
			return settings.Clipboard{}, errors.New("保留天数不在可选范围")
		}
		next.RetentionDays = int(days)
	}
	if value, ok := patch["maxHistoryItems"]; ok {
		items, good := clipInt64(value)
		if !good || !clipChoiceInt(items, []int64{200, 500, 1000, 2000}) {
			return settings.Clipboard{}, errors.New("条数上限不在可选范围")
		}
		next.MaxHistoryItems = int(items)
	}
	if value, ok := patch["maxStorageBytes"]; ok {
		size, good := clipInt64(value)
		if !good || !clipChoiceInt(size, []int64{1 << 30, 2 << 30, 5 << 30}) {
			return settings.Clipboard{}, errors.New("磁盘上限不在可选范围")
		}
		next.MaxStorageBytes = size
	}
	if value, ok := patch["excludedApps"]; ok {
		list, good := clipStringSlice(value)
		if !good {
			return settings.Clipboard{}, errors.New("排除应用列表无效")
		}
		next.ExcludedApps = normalizeClipApps(list)
	}
	return next, nil
}

func clipChoiceInt(value int64, choices []int64) bool {
	for _, item := range choices {
		if value == item {
			return true
		}
	}
	return false
}

func normalizeClipApps(names []string) []string {
	out := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		text := strings.TrimSpace(name)
		if text == "" || clipUTF16Length(text) > 120 {
			continue
		}
		key := strings.ToLower(text)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, text)
		if len(out) >= 50 {
			break
		}
	}
	return out
}

func clipUTF16Length(value string) int {
	n := 0
	for _, r := range value {
		n++
		if r > 0xffff {
			n++
		}
	}
	return n
}

func (svc *clipboardService) UpdateClipboard(payload map[string]any) (clipSettings, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipSettings{}, err
	}
	patch, ok := payload["patch"].(map[string]any)
	if !ok {
		return clipSettings{}, errors.New("设置参数无效")
	}
	shell := svc.shell
	if shell == nil || shell.profile == nil {
		return clipSettings{}, errors.New("设置不可用")
	}
	next := shell.profile.state
	previous := next.Clipboard
	merged, err := mergeClipboardPatch(previous, patch)
	if err != nil {
		return clipSettings{}, err
	}
	next.Clipboard = merged
	if merged.Hotkey != previous.Hotkey {
		if shell.lease != nil {
			return clipSettings{}, errors.New("先结束正在录入的快捷键，再保存设置")
		}
		if err := shell.commitClipboardHotkey(next, nil); err != nil {
			return clipSettings{}, err
		}
	} else if err := shell.saveSettings(next); err != nil {
		return clipSettings{}, errors.New("设置没有保存成功，已保留原来的设置")
	}
	svc.syncRecorder()
	svc.emitState()
	if merged.WallHotkey != previous.WallHotkey || merged.PauseFullscreen != previous.PauseFullscreen {
		if err := shell.restartWall(); err != nil {
			return clipSettingsOf(merged), fmt.Errorf("设置已保存，便签墙未重新启动：%w", err)
		}
	}
	return clipSettingsOf(merged), nil
}

// syncRecorder 把监听状态拉到设置上：开了就起、暂停就 pause、排除名单变了就重推。
func (svc *clipboardService) syncRecorder() {
	settings := svc.clipboardSettings()
	if !settings.Enabled {
		if svc.currentRecorder() != nil {
			svc.stopRecorder()
		}
		return
	}
	if svc.currentRecorder() == nil {
		if err := svc.startRecorder(); err != nil {
			svc.setPhase("interrupted", false, err)
		}
		return
	}
	helper := svc.currentRecorder()
	svc.pushExcludedApps(helper, settings.ExcludedApps)
	if settings.Paused {
		if _, err := helper.send(map[string]any{"cmd": "pause"}); err == nil {
			svc.setPhase("paused", false, nil)
		}
		return
	}
	if _, err := helper.send(map[string]any{"cmd": "resume"}); err == nil {
		svc.setPhase("ready", true, nil)
	}
}

func (svc *clipboardService) SetEnabled(payload map[string]any) (clipSettings, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipSettings{}, err
	}
	enabled, ok := clipBool(payload["enabled"])
	if !ok {
		return clipSettings{}, errors.New("开关参数无效")
	}
	result, err := svc.updateSettings(func(next *settings.Settings) error {
		next.Clipboard.Enabled = enabled
		next.Clipboard.Paused = false
		return nil
	})
	svc.syncRecorder()
	return result, err
}

func (svc *clipboardService) SetPaused(payload map[string]any) (clipSettings, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipSettings{}, err
	}
	paused, ok := clipBool(payload["paused"])
	if !ok {
		return clipSettings{}, errors.New("暂停参数无效")
	}
	result, err := svc.updateSettings(func(next *settings.Settings) error {
		next.Clipboard.Paused = paused
		return nil
	})
	svc.syncRecorder()
	return result, err
}

// —— 清理 ——

func (svc *clipboardService) cleanupLimits() store.CleanupLimits {
	cs := svc.clipboardSettings()
	return store.CleanupLimits{
		RetentionDays:   cs.RetentionDays,
		MaxHistoryItems: cs.MaxHistoryItems,
		MaxStorageBytes: cs.MaxStorageBytes,
	}
}

func clipCleanupOf(result store.CleanupResult) clipCleanupResult {
	ids := result.IDs
	if ids == nil {
		ids = []int64{}
	}
	return clipCleanupResult{
		Removed: result.Removed, IDs: ids, Count: result.Removed,
		Orphans: result.Orphans, Bytes: result.Bytes, FreedBytes: result.FreedBytes,
	}
}

func (svc *clipboardService) CleanupPreview(payload map[string]any) (clipCleanupResult, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipCleanupResult{}, err
	}
	st, err := svc.db()
	if err != nil {
		return clipCleanupResult{}, err
	}
	limits := svc.cleanupLimits()
	limits.DryRun = true
	result, err := st.Cleanup(context.Background(), limits)
	if err != nil {
		return clipCleanupResult{}, fmt.Errorf("清理预检失败：%w", err)
	}
	return clipCleanupOf(result), nil
}

func (svc *clipboardService) Cleanup(payload map[string]any) (clipCleanupResult, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipCleanupResult{}, err
	}
	st, err := svc.db()
	if err != nil {
		return clipCleanupResult{}, err
	}
	result, err := st.Cleanup(context.Background(), svc.cleanupLimits())
	if err != nil {
		return clipCleanupResult{}, err
	}
	if result.Removed > 0 {
		svc.bumpRevision()
		_, _ = svc.exportPanel()
	}
	svc.emitState()
	return clipCleanupOf(result), nil
}

// —— 外部窗口 ——

func (svc *clipboardService) OpenWorkspace(payload map[string]any) (clipOK, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipOK{}, err
	}
	workspace := &workspaceService{shell: svc.shell}
	if _, err := workspace.CreateFromEntries(payload); err != nil {
		return clipOK{}, err
	}
	return clipOK{OK: true}, nil
}

func (svc *clipboardService) OpenGroup(payload map[string]any) (clipOK, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipOK{}, err
	}
	groupID, ok := clipString(payload["groupId"])
	if !ok || groupID == "" {
		return clipOK{}, errors.New("组标识无效")
	}
	workspace := &workspaceService{shell: svc.shell}
	if _, err := workspace.OpenGroup(map[string]any{"groupId": groupID}); err != nil {
		return clipOK{}, err
	}
	return clipOK{OK: true}, nil
}

func (svc *clipboardService) OpenEditor(payload map[string]any) (map[string]any, error) {
	if err := svc.authorize(payload, true); err != nil {
		return nil, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return nil, err
	}
	if svc.shell == nil {
		return nil, errors.New("编辑页还没接到 MyGo 主进程")
	}
	row, err := svc.getRow(context.Background(), id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, errors.New("记录不存在")
	}
	source, err := svc.sourceBytes(context.Background(), row)
	if err != nil {
		return nil, errors.New("这张图读不出来，可能原件已经不在了")
	}
	img, err := decodeClipImage(source)
	if err != nil {
		return nil, errors.New("这张图读不出来，可能原件已经不在了")
	}
	shell := svc.shell
	if shell.editor != nil {
		return map[string]any{"ok": true, "token": shell.editor.token}, nil
	}
	doc := &editorDoc{
		token:  newLeaseToken(),
		source: nrgbaOf(img),
		rect:   img.Bounds(),
		done:   make(chan struct{}),
	}
	shell.editor = doc
	if err := openEditorWindowFunc(shell, doc); err != nil {
		shell.editor = nil
		return nil, err
	}
	_ = svc.hideWindow()
	return map[string]any{"ok": true, "token": doc.token}, nil
}

func (svc *clipboardService) Hide(payload map[string]any) error {
	if err := svc.authorize(payload, true); err != nil {
		return err
	}
	return svc.hideWindow()
}

// ReleaseHidden 收页面回收回执：严格校验 token 与正整数代次，只有当前隐藏
// 窗口才会安排延时销毁，过期代次静默忽略。keep 只报告本次保留原因，不安排销毁。
func (svc *clipboardService) ReleaseHidden(payload map[string]any) error {
	if err := svc.authorize(payload, true); err != nil {
		return err
	}
	visibility, ok := clipInt64(payload["visibility"])
	if !ok || visibility <= 0 {
		return errors.New("隐藏代次无效")
	}
	if keepRaw, hasKeep := payload["keep"]; hasKeep {
		keep, ok := keepRaw.(string)
		if !ok || !clipReleaseKeepReasons[keep] {
			return errors.New("保留原因无效")
		}
		if _, hasResume := payload["resume"]; hasResume {
			return errors.New("保留通知不能带恢复位置")
		}
		if win := svc.window(); win != nil {
			if token, _ := payload["token"].(string); token == "" || token != win.token {
				return errors.New("剪贴板窗口已失效")
			}
			win.noteReleaseKeep(visibility, keep)
		}
		return nil
	}
	resume, err := clipResumePayload(payload)
	if err != nil {
		return err
	}
	if win := svc.window(); win != nil {
		if token, _ := payload["token"].(string); token == "" || token != win.token {
			return errors.New("剪贴板窗口已失效")
		}
		win.releaseHidden(visibility, resume)
	}
	return nil
}

func (svc *clipboardService) AckCloseRequest(payload map[string]any) (clipAck, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipAck{}, err
	}
	id, ok := clipInt64(payload["id"])
	if !ok || id <= 0 {
		return clipAck{}, errors.New("关窗回执无效")
	}
	action, _ := clipString(payload["action"])
	win := svc.window()
	if win == nil {
		return clipAck{Applied: false}, nil
	}
	applied := win.ackClose(id, action)
	if !applied {
		return clipAck{Applied: false}, nil
	}
	return clipAck{Applied: true, Action: action}, nil
}

// —— 便签墙 ——

func (svc *clipboardService) PanelList(payload map[string]any) (clipPanelList, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipPanelList{}, err
	}
	st, err := svc.db()
	if err != nil {
		return clipPanelList{}, err
	}
	rows, err := st.PanelOrdered(context.Background())
	if err != nil {
		return clipPanelList{}, err
	}
	out := make([]clipRow, 0, len(rows))
	for i := range rows {
		out = append(out, clipRowOf(&rows[i]))
	}
	return clipPanelList{Max: clipboard.PanelMax, Rows: out}, nil
}

func (svc *clipboardService) freePanelOrder(ctx context.Context) (int, error) {
	st, err := svc.db()
	if err != nil {
		return 0, err
	}
	rows, err := st.DB().QueryContext(ctx, `SELECT panel_order FROM history WHERE panel_order > 0`)
	if err != nil {
		return 0, fmt.Errorf("查询便签墙失败：%w", err)
	}
	defer rows.Close()
	used := make(map[int]bool)
	for rows.Next() {
		var order int64
		if err := rows.Scan(&order); err != nil {
			return 0, fmt.Errorf("解析便签墙失败：%w", err)
		}
		used[int(order)] = true
	}
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("遍历便签墙失败：%w", err)
	}
	for order := 1; order <= clipboard.PanelMax; order++ {
		if !used[order] {
			return order, nil
		}
	}
	return 0, nil
}

func (svc *clipboardService) panelOccupant(ctx context.Context, order int, excludeID int64) (int64, error) {
	st, err := svc.db()
	if err != nil {
		return 0, err
	}
	var occupant int64
	err = st.DB().QueryRowContext(ctx, `SELECT id FROM history WHERE panel_order = ? AND id != ?`, order, excludeID).Scan(&occupant)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("查询格位失败：%w", err)
	}
	return occupant, nil
}

func (svc *clipboardService) PanelSet(payload map[string]any) (clipPanelChange, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipPanelChange{}, err
	}
	id, err := clipIDPayload(payload, "id")
	if err != nil {
		return clipPanelChange{}, err
	}
	value, err := clipBoolPayload(payload, "value")
	if err != nil {
		return clipPanelChange{}, errors.New("便签墙参数无效")
	}
	ctx := context.Background()
	row, err := svc.getRow(ctx, id)
	if err != nil {
		return clipPanelChange{}, err
	}
	if row == nil {
		return clipPanelChange{}, errors.New("记录不存在")
	}
	st, err := svc.db()
	if err != nil {
		return clipPanelChange{}, err
	}
	changed := false
	if value {
		if row.PanelOrder > 0 {
			return clipPanelChange{Row: row, Changed: false}, nil
		}
		if _, ok := clipboard.PanelKindOf(clipboard.PanelRow{Kind: row.Kind, Files: row.Files, Text: row.Text}); !ok {
			if row.Kind == "files" {
				return clipPanelChange{}, errors.New("文件列表贴不上便签墙，先只留一张图")
			}
			return clipPanelChange{}, fmt.Errorf("这条贴不上便签墙：只有 %d 字以内的文字和图片才行", clipboard.PanelTextMax)
		}
		order, err := svc.freePanelOrder(ctx)
		if err != nil {
			return clipPanelChange{}, err
		}
		if order == 0 {
			return clipPanelChange{}, fmt.Errorf("便签墙只有 %d 格，先拿下来一条再贴", clipboard.PanelMax)
		}
		if err := st.SetPanelOrder(ctx, id, order); err != nil {
			return clipPanelChange{}, err
		}
		changed = true
	} else {
		if row.PanelOrder == 0 {
			return clipPanelChange{Row: row, Changed: false}, nil
		}
		if err := st.ClearPanelOrder(ctx, id); err != nil {
			return clipPanelChange{}, err
		}
		changed = true
	}
	if !changed {
		return clipPanelChange{Row: row, Changed: false}, nil
	}
	exported, _ := svc.exportPanel()
	after, _ := svc.getRow(ctx, id)
	return clipPanelChange{Row: after, Changed: true, Exported: exported}, nil
}

type clipLayoutItem struct {
	ID    int64
	Order int
}

func (svc *clipboardService) PanelLayout(payload map[string]any) (clipLayoutResult, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipLayoutResult{}, err
	}
	items, ok := payload["items"].([]any)
	if !ok {
		return clipLayoutResult{}, errors.New("便签墙布局无效")
	}
	ctx := context.Background()
	clean := make([]clipLayoutItem, 0, len(items))
	seenOrder := make(map[int]bool)
	for _, raw := range items {
		if raw == nil {
			continue
		}
		entry, ok := raw.(map[string]any)
		if !ok {
			return clipLayoutResult{}, errors.New("便签墙布局无效")
		}
		id, good := clipInt64(entry["id"])
		if !good || id <= 0 {
			return clipLayoutResult{}, errors.New("便签墙布局无效")
		}
		orderValue, good := clipInt64(entry["order"])
		if !good || orderValue < 1 || orderValue > clipboard.PanelMax {
			return clipLayoutResult{}, errors.New("便签墙布局无效")
		}
		order := int(orderValue)
		if seenOrder[order] {
			return clipLayoutResult{}, errors.New("便签墙布局无效")
		}
		seenOrder[order] = true
		// 先逐条校验，再统一应用：拖一次可能换位，不能中途落一半。
		row, err := svc.getRow(ctx, id)
		if err != nil {
			return clipLayoutResult{}, err
		}
		if row == nil {
			return clipLayoutResult{}, errors.New("记录不存在")
		}
		if _, ok := clipboard.PanelKindOf(clipboard.PanelRow{Kind: row.Kind, Files: row.Files, Text: row.Text}); !ok {
			return clipLayoutResult{}, errors.New("这条贴不上便签墙")
		}
		clean = append(clean, clipLayoutItem{ID: id, Order: order})
	}
	st, err := svc.db()
	if err != nil {
		return clipLayoutResult{}, err
	}
	tx, err := st.DB().BeginTx(ctx, nil)
	if err != nil {
		return clipLayoutResult{}, fmt.Errorf("开始便签墙事务失败：%w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE history SET panel_order = 0 WHERE panel_order > 0`); err != nil {
		return clipLayoutResult{}, fmt.Errorf("清空便签墙失败：%w", err)
	}
	for _, item := range clean {
		if _, err := tx.ExecContext(ctx, `UPDATE history SET panel_order = ? WHERE id = ?`, item.Order, item.ID); err != nil {
			return clipLayoutResult{}, fmt.Errorf("写入便签墙失败：%w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return clipLayoutResult{}, fmt.Errorf("提交便签墙失败：%w", err)
	}
	exported, _ := svc.exportPanel()
	rows, err := st.PanelOrdered(ctx)
	if err != nil {
		return clipLayoutResult{}, err
	}
	out := make([]clipRow, 0, len(rows))
	for i := range rows {
		out = append(out, clipRowOf(&rows[i]))
	}
	return clipLayoutResult{Rows: out, Exported: exported}, nil
}

func (svc *clipboardService) PanelCreate(payload map[string]any) (clipPanelChange, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipPanelChange{}, err
	}
	text, ok := clipString(payload["text"])
	if !ok {
		return clipPanelChange{}, errors.New("写的内容无效")
	}
	value := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"))
	if value == "" {
		return clipPanelChange{}, errors.New("写一句再贴上去嘛")
	}
	if utf8.RuneCountInString(value) > clipboard.PanelTextMax {
		return clipPanelChange{}, fmt.Errorf("一句最多 %d 字", clipboard.PanelTextMax)
	}
	ctx := context.Background()
	st, err := svc.db()
	if err != nil {
		return clipPanelChange{}, err
	}
	result, err := st.Record(ctx, store.RecordInput{
		Entries: []store.RecordEntry{{Format: "text", Bytes: clipboard.EncodeTextBytes(value)}},
		Source:  clipPanelSource,
	})
	if err != nil {
		return clipPanelChange{}, err
	}
	order, err := svc.freePanelOrder(ctx)
	if err != nil {
		return clipPanelChange{}, err
	}
	if order == 0 {
		return clipPanelChange{}, fmt.Errorf("便签墙只有 %d 格，先拿下来一条再贴", clipboard.PanelMax)
	}
	if err := st.SetPanelOrder(ctx, result.ID, order); err != nil {
		return clipPanelChange{}, err
	}
	svc.bumpRevision()
	exported, _ := svc.exportPanel()
	row, _ := svc.getRow(ctx, result.ID)
	return clipPanelChange{Row: row, Changed: true, Duplicate: result.Duplicate, Exported: exported}, nil
}

func (svc *clipboardService) PanelImage(payload map[string]any) (clipPanelChange, error) {
	if err := svc.authorize(payload, true); err != nil {
		return clipPanelChange{}, err
	}
	orderValue, ok := clipInt64(payload["order"])
	if !ok || orderValue < 1 || orderValue > clipboard.PanelMax {
		return clipPanelChange{}, errors.New("便签墙格位无效")
	}
	order := int(orderValue)
	data, err := clipBytesPayload(payload, "bytes")
	if err != nil {
		return clipPanelChange{}, err
	}
	if len(data) < 33 || len(data) > clipPanelImageMax {
		return clipPanelChange{}, errors.New("图片无效或超过 32 MB")
	}
	width, height, ok := clipPNGSize(data)
	if !ok {
		return clipPanelChange{}, errors.New("图片格式无效")
	}
	if width*height > 16_000_000 {
		return clipPanelChange{}, errors.New("图片尺寸太大")
	}
	ctx := context.Background()
	if occupant, err := svc.panelOccupant(ctx, order, 0); err != nil {
		return clipPanelChange{}, err
	} else if occupant > 0 {
		return clipPanelChange{}, fmt.Errorf("便签墙第 %d 格已被占用", order)
	}
	st, err := svc.db()
	if err != nil {
		return clipPanelChange{}, err
	}
	result, err := st.Record(ctx, store.RecordInput{
		Entries: []store.RecordEntry{{Format: "png", Bytes: data}},
		Source:  clipPanelSource,
	})
	if err != nil {
		return clipPanelChange{}, err
	}
	if err := st.SetPanelOrder(ctx, result.ID, order); err != nil {
		return clipPanelChange{}, err
	}
	svc.bumpRevision()
	exported, _ := svc.exportPanel()
	row, _ := svc.getRow(ctx, result.ID)
	return clipPanelChange{Row: row, Changed: true, Duplicate: result.Duplicate, Exported: exported}, nil
}

// —— 面板清单导出（给便签墙读的那份） ——

func (svc *clipboardService) panelImageFile(ctx context.Context, row *store.HistoryRow) (string, error) {
	var data []byte
	if row.Kind == "files" {
		for _, file := range clipboard.ImageFilesOf(row.Files) {
			info, err := os.Stat(file)
			if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > clipPanelImageMax {
				continue
			}
			read, err := os.ReadFile(file)
			if err == nil && len(read) > 0 {
				data = read
				break
			}
		}
	} else {
		content, err := svc.contentParts(ctx, row.ID)
		if err == nil {
			for _, part := range content {
				if part.Format == "png" && len(part.Bytes) > 0 {
					data = part.Bytes
					break
				}
			}
		}
	}
	if len(data) == 0 {
		return "", errors.New("这一格拿不出图")
	}
	root, err := svc.storeRoot()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, "panel-images")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	name := fmt.Sprintf("panel-%d-%s.png", row.ID, hex.EncodeToString(sum[:])[:12])
	target := filepath.Join(dir, name)
	if info, err := os.Stat(target); err == nil && info.Size() == int64(len(data)) {
		return target, nil
	}
	if err := os.WriteFile(target, data, 0o600); err != nil {
		return "", err
	}
	return target, nil
}

func clearClipPanelExport(root string) {
	_ = os.Remove(filepath.Join(root, clipboard.PanelFileName))
	dir := filepath.Join(root, "panel-images")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, "panel-") {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// exportPanel 把便签墙重写成便签墙读的清单；失败只影响同步，不影响历史。
func (svc *clipboardService) exportPanel() (*clipExport, error) {
	root, err := svc.storeRoot()
	if err != nil {
		return &clipExport{Skipped: []int64{}}, err
	}
	st, err := svc.db()
	if err != nil {
		return &clipExport{Skipped: []int64{}}, err
	}
	rows, err := st.PanelOrdered(context.Background())
	if err != nil {
		return &clipExport{Skipped: []int64{}}, err
	}
	skipped := []int64{}
	if len(rows) == 0 {
		clearClipPanelExport(root)
		return &clipExport{File: nil, Count: 0, Skipped: skipped}, nil
	}
	byOrder := make(map[int]*store.HistoryRow, len(rows))
	top := 0
	for i := range rows {
		row := &rows[i]
		order := int(row.PanelOrder)
		if order > top {
			top = order
		}
		byOrder[order] = row
	}
	if top > clipboard.PanelMax {
		top = clipboard.PanelMax
	}
	manifestRows := make([]clipboard.ManifestRow, 0, len(rows))
	for order := 1; order <= top; order++ {
		row, ok := byOrder[order]
		if !ok {
			continue
		}
		kind, supported := clipboard.PanelKindOf(clipboard.PanelRow{Kind: row.Kind, Files: row.Files, Text: row.Text})
		if !supported {
			skipped = append(skipped, row.ID)
			continue
		}
		item := clipboard.ManifestRow{
			ID: row.ID, PanelOrder: order, Kind: row.Kind,
			Text:  clipboard.PanelTextOf(clipboard.PanelRow{Kind: row.Kind, Text: row.Text}),
			Files: append([]string(nil), row.Files...),
		}
		if kind == "image" {
			file, err := svc.panelImageFile(context.Background(), row)
			if err != nil {
				skipped = append(skipped, row.ID)
				continue
			}
			item.ImagePath = file
		}
		manifestRows = append(manifestRows, item)
	}
	manifest, err := clipboard.BuildPanelManifest(manifestRows, nil)
	if err != nil || manifest == nil {
		clearClipPanelExport(root)
		return &clipExport{File: nil, Count: 0, Skipped: skipped}, nil
	}
	if err := clipboard.PublishPanel(root, manifest); err != nil {
		return &clipExport{File: nil, Count: 0, Skipped: skipped}, err
	}
	count := 0
	for _, slot := range manifest.Slots {
		if slot.Kind != "empty" {
			count++
		}
	}
	file := filepath.Join(root, clipboard.PanelFileName)
	return &clipExport{File: &file, Count: count, Skipped: skipped}, nil
}
