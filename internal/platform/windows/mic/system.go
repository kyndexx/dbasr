//go:build windows

package mic

import (
	"context"
	"encoding/binary"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"online_asr_go/internal/core/audio"
)

// ---- WASAPI COM definitions (hand-written vtable calls, no CGO) ----

type wasapiGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	clsidMMDeviceEnumerator = wasapiGUID{
		Data1: 0xBCDE0395, Data2: 0xE52F, Data3: 0x467C,
		Data4: [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E},
	}
	iidIMMDeviceEnumerator = wasapiGUID{
		Data1: 0xA95664D2, Data2: 0x9614, Data3: 0x4F35,
		Data4: [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6},
	}
	iidIAudioClient = wasapiGUID{
		Data1: 0x1CB9AD4C, Data2: 0xDBFA, Data3: 0x4C32,
		Data4: [8]byte{0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2},
	}
	iidIAudioCaptureClient = wasapiGUID{
		Data1: 0xC8ADBD64, Data2: 0xE71E, Data3: 0x48A0,
		Data4: [8]byte{0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17},
	}
)

const (
	coInitMultithreaded = 0x0
	rpcEChangedMode     = 0x80010106
	eRender             = 0
	eConsole            = 0
	eMultimedia         = 1
	clsCtxAll           = 23
	eInvalidArg         = 0x80070057
	ePointer            = 0x80004003
	eNoInterface        = 0x80004002
	eUnexpected         = 0x8000FFFF

	audclntShareModeShared         = 0
	audclntStreamFlagsLoopback     = 0x00020000
	audclntBufferFlagSilent        = 0x00000002
	audclntBufferFlagDiscontinuity = 0x00000001

	// IAudioClient::Start etc.
	iaudioClientInitialize     = 3
	iaudioClientGetMixFormat   = 8
	iaudioClientStart          = 10
	iaudioClientStop           = 11
	iaudioClientGetService     = 14
	immDeviceActivate          = 3
	immDeviceEnumGetDefaultEP  = 4
	iaudioCaptureGetBuffer     = 3
	iaudioCaptureReleaseBuffer = 4
	iaudioCaptureNextPacket    = 5

	wasapiPollInterval = 4 * time.Millisecond
)

var (
	ole32                = syscall.NewLazyDLL("ole32.dll")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
	procCoTaskMemFree    = ole32.NewProc("CoTaskMemFree")
)

func hrFailed(hr uintptr) bool {
	return int32(uint32(hr)) < 0
}

func formatHRESULT(hr uintptr) string {
	code := uint32(hr)
	switch code {
	case 0x88890003:
		return "0x88890003 (AUDCLNT_E_WRONG_ENDPOINT_TYPE)"
	case 0x88890004:
		return "0x88890004 (AUDCLNT_E_DEVICE_INVALIDATED)"
	case 0x88890008:
		return "0x88890008 (AUDCLNT_E_UNSUPPORTED_FORMAT)"
	case 0x8889000A:
		return "0x8889000A (AUDCLNT_E_DEVICE_IN_USE)"
	case 0x8889000F:
		return "0x8889000F (AUDCLNT_E_ENDPOINT_CREATE_FAILED)"
	case 0x88890010:
		return "0x88890010 (AUDCLNT_E_SERVICE_NOT_RUNNING)"
	case 0x88890026:
		return "0x88890026 (AUDCLNT_E_RESOURCES_INVALIDATED)"
	case 0x8000000E:
		return "0x8000000E (E_ILLEGAL_METHOD_CALL)"
	case 0x80004001:
		return "0x80004001 (E_NOTIMPL)"
	case 0x80004002:
		return "0x80004002 (E_NOINTERFACE)"
	case 0x80004003:
		return "0x80004003 (E_POINTER)"
	case 0x800401F0:
		return "0x800401F0 (CO_E_NOTINITIALIZED)"
	case 0x80070005:
		return "0x80070005 (E_ACCESSDENIED)"
	case 0x80070032:
		return "0x80070032 (ERROR_NOT_SUPPORTED)"
	case 0x8007007F:
		return "0x8007007F (ERROR_PROC_NOT_FOUND)"
	case eInvalidArg:
		return "0x80070057 (E_INVALIDARG)"
	default:
		return fmt.Sprintf("0x%08X", code)
	}
}

