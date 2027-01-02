package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"goapp/internal/store"

	_ "embed"
)

// 跨图批注工作台：原版 `workspace.html` 负责画布、标注与导出渲染，
// 主进程只做四件事：把组文档与原件交出去、按基线存回、把导出分批落盘、发布到剪贴板。
// 组文档的校验与导出计划都留在页面里（core/annotation-group.js），这里不复制第二套规则。

//go:embed webworkspace.js
var webWorkspacePreloadScript string

var (
	wsStateEvent = mygo.NewEvent[map[string]any]("ws:state")
	wsCloseEvent = mygo.NewEvent[struct{}]("ws:close-request")
)

// workspaceMaxImages 与原版一致：一组至少两张、最多十六张。
const workspaceMaxImages = 16

type workspaceService struct {
	shell *webShell
}

type workspaceRecord struct {
	svc      *workspaceService
	groupID  string
	token    string
	revision int64
	sizes    map[string]store.ImageSize

	dirty       bool
	saving      bool
	saveFailed  bool
	lastSavedAt int64
	closing     bool
	export      *workspaceExport

	mu  sync.Mutex
	win *mygo.Window
}

type workspaceExport struct {
	token     string
	kind      string
	dir       string
	files     []string
	nextIndex int
	expected  int
	bytes     int
	budget    int
	published bool
	aborted   bool
}

// —— 窗口登记 ——

func (s *webShell) workspaceMu() *sync.Mutex { return &s.workspaceLock }

func (s *webShell) workspaceRecord(groupID string) *workspaceRecord {
	s.workspaceLock.Lock()
	defer s.workspaceLock.Unlock()
	return s.workspaces[groupID]
}

func (s *webShell) rememberWorkspace(record *workspaceRecord) {
	s.workspaceLock.Lock()
	defer s.workspaceLock.Unlock()
	if s.workspaces == nil {
		s.workspaces = map[string]*workspaceRecord{}
	}
	s.workspaces[record.groupID] = record
}

func (s *webShell) forgetWorkspace(groupID string) {
	s.workspaceLock.Lock()
	defer s.workspaceLock.Unlock()
	delete(s.workspaces, groupID)
}

// —— 打开 ——

// CreateFromEntries 由历史页调用：选中的几张图开成一个新组。
func (svc *workspaceService) CreateFromEntries(payload map[string]any) (map[string]any, error) {
	ids, ok := clipInt64Slice(payload["ids"])
	if !ok {
		return nil, errors.New("选中的图片无效")
	}
	if len(ids) < 2 {
		return nil, errors.New("至少选两张图片才能一起批注")
	}
	if len(ids) > workspaceMaxImages {
		return nil, fmt.Errorf("一组最多 %d 张图", workspaceMaxImages)
	}
	clip := svc.shell.clipboard()
	st, err := clip.db()
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	type picked struct {
		hash string
		w, h int
	}
	var images []picked
	seen := map[int64]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		row, err := clip.getRow(ctx, id)
		if err != nil {
			return nil, err
		}
		if row == nil {
			return nil, errors.New("选中的记录已经不在了，刷新一下再试")
		}
		if row.Kind != "image" || row.AssetHash == nil || *row.AssetHash == "" {
			return nil, errors.New("只有静态图片能进批注组")
		}
		hash := *row.AssetHash
		sizes, err := st.AssetSizes(ctx, []string{hash})
		if err != nil {
			return nil, fmt.Errorf("这张图的原件读不出来：%w", err)
		}
		size, ok := sizes[hash]
		if !ok || size.W <= 0 || size.H <= 0 {
			return nil, errors.New("这张图还没有可用的尺寸信息")
		}
		images = append(images, picked{hash: hash, w: size.W, h: size.H})
	}
	if len(images) < 2 {
		return nil, errors.New("至少选两张图片才能一起批注")
	}
	now := time.Now()
	sizeList := make([]workspaceSize, 0, len(images))
	for _, image := range images {
		sizeList = append(sizeList, workspaceSize{W: image.w, H: image.h})
	}
	frames := layoutWorkspaceFrames(sizeList)
	groupID := "group_" + strconv.FormatInt(now.UnixMilli(), 36) + shortToken(4)
	items := make([]any, 0, len(images))
	hashes := make([]string, 0, len(images))
	seenHash := map[string]bool{}
	for index, image := range images {
		items = append(items, map[string]any{
			"id":        shortToken(24),
			"assetHash": image.hash,
			"name":      fmt.Sprintf("图%d", index+1),
			"width":     image.w,
			"height":    image.h,
			"frame":     frames[index],
			"masks":     []any{},
		})
		if !seenHash[image.hash] {
			seenHash[image.hash] = true
			hashes = append(hashes, image.hash)
		}
	}
	title := "批注组-" + workspaceStamp(now)
	doc := map[string]any{
		"schemaVersion": 1,
		"id":            groupID,
		"title":         title,
		"revision":      0,
		"images":        items,
		"notes":         []any{},
		"relations":     []any{},
		"comment":       "",
		"view":          map[string]any{"panX": 0, "panY": 0, "zoom": 1},
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if _, err := st.CreateGroup(ctx, groupID, title, encoded, hashes); err != nil {
		return nil, err
	}
	return svc.openRecord(groupID)
}

