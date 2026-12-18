package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"
)

// 连续取帧假 helper：按序列生成可滚动的纹理帧，用于 runScroll 与真实 OpenScrollSource 集成。
func init() {
	if os.Getenv("GOAPP_FAKE_SCROLL_TEXTURED") != "" {
		os.Exit(runFakeScrollTexturedHelper())
	}
}

func runFakeScrollTexturedHelper() int {
	w, err1 := strconv.Atoi(os.Args[3])
	h, err2 := strconv.Atoi(os.Args[4])
	if err1 != nil || err2 != nil {
		return 2
	}
	in := bufio.NewReader(os.Stdin)
	seq := 0
	for {
		b, err := in.ReadByte()
		if err != nil {
			return 0
		}
		if b == 'Q' {
			return 0
		}
		if b != 'N' {
			return 0
		}
		seq++
		img := runScrollFrame(seq*24, w, h)
		hdr := make([]byte, captureHeaderSize)
		copy(hdr[0:4], captureMagic)
		binary.LittleEndian.PutUint32(hdr[4:8], uint32(w))
		binary.LittleEndian.PutUint32(hdr[8:12], uint32(h))
		binary.LittleEndian.PutUint32(hdr[12:16], uint32(seq))
		binary.LittleEndian.PutUint32(hdr[16:20], 1)
		if _, err := os.Stdout.Write(hdr); err != nil {
			return 0
		}
		if _, err := os.Stdout.Write(img.Pix); err != nil {
			return 0
		}
	}
}

type fakeRunResult struct {
	img *image.NRGBA
	err error
}

// runScrollFrame 造可被 detectShift 识别的确定性滚动帧（线性灰度纹理）。
func runScrollFrame(offset, w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := (x*7 + (y+offset)*13) % 251
			i := img.PixOffset(x, y)
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = byte(v), byte(v), byte(v), 255
		}
	}
	return img
}

type scrollRunOutcome struct {
	res ScrollRunResult
	err error
}

type fakeRunSource struct {
	mu         sync.Mutex
	results    []fakeRunResult
	idx        int
	closed     bool
	closes     int
	blockAfter int
	blockCh    chan struct{}
	closeOnce  sync.Once
}

func (f *fakeRunSource) Next() (*image.NRGBA, error) {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil, errors.New("closed")
	}
	if f.blockAfter >= 0 && f.idx >= f.blockAfter {
		f.mu.Unlock()
		<-f.blockCh
		return nil, errors.New("closed")
	}
	if f.idx >= len(f.results) {
		f.mu.Unlock()
		return nil, io.EOF
	}
	r := f.results[f.idx]
	f.idx++
	f.mu.Unlock()
	return r.img, r.err
}

func (f *fakeRunSource) Close() error {
	f.closeOnce.Do(func() {
		f.mu.Lock()
		f.closed = true
		f.closes++
		f.mu.Unlock()
		if f.blockCh != nil {
			close(f.blockCh)
		}
	})
	return nil
}

func (f *fakeRunSource) snapshot() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.idx, f.closes
}

func useFakeRunSource(t *testing.T, src *fakeRunSource) {
	t.Helper()
	oldOpen, oldInterval := openScrollSourceFunc, scrollSampleInterval
	openScrollSourceFunc = func(context.Context, string, image.Rectangle) (scrollSource, error) { return src, nil }
	scrollSampleInterval = 0
	t.Cleanup(func() { openScrollSourceFunc = oldOpen; scrollSampleInterval = oldInterval })
}

func runFrames(offsets []int) []fakeRunResult {
	return runFramesWith(96, 240, offsets)
}

func runFramesWith(width, height int, offsets []int) []fakeRunResult {
	out := make([]fakeRunResult, 0, len(offsets))
	for _, offset := range offsets {
		out = append(out, fakeRunResult{img: runScrollFrame(offset, width, height)})
	}
	return out
}

func waitUpdate(t *testing.T, updates <-chan ScrollRunUpdate) ScrollRunUpdate {
	t.Helper()
	select {
	case u := <-updates:
		return u
	case <-time.After(3 * time.Second):
		t.Fatal("等待更新超时")
		return ScrollRunUpdate{}
	}
}

func waitDone(t *testing.T, done <-chan scrollRunOutcome) (ScrollRunResult, error) {
	t.Helper()
	select {
	case r := <-done:
		return r.res, r.err
	case <-time.After(5 * time.Second):
		t.Fatal("等待运行链结束超时")
		return ScrollRunResult{}, nil
	}
}

