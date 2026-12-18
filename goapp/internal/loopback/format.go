package loopback

import (
	"encoding/binary"
	"fmt"
	"math"
	"unsafe"
)

// WAVEFORMATEX 的格式标签：共享模式的默认设备一般给 IEEE float，
// 少数驱动给 16/24/32bit PCM，压缩格式一律不接。
const (
	tagPCM        = 1
	tagFloat      = 3
	tagExtensible = 0xFFFE

	// waveFormatExSize 是 C 里 WAVEFORMATEX 的字节数。Go 结构体会被填充到 20，
	// 取 WAVEFORMATEXTENSIBLE 的扩展字段必须按 18 算，不能用 unsafe.Sizeof。
	waveFormatExSize = 18
	extensibleSize   = 22
)

// KSDATAFORMAT_SUBTYPE_* 的原始字节（GUID 小端布局）。
var (
	subtypePCM   = [16]byte{0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x10, 0x00, 0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}
	subtypeFloat = [16]byte{0x03, 0x00, 0x00, 0x00, 0x00, 0x00, 0x10, 0x00, 0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71}
)

// waveFormatEx 只用来读 WAVEFORMATEX 的前 18 个字节，尾部填充不参与解析。
type waveFormatEx struct {
	tag           uint16
	channels      uint16
	samplesPerSec uint32
	avgBytes      uint32
	blockAlign    uint16
	bitsPerSample uint16
	extraSize     uint16
}

// audioFormat 是校验过的设备混音格式。
type audioFormat struct {
	tag        uint16
	channels   int
	rate       int
	bits       int
	validBits  int
	blockAlign int
	avgBytes   int
	float      bool
	mask       uint32
}

// parseFormat 解析设备给出的 WAVEFORMATEX/WAVEFORMATEXTENSIBLE。
// 认不得的标签、子格式或自相矛盾的长度一律明确拒绝，不做猜测。
func parseFormat(p unsafe.Pointer) (audioFormat, error) {
	if p == nil {
		return audioFormat{}, fmt.Errorf("%w：设备没有给出混音格式", ErrUnsupportedFormat)
	}
	wf := *(*waveFormatEx)(p)
	f := audioFormat{
		tag:        wf.tag,
		channels:   int(wf.channels),
		rate:       int(wf.samplesPerSec),
		bits:       int(wf.bitsPerSample),
		validBits:  int(wf.bitsPerSample),
		blockAlign: int(wf.blockAlign),
		avgBytes:   int(wf.avgBytes),
	}
	switch wf.tag {
	case tagPCM:
	case tagFloat:
		f.float = true
	case tagExtensible:
		if int(wf.extraSize) < extensibleSize {
			return audioFormat{}, fmt.Errorf("%w：扩展格式声明长度 %d 不足 %d", ErrUnsupportedFormat, wf.extraSize, extensibleSize)
		}
		// WAVEFORMATEXTENSIBLE 紧跟 WAVEFORMATEX：有效位宽(2) → 声道掩码(4) → 子格式(16)。
		sub := *(*[16]byte)(unsafe.Add(p, waveFormatExSize+6))
		switch sub {
		case subtypePCM:
		case subtypeFloat:
			f.float = true
		default:
			return audioFormat{}, fmt.Errorf("%w：扩展子格式不是 PCM 或 float", ErrUnsupportedFormat)
		}
		f.validBits = int(*(*uint16)(unsafe.Add(p, waveFormatExSize)))
		f.mask = *(*uint32)(unsafe.Add(p, waveFormatExSize+2))
	default:
		return audioFormat{}, fmt.Errorf("%w：压缩格式标签 0x%04X", ErrUnsupportedFormat, wf.tag)
	}
	if err := f.check(); err != nil {
		return audioFormat{}, err
	}
	return f, nil
}

