package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/gif"
	"strings"
	"sync"
	"testing"
	"time"
)

type gifStep func() (*image.NRGBA, error)

type fakeGIFSource struct {
	mu       sync.Mutex
	steps    []gifStep
	fallback gifStep
	idx      int
	closed   bool
	closes   int
	blockAt  int
	unblock  chan struct{}
	closeOne sync.Once
}

func newFakeGIFSource(steps ...gifStep) *fakeGIFSource {
	return &fakeGIFSource{steps: steps, blockAt: -1}
}

func (f *fakeGIFSource) Next() (*image.NRGBA, error) {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil, errors.New("closed")
	}
	if f.blockAt >= 0 && f.idx >= f.blockAt {
		f.mu.Unlock()
		<-f.unblock
		return nil, errors.New("closed")
	}
	if f.idx < len(f.steps) {
		step := f.steps[f.idx]
		f.idx++
		f.mu.Unlock()
		return step()
	}
	fallback := f.fallback
	f.mu.Unlock()
	if fallback != nil {
		return fallback()
	}
	return nil, ErrNoFreshFrame
}

func (f *fakeGIFSource) Close() error {
	f.closeOne.Do(func() {
		f.mu.Lock()
		f.closed = true
		f.closes++
		f.mu.Unlock()
		if f.unblock != nil {
			close(f.unblock)
		}
	})
	return nil
}

func (f *fakeGIFSource) closeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closes
}

func gifTestFrame(width, height int, fill func(x, y int) uint8) *image.NRGBA {
	frame := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			value := fill(x, y)
			offset := frame.PixOffset(x, y)
			frame.Pix[offset], frame.Pix[offset+1], frame.Pix[offset+2], frame.Pix[offset+3] = value, value, value, 255
		}
	}
	return frame
}

func gifColorFrame(width, height int, fill func(x, y int) (uint8, uint8, uint8)) *image.NRGBA {
	frame := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			r, g, b := fill(x, y)
			offset := frame.PixOffset(x, y)
			frame.Pix[offset], frame.Pix[offset+1], frame.Pix[offset+2], frame.Pix[offset+3] = r, g, b, 255
		}
	}
	return frame
}

type gifRunOutcome struct {
	data []byte
	err  error
}

func useGIFTestEnv(t *testing.T, src gifSource, sample, seed time.Duration, maxRecord int) {
	t.Helper()
	oldOpen, oldSample, oldSeed, oldMax := openGIFSourceFunc, gifSampleInterval, gifSeedTimeout, gifMaxRecordMs
	openGIFSourceFunc = func(context.Context, string, image.Rectangle) (gifSource, error) { return src, nil }
	gifSampleInterval = sample
	gifSeedTimeout = seed
	gifMaxRecordMs = maxRecord
	t.Cleanup(func() {
		openGIFSourceFunc, gifSampleInterval, gifSeedTimeout, gifMaxRecordMs = oldOpen, oldSample, oldSeed, oldMax
	})
}

func useGIFClock(t *testing.T, nowMs *int64) {
	t.Helper()
	old := gifNow
	gifNow = func() time.Time { return time.UnixMilli(*nowMs) }
	t.Cleanup(func() { gifNow = old })
}

func runGIFAsync(ctx context.Context, roi image.Rectangle, rounded bool, finish <-chan struct{}) (<-chan gifRunOutcome, chan GIFRunUpdate) {
	updates := make(chan GIFRunUpdate, 16)
	done := make(chan gifRunOutcome, 1)
	go func() {
		data, err := runGIF(ctx, "helper.exe", roi, rounded, finish, nil)
		done <- gifRunOutcome{data: data, err: err}
	}()
	return done, updates
}

func waitGIFOutcome(t *testing.T, done <-chan gifRunOutcome) gifRunOutcome {
	t.Helper()
	select {
	case outcome := <-done:
		return outcome
	case <-time.After(5 * time.Second):
		t.Fatal("等待 GIF 运行结束超时")
		return gifRunOutcome{}
	}
}

func decodeGIFFrames(t *testing.T, data []byte) *gif.GIF {
	t.Helper()
	decoded, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("image/gif 解不开：%v", err)
	}
	return decoded
}

