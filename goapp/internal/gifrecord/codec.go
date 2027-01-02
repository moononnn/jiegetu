// Package gifrecord 把调用方已量化好的全幅 *image.Paletted 帧编码成自家 GIF。
// 不做量化、圆角遮罩或像素解码；只负责 GIF 封装、局部调色板与 LZW 压缩。
package gifrecord

import (
	"bytes"
	"compress/lzw"
	"fmt"
	"image"
	"image/color"
	"sync"

	"goapp/internal/giftimeline"
)

const (
	maxEdge       = 4096
	maxPixels     = 4000000
	frameLimitMs  = 30000
	finishLimitMs = 31000
	minDelayCs    = 1
	maxFrames     = 512
	maxDurationCs = 3100
)

// Error 带稳定 code，便于调用方按类型处理。
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func coded(code, message string) error { return &Error{Code: code, Message: message} }

// Config 是显式上限：尺寸、总像素与输出字节预算。
type Config struct {
	Width    int
	Height   int
	MaxBytes int
}

type heldFrame struct {
	pix            []byte
	palette        color.Palette
	entriesBits    int
	transparentIdx int
}

// Encoder 串行持有“上一帧”，按累计墙钟分配每帧 delay。
type Encoder struct {
	cfg Config

	mu            sync.Mutex
	buf           bytes.Buffer
	headerWritten bool
	held          *heldFrame
	written       int
	writtenCs     int
	lastElapsed   int
	finished      bool
	cancelled     bool
	failed        error
}

func validSize(width, height int) bool {
	return width > 0 && height > 0 && width <= maxEdge && height <= maxEdge && width*height <= maxPixels
}

// NewEncoder 校验配置；不产出任何字节。
func NewEncoder(cfg Config) (*Encoder, error) {
	if !validSize(cfg.Width, cfg.Height) {
		return nil, coded("BAD_SIZE", fmt.Sprintf(
			"GIF 尺寸无效：宽高须为 1..%d 的安全整数，且总像素不超过 %d", maxEdge, maxPixels))
	}
	if cfg.MaxBytes < 1 || cfg.MaxBytes > giftimeline.MaxBytes {
		return nil, coded("BAD_MAX_BYTES", fmt.Sprintf("maxBytes 须在 1..%d 之间", giftimeline.MaxBytes))
	}
	return &Encoder{cfg: cfg}, nil
}

// Frame 接收一帧已量化的全幅画面并记录其到达时刻；真正写出在下一帧或 Finish。
// 调用方之后仍可修改 img，编码器会自己复制一份索引。
func (e *Encoder) Frame(img *image.Paletted, elapsedMs int) error {
	return e.frame(img, elapsedMs, false)
}

// FrameOwned 与 Frame 相同，但接收一帧只归调用方持有、之后不会再改的新帧：
// 连续全幅时直接接管索引切片，不再复制一遍（不存帧池，只少一次中间拷贝）。
func (e *Encoder) FrameOwned(img *image.Paletted, elapsedMs int) error {
	return e.frame(img, elapsedMs, true)
}

func (e *Encoder) frame(img *image.Paletted, elapsedMs int, owned bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.stateError(); err != nil {
		return err
	}
	if err := e.checkElapsed(elapsedMs, frameLimitMs); err != nil {
		return err
	}
	next := e.written + 1
	if e.held != nil {
		next++
	}
	if next > maxFrames {
		return coded("FRAME_LIMIT", fmt.Sprintf("帧数不能超过 %d", maxFrames))
	}
	var (
		pix            []byte
		palette        color.Palette
		entriesBits    int
		transparentIdx int
		err            error
	)
	if owned {
		pix, palette, entriesBits, transparentIdx, err = extractFrameOwned(img, e.cfg.Width, e.cfg.Height)
	} else {
		pix, palette, entriesBits, transparentIdx, err = extractFrame(img, e.cfg.Width, e.cfg.Height)
	}
	if err != nil {
		return err
	}
	if !e.headerWritten {
		if err := e.writeHeader(palette, entriesBits); err != nil {
			return e.fail(err)
		}
	}
	if e.held != nil {
		if err := e.writeHeld(e.held, elapsedMs); err != nil {
			return e.fail(err)
		}
	}
	e.held = &heldFrame{pix: pix, palette: palette, entriesBits: entriesBits, transparentIdx: transparentIdx}
	e.lastElapsed = elapsedMs
	return nil
}

