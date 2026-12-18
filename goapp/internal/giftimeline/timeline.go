// Package giftimeline 只读自家 GIF87a/89a 元数据并维护虚拟剪辑时间线。
// 不解 LZW、不碰像素、不读真实文件；所有判定都在调用方给的字节上完成。
package giftimeline

import "errors"

const (
	// MaxBytes 是单份 GIF 的字节上限。
	MaxBytes     = 48 * 1024 * 1024
	maxDimension = 4096
	maxPixels    = 4000000
	maxFrames    = 512
	maxDuration  = 31000
)

// Frame 是一段解码帧在时间线上的位置。SourceIndex 为 0 表示这条时间线来自
// 原始解析；Remove 生成的帧会把原帧号写进来。
type Frame struct {
	Index       int `json:"index"`
	SourceIndex int `json:"sourceIndex"`
	StartMs     int `json:"startMs"`
	DurationMs  int `json:"durationMs"`
}

// Source 返回导出应回落的原解码帧号。
func (f Frame) Source() int {
	if f.SourceIndex != 0 {
		return f.SourceIndex
	}
	return f.Index
}

// Timeline 是宽高、总时长与连续帧序列。
type Timeline struct {
	Width      int     `json:"width"`
	Height     int     `json:"height"`
	DurationMs int     `json:"durationMs"`
	Frames     []Frame `json:"frames"`
}

// Cut 是 Trim 的结果段：index 一律回落到原解码帧号，elapsedMs 从 0 连续累加。
type Cut struct {
	Index      int `json:"index"`
	ElapsedMs  int `json:"elapsedMs"`
	DurationMs int `json:"durationMs"`
}

// span 是 data 上的半开字节区间。
type span struct {
	start int
	end   int
}

// frameSpan 记录一帧复制导出所需的两段字节与元数据。
type frameSpan struct {
	index       int
	gce         span
	image       span
	delayMs     int
	transparent bool
}

// Parse 严限自家 GIF：全幅、GCE dispose=1/userInput=0、透明位可开；
// 扩展只认自家 NETSCAPE2.0 无限循环；坏截断/越界明确拒绝，不伪造数据。
func Parse(data []byte) (Timeline, error) {
	timeline, _, _, err := parseDetailed(data)
	return timeline, err
}

