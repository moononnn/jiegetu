//go:build windows

package loopback

import (
	"context"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// WASAPI / COM 常量。
const (
	coinitMultithreaded = 0x0
	clsctxInprocServer  = 0x1
	clsctxAll           = 0x17

	shareModeShared     = 0
	streamFlagsLoopback = 0x00020000 // AUDCLNT_STREAMFLAGS_LOOPBACK
	bufferFlagsSilent   = 0x2        // AUDCLNT_BUFFERFLAGS_SILENT

	renderDataFlow = 0 // EDataFlow.eRender：只取默认播放设备
	roleConsole    = 0 // ERole.eConsole

	bufferDuration100ns = 100 * 10000 // 100ms，按 100ns 计
)

// COM 虚表槽位。x64 下 stdcall 与调用约定一致，参数照样从 this 开始排。
const (
	vtIUnknownRelease = 2

	vtIMMDeviceEnumeratorGetDefault = 4 // IMMDeviceEnumerator::GetDefaultAudioEndpoint
	vtIMMDeviceActivate             = 3 // IMMDevice::Activate

	vtIAudioClientInitialize   = 3
	vtIAudioClientGetMixFormat = 8
	vtIAudioClientStart        = 10
	vtIAudioClientStop         = 11
	vtIAudioClientGetService   = 14

	vtIAudioCaptureGetBuffer      = 3
	vtIAudioCaptureReleaseBuffer  = 4
	vtIAudioCaptureNextPacketSize = 5
)

var (
	ole32 = windows.NewLazySystemDLL("ole32.dll")

	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree    = ole32.NewProc("CoTaskMemFree")

	clsidMMDeviceEnumerator = windows.GUID{
		Data1: 0xBCDE0395, Data2: 0xE52F, Data3: 0x467C,
		Data4: [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E},
	}
	iidIMMDeviceEnumerator = windows.GUID{
		Data1: 0xA95664D2, Data2: 0x9614, Data3: 0x4F35,
		Data4: [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6},
	}
	iidIAudioClient = windows.GUID{
		Data1: 0x1CB9AD4C, Data2: 0xDBFA, Data3: 0x4C32,
		Data4: [8]byte{0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2},
	}
	iidIAudioCaptureClient = windows.GUID{
		Data1: 0xC8ADBD64, Data2: 0xE71E, Data3: 0x48A0,
		Data4: [8]byte{0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17},
	}
	iidIAudioEndpointVolume = windows.GUID{
		Data1: 0x5CDF2C82, Data2: 0x841E, Data3: 0x4546,
		Data4: [8]byte{0x97, 0x22, 0x0C, 0xF7, 0x40, 0x78, 0x22, 0x9A},
	}
)

// IAudioEndpointVolume::GetMasterVolumeLevelScalar 的虚表槽。
const vtIAudioEndpointVolumeGetMasterVolumeLevelScalar = 9

// endpointMasterVolume 读默认播放设备的主音量标度（0~1）。读不到就 false。
// WASAPI 回环抓到的电平会跟着系统主音量一起衰减（旧版走 Chromium 回环没有这层），
// 所以拿它做反向补偿。
func endpointMasterVolume(device unsafe.Pointer) (float64, bool) {
	var vol unsafe.Pointer
	if _, err := comCall(device, vtIMMDeviceActivate,
		uintptr(unsafe.Pointer(&iidIAudioEndpointVolume)), clsctxAll, 0,
		uintptr(unsafe.Pointer(&vol))); err != nil || vol == nil {
		return 0, false
	}
	defer comCall(vol, vtIUnknownRelease)
	var scalar float32
	if _, err := comCall(vol, vtIAudioEndpointVolumeGetMasterVolumeLevelScalar,
		uintptr(unsafe.Pointer(&scalar))); err != nil {
		return 0, false
	}
	return float64(scalar), true
}

// levelCompensation 把主音量造成的衰减反补回去：录出来按「系统音量 100%」时的电平算。
// 音量极小/读数为 0 时不硬补（上限 16 倍），避免把底噪抬炸。
func levelCompensation(volume float64) float32 {
	if volume <= 0 {
		return 1
	}
	if volume > 1 {
		return 1
	}
	g := 1 / volume
	if g > 16 {
		g = 16
	}
	return float32(g)
}

// startCapture 在锁定线程上建 COM 套间并打开默认播放设备的回环流，
// 初始化成功后才返回 nil；之后采集线程一直跑 pump，直到 Close 或出错。
func startCapture(ctx context.Context, s *Stream) error {
	ready := make(chan error, 1)
	go captureLoop(s, ready)
	select {
	case err := <-ready:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func captureLoop(s *Stream, ready chan<- error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(s.captureDone)
	defer s.cancel()

	select {
	case <-s.ctx.Done():
		ready <- ErrClosed
		return
	default:
	}

	hr, _, _ := procCoInitializeEx.Call(0, coinitMultithreaded)
	if err := hrError(hr); err != nil {
		ready <- fmt.Errorf("loopback: 初始化 COM 多线程套间失败：%w", err)
		return
	}
	defer procCoUninitialize.Call()

	client, conv, err := openRenderLoopback()
	if err != nil {
		ready <- err
		return
	}
	defer client.release()

	if err := client.start(); err != nil {
		ready <- err
		return
	}
	s.beginStreaming()
	ready <- nil

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	s.pump(client, conv, ticker.C, maxPacketsPerPoll)
}

// comCall 调一个 COM 虚表槽。指针实参转成 uintptr 后还会分配 argv，
// 必须让编译器保持输出参数地址在调用期间有效。
//
//go:uintptrescapes
func comCall(obj unsafe.Pointer, index int, args ...uintptr) (uintptr, error) {
	if obj == nil {
		return 0, fmt.Errorf("loopback: COM 接口指针为空（槽 %d）", index)
	}
	vtbl := *(*unsafe.Pointer)(obj)
	if vtbl == nil {
		return 0, fmt.Errorf("loopback: COM 虚表为空（槽 %d）", index)
	}
	fn := *(*uintptr)(unsafe.Add(vtbl, index*int(unsafe.Sizeof(uintptr(0)))))
	if fn == 0 {
		return 0, fmt.Errorf("loopback: COM 方法为空（槽 %d）", index)
	}
	argv := make([]uintptr, 0, len(args)+1)
	argv = append(argv, uintptr(obj))
	argv = append(argv, args...)
	hr, _, _ := syscall.SyscallN(fn, argv...)
	return hr, hrError(hr)
}

// wasapiClient 是一条 shared-mode loopback 流的全部接口与设备格式。
type wasapiClient struct {
	enumerator unsafe.Pointer
	device     unsafe.Pointer
	client     unsafe.Pointer
	capture    unsafe.Pointer
	format     audioFormat
	released   bool
}

// openRenderLoopback 打开默认渲染端点的回环流。只走 shared mode：
// exclusive 会抢设备，也不该出现在录屏工具里。
func openRenderLoopback() (*wasapiClient, *converter, error) {
	if err := ole32.Load(); err != nil {
		return nil, nil, fmt.Errorf("loopback: 找不到 ole32.dll：%w", err)
	}
	c := &wasapiClient{}
	done := false
	defer func() {
		if !done {
			c.release()
		}
	}()

	var enumerator unsafe.Pointer
	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)),
		0,
		clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)),
		uintptr(unsafe.Pointer(&enumerator)),
	)
	if err := hrError(hr); err != nil {
		return nil, nil, fmt.Errorf("loopback: 创建设备枚举器失败：%w", err)
	}
	if enumerator == nil {
		return nil, nil, fmt.Errorf("%w：设备枚举器为空", ErrNoDefaultEndpoint)
	}
	c.enumerator = enumerator

	var device unsafe.Pointer
	if _, err := comCall(c.enumerator, vtIMMDeviceEnumeratorGetDefault, renderDataFlow, roleConsole,
		uintptr(unsafe.Pointer(&device))); err != nil {
		return nil, nil, fmt.Errorf("loopback: 取默认播放设备失败：%w", err)
	}
	if device == nil {
		return nil, nil, ErrNoDefaultEndpoint
	}
	c.device = device

	var audClient unsafe.Pointer
	if _, err := comCall(c.device, vtIMMDeviceActivate,
		uintptr(unsafe.Pointer(&iidIAudioClient)), clsctxAll, 0,
		uintptr(unsafe.Pointer(&audClient))); err != nil {
		return nil, nil, fmt.Errorf("loopback: 打开音频客户端失败：%w", err)
	}
	if audClient == nil {
		return nil, nil, fmt.Errorf("loopback: 音频客户端为空")
	}
	c.client = audClient

	var raw unsafe.Pointer
	if _, err := comCall(c.client, vtIAudioClientGetMixFormat, uintptr(unsafe.Pointer(&raw))); err != nil {
		return nil, nil, fmt.Errorf("loopback: 读取设备混音格式失败：%w", err)
	}
	if raw == nil {
		return nil, nil, fmt.Errorf("%w：设备没有给出混音格式", ErrUnsupportedFormat)
	}
	// 格式内存归调用方释放；必须留到 Initialize 之后。
	defer procCoTaskMemFree.Call(uintptr(raw))

	format, err := parseFormat(raw)
	if err != nil {
		return nil, nil, err
	}
	conv, err := newConverter(format)
	if err != nil {
		return nil, nil, err
	}
	if vol, ok := endpointMasterVolume(c.device); ok {
		conv.gain = levelCompensation(vol)
	}
	if _, err := comCall(c.client, vtIAudioClientInitialize, shareModeShared, streamFlagsLoopback,
		bufferDuration100ns, 0, uintptr(raw), 0); err != nil {
		return nil, nil, fmt.Errorf("loopback: 初始化回环采集失败：%w", err)
	}
	c.format = format

	var capture unsafe.Pointer
	if _, err := comCall(c.client, vtIAudioClientGetService,
		uintptr(unsafe.Pointer(&iidIAudioCaptureClient)),
		uintptr(unsafe.Pointer(&capture))); err != nil {
		return nil, nil, fmt.Errorf("loopback: 取回环采集接口失败：%w", err)
	}
	if capture == nil {
		return nil, nil, fmt.Errorf("loopback: 回环采集接口为空")
	}
	c.capture = capture

	done = true
	return c, conv, nil
}

