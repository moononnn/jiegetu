package loopback

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"sync"
	"testing"
	"time"
)

// fakeClock 把时间轴搬到内存里：wait 直接跳到目标时刻，测试不必真等。
type fakeClock struct {
	mu      sync.Mutex
	nowT    time.Time
	waits   int
	lastDue time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{nowT: time.Unix(1700000000, 0)}
}

func (f *fakeClock) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.nowT
}

func (f *fakeClock) wait(ctx context.Context, stop <-chan struct{}, until time.Time) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-stop:
		return ErrClosed
	default:
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if until.After(f.nowT) {
		f.nowT = until
	}
	f.waits++
	f.lastDue = until
	return nil
}

// blockedClock 永远等下去，只认取消和关闭，用来验证 Read 会被打断。
type blockedClock struct {
	entered chan struct{}
	once    sync.Once
	nowT    time.Time
}

func newBlockedClock() *blockedClock {
	return &blockedClock{entered: make(chan struct{}), nowT: time.Unix(1700000000, 0)}
}

func (b *blockedClock) now() time.Time { return b.nowT }

func (b *blockedClock) wait(ctx context.Context, stop <-chan struct{}, _ time.Time) error {
	b.once.Do(func() { close(b.entered) })
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-stop:
		return ErrClosed
	}
}

// testStream 造一条没有真实采集线程的流，收尾不会等设备。
func testStream(t *testing.T, c clock) *Stream {
	t.Helper()
	s := newStream(c)
	close(s.captureDone)
	s.beginStreaming()
	return s
}

// fakeSource 用合成包代替 WASAPI 采集端。
type fakeSource struct {
	mu      sync.Mutex
	packets []fakePacket
	err     error
	freed   int
}

type fakePacket struct {
	data   []byte
	frames int
	silent bool
}

func (f *fakeSource) nextPacketSize() (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return 0, f.err
	}
	if len(f.packets) == 0 {
		return 0, nil
	}
	return f.packets[0].frames, nil
}

func (f *fakeSource) packet() ([]byte, int, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, 0, false, f.err
	}
	if len(f.packets) == 0 {
		return nil, 0, false, nil
	}
	p := f.packets[0]
	return p.data, p.frames, p.silent, nil
}

func (f *fakeSource) freePacket(frames int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.packets) > 0 {
		f.packets = f.packets[1:]
	}
	f.freed += frames
	return nil
}

type sinkRecorder struct {
	chunks [][]byte
}

func (r *sinkRecorder) push(pcm []byte) {
	r.chunks = append(r.chunks, append([]byte(nil), pcm...))
}

func (r *sinkRecorder) all() []byte {
	var out []byte
	for _, chunk := range r.chunks {
		out = append(out, chunk...)
	}
	return out
}

func TestChunkFitsTwentyToFiftyMilliseconds(t *testing.T) {
	ms := ChunkFrames * 1000 / SampleRate
	if ms < 20 || ms > 50 {
		t.Fatalf("单块时长 %dms 不在 20~50ms 约定内", ms)
	}
	if ChunkBytes != ChunkFrames*BytesPerFrame {
		t.Fatalf("ChunkBytes = %d，与 %d 帧×%d 字节不符", ChunkBytes, ChunkFrames, BytesPerFrame)
	}
	if ChunkBytes != len(make([]byte, ChunkBytes)) {
		t.Fatalf("块长自相矛盾")
	}
}

func TestLateVideoStartDoesNotReplayAudioPreroll(t *testing.T) {
	clock := newFakeClock()
	s := testStream(t, clock)
	defer s.Close()
	s.push(pcm16(1234, ChunkFrames, 0))
	clock.nowT = clock.nowT.Add(time.Second)
	start := clock.now()
	chunk, err := s.Read(context.Background())
	if err != nil || !bytes.Equal(chunk, make([]byte, ChunkBytes)) || !clock.lastDue.After(start) {
		t.Fatalf("stale audio or unpaced read: %v", err)
	}
}

