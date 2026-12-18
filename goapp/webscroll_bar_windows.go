package main

import (
	"errors"
	"fmt"
	"image"
)

// verifyProtectedScrollBar 是受保护浮条上屏后的校验：客户区与外框都必须落在
// 工作区内，采集排除必须仍然成立。与普通浮条不同，允许压在选区上——
// 前提是它真的不在采集里，所以保护读回和位置一样是硬条件。
func verifyProtectedScrollBar(hwnd uintptr, bar, work image.Rectangle) error {
	client, err := overlayClientBounds(hwnd)
	if err != nil {
		return err
	}
	if client != bar {
		return fmt.Errorf("浮条客户区 %v 与目标 %v 不一致", client, bar)
	}
	if !client.In(work) {
		return fmt.Errorf("浮条客户区 %v 超出工作区 %v", client, work)
	}
	outer, err := scrollBarOuterBounds(hwnd)
	if err != nil {
		return err
	}
	if !outer.In(work) {
		return fmt.Errorf("浮条外框 %v 超出工作区 %v", outer, work)
	}
	if !scrollBarProtectionHeld(hwnd) {
		return errors.New("浮条采集排除未生效")
	}
	return nil
}
