package clipboard

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// 面板状态模型：筛选、搜索去抖、分页、选中与动作意图。
//
// 这里只有纯规则：不连数据库、不读文件系统、不写任何状态。收藏/置顶/备注/
// 标签只产出「要对哪条做什么」的 PanelIntent，落库由调用方按自己的契约执行。

const (
	// PanelKindAll 是「全部」筛选；归一后用空串表示不过滤。
	PanelKindAll   = "all"
	PanelKindText  = "text"
	PanelKindLink  = "link"
	PanelKindImage = "image"
	PanelKindFiles = "files"

	// PanelNoteMax 与 store.SetNote 一致：备注按 UTF-16 code units 计长。
	PanelNoteMax = 4000
	// PanelTagMax 与 store.SetTags 一致：单个标签按 UTF-16 code units 计长。
	PanelTagMax = 40
	// PanelTagCountMax 与 store.SetTags 一致：一次最多替换成这么多标签。
	PanelTagCountMax = 20
)

// panelKindLabels 与 panelKindValues 下标一一对应，供分段控件使用。
var (
	panelKindLabels = []string{"全部", "文字", "网址", "图片", "文件"}
	panelKindValues = []string{"", PanelKindText, PanelKindLink, PanelKindImage, PanelKindFiles}
)

// PanelKindLabels 返回筛选分段的文案，顺序即分段下标。
func PanelKindLabels() []string { return append([]string(nil), panelKindLabels...) }

// PanelKindAt 返回第 index 个筛选的 kind 值；越界返回 false。
func PanelKindAt(index int) (string, bool) {
	if index < 0 || index >= len(panelKindValues) {
		return "", false
	}
	return panelKindValues[index], true
}

// PanelKindIndex 返回 kind 的分段下标；非法值回落到「全部」。
func PanelKindIndex(kind string) int {
	normalized, err := NormalizePanelKind(kind)
	if err != nil {
		return 0
	}
	for i, value := range panelKindValues {
		if value == normalized {
			return i
		}
	}
	return 0
}

// PanelKindValid 报告 kind 是否是受支持的筛选值（含「全部」与空串）。
func PanelKindValid(kind string) bool {
	switch kind {
	case "", PanelKindAll, PanelKindText, PanelKindLink, PanelKindImage, PanelKindFiles:
		return true
	default:
		return false
	}
}

// NormalizePanelKind 把「全部」与空串统一成空串（不过滤），非法值报错。
func NormalizePanelKind(kind string) (string, error) {
	if kind == PanelKindAll {
		kind = ""
	}
	if !PanelKindValid(kind) {
		return "", fmt.Errorf("筛选类型无效：%s", kind)
	}
	return kind, nil
}

// PanelFilter 是列表的筛选条件。Kind 为空表示全部；Query 是去抖后的查询。
type PanelFilter struct {
	Kind  string
	Query string
}

// NormalizePanelFilter 校验并归一筛选条件。
func NormalizePanelFilter(filter PanelFilter) (PanelFilter, error) {
	kind, err := NormalizePanelKind(filter.Kind)
	if err != nil {
		return PanelFilter{}, err
	}
	return PanelFilter{Kind: kind, Query: strings.TrimFunc(filter.Query, isLegacyWhitespace)}, nil
}

// PanelItem 是面板一行的只读形状，字段取自 store.HistoryRow，不持有指针。
type PanelItem struct {
	ID         int64
	Kind       string
	Source     string
	SourcePath string
	Text       string
	Preview    string
	Files      []string
	Width      int64
	Height     int64
	ThumbHash  string
	Note       string
	Favorite   bool
	Pinned     bool
	PanelOrder int64
	CreatedAt  int64
	LastUsedAt int64
	Tags       []string
}

// Mark 给出列表缩略图上的单字标记，与旧版一致。
func (it PanelItem) Mark() string {
	switch it.Kind {
	case PanelKindText:
		return "字"
	case PanelKindLink:
		return "链"
	case PanelKindImage:
		return "图"
	case PanelKindFiles:
		return "件"
	default:
		return "字"
	}
}

// Summary 给出列表摘要：文件行列文件名与条数，图片只说图片，其余用预览或原文。
func (it PanelItem) Summary() string {
	switch it.Kind {
	case PanelKindFiles:
		if len(it.Files) > 0 {
			return fmt.Sprintf("%d 个文件 · %s", len(it.Files), PanelBaseName(it.Files[0]))
		}
		return "文件列表"
	case PanelKindImage:
		return "图片"
	default:
		text := it.Preview
		if text == "" {
			text = it.Text
		}
		if strings.TrimSpace(text) == "" {
			return "（没有文字）"
		}
		return text
	}
}

