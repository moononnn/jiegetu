//go:build !windows

package loopback

import "context"

// startCapture 在非 Windows 上没有回环实现，明确拒绝，不做任何替代采集。
func startCapture(_ context.Context, s *Stream) error {
	// 没有采集线程，直接标记收尾，Close 不必等。
	close(s.captureDone)
	return ErrUnsupportedPlatform
}
