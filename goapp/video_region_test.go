package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

func TestVideoRegionResolvesSameSizeDisplays(t *testing.T) {
	left, right := image.Rect(-1920, -50, 0, 1030), image.Rect(0, 0, 1920, 1080)
	frame := &desktopFrame{Bounds: left.Union(right), Screens: []image.Rectangle{left, right}}
	for _, tc := range []struct{ local, want, screen image.Rectangle }{
		{image.Rect(100, 60, 500, 350), image.Rect(-1820, 10, -1420, 300), left},
		{image.Rect(1920, 50, 2520, 450), image.Rect(0, 0, 600, 400), right},
	} {
		roi, owner, err := videoRegion(frame, tc.local, []image.Rectangle{right, left})
		if err != nil || roi != tc.want || owner != tc.screen {
			t.Fatalf("got %v on %v, err=%v", roi, owner, err)
		}
	}
	for _, invalid := range []image.Rectangle{image.Rect(1800, 100, 2000, 300), image.Rect(1920, 0, 1960, 10), {}} {
		if _, _, err := videoRegion(frame, invalid, frame.Screens); err == nil {
			t.Fatalf("accepted %v", invalid)
		}
	}
	if _, _, err := videoRegion(frame, image.Rect(20, 20, 100, 100), []image.Rectangle{left}); err == nil {
		t.Fatal("source topology changed")
	}
}

type fakeRegionFrames struct {
	read   func() ([]byte, error)
	closed int
}

func (f *fakeRegionFrames) Next() ([]byte, error) { return f.read() }
func (f *fakeRegionFrames) Close() error          { f.closed++; return nil }

type fakeRegionSound struct{ closed int }

func (f *fakeRegionSound) Read(context.Context) ([]byte, error) { return make([]byte, 3840), nil }
func (f *fakeRegionSound) Close() error                         { f.closed++; return nil }

func TestVideoFeedOnlyServesOwnerAndStops(t *testing.T) {
	win := &mygo.Window{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bounds := []image.Rectangle{image.Rect(-400, 0, 0, 300), image.Rect(0, 0, 400, 300)}
	frames := &fakeRegionFrames{}
	f := &videoFeed{win: win, ctx: ctx, cancel: cancel, token: "round", frames: frames,
		roi: image.Rect(-80, 10, -60, 30), screens: bounds,
		displays: func() ([]image.Rectangle, error) { return bounds, nil },
	}
	shell := &webShell{}
	shell.videoFeed.Store(f)
	session := &videoSession{feed: f}
	request := func(who *mygo.Window, path string, status, size int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "mygo://localhost/_capture/"+path, nil)
		w := httptest.NewRecorder()
		f.serve(w, r, who)
		if w.Code != status || (size >= 0 && w.Body.Len() != size) || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: status=%d bytes=%d", path, w.Code, w.Body.Len())
		}
	}
	request(nil, "round/frame", 404, -1)
	request(&mygo.Window{}, "round/frame", 404, -1)
	request(win, "old/frame", 404, -1)
	request(win, "round/audio", 404, -1)
	sound := &fakeRegionSound{}
	f.sound = sound
	request(win, "round/audio", 200, audioBlockChunks*3840)
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewNRGBA(image.Rect(0, 0, 20, 20)), nil); err != nil {
		t.Fatal(err)
	}
	good := jpg.Bytes()
	frames.read = func() ([]byte, error) { return good, nil }
	request(win, "round/frame", 200, len(good))
	frames.read = func() ([]byte, error) { return []byte("not a jpeg"), nil }
	request(win, "round/frame", 502, 0)
	frames.read = func() ([]byte, error) { return nil, ErrNoFreshFrame }
	request(win, "round/frame", 204, 0)
	frames.read = func() ([]byte, error) { return nil, errors.New("device lost") }
	request(win, "round/frame", 502, 0)
	frames.read = func() ([]byte, error) {
		bounds = bounds[:1]
		return good, nil
	}
	request(win, "round/frame", 410, 0)
	shell.stopVideoFeed(session)
	shell.stopVideoFeed(session)
	request(win, "round/audio", 404, -1)
	if ctx.Err() == nil || shell.videoFeed.Load() != nil || frames.closed != 1 || sound.closed != 1 {
		t.Fatal("did not release both sources exactly once")
	}
}

