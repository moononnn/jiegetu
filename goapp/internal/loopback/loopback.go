// Package loopback 采集默认播放设备的回环音频（WASAPI 共享模式 loopback），
// 统一输出 48000Hz 双声道 16bit signed little-endian PCM。
//
// 调用边界（不在本包里放宽）：
//   - 只有录像明确勾选了系统声音时才调用 Open；本包不在 init、不自动探测也不预热设备。
//   - 只取渲染端点的回环，绝不打开麦克风等 capture 端点；不写磁盘、不联网。
//   - 设备被拔掉、禁用或重配时报明确错误，不自动重连，也不偷偷换到别的设备。
//
// 时间轴：Read 按墙钟吐块，固定 30ms 一块。采集端没有包（系统静音、播放暂停）
// 时用静音补齐；队列只有 500ms，满了丢最旧的帧，绝不反过来卡住采集线程。
package loopback

import (
	"context"
	"sync"
	"time"
)

const (
	// SampleRate 是输出 PCM 的采样率。
	SampleRate = 48000
	// Channels 是输出 PCM 的声道数。
	Channels = 2
	// BytesPerFrame 是一帧（左右各 16bit）的字节数。
	BytesPerFrame = Channels * 2
	// ChunkFrames 是每次 Read 返回的帧数：30ms，落在 20~50ms 的交付粒度里。
	ChunkFrames = SampleRate * 30 / 1000
	// ChunkBytes 是每次 Read 返回的字节数。
	ChunkBytes = ChunkFrames * BytesPerFrame
)

const (
	// outputLatency 让消费端固定落后采集端一点，稳态下队列里总有一块以上可拿；
	// 它只加交付延迟，不改变时间轴原点，也不会把音频挪到画面前面。
	outputLatency = 50 * time.Millisecond
	// queueLimit 是待发队列上限（500ms）。满了丢最旧的帧，保证内存有界。
	queueLimit = SampleRate / 2 * BytesPerFrame
	// closeTimeout 是 Close 等采集线程交出设备的宽限。
	closeTimeout = 2 * time.Second
)

// Stream 是一条回环采集流。Close 可以并发调用；Read 只允许单读者。
type Stream struct {
	clock clock

	ctx    context.Context
	cancel context.CancelFunc

	// captureDone 由采集实现关闭；Close 等它释放完设备。
	captureDone chan struct{}

	readMu sync.Mutex
	mu     sync.Mutex

	start   time.Time
	emitted int64
	queue   []byte
	dropped uint64

	stopOnce sync.Once
	stopCh   chan struct{}
	stopErr  error
}

