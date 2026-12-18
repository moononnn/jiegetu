package clipboard

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

// PanelActions 是面板视图的回调，由调用方实现。视图不碰 store、不读文件系统：
// 选择/翻页/筛选/搜索与收藏、置顶、删除、备注、标签都只发意图给调用方。
type PanelActions interface {
	Select(id int64)
	Page(page int)
	Kind(kind string)
	Query(text string)
	Favorite(id int64, on bool)
	Pinned(id int64, on bool)
	Remove(id int64)
	Note(id int64, text string)
	Tags(id int64, names []string)
}

// PanelView 画剪贴板历史面板：顶部筛选与搜索，中间条目列表，底部页码，
// 备注/标签编辑与删除确认走弹层。Thumb 由调用方按 id 给缩略图，可为 nil。
type PanelView struct {
	State   *PanelState
	Actions PanelActions
	Thumb   func(id int64) ui.ImageSource

	kind      int
	search    string
	searchRaw string

	noteID   int64
	noteOpen bool
	noteText string
	tagText  string
	noteErr  string

	confirmID   int64
	confirmOpen bool
}

// NewPanelView 建立面板视图。
func NewPanelView(state *PanelState, actions PanelActions) *PanelView {
	return &PanelView{State: state, Actions: actions}
}

// View 在当前帧构建面板。
func (v *PanelView) View(c *ui.Context) {
	if v.State == nil || v.Actions == nil {
		return
	}
	theme := c.Theme()
	if theme == nil {
		theme = ui.LightTheme()
	}
	v.kind = PanelKindIndex(v.State.Filter.Kind)
	v.syncSearch()

	page, err := v.State.Data()
	if err != nil {
		page = PanelPage{Page: 1, PageSize: v.State.PageSize, Pages: 1}
	}

	ui.Column(c).Fill().Padding(16).Gap(12).Children(func() {
		v.head(c)
		v.body(c, theme, page)
		v.foot(c, theme, page)
		v.modals(c, theme)
	})
}

// syncSearch 把输入框的原始文本喂给去抖状态，到期后发查询。
func (v *PanelView) syncSearch() {
	if v.search != v.searchRaw {
		v.State.Search.Type(v.search, v.State.Search.Now())
		v.searchRaw = v.search
	}
	if query, ok := v.State.Search.QueryAt(v.State.Search.Now()); ok {
		v.State.SetQuery(query)
		v.Actions.Query(query)
	}
}

func (v *PanelView) head(c *ui.Context) {
	prev := v.kind
	ui.Row(c).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Segmented(c, &v.kind, PanelKindLabels()...).Label("筛选")
		ui.SearchField(c, &v.search).Label("搜索历史").
			Placeholder("搜索内容、备注或来源").Grow(1)
	})
	if v.kind != prev {
		kind, _ := PanelKindAt(v.kind)
		if err := v.State.SetKind(kind); err != nil {
			v.kind = prev
			return
		}
		v.Actions.Kind(kind)
	}
}

func (v *PanelView) body(c *ui.Context, theme *ui.Theme, page PanelPage) {
	if len(page.Items) == 0 {
		ui.Box(c).Fill().Children(func() {
			ui.Text(c, v.emptyText()).FontSize(13).TextColor(theme.TextMuted)
		})
		return
	}
	ui.Scroll(c).Fill().Children(func() {
		ui.Column(c).Gap(8).Children(func() {
			for i := range page.Items {
				v.row(c, theme, page.Items[i])
			}
		})
	})
}

func (v *PanelView) emptyText() string {
	if v.State.Filter.Kind != "" || strings.TrimSpace(v.State.Filter.Query) != "" {
		return "这个筛选下还没有记录。"
	}
	return "还没有记录。"
}