// TestSmallConsumerLagDoesNotResetSchedule 确认开录之后轻微落后不再重置排期：
// 以前每次落后超过 100ms 就清队列、把原点钉到“现在”，消费端永远追不上 33 块/秒，
// 每块来回多几十毫秒就积成周期性丢声；真落后很大（>2 秒）仍重新对齐。
func TestSmallConsumerLagDoesNotResetSchedule(t *testing.T) {
	clk := newFakeClock()
	s := testStream(t, clk)
	defer s.Close()
	const marker int16 = 1234
	for i := 0; i < 4; i++ {
		s.push(pcm16(marker, ChunkFrames, 0))
	}
	if _, err := s.Read(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	start0 := s.start
	s.mu.Unlock()
	// 已经交过块，消费端慢了 150ms：不丢队列、不重钉原点，直接返回追上排期。
	clk.nowT = clk.nowT.Add(150 * time.Millisecond)
	got, err := s.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v := int16(binary.LittleEndian.Uint16(got[0:2])); v != marker {
		t.Fatalf("轻微落后把队列丢了：首帧 %d，应为 %d", v, marker)
	}
	s.mu.Lock()
	emitted, dropped, start := s.emitted, s.dropped, s.start
	s.mu.Unlock()
	if emitted != 2*ChunkFrames || dropped != 0 || !start.Equal(start0) {
		t.Fatalf("轻微落后不应重置：emitted=%d dropped=%d start=%v（应保持 %v）", emitted, dropped, start, start0)
	}
	// 真落后超过 2 秒：重新对齐原点、丢掉旧声。
	for i := 0; i < 4; i++ {
		s.push(pcm16(marker, ChunkFrames, 0))
	}
	clk.nowT = clk.nowT.Add(3 * time.Second)
	after, err := s.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, make([]byte, ChunkBytes)) {
		t.Fatal("大幅落后后应丢掉旧声，而不是补齐数百毫秒前的音频")
	}
	s.mu.Lock()
	emitted = s.emitted
	s.mu.Unlock()
	if emitted != ChunkFrames {
		t.Fatalf("大幅落后后应重钉原点：emitted=%d", emitted)
	}
}

func TestReadPadsSilenceByClock(t *testing.T) {
	clk := newFakeClock()
	s := testStream(t, clk)
	const first int16 = 1234
	s.push(pcm16(first, 100, 0))

	got, err := s.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != ChunkBytes {
		t.Fatalf("块长 %d，应为 %d", len(got), ChunkBytes)
	}
	if v := int16(binary.LittleEndian.Uint16(got[0:2])); v != first {
		t.Fatalf("首帧 %d，应为队列里的 %d", v, first)
	}
	for i := 100; i < ChunkFrames; i++ {
		if binary.LittleEndian.Uint16(got[i*BytesPerFrame:]) != 0 {
			t.Fatalf("第 %d 帧应为静音补齐", i)
		}
	}

	// 队列已空：第二块全是静音，但时钟照样往前推一块。
	silence, err := s.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(silence) != ChunkBytes {
		t.Fatalf("静音块长 %d", len(silence))
	}
	if !bytes.Equal(silence, make([]byte, ChunkBytes)) {
		t.Fatalf("没有包时应整块静音")
	}

	// 交付时刻 = 原点 + 固定落后量 + 已交付块时长。
	wantDue := s.start.Add(outputLatency + time.Duration(2*ChunkFrames)*time.Second/SampleRate)
	if !clk.lastDue.Equal(wantDue) {
		t.Fatalf("第二块到点时刻 %v，应为 %v", clk.lastDue, wantDue)
	}
	if clk.waits != 2 {
		t.Fatalf("时钟等待次数 %d，应为 2", clk.waits)
	}
}

func TestReadHonorsContextCancel(t *testing.T) {
	clk := newBlockedClock()
	s := testStream(t, clk)
	ctx, cancel := context.WithCancel(context.Background())

	errCh := make(chan error, 1)
	go func() {
		_, err := s.Read(ctx)
		errCh <- err
	}()
	<-clk.entered
	cancel()

	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("取消应返回 context.Canceled，得到 %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close 不应报错：%v", err)
	}
}

func TestCloseAbortsBlockedReadAndIsIdempotent(t *testing.T) {
	clk := newBlockedClock()
	s := testStream(t, clk)

	errCh := make(chan error, 1)
	go func() {
		_, err := s.Read(context.Background())
		errCh <- err
	}()
	<-clk.entered

	if err := s.Close(); err != nil {
		t.Fatalf("Close 第一次报错：%v", err)
	}
	if err := <-errCh; !errors.Is(err, ErrClosed) {
		t.Fatalf("Close 后 Read 应返回 ErrClosed，得到 %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close 重复调用报错：%v", err)
	}
	if _, err := s.Read(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("关闭后 Read 应返回 ErrClosed，得到 %v", err)
	}
	if len(s.queue) != 0 {
		t.Fatalf("Close 后队列应为空，实际 %d 字节", len(s.queue))
	}
}

func TestCloseWaitsForCaptureRelease(t *testing.T) {
	s := newStream(newFakeClock())
	released := make(chan struct{})
	go func() {
		<-s.ctx.Done()
		close(released)
		close(s.captureDone)
	}()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-released:
	default:
		t.Fatalf("Close 应在采集线程收尾之后返回")
	}
}

