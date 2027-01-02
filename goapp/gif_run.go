package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"time"

	"goapp/internal/gifrecord"
	"goapp/internal/giftimeline"
)

const (
	// gifFrameInterval 是旧版默认采样间隔（10FPS）。
	gifFrameInterval = 100 * time.Millisecond
	gifMaxBytes      = giftimeline.MaxBytes
	gifStopWait      = 2 * time.Second
)

var (
	// 采样节奏与首帧准备超时可注入；生产用旧默认值。
	gifSampleInterval = gifFrameInterval
	gifSeedTimeout    = 15 * time.Second
	gifMaxRecordMs    = 30000
	gifNow            = time.Now
)

var (
	errGIFFinish      = errors.New("GIF 录制结束")
	errGIFDeadline    = errors.New("GIF 本阶段到限")
	errGIFSeedTimeout = errors.New("GIF 首帧准备超时")
)

// GIFRunUpdate 是可选进度回调的有界状态，只含计数与累计墙钟时长。
type GIFRunUpdate struct {
	Frames     int
	Duplicates int
	ElapsedMs  int
}

type gifSource interface {
	Next() (*image.NRGBA, error)
	Close() error
}

// openGIFSourceFunc 保留录制模式，不能用去掉鼠标的长截图模式。
var openGIFSourceFunc = func(ctx context.Context, helper string, roi image.Rectangle) (gifSource, error) {
	return openContinuousSource(ctx, helper, roi, true)
}