func (v *PanelView) row(c *ui.Context, theme *ui.Theme, item PanelItem) {
	selected := v.State.SelectedID == item.ID
	border := theme.Border
	if selected {
		border = theme.Accent
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Padding(10, 12).
		Background(theme.Surface).Radius(12).Border(1, border).Children(func() {

		selectArea := ui.ButtonBase(c).Grow(1).AlignItems(ui.Center).Gap(10)
		selectArea.Children(func() {
			v.thumb(c, theme, item)
			ui.Column(c).Gap(2).Children(func() {
				ui.Text(c, item.Summary()).FontSize(13).MaxLines(2)
				v.meta(c, theme, item)
			})
		})
		if selectArea.Clicked() {
			v.State.Select(item.ID)
			v.Actions.Select(item.ID)
		}

		ui.Column(c).Gap(4).AlignItems(ui.End).Children(func() {
			if ui.Button(c, "收藏").TextColor(panelMarkColor(theme, item.Favorite)).Clicked() {
				intent := FavoriteIntent(item.ID, item.Favorite)
				v.Actions.Favorite(item.ID, *intent.Favorite)
			}
			if ui.Button(c, "置顶").TextColor(panelMarkColor(theme, item.Pinned)).Clicked() {
				intent := PinnedIntent(item.ID, item.Pinned)
				v.Actions.Pinned(item.ID, *intent.Pinned)
			}
			if ui.Button(c, "备注").Clicked() {
				v.openNote(item)
			}
			if ui.Button(c, "删除").TextColor(theme.Danger).Clicked() {
				v.confirmID = item.ID
				v.confirmOpen = true
			}
		})
	})
}

func (v *PanelView) meta(c *ui.Context, theme *ui.Theme, item PanelItem) {
	ui.Row(c).Gap(8).Children(func() {
		ui.Text(c, PanelSourceLabel(item.Source)).FontSize(11).TextColor(theme.TextMuted)
		if text := FormatPanelTime(item.LastUsedAt, time.Time{}); text != "" {
			ui.Text(c, text).FontSize(11).TextColor(theme.TextMuted)
		}
		if item.Kind == PanelKindImage && item.Width > 0 && item.Height > 0 {
			ui.Text(c, fmt.Sprintf("%d × %d", item.Width, item.Height)).FontSize(11).TextColor(theme.TextMuted)
		}
		if item.Favorite {
			ui.Text(c, "收藏").FontSize(11).TextColor(theme.Accent)
		}
		if item.Pinned {
			ui.Text(c, "置顶").FontSize(11).TextColor(theme.Accent)
		}
		for _, tag := range item.Tags {
			ui.Text(c, tag).FontSize(11).TextColor(theme.TextMuted)
		}
	})
}

func (v *PanelView) thumb(c *ui.Context, theme *ui.Theme, item PanelItem) {
	box := ui.Box(c).Size(40, 40).Radius(10).Shrink(0).
		Background(theme.Surface).Border(1, theme.Border).Clip()
	if v.Thumb != nil && item.HasThumb() {
		if src := v.Thumb(item.ID); src != nil {
			box.Children(func() { ui.Image(c, src).Fill().Fit(ui.Cover) })
			return
		}
	}
	box.Children(func() {
		ui.Text(c, item.Mark()).FontSize(14).Bold().TextColor(theme.TextMuted)
	})
}

func (v *PanelView) foot(c *ui.Context, theme *ui.Theme, page PanelPage) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		if ui.Button(c, "上一页").Disabled(page.Page <= 1).Clicked() {
			v.turnPage(page.Page - 1)
		}
		ui.Text(c, fmt.Sprintf("第 %d / %d 页 · %d 条", page.Page, page.Pages, page.Total)).
			FontSize(12).TextColor(theme.TextMuted)
		if ui.Button(c, "下一页").Disabled(page.Page >= page.Pages).Clicked() {
			v.turnPage(page.Page + 1)
		}
	})
}

func (v *PanelView) turnPage(page int) {
	v.State.SetPage(page)
	v.Actions.Page(page)
}

func (v *PanelView) openNote(item PanelItem) {
	v.noteID = item.ID
	v.noteText = item.Note
	v.tagText = strings.Join(item.Tags, ", ")
	v.noteErr = ""
	v.noteOpen = true
}

func (v *PanelView) saveNote() {
	item, ok := v.findItem(v.noteID)
	if !ok {
		v.noteOpen = false
		return
	}
	note, err := NoteIntent(item.ID, v.noteText)
	if err != nil {
		v.noteErr = err.Error()
		return
	}
	tags, err := TagsIntent(item.ID, SplitPanelTagInput(v.tagText))
	if err != nil {
		v.noteErr = err.Error()
		return
	}
	v.Actions.Note(item.ID, *note.Note)
	v.Actions.Tags(item.ID, tags.Tags)
	v.noteErr = ""
	v.noteOpen = false
}

func (v *PanelView) findItem(id int64) (PanelItem, bool) {
	for _, item := range v.State.All {
		if item.ID == id {
			return item, true
		}
	}
	return PanelItem{}, false
}

func (v *PanelView) modals(c *ui.Context, theme *ui.Theme) {
	ui.Modal(c, &v.noteOpen, func() {
		ui.Text(c, "备注与标签").FontSize(16).Bold()
		ui.TextArea(c, &v.noteText).Placeholder("给自己留一句提醒").MaxLength(PanelNoteMax)
		ui.TextInput(c, &v.tagText).Placeholder("用逗号分隔，比如：工作, 模板").
			MaxLength(PanelTagCountMax * PanelTagMax)
		if v.noteErr != "" {
			ui.Text(c, v.noteErr).FontSize(12).TextColor(theme.Danger)
		}
		ui.Row(c).Gap(8).Children(func() {
			if ui.Button(c, "保存").Clicked() {
				v.saveNote()
			}
			if ui.Button(c, "取消").Clicked() {
				v.noteOpen = false
			}
		})
	})

	item, ok := v.findItem(v.confirmID)
	if !ok {
		// 记录已经不在列表里（刚被删掉），把确认卡收起来。
		v.confirmOpen, v.confirmID = false, 0
	}
	if ok {
		message := "删了就从历史里拿不回来了。"
		if RemoveNeedsConfirm(item) {
			message = "这条已经收藏或置顶，删了也一起没。"
		}
		ui.Modal(c, &v.confirmOpen, func() {
			ui.Text(c, "删除这条历史？").FontSize(16).Bold()
			ui.Text(c, message).FontSize(13)
			ui.Text(c, "它不会删你磁盘上的原文件。").FontSize(12).TextColor(theme.TextMuted)
			ui.Row(c).Gap(8).Children(func() {
				if ui.Button(c, "删除").TextColor(theme.Danger).Clicked() {
					v.Actions.Remove(item.ID)
					v.confirmOpen = false
					v.confirmID = 0
				}
				if ui.Button(c, "取消").Clicked() {
					v.confirmOpen = false
					v.confirmID = 0
				}
			})
		})
	}
}

func panelMarkColor(theme *ui.Theme, active bool) ui.Color {
	if active {
		return theme.Accent
	}
	return theme.TextMuted
}