// HasThumb 报告这一行是否可能有缩略图（纯图，或带封面指纹的条目）。
func (it PanelItem) HasThumb() bool { return it.Kind == PanelKindImage || it.ThumbHash != "" }

// PanelBaseName 只取路径最后一段，同时认 \ 与 /。
func PanelBaseName(path string) string {
	if path == "" {
		return ""
	}
	cut := strings.LastIndexAny(path, `\/`)
	if cut < 0 {
		return path
	}
	return path[cut+1:]
}

// PanelSourceLabel 给出来源显示名：去掉 .exe 后缀，空来源显示「来源未知」。
func PanelSourceLabel(source string) string {
	name := strings.TrimFunc(source, isLegacyWhitespace)
	if len(name) > 4 && strings.EqualFold(name[len(name)-4:], ".exe") {
		name = name[:len(name)-4]
	}
	if name == "" {
		return "来源未知"
	}
	return name
}

// SplitPanelTagInput 把逗号分隔的标签输入切成候选，交给 NormalizePanelTags 校验。
func SplitPanelTagInput(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == '，' })
}

// FilterPanelItems 按筛选条件过滤：kind 精确匹配，查询在预览/原文/备注/来源/
// 来源路径/标签里做大小写不敏感的子串匹配。空查询不过滤。
func FilterPanelItems(rows []PanelItem, filter PanelFilter) []PanelItem {
	kind := filter.Kind
	if kind == PanelKindAll {
		kind = ""
	}
	query := strings.ToLower(strings.TrimFunc(filter.Query, isLegacyWhitespace))
	out := make([]PanelItem, 0, len(rows))
	for _, row := range rows {
		if kind != "" && row.Kind != kind {
			continue
		}
		if query != "" && !panelQueryMatches(row, query) {
			continue
		}
		out = append(out, row)
	}
	return out
}

func panelQueryMatches(row PanelItem, lowerQuery string) bool {
	fields := [5]string{row.Preview, row.Text, row.Note, row.Source, row.SourcePath}
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), lowerQuery) {
			return true
		}
	}
	for _, tag := range row.Tags {
		if strings.Contains(strings.ToLower(tag), lowerQuery) {
			return true
		}
	}
	return false
}

// PanelPage 是一次分页的结果：Items 为当前页，其余为窗口信息。
type PanelPage struct {
	Items    []PanelItem
	Total    int64
	Page     int
	PageSize int
	Pages    int
	Offset   int
}

// PanelWindow 按总数算页窗：每页条数缺省用 PageSize，越界页夹回最后一页，
// 空库固定第 1 页。total 为负报错。
func PanelWindow(total int64, page, pageSize int) (PanelPage, error) {
	if total < 0 {
		return PanelPage{}, errors.New("总数无效")
	}
	if pageSize < 1 {
		pageSize = PageSize
	}
	pages := int((total + int64(pageSize) - 1) / int64(pageSize))
	if pages < 1 {
		pages = 1
	}
	if page < 1 {
		page = 1
	}
	if page > pages {
		page = pages
	}
	return PanelPage{Total: total, Page: page, PageSize: pageSize, Pages: pages, Offset: (page - 1) * pageSize}, nil
}

// PaginatePanelItems 先按总数分页，再切出当前页；偏移越界时给出空页。
func PaginatePanelItems(rows []PanelItem, page, pageSize int) (PanelPage, error) {
	window, err := PanelWindow(int64(len(rows)), page, pageSize)
	if err != nil {
		return PanelPage{}, err
	}
	start := window.Offset
	if start > len(rows) {
		start = len(rows)
	}
	end := len(rows)
	if window.PageSize < end-start {
		end = start + window.PageSize
	}
	window.Items = append([]PanelItem(nil), rows[start:end]...)
	return window, nil
}

// PanelSearch 是搜索框的去抖状态：Type 记下原始输入，QueryAt 在超过 Delay
// 后给出可提交的查询。now 以毫秒计，便于测试注入固定时钟。
type PanelSearch struct {
	// Raw 是输入框当前文本，Query 是最近一次提交的查询。
	Raw   string
	Query string
	// Delay 是去抖时长，零值用 200ms。
	Delay time.Duration

	now     func() int64
	typedAt int64
	typed   bool
}

// NewPanelSearch 建立去抖状态；now 为 nil 时用当前 Unix 毫秒。
func NewPanelSearch(now func() int64) PanelSearch {
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	return PanelSearch{Delay: 200 * time.Millisecond, now: now}
}

// Type 记下一次输入；at 为当前毫秒。
func (s *PanelSearch) Type(raw string, at int64) {
	s.Raw = raw
	s.typedAt = at
	s.typed = true
}