// runGIF 串行消费 ScrollSource，量化后交给 gifrecord 编码。
// finish 关闭=显式完成并返回完整 GIF；ctx 取消或源失败=丢弃结果但回收 helper。
func runGIF(ctx context.Context, helper string, roi image.Rectangle, rounded bool,
	finish <-chan struct{}, update func(GIFRunUpdate)) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	width, height := roi.Dx(), roi.Dy()
	// 尺寸/字节预算在打开采集源之前拒绝，绝不启动一个注定超限的 helper。
	encoder, err := gifrecord.NewEncoder(gifrecord.Config{Width: width, Height: height, MaxBytes: gifMaxBytes})
	if err != nil {
		return nil, fmt.Errorf("GIF 尺寸/预算预检失败：%w", err)
	}
	defer encoder.Cancel()
	var mask *gifrecord.RoundMask
	if rounded {
		mask, err = gifrecord.NewRoundMask(width, height)
		if err != nil {
			return nil, fmt.Errorf("GIF 圆角预检失败：%w", err)
		}
	}
	src, err := openGIFSourceFunc(ctx, helper, roi)
	if err != nil {
		return nil, err
	}
	defer src.Close()

	seedTimer := time.NewTimer(gifSeedTimeout)
	defer seedTimer.Stop()
	var seed *image.NRGBA

	for seed == nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		img, err := nextGIFFrame(src, finish, ctx, seedTimer)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			if errors.Is(err, errGIFFinish) {
				return nil, nil
			}
			if errors.Is(err, ErrNoFreshFrame) {
				select {
				case <-time.After(gifSampleInterval):
				case <-finish:
					if ctxErr := ctx.Err(); ctxErr != nil {
						return nil, ctxErr
					}
					return nil, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-seedTimer.C:
					return nil, errGIFSeedTimeout
				}
				continue
			}
			if errors.Is(err, errGIFDeadline) {
				return nil, errGIFSeedTimeout
			}
			return nil, fmt.Errorf("GIF 采集中断：%w", err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		seed = img
	}
	seedTimer.Stop()
	firstAt := gifNow()
	recordTimer := time.NewTimer(time.Duration(gifMaxRecordMs) * time.Millisecond)
	defer recordTimer.Stop()
	elapsedMs := 0
	frames, duplicates := 0, 0
	report := func() {
		if update != nil {
			update(GIFRunUpdate{Frames: frames, Duplicates: duplicates, ElapsedMs: elapsedMs})
		}
	}

	// 首帧本身也要进入时间线（旧 worker 对第一帧同样调用 frame）。
	paletted, err := quantizeGIFFrame(seed, rounded, mask)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := encoder.FrameOwned(paletted, 0); err != nil {
		return nil, err
	}
	frames = 1
	report()
	advance := func() bool {
		candidate := int(math.Round(float64(gifNow().Sub(firstAt)) / float64(time.Millisecond)))
		if candidate > gifMaxRecordMs {
			candidate = gifMaxRecordMs
		}
		if candidate > elapsedMs {
			elapsedMs = candidate
		}
		return elapsedMs >= gifMaxRecordMs
	}

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		img, err := nextGIFFrame(src, finish, ctx, recordTimer)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			if errors.Is(err, errGIFFinish) {
				advance()
				return finishGIF(ctx, encoder, elapsedMs)
			}
			if errors.Is(err, errGIFDeadline) {
				return finishGIF(ctx, encoder, gifMaxRecordMs)
			}
			if errors.Is(err, ErrNoFreshFrame) {
				duplicates++
				hitLimit := advance()
				report()
				if hitLimit {
					return finishGIF(ctx, encoder, elapsedMs)
				}
				select {
				case <-time.After(gifSampleInterval):
				case <-finish:
					advance()
					return finishGIF(ctx, encoder, elapsedMs)
				case <-recordTimer.C:
					return finishGIF(ctx, encoder, gifMaxRecordMs)
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				continue
			}
			return nil, fmt.Errorf("GIF 采集中断：%w", err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if advance() {
			// A frame arriving at the endpoint has no time left on the timeline.
			report()
			return finishGIF(ctx, encoder, elapsedMs)
		}
		paletted, err := quantizeGIFFrame(img, rounded, mask)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := encoder.FrameOwned(paletted, elapsedMs); err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		frames++
		report()
		select {
		case <-time.After(gifSampleInterval):
		case <-finish:
			advance()
			return finishGIF(ctx, encoder, elapsedMs)
		case <-recordTimer.C:
			return finishGIF(ctx, encoder, gifMaxRecordMs)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func quantizeGIFFrame(frame *image.NRGBA, rounded bool, mask *gifrecord.RoundMask) (*image.Paletted, error) {
	budget := 256
	if rounded {
		budget = 255
	}
	paletted, err := gifrecord.Quantize(frame, budget)
	if err != nil {
		return nil, fmt.Errorf("GIF 量化失败：%w", err)
	}
	if !rounded {
		return paletted, nil
	}
	masked, _, err := mask.Apply(paletted)
	if err != nil {
		return nil, fmt.Errorf("GIF 圆角失败：%w", err)
	}
	return masked, nil
}

// finishGIF 在编码前后都核对取消：显式完成返回完整结果，取消一律丢弃。
func finishGIF(ctx context.Context, encoder *gifrecord.Encoder, elapsedMs int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := encoder.Finish(elapsedMs)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("GIF 编码为空")
	}
	if len(data) > giftimeline.MaxBytes {
		return nil, errors.New("GIF 超过字节上限")
	}
	return data, nil
}

func nextGIFFrame(src gifSource, finish <-chan struct{}, ctx context.Context, timer *time.Timer) (*image.NRGBA, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-finish:
		return nil, errGIFFinish
	case <-gifTimerC(timer):
		return nil, errGIFDeadline
	default:
	}
	type result struct {
		img *image.NRGBA
		err error
	}
	ch := make(chan result, 1)
	go func() {
		img, err := src.Next()
		ch <- result{img: img, err: err}
	}()
	select {
	case <-finish:
		_ = src.Close()
		select {
		case <-ch:
		case <-time.After(gifStopWait):
		}
		return nil, errGIFFinish
	case <-ctx.Done():
		_ = src.Close()
		select {
		case <-ch:
		case <-time.After(gifStopWait):
		}
		return nil, ctx.Err()
	case <-gifTimerC(timer):
		_ = src.Close()
		select {
		case <-ch:
		case <-time.After(gifStopWait):
		}
		return nil, errGIFDeadline
	case received := <-ch:
		return received.img, received.err
	}
}

func gifTimerC(timer *time.Timer) <-chan time.Time {
	if timer == nil {
		return nil
	}
	return timer.C
}
