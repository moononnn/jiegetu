package loopback

import (
	"encoding/binary"
	"errors"
	"math"
	"testing"
	"unsafe"
)

// --- 合成格式与数据 ---

// buildFormat 造一份 WAVEFORMATEX/WAVEFORMATEXTENSIBLE 字节，交给 parseFormat 解。
func buildFormat(tag uint16, rate, channels, bits int, float bool, mask uint32) []byte {
	blockAlign := channels * bits / 8
	buf := make([]byte, waveFormatExSize+extensibleSize)
	binary.LittleEndian.PutUint16(buf[0:], tag)
	binary.LittleEndian.PutUint16(buf[2:], uint16(channels))
	binary.LittleEndian.PutUint32(buf[4:], uint32(rate))
	binary.LittleEndian.PutUint32(buf[8:], uint32(blockAlign*rate))
	binary.LittleEndian.PutUint16(buf[12:], uint16(blockAlign))
	binary.LittleEndian.PutUint16(buf[14:], uint16(bits))
	if tag != tagExtensible {
		return buf[:waveFormatExSize]
	}
	binary.LittleEndian.PutUint16(buf[16:], extensibleSize)
	binary.LittleEndian.PutUint16(buf[18:], uint16(bits))
	binary.LittleEndian.PutUint32(buf[20:], mask)
	sub := subtypePCM
	if float {
		sub = subtypeFloat
	}
	copy(buf[24:], sub[:])
	return buf
}

func parseFormatBytes(t *testing.T, buf []byte) audioFormat {
	t.Helper()
	f, err := parseFormat(unsafe.Pointer(&buf[0]))
	if err != nil {
		t.Fatalf("解析合成格式失败：%v", err)
	}
	return f
}

// defaultFormat 是共享模式最常见的 float32 48kHz 双声道。
func defaultFormat(t *testing.T) audioFormat {
	t.Helper()
	return parseFormatBytes(t, buildFormat(tagExtensible, 48000, 2, 32, true, speakerFL|speakerFR))
}

func mustConverter(t *testing.T, f audioFormat) *converter {
	t.Helper()
	c, err := newConverter(f)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// pcm16 造 frames 帧双声道 s16 数据：左声道 value，右声道 right。
func pcm16(value int16, frames int, right int16) []byte {
	out := make([]byte, frames*BytesPerFrame)
	for i := 0; i < frames; i++ {
		binary.LittleEndian.PutUint16(out[i*BytesPerFrame:], uint16(value))
		binary.LittleEndian.PutUint16(out[i*BytesPerFrame+2:], uint16(right))
	}
	return out
}

// float32PCM 造 48kHz 双声道 float32 数据。
func float32PCM(frames [][2]float32) []byte {
	out := make([]byte, len(frames)*8)
	for i, f := range frames {
		binary.LittleEndian.PutUint32(out[i*8:], math.Float32bits(f[0]))
		binary.LittleEndian.PutUint32(out[i*8+4:], math.Float32bits(f[1]))
	}
	return out
}

// --- 格式校验 ---

func TestParseFormatAcceptsCommonDevices(t *testing.T) {
	cases := []struct {
		name     string
		buf      []byte
		rate     int
		channels int
		float    bool
	}{
		{"float32 48k 立体声", buildFormat(tagExtensible, 48000, 2, 32, true, speakerFL|speakerFR), 48000, 2, true},
		{"float32 44.1k 立体声", buildFormat(tagExtensible, 44100, 2, 32, true, speakerFL|speakerFR), 44100, 2, true},
		{"pcm16 48k 立体声（非扩展）", buildFormat(tagPCM, 48000, 2, 16, false, 0), 48000, 2, false},
		{"float32 48k（非扩展标签）", buildFormat(tagFloat, 48000, 2, 32, true, 0), 48000, 2, true},
		{"pcm24 48k 5.1", buildFormat(tagExtensible, 48000, 6, 24, false, 0x3F), 48000, 6, false},
		{"pcm16 96k 单声道", buildFormat(tagExtensible, 96000, 1, 16, false, speakerFC), 96000, 1, false},
	}
	for _, c := range cases {
		f := parseFormatBytes(t, c.buf)
		if f.rate != c.rate || f.channels != c.channels || f.float != c.float {
			t.Fatalf("%s：解析出 %+v", c.name, f)
		}
		if f.blockAlign != c.channels*f.bits/8 {
			t.Fatalf("%s：blockAlign %d", c.name, f.blockAlign)
		}
	}
}

func TestParseFormatRejectsUnusableFormats(t *testing.T) {
	tooShortExtra := buildFormat(tagExtensible, 48000, 2, 32, true, 3)
	binary.LittleEndian.PutUint16(tooShortExtra[16:], 0)

	badAlign := buildFormat(tagPCM, 48000, 2, 16, false, 0)
	binary.LittleEndian.PutUint16(badAlign[12:], 3)

	badAvg := buildFormat(tagPCM, 48000, 2, 16, false, 0)
	binary.LittleEndian.PutUint32(badAvg[8:], 48000)

	unknownSub := buildFormat(tagExtensible, 48000, 2, 32, true, 3)
	copy(unknownSub[24:], []byte{0x92, 0x00, 0x00, 0x00, 0x00, 0x00, 0x10, 0x00, 0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71})

	cases := map[string][]byte{
		"压缩格式标签":        buildFormat(0x0055, 48000, 2, 16, false, 0),
		"扩展长度不足":        tooShortExtra,
		"未知子格式":         unknownSub,
		"blockAlign 不符": badAlign,
		"平均字节率不符":       badAvg,
		"错误位宽":          buildFormat(tagPCM, 48000, 2, 12, false, 0),
		"浮点位宽错误":        buildFormat(tagFloat, 48000, 2, 16, true, 0),
		"声道数越界":         buildFormat(tagPCM, 48000, 9, 16, false, 0),
		"采样率越界":         buildFormat(tagPCM, 384000, 2, 16, false, 0),
	}
	for name, buf := range cases {
		if _, err := parseFormat(unsafe.Pointer(&buf[0])); !errors.Is(err, ErrUnsupportedFormat) {
			t.Fatalf("%s 应拒绝，得到 %v", name, err)
		}
	}
	if _, err := parseFormat(nil); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("空格式指针应拒绝，得到 %v", err)
	}
}