// check 校验实际格式：只接受能转成 48k 双声道 s16 的线性格式。
func (f audioFormat) check() error {
	if f.channels < 1 || f.channels > 8 {
		return fmt.Errorf("%w：声道数 %d", ErrUnsupportedFormat, f.channels)
	}
	if f.rate < 8000 || f.rate > 192000 {
		return fmt.Errorf("%w：采样率 %d", ErrUnsupportedFormat, f.rate)
	}
	if f.float {
		if f.bits != 32 && f.bits != 64 {
			return fmt.Errorf("%w：浮点位宽 %d", ErrUnsupportedFormat, f.bits)
		}
	} else if f.bits != 16 && f.bits != 24 && f.bits != 32 {
		return fmt.Errorf("%w：位宽 %d", ErrUnsupportedFormat, f.bits)
	}
	if f.validBits <= 0 || f.validBits > f.bits {
		return fmt.Errorf("%w：有效位宽 %d 超出容器 %d", ErrUnsupportedFormat, f.validBits, f.bits)
	}
	if want := f.channels * f.bits / 8; f.blockAlign != want {
		return fmt.Errorf("%w：blockAlign %d 与 %d 声道的 %d 字节不符", ErrUnsupportedFormat, f.blockAlign, f.channels, want)
	}
	if f.avgBytes > 0 {
		want := f.blockAlign * f.rate
		if f.avgBytes < want*95/100 || f.avgBytes > want*105/100 {
			return fmt.Errorf("%w：nAvgBytesPerSec %d 与 %d×%d 对不上", ErrUnsupportedFormat, f.avgBytes, f.blockAlign, f.rate)
		}
	}
	return nil
}

// 扬声器掩码位；WAVEFORMATEXTENSIBLE 的通道顺序就是这些位从小到大的顺序。
const (
	speakerFL  = 0x1
	speakerFR  = 0x2
	speakerFC  = 0x4
	speakerLFE = 0x8
	speakerBL  = 0x10
	speakerBR  = 0x20
	speakerFLC = 0x40
	speakerFRC = 0x80
	speakerBC  = 0x100
	speakerSL  = 0x200
	speakerSR  = 0x400
)

// speakerGains 是每路声道进左右混音的系数：0.7071 是 -3dB，LFE 不进立体声。
var speakerGains = map[uint32][2]float32{
	speakerFL:  {1, 0},
	speakerFR:  {0, 1},
	speakerFC:  {0.7071, 0.7071},
	speakerLFE: {0, 0},
	speakerBL:  {0.7071, 0},
	speakerBR:  {0, 0.7071},
	speakerFLC: {0.7071, 0},
	speakerFRC: {0, 0.7071},
	speakerBC:  {0.5, 0.5},
	speakerSL:  {0.7071, 0},
	speakerSR:  {0, 0.7071},
}

// downmix 给出每个声道进左/右的增益。
func downmix(f audioFormat) ([]float32, []float32) {
	left := make([]float32, f.channels)
	right := make([]float32, f.channels)
	if f.channels == 1 {
		left[0], right[0] = 1, 1
		return left, right
	}
	order := channelOrder(f.mask)
	if len(order) == f.channels && f.mask&(speakerFL|speakerFR) != 0 {
		for i, bit := range order {
			left[i], right[i] = speakerGains[bit][0], speakerGains[bit][1]
		}
		return left, right
	}
	// 掩码缺失或不认识时只认前两路是左右，剩下的不猜位置。
	left[0], right[0] = 1, 0
	right[1] = 1
	return left, right
}

func channelOrder(mask uint32) []uint32 {
	bits := []uint32{speakerFL, speakerFR, speakerFC, speakerLFE, speakerBL, speakerBR, speakerFLC, speakerFRC, speakerBC, speakerSL, speakerSR}
	out := make([]uint32, 0, len(bits))
	for _, bit := range bits {
		if mask&bit != 0 {
			out = append(out, bit)
		}
	}
	return out
}

// converter 把设备格式的原始包转成 48000Hz 双声道 s16 LE。
// 采样率按线性插值换算，小数相位跨包保留，长时间不累积漂移。
//
// convert / silence 返回的是复用缓冲，只在下一次调用前有效；要留住必须自己复制。
type converter struct {
	format audioFormat
	step   float64
	pos    float64
	gain   float32 // 主音量衰减的反补系数：1 为不补
	hist   []float32
	left   []float32
	right  []float32
	out    []byte
}

