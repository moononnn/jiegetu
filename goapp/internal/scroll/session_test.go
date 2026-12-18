package scroll

import (
	"image"
	"testing"
)

func taggedFrame(tag, width, height int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = byte(tag), byte(tag), byte(tag), 255
	}
	return img
}

func tagOf(fp frameFingerprint) byte { return fp.rows[0] }

func TestSessionRejectsTruncatedSeedBeforeCopy(t *testing.T) {
	seed := &image.NRGBA{Rect: image.Rect(0, 0, 16, 48), Stride: 64, Pix: make([]byte, 16)}
	if s, err := NewSession(seed, Options{}); s != nil || err == nil {
		t.Fatalf("坏种子未被拒绝：%v %v", s, err)
	}
}

func TestSessionPendingReplay(t *testing.T) {
	seed := taggedFrame(1, 32, 200)
	old := taggedFrame(10, 32, 200)
	evidence := taggedFrame(20, 32, 200)
	later := taggedFrame(30, 32, 200)
	detect := func(a, b frameFingerprint, history *shiftHistory) shiftResult {
		from, to := tagOf(a), tagOf(b)
		var witness byte
		if history != nil && history.previous != nil {
			witness = tagOf(*history.previous)
		}
		switch {
		case from == 1 && to == 10 && witness == 20:
			if history.shift != 80 {
				t.Fatalf("pending 旧帧应使用最新候选 history，got %d", history.shift)
			}
			return shiftResult{kind: shiftForward, shift: 30}
		case from == 1 && to == 10:
			return shiftResult{kind: shiftFixed, shift: 30, foreground: true}
		case from == 1 && to == 20:
			if witness != 10 || history.shift != 30 {
				t.Fatalf("新候选先看到上一条 motionHistory：witness=%d shift=%d", witness, history.shift)
			}
			return shiftResult{kind: shiftFixed, shift: 80, foreground: true}
		case from == 10 && to == 20:
			return shiftResult{kind: shiftUnmatched}
		case from == 10 && to == 30:
			return shiftResult{kind: shiftForward, shift: 110}
		default:
			return shiftResult{kind: shiftUnmatched}
		}
	}
	s, err := NewSession(seed, Options{Detect: detect})
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.Accept(old, 100)
	if err != nil {
		t.Fatal(err)
	}
	if first.Result.kind != shiftFixed || first.PendingFrames != 1 {
		t.Fatalf("first = %+v", first)
	}
	recovered, err := s.Accept(evidence, 200)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Result.kind != shiftUnmatched || recovered.Added != 30 || recovered.RecoveredFrames != 1 ||
		recovered.Height != seed.Rect.Dy()+30 || recovered.Chunks != 2 || recovered.PendingFrames != 1 {
		t.Fatalf("recovered = %+v", recovered)
	}
	next, err := s.Accept(later, 300)
	if err != nil {
		t.Fatal(err)
	}
	if next.Result.kind != shiftForward || next.Added != 110 || next.Height != seed.Rect.Dy()+140 || next.PendingFrames != 0 {
		t.Fatalf("next = %+v", next)
	}
}

