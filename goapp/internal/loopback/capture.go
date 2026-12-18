package loopback

import (
	"errors"
	"time"
)

const (
	// pollInterval 是轮询回环包的间隔：每 10ms 看一次，避免事件驱动在系统静音时收不到通知。
	pollInterval = 10 * time.Millisecond
	// maxPacketsPerPoll 限制单次轮询最多拉多少包，防积压把一轮拉成死循环。
	maxPacketsPerPoll = 64
)

// packetSource 抽象“一包一包取数据”的回环源；真实实现在 wasapi_windows.go，
// 测试用合成包替换。所有方法都只在采集线程上调用。
type packetSource interface {
	// nextPacketSize 返回下一包待读帧数，0 表示暂时没有包。
	nextPacketSize() (int, error)
	// packet 取一包；silent 为真时 data 不可用，按设备采样率补静音。
	packet() (data []byte, frames int, silent bool, err error)
	// freePacket 交还已读帧数。
	freePacket(frames int) error
}

// sink 只接收转换好的 s16 数据；实现必须不阻塞采集线程。
type sink interface {
	push(pcm []byte)
}

// drain 把当前能取到的包拉干净。limit 防止某次积压把一轮拉成死循环。
func drain(src packetSource, conv *converter, out sink, limit int) error {
	for i := 0; i < limit; i++ {
		frames, err := src.nextPacketSize()
		if err != nil {
			return err
		}
		if frames <= 0 {
			return nil
		}
		data, frames, silent, err := src.packet()
		if err != nil {
			return err
		}
		if frames > 0 {
			var pcm []byte
			if silent || len(data) == 0 {
				pcm = conv.silence(frames)
			} else {
				pcm, err = conv.convert(data, frames)
				if err != nil {
					return errors.Join(err, src.freePacket(frames))
				}
			}
			out.push(pcm)
		}
		if err := src.freePacket(frames); err != nil {
			return err
		}
	}
	return nil
}

// pump 是采集循环骨架：按 tick 拉包，出错立刻终止流，绝不把错误憋在后台。
// 真实实现用 10ms 定时器；测试直接往 ticks 里塞时间。
func (s *Stream) pump(src packetSource, conv *converter, ticks <-chan time.Time, perTick int) {
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticks:
			if err := drain(src, conv, s, perTick); err != nil {
				s.fail(err)
				return
			}
		}
	}
}