// OpenGroup 由剪贴板页调用：打开一组已有的批注组。
func (svc *workspaceService) OpenGroup(payload map[string]any) (map[string]any, error) {
	groupID, _ := payload["groupId"].(string)
	if !workspaceIDPattern(groupID) {
		return nil, errors.New("组标识无效")
	}
	return svc.openRecord(groupID)
}

func (svc *workspaceService) openRecord(groupID string) (map[string]any, error) {
	if existing := svc.shell.workspaceRecord(groupID); existing != nil {
		existing.show()
		return map[string]any{"groupId": groupID}, nil
	}
	record, err := svc.load(groupID)
	if err != nil {
		return nil, err
	}
	if err := svc.shell.openWorkspaceWindow(record); err != nil {
		svc.shell.forgetWorkspace(groupID)
		return nil, err
	}
	return map[string]any{"groupId": groupID}, nil
}

func (svc *workspaceService) load(groupID string) (*workspaceRecord, error) {
	st, err := svc.shell.clipboard().db()
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	row, err := st.GetGroup(ctx, groupID)
	if err != nil {
		if errors.Is(err, store.ErrGroupNotFound) {
			return nil, errors.New("这个批注组已经不在了")
		}
		return nil, err
	}
	hashes, err := st.GroupAssetHashes(ctx, groupID)
	if err != nil {
		return nil, err
	}
	sizes, err := st.AssetSizes(ctx, hashes)
	if err != nil {
		return nil, errors.New("组里有图片的原件已不可读，拒绝打开")
	}
	record := &workspaceRecord{
		svc:      svc,
		groupID:  groupID,
		token:    newLeaseToken(),
		revision: row.Revision,
		sizes:    sizes,
	}
	svc.shell.rememberWorkspace(record)
	return record, nil
}

// —— 窗口 ——

func (s *webShell) openWorkspaceWindow(record *workspaceRecord) error {
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           "截个图 · 批注组",
		Width:           1180,
		Height:          820,
		MinWidth:        860,
		MinHeight:       600,
		BackgroundColor: "light-dark(#fbf8f2, #17231f)",
		URL:             "/renderer/workspace.html?token=" + record.token,
		Page: mygo.PageOptions{
			PreloadScript: webWorkspacePreloadScript,
			DevTools:      mygo.DevToolsEnabled,
		},
	})
	if win == nil {
		return errors.New("批注组窗口创建失败")
	}
	record.mu.Lock()
	record.win = win
	record.mu.Unlock()
	win.OnClose(func(e *mygo.CloseEvent) {
		// 还有没落定的改动：先问页面，别静默丢稿。
		record.mu.Lock()
		busy := record.closing
		dirty := record.dirty || record.saving || record.saveFailed
		record.mu.Unlock()
		if busy || !dirty {
			return
		}
		e.PreventDefault()
		if page := win.Page(); page != nil {
			_ = wsCloseEvent.EmitPage(page, struct{}{})
		}
	})
	win.OnClosed(func() { s.forgetWorkspace(record.groupID) })
	win.Page().OnDOMReady(func() { record.pushState() })
	// 自检时只建不显：验证要跑，但不在人屏幕上弹窗。
	if !s.quietUI {
		win.Show()
	}
	return nil
}

func (record *workspaceRecord) show() {
	record.mu.Lock()
	win := record.win
	record.mu.Unlock()
	if win == nil || win.IsDestroyed() {
		return
	}
	win.Show()
	win.Focus()
	record.pushState()
}

