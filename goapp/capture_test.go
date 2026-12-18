package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// TestMain 让测试二进制能被 Capture 当假 helper 重新拉起：
// GOAPP_FAKE_HELPER 指定假 helper 的行为，避免测试采真实桌面。
// GOAPP_FAKE_FG=1 时假扮 --fg：前台窗口查询用的 gdi-capture 子命令。
func TestMain(m *testing.M) {
	if mode := os.Getenv("GOAPP_FAKE_HELPER"); mode != "" {
		os.Exit(runFakeHelper(mode))
	}
	if os.Getenv("GOAPP_FAKE_FG") == "1" && len(os.Args) == 2 && os.Args[1] == "--fg" {
		fmt.Println("1234 5678")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fakeHelperPath(t testing.TB) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(exe) {
		t.Fatalf("测试二进制路径不是绝对路径：%s", exe)
	}
	return exe
}

func fakeEnv(t testing.TB, mode string) (exe, recv string) {
	t.Helper()
	exe = fakeHelperPath(t)
	recv = filepath.Join(t.TempDir(), "recv.bin")
	t.Setenv("GOAPP_FAKE_HELPER", mode)
	t.Setenv("GOAPP_FAKE_RECV", recv)
	t.Setenv("GOAPP_FAKE_PIDFILE", filepath.Join(t.TempDir(), "pid.txt"))
	return exe, recv
}

func fakePayload(w, h int) []byte {
	b := make([]byte, w*h*4)
	for i := range b {
		b[i] = byte((i*7 + 13) & 0xff)
	}
	return b
}

func writeAll(w io.Writer, b []byte) error {
	for len(b) > 0 {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

// waitFakeRecv 等假 helper 把读到的命令记进文件。Capture 读完像素就返回，
// helper 之后可能被取消，所以 Q 不保证读到；只等够 n 个 N（每次取帧一个）。
func waitFakeRecv(t testing.TB, path string, n int) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	var got string
	for {
		if b, err := os.ReadFile(path); err == nil {
			got = string(b)
			if strings.Count(got, "N") >= n {
				return got
			}
		}
		if time.Now().After(deadline) {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func runFakeHelper(mode string) int {
	if pf := os.Getenv("GOAPP_FAKE_PIDFILE"); pf != "" {
		_ = os.WriteFile(pf, []byte(strconv.Itoa(os.Getpid())), 0o644)
	}
	recv := os.Getenv("GOAPP_FAKE_RECV")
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
	// Capture 固定传 x y w h --snapshot。
	if len(os.Args) < 5 {
		return 2
	}
	w, err1 := strconv.Atoi(os.Args[3])
	h, err2 := strconv.Atoi(os.Args[4])
	if err1 != nil || err2 != nil || w < 1 || h < 1 {
		return 2
	}
	in := bufio.NewReader(os.Stdin)
	b, err := in.ReadByte()
	if err != nil {
		return 0
	}
	record(b)
	if b != 'N' {
		return 3
	}
	payload := fakePayload(w, h)
	header := func(seq, flags uint32) []byte {
		hdr := make([]byte, captureHeaderSize)
		copy(hdr[0:4], captureMagic)
		binary.LittleEndian.PutUint32(hdr[4:8], uint32(w))
		binary.LittleEndian.PutUint32(hdr[8:12], uint32(h))
		binary.LittleEndian.PutUint32(hdr[12:16], seq)
		binary.LittleEndian.PutUint32(hdr[16:20], flags)
		return hdr
	}
	switch mode {
	case "ok", "extra":
		if err := writeAll(os.Stdout, header(1, 1)); err != nil {
			return 0
		}
		if err := writeAll(os.Stdout, payload); err != nil {
			return 0
		}
		if mode == "extra" {
			_, _ = os.Stdout.Write([]byte{1})
		}
	case "split":
		if err := writeAll(os.Stdout, header(1, 1)); err != nil {
			return 0
		}
		time.Sleep(20 * time.Millisecond)
		if err := writeAll(os.Stdout, payload[:len(payload)/2]); err != nil {
			return 0
		}
		time.Sleep(20 * time.Millisecond)
		if err := writeAll(os.Stdout, payload[len(payload)/2:]); err != nil {
			return 0
		}
	case "nofresh":
		if err := writeAll(os.Stdout, header(1, 0)); err != nil {
			return 0
		}
	case "badmagic":
		hdr := header(1, 1)
		copy(hdr[0:4], "XXXX")
		if err := writeAll(os.Stdout, hdr); err != nil {
			return 0
		}
	case "badsize":
		hdr := header(1, 1)
		binary.LittleEndian.PutUint32(hdr[4:8], uint32(w+1))
		if err := writeAll(os.Stdout, hdr); err != nil {
			return 0
		}
	case "badseq":
		if err := writeAll(os.Stdout, header(0, 1)); err != nil {
			return 0
		}
	case "badflags":
		if err := writeAll(os.Stdout, header(1, 2)); err != nil {
			return 0
		}
	case "short":
		if err := writeAll(os.Stdout, header(1, 1)); err != nil {
			return 0
		}
		_ = writeAll(os.Stdout, payload[:len(payload)/2])
		return 0
	case "badexit":
		if err := writeAll(os.Stdout, header(1, 1)); err != nil {
			return 0
		}
		if err := writeAll(os.Stdout, payload); err != nil {
			return 0
		}
		q, _ := in.ReadByte()
		record(q)
		return 3
	case "ignoreq":
		if err := writeAll(os.Stdout, header(1, 1)); err != nil {
			return 0
		}
		if err := writeAll(os.Stdout, payload); err != nil {
			return 0
		}
		time.Sleep(10 * time.Second)
		return 0
	case "hang":
		time.Sleep(10 * time.Second)
		return 0
	default:
		return 2
	}
	q, err := in.ReadByte()
	if err == nil {
		record(q)
	}
	return 0
}

func TestCaptureOK(t *testing.T) {
	exe, recv := fakeEnv(t, "ok")
	img, err := Capture(context.Background(), exe, image.Rect(10, 20, 13, 22))
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if got := img.Bounds(); got != (image.Rectangle{Min: image.Point{}, Max: image.Point{X: 3, Y: 2}}) {
		t.Fatalf("bounds = %v", got)
	}
	if img.Stride != 12 {
		t.Fatalf("stride = %d，应为 12", img.Stride)
	}
	if string(img.Pix) != string(fakePayload(3, 2)) {
		t.Fatalf("像素内容不符")
	}
	if got := waitFakeRecv(t, recv, 1); !strings.HasPrefix(got, "N") {
		t.Fatalf("helper 收到 %q，应以 N 开头", got)
	}
}

func TestCaptureSplitChunks(t *testing.T) {
	exe, _ := fakeEnv(t, "split")
	img, err := Capture(context.Background(), exe, image.Rect(0, 0, 4, 3))
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if img.Bounds().Dx() != 4 || img.Bounds().Dy() != 3 {
		t.Fatalf("bounds = %v", img.Bounds())
	}
	if string(img.Pix) != string(fakePayload(4, 3)) {
		t.Fatalf("分包像素内容不符")
	}
}

func TestCaptureNoFreshFrame(t *testing.T) {
	exe, _ := fakeEnv(t, "nofresh")
	_, err := Capture(context.Background(), exe, image.Rect(0, 0, 2, 2))
	if !errors.Is(err, ErrNoFreshFrame) {
		t.Fatalf("err = %v，应为 ErrNoFreshFrame", err)
	}
}

func TestCaptureRejectsBadFrames(t *testing.T) {
	cases := []struct {
		mode string
		want string
	}{
		{"badmagic", "帧头标识"},
		{"badsize", "尺寸不符"},
		{"badseq", "序号"},
		{"badflags", "标志"},
		{"short", "像素数据不足"},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			exe, _ := fakeEnv(t, tc.mode)
			_, err := Capture(context.Background(), exe, image.Rect(0, 0, 2, 2))
			if err == nil {
				t.Fatal("应报错")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v，应含 %q", err, tc.want)
			}
		})
	}
}

// 帧头已通过、像素也读齐之后，helper 自己晚点退、退出码不对或者多吐了字节，
// 都不该再把已经完整到手的帧判成失败。
func TestCaptureAcceptsFullFrameDespiteHelperLateExit(t *testing.T) {
	for _, mode := range []string{"badexit", "extra"} {
		t.Run(mode, func(t *testing.T) {
			exe, _ := fakeEnv(t, mode)
			img, err := Capture(context.Background(), exe, image.Rect(0, 0, 2, 2))
			if err != nil {
				t.Fatalf("Capture: %v", err)
			}
			if string(img.Pix) != string(fakePayload(2, 2)) {
				t.Fatalf("像素内容不符")
			}
		})
	}
}

// 像素完整收到后不等 helper 收尾；还在拖的 helper 会被取消并回收。
func TestCaptureReturnsWithoutWaitingHelperExit(t *testing.T) {
	exe, _ := fakeEnv(t, "ignoreq")
	pidFile := os.Getenv("GOAPP_FAKE_PIDFILE")
	start := time.Now()
	img, err := Capture(context.Background(), exe, image.Rect(0, 0, 2, 2))
	if err != nil {
		t.Fatalf("像素完整时不该等 helper 收尾：%v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("还在等 helper 收尾：%v", elapsed)
	}
	if string(img.Pix) != string(fakePayload(2, 2)) {
		t.Fatalf("像素内容不符")
	}
	pid := readPIDFile(t, pidFile)
	deadline := time.Now().Add(2 * time.Second)
	for processExists(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("helper %d 没有被回收", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCaptureTimeoutKillsHelper(t *testing.T) {
	exe, _ := fakeEnv(t, "hang")
	pidFile := os.Getenv("GOAPP_FAKE_PIDFILE")
	start := time.Now()
	_, err := Capture(context.Background(), exe, image.Rect(0, 0, 2, 2), WithTimeout(300*time.Millisecond))
	if err == nil {
		t.Fatal("应报错")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("超时没有及时返回：%v", elapsed)
	}
	pid := readPIDFile(t, pidFile)
	deadline := time.Now().Add(2 * time.Second)
	for processExists(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("超时后子进程 %d 仍在", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCaptureRejectsInvalidROI(t *testing.T) {
	exe, _ := fakeEnv(t, "ok")
	cases := []struct {
		name string
		roi  image.Rectangle
		max  int
		want string
	}{
		{"零宽", image.Rectangle{Min: image.Point{}, Max: image.Point{Y: 10}}, 0, "采集范围无效"},
		{"负宽", image.Rectangle{Min: image.Point{X: 10}, Max: image.Point{X: 0, Y: 10}}, 0, "采集范围无效"},
		{"超像素上限", image.Rect(0, 0, 6001, 6001), 0, "像素上限"},
		{"自定义上限", image.Rect(0, 0, 11, 10), 100, "像素上限"},
		{"坐标越界", image.Rect(-1000001, 0, 1, 1), 0, "边界"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			if tc.max == 0 {
				_, err = Capture(context.Background(), exe, tc.roi)
			} else {
				_, err = Capture(context.Background(), exe, tc.roi, WithMaxPixels(tc.max))
			}
			if err == nil {
				t.Fatal("应报错")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v，应含 %q", err, tc.want)
			}
		})
	}
}

func TestCaptureRejectsBadHelperPath(t *testing.T) {
	if _, err := Capture(context.Background(), "not-abs.exe", image.Rect(0, 0, 2, 2)); err == nil {
		t.Fatal("相对 helper 路径应报错")
	}
	missing := filepath.Join(t.TempDir(), "missing.exe")
	if _, err := Capture(context.Background(), missing, image.Rect(0, 0, 2, 2)); err == nil {
		t.Fatal("不存在的 helper 应报错")
	}
	if _, err := Capture(nil, fakeHelperPath(t), image.Rect(0, 0, 2, 2)); err == nil {
		t.Fatal("nil ctx 应报错")
	}
}

func TestCaptureIntoWritesRowsAtOffset(t *testing.T) {
	exe, recv := fakeEnv(t, "ok")
	dst := image.NewNRGBA(image.Rect(0, 0, 7, 5))
	for i := range dst.Pix {
		dst.Pix[i] = 0xA5
	}
	roi := image.Rect(-4, 1, -1, 3)
	if err := captureInto(context.Background(), exe, roi, dst, 2, 1); err != nil {
		t.Fatalf("captureInto: %v", err)
	}
	want := fakePayload(3, 2)
	for row := 0; row < 2; row++ {
		for col := 0; col < 3; col++ {
			d := dst.PixOffset(2+col, 1+row)
			s := (row*3 + col) * 4
			if string(dst.Pix[d:d+4]) != string(want[s:s+4]) {
				t.Fatalf("像素 (%d,%d) = %v，应为 %v", col, row, dst.Pix[d:d+4], want[s:s+4])
			}
		}
	}
	if dst.Pix[dst.PixOffset(0, 0)] != 0xA5 || dst.Pix[dst.PixOffset(6, 4)] != 0xA5 {
		t.Fatal("画布目标区域外被改写")
	}
	if got := waitFakeRecv(t, recv, 1); !strings.HasPrefix(got, "N") {
		t.Fatalf("helper 调用=%q", got)
	}
}

func TestCaptureIntoShortReadAndNoFreshFrame(t *testing.T) {
	t.Run("短读", func(t *testing.T) {
		exe, _ := fakeEnv(t, "short")
		dst := image.NewNRGBA(image.Rect(0, 0, 4, 3))
		err := captureInto(context.Background(), exe, image.Rect(0, 0, 4, 3), dst, 0, 0)
		if err == nil || !strings.Contains(err.Error(), "像素数据不足") {
			t.Fatalf("err = %v，应报像素数据不足", err)
		}
	})
	t.Run("无新帧", func(t *testing.T) {
		exe, _ := fakeEnv(t, "nofresh")
		dst := image.NewNRGBA(image.Rect(0, 0, 4, 3))
		err := captureInto(context.Background(), exe, image.Rect(0, 0, 4, 3), dst, 0, 0)
		if !errors.Is(err, ErrNoFreshFrame) {
			t.Fatalf("err = %v，应为 ErrNoFreshFrame", err)
		}
		for _, b := range dst.Pix {
			if b != 0 {
				t.Fatal("无新帧不应改写目标画布")
			}
		}
	})
}

func TestCaptureIntoRejectsInvalidTarget(t *testing.T) {
	exe, recv := fakeEnv(t, "ok")
	roi := image.Rect(0, 0, 3, 2)
	dst := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	cases := []struct {
		name      string
		ctx       context.Context
		target    *image.NRGBA
		dx, dy    int
		wantError string
	}{
		{"nil ctx", nil, dst, 0, 0, "上下文"},
		{"nil 画布", context.Background(), nil, 0, 0, "画布为空"},
		{"非零原点", context.Background(), image.NewNRGBA(image.Rect(1, 1, 5, 5)), 0, 0, "原点"},
		{"负偏移", context.Background(), dst, -1, 0, "超出画布"},
		{"右侧越界", context.Background(), dst, 2, 0, "超出画布"},
		{"下方越界", context.Background(), dst, 0, 3, "超出画布"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := captureInto(tc.ctx, exe, roi, tc.target, tc.dx, tc.dy)
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("err = %v，应含 %q", err, tc.wantError)
			}
		})
	}
	if _, err := os.Stat(recv); !os.IsNotExist(err) {
		t.Fatalf("非法目标不应拉起 helper，recv err=%v", err)
	}
}

func TestParseROI(t *testing.T) {
	roi, err := parseROI("10,20,30,40")
	if err != nil {
		t.Fatal(err)
	}
	if roi != image.Rect(10, 20, 40, 60) {
		t.Fatalf("roi = %v", roi)
	}
	if _, err := parseROI("1,2,3"); err == nil {
		t.Fatal("缺项应报错")
	}
	if _, err := parseROI("1,2,x,4"); err == nil {
		t.Fatal("非整数应报错")
	}
	if _, err := parseROI("10,20,-5,40"); err == nil {
		t.Fatal("负宽应报错")
	}
}

func TestCaptureModesRequireExplicitScope(t *testing.T) {
	helper := fakeHelperPath(t)
	for _, tc := range []struct {
		name, helper, roi             string
		desktop, wantROI, wantDesktop bool
	}{
		{"默认合成图", "", "", false, false, false},
		{"只给helper不采屏", helper, "", false, false, false},
		{"全桌面缺helper", "", "", true, false, false},
		{"拒绝混用", helper, "1,2,3,4", true, false, false},
		{"同屏物理选区", helper, "-50,20,30,10", false, true, false},
		{"显式全桌面", helper, "", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := app{}
			a.configureCapture(tc.helper, tc.roi, tc.desktop)
			if a.desktop != tc.wantDesktop || a.hasROI != tc.wantROI {
				t.Fatalf("desktop=%t ROI=%t：%s", a.desktop, a.hasROI, a.status)
			}
		})
	}
}

func readPIDFile(t *testing.T, path string) int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func processExists(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	_ = windows.CloseHandle(h)
	return true
}
