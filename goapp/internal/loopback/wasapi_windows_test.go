//go:build windows

package loopback

import "testing"

// 未持有任何接口时也必须能安全收尾：Open 失败路径、重复 Close 都会走到这里。
func TestWasapiClientReleaseIsIdempotent(t *testing.T) {
	c := &wasapiClient{}
	c.release()
	if !c.released {
		t.Fatalf("release 之后应标记已释放")
	}
	if c.client != nil || c.capture != nil || c.device != nil || c.enumerator != nil {
		t.Fatalf("release 之后不该留着接口指针")
	}
	c.release() // 再来一次也不能崩
}

func TestComCallRejectsNilInterface(t *testing.T) {
	if _, err := comCall(nil, vtIAudioClientStart); err == nil {
		t.Fatalf("空接口指针应明确报错")
	}
}