func (record *workspaceRecord) pushState() {
	record.mu.Lock()
	win := record.win
	record.mu.Unlock()
	if win == nil || win.IsDestroyed() {
		return
	}
	state, err := record.state()
	if err != nil {
		return
	}
	if page := win.Page(); page != nil {
		_ = wsStateEvent.EmitPage(page, state)
	}
}

func (record *workspaceRecord) state() (map[string]any, error) {
	st, err := record.svc.shell.clipboard().db()
	if err != nil {
		return nil, err
	}
	row, err := st.GetGroup(context.Background(), record.groupID)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(row.Document, &doc); err != nil {
		return nil, errors.New("组文档坏了，打不开")
	}
	record.mu.Lock()
	defer record.mu.Unlock()
	return record.stateViewLocked(doc), nil
}

// stateViewLocked 用已解码的组文档拼出页面状态；调用方持 record.mu。
func (record *workspaceRecord) stateViewLocked(doc map[string]any) map[string]any {
	images := make([]map[string]any, 0)
	if list, ok := doc["images"].([]any); ok {
		for _, entry := range list {
			image, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			images = append(images, map[string]any{
				"id":        image["id"],
				"name":      image["name"],
				"assetHash": image["assetHash"],
				"width":     image["width"],
				"height":    image["height"],
			})
		}
	}
	return map[string]any{
		"groupId":     record.groupID,
		"title":       doc["title"],
		"revision":    record.revision,
		"document":    doc,
		"saving":      record.saving,
		"saveFailed":  record.saveFailed,
		"lastSavedAt": record.lastSavedAt,
		"images":      images,
	}
}

func (record *workspaceRecord) page() *mygo.Page {
	record.mu.Lock()
	defer record.mu.Unlock()
	if record.win == nil || record.win.IsDestroyed() {
		return nil
	}
	return record.win.Page()
}

// —— 页面动作 ——

// evalOnMain 在 UI 线程上执行页面脚本：从后台 goroutine 直接调 Eval 会让窗口子系统退出。
func evalOnMain(page *mygo.Page, script string) (any, error) {
	var (
		value any
		err   error
	)
	mygo.RunOnMain(func() { value, err = page.Eval(script) })
	return value, err
}

// clipToken 取页面带上来的窗口令牌。
func clipToken(payload map[string]any) string {
	token, _ := payload["token"].(string)
	return token
}

func (svc *workspaceService) find(token string) *workspaceRecord {
	if token == "" {
		return nil
	}
	for _, record := range svc.shell.allWorkspaces() {
		if record.token == token {
			return record
		}
	}
	return nil
}

func (svc *workspaceService) State(payload map[string]any) (map[string]any, error) {
	record := svc.find(clipToken(payload))
	if record == nil {
		return nil, errors.New("这个批注组窗口已失效")
	}
	return record.state()
}

