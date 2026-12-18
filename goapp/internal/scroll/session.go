package scroll

import (
	"errors"
	"image"
	"math"
	"sort"
)

// 长截图手动会话：直迁 core/scroll-session.mjs 的 createScrollSession 行为。
// 复用 fingerprint/detectShift/exposedRows/composeRows/renderPreview/background。

const (
	defaultMaxFrames     = 24
	defaultMaxBytes      = 16_777_216
	defaultMaxAgeMs      = 2500
	backgroundPixelLimit = 1_000_000
	maxSessionChunks     = 1000
)

// Matcher 是包内可注入的位移匹配器；默认 detectShift。
type Matcher func(a, b frameFingerprint, history *shiftHistory) shiftResult

type Options struct {
	MaxFrames      int
	MaxBytes       int
	MaxAgeMs       int64
	MaxHeight      int
	PreservePixels bool
	Detect         Matcher
}

type sessionReference struct {
	image *image.NRGBA
}

type sessionChunk struct {
	frame       *image.NRGBA
	height      int
	docTop      int
	seed        bool
	mask        []byte
	sourceStart int
}

type motionEntry struct {
	frame  *frameFingerprint
	height int
}

type pendingItem struct {
	image    *image.NRGBA
	frame    *frameFingerprint
	atMs     int64
	bytes    int
	position int
	hasPos   bool
	order    int
	id       int
}

type viewportSnapshot struct {
	top     int
	height  int
	matched bool
}

type AcceptResult struct {
	Result          shiftResult
	Height          int
	Chunks          int
	Added           int
	RecoveredFrames int
	PendingFrames   int
	PendingBytes    int
	DroppedFrames   int
	Limit           bool
	Reference       *sessionReference
	Preview         *image.NRGBA
	Viewport        viewportSnapshot
}

type Stats struct {
	Height                  int
	Chunks                  int
	PendingFrames           int
	PendingBytes            int
	DroppedFrames           int
	ReplayChecks            int
	BackgroundValidPixels   int
	BackgroundBlockedPixels int
	Preview                 *image.NRGBA
	Viewport                *viewportSnapshot
	Reference               *sessionReference
}

type FinishOutput struct {
	Image              *image.NRGBA
	BackgroundEvidence backgroundSummary
	Background         *backgroundExtendResult
}

// Session 保存一次手动长截图会话的可信状态。
type Session struct {
	seed            *image.NRGBA
	seedWidth       int
	seedHeight      int
	chunks          []sessionChunk
	docOffset       int
	minOffset       int
	maxOffset       int
	frontierOffset  int
	frontier        *frameFingerprint
	height          int
	viewportMatched bool

	motionHistory   []motionEntry
	pending         []pendingItem
	pendingBytes    int
	pendingSequence int
	droppedFrames   int
	replayChecks    int

	seedReference *sessionReference
	lastReference *sessionReference

	background *backgroundModel
	lastRaw    *image.NRGBA
	topGuard   int

	maxFrames      int
	maxBytes       int
	maxAgeMs       int64
	maxHeight      int
	preservePixels bool
	detect         Matcher

	cleared bool
}