// comCall 调用 COM 接口 vtable 中第 method 个方法（this 为第 0 个参数）。
func comCall(obj uintptr, method int, args ...uintptr) uintptr {
	if obj == 0 {
		return uintptr(0x80004003) // E_POINTER
	}
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(method)*unsafe.Sizeof(uintptr(0))))
	var fixed [8]uintptr
	var callArgs []uintptr
	if len(args)+1 <= len(fixed) {
		fixed[0] = obj
		copy(fixed[1:], args)
		callArgs = fixed[:len(args)+1]
	} else {
		callArgs = make([]uintptr, len(args)+1)
		callArgs[0] = obj
		copy(callArgs[1:], args)
	}
	r, _, _ := syscall.SyscallN(fn, callArgs...)
	return r
}

func comRelease(obj uintptr) {
	if obj != 0 {
		comCall(obj, 2) // IUnknown::Release
	}
}

func wasapiCoInitialize() (bool, error) {
	hr, _, _ := procCoInitializeEx.Call(0, uintptr(coInitMultithreaded))
	if hr == 0 || hr == 1 { // S_OK / S_FALSE
		return true, nil
	}
	if uint32(hr) == rpcEChangedMode {
		// 线程已由外部初始化 COM，可直接使用但不应在此处 CoUninitialize。
		return false, nil
	}
	return false, fmt.Errorf("mic: CoInitializeEx failed (HRESULT %s)", formatHRESULT(hr))
}

// parseMixFormat parses the native WAVEFORMATEX returned by WASAPI GetMixFormat.
func parseMixFormat(ptr uintptr) (audio.MixFormat, error) {
	if ptr == 0 {
		return audio.MixFormat{}, fmt.Errorf("mic: nil mix format pointer")
	}
	header := unsafe.Slice((*byte)(unsafe.Pointer(ptr)), 18)
	cbSize := int(binary.LittleEndian.Uint16(header[16:18]))
	if cbSize < 0 || cbSize > 4096 {
		return audio.MixFormat{}, fmt.Errorf("mic: invalid mix format cbSize %d", cbSize)
	}
	raw := unsafe.Slice((*byte)(unsafe.Pointer(ptr)), 18+cbSize)
	return audio.ParseWaveFormatBytes(raw)
}

type wasapiLoopback struct {
	enumerator  uintptr
	device      uintptr
	audioClient uintptr
	capture     uintptr
	started     bool
	mix         audio.MixFormat
}

func (s *wasapiLoopback) close() {
	if s.audioClient != 0 && s.started {
		comCall(s.audioClient, iaudioClientStop)
		s.started = false
	}
	if s.capture != 0 {
		comRelease(s.capture)
		s.capture = 0
	}
	if s.audioClient != 0 {
		comRelease(s.audioClient)
		s.audioClient = 0
	}
	if s.device != 0 {
		comRelease(s.device)
		s.device = 0
	}
	if s.enumerator != 0 {
		comRelease(s.enumerator)
		s.enumerator = 0
	}
}