// Finish 写出最后持有的帧并封尾；成功后不可再用。
func (e *Encoder) Finish(elapsedMs int) ([]byte, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.stateError(); err != nil {
		return nil, err
	}
	if err := e.checkElapsed(elapsedMs, finishLimitMs); err != nil {
		return nil, err
	}
	if e.held == nil {
		return nil, coded("NO_FRAMES", "还没有可写出的帧")
	}
	if e.written+1 > maxFrames {
		return nil, coded("FRAME_LIMIT", fmt.Sprintf("帧数不能超过 %d", maxFrames))
	}
	if err := e.writeHeld(e.held, elapsedMs); err != nil {
		return nil, e.fail(err)
	}
	e.held = nil
	e.buf.WriteByte(0x3b)
	out := e.buf.Bytes()
	e.buf = bytes.Buffer{}
	e.finished = true
	return out, nil
}

// Cancel 丢弃未完成的编码状态；结束后再取消是空操作。
func (e *Encoder) Cancel() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.finished {
		return
	}
	e.cancelled = true
	e.failed = nil
	e.held = nil
	e.buf = bytes.Buffer{}
}

func (e *Encoder) fail(err error) error {
	e.failed = err
	e.held = nil
	e.buf = bytes.Buffer{}
	return err
}

func (e *Encoder) stateError() error {
	switch {
	case e.failed != nil:
		return e.failed
	case e.cancelled:
		return coded("CANCELLED", "GIF 编码器已取消")
	case e.finished:
		return coded("FINISHED", "GIF 已经结束，不能再加帧")
	default:
		return nil
	}
}

func (e *Encoder) checkElapsed(value, limit int) error {
	if value < 0 || value > limit {
		return coded("BAD_ELAPSED", fmt.Sprintf("帧时间须在 0..%dms 之间", limit))
	}
	if value < e.lastElapsed {
		return coded("TIME_BACKWARDS", "帧时间不能回退")
	}
	return nil
}

func (e *Encoder) writeHeader(palette color.Palette, entriesBits int) error {
	e.buf.WriteString("GIF89a")
	writeU16(&e.buf, e.cfg.Width)
	writeU16(&e.buf, e.cfg.Height)
	e.buf.WriteByte(byte(0x80 | (entriesBits - 1)))
	e.buf.WriteByte(0)
	e.buf.WriteByte(0)
	e.buf.Write(paletteBytes(palette, entriesBits))
	// NETSCAPE2.0 repeat=0（无限循环）。
	_, _ = e.buf.WriteString("\x21\xff\x0bNETSCAPE2.0\x03\x01\x00\x00\x00")
	e.headerWritten = true
	return e.checkBudgetFor(1)
}

func (e *Encoder) writeHeld(frame *heldFrame, specElapsed int) error {
	delayCs := max(minDelayCs, (specElapsed+5)/10-e.writtenCs)
	if e.writtenCs+delayCs > maxDurationCs {
		return coded("MAX_DURATION", fmt.Sprintf("导出总时长超过 %dms", maxDurationCs*10))
	}
	e.writtenCs += delayCs

	flags := byte(0x04) // disposal=1, userInput=0
	transparent := byte(0)
	if frame.transparentIdx >= 0 {
		flags |= 0x01
		transparent = byte(frame.transparentIdx)
	}
	e.buf.Write([]byte{0x21, 0xf9, 0x04, flags, byte(delayCs), byte(delayCs >> 8), transparent, 0x00})

	first := e.written == 0
	descriptionFlags := byte(0x00)
	if !first {
		descriptionFlags = 0x80 | byte(frame.entriesBits-1)
	}
	e.buf.WriteByte(0x2c)
	writeU16(&e.buf, 0)
	writeU16(&e.buf, 0)
	writeU16(&e.buf, e.cfg.Width)
	writeU16(&e.buf, e.cfg.Height)
	e.buf.WriteByte(descriptionFlags)
	if !first {
		e.buf.Write(paletteBytes(frame.palette, frame.entriesBits))
	}
	litWidth := frame.entriesBits
	if litWidth < 2 {
		litWidth = 2
	}
	e.buf.WriteByte(byte(litWidth))

	var compressed bytes.Buffer
	writer := lzw.NewWriter(&compressed, lzw.LSB, litWidth)
	if _, err := writer.Write(frame.pix); err != nil {
		return coded("ENCODE_FAILED", "LZW 编码失败："+err.Error())
	}
	if err := writer.Close(); err != nil {
		return coded("ENCODE_FAILED", "LZW 编码失败："+err.Error())
	}
	data := compressed.Bytes()
	// Include sub-block lengths, the image terminator and the reserved trailer.
	if err := e.checkBudgetFor(len(data) + (len(data)+254)/255 + 2); err != nil {
		return err
	}
	for len(data) > 0 {
		size := len(data)
		if size > 255 {
			size = 255
		}
		e.buf.WriteByte(byte(size))
		e.buf.Write(data[:size])
		data = data[size:]
	}
	e.buf.WriteByte(0x00)
	e.written++
	return nil
}