func parseDetailed(data []byte) (Timeline, []span, []frameSpan, error) {
	if len(data) == 0 || len(data) > MaxBytes {
		return Timeline{}, nil, nil, errors.New("GIF 字节超过限制")
	}
	p := parser{data: data}
	header, err := p.text(6)
	if err != nil {
		return Timeline{}, nil, nil, err
	}
	if header != "GIF89a" && header != "GIF87a" {
		return Timeline{}, nil, nil, errors.New("不是 GIF")
	}
	width, err := p.u16()
	if err != nil {
		return Timeline{}, nil, nil, err
	}
	height, err := p.u16()
	if err != nil {
		return Timeline{}, nil, nil, err
	}
	packed, err := p.u8()
	if err != nil {
		return Timeline{}, nil, nil, err
	}
	if width == 0 || height == 0 || width > maxDimension || height > maxDimension || width*height > maxPixels {
		return Timeline{}, nil, nil, errors.New("GIF 尺寸超过限制")
	}
	if err := p.skip(2); err != nil {
		return Timeline{}, nil, nil, err
	}
	if packed&0x80 != 0 {
		if err := p.skip(3 * (1 << ((packed & 7) + 1))); err != nil {
			return Timeline{}, nil, nil, err
		}
	}

	delaySet := false
	delay := 0
	durationMs := 0
	trailer := false
	frames := make([]Frame, 0, 8)
	var extensions []span
	var spans []frameSpan
	pendingGCE := false
	gceStart, gceEnd := 0, 0
	transparentBit := false
	for p.pos < len(data) {
		tag, err := p.u8()
		if err != nil {
			return Timeline{}, nil, nil, err
		}
		tagPos := p.pos - 1
		switch tag {
		case 0x3b:
			trailer = true
		case 0x21:
			label, err := p.u8()
			if err != nil {
				return Timeline{}, nil, nil, err
			}
			if label == 0xf9 {
				if delaySet {
					return Timeline{}, nil, nil, errors.New("无效 GCE")
				}
				size, err := p.u8()
				if err != nil {
					return Timeline{}, nil, nil, err
				}
				if size != 4 {
					return Timeline{}, nil, nil, errors.New("无效 GCE")
				}
				flags, err := p.u8()
				if err != nil {
					return Timeline{}, nil, nil, err
				}
				delayValue, err := p.u16()
				if err != nil {
					return Timeline{}, nil, nil, err
				}
				delay = delayValue * 10
				transparentBit = flags&1 != 0
				if _, err := p.u8(); err != nil { // 透明色索引
					return Timeline{}, nil, nil, err
				}
				if (flags&0xfe) != 4 || delay < 10 {
					return Timeline{}, nil, nil, errors.New("仅支持自家全幅 GIF")
				}
				terminator, err := p.u8()
				if err != nil {
					return Timeline{}, nil, nil, err
				}
				if terminator != 0 {
					return Timeline{}, nil, nil, errors.New("仅支持自家全幅 GIF")
				}
				delaySet = true
				pendingGCE = true
				gceStart, gceEnd = tagPos, p.pos
			} else if label == 0xff {
				size, err := p.u8()
				if err != nil {
					return Timeline{}, nil, nil, err
				}
				if size != 11 {
					return Timeline{}, nil, nil, errors.New("不支持的 GIF 扩展")
				}
				name, err := p.text(11)
				if err != nil {
					return Timeline{}, nil, nil, err
				}
				if name != "NETSCAPE2.0" {
					return Timeline{}, nil, nil, errors.New("不支持的 GIF 扩展")
				}
				first, err := p.u8()
				if err != nil {
					return Timeline{}, nil, nil, err
				}
				if first != 3 {
					return Timeline{}, nil, nil, errors.New("无效 GIF 循环扩展")
				}
				second, err := p.u8()
				if err != nil {
					return Timeline{}, nil, nil, err
				}
				if second != 1 {
					return Timeline{}, nil, nil, errors.New("无效 GIF 循环扩展")
				}
				loop, err := p.u16()
				if err != nil {
					return Timeline{}, nil, nil, err
				}
				if loop != 0 {
					return Timeline{}, nil, nil, errors.New("无效 GIF 循环扩展")
				}
				end, err := p.u8()
				if err != nil {
					return Timeline{}, nil, nil, err
				}
				if end != 0 {
					return Timeline{}, nil, nil, errors.New("无效 GIF 循环扩展")
				}
				// All accepted loop blocks have the same bytes and semantics. Keep the
				// first so repeated legacy blocks cannot grow the index unboundedly.
				if len(extensions) == 0 {
					extensions = append(extensions, span{tagPos, p.pos})
				}
			} else {
				return Timeline{}, nil, nil, errors.New("不支持的 GIF 扩展")
			}
		case 0x2c:
			imageStart := tagPos
			x, err := p.u16()
			if err != nil {
				return Timeline{}, nil, nil, err
			}
			y, err := p.u16()
			if err != nil {
				return Timeline{}, nil, nil, err
			}
			w, err := p.u16()
			if err != nil {
				return Timeline{}, nil, nil, err
			}
			h, err := p.u16()
			if err != nil {
				return Timeline{}, nil, nil, err
			}
			flags, err := p.u8()
			if err != nil {
				return Timeline{}, nil, nil, err
			}
			if x != 0 || y != 0 || w != width || h != height || flags&0x78 != 0 || !delaySet || !pendingGCE {
				return Timeline{}, nil, nil, errors.New("仅支持自家全幅 GIF")
			}
			if flags&0x80 != 0 {
				if err := p.skip(3 * (1 << ((flags & 7) + 1))); err != nil {
					return Timeline{}, nil, nil, err
				}
			}
			codeSize, err := p.u8()
			if err != nil {
				return Timeline{}, nil, nil, err
			}
			if codeSize < 2 || codeSize > 8 {
				return Timeline{}, nil, nil, errors.New("无效 LZW 头")
			}
			if p.pos < len(data) && data[p.pos] == 0 {
				return Timeline{}, nil, nil, errors.New("空 GIF 图像")
			}
			if err := p.blocks(); err != nil {
				return Timeline{}, nil, nil, err
			}
			spans = append(spans, frameSpan{index: len(frames), gce: span{gceStart, gceEnd},
				image: span{imageStart, p.pos}, delayMs: delay, transparent: transparentBit})
			frames = append(frames, Frame{Index: len(frames), StartMs: durationMs, DurationMs: delay})
			durationMs += delay
			delaySet = false
			pendingGCE = false
			if len(frames) > maxFrames || durationMs > maxDuration {
				return Timeline{}, nil, nil, errors.New("GIF 时间或帧数超过限制")
			}
		default:
			return Timeline{}, nil, nil, errors.New("无效 GIF 结构")
		}
		if trailer {
			break
		}
	}
	if !trailer || p.pos != len(data) || len(frames) == 0 || delaySet {
		return Timeline{}, nil, nil, errors.New("GIF 结构不完整")
	}
	return Timeline{Width: width, Height: height, DurationMs: durationMs, Frames: frames}, extensions, spans, nil
}