func TestPushDropsOldestFramesWhenQueueFull(t *testing.T) {
	s := testStream(t, newFakeClock())
	// 每块 100ms（4800 帧），塞 8 块 = 800ms，超过 500ms 上限。
	const perBlock = SampleRate / 10
	for i := 0; i < 8; i++ {
		s.push(pcm16(int16(i+1), perBlock, 0))
	}
	if len(s.queue) > queueLimit {
		t.Fatalf("队列 %d 字节超过上限 %d", len(s.queue), queueLimit)
	}
	if len(s.queue)%BytesPerFrame != 0 {
		t.Fatalf("丢帧没对齐：队列 %d 字节", len(s.queue))
	}
	if got := s.DroppedFrames(); got != 3*perBlock {
		t.Fatalf("丢弃帧数 %d，应为 %d", got, 3*perBlock)
	}
	got, err := s.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// 丢的是最旧的整块，队首应当是第 4 块的值。
	if first := int16(binary.LittleEndian.Uint16(got[0:2])); first != 4 {
		t.Fatalf("队首样本 %d，应为 4（最旧的三块已丢）", first)
	}
}

func TestPumpFailsOnDeviceInvalidated(t *testing.T) {
	s := testStream(t, newFakeClock())
	src := &fakeSource{err: hrError(hrDeviceInvalidated)}
	conv := mustConverter(t, defaultFormat(t))

	ticks := make(chan time.Time)
	done := make(chan struct{})
	go func() {
		s.pump(src, conv, ticks, maxPacketsPerPoll)
		close(done)
	}()
	ticks <- time.Now()
	<-done

	if _, err := s.Read(context.Background()); !errors.Is(err, ErrDeviceInvalidated) {
		t.Fatalf("设备失效应明确报错，得到 %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("失败后 Close 仍应干净收尾：%v", err)
	}
}

func TestPumpStopsOnClose(t *testing.T) {
	s := testStream(t, newFakeClock())
	conv := mustConverter(t, defaultFormat(t))
	ticks := make(chan time.Time)

	done := make(chan struct{})
	go func() {
		s.pump(&fakeSource{}, conv, ticks, maxPacketsPerPoll)
		close(done)
	}()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("Close 之后采集循环应退出")
	}
}

func TestDrainConvertsPacketsAndSilence(t *testing.T) {
	conv := mustConverter(t, defaultFormat(t))
	// 48kHz 双声道 float32：一包真实数据 2 帧，一包静音 2 帧。
	first := float32PCM([][2]float32{{0.5, -0.5}, {0.25, -0.25}})
	src := &fakeSource{packets: []fakePacket{
		{data: first, frames: 2},
		{frames: 2, silent: true},
	}}
	out := &sinkRecorder{}
	if err := drain(src, conv, out, maxPacketsPerPoll); err != nil {
		t.Fatal(err)
	}
	if len(out.chunks) != 2 {
		t.Fatalf("两包应各推一块，实际 %d 块", len(out.chunks))
	}
	all := out.all()
	// 48k 不做重采样，只在尾部留 1 帧做插值历史：4 帧进，3 帧出。
	if want := 3 * BytesPerFrame; len(all) != want {
		t.Fatalf("输出 %d 字节，应为 %d", len(all), want)
	}
	frames := [3][2]int16{}
	for i := range frames {
		frames[i][0] = int16(binary.LittleEndian.Uint16(all[i*BytesPerFrame:]))
		frames[i][1] = int16(binary.LittleEndian.Uint16(all[i*BytesPerFrame+2:]))
	}
	// 0.5 → 16384，0.25 → 8192，静音 → 0。
	if frames[0] != [2]int16{16384, -16384} {
		t.Fatalf("首帧 %v", frames[0])
	}
	if frames[1] != [2]int16{8192, -8192} {
		t.Fatalf("次帧 %v", frames[1])
	}
	if frames[2] != [2]int16{0, 0} {
		t.Fatalf("静音包转出的帧应是 0，得到 %v", frames[2])
	}
	if src.freed != 4 {
		t.Fatalf("交还帧数 %d，应为 4", src.freed)
	}
}

func TestDrainRejectsShortPacket(t *testing.T) {
	conv := mustConverter(t, defaultFormat(t))
	src := &fakeSource{packets: []fakePacket{{data: make([]byte, 4), frames: 2}}}
	err := drain(src, conv, &sinkRecorder{}, maxPacketsPerPoll)
	if !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("数据比声明短应明确拒绝，得到 %v", err)
	}
	if src.freed != 2 {
		t.Fatal("格式异常时也要交还已取得的采集缓冲区")
	}
}