// Asset 交出一张原件：只认这组登记过的哈希。
func (svc *workspaceService) Asset(payload map[string]any) (string, error) {
	record := svc.find(clipToken(payload))
	if record == nil {
		return "", errors.New("这个批注组窗口已失效")
	}
	assetHash, _ := payload["assetHash"].(string)
	if assetHash == "" {
		return "", errors.New("这张图不属于当前组")
	}
	if _, ok := record.sizes[assetHash]; !ok {
		return "", errors.New("这张图不属于当前组")
	}
	st, err := svc.shell.clipboard().db()
	if err != nil {
		return "", err
	}
	data, err := st.Blobs().Read(context.Background(), assetHash)
	if err != nil {
		return "", errors.New("这张图的原件读不出来")
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// Save 按基线存一版：基线不匹配就拒绝，不拿旧稿盖新稿。
func (svc *workspaceService) Save(payload map[string]any) (map[string]any, error) {
	record := svc.find(clipToken(payload))
	if record == nil {
		return nil, errors.New("这个批注组窗口已失效")
	}
	baseRevision := int64(jsonInt(payload["baseRevision"]))
	doc, ok := payload["document"].(map[string]any)
	if !ok || doc == nil {
		return nil, errors.New("组文档无效")
	}
	if id, _ := doc["id"].(string); id != record.groupID {
		return nil, errors.New("组文档与窗口不一致")
	}
	record.mu.Lock()
	busy := record.saving
	known := record.revision
	record.mu.Unlock()
	if busy {
		return nil, errors.New("上一次保存还没完成")
	}
	if baseRevision < 0 || baseRevision != known {
		return nil, errors.New("这个批注组已经在别处更新过，请重新打开")
	}
	// 页面新加进来的图必须先在本组尺寸表里有权威条目，不让页面自带尺寸蒙混。
	hashes := make([]string, 0)
	seen := map[string]bool{}
	if list, ok := doc["images"].([]any); ok {
		for _, entry := range list {
			image, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			hash, _ := image["assetHash"].(string)
			if hash == "" {
				return nil, errors.New("组文档里有无效图片")
			}
			if _, ok := record.sizes[hash]; !ok {
				return nil, errors.New("组文档引用了当前组之外的原件")
			}
			if !seen[hash] {
				seen[hash] = true
				hashes = append(hashes, hash)
			}
		}
	}
	// 版本号由落库决定，页面那份 revision 不必回写。
	doc["revision"] = known
	encoded, err := json.Marshal(doc)
	if err != nil {
		return nil, errors.New("组文档无法编码")
	}
	title, _ := doc["title"].(string)
	record.mu.Lock()
	record.saving = true
	record.saveFailed = false
	record.mu.Unlock()
	st, err := svc.shell.clipboard().db()
	if err != nil {
		record.mu.Lock()
		record.saving = false
		record.saveFailed = true
		record.mu.Unlock()
		return nil, err
	}
	revision, err := st.SaveGroup(context.Background(), record.groupID, baseRevision, title, encoded, hashes)
	if err != nil {
		record.mu.Lock()
		record.saving = false
		record.saveFailed = true
		record.dirty = true
		record.mu.Unlock()
		record.pushState()
		if errors.Is(err, store.ErrGroupRevisionConflict) {
			return nil, errors.New("这个批注组已经在别处更新过，请重新打开")
		}
		return nil, err
	}
	record.mu.Lock()
	record.saving = false
	record.revision = revision
	record.dirty = false
	record.lastSavedAt = time.Now().UnixMilli()
	savedAt := record.lastSavedAt
	// SaveGroup 的 CAS 成功且返回了本次落库版本：本次刚编码的 doc 就是库里该版本的内容，
	// 只在这一步用它拼一次推送状态，不存字段、不留引用；之后任何 state() 仍读库解码。
	view := record.stateViewLocked(doc)
	record.mu.Unlock()
	record.emitStateView(view)
	return map[string]any{"revision": revision, "savedAt": savedAt}, nil
}

// emitStateView 把已拼好的状态推给本窗口页面；不持有文档引用。
func (record *workspaceRecord) emitStateView(view map[string]any) {
	record.mu.Lock()
	win := record.win
	record.mu.Unlock()
	if win == nil || win.IsDestroyed() {
		return
	}
	if page := win.Page(); page != nil {
		_ = wsStateEvent.EmitPage(page, view)
	}
}

func (svc *workspaceService) Dirty(payload map[string]any) (map[string]any, error) {
	record := svc.find(clipToken(payload))
	if record == nil {
		return nil, errors.New("这个批注组窗口已失效")
	}
	record.mu.Lock()
	record.dirty, _ = payload["dirty"].(bool)
	record.mu.Unlock()
	return map[string]any{"ok": true}, nil
}

// ForceClose 由页面在确认后调用：真关窗。
func (svc *workspaceService) ForceClose(payload map[string]any) (map[string]any, error) {
	record := svc.find(clipToken(payload))
	if record == nil {
		return nil, errors.New("这个批注组窗口已失效")
	}
	record.mu.Lock()
	record.closing = true
	win := record.win
	record.mu.Unlock()
	if win != nil && !win.IsDestroyed() {
		win.Close()
	}
	return map[string]any{"ok": true}, nil
}

func (svc *workspaceService) Hide(payload map[string]any) (map[string]any, error) {
	record := svc.find(clipToken(payload))
	if record == nil {
		return nil, errors.New("这个批注组窗口已失效")
	}
	record.mu.Lock()
	win := record.win
	record.mu.Unlock()
	if win != nil && !win.IsDestroyed() {
		win.Hide()
	}
	return map[string]any{"ok": true}, nil
}

// CopyNotes 只把说明文字放进剪贴板。
func (svc *workspaceService) CopyNotes(payload map[string]any) (map[string]any, error) {
	record := svc.find(clipToken(payload))
	if record == nil {
		return nil, errors.New("这个批注组窗口已失效")
	}
	text, err := record.notesText()
	if err != nil {
		return nil, err
	}
	if err := clipboardWrite(transfer.New(transfer.NewItem(transfer.Bytes(transfer.Text, []byte(text))))); err != nil {
		return nil, errors.New("复制说明失败：" + err.Error())
	}
	return map[string]any{"ok": true}, nil
}

// notesText 让页面用它自己的规则拼说明文字，主进程不再实现一遍。
func (record *workspaceRecord) notesText() (string, error) {
	st, err := record.svc.shell.clipboard().db()
	if err != nil {
		return "", err
	}
	row, err := st.GetGroup(context.Background(), record.groupID)
	if err != nil {
		return "", err
	}
	page := record.page()
	if page == nil {
		return "", errors.New("批注组窗口已关闭")
	}
	var doc any
	if err := json.Unmarshal(row.Document, &doc); err != nil {
		return "", errors.New("组文档坏了")
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	script := fmt.Sprintf(`(function(){try{return JSON.stringify(window.AnnotationGroup.buildNotesText(%s,{now:new Date()}));}catch(error){return JSON.stringify({__error:String(error&&error.message||error)});}})()`, string(encoded))
	value, err := evalOnMain(page, script)
	if err != nil {
		return "", errors.New("拼说明文字失败：" + err.Error())
	}
	text, ok := value.(string)
	if !ok || text == "" {
		return "", errors.New("拼说明文字失败")
	}
	var probe map[string]any
	if json.Unmarshal([]byte(text), &probe) == nil {
		if message, ok := probe["__error"].(string); ok {
			return "", errors.New(message)
		}
	}
	var result string
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		return "", errors.New("拼说明文字失败")
	}
	return result, nil
}

// —— 导出 ——

// ExportBegin 冻结落库版本、算出导出计划、建好目录，再等页一批一批交图。
func (svc *workspaceService) ExportBegin(payload map[string]any) (map[string]any, error) {
	record := svc.find(clipToken(payload))
	if record == nil {
		return nil, errors.New("这个批注组窗口已失效")
	}
	kind, _ := payload["kind"].(string)
	if kind != "copy" && kind != "save" && kind != "contact" {
		return nil, errors.New("导出方式无效")
	}
	record.mu.Lock()
	busy := record.export != nil
	win := record.win
	record.mu.Unlock()
	if busy {
		return nil, errors.New("上一次导出还没结束")
	}
	st, err := svc.shell.clipboard().db()
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	row, err := st.GetGroup(ctx, record.groupID)
	if err != nil {
		return nil, err
	}
	hashes, err := st.GroupAssetHashes(ctx, record.groupID)
	if err != nil {
		return nil, err
	}
	sizes, err := st.AssetSizes(ctx, hashes)
	if err != nil {
		return nil, errors.New("组里有图片的原件已不可读，拒绝导出")
	}
	plan, err := record.exportPlan(row.Document, sizes)
	if err != nil {
		return nil, err
	}
	var dir string
	if kind == "save" {
		picked, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:            win,
			Title:             "保存整组批注图片",
			ButtonLabel:       "用这个文件夹",
			Directory:         true,
			CreateDirectories: true,
		})
		if err != nil {
			return nil, err
		}
		if len(picked) == 0 {
			return map[string]any{"canceled": true}, nil
		}
		dir = filepath.Join(picked[0], "截个图批注-"+workspaceStamp(time.Now()))
		if err := os.MkdirAll(picked[0], 0o755); err != nil {
			return nil, err
		}
		if err := os.Mkdir(dir, 0o755); err != nil {
			if !os.IsExist(err) {
				return nil, err
			}
			dir = dir + "-" + shortToken(4)
			if err := os.Mkdir(dir, 0o755); err != nil {
				return nil, err
			}
		}
	} else {
		root := filepath.Join(os.TempDir(), "jiegetu-workspace")
		dir = filepath.Join(root, shortToken(8))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	files := 0
	if list, ok := plan["files"].([]any); ok {
		files = len(list)
	}
	expected := files
	if kind == "contact" {
		expected = 1
	} else if expected == 0 {
		expected = 1
	}
	budget := 512 << 20
	if budgets, ok := plan["budgets"].(map[string]any); ok {
		key := "copyBatchBytes"
		if kind == "save" {
			key = "saveBatchBytes"
		}
		if value := jsonInt(budgets[key]); value > 0 {
			budget = value
		}
	}
	export := &workspaceExport{
		token:    newLeaseToken(),
		kind:     kind,
		dir:      dir,
		expected: expected,
		budget:   budget,
	}
	record.mu.Lock()
	record.export = export
	record.mu.Unlock()
	return map[string]any{"token": export.token, "plan": plan, "canceled": false}, nil
}

// exportPlan 让页面算计划：文件命名、总览尺寸、预演预算都归 core/annotation-group.js。
func (record *workspaceRecord) exportPlan(document []byte, sizes map[string]store.ImageSize) (map[string]any, error) {
	page := record.page()
	if page == nil {
		return nil, errors.New("批注组窗口已关闭")
	}
	var doc any
	if err := json.Unmarshal(document, &doc); err != nil {
		return nil, errors.New("组文档坏了")
	}
	type sizeEntry struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	}
	table := make(map[string]sizeEntry, len(sizes))
	for hash, size := range sizes {
		table[hash] = sizeEntry{Width: size.W, Height: size.H}
	}
	docJSON, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	sizeJSON, err := json.Marshal(table)
	if err != nil {
		return nil, err
	}
	script := fmt.Sprintf(`(function(){try{return JSON.stringify(window.AnnotationGroup.planExport(%s,%s,{now:new Date()}));}catch(error){return JSON.stringify({__error:String(error&&error.message||error)});}})()`, string(docJSON), string(sizeJSON))
	value, err := evalOnMain(page, script)
	if err != nil {
		return nil, errors.New("算导出计划失败：" + err.Error())
	}
	text, ok := value.(string)
	if !ok || text == "" {
		return nil, errors.New("算导出计划失败")
	}
	var plan map[string]any
	if err := json.Unmarshal([]byte(text), &plan); err != nil {
		return nil, errors.New("算导出计划失败")
	}
	if message, ok := plan["__error"].(string); ok {
		return nil, errors.New(message)
	}
	return plan, nil
}

