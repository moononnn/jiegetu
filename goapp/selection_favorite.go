package main

import (
	"context"
	"errors"
	"strings"
)

// —— 选区页收藏 ——
// 截图时点「收藏」：把本轮成图（原始、带圆角或长图）写进剪贴板历史并标收藏。
// 之后改组、取消都按历史 id 走，不重新取图；同一张图再复制会被历史按内容去重复用同一条。

// FavoriteGroups 取收藏分组清单，给选区页的下拉菜单用。
func (svc *selectionService) FavoriteGroups() (clipFavoriteGroupList, error) {
	return svc.shell.clipboard().favoriteGroupsData(context.Background())
}

// FavoriteCreateGroup 在选区页就地新建一个收藏分组。
func (svc *selectionService) FavoriteCreateGroup(name string) (clipFavoriteGroup, error) {
	return svc.shell.clipboard().createFavoriteGroupData(context.Background(), name)
}

// FavoriteSet 收藏（true）或取消收藏（false）这张图；取消会把挂的分组一起摘掉。
func (svc *selectionService) FavoriteSet(id int64, value bool) (selectionFavoriteState, error) {
	if id <= 0 {
		return selectionFavoriteState{}, errors.New("收藏状态无效，请重新点一次收藏")
	}
	return svc.shell.clipboard().setFavoriteData(context.Background(), id, value)
}

// FavoriteSetGroups 整组替换这张图挂的自定义分组；groupIDs 为空回默认分组，进组即收藏。
func (svc *selectionService) FavoriteSetGroups(id int64, groupIDs any) (selectionFavoriteState, error) {
	if id <= 0 {
		return selectionFavoriteState{}, errors.New("收藏状态无效，请重新点一次收藏")
	}
	ids, err := parseFavoriteGroupIDs(groupIDs)
	if err != nil {
		return selectionFavoriteState{}, err
	}
	return svc.shell.clipboard().setFavoriteGroupsData(context.Background(), id, ids)
}

func parseFavoriteGroupIDs(value any) ([]int64, error) {
	if value == nil {
		return []int64{}, nil
	}
	ids, ok := clipInt64Slice(value)
	if !ok {
		return nil, errors.New("收藏分组参数无效")
	}
	return ids, nil
}

// FavoriteCapture 把本轮成图记进历史并标收藏，返回它的历史 id 与分组状态。
// 成图编码跟「复制」同一套：普通/圆角走 prepareScreenshot + encodeImagePNG，长图走 encodeLongOutputPNG。
func (svc *selectionService) FavoriteCapture(rect frameRect, longToken string, rounded bool, innerW, innerH float64) (selectionFavoriteState, error) {
	live := svc.session()
	if live == nil {
		return selectionFavoriteState{}, errors.New("这一轮截图已经结束")
	}
	live.mu.Lock()
	closed := live.closed
	live.mu.Unlock()
	if closed {
		return selectionFavoriteState{}, errors.New("这一轮截图已经结束")
	}
	var data []byte
	var err error
	if strings.TrimSpace(longToken) != "" {
		long := svc.shell.lastLongImage()
		if long == nil {
			return selectionFavoriteState{}, errors.New("长图已失效，请重新接长")
		}
		data, err = encodeLongOutputPNG(long, rounded)
	} else {
		frame := live.frameSnapshot()
		if frame == nil {
			return selectionFavoriteState{}, errors.New("这一轮截图已经结束")
		}
		sel, pixelsErr := selectionToPixels(rect, innerW, innerH, frame)
		if pixelsErr != nil {
			return selectionFavoriteState{}, pixelsErr
		}
		img, shotErr := prepareScreenshot(frame.Image, sel, rounded)
		if shotErr != nil {
			return selectionFavoriteState{}, errors.New("成图裁切失败：" + shotErr.Error())
		}
		data, err = encodeImagePNG(img)
	}
	if err != nil {
		return selectionFavoriteState{}, errors.New("成图编码失败：" + err.Error())
	}
	return svc.shell.clipboard().favoriteCapture(context.Background(), data)
}
