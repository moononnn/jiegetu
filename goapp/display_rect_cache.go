package main

import (
	"image"
	"slices"
	"sync"
)

// displayRectCache 只缓存物理显示器矩形快照（每块屏一个 image.Rectangle），
// 供普通 F1 快路径免掉每次按键都在主线程同步枚举一遍显示器。
// 不缓存像素、不缓存窗口候选、不存任何大对象；真实取帧仍会照常枚举并做
// 拓扑校验，快照过期只会让取帧被拒，不会截出错图。
type displayRectCache struct {
	mu sync.RWMutex
	// enumerate 在构造时固定，之后只读，不必加锁。
	enumerate func() ([]image.Rectangle, error)
	valid     bool
	rects     []image.Rectangle
	// gen 每次 invalidate 递增；枚举期间被作废的结果不再写回缓存。
	gen uint64
}

func newDisplayRectCache(enumerate func() ([]image.Rectangle, error)) *displayRectCache {
	return &displayRectCache{enumerate: enumerate}
}

// plainCaptureDisplayRects 是普通热键快路径的显示器矩形快照缓存。
var plainCaptureDisplayRects = newDisplayRectCache(physicalDisplayRects)

// snapshot 返回快照副本：命中时不枚举；未命中（首次或显示器变化作废后）同步
// 枚举一次并写入缓存，枚举失败原样返回错误。返回值是私有副本，调用方改写
// 它不会污染缓存，也不会污染枚举函数自己的切片。
func (c *displayRectCache) snapshot() ([]image.Rectangle, error) {
	if rects, ok := c.cached(); ok {
		return rects, nil
	}
	c.mu.RLock()
	gen := c.gen
	c.mu.RUnlock()
	rects, err := c.enumerate()
	if err != nil {
		return nil, err
	}
	owned := slices.Clone(rects)
	c.mu.Lock()
	if c.gen == gen {
		c.rects = owned
		c.valid = true
	}
	c.mu.Unlock()
	return slices.Clone(owned), nil
}

func (c *displayRectCache) cached() ([]image.Rectangle, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if !c.valid {
		return nil, false
	}
	return slices.Clone(c.rects), true
}

// invalidate 丢弃快照：显示器增删/分辨率变化，或取帧校验发现快照与真实枚举
// 对不上时调用，下一次 snapshot 重新同步枚举。
func (c *displayRectCache) invalidate() {
	c.mu.Lock()
	c.valid = false
	c.rects = nil
	c.gen++
	c.mu.Unlock()
}