func TestNativeStartTimeoutCancelsPendingDevice(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	session := &videoSession{mode: "starting", cancelOpening: cancel}
	shell := &webShell{video: session}
	shell.expireVideoStart(session)
	if ctx.Err() == nil || session.cancelOpening != nil || session.mode != "failed" {
		t.Fatal("pending device left running after timeout")
	}
}

func TestVideoBridgeDoesNotStartFromUnrelatedPage(t *testing.T) {
	session := &videoSession{mode: "ready", indicatorWin: &mygo.Window{}}
	bridge := &videoBridge{&videoService{shell: &webShell{video: session}}}
	if ok, err := bridge.Action(context.Background(), "start", map[string]any{"systemAudio": true}); ok || err == nil || session.mode != "ready" {
		t.Fatal("accepted an unrelated start")
	}
	base := reflect.TypeOf(bridge.videoService)
	for i := 0; i < base.NumMethod(); i++ {
		if _, ok := reflect.TypeOf(bridge).MethodByName(base.Method(i).Name); !ok {
			t.Fatal("lost method", base.Method(i).Name)
		}
	}
}

// TestPrefetchedFramesServesLatestWithoutWaiting 确认后台预取：上一帧交过后立刻报无新帧，
// 不等正在 helper 里跑的那次；新帧到了只交一次，绝不一帧交两遍。
func TestPrefetchedFramesServesLatestWithoutWaiting(t *testing.T) {
	src := &fakeRegionFrames{}
	release := make(chan []byte, 1)
	src.read = func() ([]byte, error) {
		data, ok := <-release
		if !ok {
			return nil, errors.New("closed")
		}
		return data, nil
	}
	p := newPrefetchedFrames(src)
	defer p.Close()

	// 第一帧还卡在 helper 里：页面取帧必须立刻得到 ErrNoFreshFrame，不能跟着等。
	start := time.Now()
	if _, err := p.Next(); !errors.Is(err, ErrNoFreshFrame) {
		t.Fatalf("空缓存 err=%v，应为 ErrNoFreshFrame", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("取帧被后台阻塞了")
	}

	release <- []byte("one")
	got := waitFresh(t, p)
	if string(got) != "one" {
		t.Fatalf("拿到 %q", got)
	}
	if _, err := p.Next(); !errors.Is(err, ErrNoFreshFrame) {
		t.Fatalf("同一帧不能交两次：%v", err)
	}

	release <- []byte("two")
	if got := waitFresh(t, p); string(got) != "two" {
		t.Fatalf("第二帧拿到 %q", got)
	}

	// 后台出错后，取帧要把错报出来，不能当作没新帧。
	close(release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := p.Next(); err != nil && !errors.Is(err, ErrNoFreshFrame) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("后台错误没传给取帧")
		}
		time.Sleep(time.Millisecond)
	}
}

func waitFresh(t *testing.T, p *prefetchedFrames) []byte {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		data, err := p.Next()
		if err == nil {
			return data
		}
		if !errors.Is(err, ErrNoFreshFrame) {
			t.Fatalf("err=%v", err)
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("等不到预取的新帧")
	return nil
}

// TestPCMLevelReportsPeakAndRMS 确认声音体检按 s16le 算绝对峰值与均方和，
// 负样本取绝对值，不把 -32768 当成 0。
func TestPCMLevelReportsPeakAndRMS(t *testing.T) {
	pcm := []byte{0x00, 0x40, 0x00, 0xC0, 0xFF, 0x7F, 0x00, 0x80}
	peak, sumSq, samples := pcmLevel(pcm)
	if peak != 32768 || samples != 4 {
		t.Fatalf("峰值 %d、样本 %d，想要 32768、4", peak, samples)
	}
	want := float64(16384*16384 + 16384*16384 + 32767*32767 + 32768*32768)
	if sumSq != want {
		t.Fatalf("均方和 %f，想要 %f", sumSq, want)
	}
	if peak, _, _ := pcmLevel(nil); peak != 0 {
		t.Fatalf("空包峰值应为 0：%d", peak)
	}
}