// ExportPart 收一批图：按计划里的文件名落盘，不信任页面给的名字。
func (svc *workspaceService) ExportPart(payload map[string]any) (map[string]any, error) {
	record := svc.find(clipToken(payload))
	batchToken, _ := payload["batch"].(string)
	index := jsonInt(payload["index"])
	encoded, _ := payload["bytes"].(string)
	if record == nil {
		return nil, errors.New("这个批注组窗口已失效")
	}
	record.mu.Lock()
	export := record.export
	record.mu.Unlock()
	if export == nil || export.token != batchToken {
		return nil, errors.New("这次导出已经结束")
	}
	if export.aborted {
		return nil, errors.New("这次导出已经停止")
	}
	if index < 0 || index >= export.expected {
		return nil, errors.New("导出序号无效")
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) == 0 {
		return nil, errors.New("导出内容为空")
	}
	if !isPNGBytes(raw) {
		return nil, errors.New("导出内容不是 PNG")
	}
	if export.bytes+len(raw) > export.budget {
		return nil, errors.New("这次导出超过了体积上限")
	}
	name := fmt.Sprintf("%02d.png", index+1)
	if export.kind == "contact" {
		name = "对照.png"
	}
	target := filepath.Join(export.dir, filepath.Base(name))
	if err := os.WriteFile(target, raw, 0o644); err != nil {
		return nil, errors.New("写入导出文件失败：" + err.Error())
	}
	export.files = append(export.files, target)
	export.bytes += len(raw)
	export.nextIndex++
	return map[string]any{"ok": true, "written": export.nextIndex}, nil
}