// --- 转换 ---

func TestConverterPasses48kStereoThrough(t *testing.T) {
	conv := mustConverter(t, parseFormatBytes(t, buildFormat(tagPCM, 48000, 2, 16, false, 0)))
	in := pcm16(1000, 10, -1000)

	first, err := conv.convert(in, 10)
	if err != nil {
		t.Fatal(err)
	}
	first = append([]byte(nil), first...) // convert 复用缓冲，先复制再取第二包
	// 48k 不重采样，只在尾部留一帧做插值历史。
	if len(first) != 9*BytesPerFrame {
		t.Fatalf("首包 %d 字节，应为 %d", len(first), 9*BytesPerFrame)
	}
	second, err := conv.convert(pcm16(2000, 5, -2000), 5)
	if err != nil {
		t.Fatal(err)
	}
	joined := append(append([]byte(nil), first...), second...)
	if want := 14 * BytesPerFrame; len(joined) != want {
		t.Fatalf("两包合计 %d 字节，应为 %d", len(joined), want)
	}
	for i := 0; i < 10; i++ {
		if got := int16(binary.LittleEndian.Uint16(joined[i*BytesPerFrame:])); got != 1000 {
			t.Fatalf("第 %d 帧 %d，应为 1000", i, got)
		}
	}
	for i := 10; i < 14; i++ {
		if got := int16(binary.LittleEndian.Uint16(joined[i*BytesPerFrame:])); got != 2000 {
			t.Fatalf("第 %d 帧 %d，应为 2000", i, got)
		}
	}
}

func TestConverterResamples44100WithoutDrift(t *testing.T) {
	conv := mustConverter(t, parseFormatBytes(t, buildFormat(tagPCM, 44100, 2, 16, false, 0)))
	const packet = 441 // 10ms @ 44.1kHz
	var total int
	for i := 0; i < 100; i++ {
		out, err := conv.convert(pcm16(8000, packet, 8000), packet)
		if err != nil {
			t.Fatal(err)
		}
		total += len(out) / BytesPerFrame
		for j := 0; j < len(out); j += BytesPerFrame {
			if got := int16(binary.LittleEndian.Uint16(out[j:])); got != 8000 {
				t.Fatalf("重采样不该改动平坦信号：%d", got)
			}
		}
	}
	// 1 秒 44.1k 应出 48000 帧，只允许尾部那一帧的历史误差。
	if diff := total - SampleRate; diff < -2 || diff > 2 {
		t.Fatalf("1 秒输出 %d 帧，与 %d 相差 %d", total, SampleRate, diff)
	}
}