func TestRunScrollMultiFramePixels(t *testing.T) {
	src := &fakeRunSource{results: runFrames([]int{0, 24, 48}), blockAfter: -1}
	useFakeRunSource(t, src)
	finish := make(chan struct{})
	updates := make(chan ScrollRunUpdate, 8)
	done := make(chan scrollRunOutcome, 1)
	go func() {
		res, err := runScroll(context.Background(), "helper", image.Rect(0, 0, 96, 240), finish, func(u ScrollRunUpdate) { updates <- u })
		done <- scrollRunOutcome{res, err}
	}()
	if u := waitUpdate(t, updates); u.Height != 264 {
		t.Fatalf("第一次更新 height = %d", u.Height)
	}
	if u := waitUpdate(t, updates); u.Height != 288 {
		t.Fatalf("第二次更新 height = %d", u.Height)
	}
	close(finish)
	res, err := waitDone(t, done)
	if err != nil || res.Image == nil || res.Image.Rect.Dy() != 288 {
		t.Fatalf("res = %+v err=%v", res, err)
	}
	if idx, closes := src.snapshot(); idx != 3 || closes != 1 {
		t.Fatalf("helper 生命周期 idx=%d closes=%d", idx, closes)
	}
}

func TestRunScrollIdleStill(t *testing.T) {
	src := &fakeRunSource{results: []fakeRunResult{{err: ErrNoFreshFrame}, {err: ErrNoFreshFrame}, {img: runScrollFrame(24, 96, 240)}, {img: runScrollFrame(48, 96, 240)}}, blockAfter: -1}
	useFakeRunSource(t, src)
	finish := make(chan struct{})
	updates := make(chan ScrollRunUpdate, 8)
	done := make(chan scrollRunOutcome, 1)
	go func() {
		res, err := runScroll(context.Background(), "helper", image.Rect(0, 0, 96, 240), finish, func(u ScrollRunUpdate) { updates <- u })
		done <- scrollRunOutcome{res, err}
	}()
	if u := waitUpdate(t, updates); u.Height != 264 {
		t.Fatalf("空闲后首帧 height = %d", u.Height)
	}
	close(finish)
	res, err := waitDone(t, done)
	if err != nil || res.Image == nil || res.Image.Rect.Dy() != 264 {
		t.Fatalf("res = %+v err=%v", res, err)
	}
}