func TestRunGIFRecordsWallClockAndDuplicates(t *testing.T) {
	nowMs := int64(0)
	useGIFClock(t, &nowMs)
	roi := image.Rect(0, 0, 96, 64)
	first := gifTestFrame(96, 64, func(x, y int) uint8 { return uint8((x + y) % 256) })
	second := gifTestFrame(96, 64, func(x, y int) uint8 { return uint8((x*3 + y*5) % 256) })
	source := newFakeGIFSource(
		func() (*image.NRGBA, error) { nowMs = 0; return first, nil },
		func() (*image.NRGBA, error) { nowMs = 150; return second, nil },
		func() (*image.NRGBA, error) {
			nowMs = 400
			return gifTestFrame(96, 64, func(x, y int) uint8 { return uint8((x*7 + y*2) % 256) }), nil
		},
		func() (*image.NRGBA, error) { nowMs = 600; return nil, ErrNoFreshFrame },
	)
	source.fallback = func() (*image.NRGBA, error) { return nil, ErrNoFreshFrame }
	useGIFTestEnv(t, source, time.Millisecond, 15*time.Second, 30000)
	updates := make(chan GIFRunUpdate, 16)
	finish := make(chan struct{})
	done := make(chan gifRunOutcome, 1)
	go func() {
		data, err := runGIF(context.Background(), "helper.exe", roi, false, finish, func(u GIFRunUpdate) {
			updates <- u
		})
		done <- gifRunOutcome{data: data, err: err}
	}()
	var last GIFRunUpdate
	deadline := time.After(5 * time.Second)
	for !(last.Frames == 3 && last.Duplicates >= 1) {
		select {
		case last = <-updates:
		case <-deadline:
			t.Fatalf("等待进度超时：%+v", last)
		}
	}
	if last.ElapsedMs != 600 {
		t.Fatalf("进度时长 = %d, want 600", last.ElapsedMs)
	}
	close(finish)
	outcome := waitGIFOutcome(t, done)
	if outcome.err != nil || outcome.data == nil {
		t.Fatalf("结果 = %v,%v", outcome.data, outcome.err)
	}
	decoded := decodeGIFFrames(t, outcome.data)
	if len(decoded.Image) != 3 {
		t.Fatalf("帧数 = %d", len(decoded.Image))
	}
	total := decoded.Delay[0] + decoded.Delay[1] + decoded.Delay[2]
	if total != 60 {
		t.Fatalf("总时长 = %+v，want 合计 60cs（600ms）", decoded.Delay)
	}
	if source.closeCount() == 0 {
		t.Fatal("源未回收")
	}
}

func TestRunGIFNoNewFramesExtendsPreviousFrame(t *testing.T) {
	nowMs := int64(0)
	useGIFClock(t, &nowMs)
	roi := image.Rect(0, 0, 64, 48)
	frame := gifTestFrame(64, 48, func(x, y int) uint8 { return uint8((x * 4) % 256) })
	source := newFakeGIFSource(
		func() (*image.NRGBA, error) { nowMs = 0; return frame, nil },
		func() (*image.NRGBA, error) { nowMs = 100; return nil, ErrNoFreshFrame },
		func() (*image.NRGBA, error) { nowMs = 300; return nil, ErrNoFreshFrame },
	)
	useGIFTestEnv(t, source, time.Millisecond, 15*time.Second, 30000)
	updates := make(chan GIFRunUpdate, 16)
	finish := make(chan struct{})
	done := make(chan gifRunOutcome, 1)
	go func() {
		data, err := runGIF(context.Background(), "helper.exe", roi, false, finish, func(u GIFRunUpdate) { updates <- u })
		done <- gifRunOutcome{data: data, err: err}
	}()
	deadline := time.After(5 * time.Second)
	for duplicates := 0; duplicates < 2; {
		select {
		case u := <-updates:
			duplicates = u.Duplicates
		case <-deadline:
			t.Fatalf("等待去重进度超时")
		}
	}
	close(finish)
	outcome := waitGIFOutcome(t, done)
	if outcome.err != nil || outcome.data == nil {
		t.Fatalf("结果 = %v,%v", outcome.data, outcome.err)
	}
	decoded := decodeGIFFrames(t, outcome.data)
	if len(decoded.Image) != 1 || decoded.Delay[0] != 30 {
		t.Fatalf("单帧延长 = %d %+v", len(decoded.Image), decoded.Delay)
	}
}

