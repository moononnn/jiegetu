package clipboard

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// 便签墙模型：有序九格、空洞、文字格与图片格，以及拖到格位的交换规则。
//
// 格位号固定 1..PanelMax（9）。空洞留在原位，不往前挤。拖拽是「目标格的内容
// 跟起始格互换」：拖到空格就是移过去，拖到自身或越界都是无操作。

const (
	WallKindText  = "text"
	WallKindImage = "image"
	WallKindEmpty = "empty"
)

// WallSlot 是便签墙的一格。Order 恒为 1..9；空洞的 ID/Text/ImagePath 为空。
type WallSlot struct {
	Order     int
	ID        int64
	Kind      string
	Text      string
	ImagePath string
}

// Empty 报告这一格是不是空洞。
func (s WallSlot) Empty() bool { return s.Kind == WallKindEmpty }

// Wall 是九格便签墙，Slots 下标 0..8 对应格位 1..9。
type Wall struct {
	Slots []WallSlot
}

// NewWall 把调用方给的格位摆进九格：补齐空洞、校验格位与内容。
// 传入的 slots 可以只给被占用的格子，顺序随意。
func NewWall(slots []WallSlot) (Wall, error) {
	wall := Wall{Slots: make([]WallSlot, PanelMax)}
	for order := 1; order <= PanelMax; order++ {
		wall.Slots[order-1] = WallSlot{Order: order, Kind: WallKindEmpty}
	}
	seen := make(map[int]bool, len(slots))
	for _, slot := range slots {
		if slot.Order < 1 || slot.Order > PanelMax {
			return Wall{}, fmt.Errorf("便签墙格位无效：%d", slot.Order)
		}
		if seen[slot.Order] {
			return Wall{}, fmt.Errorf("便签墙格位冲突：%d", slot.Order)
		}
		seen[slot.Order] = true
		normalized, err := normalizeWallSlot(slot)
		if err != nil {
			return Wall{}, err
		}
		wall.Slots[slot.Order-1] = normalized
	}
	return wall, nil
}

func normalizeWallSlot(slot WallSlot) (WallSlot, error) {
	switch slot.Kind {
	case WallKindEmpty:
		if slot.ID != 0 || slot.Text != "" || slot.ImagePath != "" {
			return WallSlot{}, fmt.Errorf("便签墙第 %d 格空洞字段无效", slot.Order)
		}
		return WallSlot{Order: slot.Order, Kind: WallKindEmpty}, nil
	case WallKindText:
		if slot.ID <= 0 {
			return WallSlot{}, fmt.Errorf("便签墙第 %d 格文字缺少记录标识", slot.Order)
		}
		text := PanelTextOf(PanelRow{Kind: "text", Text: slot.Text})
		if strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > PanelTextMax {
			return WallSlot{}, fmt.Errorf("便签墙第 %d 格文字无效", slot.Order)
		}
		return WallSlot{Order: slot.Order, ID: slot.ID, Kind: WallKindText, Text: text}, nil
	case WallKindImage:
		if slot.ID <= 0 || !panelImagePathOK(slot.ImagePath) {
			return WallSlot{}, fmt.Errorf("便签墙第 %d 格图片无效", slot.Order)
		}
		return WallSlot{Order: slot.Order, ID: slot.ID, Kind: WallKindImage, ImagePath: slot.ImagePath}, nil
	default:
		return WallSlot{}, fmt.Errorf("便签墙第 %d 格类型无效", slot.Order)
	}
}

// WallFromRows 用与清单一致的规则把 ManifestRow 摆成九格墙。
// 无可填充格子时给出全空洞，不报错。
func WallFromRows(rows []ManifestRow) (Wall, error) {
	manifest, err := BuildPanelManifest(rows, nil)
	if err != nil {
		return Wall{}, err
	}
	slots := make([]WallSlot, 0, PanelMax)
	for i := 1; i <= PanelMax; i++ {
		slots = append(slots, WallSlot{Order: i, Kind: WallKindEmpty})
	}
	if manifest != nil {
		for i, slot := range manifest.Slots {
			if i >= PanelMax {
				break
			}
			order := i + 1
			switch slot.Kind {
			case "text":
				slots[i] = WallSlot{Order: order, ID: slot.ID, Kind: WallKindText, Text: slot.Text}
			case "image":
				slots[i] = WallSlot{Order: order, ID: slot.ID, Kind: WallKindImage, ImagePath: slot.File}
			}
		}
	}
	return NewWall(slots)
}

// Slot 取格位 order（1..9）的内容；越界返回 false。
func (w Wall) Slot(order int) (WallSlot, bool) {
	if order < 1 || order > len(w.Slots) {
		return WallSlot{}, false
	}
	return w.Slots[order-1], true
}

// Filled 返回所有非空洞，按格位顺序。
func (w Wall) Filled() []WallSlot {
	out := make([]WallSlot, 0, len(w.Slots))
	for _, slot := range w.Slots {
		if !slot.Empty() {
			out = append(out, slot)
		}
	}
	return out
}

// EmptyCount 返回空洞数。
func (w Wall) EmptyCount() int { return len(w.Slots) - len(w.Filled()) }

// IDs 按格位顺序给出非空洞的记录 ID，供调用方落库比对。
func (w Wall) IDs() []int64 {
	ids := make([]int64, 0, len(w.Slots))
	for _, slot := range w.Filled() {
		ids = append(ids, slot.ID)
	}
	return ids
}

// Swap 把 from 与 to 两格的内容互换：拖到空格即移动，拖到已有格即对调。
// from/to 越界、或 from == to 时不做任何改变并返回 false。
func (w Wall) Swap(from, to int) (Wall, bool) {
	if from < 1 || from > len(w.Slots) || to < 1 || to > len(w.Slots) {
		return w, false
	}
	if from == to {
		return w, false
	}
	out := Wall{Slots: make([]WallSlot, len(w.Slots))}
	copy(out.Slots, w.Slots)
	a, b := out.Slots[from-1], out.Slots[to-1]
	out.Slots[from-1] = WallSlot{Order: from, ID: b.ID, Kind: b.Kind, Text: b.Text, ImagePath: b.ImagePath}
	out.Slots[to-1] = WallSlot{Order: to, ID: a.ID, Kind: a.Kind, Text: a.Text, ImagePath: a.ImagePath}
	return out, true
}

// Equal 逐格比较两堵墙。
func (w Wall) Equal(other Wall) bool {
	if len(w.Slots) != len(other.Slots) {
		return false
	}
	for i := range w.Slots {
		if w.Slots[i] != other.Slots[i] {
			return false
		}
	}
	return true
}

// Validate 报告整面墙是否自洽。
func (w Wall) Validate() error {
	if len(w.Slots) != PanelMax {
		return errors.New("便签墙应为九格")
	}
	for _, slot := range w.Slots {
		if _, err := normalizeWallSlot(slot); err != nil {
			return err
		}
	}
	return nil
}
