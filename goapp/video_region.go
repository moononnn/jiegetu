package main

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	"image"
	"image/jpeg"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"goapp/internal/loopback"
)

//go:embed video_region_preload.js
var videoRegionPreload string

type videoFrames interface {
	Next() ([]byte, error)
	Close() error
}

type videoSound interface {
	Read(context.Context) ([]byte, error)
	Close() error
}

// audioBlockChunks 是单次 /audio 响应里凑的 30ms 块数（6 块 = 180ms）。
// 页面每秒只要 5~6 次往返，录制页主线程忙时也跟得上回环的实时节奏。
const audioBlockChunks = 6

// 一轮录像只发布给自己的录制页。mygo:// 是进程内的资源协议，不开网络端口。
type videoFeed struct {
	ctx      context.Context
	cancel   context.CancelFunc
	win      *mygo.Window
	token    string
	roi      image.Rectangle
	screens  []image.Rectangle
	displays func() ([]image.Rectangle, error)
	frames   videoFrames
	sound    videoSound
	frameMu  sync.Mutex
	audioMu  sync.Mutex

	// 取帧体检：一轮录像里 /frame 应答了多少次、一次应答（取帧到写完 HTTP）花了多久。
	frameServed int
	frameMsSum  float64
	frameMsMax  float64

	// 回环声音体检数（只记数字）：audioMu 与 Read 同一把锁保护，conflicts 另用原子量。
	audioChunks    int
	audioRequests  int
	audioErrors    int
	audioConflicts atomic.Int64
	audioPeak      int
	audioSumSq     float64
	audioSamples   int64
}

func (s *webShell) videoFrontend(files http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/_capture/selection/") {
			s.serveSelectionFrame(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/_capture/editor/") {
			s.serveEditorSource(w, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/_capture/") {
			files.ServeHTTP(w, r)
			return
		}
		feed := s.videoFeed.Load()
		if feed == nil || r.Method != http.MethodGet || r.URL.Hostname() != "localhost" {
			http.NotFound(w, r)
			return
		}
		feed.serve(w, r, mygo.CallerWindow(r.Context()))
	})
}

func (f *videoFeed) validDisplay() bool {
	current, err := f.displays()
	return err == nil && sameDesktopTopology(current, f.screens)
}

