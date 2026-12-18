package giftimeline

import "errors"

// RewriteOpaqueCuts 把 Parse 通过的全幅、无透明位 GIF 按 cuts 重排导出：
// 保留原头/全局颜色表、原合法循环扩展与选中帧的图像描述/局部调色板/LZW 块字节，
// 只改写每帧 GCE 的 delay（cut 时长），末尾补 trailer。
// 透明帧、坏 cuts 与超限一律拒绝，不输出半份结果。
func RewriteOpaqueCuts(data []byte, cuts []Cut) ([]byte, error) {
	if len(cuts) == 0 {
		return nil, errors.New("没有可导出的 cut")
	}
	if len(cuts) > maxFrames {
		return nil, errors.New("导出帧数超过限制")
	}
	_, extensions, spans, err := parseDetailed(data)
	if err != nil {
		return nil, err
	}
	for _, frame := range spans {
		if frame.transparent {
			return nil, errors.New("透明帧暂不支持导出")
		}
	}

	elapsed := 0
	previousIndex := -1
	header := headerEnd(extensions, spans)
	outBytes := header + 1 // trailer
	for _, ext := range extensions {
		outBytes += ext.end - ext.start
	}
	for _, cut := range cuts {
		if cut.Index < 0 || cut.Index >= len(spans) {
			return nil, errors.New("cut 指向不存在的原帧")
		}
		if cut.Index <= previousIndex {
			return nil, errors.New("cut 乱序或重复")
		}
		previousIndex = cut.Index
		if cut.ElapsedMs != elapsed {
			return nil, errors.New("cut 时间不连续")
		}
		duration := cut.DurationMs
		if !onGrid(duration) || duration < 10 || duration > maxDuration {
			return nil, errors.New("cut 时长必须是有效的 10ms 刻度")
		}
		if duration > spans[cut.Index].delayMs {
			return nil, errors.New("cut 时长超过原帧")
		}
		elapsed += duration
		f := spans[cut.Index]
		outBytes += f.gce.end - f.gce.start + f.image.end - f.image.start
	}
	if elapsed < 10 || elapsed > maxDuration {
		return nil, errors.New("导出总时长超过限制")
	}

	if outBytes > MaxBytes {
		return nil, errors.New("GIF 字节超过限制")
	}
	out := make([]byte, 0, outBytes)
	out = append(out, data[:header]...)
	for _, extension := range extensions {
		out = append(out, data[extension.start:extension.end]...)
	}
	for _, cut := range cuts {
		frame := spans[cut.Index]
		var gce [8]byte
		copy(gce[:], data[frame.gce.start:frame.gce.end])
		value := cut.DurationMs / 10
		gce[4] = byte(value)
		gce[5] = byte(value >> 8)
		out = append(out, gce[:]...)
		out = append(out, data[frame.image.start:frame.image.end]...)
	}
	out = append(out, 0x3b)
	return out, nil
}

// headerEnd 复用同一次解析记录下来的边界：头部与全局颜色表恰好在第一个
// 扩展或第一帧 GCE 之前结束；parseDetailed 不允许其它顶层结构夹在中间。
func headerEnd(extensions []span, spans []frameSpan) int {
	end := 1 << 62
	for _, extension := range extensions {
		if extension.start < end {
			end = extension.start
		}
	}
	for _, frame := range spans {
		if frame.gce.start < end {
			end = frame.gce.start
		}
	}
	if end == 1<<62 {
		return 0
	}
	return end
}
