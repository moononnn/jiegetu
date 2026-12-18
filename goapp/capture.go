package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

// WGC JGC2: N 请求一帧，Q 结束；头为 JGC2 + uint32 width,height,sequence,flags。
const (
	captureHeaderSize  = 20
	captureMagic       = "JGC2"
	captureMaxPixels   = 36_000_000
	captureTimeout     = 12 * time.Second
	captureQuitWait    = time.Second
	captureStderrLimit = 1200
	captureMaxCoord    = 1_000_000
)

var ErrNoFreshFrame = errors.New("原生采集无新帧")

type captureOptions struct {
	timeout   time.Duration
	maxPixels int
}

type Option func(*captureOptions)

func WithTimeout(d time.Duration) Option { return func(o *captureOptions) { o.timeout = d } }
func WithMaxPixels(n int) Option         { return func(o *captureOptions) { o.maxPixels = n } }

// Capture 用绝对路径的 helper 对物理 ROI 取一帧，输出原点为 (0,0) 的 RGBA。
func Capture(ctx context.Context, exePath string, roi image.Rectangle, opts ...Option) (*image.NRGBA, error) {
	o, err := prepareCapture(ctx, exePath, roi, opts)
	if err != nil {
		return nil, err
	}
	return runCapture(ctx, exePath, roi, o.timeout)
}

// prepareCapture 做 Capture 与 captureInto 共用的前置选项、上下文、helper 与 ROI 校验。
func prepareCapture(ctx context.Context, exePath string, roi image.Rectangle, opts []Option) (captureOptions, error) {
	if ctx == nil {
		return captureOptions{}, errors.New("采集上下文为空")
	}
	o := captureOptions{timeout: captureTimeout, maxPixels: captureMaxPixels}
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	if o.timeout <= 0 {
		return captureOptions{}, errors.New("采集超时无效")
	}
	if err := validateHelperPath(exePath); err != nil {
		return captureOptions{}, err
	}
	if err := validateROI(roi, o.maxPixels); err != nil {
		return captureOptions{}, err
	}
	return o, nil
}

func validateHelperPath(p string) error {
	if !filepath.IsAbs(p) {
		return errors.New("原生采集 helper 必须是绝对路径")
	}
	info, err := os.Stat(p)
	if err != nil {
		return fmt.Errorf("原生采集 helper 打不开：%w", err)
	}
	if !info.Mode().IsRegular() {
		return errors.New("原生采集 helper 必须是文件")
	}
	return nil
}

func validateROI(r image.Rectangle, maxPixels int) error {
	if maxPixels <= 0 || maxPixels > captureMaxPixels {
		return errors.New("像素上限无效")
	}
	for _, v := range [...]int{r.Min.X, r.Min.Y, r.Max.X, r.Max.Y} {
		if v < -captureMaxCoord || v > captureMaxCoord {
			return fmt.Errorf("采集坐标超出边界：%v", r)
		}
	}
	w, h := r.Dx(), r.Dy()
	if w < 1 || h < 1 {
		return fmt.Errorf("采集范围无效：%v", r)
	}
	if w > maxPixels/h {
		return fmt.Errorf("采集范围超过像素上限：%v", r)
	}
	return nil
}

// captureInto 用与 Capture 相同的 helper 协议把一帧像素按行读入 dst 的 (dx,dy) 处，
// 不分配整屏临时帧。出错时 dst 可能已有部分写入，调用方应丢弃它。
func captureInto(ctx context.Context, exePath string, roi image.Rectangle, dst *image.NRGBA, dx, dy int, opts ...Option) error {
	o, err := prepareCapture(ctx, exePath, roi, opts)
	if err != nil {
		return err
	}
	if dst == nil {
		return errors.New("采集目标画布为空")
	}
	bounds := dst.Bounds()
	if bounds.Min != (image.Point{}) {
		return errors.New("采集目标画布原点必须为 (0,0)")
	}
	if err := checkDesktopFrame(dst, bounds.Dx(), bounds.Dy()); err != nil {
		return err
	}
	w, h := roi.Dx(), roi.Dy()
	if dx < 0 || dy < 0 || dx > bounds.Dx()-w || dy > bounds.Dy()-h {
		return errors.New("采集目标区域超出画布")
	}
	rowBytes := w * desktopBytesPerPixel
	return runCaptureStream(ctx, exePath, roi, o.timeout, func(output io.Reader) error {
		for row := 0; row < h; row++ {
			d := dst.PixOffset(dx, dy+row)
			if _, err := io.ReadFull(output, dst.Pix[d:d+rowBytes]); err != nil {
				return fmt.Errorf("采集像素数据不足：%w", err)
			}
		}
		return nil
	})
}