// Open 打开默认播放端点的回环流。只有明确要录系统声音时才调用。
// ctx 只管住初始化阶段：取消它会让本次打开失败；流开成功后由 Close 决定生命周期。
func Open(ctx context.Context) (*Stream, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := newStream(realClock{})
	if err := startCapture(ctx, s); err != nil {
		_ = s.Close()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func newStream(c clock) *Stream {
	s := &Stream{
		clock:       c,
		captureDone: make(chan struct{}),
		stopCh:      make(chan struct{}),
		queue:       make([]byte, 0, queueLimit),
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	return s
}

// Read 等到本块的时钟到点，返回固定 ChunkBytes 字节的 48kHz 双声道 s16 PCM。
// 队列不够一块时按静音补齐，也就是“没包就补静音”，时间轴始终跟墙钟走。
func (s *Stream) Read(ctx context.Context) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.readMu.Lock()
	defer s.readMu.Unlock()

	if err := s.terminal(); err != nil {
		return nil, err
	}

	s.mu.Lock()
	due := s.dueLocked()
	// 首帧或页面就绪可能慢于音频设备：还没交过块就已经晚了的话，先对齐原点、
	// 丢掉攒下的旧声，不能把几百毫秒前的声音突发补给页面，否则整个视频会持续错位。
	// 开录之后的事不重复这个重置：每重置一次都把排期重新钉到“现在”，
	// 取包每次多花几十毫秒就永远追不上 33 块/秒，积成周期性的丢声。
	// 后面轻微落后时 Read 直接返回追上排期就行；真落后超过 2 秒才重新对齐。
	now := s.clock.now()
	late := now.Sub(due)
	if (s.emitted == 0 && late > 100*time.Millisecond) || late > 2*time.Second {
		s.dropped += uint64(len(s.queue) / BytesPerFrame)
		s.queue = s.queue[:0]
		s.start, s.emitted = now, 0
		due = s.dueLocked()
	}
	s.mu.Unlock()

	if err := s.clock.wait(ctx, s.stopCh, due); err != nil {
		// 被 Close 或采集失败打断时，把那边的结论交回去。
		if stopped := s.terminal(); stopped != nil {
			return nil, stopped
		}
		return nil, err
	}
	if err := s.terminal(); err != nil {
		return nil, err
	}

	// make 出来的缓冲本来就是静音，takeLocked 只负责把有数据的部分盖上。
	buf := make([]byte, ChunkBytes)
	s.mu.Lock()
	s.takeLocked(buf)
	s.emitted += ChunkFrames
	s.mu.Unlock()
	return buf, nil
}

// Close 幂等中止采集并释放设备。流已因采集失败结束时也照样能收尾。
func (s *Stream) Close() error {
	s.closeSignal()
	s.cancel()
	timer := time.NewTimer(closeTimeout)
	defer timer.Stop()
	select {
	case <-s.captureDone:
	case <-timer.C:
	}
	s.mu.Lock()
	s.queue = s.queue[:0]
	s.mu.Unlock()
	return nil
}

// DroppedFrames 返回因为消费端跟不上而丢掉的帧数，只用于诊断。
func (s *Stream) DroppedFrames() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dropped
}

func (s *Stream) terminal() error {
	select {
	case <-s.stopCh:
		s.mu.Lock()
		err := s.stopErr
		s.mu.Unlock()
		if err != nil {
			return err
		}
		return ErrClosed
	default:
		return nil
	}
}

func (s *Stream) closeSignal() {
	s.stopOnce.Do(func() { close(s.stopCh) })
}

// fail 记下第一处采集失败原因并终止流；后来的错误只保留第一个。
func (s *Stream) fail(err error) {
	if err == nil {
		return
	}
	s.mu.Lock()
	if s.stopErr == nil {
		s.stopErr = err
	}
	s.mu.Unlock()
	s.closeSignal()
}

// beginStreaming 在设备真正开始出声之后打时间轴原点。
func (s *Stream) beginStreaming() {
	s.mu.Lock()
	s.start = s.clock.now()
	s.emitted = 0
	s.mu.Unlock()
}

// dueLocked 算下一块应当在什么时候交付：原点 + 固定落后量 + 已交付块。
func (s *Stream) dueLocked() time.Time {
	if s.start.IsZero() {
		s.start = s.clock.now()
	}
	frames := s.emitted + ChunkFrames
	return s.start.Add(outputLatency + time.Duration(frames)*time.Second/SampleRate)
}

// push 由采集端调用：只做有界入队，满了丢最旧的整帧，不阻塞采集线程。
func (s *Stream) push(pcm []byte) {
	if len(pcm) == 0 {
		return
	}
	if len(pcm) > queueLimit {
		pcm = pcm[len(pcm)-queueLimit:]
	}
	pcm = pcm[:len(pcm)-len(pcm)%BytesPerFrame]
	s.mu.Lock()
	defer s.mu.Unlock()
	if total := len(s.queue) + len(pcm); total > queueLimit {
		drop := total - queueLimit
		if drop > len(s.queue) {
			drop = len(s.queue)
		}
		drop -= drop % BytesPerFrame
		if drop > 0 {
			s.queue = append(s.queue[:0], s.queue[drop:]...)
			s.dropped += uint64(drop / BytesPerFrame)
		}
	}
	s.queue = append(s.queue, pcm...)
}

// takeLocked 把队列里的数据盖到 buf 上；队列不够时剩下的位置保持静音。
func (s *Stream) takeLocked(buf []byte) {
	n := copy(buf, s.queue)
	if n > 0 {
		s.queue = append(s.queue[:0], s.queue[n:]...)
	}
}

// clock 让时间轴可以换成本地假时钟，测试不依赖真实等待。
type clock interface {
	now() time.Time
	wait(ctx context.Context, stop <-chan struct{}, until time.Time) error
}

type realClock struct{}

func (realClock) now() time.Time { return time.Now() }

func (realClock) wait(ctx context.Context, stop <-chan struct{}, until time.Time) error {
	if delay := time.Until(until); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-stop:
			return ErrClosed
		case <-timer.C:
			return nil
		}
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-stop:
		return ErrClosed
	default:
		return nil
	}
}