// QueryAt 在去抖到期后返回新的查询与 true；未到期、或查询没变时返回 false。
func (s *PanelSearch) QueryAt(at int64) (string, bool) {
	if !s.typed {
		return s.Query, false
	}
	delay := s.Delay
	if delay <= 0 {
		delay = 200 * time.Millisecond
	}
	if time.Duration(at-s.typedAt)*time.Millisecond < delay {
		return s.Query, false
	}
	next := strings.TrimFunc(s.Raw, isLegacyWhitespace)
	if next == s.Query {
		return s.Query, false
	}
	s.Query = next
	return next, true
}

// Flush 立即把当前输入提交为查询（回车或点搜索时用）。
func (s *PanelSearch) Flush() {
	s.Query = strings.TrimFunc(s.Raw, isLegacyWhitespace)
	s.typed = false
}

// Now 返回注入的时钟；没注入时取当前 Unix 毫秒。
func (s *PanelSearch) Now() int64 {
	if s.now == nil {
		return time.Now().UnixMilli()
	}
	return s.now()
}

// PanelState 是面板的状态模型：全量条目 + 筛选 + 页码 + 选中 + 搜索去抖。
// 调用方在动作后更新 All，Data 总是按当前条件重算。
type PanelState struct {
	All        []PanelItem
	Filter     PanelFilter
	Page       int
	PageSize   int
	SelectedID int64
	Search     PanelSearch
}

// NewPanelState 建立面板状态；pageSize 小于 1 时用 PageSize。
func NewPanelState(pageSize int) *PanelState {
	if pageSize < 1 {
		pageSize = PageSize
	}
	return &PanelState{Page: 1, PageSize: pageSize, Search: NewPanelSearch(nil)}
}

// SetAll 替换全量条目（拷贝一份，调用方的切片随后可改）。
func (s *PanelState) SetAll(rows []PanelItem) {
	s.All = append([]PanelItem(nil), rows...)
}

// SetKind 换筛选并回到第 1 页、清掉选中。
func (s *PanelState) SetKind(kind string) error {
	normalized, err := NormalizePanelKind(kind)
	if err != nil {
		return err
	}
	if s.Filter.Kind != normalized {
		s.Filter.Kind = normalized
		s.Page = 1
		s.SelectedID = 0
	}
	return nil
}

// SetQuery 换查询并回到第 1 页、清掉选中。
func (s *PanelState) SetQuery(query string) {
	if s.Filter.Query != query {
		s.Filter.Query = query
		s.Page = 1
		s.SelectedID = 0
	}
}

// SetPage 换页；小于 1 时回到第 1 页。
func (s *PanelState) SetPage(page int) {
	if page < 1 {
		page = 1
	}
	s.Page = page
}

// Select 改选中项。
func (s *PanelState) Select(id int64) { s.SelectedID = id }

// Selected 在给定条目里找选中项。
func (s *PanelState) Selected(items []PanelItem) (PanelItem, bool) {
	for _, item := range items {
		if item.ID == s.SelectedID {
			return item, true
		}
	}
	return PanelItem{}, false
}

// Data 按当前筛选与页码重算列表。
func (s *PanelState) Data() (PanelPage, error) {
	filter, err := NormalizePanelFilter(s.Filter)
	if err != nil {
		return PanelPage{}, err
	}
	return PaginatePanelItems(FilterPanelItems(s.All, filter), s.Page, s.PageSize)
}

// —— 动作意图：只说「对哪条做什么」，不落库 ——

// PanelIntentKind 是意图类型。
type PanelIntentKind string

const (
	PanelIntentFavorite PanelIntentKind = "favorite"
	PanelIntentPinned   PanelIntentKind = "pinned"
	PanelIntentNote     PanelIntentKind = "note"
	PanelIntentTags     PanelIntentKind = "tags"
	PanelIntentRemove   PanelIntentKind = "remove"
)

// PanelIntent 是一条待执行的动作意图，由调用方落到自己的存储。
//
// 收藏/置顶用 Favorite/Pinned 指针表达目标值；备注/标签用 Note/Tags；
// 删除只有 ID。指针为 nil 表示该意图不带取值，Validate 会拒绝。
type PanelIntent struct {
	Kind     PanelIntentKind
	ID       int64
	Favorite *bool
	Pinned   *bool
	Note     *string
	Tags     []string
}

// FavoriteIntent 产出收藏/取消收藏意图，value 是切换后的新值。
func FavoriteIntent(id int64, current bool) PanelIntent {
	next := !current
	return PanelIntent{Kind: PanelIntentFavorite, ID: id, Favorite: &next}
}

// PinnedIntent 产出置顶/取消置顶意图，value 是切换后的新值。
func PinnedIntent(id int64, current bool) PanelIntent {
	next := !current
	return PanelIntent{Kind: PanelIntentPinned, ID: id, Pinned: &next}
}