// NewSession 复制 seed 并建立会话；seed 之后的所有权归会话。
func NewSession(seed *image.NRGBA, opts Options) (*Session, error) {
	if seed == nil || seed.Rect.Empty() {
		return nil, errors.New("无效滚动会话种子")
	}
	w, h := seed.Rect.Dx(), seed.Rect.Dy()
	if w < 16 || h < 48 {
		return nil, errors.New("选区至少需要 16 × 48 像素")
	}
	if h > maxLongHeight || w > maxFramePixels/h {
		return nil, errors.New("长图已达到尺寸上限")
	}
	if !completeRows(seed, w, h) {
		return nil, errors.New("滚动会话种子像素不完整")
	}
	maxFrames := opts.MaxFrames
	if maxFrames == 0 {
		maxFrames = defaultMaxFrames
	}
	maxBytes := opts.MaxBytes
	if maxBytes == 0 {
		maxBytes = defaultMaxBytes
	}
	maxAgeMs := opts.MaxAgeMs
	if maxAgeMs == 0 {
		maxAgeMs = defaultMaxAgeMs
	}
	maxHeight := opts.MaxHeight
	if maxHeight == 0 {
		maxHeight = maxLongHeight
	}
	if maxFrames < 0 || maxBytes < 0 || maxAgeMs < 0 {
		return nil, errors.New("无效滚动会话选项")
	}
	if maxHeight < seed.Rect.Dy() || maxHeight > maxLongHeight {
		return nil, errors.New("无效滚动会话选项")
	}
	detect := opts.Detect
	if detect == nil {
		detect = detectShift
	}
	seedCopy := copyFrame(seed)
	s := &Session{
		seed: seedCopy, seedWidth: seed.Rect.Dx(), seedHeight: seed.Rect.Dy(),
		chunks:         []sessionChunk{{frame: seedCopy, height: seed.Rect.Dy(), docTop: 0, seed: true}},
		frontierOffset: 0, height: seed.Rect.Dy(), maxFrames: maxFrames, maxBytes: maxBytes,
		maxAgeMs: maxAgeMs, maxHeight: maxHeight, preservePixels: opts.PreservePixels, detect: detect,
		topGuard: 2,
	}
	fp, err := fingerprint(seedCopy)
	if err != nil {
		return nil, err
	}
	s.frontier = &fp
	s.motionHistory = []motionEntry{{frame: s.frontier, height: s.height}}
	s.seedReference = makeReference(seedCopy)
	s.lastReference = s.seedReference
	if !opts.PreservePixels && s.seedWidth*s.seedHeight <= backgroundPixelLimit {
		model, err := createBackgroundModel(s.seedWidth, s.seedHeight)
		if err != nil {
			return nil, err
		}
		s.background = model
		s.lastRaw = copyFrame(seedCopy)
	}
	return s, nil
}

func (s *Session) assertActive() error {
	if s.cleared {
		return errors.New("滚动会话已清除")
	}
	return nil
}

func copyFrame(src *image.NRGBA) *image.NRGBA {
	if src == nil {
		return nil
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		from := src.PixOffset(src.Rect.Min.X, src.Rect.Min.Y+y)
		to := y * dst.Stride
		copy(dst.Pix[to:to+w*4], src.Pix[from:from+w*4])
	}
	return dst
}

func makeReference(frame *image.NRGBA) *sessionReference {
	w, h := frame.Rect.Dx(), frame.Rect.Dy()
	sourceHeight := min(max(320, (w+2)/3), h)
	scale := math.Min(1, math.Min(960/float64(w), 320/float64(sourceHeight)))
	outW := max(1, int(math.Floor(float64(w)*scale)))
	outH := max(1, int(math.Floor(float64(sourceHeight)*scale)))
	top := h - sourceHeight
	out := image.NewNRGBA(image.Rect(0, 0, outW, outH))
	for y := 0; y < outH; y++ {
		sourceY := top + min(sourceHeight-1, int(math.Floor(float64(y*sourceHeight)/float64(outH))))
		for x := 0; x < outW; x++ {
			sourceX := min(w-1, int(math.Floor(float64(x*w)/float64(outW))))
			from := frame.PixOffset(frame.Rect.Min.X+sourceX, frame.Rect.Min.Y+sourceY)
			to := out.PixOffset(x, y)
			copy(out.Pix[to:to+4], frame.Pix[from:from+4])
		}
	}
	return &sessionReference{image: out}
}

func copyReference(ref *sessionReference) *sessionReference {
	if ref == nil {
		return nil
	}
	return &sessionReference{image: copyFrame(ref.image)}
}

