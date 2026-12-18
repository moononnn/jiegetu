package main

import (
	"context"
	"errors"
	"image"
	"time"

	"goapp/internal/scroll"
)

// 长截图连续取帧运行链：一条后台循环持有 scroll.Session，串行消费 ScrollSource。
// finish 是“结束并保留成图”的请求；ctx 取消是“丢弃”的真正取消，两者分开。
const (
	scrollStopWait = 2 * time.Second
)

// scrollSampleInterval 是采样节奏（旧 renderer 为 50ms）；测试可注入为 0。
var scrollSampleInterval = 50 * time.Millisecond

// scrollSeedTimeout 是首帧准备超时（旧版 15s）；测试可注入为更短。
var scrollSeedTimeout = 15 * time.Second

var errScrollFinish = errors.New("长截结束")
var errScrollSeedTimeout = errors.New("长截首帧准备超时")

// ScrollRunUpdate 是给主线程的有界状态：缩略图、累计高度与限制状态。
type ScrollRunUpdate struct {
	Preview           *image.NRGBA
	Height            int
	Chunks            int
	PendingFrames     int
	PendingBytes      int
	DroppedFrames     int
	Limit             bool
	BackgroundPixels  int
	BackgroundBlocked int
}

// ScrollRunResult 是运行链结果。取消时 Image 为 nil；中断时保留部分成图并置 Interrupted。
type ScrollRunResult struct {
	Image       *image.NRGBA
	Interrupted bool
	Limit       bool
}

type scrollSource interface {
	Next() (*image.NRGBA, error)
	Close() error
}

// openScrollSourceFunc 是测试注入点；生产默认走旧 WGC helper。
var openScrollSourceFunc = func(ctx context.Context, helper string, roi image.Rectangle) (scrollSource, error) {
	return OpenScrollSource(ctx, helper, roi)
}

// runScroll 串行取帧并推进会话。finish 关闭时保留成图；ctx 取消时丢弃。
func runScroll(ctx context.Context, helper string, roi image.Rectangle, finish <-chan struct{}, update func(ScrollRunUpdate)) (ScrollRunResult, error) {
	if err := ctx.Err(); err != nil {
		return ScrollRunResult{}, err
	}
	src, err := openScrollSourceFunc(ctx, helper, roi)
	if err != nil {
		return ScrollRunResult{}, err
	}
	defer src.Close()

	// 先由 source 的第一帧真实新帧建 seed；ErrNoFreshFrame 不算 seed。
	seedTimer := time.NewTimer(scrollSeedTimeout)
	defer seedTimer.Stop()
	var seed *image.NRGBA
	for seed == nil {
		if err := ctx.Err(); err != nil {
			return ScrollRunResult{}, err
		}
		img, err := nextWithStopOrTimer(src, finish, ctx, seedTimer)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ScrollRunResult{}, ctxErr
			}
			if errors.Is(err, errScrollFinish) {
				return ScrollRunResult{}, nil
			}
			if errors.Is(err, ErrNoFreshFrame) {
				select {
				case <-time.After(scrollSampleInterval):
				case <-finish:
					if ctxErr := ctx.Err(); ctxErr != nil {
						return ScrollRunResult{}, ctxErr
					}
					return ScrollRunResult{}, nil
				case <-ctx.Done():
					return ScrollRunResult{}, ctx.Err()
				case <-seedTimer.C:
					return ScrollRunResult{}, errScrollSeedTimeout
				}
				continue
			}
			return ScrollRunResult{}, err
		}
		if ctx.Err() != nil {
			return ScrollRunResult{}, ctx.Err()
		}
		seed = img
	}
	seedTimer.Stop()
	sess, err := scroll.NewSession(seed, scroll.Options{})
	if err != nil {
		return ScrollRunResult{}, err
	}
	defer sess.Clear()

	for {
		if err := ctx.Err(); err != nil {
			return ScrollRunResult{}, err
		}
		img, err := nextWithStop(src, finish, ctx)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ScrollRunResult{}, ctxErr
			}
			if errors.Is(err, errScrollFinish) {
				return finishScrollSession(ctx, sess, ScrollRunResult{})
			}
			if errors.Is(err, ErrNoFreshFrame) {
				// 无新帧只继续，不推进会话。
			} else {
				// 采集中断：已有 seed/会话，保留部分成图并明确标记。
				return finishScrollSession(ctx, sess, ScrollRunResult{Interrupted: true})
			}
		} else {
			res, aerr := sess.Accept(img, time.Now().UnixMilli())
			if aerr != nil {
				return ScrollRunResult{}, aerr
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ScrollRunResult{}, ctxErr
			}
			if update != nil {
				update(scrollUpdateFromStats(sess.Stats(), res.Limit))
			}
			if res.Limit {
				return finishScrollSession(ctx, sess, ScrollRunResult{Limit: true})
			}
		}
		select {
		case <-time.After(scrollSampleInterval):
		case <-finish:
			return finishScrollSession(ctx, sess, ScrollRunResult{})
		case <-ctx.Done():
			return ScrollRunResult{}, ctx.Err()
		}
	}
}