// RemoveIntent 产出删除意图。
func RemoveIntent(id int64) PanelIntent { return PanelIntent{Kind: PanelIntentRemove, ID: id} }

// NoteIntent 产出备注意图，长度按 UTF-16 code units 校验。
func NoteIntent(id int64, text string) (PanelIntent, error) {
	if utf16Length(text) > PanelNoteMax {
		return PanelIntent{}, errors.New("备注无效或过长")
	}
	return PanelIntent{Kind: PanelIntentNote, ID: id, Note: &text}, nil
}

// TagsIntent 产出标签意图：先归一（trim、去空、去重），再校验数量与长度。
func TagsIntent(id int64, names []string) (PanelIntent, error) {
	clean, err := NormalizePanelTags(names)
	if err != nil {
		return PanelIntent{}, err
	}
	return PanelIntent{Kind: PanelIntentTags, ID: id, Tags: clean}, nil
}

// NormalizePanelTags 归一标签输入：先按原始条数限 20 个，再 trim、去掉空
// 项与重复，每个最多 40 个 UTF-16 code units；顺序保留首次出现。
// 空项丢弃而不是报错，对齐旧版输入框 filter(Boolean) 的行为。
func NormalizePanelTags(names []string) ([]string, error) {
	if len(names) > PanelTagCountMax {
		return nil, errors.New("标签无效")
	}
	clean := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		trimmed := strings.TrimFunc(name, isLegacyWhitespace)
		if trimmed == "" {
			continue
		}
		if utf16Length(trimmed) > PanelTagMax {
			return nil, errors.New("标签无效")
		}
		if seen[trimmed] {
			continue
		}
		seen[trimmed] = true
		clean = append(clean, trimmed)
	}
	return clean, nil
}

// Validate 报告意图是否完整可执行。
func (i PanelIntent) Validate() error {
	if i.ID <= 0 {
		return errors.New("意图缺少记录标识")
	}
	switch i.Kind {
	case PanelIntentFavorite:
		if i.Favorite == nil {
			return errors.New("收藏意图缺少取值")
		}
	case PanelIntentPinned:
		if i.Pinned == nil {
			return errors.New("置顶意图缺少取值")
		}
	case PanelIntentNote:
		if i.Note == nil || utf16Length(*i.Note) > PanelNoteMax {
			return errors.New("备注无效或过长")
		}
	case PanelIntentTags:
		if _, err := NormalizePanelTags(i.Tags); err != nil {
			return err
		}
	case PanelIntentRemove:
	default:
		return fmt.Errorf("未知意图：%s", i.Kind)
	}
	return nil
}

// RemoveNeedsConfirm 报告删除是否要二次确认：已收藏或已置顶的条目要。
func RemoveNeedsConfirm(item PanelItem) bool { return item.Favorite || item.Pinned }

// ApplyPanelIntent 把意图应用到内存副本，返回更新后的条目；不落库。
// 删除意图不改变条目，由调用方按 ID 处理。
func ApplyPanelIntent(item PanelItem, intent PanelIntent) (PanelItem, error) {
	if err := intent.Validate(); err != nil {
		return item, err
	}
	if intent.ID != item.ID {
		return item, errors.New("意图与记录不匹配")
	}
	switch intent.Kind {
	case PanelIntentFavorite:
		item.Favorite = *intent.Favorite
	case PanelIntentPinned:
		item.Pinned = *intent.Pinned
	case PanelIntentNote:
		item.Note = *intent.Note
	case PanelIntentTags:
		item.Tags = append([]string(nil), intent.Tags...)
	case PanelIntentRemove:
		// 删除不落库：这里不改条目。
	}
	return item, nil
}

// FormatPanelTime 按旧版格式显示时间：当天 HH:MM，同年 M月D日 HH:MM，
// 跨年 YYYY年M月D日。now 为零值时取当前时间。
func FormatPanelTime(ms int64, now time.Time) string {
	if ms <= 0 {
		return ""
	}
	if now.IsZero() {
		now = time.Now()
	}
	date := time.UnixMilli(ms)
	pad := func(v int) string {
		if v < 10 {
			return "0" + fmt.Sprint(v)
		}
		return fmt.Sprint(v)
	}
	if date.Year() == now.Year() && date.YearDay() == now.YearDay() {
		return pad(date.Hour()) + ":" + pad(date.Minute())
	}
	if date.Year() == now.Year() {
		return fmt.Sprintf("%d月%d日 %s:%s", date.Month(), date.Day(), pad(date.Hour()), pad(date.Minute()))
	}
	return fmt.Sprintf("%d年%d月%d日", date.Year(), date.Month(), date.Day())
}
