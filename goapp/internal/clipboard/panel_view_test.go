package clipboard

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

type panelToggle struct {
	id int64
	on bool
}

type panelNote struct {
	id   int64
	text string
}

type panelTags struct {
	id    int64
	names []string
}

type recordingPanelActions struct {
	selects   []int64
	pages     []int
	kinds     []string
	queries   []string
	favorites []panelToggle
	pinnings  []panelToggle
	removes   []int64
	notes     []panelNote
	tags      []panelTags
}

func (a *recordingPanelActions) Select(id int64) { a.selects = append(a.selects, id) }
func (a *recordingPanelActions) Page(page int)   { a.pages = append(a.pages, page) }
func (a *recordingPanelActions) Kind(kind string) {
	a.kinds = append(a.kinds, kind)
}
func (a *recordingPanelActions) Query(text string) { a.queries = append(a.queries, text) }
func (a *recordingPanelActions) Favorite(id int64, on bool) {
	a.favorites = append(a.favorites, panelToggle{id: id, on: on})
}
func (a *recordingPanelActions) Pinned(id int64, on bool) {
	a.pinnings = append(a.pinnings, panelToggle{id: id, on: on})
}
func (a *recordingPanelActions) Remove(id int64) { a.removes = append(a.removes, id) }
func (a *recordingPanelActions) Note(id int64, text string) {
	a.notes = append(a.notes, panelNote{id: id, text: text})
}
func (a *recordingPanelActions) Tags(id int64, names []string) {
	a.tags = append(a.tags, panelTags{id: id, names: names})
}

func newPanelViewTestState() *PanelState {
	state := NewPanelState(2)
	state.SetAll([]PanelItem{
		{ID: 1, Kind: PanelKindText, Preview: "第一条", Source: "chrome.exe", Note: "旧备注", Tags: []string{"工作"}, LastUsedAt: 1700000000001},
		{ID: 2, Kind: PanelKindImage, Preview: "图片", LastUsedAt: 1700000000002},
		{ID: 3, Kind: PanelKindLink, Preview: "https://example.com", LastUsedAt: 1700000000003},
	})
	return state
}

func TestPanelViewRendersAndPaginates(t *testing.T) {
	state := newPanelViewTestState()
	actions := &recordingPanelActions{}
	view := NewPanelView(state, actions)
	tt := ui.NewTester(func(c *ui.Context) { view.View(c) }, 720, 520)
	tt.Frame()

	if !tt.HasText("第 1 / 2 页 · 3 条") {
		t.Fatalf("初始页码文案不对：%v", tt.Texts())
	}
	if !tt.HasText("第一条") || tt.HasText("https://example.com") {
		t.Fatalf("第一页条目不对：%v", tt.Texts())
	}
	if !tt.HasText("chrome") || !tt.HasText("工作") {
		t.Fatalf("来源/标签没画出来：%v", tt.Texts())
	}

	if err := tt.Click("下一页"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(actions.pages) != 1 || actions.pages[0] != 2 {
		t.Fatalf("翻页回调 = %v", actions.pages)
	}
	if state.Page != 2 {
		t.Fatalf("状态页码 = %d", state.Page)
	}
	if !tt.HasText("第 2 / 2 页 · 3 条") || !tt.HasText("https://example.com") {
		t.Fatalf("第二页文案不对：%v", tt.Texts())
	}

	if err := tt.Click("上一页"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(actions.pages) != 2 || actions.pages[1] != 1 {
		t.Fatalf("返回翻页回调 = %v", actions.pages)
	}
}

func TestPanelViewRowActionsAndModals(t *testing.T) {
	state := newPanelViewTestState()
	actions := &recordingPanelActions{}
	view := NewPanelView(state, actions)
	tt := ui.NewTester(func(c *ui.Context) { view.View(c) }, 720, 520)
	tt.Frame()

	if err := tt.Click("第一条"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(actions.selects) != 1 || actions.selects[0] != 1 {
		t.Fatalf("选中回调 = %v", actions.selects)
	}

	if err := tt.Click("收藏"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(actions.favorites) != 1 || actions.favorites[0].id != 1 || !actions.favorites[0].on {
		t.Fatalf("收藏回调 = %+v", actions.favorites)
	}

	if err := tt.Click("置顶"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(actions.pinnings) != 1 || actions.pinnings[0].id != 1 || !actions.pinnings[0].on {
		t.Fatalf("置顶回调 = %+v", actions.pinnings)
	}

	if err := tt.Click("备注"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("备注与标签") {
		t.Fatalf("备注弹层没开：%v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if tt.HasText("备注与标签") {
		t.Fatal("备注弹层该关掉")
	}

	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("删除这条历史？") {
		t.Fatalf("删除确认没开：%v", tt.Texts())
	}
	if err := tt.Click("取消"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(actions.removes) != 0 {
		t.Fatalf("取消不该删：%v", actions.removes)
	}

	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("删除"); err != nil { // 确认卡里的「删除」
		t.Fatal(err)
	}
	tt.Frame()
	if len(actions.removes) != 1 || actions.removes[0] != 1 {
		t.Fatalf("删除回调 = %v", actions.removes)
	}
}

func TestPanelViewDeleteConfirmMentionsLock(t *testing.T) {
	state := newPanelViewTestState()
	locked := state.All[0]
	locked.Favorite = true
	state.SetAll([]PanelItem{locked})
	actions := &recordingPanelActions{}
	view := NewPanelView(state, actions)
	tt := ui.NewTester(func(c *ui.Context) { view.View(c) }, 720, 520)
	tt.Frame()

	if err := tt.Click("删除"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("这条已经收藏或置顶") {
		t.Fatalf("锁定提示不对：%v", tt.Texts())
	}
}
