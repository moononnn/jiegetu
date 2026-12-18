package clipboard

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

// WallActions 是便签墙视图的回调，由调用方实现。
type WallActions interface {
	// Move 是拖到格位后的交换/移动，格位号 1..9。
	Move(from, to int)
	// Remove 把这一格从便签墙拿下来。
	Remove(id int64)
	// Edit 改文字格的内容。
	Edit(id int64)
	// AddText 在空格 order 上写一句。
	AddText(order int)
	// AddImage 在空格 order 上选图片。
	AddImage(order int)
}

// WallView 画九宫格便签墙：空洞、文字格与图片格，拖到格位交换/移动。
// Thumb 由调用方按 id 给缩略图，可为 nil（此时图片格只显示「图片」）。
type WallView struct {
	Wall    Wall
	Actions WallActions
	Thumb   func(id int64) ui.ImageSource
}

// NewWallView 建立便签墙视图。
func NewWallView(wall Wall, actions WallActions) *WallView {
	return &WallView{Wall: wall, Actions: actions}
}

// wallDragPayload 是拖拽携带的值：起始格位。
type wallDragPayload struct{ From int }

// View 在当前帧构建便签墙。
func (v *WallView) View(c *ui.Context) {
	if v.Actions == nil {
		return
	}
	theme := c.Theme()
	if theme == nil {
		theme = ui.LightTheme()
	}
	ui.Column(c).Fill().Padding(16).Gap(12).Children(func() {
		ui.Text(c, "便签墙").FontSize(18).Bold()
		intro := "便签墙还空着。"
		if filled := len(v.Wall.Filled()); filled > 0 {
			intro = fmt.Sprintf("便签墙 %d / %d 格。拖动换位，或把内容贴进空格。", filled, PanelMax)
		}
		ui.Text(c, intro).FontSize(12).TextColor(theme.TextMuted)
		ui.Grid(c).Columns(3).Gap(10).Fill().Children(func() {
			for order := 1; order <= PanelMax; order++ {
				slot, _ := v.Wall.Slot(order)
				v.cell(c, theme, slot)
			}
		})
	})
}

func (v *WallView) cell(c *ui.Context, theme *ui.Theme, slot WallSlot) {
	cell := ui.Box(c).Fill().Padding(8).Gap(6).Radius(12).
		Background(theme.Surface).Border(1, theme.Border)
	if slot.Empty() {
		cell.Children(func() {
			ui.Column(c).Fill().AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, fmt.Sprintf("%d", slot.Order)).FontSize(11).TextColor(theme.TextMuted)
				ui.Row(c).Gap(4).Children(func() {
					if ui.Button(c, "写一句").Clicked() {
						v.Actions.AddText(slot.Order)
					}
					if ui.Button(c, "选图片").Clicked() {
						v.Actions.AddImage(slot.Order)
					}
				})
			})
		})
		v.drop(cell, slot.Order)
		return
	}

	cell.Children(func() {
		ui.Column(c).Fill().Gap(4).Children(func() {
			stage := ui.Box(c).Fill().MinHeight(64).Radius(8).Clip()
			if slot.Kind == WallKindImage {
				if src := v.thumb(slot.ID); src != nil {
					stage.Children(func() { ui.Image(c, src).Fill().Fit(ui.Contain) })
				} else {
					stage.Children(func() {
						ui.Text(c, "图片").FontSize(12).TextColor(theme.TextMuted)
					})
				}
			} else {
				stage.Children(func() {
					ui.Text(c, wallSlotText(slot.Text)).FontSize(12).MaxLines(3)
				})
			}
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, fmt.Sprintf("%d", slot.Order)).FontSize(10).TextColor(theme.TextMuted)
				kind := "文字"
				if slot.Kind == WallKindImage {
					kind = "图片"
				}
				ui.Text(c, kind).FontSize(10).TextColor(theme.TextMuted)
				ui.Spacer(c)
				if slot.Kind == WallKindText {
					if ui.Button(c, "改字").Clicked() {
						v.Actions.Edit(slot.ID)
					}
				}
				if ui.Button(c, "拿下").Clicked() {
					v.Actions.Remove(slot.ID)
				}
			})
		})
	})
	cell.Drag(wallDragPayload{From: slot.Order})
	v.drop(cell, slot.Order)
}

// drop 接住拖到这一格的值；拖到自身或越界都不会走到这里。
func (v *WallView) drop(cell ui.Element, order int) {
	payload, ok := ui.Drop[wallDragPayload](cell)
	if !ok {
		return
	}
	if payload.From != order {
		v.Actions.Move(payload.From, order)
	}
}

func (v *WallView) thumb(id int64) ui.ImageSource {
	if v.Thumb == nil {
		return nil
	}
	return v.Thumb(id)
}

// wallSlotText 折平空白并截到 80 字，给格子里的文字用。
func wallSlotText(text string) string {
	return clipRunes(strings.Join(strings.Fields(text), " "), 80)
}
