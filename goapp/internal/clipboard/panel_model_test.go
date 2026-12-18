package clipboard

import (
	"strings"
	"testing"
	"time"
)

func panelItem(id int64, kind string) PanelItem {
	return PanelItem{ID: id, Kind: kind, Preview: "预览" + kind, LastUsedAt: int64(1700000000000 + id)}
}

func TestPanelKindNormalization(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "", true},
		{PanelKindAll, "", true},
		{PanelKindText, "text", true},
		{PanelKindLink, "link", true},
		{PanelKindImage, "image", true},
		{PanelKindFiles, "files", true},
		{"other", "", false},
	}
	for _, tc := range cases {
		got, err := NormalizePanelKind(tc.in)
		if (err == nil) != tc.ok || got != tc.want {
			t.Fatalf("NormalizePanelKind(%q) = (%q,%v), want (%q,%v)", tc.in, got, err, tc.want, tc.ok)
		}
	}
	if PanelKindIndex(PanelKindAll) != 0 || PanelKindIndex(PanelKindFiles) != 4 || PanelKindIndex("bad") != 0 {
		t.Fatal("PanelKindIndex 下标不对")
	}
	if labels := PanelKindLabels(); len(labels) != 5 || labels[0] != "全部" {
		t.Fatalf("PanelKindLabels = %#v", labels)
	}
	if kind, ok := PanelKindAt(1); !ok || kind != PanelKindText {
		t.Fatalf("PanelKindAt(1) = (%q,%v)", kind, ok)
	}
	if _, ok := PanelKindAt(9); ok {
		t.Fatal("PanelKindAt(9) 应越界")
	}
}