// Trim 取 [startMs,endMs) 的可见段，index 回落到原解码帧号。
func Trim(timeline Timeline, startMs, endMs int) ([]Cut, error) {
	if err := validateTimeline(timeline); err != nil {
		return nil, err
	}
	if err := validateRange(startMs, endMs, timeline.DurationMs); err != nil {
		return nil, err
	}
	cuts := make([]Cut, 0, len(timeline.Frames))
	elapsed := 0
	for _, frame := range timeline.Frames {
		duration := minInt(endMs, frame.StartMs+frame.DurationMs) - maxInt(startMs, frame.StartMs)
		if duration <= 0 {
			continue
		}
		cuts = append(cuts, Cut{Index: frame.Source(), ElapsedMs: elapsed, DurationMs: duration})
		elapsed += duration
	}
	return cuts, nil
}

// Remove 删掉 [startMs,endMs)，返回新的连续虚拟时间线；不改传入值。
func Remove(timeline Timeline, startMs, endMs int) (Timeline, error) {
	if err := validateTimeline(timeline); err != nil {
		return Timeline{}, err
	}
	if err := validateRange(startMs, endMs, timeline.DurationMs); err != nil {
		return Timeline{}, errors.New("删除范围需为有效的 10ms 刻度")
	}
	if timeline.DurationMs-(endMs-startMs) < 10 {
		return Timeline{}, errors.New("删除后必须至少保留 10ms")
	}
	frames := make([]Frame, 0, len(timeline.Frames))
	durationMs := 0
	for _, frame := range timeline.Frames {
		source := frame.Source()
		from, to := frame.StartMs, frame.StartMs+frame.DurationMs
		pieces := [][2]int{{from, minInt(to, startMs)}, {maxInt(from, endMs), to}}
		for _, piece := range pieces {
			kept := piece[1] - piece[0]
			if kept <= 0 {
				continue
			}
			if len(frames) > 0 && frames[len(frames)-1].SourceIndex == source {
				frames[len(frames)-1].DurationMs += kept
				durationMs += kept
				continue
			}
			frames = append(frames, Frame{Index: len(frames), SourceIndex: source,
				StartMs: durationMs, DurationMs: kept})
			durationMs += kept
		}
	}
	if len(frames) == 0 || durationMs < 10 {
		return Timeline{}, errors.New("删除后必须至少保留 10ms")
	}
	return Timeline{Width: timeline.Width, Height: timeline.Height, DurationMs: durationMs, Frames: frames}, nil
}

func validateTimeline(timeline Timeline) error {
	invalid := errors.New("GIF 时间线无效")
	if len(timeline.Frames) == 0 || len(timeline.Frames) > maxFrames || timeline.DurationMs < 10 || timeline.DurationMs > maxDuration {
		return invalid
	}
	if timeline.Width < 1 || timeline.Height < 1 || timeline.Width > maxDimension || timeline.Height > maxDimension || timeline.Width*timeline.Height > maxPixels {
		return invalid
	}
	at, previous := 0, -1
	for i, f := range timeline.Frames {
		source := f.Source()
		if f.Index != i || source <= previous || source >= maxFrames || f.StartMs != at || f.DurationMs < 10 || f.DurationMs%10 != 0 || f.DurationMs > timeline.DurationMs-at {
			return invalid
		}
		previous = source
		at += f.DurationMs
	}
	if at != timeline.DurationMs {
		return invalid
	}
	return nil
}

func validateRange(startMs, endMs, total int) error {
	if !onGrid(startMs) || !onGrid(endMs) || startMs < 0 || endMs > total || endMs <= startMs {
		return errors.New("首尾需为有效的 10ms 刻度")
	}
	return nil
}

func onGrid(value int) bool {
	return value >= 0 && value <= 9007199254740991 && value%10 == 0
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

type parser struct {
	data []byte
	pos  int
}

func (p *parser) need(n int) error {
	if p.pos+n > len(p.data) {
		return errors.New("GIF 结构截断")
	}
	return nil
}

func (p *parser) u8() (byte, error) {
	if err := p.need(1); err != nil {
		return 0, err
	}
	value := p.data[p.pos]
	p.pos++
	return value, nil
}

func (p *parser) u16() (int, error) {
	low, err := p.u8()
	if err != nil {
		return 0, err
	}
	high, err := p.u8()
	if err != nil {
		return 0, err
	}
	return int(low) | int(high)<<8, nil
}

func (p *parser) skip(n int) error {
	if err := p.need(n); err != nil {
		return err
	}
	p.pos += n
	return nil
}

func (p *parser) text(n int) (string, error) {
	if err := p.need(n); err != nil {
		return "", err
	}
	value := string(p.data[p.pos : p.pos+n])
	p.pos += n
	return value, nil
}

func (p *parser) blocks() error {
	for {
		size, err := p.u8()
		if err != nil {
			return err
		}
		if size == 0 {
			return nil
		}
		if err := p.skip(int(size)); err != nil {
			return err
		}
	}
}
