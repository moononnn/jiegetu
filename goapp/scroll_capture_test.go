package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestContinuousCaptureHelperMode(t *testing.T) {
	helper, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	roi := image.Rect(-10, -10, 4, 6)
	t.Run("GIF includes pointer effects", func(t *testing.T) {
		t.Setenv("GOAPP_FAKE_SCROLL_MODE", "gif-record-args")
		src, err := openGIFSourceFunc(context.Background(), helper, roi)
		if err != nil {
			t.Fatal(err)
		}
		defer src.Close()
		if _, err := src.Next(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("long screenshot excludes pointer effects", func(t *testing.T) {
		t.Setenv("GOAPP_FAKE_SCROLL_MODE", "scroll-args")
		src, err := OpenScrollSource(context.Background(), helper, roi)
		if err != nil {
			t.Fatal(err)
		}
		defer src.Close()
		if _, err := src.Next(); err != nil {
			t.Fatal(err)
		}
	})
}

// 测试二进制可被 OpenScrollSource 重拉成连续取帧假 helper：多次 N，Q/EOF 退出。
func init() {
	if mode := os.Getenv("GOAPP_FAKE_SCROLL_MODE"); mode != "" {
		os.Exit(runFakeScrollHelper(mode))
	}
}

func runFakeScrollHelper(mode string) int {
	if mode == "gif-record-args" && (len(os.Args) != 6 || os.Args[5] != "--record") {
		_, _ = os.Stderr.WriteString("GIF helper requires --record")
		return 2
	}
	if mode == "scroll-args" && len(os.Args) != 5 {
		_, _ = os.Stderr.WriteString("long screenshot must not use --record")
		return 2
	}
	recv := os.Getenv("GOAPP_FAKE_SCROLL_RECV")
	record := func(b byte) {
		if recv == "" {
			return
		}
		f, err := os.OpenFile(recv, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return
		}
		_, _ = f.Write([]byte{b})
		_ = f.Close()
	}
	w, err1 := strconv.Atoi(os.Args[3])
	h, err2 := strconv.Atoi(os.Args[4])
	if err1 != nil || err2 != nil {
		return 2
	}
	in := bufio.NewReader(os.Stdin)
	seq := uint32(0)
	for {
		b, err := in.ReadByte()
		if err != nil {
			return 0
		}
		record(b)
		if b == 'Q' {
			return 0
		}
		if b != 'N' {
			return 0
		}
		seq++
		flags := uint32(1)
		switch mode {
		case "nofresh-zero":
			seq, flags = 0, 0
		case "nofresh2", "nofresh-extra":
			if seq > 1 {
				flags = 0
				seq = 1
			}
		case "dupe":
			// seq 递增，但像素始终相同。
		case "badseq":
			seq = 1
		case "badflags":
			flags = 2
		case "hang":
			time.Sleep(30 * time.Second)
			return 0
		case "eof":
			return 0
		case "stderr":
			_, _ = os.Stderr.Write([]byte("helper 临时诊断"))
			return 3
		}
		hdr := make([]byte, captureHeaderSize)
		copy(hdr[0:4], captureMagic)
		width := w
		if mode == "badsize" {
			width = w + 1
		}
		binary.LittleEndian.PutUint32(hdr[4:8], uint32(width))
		binary.LittleEndian.PutUint32(hdr[8:12], uint32(h))
		binary.LittleEndian.PutUint32(hdr[12:16], seq)
		binary.LittleEndian.PutUint32(hdr[16:20], flags)
		if mode == "badmagic" {
			copy(hdr[0:4], "XXXX")
		}
		out := append([]byte(nil), hdr...)
		if flags == 1 {
			payload := make([]byte, w*h*4)
			fill := byte(seq)
			if mode == "dupe" {
				fill = 0x5A
			}
			for i := range payload {
				payload[i] = byte((int(fill) + i) & 0xff)
			}
			switch mode {
			case "short":
				out = append(out, payload[:len(payload)/2]...)
				_, _ = os.Stdout.Write(out)
				return 0
			case "extra":
				out = append(out, payload...)
				out = append(out, 0xEE)
			default:
				out = append(out, payload...)
			}
		}
		if mode == "nofresh-extra" && flags == 0 {
			out = append(out, 1)
		}
		if _, err := os.Stdout.Write(out); err != nil {
			return 0
		}
	}
}

func fakeScrollHelper(t *testing.T, mode string) (exe, recv string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	recv = filepath.Join(t.TempDir(), "recv.bin")
	t.Setenv("GOAPP_FAKE_SCROLL_MODE", mode)
	t.Setenv("GOAPP_FAKE_SCROLL_RECV", recv)
	return exe, recv
}

func openScroll(t *testing.T, mode string, roi image.Rectangle) *ScrollSource {
	t.Helper()
	exe, _ := fakeScrollHelper(t, mode)
	src, err := OpenScrollSource(context.Background(), exe, roi)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { src.Close() })
	return src
}

func frameSeq(img *image.NRGBA) byte { return img.Pix[0] }

func TestScrollSourceMultiFrame(t *testing.T) {
	exe, recv := fakeScrollHelper(t, "ok")
	src, err := OpenScrollSource(context.Background(), exe, image.Rect(0, 0, 8, 8))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { src.Close() })
	var got []byte
	for i := 0; i < 3; i++ {
		img, err := src.Next()
		if err != nil {
			t.Fatalf("frame %d: %v", i, err)
		}
		got = append(got, frameSeq(img))
	}
	if len(got) != 3 || got[0] == got[1] || got[1] == got[2] {
		t.Fatalf("帧序列像素 = %v", got)
	}
	if err := src.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(recv)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "NNNQ" {
		t.Fatalf("helper 收到 %q", data)
	}
}

func TestScrollSourceStillDedupe(t *testing.T) {
	src := openScroll(t, "dupe", image.Rect(0, 0, 8, 8))
	if _, err := src.Next(); err != nil {
		t.Fatalf("首帧: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := src.Next(); !errors.Is(err, ErrNoFreshFrame) {
			t.Fatalf("重复帧 %d: %v", i, err)
		}
	}
}

func TestScrollSourceNoFresh(t *testing.T) {
	src := openScroll(t, "nofresh2", image.Rect(0, 0, 8, 8))
	if _, err := src.Next(); err != nil {
		t.Fatalf("首帧: %v", err)
	}
	if _, err := src.Next(); !errors.Is(err, ErrNoFreshFrame) {
		t.Fatalf("无新帧: %v", err)
	}
}

func TestScrollSourceBadFrames(t *testing.T) {
	for _, mode := range []string{"badmagic", "badsize", "badflags", "short", "extra", "eof", "nofresh-zero"} {
		t.Run(mode, func(t *testing.T) {
			src := openScroll(t, mode, image.Rect(0, 0, 8, 8))
			if _, err := src.Next(); err == nil {
				t.Fatal("坏帧应拒绝")
			}
			if _, err := src.Next(); err == nil {
				t.Fatal("fail-closed 后仍应拒绝")
			}
		})
	}
	t.Run("badseq", func(t *testing.T) {
		src := openScroll(t, "badseq", image.Rect(0, 0, 8, 8))
		if _, err := src.Next(); err != nil {
			t.Fatalf("首帧: %v", err)
		}
		if _, err := src.Next(); err == nil {
			t.Fatal("序号未前进应拒绝")
		}
	})
}

func TestScrollSourceRejectsPixelsAfterNoFreshHeader(t *testing.T) {
	s := openScroll(t, "nofresh-extra", image.Rect(0, 0, 8, 8))
	if _, err := s.Next(); err != nil {
		t.Fatal(err)
	}
	if img, err := s.Next(); img != nil || err == nil || errors.Is(err, ErrNoFreshFrame) {
		t.Fatalf("错误回包被当成静止：%v %v", img, err)
	}
}

func TestScrollSourceReadsStderrAfterHelperExit(t *testing.T) {
	s := openScroll(t, "stderr", image.Rect(0, 0, 8, 8))
	if _, err := s.Next(); err == nil || !strings.Contains(err.Error(), "helper 临时诊断") {
		t.Fatalf("没有保留本 helper 的诊断：%v", err)
	}
}

func TestScrollSourceTimeout(t *testing.T) {
	src := openScroll(t, "hang", image.Rect(0, 0, 8, 8))
	src.frameTimeout = 200 * time.Millisecond
	start := time.Now()
	if _, err := src.Next(); err == nil {
		t.Fatal("超时应拒绝")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("超时回收不及时：%v", elapsed)
	}
	if _, err := src.Next(); err == nil {
		t.Fatal("超时后应 fail-closed")
	}
}

func TestScrollSourceCancel(t *testing.T) {
	exe, _ := fakeScrollHelper(t, "hang")
	ctx, cancel := context.WithCancel(context.Background())
	src, err := OpenScrollSource(ctx, exe, image.Rect(0, 0, 8, 8))
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := src.Next(); err == nil {
		t.Fatal("取消后应拒绝")
	}
	if err := src.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestScrollSourceCloseIdempotent(t *testing.T) {
	exe, recv := fakeScrollHelper(t, "ok")
	src, err := OpenScrollSource(context.Background(), exe, image.Rect(0, 0, 8, 8))
	if err != nil {
		t.Fatal(err)
	}
	if err := src.Close(); err != nil {
		t.Fatal(err)
	}
	if err := src.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(recv)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "Q" {
		t.Fatalf("helper 收到 %q", data)
	}
}

func TestScrollSourceBudget(t *testing.T) {
	exe, _ := fakeScrollHelper(t, "ok")
	if _, err := OpenScrollSource(context.Background(), exe, image.Rect(0, 0, 4001, 4001)); err == nil {
		t.Fatal("超 16M 应拒绝")
	}
	src, err := OpenScrollSource(context.Background(), exe, image.Rect(0, 0, 4000, 4000))
	if err != nil {
		t.Fatal(err)
	}
	if err := src.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenScrollSource(context.Background(), "relative.exe", image.Rect(0, 0, 8, 8)); err == nil {
		t.Fatal("相对 helper 应拒绝")
	}
}

func TestScrollSourceConcurrentNext(t *testing.T) {
	src := openScroll(t, "hang", image.Rect(0, 0, 8, 8))
	src.frameTimeout = 5 * time.Second
	var wg sync.WaitGroup
	wg.Add(1)
	var firstErr error
	go func() {
		defer wg.Done()
		_, firstErr = src.Next()
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		src.mu.Lock()
		inFlight := src.inFlight
		src.mu.Unlock()
		if inFlight {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("首个 Next 未进入在飞状态")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := src.Next(); err == nil {
		t.Fatal("并发 Next 应拒绝")
	}
	_ = src.Close()
	wg.Wait()
	if firstErr == nil {
		t.Fatal("首个 Next 应因关闭而失败")
	}
}
