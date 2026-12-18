package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"time"
)

// 长截图连续取帧源：旧 WGC helper 的 scroll 协议（无 --snapshot 参数）。
// stdin N 取一帧、Q 结束；stdout 为 JGC2 20 字节头 + flags=1 时的 RGBA。
const (
	scrollMaxPixels    = 16_000_000
	scrollFrameTimeout = 12 * time.Second
	scrollQuitWait     = time.Second
)

// ScrollSource 是单条长截取帧流。同一时刻只允许一个 Next；Close 幂等。
type ScrollSource struct {
	width  int
	height int

	input      io.WriteCloser
	output     *bufio.Reader
	outputPipe *os.File
	stderr     limitedBuffer
	done       chan struct{}

	ctx    context.Context
	cancel context.CancelFunc

	mu        sync.Mutex
	inFlight  bool
	closed    bool
	closeOnce sync.Once

	frameTimeout time.Duration
	lastSeq      uint32
	lastPixels   []byte // 私有只读前帧，仅用于按字节去重
}

// OpenScrollSource 启动旧 helper，建立连续取帧源。roi 为物理矩形，预算 16M。
func OpenScrollSource(ctx context.Context, exePath string, roi image.Rectangle) (*ScrollSource, error) {
	return openContinuousSource(ctx, exePath, roi, false)
}

func openContinuousSource(ctx context.Context, exePath string, roi image.Rectangle, record bool) (*ScrollSource, error) {
	purpose := ""
	if record {
		purpose = "--record"
	}
	return openFrameSource(ctx, exePath, roi, purpose)
}

func openFrameSource(ctx context.Context, exePath string, roi image.Rectangle, purpose string) (*ScrollSource, error) {
	if ctx == nil {
		return nil, errors.New("采集上下文为空")
	}
	if err := validateHelperPath(exePath); err != nil {
		return nil, err
	}
	if err := validateROI(roi, scrollMaxPixels); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	args := []string{strconv.Itoa(roi.Min.X), strconv.Itoa(roi.Min.Y),
		strconv.Itoa(roi.Dx()), strconv.Itoa(roi.Dy())}
	if purpose != "" {
		args = append(args, purpose)
	}
	cmd := exec.CommandContext(ctx, exePath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.WaitDelay = scrollQuitWait
	input, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	outputPipe, stdout, err := os.Pipe()
	if err != nil {
		_ = input.Close()
		cancel()
		return nil, err
	}
	s := &ScrollSource{
		width: roi.Dx(), height: roi.Dy(),
		input: input, output: bufio.NewReader(outputPipe), outputPipe: outputPipe,
		done: make(chan struct{}), ctx: ctx, cancel: cancel, frameTimeout: scrollFrameTimeout,
	}
	// 自持 stdout 读端，避免 Wait 在 EOF/半帧检查前替我们关闭管道。
	cmd.Stdout, cmd.Stderr = stdout, &s.stderr
	if err := cmd.Start(); err != nil {
		_ = input.Close()
		_ = outputPipe.Close()
		_ = stdout.Close()
		cancel()
		return nil, fmt.Errorf("原生连续采集无法启动：%w", err)
	}
	_ = stdout.Close()
	go func() {
		_ = cmd.Wait()
		close(s.done)
	}()
	return s, nil
}

// Next 取一帧新鲜像素。flags=0 或与前帧逐字节相同返回 ErrNoFreshFrame；
// 协议错误、半帧、超时、取消一律 fail-closed。
func (s *ScrollSource) Next() (*image.NRGBA, error) {
	if s == nil {
		return nil, errors.New("连续采集源为空")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("连续采集源已关闭")
	}
	if s.inFlight {
		s.mu.Unlock()
		return nil, errors.New("已有连续采集帧在进行中")
	}
	s.inFlight = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.inFlight = false
		s.mu.Unlock()
	}()

	frameCtx, cancel := context.WithTimeout(s.ctx, s.frameTimeout)
	defer cancel()
	if err := writeAllTimeout(frameCtx, s.input, []byte{'N'}); err != nil {
		return nil, s.failClosed(fmt.Errorf("连续采集指令写入失败：%w", err))
	}
	header := make([]byte, captureHeaderSize)
	if err := readFullTimeout(frameCtx, s.output, header); err != nil {
		return nil, s.failClosed(fmt.Errorf("连续采集帧头读取失败：%w", err))
	}
	if string(header[:4]) != captureMagic {
		return nil, s.failClosed(errors.New("连续采集帧头标识不符"))
	}
	w := int(binary.LittleEndian.Uint32(header[4:8]))
	h := int(binary.LittleEndian.Uint32(header[8:12]))
	seq := binary.LittleEndian.Uint32(header[12:16])
	flags := binary.LittleEndian.Uint32(header[16:20])
	if w != s.width || h != s.height {
		return nil, s.failClosed(errors.New("连续采集帧尺寸不符"))
	}
	if flags == 0 {
		if seq == 0 || seq != s.lastSeq {
			return nil, s.failClosed(errors.New("连续采集无新帧序号不符"))
		}
		if s.output.Buffered() > 0 {
			return nil, s.failClosed(errors.New("连续采集无新帧不能含像素"))
		}
		return nil, ErrNoFreshFrame
	}
	if flags > 1 {
		return nil, s.failClosed(errors.New("连续采集帧标志无效"))
	}
	if seq <= s.lastSeq {
		return nil, s.failClosed(errors.New("连续采集帧序号未前进"))
	}
	payload := make([]byte, w*h*4)
	if err := readFullTimeout(frameCtx, s.output, payload); err != nil {
		return nil, s.failClosed(fmt.Errorf("连续采集像素数据不足：%w", err))
	}
	if s.output.Buffered() > 0 {
		return nil, s.failClosed(errors.New("连续采集回包包含多余数据"))
	}
	s.lastSeq = seq
	if bytes.Equal(payload, s.lastPixels) {
		return nil, ErrNoFreshFrame
	}
	s.lastPixels = append(s.lastPixels[:0], payload...)
	img := &image.NRGBA{Pix: payload, Stride: w * 4, Rect: image.Rect(0, 0, w, h)}
	return img, nil
}