func (s *Session) historyFor(exclude *frameFingerprint) *shiftHistory {
	for i := len(s.motionHistory) - 1; i >= 0; i-- {
		entry := s.motionHistory[i]
		if entry.height != s.height && entry.frame != exclude {
			return &shiftHistory{previous: entry.frame, shift: entry.height - s.height, hasShift: true}
		}
	}
	return nil
}

func (s *Session) rememberMotion(frame *frameFingerprint, result shiftResult, baseHeight int) (added bool, position int, hasPos bool) {
	if !(result.foreground || result.kind == shiftForward || result.kind == shiftReverse) || result.shift == 0 {
		return false, 0, false
	}
	position = baseHeight + result.shift
	for i := range s.motionHistory {
		if s.motionHistory[i].frame == frame {
			s.motionHistory[i].height = position
			return false, position, true
		}
	}
	if len(s.motionHistory) > 0 && s.motionHistory[len(s.motionHistory)-1].height == position {
		return false, position, true
	}
	s.motionHistory = append(s.motionHistory, motionEntry{frame: frame, height: position})
	if len(s.motionHistory) > 2 {
		s.motionHistory = s.motionHistory[1:]
	}
	return true, position, true
}

func (s *Session) noteTopGuard(result shiftResult) {
	if result.fixedTop && result.headerRows >= 0 {
		s.topGuard = max(s.topGuard, min(s.seedHeight-4, result.headerRows))
	}
}

func (s *Session) byCaptureTime(a, b pendingItem) bool {
	if a.atMs != b.atMs {
		return a.atMs < b.atMs
	}
	return a.order < b.order
}

func (s *Session) removePending(id int, dropped bool) {
	for i := range s.pending {
		if s.pending[i].id != id {
			continue
		}
		bytes := s.pending[i].bytes
		s.pending = append(s.pending[:i], s.pending[i+1:]...)
		s.pendingBytes -= bytes
		if dropped {
			s.droppedFrames++
		}
		return
	}
}

func (s *Session) clearPending() {
	s.droppedFrames += len(s.pending)
	s.pending = nil
	s.pendingBytes = 0
}

func (s *Session) pruneExpired(atMs int64) {
	for _, item := range append([]pendingItem(nil), s.pending...) {
		if atMs > item.atMs && uint64(atMs)-uint64(item.atMs) > uint64(s.maxAgeMs) {
			s.removePending(item.id, true)
		}
	}
}

func (s *Session) cachePending(image *image.NRGBA, frame *frameFingerprint, atMs int64, position int, hasPos bool) (pendingItem, bool) {
	bytes := len(image.Pix)
	if bytes > s.maxBytes || s.maxFrames == 0 {
		s.droppedFrames++
		return pendingItem{}, false
	}
	for len(s.pending) >= s.maxFrames || s.pendingBytes+bytes > s.maxBytes {
		s.removePending(s.pending[0].id, true)
	}
	item := pendingItem{
		image: copyFrame(image), frame: frame, atMs: atMs, bytes: bytes,
		position: position, hasPos: hasPos, order: s.pendingSequence, id: s.pendingSequence,
	}
	s.pendingSequence++
	s.pending = append(s.pending, item)
	sort.SliceStable(s.pending, func(i, j int) bool { return s.byCaptureTime(s.pending[i], s.pending[j]) })
	s.pendingBytes += bytes
	return item, true
}