func TestRunScrollCancelDiscards(t *testing.T) {
	src := &fakeRunSource{results: runFrames([]int{0, 24, 48, 72}), blockAfter: -1}
	useFakeRunSource(t, src)
	ctx, cancel := context.WithCancel(context.Background())
	updates := make(chan ScrollRunUpdate, 8)
	done := make(chan scrollRunOutcome, 1)
	go func() {
		res, err := runScroll(ctx, "helper", image.Rect(0, 0, 96, 240), nil, func(u ScrollRunUpdate) { updates <- u })
		done <- scrollRunOutcome{res, err}
	}()
	waitUpdate(t, updates)
	cancel()
	res, err := waitDone(t, done)
	if !errors.Is(err, context.Canceled) || res.Image != nil {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if _, closes := src.snapshot(); closes == 0 {
		t.Fatal("取消后应回收 helper")
	}
}

func TestRunScrollFinishKeeps(t *testing.T) {
	src := &fakeRunSource{results: runFrames([]int{0, 24}), blockAfter: 2, blockCh: make(chan struct{})}
	useFakeRunSource(t, src)
	finish := make(chan struct{})
	updates := make(chan ScrollRunUpdate, 8)
	done := make(chan scrollRunOutcome, 1)
	go func() {
		res, err := runScroll(context.Background(), "helper", image.Rect(0, 0, 96, 240), finish, func(u ScrollRunUpdate) { updates <- u })
		done <- scrollRunOutcome{res, err}
	}()
	waitUpdate(t, updates)
	close(finish)
	res, err := waitDone(t, done)
	if err != nil || res.Image == nil || res.Image.Rect.Dy() != 264 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestRunScrollLimitKeeps(t *testing.T) {
	offsets := make([]int, 1001)
	for i := range offsets {
		offsets[i] = i
	}
	src := &fakeRunSource{results: runFramesWith(32, 80, offsets), blockAfter: -1}
	useFakeRunSource(t, src)
	res, err := runScroll(context.Background(), "helper", image.Rect(0, 0, 32, 80), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Limit || res.Image == nil || res.Image.Rect.Dy() != 80+999 {
		t.Fatalf("res=%+v", res)
	}
}

func TestRunScrollInterruptKeepsPartial(t *testing.T) {
	seed := runScrollFrame(0, 96, 240)
	src := &fakeRunSource{results: []fakeRunResult{{img: seed}, {err: errors.New("boom")}}, blockAfter: -1}
	useFakeRunSource(t, src)
	res, err := runScroll(context.Background(), "helper", image.Rect(0, 0, 96, 240), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Interrupted || res.Image == nil || res.Image.Rect.Dy() != 240 {
		t.Fatalf("res=%+v", res)
	}
	if _, closes := src.snapshot(); closes == 0 {
		t.Fatal("中断后应回收 helper")
	}
}

func TestRunScrollFinishStopsPendingNext(t *testing.T) {
	src := &fakeRunSource{results: runFrames([]int{0}), blockAfter: 1, blockCh: make(chan struct{})}
	useFakeRunSource(t, src)
	finish := make(chan struct{})
	done := make(chan scrollRunOutcome, 1)
	go func() {
		res, err := runScroll(context.Background(), "helper", image.Rect(0, 0, 96, 240), finish, nil)
		done <- scrollRunOutcome{res, err}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		idx, _ := src.snapshot()
		if idx >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("seed 未消费")
		}
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	close(finish)
	res, err := waitDone(t, done)
	if err != nil || res.Image == nil {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("结束请求未及时停止 Next：%v", elapsed)
	}
	if _, closes := src.snapshot(); closes == 0 {
		t.Fatal("结束应回收 helper")
	}
}

func TestRunScrollCancelStopsPendingNext(t *testing.T) {
	src := &fakeRunSource{results: runFrames([]int{0}), blockAfter: 1, blockCh: make(chan struct{})}
	useFakeRunSource(t, src)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan scrollRunOutcome, 1)
	go func() {
		res, err := runScroll(ctx, "helper", image.Rect(0, 0, 96, 240), nil, nil)
		done <- scrollRunOutcome{res, err}
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		idx, _ := src.snapshot()
		if idx >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("seed 未消费")
		}
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	cancel()
	res, err := waitDone(t, done)
	if !errors.Is(err, context.Canceled) || res.Image != nil {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("取消未及时停止 Next：%v", elapsed)
	}
	if _, closes := src.snapshot(); closes == 0 {
		t.Fatal("取消应回收 helper")
	}
}

func TestRunScrollCancelPriorityOverFinish(t *testing.T) {
	src := &fakeRunSource{results: runFrames([]int{0}), blockAfter: 1, blockCh: make(chan struct{})}
	useFakeRunSource(t, src)
	ctx, cancel := context.WithCancel(context.Background())
	finish := make(chan struct{})
	type out struct {
		res ScrollRunResult
		err error
	}
	done := make(chan out, 1)
	go func() {
		res, err := runScroll(ctx, "helper", image.Rect(0, 0, 96, 240), finish, nil)
		done <- out{res, err}
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	close(finish)
	select {
	case r := <-done:
		if !errors.Is(r.err, context.Canceled) || r.res.Image != nil {
			t.Fatalf("res=%+v err=%v", r.res, r.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("并发结束/取消未及时返回")
	}
}

func TestRunScrollNoSeedLoopPaces(t *testing.T) {
	oldInterval := scrollSampleInterval
	src := &fakeRunSource{results: []fakeRunResult{{err: ErrNoFreshFrame}, {err: ErrNoFreshFrame}, {err: ErrNoFreshFrame}, {img: runScrollFrame(0, 96, 240)}}, blockAfter: -1}
	useFakeRunSource(t, src)
	scrollSampleInterval = 20 * time.Millisecond
	t.Cleanup(func() { scrollSampleInterval = oldInterval })
	start := time.Now()
	_, err := runScroll(context.Background(), "helper", image.Rect(0, 0, 96, 240), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 50*time.Millisecond {
		t.Fatalf("无 seed 循环过快：%v", elapsed)
	}
}

func TestRunScrollSeedTimeout(t *testing.T) {
	oldTimeout := scrollSeedTimeout
	scrollSeedTimeout = 100 * time.Millisecond
	t.Cleanup(func() { scrollSeedTimeout = oldTimeout })
	src := &fakeRunSource{results: []fakeRunResult{{err: ErrNoFreshFrame}}, blockAfter: 0, blockCh: make(chan struct{})}
	useFakeRunSource(t, src)
	start := time.Now()
	_, err := runScroll(context.Background(), "helper", image.Rect(0, 0, 96, 240), nil, nil)
	if !errors.Is(err, errScrollSeedTimeout) {
		t.Fatalf("err = %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("seed 超时回收不及时：%v", elapsed)
	}
	if _, closes := src.snapshot(); closes == 0 {
		t.Fatal("seed 超时后应回收 helper")
	}
}

func TestRunScrollRealHelperIntegration(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOAPP_FAKE_SCROLL_TEXTURED", "1")
	old := openScrollSourceFunc
	openScrollSourceFunc = func(ctx context.Context, helper string, roi image.Rectangle) (scrollSource, error) {
		return OpenScrollSource(ctx, helper, roi)
	}
	t.Cleanup(func() { openScrollSourceFunc = old })
	oldInterval := scrollSampleInterval
	scrollSampleInterval = 0
	t.Cleanup(func() { scrollSampleInterval = oldInterval })
	finish := make(chan struct{})
	updates := make(chan ScrollRunUpdate, 8)
	done := make(chan scrollRunOutcome, 1)
	go func() {
		var first sync.Once
		res, err := runScroll(context.Background(), exe, image.Rect(0, 0, 96, 240), finish, func(u ScrollRunUpdate) {
			// Request finish on the exact update being asserted, before the next
			// sample can be requested even on a fast helper and a busy runner.
			first.Do(func() { close(finish); updates <- u })
		})
		done <- scrollRunOutcome{res, err}
	}()
	if u := waitUpdate(t, updates); u.Height != 264 {
		t.Fatalf("height = %d", u.Height)
	}
	res, err := waitDone(t, done)
	if err != nil || res.Image == nil || res.Image.Rect.Dy() != 264 {
		var height int
		if res.Image != nil {
			height = res.Image.Rect.Dy()
		}
		t.Fatalf("height=%d, res=%+v err=%v", height, res, err)
	}
}