// ExportDone 收尾：保存就结束，复制与对照图把成品交给剪贴板。
func (svc *workspaceService) ExportDone(payload map[string]any) (map[string]any, error) {
	record := svc.find(clipToken(payload))
	batchToken, _ := payload["batch"].(string)
	if record == nil {
		return nil, errors.New("这个批注组窗口已失效")
	}
	record.mu.Lock()
	export := record.export
	if export != nil && export.token == batchToken {
		record.export = nil
	}
	record.mu.Unlock()
	if export == nil || export.token != batchToken {
		return nil, errors.New("这次导出已经结束")
	}
	if len(export.files) == 0 {
		return nil, errors.New("这次导出没有交出任何文件")
	}
	if export.kind == "save" {
		return map[string]any{"ok": true, "written": true, "files": len(export.files), "directory": export.dir}, nil
	}
	text := ""
	if export.kind == "copy" {
		text, _ = record.notesText()
	}
	items := make([]transfer.Item, 0, len(export.files)+1)
	files, err := transfer.FileData(export.files...)
	if err != nil {
		return nil, errors.New("发布到剪贴板失败：" + err.Error())
	}
	items = append(items, files.Items()...)
	if text != "" {
		items = append(items, transfer.NewItem(transfer.Bytes(transfer.Text, []byte(text))))
	}
	if err := clipboardWrite(transfer.New(items...)); err != nil {
		return nil, errors.New("发布到剪贴板失败：" + err.Error())
	}
	export.published = true
	return map[string]any{"ok": true, "written": true, "published": true, "files": len(export.files)}, nil
}