func (e *Encoder) checkBudgetFor(extra int) error {
	if projected := e.buf.Len() + extra; projected > e.cfg.MaxBytes {
		return coded("MAX_BYTES", fmt.Sprintf("GIF 需 %d 字节，超过 %d 字节上限", projected, e.cfg.MaxBytes))
	}
	return nil
}

func extractFrame(img *image.Paletted, width, height int) ([]byte, color.Palette, int, int, error) {
	palette, entriesBits, transparentIdx, err := checkPalettedFrame(img, width, height)
	if err != nil {
		return nil, nil, 0, 0, err
	}
	pix := make([]byte, 0, width*height)
	for y := 0; y < height; y++ {
		row := img.Pix[y*img.Stride : y*img.Stride+width]
		for _, index := range row {
			if int(index) >= len(palette) {
				return nil, nil, 0, 0, coded("BAD_FRAME", "像素索引超出调色板范围")
			}
			pix = append(pix, index)
		}
	}
	return pix, append(color.Palette(nil), palette...), entriesBits, transparentIdx, nil
}

// extractFrameOwned 给「帧归调用方所有且不会再用」的路径用：连续全幅直接接管索引切片，
// 不复制像素；非连续或带尾部余量时退回普通复制。调色板仍复制一份防止后续改动影响已入编码器的帧。
func extractFrameOwned(img *image.Paletted, width, height int) ([]byte, color.Palette, int, int, error) {
	palette, entriesBits, transparentIdx, err := checkPalettedFrame(img, width, height)
	if err != nil {
		return nil, nil, 0, 0, err
	}
	if img.Stride != width || len(img.Pix) != width*height {
		return extractFrame(img, width, height)
	}
	for _, index := range img.Pix {
		if int(index) >= len(palette) {
			return nil, nil, 0, 0, coded("BAD_FRAME", "像素索引超出调色板范围")
		}
	}
	return img.Pix, append(color.Palette(nil), palette...), entriesBits, transparentIdx, nil
}

// checkPalettedFrame 校验全幅尺寸、调色板（至多一个全透明色）与像素缓冲完整性。
func checkPalettedFrame(img *image.Paletted, width, height int) (color.Palette, int, int, error) {
	if img == nil || img.Bounds() != image.Rect(0, 0, width, height) {
		return nil, 0, 0, coded("BAD_FRAME",
			fmt.Sprintf("帧数据必须正好是 %d×%d 的全幅 *image.Paletted", width, height))
	}
	palette := img.Palette
	if len(palette) == 0 || len(palette) > 256 {
		return nil, 0, 0, coded("BAD_PALETTE", "调色板必须非空且不超过 256 色")
	}
	entriesBits := 1
	for 1<<entriesBits < len(palette) {
		entriesBits++
	}
	transparentIdx := -1
	for index, entry := range palette {
		if entry == nil {
			return nil, 0, 0, coded("BAD_PALETTE", "调色板含空颜色")
		}
		_, _, _, alpha := entry.RGBA()
		switch {
		case alpha == 0:
			if transparentIdx >= 0 {
				return nil, 0, 0, coded("BAD_PALETTE", "调色板至多允许一个全透明色")
			}
			transparentIdx = index
		case alpha != 0xffff:
			return nil, 0, 0, coded("BAD_PALETTE", "除唯一全透明色外其余颜色必须全不透明")
		}
	}
	stride := img.Stride
	if stride < width || len(img.Pix) < width || (len(img.Pix)-width)/stride < height-1 {
		return nil, 0, 0, coded("BAD_FRAME", "帧像素缓冲不完整")
	}
	return palette, entriesBits, transparentIdx, nil
}

func paletteBytes(palette color.Palette, entriesBits int) []byte {
	count := 1 << entriesBits
	out := make([]byte, count*3)
	for index, entry := range palette {
		r, g, b, _ := entry.RGBA()
		out[index*3+0] = byte(r >> 8)
		out[index*3+1] = byte(g >> 8)
		out[index*3+2] = byte(b >> 8)
	}
	return out
}

func writeU16(buffer *bytes.Buffer, value int) {
	buffer.WriteByte(byte(value & 0xff))
	buffer.WriteByte(byte((value >> 8) & 0xff))
}