func (f *videoFeed) serve(w http.ResponseWriter, r *http.Request, caller *mygo.Window) {
	w.Header().Set("Cache-Control", "no-store")
	if caller == nil || f.win != caller || f.ctx.Err() != nil || r.Context().Err() != nil {
		http.NotFound(w, r)
		return
	}
	var data []byte
	var err error
	var frameStart time.Time
	switch r.URL.Path {
	case "/_capture/" + f.token + "/frame":
		if !f.frameMu.TryLock() {
			w.WriteHeader(http.StatusConflict)
			return
		}
		defer f.frameMu.Unlock()
		frameStart = time.Now()
		if !f.validDisplay() {
			w.WriteHeader(http.StatusGone)
			return
		}
		var img []byte
		img, err = f.frames.Next()
		if !f.validDisplay() || f.ctx.Err() != nil {
			w.WriteHeader(http.StatusGone)
			return
		}
		if errors.Is(err, ErrNoFreshFrame) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if err == nil && !validVideoJPEG(img, f.roi.Dx(), f.roi.Dy()) {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		data = img
	case "/_capture/" + f.token + "/audio":
		if f.sound == nil {
			http.NotFound(w, r)
			return
		}
		if !f.audioMu.TryLock() {
			f.audioConflicts.Add(1)
			w.WriteHeader(http.StatusConflict)
			return
		}
		defer f.audioMu.Unlock()
		f.audioRequests++
		// 一次凑够 audioBlockChunks 块再回：Read 按墙钟走，凑的过程自然等到了对应的时间。
		block := make([]byte, 0, audioBlockChunks*loopback.ChunkBytes)
		for i := 0; i < audioBlockChunks && err == nil; i++ {
			var part []byte
			part, err = f.sound.Read(r.Context())
			if err != nil {
				break
			}
			block = append(block, part...)
		}
		data = block
		if err == nil && len(data) > 0 {
			f.audioChunks += len(data) / loopback.ChunkBytes
			if peak, sumSq, samples := pcmLevel(data); samples > 0 {
				if peak > f.audioPeak {
					f.audioPeak = peak
				}
				f.audioSumSq += sumSq
				f.audioSamples += int64(samples)
			}
		} else {
			f.audioErrors++
		}
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil || len(data) == 0 || f.ctx.Err() != nil || r.Context().Err() != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	if frameStart.IsZero() && len(data)%4 != 0 {
		// 声音是 s16le 双声道，必须凑得整个样本；画面帧是 JPEG，不按 4 字节对齐。
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
	if !frameStart.IsZero() {
		ms := float64(time.Since(frameStart).Microseconds()) / 1000
		f.frameServed++
		f.frameMsSum += ms
		if ms > f.frameMsMax {
			f.frameMsMax = ms
		}
	}
}

// validVideoJPEG 确认这一帧是 JPEG 且尺寸与选区一致；只读 SOF 头，不解码整帧。
func validVideoJPEG(data []byte, w, h int) bool {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	return err == nil && cfg.Width == w && cfg.Height == h
}

// videoFrameBytes 把 --video 的 JPEG 帧源（ScrollSource.NextEncoded）适配成 videoFrames。
type videoFrameBytes struct{ *ScrollSource }

func (v videoFrameBytes) Next() ([]byte, error) { return v.NextEncoded() }

// prefetchedFrames 在后台连续向 helper 要帧（--video 的 JPEG），只留最新一帧；页面来取时
// 立刻交出最新帧（没新的就报 ErrNoFreshFrame），不再让页面每帧等「抓取 + 编 JPEG」那几十毫秒。
type prefetchedFrames struct {
	src  videoFrames
	stop chan struct{}
	done chan struct{}
	once sync.Once

	mu    sync.Mutex
	data  []byte
	seq   uint64
	taken uint64
	err   error
}

func newPrefetchedFrames(src videoFrames) *prefetchedFrames {
	p := &prefetchedFrames{src: src, stop: make(chan struct{}), done: make(chan struct{})}
	go p.run()
	return p
}

func (p *prefetchedFrames) run() {
	defer close(p.done)
	for {
		select {
		case <-p.stop:
			return
		default:
		}
		data, err := p.src.Next()
		if errors.Is(err, ErrNoFreshFrame) {
			// 没新画面（静屏或指针没动）：别空转，过几毫秒再问。
			select {
			case <-p.stop:
				return
			case <-time.After(4 * time.Millisecond):
			}
			continue
		}
		if err != nil {
			p.mu.Lock()
			p.err = err
			p.mu.Unlock()
			return
		}
		p.mu.Lock()
		p.seq++
		p.data = data
		p.mu.Unlock()
	}
}

// Next 交出后台刚拿到的那帧（每帧只交一次）；还没新帧就报 ErrNoFreshFrame。
func (p *prefetchedFrames) Next() ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return nil, p.err
	}
	if p.data == nil || p.taken == p.seq {
		return nil, ErrNoFreshFrame
	}
	p.taken = p.seq
	return p.data, nil
}

func (p *prefetchedFrames) Close() error {
	p.once.Do(func() { close(p.stop) })
	// src.Close 幂等，会把卡在 helper 上的 Next 叫醒；循环随后退出。
	err := p.src.Close()
	<-p.done
	return err
}

func (f *videoFeed) close() {
	f.cancel()
	if f.frames != nil {
		_ = f.frames.Close()
	}
	if f.sound != nil {
		_ = f.sound.Close()
	}
	f.recordAudio()
	f.recordFrames()
}

// pcmLevel 算一块 s16le 双声道 PCM 的峰值、均方和与样本数。
func pcmLevel(pcm []byte) (peak int, sumSq float64, samples int) {
	for i := 0; i+1 < len(pcm); i += 2 {
		v := int(int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8))
		if v < 0 {
			v = -v
		}
		if v > peak {
			peak = v
		}
		sumSq += float64(v) * float64(v)
		samples++
	}
	return peak, sumSq, samples
}

// recordAudio 把一轮回环声音的体检数写进诊断：回了多少包（每包 30 ms）、
// 请求/冲突/失败次数、峰值与均方根（按满幅 32768 折算成 dBFS）。
func (f *videoFeed) recordAudio() {
	if f.sound == nil {
		return
	}
	f.audioMu.Lock()
	chunks, requests, bad := f.audioChunks, f.audioRequests, f.audioErrors
	peak, sumSq, samples := f.audioPeak, f.audioSumSq, f.audioSamples
	f.audioMu.Unlock()
	conflicts := f.audioConflicts.Load()
	if requests == 0 && conflicts == 0 && bad == 0 {
		return
	}
	rms := 0.0
	if samples > 0 {
		rms = math.Sqrt(sumSq / float64(samples))
	}
	db := func(v float64) int {
		if v < 1 {
			v = 1
		}
		return int(math.Round(20 * math.Log10(v/32768)))
	}
	diag.Record("video-feed-audio", map[string]any{
		"chunks": chunks, "feedSec": chunks * loopback.ChunkFrames / loopback.SampleRate,
		"requests": requests, "conflicts": conflicts, "errors": bad,
		"peak": peak, "peakDb": db(float64(peak)), "rms": int(math.Round(rms)), "rmsDb": db(rms),
	})
}