// NextEncoded 是 --video 专用：helper 把新鲜帧编成 JPEG（flags=2，后面跟 uint32 长度 + JPEG 字节）。
// flags=0 / 字节与前帧相同返回 ErrNoFreshFrame；其它不是 JPEG 的协议一律 fail-closed。
func (s *ScrollSource) NextEncoded() ([]byte, error) {
	if s == nil {
		return nil, errors.New("连续采集源为空")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, errors.New("连续采集源已关闭")
	}
	if s.inFlight {
		s.mu.Unlock()
		return nil, errors.New("已有连续采集帧在进行中")
	}
	s.inFlight = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.inFlight = false
		s.mu.Unlock()
	}()

	frameCtx, cancel := context.WithTimeout(s.ctx, s.frameTimeout)
	defer cancel()
	if err := writeAllTimeout(frameCtx, s.input, []byte{'N'}); err != nil {
		return nil, s.failClosed(fmt.Errorf("连续采集指令写入失败：%w", err))
	}
	header := make([]byte, captureHeaderSize)
	if err := readFullTimeout(frameCtx, s.output, header); err != nil {
		return nil, s.failClosed(fmt.Errorf("连续采集帧头读取失败：%w", err))
	}
	if string(header[:4]) != captureMagic {
		return nil, s.failClosed(errors.New("连续采集帧头标识不符"))
	}
	w := int(binary.LittleEndian.Uint32(header[4:8]))
	h := int(binary.LittleEndian.Uint32(header[8:12]))
	seq := binary.LittleEndian.Uint32(header[12:16])
	flags := binary.LittleEndian.Uint32(header[16:20])
	if w != s.width || h != s.height {
		return nil, s.failClosed(errors.New("连续采集帧尺寸不符"))
	}
	if flags == 0 {
		if seq == 0 || seq != s.lastSeq {
			return nil, s.failClosed(errors.New("连续采集无新帧序号不符"))
		}
		if s.output.Buffered() > 0 {
			return nil, s.failClosed(errors.New("连续采集无新帧不能含像素"))
		}
		return nil, ErrNoFreshFrame
	}
	if flags != 2 {
		return nil, s.failClosed(errors.New("连续采集帧标志无效"))
	}
	if seq <= s.lastSeq {
		return nil, s.failClosed(errors.New("连续采集帧序号未前进"))
	}
	lengthBytes := make([]byte, 4)
	if err := readFullTimeout(frameCtx, s.output, lengthBytes); err != nil {
		return nil, s.failClosed(fmt.Errorf("连续采集帧长度读取失败：%w", err))
	}
	length := int(binary.LittleEndian.Uint32(lengthBytes))
	if length <= 0 || length > w*h*4 {
		return nil, s.failClosed(errors.New("连续采集帧长度无效"))
	}
	payload := make([]byte, length)
	if err := readFullTimeout(frameCtx, s.output, payload); err != nil {
		return nil, s.failClosed(fmt.Errorf("连续采集像素数据不足：%w", err))
	}
	if s.output.Buffered() > 0 {
		return nil, s.failClosed(errors.New("连续采集回包包含多余数据"))
	}
	s.lastSeq = seq
	if bytes.Equal(payload, s.lastPixels) {
		return nil, ErrNoFreshFrame
	}
	s.lastPixels = append(s.lastPixels[:0], payload...)
	return payload, nil
}

// Close 幂等：无在飞帧时写 Q 优雅退出，超时回收；只销毁本 helper。
func (s *ScrollSource) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		s.closed = true
		inFlight := s.inFlight
		s.mu.Unlock()
		if !inFlight {
			_, _ = s.input.Write([]byte{'Q'})
			_ = s.input.Close()
			select {
			case <-s.done:
			case <-time.After(scrollQuitWait):
				s.cancel()
				<-s.done
			}
		} else {
			s.cancel()
			<-s.done
		}
		s.cancel()
		_ = s.outputPipe.Close()
	})
	return nil
}

// failClosed 标记关闭、取消并回收本 helper；协议错误后不再接受 Next。
func (s *ScrollSource) failClosed(err error) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return err
	}
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	<-s.done
	_ = s.outputPipe.Close()
	return s.stderr.with(err)
}

func writeAllTimeout(ctx context.Context, w io.Writer, p []byte) error {
	ch := make(chan error, 1)
	go func() {
		_, err := w.Write(p)
		ch <- err
	}()
	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func readFullTimeout(ctx context.Context, r io.Reader, p []byte) error {
	ch := make(chan error, 1)
	go func() {
		_, err := io.ReadFull(r, p)
		ch <- err
	}()
	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
