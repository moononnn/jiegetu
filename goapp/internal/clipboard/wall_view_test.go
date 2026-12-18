package clipboard

import (
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"
)

type wallMove struct {
	from int
	to   int
}

type recordingWallActions struct {
	moves    []wallMove
	removes  []int64
	edits    []int64
	addText  []int
	addImage []int
}

func (a *recordingWallActions) Move(from, to int) {
	a.moves = append(a.moves, wallMove{from: from, to: to})
}
func (a *recordingWallActions) Remove(id int64)   { a.removes = append(a.removes, id) }
func (a *recordingWallActions) Edit(id int64)     { a.edits = append(a.edits, id) }
func (a *recordingWallActions) AddText(order int) { a.addText = append(a.addText, order) }
func (a *recordingWallActions) AddImage(order int) {
	a.addImage = append(a.addImage, order)
}

func newWallViewTestWall(t *testing.T) Wall {
	t.Helper()
	wall, err := NewWall([]WallSlot{
		wallText(1, 1, "甲"),
		wallImage(5, 5, `C:\pics\e.png`),
	})
	if err != nil {
		t.Fatal(err)
	}
	return wall
}

func TestWallViewRendersNineSlots(t *testing.T) {
	actions := &recordingWallActions{}
	view := NewWallView(newWallViewTestWall(t), actions)
	tt := ui.NewTester(func(c *ui.Context) { view.View(c) }, 720, 520)
	tt.Frame()

	if !tt.HasText("便签墙 2 / 9 格") {
		t.Fatalf("标题文案不对：%v", tt.Texts())
	}
	if !tt.HasText("甲") || !tt.HasText("图片") || !tt.HasText("文字") {
		t.Fatalf("格子内容没画出来：%v", tt.Texts())
	}
	for order := 1; order <= PanelMax; order++ {
		if !tt.HasText(strconv.Itoa(order)) {
			t.Fatalf("缺少格位号 %d：%v", order, tt.Texts())
		}
	}
}

func TestWallViewEmptySlotActions(t *testing.T) {
	actions := &recordingWallActions{}
	view := NewWallView(newWallViewTestWall(t), actions)
	tt := ui.NewTester(func(c *ui.Context) { view.View(c) }, 720, 520)
	tt.Frame()

	if err := tt.Click("写一句"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(actions.addText) != 1 || actions.addText[0] != 2 {
		t.Fatalf("写一句回调 = %v", actions.addText)
	}
	if err := tt.Click("选图片"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(actions.addImage) != 1 || actions.addImage[0] != 2 {
		t.Fatalf("选图片回调 = %v", actions.addImage)
	}
}

func TestWallViewRemoveAndEdit(t *testing.T) {
	actions := &recordingWallActions{}
	view := NewWallView(newWallViewTestWall(t), actions)
	tt := ui.NewTester(func(c *ui.Context) { view.View(c) }, 720, 520)
	tt.Frame()

	if err := tt.Click("改字"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(actions.edits) != 1 || actions.edits[0] != 1 {
		t.Fatalf("改字回调 = %v", actions.edits)
	}
	if err := tt.Click("拿下"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(actions.removes) != 1 || actions.removes[0] != 1 {
		t.Fatalf("拿下回调 = %v", actions.removes)
	}
}

func TestWallViewDragToEmptySlot(t *testing.T) {
	actions := &recordingWallActions{}
	view := NewWallView(newWallViewTestWall(t), actions)
	tt := ui.NewTester(func(c *ui.Context) { view.View(c) }, 720, 520)
	tt.Frame()

	from, ok := tt.Find("甲")
	if !ok {
		t.Fatal("找不到文字格")
	}
	to, ok := tt.Find("写一句")
	if !ok {
		t.Fatal("找不到空格")
	}
	tt.Press(from.X+from.W/2, from.Y+from.H/2)
	tt.Move(to.X+to.W/2, to.Y+to.H/2)
	tt.Release(to.X+to.W/2, to.Y+to.H/2)
	tt.Frame()

	if len(actions.moves) != 1 || actions.moves[0] != (wallMove{from: 1, to: 2}) {
		t.Fatalf("拖拽回调 = %+v", actions.moves)
	}
}