func TestSessionPendingLimits(t *testing.T) {
	seed := taggedFrame(1, 32, 80)
	bytes := len(seed.Pix)
	unmatched := func(frameFingerprint, frameFingerprint, *shiftHistory) shiftResult {
		return shiftResult{kind: shiftUnmatched}
	}
	capped, err := NewSession(seed, Options{Detect: unmatched, MaxFrames: 2, MaxBytes: bytes * 10, MaxAgeMs: 2500})
	if err != nil {
		t.Fatal(err)
	}
	noProgress, err := capped.Accept(taggedFrame(10, 32, 80), 0)
	if err != nil {
		t.Fatal(err)
	}
	if noProgress.Reference != nil {
		t.Fatal("没有新增内容时不返回预览")
	}
	if _, err := capped.Accept(taggedFrame(20, 32, 80), 10); err != nil {
		t.Fatal(err)
	}
	byFrames, err := capped.Accept(taggedFrame(30, 32, 80), 20)
	if err != nil {
		t.Fatal(err)
	}
	if byFrames.PendingFrames != 2 || byFrames.PendingBytes != bytes*2 || byFrames.DroppedFrames != 1 {
		t.Fatalf("byFrames = %+v", byFrames)
	}

	byBytes, err := NewSession(seed, Options{Detect: unmatched, MaxFrames: 5, MaxBytes: bytes*2 - 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := byBytes.Accept(taggedFrame(10, 32, 80), 0); err != nil {
		t.Fatal(err)
	}
	byteResult, err := byBytes.Accept(taggedFrame(20, 32, 80), 1)
	if err != nil {
		t.Fatal(err)
	}
	if byteResult.PendingFrames != 1 || byteResult.PendingBytes != bytes || byteResult.DroppedFrames != 1 {
		t.Fatalf("byteResult = %+v", byteResult)
	}

	oversized, err := NewSession(seed, Options{Detect: unmatched, MaxBytes: bytes - 1})
	if err != nil {
		t.Fatal(err)
	}
	oversizedResult, err := oversized.Accept(taggedFrame(10, 32, 80), 0)
	if err != nil {
		t.Fatal(err)
	}
	if oversizedResult.PendingFrames != 0 || oversizedResult.PendingBytes != 0 || oversizedResult.DroppedFrames != 1 {
		t.Fatalf("oversized = %+v", oversizedResult)
	}

	aged, err := NewSession(seed, Options{Detect: unmatched, MaxFrames: 5, MaxBytes: bytes * 10, MaxAgeMs: 2500})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := aged.Accept(taggedFrame(10, 32, 80), 0); err != nil {
		t.Fatal(err)
	}
	ageResult, err := aged.Accept(taggedFrame(20, 32, 80), 2501)
	if err != nil {
		t.Fatal(err)
	}
	if ageResult.PendingFrames != 1 || ageResult.PendingBytes != bytes || ageResult.DroppedFrames != 1 {
		t.Fatalf("ageResult = %+v", ageResult)
	}
}

func TestSessionReplayOrder(t *testing.T) {
	seed := taggedFrame(1, 32, 200)
	calls := map[byte]int{}
	replayed := []byte{}
	detect := func(a, b frameFingerprint, history *shiftHistory) shiftResult {
		to := tagOf(b)
		if to == 99 {
			return shiftResult{kind: shiftUnmatched}
		}
		count := calls[to]
		calls[to] = count + 1
		if count == 0 {
			return shiftResult{kind: shiftFixed, shift: int(to), foreground: true}
		}
		replayed = append(replayed, to)
		return shiftResult{kind: shiftUnmatched}
	}
	s, err := NewSession(seed, Options{Detect: detect, MaxFrames: 10, MaxBytes: len(seed.Pix) * 10})
	if err != nil {
		t.Fatal(err)
	}
	for tag := 10; tag <= 15; tag++ {
		before := s.Stats().ReplayChecks
		if _, err := s.Accept(taggedFrame(tag, 32, 200), int64(tag)); err != nil {
			t.Fatal(err)
		}
		checked := s.Stats().ReplayChecks - before
		if checked > 4 {
			t.Fatalf("tag=%d replayChecks=%d", tag, checked)
		}
		if tag == 15 && checked != 4 {
			t.Fatalf("tag=15 replayChecks=%d", checked)
		}
	}
	last := replayed[len(replayed)-4:]
	if len(last) != 4 || last[0] != 10 || last[1] != 11 || last[2] != 12 || last[3] != 13 {
		t.Fatalf("replayed tail = %v", last)
	}
	before := s.Stats().ReplayChecks
	unwitnessed, err := s.Accept(taggedFrame(99, 32, 200), 99)
	if err != nil {
		t.Fatal(err)
	}
	if unwitnessed.Result.kind != shiftUnmatched || s.Stats().ReplayChecks != before {
		t.Fatal("没有新增有效 history 时不应重复搜索")
	}
}

func TestSessionPendingCapacityOrder(t *testing.T) {
	seed := taggedFrame(1, 32, 200)
	calls := map[byte]int{}
	replayed := []byte{}
	detect := func(a, b frameFingerprint, history *shiftHistory) shiftResult {
		to := tagOf(b)
		count := calls[to]
		calls[to] = count + 1
		if count == 0 {
			return shiftResult{kind: shiftFixed, shift: int(to), foreground: true}
		}
		replayed = append(replayed, to)
		return shiftResult{kind: shiftUnmatched}
	}
	s, err := NewSession(seed, Options{Detect: detect, MaxFrames: 3, MaxBytes: len(seed.Pix) * 4})
	if err != nil {
		t.Fatal(err)
	}
	for tag := 10; tag <= 13; tag++ {
		if _, err := s.Accept(taggedFrame(tag, 32, 200), int64(tag)); err != nil {
			t.Fatal(err)
		}
	}
	if s.Stats().PendingFrames != 3 || s.Stats().DroppedFrames != 1 {
		t.Fatalf("stats = %+v", s.Stats())
	}
	start := len(replayed)
	if _, err := s.Accept(taggedFrame(14, 32, 200), 14); err != nil {
		t.Fatal(err)
	}
	if len(replayed)-start != 2 || replayed[start] != 12 || replayed[start+1] != 13 {
		t.Fatalf("replayed = %v", replayed[start:])
	}
	if s.Stats().PendingFrames != 3 || s.Stats().DroppedFrames != 2 {
		t.Fatalf("stats = %+v", s.Stats())
	}
}

func TestSessionReverseThenForward(t *testing.T) {
	seed := taggedFrame(1, 32, 80)
	backwards := taggedFrame(10, 32, 80)
	forward := taggedFrame(20, 32, 80)
	type call struct{ from, to byte }
	calls := []call{}
	detect := func(a, b frameFingerprint, history *shiftHistory) shiftResult {
		from, to := tagOf(a), tagOf(b)
		calls = append(calls, call{from, to})
		if to == 10 {
			return shiftResult{kind: shiftReverse, shift: -12}
		}
		return shiftResult{kind: shiftForward, shift: 18}
	}
	s, err := NewSession(seed, Options{Detect: detect})
	if err != nil {
		t.Fatal(err)
	}
	reverse, err := s.Accept(backwards, 10)
	if err != nil {
		t.Fatal(err)
	}
	if reverse.Result.kind != shiftReverse || reverse.Height != seed.Rect.Dy()+12 {
		t.Fatalf("reverse = %+v", reverse)
	}
	next, err := s.Accept(forward, 20)
	if err != nil {
		t.Fatal(err)
	}
	if calls[len(calls)-1] != (call{10, 20}) {
		t.Fatalf("calls tail = %v", calls[len(calls)-1])
	}
	if next.Result.kind != shiftForward || next.Height != seed.Rect.Dy()+12+6 {
		t.Fatalf("next = %+v", next)
	}
}

func TestSessionChunkAndHeightLimits(t *testing.T) {
	seed := taggedFrame(1, 32, 80)
	forward := func(frameFingerprint, frameFingerprint, *shiftHistory) shiftResult {
		return shiftResult{kind: shiftForward, shift: 1}
	}
	s, err := NewSession(seed, Options{Detect: forward})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 999; i++ {
		if _, err := s.Accept(taggedFrame(i%200+2, 32, 80), int64(i)); err != nil {
			t.Fatal(err)
		}
	}
	if s.Stats().Chunks != 1000 {
		t.Fatalf("chunks = %d", s.Stats().Chunks)
	}
	height := s.Stats().Height
	limited, err := s.Accept(taggedFrame(250, 32, 80), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if !limited.Limit || limited.Height != height || limited.Chunks != 1000 {
		t.Fatalf("limited = %+v", limited)
	}
	finished, err := s.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if finished.Image.Rect.Dy() != height {
		t.Fatalf("finish height = %d", finished.Image.Rect.Dy())
	}
}

func TestSessionMaxHeightLimit(t *testing.T) {
	seed := taggedFrame(1, 16, 29_999)
	forward := func(frameFingerprint, frameFingerprint, *shiftHistory) shiftResult {
		return shiftResult{kind: shiftForward, shift: 1}
	}
	s, err := NewSession(seed, Options{Detect: forward})
	if err != nil {
		t.Fatal(err)
	}
	reached, err := s.Accept(taggedFrame(2, 16, 29_999), 1)
	if err != nil {
		t.Fatal(err)
	}
	if reached.Height != 30_000 || reached.Limit {
		t.Fatalf("reached = %+v", reached)
	}
	blocked, err := s.Accept(taggedFrame(3, 16, 29_999), 2)
	if err != nil {
		t.Fatal(err)
	}
	if !blocked.Limit || blocked.Height != 30_000 || blocked.Chunks != 2 {
		t.Fatalf("blocked = %+v", blocked)
	}
	finished, err := s.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if finished.Image.Rect.Dy() != 30_000 {
		t.Fatalf("finish height = %d", finished.Image.Rect.Dy())
	}
}

func TestSessionClear(t *testing.T) {
	seed := taggedFrame(1, 32, 80)
	unmatched := func(frameFingerprint, frameFingerprint, *shiftHistory) shiftResult {
		return shiftResult{kind: shiftUnmatched}
	}
	s, err := NewSession(seed, Options{Detect: unmatched})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Accept(taggedFrame(10, 32, 80), 0); err != nil {
		t.Fatal(err)
	}
	if s.Stats().Reference == nil {
		t.Fatal("reference 应为空")
	}
	s.Clear()
	stats := s.Stats()
	want := Stats{Height: 0, Chunks: 0, PendingFrames: 0, PendingBytes: 0, DroppedFrames: 0, ReplayChecks: 0, BackgroundValidPixels: 0, BackgroundBlockedPixels: 0}
	if stats != want {
		t.Fatalf("cleared stats = %+v", stats)
	}
	if _, err := s.Accept(taggedFrame(20, 32, 80), 1); err == nil {
		t.Fatal("clear 后 accept 应报错")
	}
	if _, err := s.Finish(); err == nil {
		t.Fatal("clear 后 finish 应报错")
	}
}

func TestSessionPixelCompositionAndBackground(t *testing.T) {
	width, height := 180, 320
	seed := texturedPage(0, width, height, 16, 164, true, false)
	s, err := NewSession(seed, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Stats().Reference == nil || s.Stats().Reference.image.Rect.Dx() > 960 || s.Stats().Reference.image.Rect.Dy() > 320 {
		t.Fatal("初始 reference 超出界")
	}
	frames := make([]*image.NRGBA, 0, 6)
	for i, offset := range []int{24, 48, 72, 96, 120, 144} {
		frame := texturedPage(offset, width, height, 16, 164, true, false)
		frames = append(frames, frame)
		res, err := s.Accept(frame, int64(100+i))
		if err != nil {
			t.Fatal(err)
		}
		if res.Result.kind != shiftForward || res.Added != 24 {
			t.Fatalf("accept offset=%d: %+v", offset, res)
		}
		if i == 0 && (res.Reference == nil || res.Reference.image.Rect.Dx() > 960 || res.Reference.image.Rect.Dy() > 320) {
			t.Fatal("新增后 reference 超出界")
		}
	}
	out, err := s.Finish()
	if err != nil {
		t.Fatal(err)
	}
	if out.Image.Rect.Dy() != height+144 {
		t.Fatalf("height = %d", out.Image.Rect.Dy())
	}
	last := frames[len(frames)-1]
	for row := 0; row < 24; row++ {
		for x := 20; x < 160; x += 7 {
			si := last.PixOffset(x, height-24+row)
			di := out.Image.PixOffset(x, height+120+row)
			if out.Image.Pix[di] != last.Pix[si] || out.Image.Pix[di+1] != last.Pix[si+1] || out.Image.Pix[di+2] != last.Pix[si+2] {
				t.Fatalf("正文像素不符 doc=%d x=%d", height+120+row, x)
			}
		}
	}
	if out.Background == nil || out.Background.pixels == 0 {
		t.Fatal("固定纹理背景应启用延展")
	}
}