func TestConverterSilenceKeepsRate(t *testing.T) {
	conv := mustConverter(t, parseFormatBytes(t, buildFormat(tagPCM, 44100, 2, 16, false, 0)))
	var total int
	for i := 0; i < 100; i++ {
		total += len(conv.silence(441)) / BytesPerFrame
	}
	if diff := total - SampleRate; diff < -2 || diff > 2 {
		t.Fatalf("静音补齐 1 秒出 %d 帧，与 %d 相差 %d", total, SampleRate, diff)
	}
	if got := conv.silence(0); got != nil {
		t.Fatalf("0 帧应返回空")
	}
}

func TestConverterDownmixSurround(t *testing.T) {
	f := parseFormatBytes(t, buildFormat(tagExtensible, 48000, 6, 32, true, 0x3F))
	conv := mustConverter(t, f)

	frame := []float32{0.5, 0.25, 0.25, 1, 0, 0} // FL FR FC LFE BL BR
	data := make([]byte, 2*f.blockAlign)
	for i := 0; i < 2; i++ {
		for ch, v := range frame {
			binary.LittleEndian.PutUint32(data[i*f.blockAlign+ch*4:], math.Float32bits(v))
		}
	}
	out, err := conv.convert(data, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != BytesPerFrame {
		t.Fatalf("2 帧应出 1 帧，实际 %d 字节", len(out))
	}
	wantL := int16(math.Round(float64(0.5+0.7071*0.25) * 32767))
	wantR := int16(math.Round(float64(0.25+0.7071*0.25) * 32767))
	gotL := int16(binary.LittleEndian.Uint16(out[0:2]))
	gotR := int16(binary.LittleEndian.Uint16(out[2:4]))
	if abs16(gotL-wantL) > 2 || abs16(gotR-wantR) > 2 {
		t.Fatalf("5.1 混音得到 %d/%d，应接近 %d/%d", gotL, gotR, wantL, wantR)
	}
}

func TestDownmixFallsBackToFirstTwoChannels(t *testing.T) {
	f := parseFormatBytes(t, buildFormat(tagExtensible, 48000, 6, 16, false, 0))
	left, right := downmix(f)
	if left[0] != 1 || right[0] != 0 || right[1] != 1 || left[1] != 0 {
		t.Fatalf("无掩码时应只认前两路：left=%v right=%v", left[:2], right[:2])
	}
	for ch := 2; ch < 6; ch++ {
		if left[ch] != 0 || right[ch] != 0 {
			t.Fatalf("第 %d 路不该混进立体声", ch)
		}
	}

	mono := parseFormatBytes(t, buildFormat(tagExtensible, 48000, 1, 16, false, speakerFC))
	ml, mr := downmix(mono)
	if ml[0] != 1 || mr[0] != 1 {
		t.Fatalf("单声道应复制到左右：%v/%v", ml, mr)
	}
}

func TestConverterRejectsShortData(t *testing.T) {
	conv := mustConverter(t, defaultFormat(t))
	if _, err := conv.convert(make([]byte, 8), 4); !errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("短数据应明确拒绝，得到 %v", err)
	}
	if out, err := conv.convert(nil, 0); err != nil || len(out) != 0 {
		t.Fatalf("0 帧应返回空：%v/%d", err, len(out))
	}
}

func TestConvertClampsOutOfRange(t *testing.T) {
	conv := mustConverter(t, parseFormatBytes(t, buildFormat(tagFloat, 48000, 2, 32, true, 0)))
	data := float32PCM([][2]float32{{2, -2}, {2, -2}})
	out, err := conv.convert(data, 2)
	if err != nil {
		t.Fatal(err)
	}
	if got := int16(binary.LittleEndian.Uint16(out[0:2])); got != 32767 {
		t.Fatalf("过载应夹到 32767，得到 %d", got)
	}
	if got := int16(binary.LittleEndian.Uint16(out[2:4])); got != -32768 {
		t.Fatalf("过载应夹到 -32768，得到 %d", got)
	}
}

func abs16(v int16) int16 {
	if v < 0 {
		return -v
	}
	return v
}
