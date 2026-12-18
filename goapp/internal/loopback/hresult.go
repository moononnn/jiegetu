package loopback

import (
	"errors"
	"fmt"
)

// 对外可见的失败分类：调用方只需要认这几类，其余按错误文本报给用户。
var (
	// ErrNoDefaultEndpoint 表示系统里没有可用的默认播放设备。
	ErrNoDefaultEndpoint = errors.New("loopback: 没有默认播放设备")
	// ErrUnsupportedFormat 表示设备混音格式不在本包能转的范围内。
	ErrUnsupportedFormat = errors.New("loopback: 不支持的音频格式")
	// ErrDeviceInvalidated 表示播放设备被拔掉、禁用或重配。
	ErrDeviceInvalidated = errors.New("loopback: 播放设备已失效")
	// ErrUnsupportedPlatform 表示当前平台没有回环实现。
	ErrUnsupportedPlatform = errors.New("loopback: 仅支持 Windows")
	// ErrClosed 表示流已正常关闭。
	ErrClosed = errors.New("loopback: 流已关闭")
)

// WASAPI 与 Core Audio 里会碰到、且需要区分的 HRESULT。
const (
	hrDeviceInvalidated    = 0x88890004
	hrUnsupportedFormat    = 0x88890008
	hrServiceNotRunning    = 0x88890010
	hrResourcesInvalidated = 0x88890026
	hrNotFound             = 0x80070490
)

// hrError 把 HRESULT 翻成错误：成功码（含 S_FALSE、AUDCLNT_S_*）返回 nil。
func hrError(hr uintptr) error {
	code := uint32(hr)
	if int32(code) >= 0 {
		return nil
	}
	switch code {
	case hrDeviceInvalidated, hrResourcesInvalidated:
		return fmt.Errorf("%w（0x%08X）", ErrDeviceInvalidated, code)
	case hrServiceNotRunning:
		return fmt.Errorf("%w：音频服务未运行（0x%08X）", ErrDeviceInvalidated, code)
	case hrUnsupportedFormat:
		return fmt.Errorf("%w（0x%08X）", ErrUnsupportedFormat, code)
	case hrNotFound:
		return fmt.Errorf("%w（0x%08X）", ErrNoDefaultEndpoint, code)
	}
	return fmt.Errorf("loopback: Windows 音频接口返回 0x%08X", code)
}