// 所有成图出口合成都在这里，取消在合成前后都优先于保留结果。
func finishScrollSession(ctx context.Context, sess *scroll.Session, result ScrollRunResult) (ScrollRunResult, error) {
	if err := ctx.Err(); err != nil {
		return ScrollRunResult{}, err
	}
	out, err := sess.Finish()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ScrollRunResult{}, ctxErr
	}
	if err != nil {
		return result, err
	}
	result.Image = out.Image
	return result, nil
}

func scrollUpdateFromStats(st scroll.Stats, limit bool) ScrollRunUpdate {
	return ScrollRunUpdate{
		Preview: st.Preview, Height: st.Height, Chunks: st.Chunks,
		PendingFrames: st.PendingFrames, PendingBytes: st.PendingBytes, DroppedFrames: st.DroppedFrames,
		Limit: limit, BackgroundPixels: st.BackgroundValidPixels, BackgroundBlocked: st.BackgroundBlockedPixels,
	}
}

// nextWithStop 把一次 Next 与结束/取消配对。finish/ctx 时优先调用源自身的 Close
// （ScrollSource.Close 有界：cancel + WaitDelay），随后最多等待 scrollStopWait 让
// Next 返回；这不是对任意阻塞 Close 的通用超时保证。
func nextWithStop(src scrollSource, finish <-chan struct{}, ctx context.Context) (*image.NRGBA, error) {
	return nextWithStopOrTimer(src, finish, ctx, nil)
}

// nextWithStopOrTimer 在 seed 阶段额外受一个总 timer 限制；超时同样优先 Close 本 helper。
func nextWithStopOrTimer(src scrollSource, finish <-chan struct{}, ctx context.Context, timer *time.Timer) (*image.NRGBA, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-finish:
		return nil, errScrollFinish
	case <-timerC(timer):
		return nil, errScrollSeedTimeout
	default:
	}
	type result struct {
		img *image.NRGBA
		err error
	}
	ch := make(chan result, 1)
	go func() {
		img, err := src.Next()
		ch <- result{img, err}
	}()
	select {
	case <-finish:
		_ = src.Close()
		select {
		case <-ch:
		case <-time.After(scrollStopWait):
		}
		return nil, errScrollFinish
	case <-ctx.Done():
		_ = src.Close()
		select {
		case <-ch:
		case <-time.After(scrollStopWait):
		}
		return nil, ctx.Err()
	case <-timerC(timer):
		_ = src.Close()
		select {
		case <-ch:
		case <-time.After(scrollStopWait):
		}
		return nil, errScrollSeedTimeout
	case r := <-ch:
		return r.img, r.err
	}
}

func timerC(timer *time.Timer) <-chan time.Time {
	if timer == nil {
		return nil
	}
	return timer.C
}
