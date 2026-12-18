package clipboard

import (
	"strings"
	"testing"
)

func wallText(order int, id int64, text string) WallSlot {
	return WallSlot{Order: order, ID: id, Kind: WallKindText, Text: text}
}

func wallImage(order int, id int64, path string) WallSlot {
	return WallSlot{Order: order, ID: id, Kind: WallKindImage, ImagePath: path}
}

func TestNewWallKeepsHolesAndPadsToNine(t *testing.T) {
	wall, err := NewWall([]WallSlot{
		wallText(2, 2, "乙"),
		wallText(4, 4, "丁"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(wall.Slots) != PanelMax {
		t.Fatalf("应补成九格，实际 %d", len(wall.Slots))
	}
	if err := wall.Validate(); err != nil {
		t.Fatal(err)
	}
	if !wall.Slots[0].Empty() || wall.Slots[1].ID != 2 || !wall.Slots[2].Empty() || wall.Slots[3].ID != 4 {
		t.Fatalf("空洞位置不对：%+v", wall.Slots)
	}
	if wall.EmptyCount() != 7 {
		t.Fatalf("空洞数 = %d", wall.EmptyCount())
	}
	if got := wall.IDs(); len(got) != 2 || got[0] != 2 || got[1] != 4 {
		t.Fatalf("IDs = %v", got)
	}

	// 文字换行统一、图片路径必须绝对。
	wall, err = NewWall([]WallSlot{{Order: 1, ID: 1, Kind: WallKindText, Text: "a\r\nb\rc"}})
	if err != nil {
		t.Fatal(err)
	}
	if wall.Slots[0].Text != "a\nb\nc" {
		t.Fatalf("文字未归一：%q", wall.Slots[0].Text)
	}
	if _, err = NewWall([]WallSlot{wallImage(1, 1, `pics/a.png`)}); err == nil {
		t.Fatal("相对图片路径应报错")
	}
	if _, err = NewWall([]WallSlot{{Order: 1, ID: 1, Kind: WallKindText, Text: "   "}}); err == nil {
		t.Fatal("空白文字应报错")
	}
	if _, err = NewWall([]WallSlot{{Order: 1, ID: 1, Kind: WallKindText, Text: strings.Repeat("字", PanelTextMax+1)}}); err == nil {
		t.Fatal("超长文字应报错")
	}
}

func TestNewWallRejectsBadSlots(t *testing.T) {
	cases := []struct {
		name  string
		slots []WallSlot
	}{
		{"零格位", []WallSlot{wallText(0, 1, "甲")}},
		{"十格位", []WallSlot{wallText(10, 1, "甲")}},
		{"重复格位", []WallSlot{wallText(1, 1, "甲"), wallText(1, 2, "乙")}},
		{"未知类型", []WallSlot{{Order: 1, ID: 1, Kind: "other"}}},
		{"空洞带内容", []WallSlot{{Order: 1, Kind: WallKindEmpty, ID: 1}}},
		{"图片无路径", []WallSlot{{Order: 1, ID: 1, Kind: WallKindImage}}},
		{"文字无 ID", []WallSlot{{Order: 1, Kind: WallKindText, Text: "甲"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NewWall(tc.slots); err == nil {
				t.Fatalf("应报错：%+v", tc.slots)
			}
		})
	}
}

func TestWallSwapFilled(t *testing.T) {
	wall, err := NewWall([]WallSlot{
		wallText(1, 1, "甲"),
		wallText(3, 3, "丙"),
		wallImage(9, 9, `C:\pics\i.png`),
	})
	if err != nil {
		t.Fatal(err)
	}
	swapped, ok := wall.Swap(1, 3)
	if !ok {
		t.Fatal("交换应成功")
	}
	if swapped.Slots[0].ID != 3 || swapped.Slots[0].Text != "丙" || swapped.Slots[0].Order != 1 {
		t.Fatalf("第 1 格 = %+v", swapped.Slots[0])
	}
	if swapped.Slots[2].ID != 1 || swapped.Slots[2].Text != "甲" || swapped.Slots[2].Order != 3 {
		t.Fatalf("第 3 格 = %+v", swapped.Slots[2])
	}
	if swapped.Slots[8].ID != 9 || swapped.Slots[8].Order != 9 {
		t.Fatalf("没动的格被改了：%+v", swapped.Slots[8])
	}
	if wall.Slots[0].ID != 1 || wall.Slots[2].ID != 3 {
		t.Fatal("Swap 不应改动原墙")
	}
	if swapped.Equal(wall) {
		t.Fatal("交换后两墙不该相等")
	}
	if swapped.EmptyCount() != 6 {
		t.Fatalf("空洞数 = %d", swapped.EmptyCount())
	}
}

func TestWallSwapToEmpty(t *testing.T) {
	wall, err := NewWall([]WallSlot{wallText(1, 1, "甲")})
	if err != nil {
		t.Fatal(err)
	}
	moved, ok := wall.Swap(1, 5)
	if !ok {
		t.Fatal("拖到空格应成功")
	}
	if !moved.Slots[0].Empty() || moved.Slots[4].ID != 1 || moved.Slots[4].Text != "甲" {
		t.Fatalf("移动结果 = %+v", moved.Slots)
	}
	if moved.Slots[4].Order != 5 {
		t.Fatalf("格位号应保留：%+v", moved.Slots[4])
	}
}

func TestWallSwapSelfAndOutOfRange(t *testing.T) {
	wall, err := NewWall([]WallSlot{wallText(1, 1, "甲"), wallText(2, 2, "乙")})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := wall.Swap(1, 1); ok {
		t.Fatal("拖到自身应无操作")
	}
	for _, tc := range [][2]int{{0, 1}, {1, 0}, {1, 10}, {10, 1}, {-1, 5}} {
		if _, ok := wall.Swap(tc[0], tc[1]); ok {
			t.Fatalf("越界拖拽 %v 应无操作", tc)
		}
	}
	if wall.Slots[0].ID != 1 || wall.Slots[1].ID != 2 {
		t.Fatal("无操作不该改动墙")
	}
}

func TestWallFromRows(t *testing.T) {
	wall, err := WallFromRows([]ManifestRow{
		textRow(2, 2, "乙"),
		{ID: 5, PanelOrder: 5, Kind: "image", ImagePath: `C:\pics\e.png`},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(wall.Slots) != PanelMax || wall.Slots[1].ID != 2 || wall.Slots[4].Kind != WallKindImage {
		t.Fatalf("墙 = %+v", wall.Slots)
	}
	if wall.Slots[4].ImagePath != `C:\pics\e.png` {
		t.Fatalf("图片路径 = %q", wall.Slots[4].ImagePath)
	}

	empty, err := WallFromRows(nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Slots) != PanelMax || empty.EmptyCount() != PanelMax {
		t.Fatalf("空输入应为九格空洞：%+v", empty.Slots)
	}
}

func TestWallEqualAndSlot(t *testing.T) {
	a, err := NewWall([]WallSlot{wallText(1, 1, "甲")})
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewWall([]WallSlot{wallText(1, 1, "甲")})
	if err != nil {
		t.Fatal(err)
	}
	if !a.Equal(b) {
		t.Fatal("同样的墙应相等")
	}
	slot, ok := a.Slot(1)
	if !ok || slot.ID != 1 {
		t.Fatalf("Slot(1) = %+v, %v", slot, ok)
	}
	if _, ok := a.Slot(0); ok {
		t.Fatal("Slot(0) 应越界")
	}
	if _, ok := a.Slot(PanelMax + 1); ok {
		t.Fatalf("Slot(%d) 应越界", PanelMax+1)
	}
	b.Slots[1] = wallText(2, 2, "乙")
	if a.Equal(b) {
		t.Fatal("不同的墙不该相等")
	}
}