// ExportAbort 停一次导出：没发布就把写过的东西删干净。
func (svc *workspaceService) ExportAbort(payload map[string]any) (map[string]any, error) {
	record := svc.find(clipToken(payload))
	batchToken, _ := payload["batch"].(string)
	if record == nil {
		return nil, errors.New("这个批注组窗口已失效")
	}
	record.mu.Lock()
	export := record.export
	if export != nil && export.token == batchToken {
		record.export = nil
	}
	record.mu.Unlock()
	if export == nil || export.token != batchToken {
		return map[string]any{"aborted": true, "published": false}, nil
	}
	export.aborted = true
	if export.published {
		return map[string]any{"aborted": false, "published": true}, nil
	}
	if export.kind != "save" {
		_ = os.RemoveAll(export.dir)
	}
	return map[string]any{"aborted": true, "published": false}, nil
}

// —— 小工具 ——

func workspaceIDPattern(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, ch := range id {
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9', ch == '_', ch == '-':
		default:
			return false
		}
	}
	return true
}

// shortToken 用租约令牌的同一条随机源，取前 n 个十六进制字符。
func shortToken(n int) string {
	token := newLeaseToken()
	for len(token) < n {
		token += newLeaseToken()
	}
	return token[:n]
}

// workspaceStamp 与原版 formatStamp 一致：2026-12-07 21-30。
func workspaceStamp(now time.Time) string {
	return now.Format("2006-01-02 15-04")
}

type workspaceSize struct{ W, H int }

func images2sizes(list []struct {
	hash string
	w    int
	h    int
}) []workspaceSize {
	out := make([]workspaceSize, 0, len(list))
	for _, item := range list {
		out = append(out, workspaceSize{W: item.w, H: item.h})
	}
	return out
}

// layoutWorkspaceFrames 照原版摆位：两列、每列最多 1400 逻辑像素、列宽 520。
func layoutWorkspaceFrames(sizes []workspaceSize) []map[string]any {
	const gapX, gapY, colW, maxColH = 80, 90, 520, 1400
	columns := [2]float64{}
	col := 0
	frames := make([]map[string]any, 0, len(sizes))
	for _, size := range sizes {
		if size.W <= 0 || size.H <= 0 {
			frames = append(frames, map[string]any{"x": 0, "y": 0, "width": 1, "height": 1})
			continue
		}
		scale := float64(colW) / float64(size.W)
		if scale > 1 {
			scale = 1
		}
		width := float64(size.W) * scale
		height := float64(size.H) * scale
		if col == 0 && columns[0] > 0 && columns[0]+height > maxColH {
			col = 1
		}
		frames = append(frames, map[string]any{
			"x":      float64(col * (colW + gapX)),
			"y":      columns[col],
			"width":  roundTo2(width),
			"height": roundTo2(height),
		})
		columns[col] += height + gapY
	}
	return frames
}

func roundTo2(value float64) float64 {
	return float64(int(value*100+0.5)) / 100
}

func (s *webShell) allWorkspaces() []*workspaceRecord {
	s.workspaceLock.Lock()
	defer s.workspaceLock.Unlock()
	out := make([]*workspaceRecord, 0, len(s.workspaces))
	for _, record := range s.workspaces {
		out = append(out, record)
	}
	return out
}