func TestRunGIFRoundedThroughEncoder(t *testing.T) {
	nowMs := int64(0)
	useGIFClock(t, &nowMs)
	const width, height = 240, 240
	roi := image.Rect(0, 0, width, height)
	fill := func(seed uint8) func(int, int) (uint8, uint8, uint8) {
		return func(x, y int) (uint8, uint8, uint8) {
			return uint8((x*7 + int(seed)) % 256), uint8((y*11 + int(seed)) % 256), uint8((x + y) % 256)
		}
	}
	source := newFakeGIFSource(
		func() (*image.NRGBA, error) { nowMs = 0; return gifColorFrame(width, height, fill(1)), nil },
		func() (*image.NRGBA, error) { nowMs = 100; return gifColorFrame(width, height, fill(2)), nil },
		func() (*image.NRGBA, error) { nowMs = 300; return nil, ErrNoFreshFrame },
	)
	useGIFTestEnv(t, source, time.Millisecond, 15*time.Second, 30000)
	updates := make(chan GIFRunUpdate, 16)
	finish := make(chan struct{})
	done := make(chan gifRunOutcome, 1)
	go func() {
		data, err := runGIF(context.Background(), "helper.exe", roi, true, finish, func(u GIFRunUpdate) { updates <- u })
		done <- gifRunOutcome{data: data, err: err}
	}()
	deadline := time.After(5 * time.Second)
	frames, lastDuplicates := 0, 0
	for !(frames == 2 && lastDuplicates >= 1) {
		select {
		case u := <-updates:
			frames = u.Frames
			lastDuplicates = u.Duplicates
		case <-deadline:
			t.Fatal("等待圆角帧进度超时")
		}
	}
	close(finish)
	outcome := waitGIFOutcome(t, done)
	if outcome.err != nil || outcome.data == nil {
		t.Fatalf("结果 = %v,%v", outcome.data, outcome.err)
	}
	decoded := decodeGIFFrames(t, outcome.data)
	if len(decoded.Image) != 2 || decoded.Delay[0] != 10 || decoded.Delay[1] != 20 {
		t.Fatalf("解码 = %d %+v", len(decoded.Image), decoded.Delay)
	}
	paletteLength := len(decoded.Image[0].Palette)
	_, _, _, cornerAlpha := decoded.Image[0].At(0, 0).RGBA()
	_, _, _, centerAlpha := decoded.Image[0].At(width/2, height/2).RGBA()
	if cornerAlpha != 0 {
		t.Fatalf("左上角应透明：alpha=%d", cornerAlpha)
	}
	if centerAlpha == 0 {
		t.Fatal("中心不应透明")
	}
	foundTransparent := false
	for _, entry := range decoded.Image[0].Palette {
		if _, _, _, alpha := entry.RGBA(); alpha == 0 {
			foundTransparent = true
		}
	}
	if !foundTransparent || paletteLength == 0 {
		t.Fatal("解码调色板缺少全透明槽")
	}
}