func runCapture(ctx context.Context, exePath string, roi image.Rectangle, timeout time.Duration) (*image.NRGBA, error) {
	w, h := roi.Dx(), roi.Dy()
	var img *image.NRGBA
	err := runCaptureStream(ctx, exePath, roi, timeout, func(output io.Reader) error {
		img = image.NewNRGBA(image.Rect(0, 0, w, h))
		if _, err := io.ReadFull(output, img.Pix); err != nil {
			return fmt.Errorf("采集像素数据不足：%w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if img == nil {
		return nil, ErrNoFreshFrame
	}
	return img, nil
}

// runCaptureStream 跑一次 helper 取帧会话；flags=1 时把原始像素流交给 readPixels，
// 其余校验、取消、收尾与错误包装与原来的 Capture 完全一致。
func runCaptureStream(ctx context.Context, exePath string, roi image.Rectangle, timeout time.Duration, readPixels func(io.Reader) error) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	w, h := roi.Dx(), roi.Dy()
	cmd := exec.CommandContext(ctx, exePath, strconv.Itoa(roi.Min.X), strconv.Itoa(roi.Min.Y), strconv.Itoa(w), strconv.Itoa(h), "--snapshot")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.WaitDelay = captureQuitWait
	stdin, input, err := os.Pipe()
	if err != nil {
		return err
	}
	defer stdin.Close()
	defer input.Close()
	// 自己持有读端：cmd.Wait 不会提前关闭它并丢掉最后一段帧数据。
	output, stdout, err := os.Pipe()
	if err != nil {
		return err
	}
	defer output.Close()
	defer stdout.Close()
	var stderr limitedBuffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, &stderr
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("原生采集无法启动：%w", err)
	}
	// 仅诊断：spawn/header/pixels/exit 都是距命令开始前的毫秒数，用来拆分取帧耗时。
	diag.Record("capture-helper-start", map[string]any{"ms": time.Since(started).Milliseconds()})
	_ = stdin.Close()
	_ = stdout.Close()
	wait := make(chan error, 1)
	go func() { wait <- cmd.Wait() }()

	fail := func(reason error) error {
		cause := ctx.Err()
		cancel()
		_ = input.Close()
		<-wait
		if cause != nil {
			reason = fmt.Errorf("%v：%w", reason, cause)
		}
		return stderr.with(reason)
	}
	// 单次快照只取一帧。helper 按序处理命令，写完像素即可读 Q 释放资源，
	// 不必等接收端读完最后一批像素再发退出指令。
	if _, err := input.Write([]byte{'N', 'Q'}); err != nil {
		return fail(fmt.Errorf("采集指令写入失败：%w", err))
	}
	var header [captureHeaderSize]byte
	if _, err := io.ReadFull(output, header[:]); err != nil {
		return fail(fmt.Errorf("采集帧头读取失败：%w", err))
	}
	diag.Record("capture-helper-header", map[string]any{"ms": time.Since(started).Milliseconds()})
	if string(header[:4]) != captureMagic {
		return fail(errors.New("采集帧头标识不符"))
	}
	if binary.LittleEndian.Uint32(header[4:8]) != uint32(w) || binary.LittleEndian.Uint32(header[8:12]) != uint32(h) {
		return fail(errors.New("采集帧尺寸不符"))
	}
	if binary.LittleEndian.Uint32(header[12:16]) != 1 {
		return fail(errors.New("采集帧序号无效"))
	}
	flags := binary.LittleEndian.Uint32(header[16:20])
	if flags > 1 {
		return fail(errors.New("采集帧标志无效"))
	}
	if flags == 1 {
		if readPixels == nil {
			return fail(errors.New("采集帧缺少像素接收方"))
		}
		if err := readPixels(output); err != nil {
			return fail(err)
		}
		_ = input.Close()
		diag.Record("capture-helper-pixels", map[string]any{"ms": time.Since(started).Milliseconds()})
		// 帧头已校验、像素字节也读齐了：不再等 helper 收尾。退出由后台收，
		// 超时未退就杀掉；它退出后的报错和多余字节与已到手的完整帧无关。
		go func() {
			select {
			case <-wait:
			case <-time.After(captureQuitWait):
				_ = cmd.Process.Kill()
				<-wait
			}
		}()
		return nil
	}
	_ = input.Close()
	diag.Record("capture-helper-pixels", map[string]any{"ms": time.Since(started).Milliseconds()})
	timer := time.NewTimer(captureQuitWait)
	defer timer.Stop()
	select {
	case err := <-wait:
		if err != nil {
			return stderr.with(fmt.Errorf("采集收尾失败：%w", err))
		}
		var extra [1]byte
		if n, err := output.Read(extra[:]); n != 0 || err != io.EOF {
			return errors.New("采集回包包含多余数据")
		}
		diag.Record("capture-helper-exit", map[string]any{"ms": time.Since(started).Milliseconds()})
	case <-timer.C:
		return fail(errors.New("采集收尾超时"))
	}
	return ErrNoFreshFrame
}

// 吸收完整 stderr，最多保留前 captureStderrLimit 字节供诊断。
type limitedBuffer struct{ buf bytes.Buffer }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if remain := captureStderrLimit - b.buf.Len(); remain > 0 {
		_, _ = b.buf.Write(p[:min(n, remain)])
	}
	return n, nil
}

func (b *limitedBuffer) with(err error) error {
	if b.buf.Len() == 0 {
		return err
	}
	return fmt.Errorf("%w（helper stderr：%s）", err, b.buf.String())
}