func openLoopbackStream() (*wasapiLoopback, error) {
	s := &wasapiLoopback{}
	fail := func(err error) (*wasapiLoopback, error) {
		s.close()
		return nil, err
	}

	hr, _, _ := procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)),
		0,
		uintptr(clsCtxAll),
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)),
		uintptr(unsafe.Pointer(&s.enumerator)),
	)
	if hrFailed(hr) || s.enumerator == 0 {
		return fail(fmt.Errorf("mic: create MMDeviceEnumerator failed (HRESULT %s)", formatHRESULT(hr)))
	}

	var dev uintptr
	var lastHR uintptr
	for _, role := range []uintptr{eConsole, eMultimedia} {
		dev = 0
		lastHR = comCall(s.enumerator, immDeviceEnumGetDefaultEP,
			uintptr(eRender), role, uintptr(unsafe.Pointer(&dev)))
		if !hrFailed(lastHR) && dev != 0 {
			break
		}
	}
	if dev == 0 {
		return fail(fmt.Errorf("mic: no default playback device found (HRESULT %s)", formatHRESULT(lastHR)))
	}
	s.device = dev

	hr = comCall(s.device, immDeviceActivate,
		uintptr(unsafe.Pointer(&iidIAudioClient)),
		uintptr(clsCtxAll),
		0,
		uintptr(unsafe.Pointer(&s.audioClient)),
	)
	if hrFailed(hr) || s.audioClient == 0 {
		return fail(fmt.Errorf("mic: activate IAudioClient failed (HRESULT %s)", formatHRESULT(hr)))
	}

	var mixPtr uintptr
	hr = comCall(s.audioClient, iaudioClientGetMixFormat, uintptr(unsafe.Pointer(&mixPtr)))
	if hrFailed(hr) || mixPtr == 0 {
		return fail(fmt.Errorf("mic: IAudioClient.GetMixFormat failed (HRESULT %s)", formatHRESULT(hr)))
	}
	mix, parseErr := parseMixFormat(mixPtr)
	if parseErr != nil {
		procCoTaskMemFree.Call(mixPtr)
		return fail(parseErr)
	}
	s.mix = mix

	hr = comCall(s.audioClient, iaudioClientInitialize,
		uintptr(audclntShareModeShared),
		uintptr(audclntStreamFlagsLoopback),
		0,
		0,
		mixPtr,
		0,
	)
	if hrFailed(hr) && uint32(hr) == eInvalidArg {
		// 某些驱动/Windows 版本要求共享模式提供非零缓冲时长（10ms）。
		hr = comCall(s.audioClient, iaudioClientInitialize,
			uintptr(audclntShareModeShared),
			uintptr(audclntStreamFlagsLoopback),
			uintptr(100000), // 10ms in 100ns units
			0,
			mixPtr,
			0,
		)
	}
	procCoTaskMemFree.Call(mixPtr)
	if hrFailed(hr) {
		return fail(fmt.Errorf("mic: IAudioClient.Initialize loopback failed (HRESULT %s, mix=%dch/%dHz/%dbit)",
			formatHRESULT(hr), mix.Channels, mix.SampleRate, mix.BitsPerSample))
	}

	hr = comCall(s.audioClient, iaudioClientGetService,
		uintptr(unsafe.Pointer(&iidIAudioCaptureClient)),
		uintptr(unsafe.Pointer(&s.capture)),
	)
	if hrFailed(hr) || s.capture == 0 {
		return fail(fmt.Errorf("mic: IAudioClient.GetService(IAudioCaptureClient) failed (HRESULT %s)", formatHRESULT(hr)))
	}

	hr = comCall(s.audioClient, iaudioClientStart)
	if hrFailed(hr) {
		return fail(fmt.Errorf("mic: IAudioClient.Start failed (HRESULT %s)", formatHRESULT(hr)))
	}
	s.started = true
	return s, nil
}