func TestRunGIFDiscardsEndpointFrame(t *testing.T) {
	var now int64
	useGIFClock(t, &now)
	frame := gifTestFrame(8, 8, func(x, y int) uint8 { return 100 })
	source := newFakeGIFSource(
		func() (*image.NRGBA, error) { return frame, nil },
		func() (*image.NRGBA, error) { now = 500; return frame, nil },
	)
	useGIFTestEnv(t, source, time.Millisecond, time.Second, 500)
	data, err := runGIF(context.Background(), "helper.exe", frame.Bounds(), false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if decoded := decodeGIFFrames(t, data); len(decoded.Delay) != 1 || decoded.Delay[0] != 50 {
		t.Fatalf("截止点不应多一帧：%v", decoded.Delay)
	}
}

func TestRunGIFDeadlineStopsBlockedSource(t *testing.T) {
	frame := gifTestFrame(8, 8, func(x, y int) uint8 { return 100 })
	source := newFakeGIFSource(func() (*image.NRGBA, error) { return frame, nil })
	source.blockAt, source.unblock = 1, make(chan struct{})
	useGIFTestEnv(t, source, time.Millisecond, time.Second, 100)
	done, _ := runGIFAsync(context.Background(), frame.Bounds(), false, nil)
	out := waitGIFOutcome(t, done)
	if out.err != nil || source.closeCount() != 1 {
		t.Fatalf("期限未保留或未关闭采集源：%v", out.err)
	}
	if decoded := decodeGIFFrames(t, out.data); len(decoded.Delay) != 1 || decoded.Delay[0] != 10 {
		t.Fatalf("到限结果时长不符：%v", decoded.Delay)
	}
}

func TestRunGIFAutoStopsAtWallClockLimit(t *testing.T) {
	nowMs := int64(0)
	useGIFClock(t, &nowMs)
	roi := image.Rect(0, 0, 48, 32)
	frame := gifTestFrame(48, 32, func(x, y int) uint8 { return uint8(x * 5) })
	source := newFakeGIFSource(func() (*image.NRGBA, error) { nowMs = 0; return frame, nil })
	source.fallback = func() (*image.NRGBA, error) {
		nowMs += 100
		return nil, ErrNoFreshFrame
	}
	useGIFTestEnv(t, source, time.Millisecond, 15*time.Second, 500)
	updates := make(chan GIFRunUpdate, 16)
	done := make(chan gifRunOutcome, 1)
	go func() {
		data, err := runGIF(context.Background(), "helper.exe", roi, false, nil, func(u GIFRunUpdate) { updates <- u })
		done <- gifRunOutcome{data: data, err: err}
	}()
	deadline := time.After(5 * time.Second)
	var final GIFRunUpdate
	for final.ElapsedMs < 500 {
		select {
		case final = <-updates:
		case <-deadline:
			t.Fatalf("等待自动停止超时：%+v", final)
		}
	}
	if final.ElapsedMs != 500 {
		t.Fatalf("自动停止时长 = %d", final.ElapsedMs)
	}
	outcome := waitGIFOutcome(t, done)
	if outcome.err != nil || outcome.data == nil {
		t.Fatalf("结果 = %v,%v", outcome.data, outcome.err)
	}
	decoded := decodeGIFFrames(t, outcome.data)
	if len(decoded.Image) != 1 || decoded.Delay[0] != 50 {
		t.Fatalf("自动停止 = %d %+v", len(decoded.Image), decoded.Delay)
	}
}

func TestRunGIFSeedTimeoutAndNoFreshFinish(t *testing.T) {
	nowMs := int64(0)
	useGIFClock(t, &nowMs)
	roi := image.Rect(0, 0, 16, 16)
	idle := newFakeGIFSource()
	useGIFTestEnv(t, idle, time.Millisecond, 20*time.Millisecond, 30000)
	done, _ := runGIFAsync(context.Background(), roi, false, nil)
	outcome := waitGIFOutcome(t, done)
	if !errors.Is(outcome.err, errGIFSeedTimeout) || outcome.data != nil {
		t.Fatalf("首帧超时 = %v,%v", outcome.data, outcome.err)
	}
	if idle.closeCount() == 0 {
		t.Fatal("超时后源未回收")
	}

	finishSource := newFakeGIFSource()
	useGIFTestEnv(t, finishSource, time.Millisecond, 15*time.Second, 30000)
	finish := make(chan struct{})
	done, _ = runGIFAsync(context.Background(), roi, false, finish)
	close(finish)
	outcome = waitGIFOutcome(t, done)
	if outcome.err != nil || outcome.data != nil {
		t.Fatalf("无帧完成应无产物：%v,%v", outcome.data, outcome.err)
	}
	if finishSource.closeCount() == 0 {
		t.Fatal("完成后源未回收")
	}
}

func TestRunGIFCancelRecyclesSource(t *testing.T) {
	nowMs := int64(0)
	useGIFClock(t, &nowMs)
	roi := image.Rect(0, 0, 16, 16)
	source := newFakeGIFSource()
	source.blockAt = 0
	source.unblock = make(chan struct{})
	useGIFTestEnv(t, source, time.Millisecond, 15*time.Second, 30000)
	ctx, cancel := context.WithCancel(context.Background())
	done, _ := runGIFAsync(ctx, roi, false, nil)
	time.Sleep(20 * time.Millisecond)
	cancel()
	outcome := waitGIFOutcome(t, done)
	if !errors.Is(outcome.err, context.Canceled) || outcome.data != nil {
		t.Fatalf("取消 = %v,%v", outcome.data, outcome.err)
	}
	if source.closeCount() == 0 {
		t.Fatal("取消后源未回收")
	}
}

func TestRunGIFSourceFailureDiscardsResult(t *testing.T) {
	nowMs := int64(0)
	useGIFClock(t, &nowMs)
	roi := image.Rect(0, 0, 16, 16)
	frame := gifTestFrame(16, 16, func(x, y int) uint8 { return uint8(x * 10) })
	source := newFakeGIFSource(
		func() (*image.NRGBA, error) { nowMs = 0; return frame, nil },
		func() (*image.NRGBA, error) { return nil, errors.New("boom") },
	)
	useGIFTestEnv(t, source, time.Millisecond, 15*time.Second, 30000)
	done, _ := runGIFAsync(context.Background(), roi, false, nil)
	outcome := waitGIFOutcome(t, done)
	if outcome.data != nil || outcome.err == nil || !strings.Contains(outcome.err.Error(), "boom") {
		t.Fatalf("源失败 = %v,%v", outcome.data, outcome.err)
	}
	if source.closeCount() == 0 {
		t.Fatal("失败后源未回收")
	}
}

func TestRunGIFRejectsOversizeBeforeOpeningSource(t *testing.T) {
	opened := false
	oldOpen := openGIFSourceFunc
	openGIFSourceFunc = func(context.Context, string, image.Rectangle) (gifSource, error) {
		opened = true
		return newFakeGIFSource(), nil
	}
	t.Cleanup(func() { openGIFSourceFunc = oldOpen })

	roi := image.Rect(0, 0, 2001, 2000)
	data, err := runGIF(context.Background(), "helper.exe", roi, false, nil, nil)
	if err == nil || data != nil {
		t.Fatalf("超尺寸应拒绝：%v,%v", data, err)
	}
	if !strings.Contains(err.Error(), "预检") {
		t.Fatalf("错误应来自开源前预检：%v", err)
	}
	if opened {
		t.Fatal("超限 ROI 不应打开采集源")
	}
}