func newConverter(f audioFormat) (*converter, error) {
	if err := f.check(); err != nil {
		return nil, err
	}
	c := &converter{format: f, step: float64(f.rate) / SampleRate, gain: 1}
	c.left, c.right = downmix(f)
	return c, nil
}

// convert 解一包并转换；数据长度必须够声明的帧数，不够就是驱动在说谎。
func (c *converter) convert(data []byte, frames int) ([]byte, error) {
	if frames <= 0 {
		return c.out[:0], nil
	}
	need := frames * c.format.blockAlign
	if len(data) < need {
		return nil, fmt.Errorf("%w：数据 %d 字节不足 %d 帧所需的 %d 字节", ErrUnsupportedFormat, len(data), frames, need)
	}
	stride := c.format.blockAlign
	for i := 0; i < frames; i++ {
		l, r := c.frame(data[i*stride : i*stride+stride])
		c.hist = append(c.hist, l, r)
	}
	return c.resample(), nil
}

// silence 按设备采样率补一段静音；走同一条重采样路径，帧数与真实包对齐。
func (c *converter) silence(frames int) []byte {
	if frames <= 0 {
		return nil
	}
	for i := 0; i < frames*Channels; i++ {
		c.hist = append(c.hist, 0)
	}
	return c.resample()
}

// frame 把一帧多声道样本混成左右。
func (c *converter) frame(p []byte) (float32, float32) {
	f := c.format
	size := f.bits / 8
	var l, r float32
	for ch := 0; ch < f.channels; ch++ {
		v := decodeSample(p[ch*size:], f)
		l += v * c.left[ch]
		r += v * c.right[ch]
	}
	return l, r
}

// decodeSample 按容器位宽取一个样本，归一到 [-1,1]；PCM 的有效位按高位对齐处理。
func decodeSample(p []byte, f audioFormat) float32 {
	switch {
	case f.float && f.bits == 32:
		return math.Float32frombits(binary.LittleEndian.Uint32(p[:4]))
	case f.float && f.bits == 64:
		return float32(math.Float64frombits(binary.LittleEndian.Uint64(p[:8])))
	case f.bits == 16:
		return float32(int16(binary.LittleEndian.Uint16(p[:2]))) / 32768
	case f.bits == 24:
		v := int32(p[0]) | int32(p[1])<<8 | int32(p[2])<<16
		if v&0x800000 != 0 {
			v |= ^0xFFFFFF
		}
		return float32(v) / 8388608
	case f.bits == 32:
		return float32(int32(binary.LittleEndian.Uint32(p[:4]))) / 2147483648
	}
	return 0
}

// resample 把历史里尚未消费的帧按 48k 吐成 s16，并保留不足一帧的尾巴。
func (c *converter) resample() []byte {
	c.out = c.out[:0]
	total := float64(len(c.hist) / 2)
	for c.pos < total-1 {
		i := int(c.pos)
		frac := float32(c.pos - float64(i))
		l := c.hist[i*2] + (c.hist[i*2+2]-c.hist[i*2])*frac
		r := c.hist[i*2+1] + (c.hist[i*2+3]-c.hist[i*2+1])*frac
		c.out = appendSample(c.out, l*c.gain)
		c.out = appendSample(c.out, r*c.gain)
		c.pos += c.step
	}
	if drop := int(c.pos); drop > 0 {
		kept := copy(c.hist, c.hist[drop*2:])
		c.hist = c.hist[:kept]
		c.pos -= float64(drop)
	}
	return c.out
}

func appendSample(dst []byte, v float32) []byte {
	s := int32(math.Round(float64(v) * 32767))
	if s > 32767 {
		s = 32767
	} else if s < -32768 {
		s = -32768
	}
	return append(dst, byte(s), byte(s>>8))
}