// recordFrames 把一轮取帧的体检数写进诊断：应答次数与一次（取帧+回写）的平均/最长毫秒。
// 帧数据受 frameMu 保护；close 时采集已是最后一手，拿锁不会和应答卡住。
func (f *videoFeed) recordFrames() {
	f.frameMu.Lock()
	served, sum, max := f.frameServed, f.frameMsSum, f.frameMsMax
	f.frameMu.Unlock()
	if served == 0 {
		return
	}
	diag.Record("video-feed-frames", map[string]any{
		"served": served,
		"avgMs":  int(math.Round(sum / float64(served))),
		"maxMs":  int(math.Round(max)),
	})
}

func (s *webShell) startVideoFeed(session *videoSession, win *mygo.Window) (string, error) {
	helper, err := s.recordHelperPath()
	if err != nil {
		return "", err
	}
	r := session.rect
	ctx, cancel := context.WithCancel(context.Background())
	session.mu.Lock()
	if session.closed || session.mode != "starting" || session.recorderWin != win {
		session.mu.Unlock()
		cancel()
		return "", errors.New("录制已取消")
	}
	session.cancelOpening = cancel
	session.mu.Unlock()
	defer func() {
		session.mu.Lock()
		session.cancelOpening = nil
		session.mu.Unlock()
	}()
	f := &videoFeed{ctx: ctx, cancel: cancel, win: win, token: rand.Text(), screens: session.screens,
		roi: image.Rect(r.X, r.Y, r.X+r.Width, r.Y+r.Height), displays: physicalDisplayRects}
	if session.plan.WantSystem {
		sound, err := loopback.Open(ctx)
		if err != nil {
			cancel()
			return "", errors.New("电脑声音采集不可用，请检查系统播放设备")
		}
		f.sound = sound
	}
	frames, err := openFrameSource(ctx, helper, f.roi, "--video")
	if err != nil {
		f.close()
		return "", err
	}
	f.frames = newPrefetchedFrames(videoFrameBytes{frames})
	session.mu.Lock()
	if session.closed || session.mode != "starting" || session.recorderWin != win || !s.videoFeed.CompareAndSwap(nil, f) {
		session.mu.Unlock()
		f.close()
		return "", errors.New("录制状态已改变，请重新选择")
	}
	session.feed = f
	session.mu.Unlock()
	return f.token, nil
}

func (s *webShell) stopVideoFeed(session *videoSession) {
	if session == nil {
		return
	}
	session.mu.Lock()
	f, opening := session.feed, session.cancelOpening
	session.feed, session.cancelOpening = nil, nil
	session.mu.Unlock()
	if opening != nil {
		opening()
	}
	if f != nil {
		s.videoFeed.CompareAndSwap(f, nil)
		f.close()
	}
}

// 只有本轮浮条能发起录像或改变音源选择。录制页只负责取帧和交回结果。
type videoBridge struct{ *videoService }

func (b *videoBridge) EndNative(ctx context.Context, token string) bool {
	session := b.session()
	if session == nil {
		return false
	}
	session.mu.Lock()
	feed := session.feed
	valid := feed != nil && feed.token == token && feed.win == mygo.CallerWindow(ctx)
	session.mu.Unlock()
	if valid {
		b.shell.stopVideoFeed(session)
	}
	return valid
}

func (b *videoBridge) fromRecorder(ctx context.Context) bool {
	session := b.session()
	caller := mygo.CallerWindow(ctx)
	if session == nil || caller == nil {
		return false
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	return !session.closed && session.recorderWin == caller
}

func (b *videoBridge) State(ctx context.Context, payload map[string]any) (bool, error) {
	if !b.fromRecorder(ctx) {
		return false, errors.New("录制页已失效")
	}
	return b.videoService.State(payload)
}

func (b *videoBridge) Result(ctx context.Context, payload map[string]any) (map[string]any, error) {
	if !b.fromRecorder(ctx) {
		return nil, errors.New("录制页已失效")
	}
	return b.videoService.Result(payload)
}

func (b *videoBridge) Action(ctx context.Context, action string, choices map[string]any) (bool, error) {
	session := b.session()
	caller := mygo.CallerWindow(ctx)
	if session == nil || caller == nil || session.indicatorWin != caller {
		return false, errors.New("录制浮条已失效")
	}
	return b.videoService.Action(action, choices)
}
