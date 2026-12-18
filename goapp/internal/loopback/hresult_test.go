package loopback

import (
	"errors"
	"strings"
	"testing"
)

func TestHRErrorMapsKnownCodes(t *testing.T) {
	cases := []struct {
		hr   uintptr
		want error
	}{
		{hrDeviceInvalidated, ErrDeviceInvalidated},
		{hrResourcesInvalidated, ErrDeviceInvalidated},
		{hrServiceNotRunning, ErrDeviceInvalidated},
		{hrUnsupportedFormat, ErrUnsupportedFormat},
		{hrNotFound, ErrNoDefaultEndpoint},
	}
	for _, c := range cases {
		err := hrError(c.hr)
		if !errors.Is(err, c.want) {
			t.Fatalf("0x%08X 应归到 %v，得到 %v", c.hr, c.want, err)
		}
		if !strings.Contains(err.Error(), "0x") {
			t.Fatalf("错误文本应带原始码：%v", err)
		}
	}
}

func TestHRErrorPassesSuccessCodes(t *testing.T) {
	// S_OK、S_FALSE、AUDCLNT_S_BUFFER_EMPTY 都不是错误。
	for _, hr := range []uintptr{0, 1, 0x08890001, 0x08890003} {
		if err := hrError(hr); err != nil {
			t.Fatalf("成功码 0x%08X 不该报错：%v", hr, err)
		}
	}
}

func TestHRErrorKeepsUnknownCode(t *testing.T) {
	err := hrError(0x80004005)
	if err == nil || !strings.Contains(err.Error(), "0x80004005") {
		t.Fatalf("未知码应原样报出，得到 %v", err)
	}
	if errors.Is(err, ErrDeviceInvalidated) || errors.Is(err, ErrUnsupportedFormat) {
		t.Fatalf("未知码不该被归成已知分类：%v", err)
	}
}