func (s *Session) canAppend(frame *image.NRGBA, shift int) (bool, bool) {
	if frame == nil || frame.Rect.Dx() != s.seedWidth || frame.Rect.Dy() != s.seedHeight ||
		shift == 0 || abs(shift) >= frame.Rect.Dy() {
		return false, false
	}
	next := s.frontierOffset + shift
	top := min(s.minOffset, next)
	bottom := max(s.maxOffset, next)
	nextHeight := s.seedHeight + (bottom - top)
	if nextHeight > s.maxHeight || nextHeight*frame.Rect.Dx() > maxLongPixels || len(s.chunks) >= maxSessionChunks {
		return false, true
	}
	return true, false
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (s *Session) append(frame *image.NRGBA, fp *frameFingerprint, shift int) (int, error) {
	next := s.frontierOffset + shift
	down := next - s.maxOffset
	up := s.minOffset - next
	amount := max(down, up)
	if amount <= 0 {
		s.docOffset = next
		s.frontier = fp
		s.frontierOffset = next
		return 0, nil
	}
	if amount >= frame.Rect.Dy() {
		s.docOffset = next
		return 0, nil
	}
	part, err := exposedRows(frame, amount)
	if err != nil {
		return 0, err
	}
	chunk := sessionChunk{frame: part, height: amount}
	if s.background != nil && s.lastRaw != nil {
		start := 0
		if down > 0 {
			start = frame.Rect.Dy() - amount
		}
		mask, err := observeBackground(s.background, s.lastRaw, frame, &backgroundBand{start: start, rows: amount}, nil)
		if err != nil {
			return 0, err
		}
		if mask != nil {
			chunk.mask = mask
			chunk.sourceStart = start
		}
		if s.lastRaw.Rect.Dx() == frame.Rect.Dx() && s.lastRaw.Rect.Dy() == frame.Rect.Dy() {
			copy(s.lastRaw.Pix, frame.Pix)
		} else {
			s.lastRaw = copyFrame(frame)
		}
	}
	if down > 0 {
		chunk.docTop = s.height
		s.chunks = append(s.chunks, chunk)
		s.maxOffset = next
	} else {
		chunk.docTop = 0
		s.chunks = append([]sessionChunk{chunk}, s.chunks...)
		s.minOffset = next
	}
	s.docOffset = next
	s.frontier = fp
	s.frontierOffset = next
	s.height += amount
	s.lastReference = makeReference(frame)
	return amount, nil
}

func (s *Session) previewField() *image.NRGBA {
	if s.seed == nil || len(s.chunks) == 0 {
		return nil
	}
	parts := make([]*image.NRGBA, 0, len(s.chunks))
	for _, chunk := range s.chunks {
		parts = append(parts, chunk.frame)
	}
	preview, _ := renderPreview(s.seedWidth, parts)
	return preview
}

func (s *Session) viewportSnapshot(matched bool) viewportSnapshot {
	return viewportSnapshot{top: max(0, s.docOffset-s.minOffset), height: s.seedHeight, matched: matched}
}

func (s *Session) snapshot(result shiftResult, added, recovered int, limit, includeReference bool) AcceptResult {
	res := AcceptResult{
		Result: result, Height: s.height, Chunks: len(s.chunks), Added: added,
		RecoveredFrames: recovered, PendingFrames: len(s.pending), PendingBytes: s.pendingBytes,
		DroppedFrames: s.droppedFrames, Limit: limit, Viewport: s.viewportSnapshot(s.viewportMatched),
	}
	if includeReference {
		res.Reference = copyReference(s.lastReference)
	}
	if added > 0 || includeReference {
		res.Preview = s.previewField()
	}
	return res
}

// Accept 处理一帧采集；atMs 为毫秒时间戳。
func (s *Session) Accept(frame *image.NRGBA, atMs int64) (AcceptResult, error) {
	if err := s.assertActive(); err != nil {
		return AcceptResult{}, err
	}
	s.viewportMatched = false
	s.pruneExpired(atMs)
	current, err := fingerprint(frame)
	if err != nil {
		return AcceptResult{}, err
	}
	currentPtr := &current
	initial := s.detect(*s.frontier, current, s.historyFor(nil))
	if initial.kind == shiftStill {
		s.docOffset = s.frontierOffset
	}
	s.noteTopGuard(initial)
	motionAdded, motionPos, motionHasPos := s.rememberMotion(currentPtr, initial, s.height)

	if initial.kind == shiftForward || initial.kind == shiftReverse {
		ok, limit := s.canAppend(frame, initial.shift)
		if !ok {
			return s.snapshot(initial, 0, 0, limit, false), nil
		}
		added, err := s.append(frame, currentPtr, initial.shift)
		if err != nil {
			return AcceptResult{}, err
		}
		s.clearPending()
		s.viewportMatched = true
		return s.snapshot(initial, added, 0, false, true), nil
	}

	cacheableInitially := initial.kind == shiftFixed || initial.kind == shiftAmbiguous || initial.kind == shiftUnmatched
	var latestItem pendingItem
	hasLatest, latestID := false, 0
	if cacheableInitially {
		if item, ok := s.cachePending(frame, currentPtr, atMs, motionPos, motionHasPos); ok {
			latestItem, hasLatest, latestID = item, true, item.id
		}
	}
	oldPending := make([]pendingItem, 0, len(s.pending))
	for i := range s.pending {
		if s.pending[i].id != latestID {
			oldPending = append(oldPending, s.pending[i])
		}
	}
	var replayOrder []pendingItem
	if motionAdded {
		sort.SliceStable(oldPending, func(i, j int) bool {
			di, dj := math.Inf(1), math.Inf(1)
			if oldPending[i].hasPos {
				di = math.Abs(float64(oldPending[i].position - s.height))
			}
			if oldPending[j].hasPos {
				dj = math.Abs(float64(oldPending[j].position - s.height))
			}
			if di != dj {
				return di < dj
			}
			return s.byCaptureTime(oldPending[i], oldPending[j])
		})
		if len(oldPending) > 4 {
			oldPending = oldPending[:4]
		}
		replayOrder = append([]pendingItem(nil), oldPending...)
		sort.SliceStable(replayOrder, func(i, j int) bool { return s.byCaptureTime(replayOrder[i], replayOrder[j]) })
	}
	selected := map[int]bool{}
	for _, item := range replayOrder {
		selected[item.id] = true
	}
	retained := make([]pendingItem, 0, len(oldPending))
	for i := range oldPending {
		if !selected[oldPending[i].id] {
			retained = append(retained, oldPending[i])
		}
	}
	if hasLatest {
		retained = append(retained, latestItem)
	}
	added, recoveredFrames, limit, frontierAdvanced := 0, 0, false, false
	for i := range replayOrder {
		s.replayChecks++
		item := replayOrder[i]
		replay := s.detect(*s.frontier, *item.frame, s.historyFor(nil))
		if replay.kind == shiftForward || replay.kind == shiftReverse {
			ok, limited := s.canAppend(item.image, replay.shift)
			gained := 0
			if ok {
				gained, err = s.append(item.image, item.frame, replay.shift)
				if err != nil {
					return AcceptResult{}, err
				}
			}
			if gained > 0 {
				added += gained
				recoveredFrames++
				frontierAdvanced = true
				continue
			}
			if !ok {
				limit = limit || limited
			}
			s.droppedFrames++
			continue
		}
		if replay.kind == shiftFixed || replay.kind == shiftAmbiguous || replay.kind == shiftUnmatched {
			retained = append(retained, item)
		} else {
			s.droppedFrames++
		}
	}
	s.pending = retained
	sort.SliceStable(s.pending, func(i, j int) bool { return s.byCaptureTime(s.pending[i], s.pending[j]) })
	s.pendingBytes = 0
	for _, item := range s.pending {
		s.pendingBytes += item.bytes
	}
	result := initial
	if frontierAdvanced {
		result = s.detect(*s.frontier, current, s.historyFor(currentPtr))
	}
	s.noteTopGuard(result)
	finalAdded, finalPos, finalHasPos := s.rememberMotion(currentPtr, result, s.height)
	if hasLatest && finalHasPos {
		for i := range s.pending {
			if s.pending[i].id == latestID {
				s.pending[i].position = finalPos
				s.pending[i].hasPos = true
			}
		}
	}
	_ = finalAdded
	if result.kind == shiftForward || result.kind == shiftReverse {
		ok, limited := s.canAppend(frame, result.shift)
		gained := 0
		if ok {
			gained, err = s.append(frame, currentPtr, result.shift)
			if err != nil {
				return AcceptResult{}, err
			}
		}
		if gained > 0 {
			added += gained
			if hasLatest {
				s.removePending(latestID, false)
			}
			s.clearPending()
		} else {
			if !ok {
				limit = limit || limited
			}
			if hasLatest {
				s.removePending(latestID, true)
			}
		}
	} else if hasLatest && !(result.kind == shiftFixed || result.kind == shiftAmbiguous || result.kind == shiftUnmatched) {
		s.removePending(latestID, true)
	} else if !hasLatest && !cacheableInitially && (result.kind == shiftFixed || result.kind == shiftAmbiguous || result.kind == shiftUnmatched) {
		s.cachePending(frame, currentPtr, atMs, finalPos, finalHasPos)
	}
	return s.snapshot(result, added, recoveredFrames, limit, added > 0), nil
}

// Finish 使用 seed 之后的背景延展并返回可信长图。
func (s *Session) Finish() (FinishOutput, error) {
	if err := s.assertActive(); err != nil {
		return FinishOutput{}, err
	}
	seedIndex := 0
	for i, chunk := range s.chunks {
		if chunk.seed {
			seedIndex = i
			break
		}
	}
	list := s.chunks
	if seedIndex > 0 {
		list = s.chunks[seedIndex:]
	}
	bgChunks := make([]backgroundChunk, 0, len(list))
	for _, chunk := range list {
		bgChunks = append(bgChunks, backgroundChunk{height: chunk.height, frame: chunk.frame, mask: chunk.mask, sourceStart: chunk.sourceStart})
	}
	extended := extendBackground(bgChunks, s.background, s.seedHeight, s.topGuard, nil)
	parts := make([]*image.NRGBA, 0, len(s.chunks))
	for _, chunk := range s.chunks {
		parts = append(parts, chunk.frame)
	}
	output, err := composeRows(parts, s.seedWidth)
	if err != nil {
		return FinishOutput{}, err
	}
	fout := FinishOutput{Image: output, BackgroundEvidence: summarizeBackground(s.background)}
	if extended.active {
		fout.Background = &extended
	}
	return fout, nil
}

// Clear 释放会话可见状态；之后 Accept/Finish 报错。
func (s *Session) Clear() {
	if s.cleared {
		return
	}
	s.chunks = nil
	s.frontier = nil
	s.motionHistory = nil
	s.pending = nil
	s.pendingBytes = 0
	s.droppedFrames = 0
	s.replayChecks = 0
	s.pendingSequence = 0
	s.seedReference = nil
	s.lastReference = nil
	s.background = nil
	s.lastRaw = nil
	s.seed = nil
	s.height = 0
	s.docOffset, s.minOffset, s.maxOffset = 0, 0, 0
	s.cleared = true
}

// Stats 返回只读统计。
func (s *Session) Stats() Stats {
	stats := Stats{
		Height: s.height, Chunks: len(s.chunks), PendingFrames: len(s.pending),
		PendingBytes: s.pendingBytes, DroppedFrames: s.droppedFrames, ReplayChecks: s.replayChecks,
	}
	if s.background != nil {
		stats.BackgroundValidPixels = s.background.validCount
		stats.BackgroundBlockedPixels = s.background.blockedCount
	}
	stats.Preview = s.previewField()
	if s.seed != nil {
		stats.Viewport = func() *viewportSnapshot { v := s.viewportSnapshot(s.viewportMatched); return &v }()
	}
	if s.seedReference != nil {
		stats.Reference = copyReference(s.seedReference)
	}
	return stats
}