func TestFilterPanelItems(t *testing.T) {
	rows := []PanelItem{
		{ID: 1, Kind: PanelKindText, Preview: "你好世界", Source: "chrome.exe", Note: "备注一", Tags: []string{"工作"}},
		{ID: 2, Kind: PanelKindLink, Preview: "https://example.com/a"},
		{ID: 3, Kind: PanelKindImage, Preview: "图片"},
		{ID: 4, Kind: PanelKindFiles, Preview: "1 个文件 · a.txt", Files: []string{`C:\dir\a.txt`}},
	}
	ids := func(items []PanelItem) []int64 {
		out := make([]int64, 0, len(items))
		for _, item := range items {
			out = append(out, item.ID)
		}
		return out
	}
	cases := []struct {
		name   string
		filter PanelFilter
		want   []int64
	}{
		{"全部", PanelFilter{Kind: PanelKindAll}, []int64{1, 2, 3, 4}},
		{"空 kind", PanelFilter{}, []int64{1, 2, 3, 4}},
		{"文字", PanelFilter{Kind: PanelKindText}, []int64{1}},
		{"网址", PanelFilter{Kind: PanelKindLink}, []int64{2}},
		{"图片", PanelFilter{Kind: PanelKindImage}, []int64{3}},
		{"文件", PanelFilter{Kind: PanelKindFiles}, []int64{4}},
		{"查预览", PanelFilter{Query: "你好"}, []int64{1}},
		{"查大小写", PanelFilter{Query: "EXAMPLE"}, []int64{2}},
		{"查备注", PanelFilter{Query: "备注"}, []int64{1}},
		{"查来源", PanelFilter{Query: "chrome"}, []int64{1}},
		{"查标签", PanelFilter{Query: "工作"}, []int64{1}},
		{"查文件名", PanelFilter{Query: "a.txt"}, []int64{4}},
		{"空白查询", PanelFilter{Query: "   "}, []int64{1, 2, 3, 4}},
		{"无匹配", PanelFilter{Query: "不存在"}, []int64{}},
		{"组合", PanelFilter{Kind: PanelKindText, Query: "世界"}, []int64{1}},
		{"组合不匹配", PanelFilter{Kind: PanelKindImage, Query: "世界"}, []int64{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ids(FilterPanelItems(rows, tc.filter))
			if len(got) != len(tc.want) {
				t.Fatalf("FilterPanelItems = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("FilterPanelItems = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestPanelWindowBoundaries(t *testing.T) {
	window, err := PanelWindow(0, 1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if window.Page != 1 || window.Pages != 1 || window.Offset != 0 || window.Total != 0 {
		t.Fatalf("空库页窗 = %+v", window)
	}
	if window, err = PanelWindow(0, 7, 50); err != nil || window.Page != 1 {
		t.Fatalf("空库越界 = %+v, %v", window, err)
	}

	window, err = PanelWindow(120, 2, 50)
	if err != nil {
		t.Fatal(err)
	}
	if window.Page != 2 || window.Pages != 3 || window.Offset != 50 {
		t.Fatalf("120 条第 2 页 = %+v", window)
	}
	if window, err = PanelWindow(120, 99, 50); err != nil || window.Page != 3 || window.Offset != 100 {
		t.Fatalf("越界页应夹回最后一页：%+v, %v", window, err)
	}
	if window, err = PanelWindow(120, 0, 50); err != nil || window.Page != 1 {
		t.Fatalf("第 0 页应回到第 1 页：%+v, %v", window, err)
	}

	// 删掉最后一页的最后一条：51 → 50，第 2 页夹回第 1 页。
	if window, err = PanelWindow(51, 2, 50); err != nil || window.Page != 2 || window.Pages != 2 {
		t.Fatalf("51 条第 2 页 = %+v, %v", window, err)
	}
	if window, err = PanelWindow(50, 2, 50); err != nil || window.Page != 1 || window.Pages != 1 {
		t.Fatalf("删完最后一页应回到第 1 页：%+v, %v", window, err)
	}

	if window, err = PanelWindow(10, 1, 0); err != nil || window.PageSize != PageSize {
		t.Fatalf("每页条数缺省应为 %d：%+v, %v", PageSize, window, err)
	}
	if _, err = PanelWindow(-1, 1, 50); err == nil {
		t.Fatal("负总数应报错")
	}
}

func TestPaginatePanelItems(t *testing.T) {
	rows := []PanelItem{panelItem(1, PanelKindText), panelItem(2, PanelKindText), panelItem(3, PanelKindImage)}
	page, err := PaginatePanelItems(rows, 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[0].ID != 1 || page.Items[1].ID != 2 || page.Offset != 0 {
		t.Fatalf("第 1 页 = %+v", page)
	}
	page, err = PaginatePanelItems(rows, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != 3 || page.Offset != 2 {
		t.Fatalf("第 2 页 = %+v", page)
	}
	page, err = PaginatePanelItems(rows, 99, 2)
	if err != nil || page.Page != 2 || len(page.Items) != 1 {
		t.Fatalf("越界页应夹回：%+v, %v", page, err)
	}
	empty, err := PaginatePanelItems(nil, 3, 2)
	if err != nil || len(empty.Items) != 0 || empty.Page != 1 || empty.Pages != 1 {
		t.Fatalf("空列表 = %+v, %v", empty, err)
	}
}

func TestPanelStateDataAndReset(t *testing.T) {
	state := NewPanelState(2)
	state.SetAll([]PanelItem{
		panelItem(1, PanelKindText),
		panelItem(2, PanelKindText),
		panelItem(3, PanelKindImage),
	})
	data, err := state.Data()
	if err != nil {
		t.Fatal(err)
	}
	if data.Page != 1 || len(data.Items) != 2 || data.Pages != 2 {
		t.Fatalf("初始数据 = %+v", data)
	}
	state.Select(2)
	state.SetPage(2)
	if err := state.SetKind(PanelKindImage); err != nil {
		t.Fatal(err)
	}
	if state.Page != 1 || state.SelectedID != 0 {
		t.Fatalf("换筛选应回第 1 页并清选中：page=%d selected=%d", state.Page, state.SelectedID)
	}
	data, err = state.Data()
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Items) != 1 || data.Items[0].ID != 3 {
		t.Fatalf("图片筛选 = %+v", data.Items)
	}
	state.Select(3)
	state.SetQuery("预览")
	if state.Page != 1 || state.SelectedID != 0 {
		t.Fatalf("换查询应回第 1 页并清选中：page=%d selected=%d", state.Page, state.SelectedID)
	}
	if err := state.SetKind("bad"); err == nil {
		t.Fatal("非法筛选应报错")
	}
}

func TestPanelSearchDebounce(t *testing.T) {
	search := NewPanelSearch(nil)
	search.Type("abc", 1000)
	if query, ok := search.QueryAt(1100); ok || query != "" {
		t.Fatalf("未到期不应提交：(%q,%v)", query, ok)
	}
	if query, ok := search.QueryAt(1200); !ok || query != "abc" {
		t.Fatalf("到期应提交 abc：(%q,%v)", query, ok)
	}
	if query, ok := search.QueryAt(1300); ok || query != "abc" {
		t.Fatalf("没变不应重复提交：(%q,%v)", query, ok)
	}
	search.Type("abcd", 1200)
	if query, ok := search.QueryAt(1400); !ok || query != "abcd" {
		t.Fatalf("再输入到期应提交 abcd：(%q,%v)", query, ok)
	}
	search.Type("abcd", 1400)
	if _, ok := search.QueryAt(1600); ok {
		t.Fatal("同样的输入不应再提交")
	}
	search.Type("  x  ", 2000)
	if query, ok := search.QueryAt(2200); !ok || query != "x" {
		t.Fatalf("查询应 trim：(%q,%v)", query, ok)
	}
}

func TestPanelIntents(t *testing.T) {
	favorite := FavoriteIntent(7, true)
	if err := favorite.Validate(); err != nil {
		t.Fatal(err)
	}
	if favorite.Favorite == nil || *favorite.Favorite {
		t.Fatalf("收藏意图应产出 false：%+v", favorite)
	}
	pinned := PinnedIntent(7, false)
	if pinned.Pinned == nil || !*pinned.Pinned {
		t.Fatalf("置顶意图应产出 true：%+v", pinned)
	}
	if err := RemoveIntent(7).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (PanelIntent{Kind: PanelIntentFavorite, ID: 7}).Validate(); err == nil {
		t.Fatal("缺取值应报错")
	}
	if err := RemoveIntent(0).Validate(); err == nil {
		t.Fatal("缺 ID 应报错")
	}

	if _, err := NoteIntent(7, strings.Repeat("字", PanelNoteMax)); err != nil {
		t.Fatal(err)
	}
	if _, err := NoteIntent(7, strings.Repeat("字", PanelNoteMax+1)); err == nil {
		t.Fatal("超长备注应报错")
	}
	if _, err := NoteIntent(7, strings.Repeat("😀", PanelNoteMax/2)); err != nil {
		t.Fatalf("4000 个 UTF-16 单元的 emoji 备注应通过：%v", err)
	}
	if _, err := NoteIntent(7, strings.Repeat("😀", PanelNoteMax/2+1)); err == nil {
		t.Fatal("emoji 按 UTF-16 计长，超长应报错")
	}

	tags, err := TagsIntent(7, []string{" 工作 ", "", "工作", "学习"})
	if err != nil {
		t.Fatal(err)
	}
	if len(tags.Tags) != 2 || tags.Tags[0] != "工作" || tags.Tags[1] != "学习" {
		t.Fatalf("标签归一 = %#v", tags.Tags)
	}
	if _, err = TagsIntent(7, make([]string, PanelTagCountMax+1)); err == nil {
		t.Fatal("超过 20 个标签应报错")
	}
	if _, err = TagsIntent(7, []string{strings.Repeat("标", PanelTagMax+1)}); err == nil {
		t.Fatal("超长标签应报错")
	}
}

func TestRemoveNeedsConfirmAndApply(t *testing.T) {
	plain := panelItem(1, PanelKindText)
	if RemoveNeedsConfirm(plain) {
		t.Fatal("普通条目不需要确认")
	}
	locked := plain
	locked.Favorite = true
	if !RemoveNeedsConfirm(locked) {
		t.Fatal("收藏条目需要确认")
	}
	pinned := plain
	pinned.Pinned = true
	if !RemoveNeedsConfirm(pinned) {
		t.Fatal("置顶条目需要确认")
	}

	updated, err := ApplyPanelIntent(plain, FavoriteIntent(plain.ID, plain.Favorite))
	if err != nil {
		t.Fatal(err)
	}
	if !updated.Favorite {
		t.Fatal("收藏意图没应用")
	}
	note, _ := NoteIntent(plain.ID, "一句提醒")
	updated, err = ApplyPanelIntent(updated, note)
	if err != nil || updated.Note != "一句提醒" {
		t.Fatalf("备注没应用：%+v, %v", updated, err)
	}
	tags, _ := TagsIntent(plain.ID, []string{"工作"})
	updated, err = ApplyPanelIntent(updated, tags)
	if err != nil || len(updated.Tags) != 1 || updated.Tags[0] != "工作" {
		t.Fatalf("标签没应用：%+v, %v", updated, err)
	}
	if _, err = ApplyPanelIntent(updated, FavoriteIntent(plain.ID+1, false)); err == nil {
		t.Fatal("ID 不匹配应报错")
	}
}

func TestPanelItemDisplay(t *testing.T) {
	file := PanelItem{Kind: PanelKindFiles, Files: []string{`C:\dir\报告.docx`, `D:\b.txt`}}
	if got := file.Summary(); got != "2 个文件 · 报告.docx" {
		t.Fatalf("文件摘要 = %q", got)
	}
	if got := PanelBaseName(`C:\dir/报告.docx`); got != "报告.docx" {
		t.Fatalf("PanelFileName = %q", got)
	}
	if got := (PanelItem{Kind: PanelKindImage}).Summary(); got != "图片" {
		t.Fatalf("图片摘要 = %q", got)
	}
	blank := PanelItem{Kind: PanelKindText}
	if got := blank.Summary(); got != "（没有文字）" {
		t.Fatalf("空文字摘要 = %q", got)
	}
	if (PanelItem{Kind: PanelKindLink}).Mark() != "链" {
		t.Fatal("链接标记应为 链")
	}
	if blank.HasThumb() {
		t.Fatal("普通文字不该有缩略图")
	}
	image := PanelItem{Kind: PanelKindImage}
	if !image.HasThumb() {
		t.Fatal("图片该有缩略图")
	}
	if got := PanelSourceLabel("chrome.exe"); got != "chrome" {
		t.Fatalf("来源显示 = %q", got)
	}
	if got := PanelSourceLabel(""); got != "来源未知" {
		t.Fatalf("空来源 = %q", got)
	}
	if got := SplitPanelTagInput("工作, 学习，模板"); len(got) != 3 {
		t.Fatalf("标签切分 = %#v", got)
	}
}

func TestFormatPanelTime(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 30, 0, 0, time.Local)
	at := func(y int, month time.Month, d, h, m int) int64 {
		return time.Date(y, month, d, h, m, 0, 0, time.Local).UnixMilli()
	}
	cases := []struct {
		in   int64
		want string
	}{
		{0, ""},
		{at(2026, 12, 7, 9, 5), "09:05"},
		{at(2026, 12, 6, 23, 59), "12月6日 23:59"},
		{at(2025, 12, 7, 8, 0), "2025年12月7日"},
	}
	for _, tc := range cases {
		if got := FormatPanelTime(tc.in, now); got != tc.want {
			t.Fatalf("FormatPanelTime(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