// CaptureSystemRecord 使用 Windows WASAPI Loopback 采集系统播放声音（默认播放设备），
// 输出 16-bit signed little-endian PCM 帧，采样率/帧长由参数指定。
// 默认 sampleRate=16000、frameDurationMs=20 时每帧 320 样本（单声道 640 字节）。
// 无系统声音播放时按实时节奏补静音帧，直到 ctx 取消或回调返回错误。
func CaptureSystemRecord(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
	if sampleRate <= 0 {
		return fmt.Errorf("mic: invalid sample rate %d", sampleRate)
	}
	if frameDurationMs <= 0 {
		return fmt.Errorf("mic: invalid frame duration %d ms", frameDurationMs)
	}
	if onFrame == nil {
		return fmt.Errorf("mic: nil frame callback")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	outChannels := channels
	if outChannels < 1 {
		outChannels = 1
	}
	frameSamples := sampleRate * frameDurationMs / 1000
	if frameSamples <= 0 {
		return fmt.Errorf("mic: invalid frame size for %d Hz / %d ms", sampleRate, frameDurationMs)
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	comOwned, err := wasapiCoInitialize()
	if err != nil {
		return err
	}
	if comOwned {
		defer procCoUninitialize.Call()
	}

	stream, err := openLoopbackStream()
	if err != nil {
		return err
	}
	defer stream.close()

	return runSystemLoopback(ctx, stream, sampleRate, outChannels, frameSamples, frameDurationMs, onFrame)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func runSystemLoopback(
	ctx context.Context,
	s *wasapiLoopback,
	dstRate, outChannels, frameSamples, frameDurationMs int,
	onFrame func([]byte) error,
) error {
	res := audio.NewStreamingResampler(s.mix.SampleRate, dstRate)
	pending := make([]int16, 0, frameSamples*4)
	period := time.Duration(frameDurationMs) * time.Millisecond
	nextDeadline := time.Now().Add(period)
	silenceGrace := period * 2
	if silenceGrace < 30*time.Millisecond {
		silenceGrace = 30 * time.Millisecond
	}
	maxPending := dstRate * 2 // 最多缓存 2 秒采样，防止回调阻塞导致内存无限增长
	if maxPending < frameSamples*4 {
		maxPending = frameSamples * 4
	}
	var lastAudioAt time.Time

	appendMono := func(mono []float64) {
		pending = audio.AppendPCM16Mono(pending, mono)
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		// 读取所有已到达的 WASAPI 数据包（每轮最多处理 128 包，保持 ctx 响应性）。
		for packets := 0; packets < 128; packets++ {
			var packetFrames uint32
			hr := comCall(s.capture, iaudioCaptureNextPacket, uintptr(unsafe.Pointer(&packetFrames)))
			if hrFailed(hr) {
				return fmt.Errorf("mic: WASAPI GetNextPacketSize failed (HRESULT %s)", formatHRESULT(hr))
			}
			if packetFrames == 0 {
				break
			}
			lastAudioAt = time.Now()

			var dataPtr uintptr
			var framesRead uint32
			var flags uint32
			var devPos, qpcPos uint64
			hr = comCall(s.capture, iaudioCaptureGetBuffer,
				uintptr(unsafe.Pointer(&dataPtr)),
				uintptr(unsafe.Pointer(&framesRead)),
				uintptr(unsafe.Pointer(&flags)),
				uintptr(unsafe.Pointer(&devPos)),
				uintptr(unsafe.Pointer(&qpcPos)),
			)
			if hrFailed(hr) {
				return fmt.Errorf("mic: WASAPI GetBuffer failed (HRESULT %s)", formatHRESULT(hr))
			}
			if framesRead == 0 {
				break
			}

			var mono []float64
			var convErr error
			if flags&audclntBufferFlagSilent != 0 || dataPtr == 0 {
				mono = res.ProcessSilence(int(framesRead))
			} else {
				if flags&audclntBufferFlagDiscontinuity != 0 {
					res.Reset()
				}
				raw := unsafe.Slice((*byte)(unsafe.Pointer(dataPtr)), int(framesRead)*s.mix.FrameStride)
				mono, convErr = audio.DecodeMixToMono(raw, int(framesRead), s.mix)
				if convErr == nil {
					mono = res.Process(mono)
				}
			}

			relHR := comCall(s.capture, iaudioCaptureReleaseBuffer, uintptr(framesRead))
			if convErr != nil {
				return fmt.Errorf("mic: convert WASAPI audio: %w", convErr)
			}
			if hrFailed(relHR) {
				return fmt.Errorf("mic: WASAPI ReleaseBuffer failed (HRESULT %s)", formatHRESULT(relHR))
			}
			appendMono(mono)
		}

		if len(pending) > maxPending {
			trimmed := make([]int16, maxPending)
			copy(trimmed, pending[len(pending)-maxPending:])
			pending = trimmed
		}

		now := time.Now()
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			if now.Before(nextDeadline) {
				break
			}
			if len(pending) >= frameSamples {
				frame := audio.EncodeFramePCM16(pending[:frameSamples], outChannels)
				pending = pending[frameSamples:]
				if len(pending) == 0 {
					pending = pending[:0]
				}
				if err := onFrame(frame); err != nil {
					return err
				}
				nextDeadline = nextDeadline.Add(period)
				now = time.Now()
				continue
			}

			// 数据不足：仅在确实没有新音频到达时按实时节奏补静音帧。
			silence := lastAudioAt.IsZero() || now.Sub(lastAudioAt) >= silenceGrace
			if !silence {
				break
			}
			mono := make([]int16, frameSamples)
			n := copy(mono, pending)
			if n > 0 {
				pending = pending[n:]
				if len(pending) == 0 {
					pending = pending[:0]
				}
			}
			frame := audio.EncodeFramePCM16(mono, outChannels)
			if err := onFrame(frame); err != nil {
				return err
			}
			nextDeadline = nextDeadline.Add(period)
			now = time.Now()
			if now.Sub(nextDeadline) > period*4 {
				// 系统休眠或回调阻塞后，不要瞬间补发大量静音帧。
				nextDeadline = now.Add(period)
			}
		}

		sleep := wasapiPollInterval
		if d := time.Until(nextDeadline); d > 0 && d < sleep {
			sleep = d
		}
		if sleep < time.Millisecond {
			sleep = time.Millisecond
		}
		if err := sleepCtx(ctx, sleep); err != nil {
			return err
		}
	}
}
