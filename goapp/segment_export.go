package main

import (
	"errors"
	"fmt"
)

// 分段导出的纯数学：与原版 core/segment-export.js 同一条规则，不碰像素与文件系统。
// 每段最高 2400 像素；窄图按 2×图宽收窄；相邻重叠约 120 像素且不超过段高 10%；
// 最后一段贴底，不重复整段前段；去重叠后按顺序拼接必须逐像素等于原图。

const (
	defaultSegmentHeight  = 2400
	defaultSegmentOverlap = 120
	maxSegmentCount       = 500
	// 整图容量闸与编辑/复制同一条：分段不是绕过编辑容量的后门。
	maxEditPixels = 36_000_000
	maxEditSide   = 30000
)

type segmentRange struct {
	Index  int
	Top    int
	Height int
}

type segmentPlan struct {
	Width         int
	Height        int
	SegmentHeight int
	Overlap       int
	Step          int
	Segments      []segmentRange
}

// planSegments 按整图尺寸算分段计划，段数与边界全部按同一份规则重算。
func planSegments(width, height int) (segmentPlan, error) {
	if width <= 0 || height <= 0 {
		return segmentPlan{}, errors.New("分段尺寸无效")
	}
	if width > maxEditSide || height > maxEditSide {
		return segmentPlan{}, errors.New("分段尺寸超过限制")
	}
	// 窄图按 2×图宽收窄，避免一条细长图被切成几十片；至少 1 像素高。
	segmentHeight := width * 2
	if segmentHeight < 1 {
		segmentHeight = 1
	}
	if segmentHeight > defaultSegmentHeight {
		segmentHeight = defaultSegmentHeight
	}
	overlap := defaultSegmentOverlap
	if overlap > segmentHeight/10 {
		overlap = segmentHeight / 10
	}
	if overlap > segmentHeight-1 {
		overlap = segmentHeight - 1
	}
	if overlap < 0 {
		overlap = 0
	}
	step := segmentHeight - overlap
	if step <= 0 {
		return segmentPlan{}, errors.New("分段步长无效")
	}
	plan := segmentPlan{Width: width, Height: height, SegmentHeight: segmentHeight, Overlap: overlap, Step: step}
	if height <= segmentHeight {
		plan.Segments = []segmentRange{{Index: 0, Top: 0, Height: height}}
		return plan, nil
	}
	// 固定步长前进，第一段从 0 开始；最后一段只补到图底，不会重复整张前段。
	for top := 0; ; top += step {
		if len(plan.Segments) >= maxSegmentCount {
			return segmentPlan{}, fmt.Errorf("这张图会超过 %d 段上限；请缩窄长图或先裁切", maxSegmentCount)
		}
		remaining := height - top
		if remaining <= segmentHeight {
			plan.Segments = append(plan.Segments, segmentRange{Index: len(plan.Segments), Top: top, Height: remaining})
			break
		}
		plan.Segments = append(plan.Segments, segmentRange{Index: len(plan.Segments), Top: top, Height: segmentHeight})
	}
	return plan, nil
}

// segmentFileName 文件名统一由主进程生成：序号零填充到总段数的位数，天然保持自然顺序。
func segmentFileName(index, total int) (string, error) {
	if index < 0 || total <= 0 || index >= total {
		return "", errors.New("分段序号无效")
	}
	digits := len(fmt.Sprintf("%d", total))
	if digits < 2 {
		digits = 2
	}
	return fmt.Sprintf("%0*d.png", digits, index+1), nil
}

// checkEditSize 是编辑/导出共用的容量闸：36M 像素、边长 30000。
func checkEditSize(width, height int) error {
	if width < 1 || height < 1 || width > maxEditSide || height > maxEditSide {
		return errors.New("图片超出编辑容量，原图仍可直接保存或复制")
	}
	if width*height > maxEditPixels {
		return errors.New("图片超出编辑容量，原图仍可直接保存或复制")
	}
	return nil
}