func (c *wasapiClient) start() error {
	if _, err := comCall(c.client, vtIAudioClientStart); err != nil {
		return fmt.Errorf("loopback: 启动回环采集失败：%w", err)
	}
	return nil
}

// release 幂等释放：先停流，再按引用顺序放接口。
func (c *wasapiClient) release() {
	if c.released {
		return
	}
	c.released = true
	if c.client != nil {
		// 未启动时这里返回 AUDCLNT_E_NOT_STARTED，属正常收尾路径，忽略。
		comCall(c.client, vtIAudioClientStop)
	}
	for _, p := range []*unsafe.Pointer{&c.capture, &c.client, &c.device, &c.enumerator} {
		if *p != nil {
			comCall(*p, vtIUnknownRelease)
			*p = nil
		}
	}
}

func (c *wasapiClient) nextPacketSize() (int, error) {
	var frames uint32
	if _, err := comCall(c.capture, vtIAudioCaptureNextPacketSize, uintptr(unsafe.Pointer(&frames))); err != nil {
		return 0, err
	}
	return int(frames), nil
}

func (c *wasapiClient) packet() ([]byte, int, bool, error) {
	var data unsafe.Pointer
	var frames, flags uint32
	var devicePos, qpcPos uint64
	if _, err := comCall(c.capture, vtIAudioCaptureGetBuffer,
		uintptr(unsafe.Pointer(&data)),
		uintptr(unsafe.Pointer(&frames)),
		uintptr(unsafe.Pointer(&flags)),
		uintptr(unsafe.Pointer(&devicePos)),
		uintptr(unsafe.Pointer(&qpcPos)),
	); err != nil {
		return nil, 0, false, err
	}
	if frames == 0 {
		return nil, 0, true, nil
	}
	if data == nil || flags&bufferFlagsSilent != 0 {
		return nil, int(frames), true, nil
	}
	// data 的有效期到 ReleaseBuffer 为止，这里只借用，不落盘也不留引用。
	return unsafe.Slice((*byte)(data), int(frames)*c.format.blockAlign), int(frames), false, nil
}

func (c *wasapiClient) freePacket(frames int) error {
	if frames <= 0 {
		return nil
	}
	_, err := comCall(c.capture, vtIAudioCaptureReleaseBuffer, uintptr(frames))
	return err
}
