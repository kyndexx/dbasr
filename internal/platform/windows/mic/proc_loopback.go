//go:build windows

package mic

import (
	"context"
	"encoding/binary"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"online_asr_go/internal/core/audio"
)

// 指定程序声音采集（Windows 10 2004+ 实际可用的 Process Loopback API）。
// 官方文档标称 Windows 10 Build 20348 / Windows 11，但 Windows 10 2004
// (19041) 起的较新补丁上也可工作；运行期激活失败由上层回退到系统回环。

const (
	processLoopbackMinimumBuild = 19041

	procLoopbackVtBlob            = 65
	procLoopbackActivationType    = 1
	procLoopbackModeIncludeTree   = 0
	procLoopbackActivateTimeout   = 5 * time.Second
	procLoopbackFormatChannels    = 2
	procLoopbackFormatSampleRate  = 48000
	procLoopbackFormatBits        = 32
	procLoopbackFormatBlockAlign  = 8
	procLoopbackFormatExtensible  = 0xFFFE
	procLoopbackFormatIEEEFloat   = 3
	procLoopbackStereoSpeakerMask = 3
)

var (
	procLoopbackIIDUnknown = wasapiGUID{
		Data1: 0x00000000, Data2: 0x0000, Data3: 0x0000,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	procLoopbackIIDCompletionHandler = wasapiGUID{
		Data1: 0x41D949AB, Data2: 0x9862, Data3: 0x444A,
		Data4: [8]byte{0x80, 0xF6, 0xC2, 0x61, 0x33, 0x4D, 0xA5, 0xEB},
	}
	procLoopbackIIDAgileObject = wasapiGUID{
		Data1: 0x94EA2B94, Data2: 0xE9CC, Data3: 0x49E0,
		Data4: [8]byte{0xC0, 0xFF, 0xEE, 0x64, 0xCA, 0x8F, 0x5B, 0x90},
	}

	mmdevapi                        = syscall.NewLazyDLL("mmdevapi.dll")
	procActivateAudioInterfaceAsync = mmdevapi.NewProc("ActivateAudioInterfaceAsync")
	procLoopbackRtlGetVersion       = syscall.NewLazyDLL("ntdll.dll").NewProc("RtlGetVersion")
	procLoopbackHandlerVtbl         [4]uintptr
	procLoopbackHandlerVtblOnce     sync.Once
	procLoopbackHandlerMu           sync.Mutex
	procLoopbackHandlers            = make(map[uintptr]*processActivateHandler)
)

// AUDIOCLIENT_ACTIVATION_PARAMS（12 字节）：
// ActivationType@0, ProcessLoopbackParams.TargetProcessId@4, ProcessLoopbackMode@8。
type audioClientActivationParams struct {
	ActivationType      uint32
	TargetProcessId     uint32
	ProcessLoopbackMode uint32
}

type processActivateHandler struct {
	vtbl *[4]uintptr
	refs atomic.Int32
	once sync.Once
	done chan struct{}

	activateCallHR   uintptr
	activateResultHR uintptr
	iface            uintptr
}

// OSVERSIONINFOW
type osVersionInfoW struct {
	Size       uint32
	Major      uint32
	Minor      uint32
	Build      uint32
	PlatformID uint32
	CSDVersion [128]uint16
}

func ensureProcessLoopbackHandlerVtbl() {
	procLoopbackHandlerVtblOnce.Do(func() {
		procLoopbackHandlerVtbl[0] = syscall.NewCallback(cbProcessLoopbackQueryInterface)
		procLoopbackHandlerVtbl[1] = syscall.NewCallback(cbProcessLoopbackAddRef)
		procLoopbackHandlerVtbl[2] = syscall.NewCallback(cbProcessLoopbackRelease)
		procLoopbackHandlerVtbl[3] = syscall.NewCallback(cbProcessLoopbackActivateCompleted)
	})
}

func lookupProcessLoopbackHandler(this uintptr) *processActivateHandler {
	procLoopbackHandlerMu.Lock()
	h := procLoopbackHandlers[this]
	procLoopbackHandlerMu.Unlock()
	return h
}

func cbProcessLoopbackQueryInterface(this, riid, ppv uintptr) uintptr {
	if ppv == 0 {
		return ePointer
	}
	*(*uintptr)(unsafe.Pointer(ppv)) = 0
	if riid == 0 {
		return eInvalidArg
	}
	iid := *(*wasapiGUID)(unsafe.Pointer(riid))
	h := lookupProcessLoopbackHandler(this)
	if h == nil {
		return eNoInterface
	}
	// 必须声明为敏捷对象（IAgileObject），否则系统会以 E_ILLEGAL_METHOD_CALL
	// 拒绝激活，因为完成回调由系统 MTA 工作线程调用。
	if iid == procLoopbackIIDUnknown || iid == procLoopbackIIDCompletionHandler || iid == procLoopbackIIDAgileObject {
		*(*uintptr)(unsafe.Pointer(ppv)) = this
		h.refs.Add(1)
		return 0
	}
	return eNoInterface
}

func cbProcessLoopbackAddRef(this uintptr) uintptr {
	h := lookupProcessLoopbackHandler(this)
	if h == nil {
		return 0
	}
	return uintptr(h.refs.Add(1))
}

func cbProcessLoopbackRelease(this uintptr) uintptr {
	h := lookupProcessLoopbackHandler(this)
	if h == nil {
		return 0
	}
	n := h.refs.Add(-1)
	if n == 0 {
		procLoopbackHandlerMu.Lock()
		delete(procLoopbackHandlers, this)
		procLoopbackHandlerMu.Unlock()
	}
	return uintptr(n)
}

func cbProcessLoopbackActivateCompleted(this, operation uintptr) uintptr {
	h := lookupProcessLoopbackHandler(this)
	if h == nil {
		return eUnexpected
	}
	h.once.Do(func() {
		if operation == 0 {
			h.activateCallHR = eUnexpected
			close(h.done)
			return
		}
		var resultHR uintptr
		var iface uintptr
		hr := comCall(operation, 3,
			uintptr(unsafe.Pointer(&resultHR)),
			uintptr(unsafe.Pointer(&iface)))
		h.activateCallHR = hr
		h.activateResultHR = resultHR
		h.iface = iface
		close(h.done)
	})
	return 0
}

// buildProcessLoopbackPropVariant 按当前架构构造 VT_BLOB PROPVARIANT：
// amd64/arm64: 总长 24，vt@0, cbSize@8, pBlobData@16；386: 总长 16, pBlobData@12。
func buildProcessLoopbackPropVariant(params *audioClientActivationParams) ([]byte, error) {
	if unsafe.Sizeof(audioClientActivationParams{}) != 12 {
		return nil, fmt.Errorf("mic: unexpected activation params layout size=%d", unsafe.Sizeof(audioClientActivationParams{}))
	}
	ptrSize := int(unsafe.Sizeof(uintptr(0)))
	size := 16
	ptrOff := 12
	if ptrSize == 8 {
		size = 24
		ptrOff = 16
	}
	pv := make([]byte, size)
	binary.LittleEndian.PutUint16(pv[0:2], procLoopbackVtBlob)
	binary.LittleEndian.PutUint32(pv[8:12], uint32(unsafe.Sizeof(*params)))
	*(*uintptr)(unsafe.Pointer(&pv[ptrOff])) = uintptr(unsafe.Pointer(params))
	return pv, nil
}

// activateProcessLoopback 激活指定 PID 的进程树回环 IAudioClient。
func activateProcessLoopback(pid uint32, timeout time.Duration) (uintptr, error) {
	if pid == 0 {
		return 0, fmt.Errorf("mic: invalid process id 0")
	}
	if err := procActivateAudioInterfaceAsync.Find(); err != nil {
		return 0, fmt.Errorf("mic: ActivateAudioInterfaceAsync unavailable: %w", err)
	}
	ensureProcessLoopbackHandlerVtbl()
	if timeout <= 0 {
		timeout = procLoopbackActivateTimeout
	}

	h := &processActivateHandler{
		vtbl: &procLoopbackHandlerVtbl,
		done: make(chan struct{}),
	}
	h.refs.Store(1) // 调用方持有的初始引用
	hPtr := uintptr(unsafe.Pointer(h))
	procLoopbackHandlerMu.Lock()
	procLoopbackHandlers[hPtr] = h
	procLoopbackHandlerMu.Unlock()

	params := audioClientActivationParams{
		ActivationType:      procLoopbackActivationType,
		TargetProcessId:     pid,
		ProcessLoopbackMode: procLoopbackModeIncludeTree,
	}
	pv, err := buildProcessLoopbackPropVariant(&params)
	if err != nil {
		comCall(hPtr, 2)
		return 0, err
	}
	path, err := syscall.UTF16PtrFromString(`VAD\Process_Loopback`)
	if err != nil {
		comCall(hPtr, 2)
		return 0, err
	}

	var operation uintptr
	start := time.Now()
	hr, _, callErr := procActivateAudioInterfaceAsync.Call(
		uintptr(unsafe.Pointer(path)),
		uintptr(unsafe.Pointer(&iidIAudioClient)),
		uintptr(unsafe.Pointer(&pv[0])),
		hPtr,
		uintptr(unsafe.Pointer(&operation)),
	)
	runtime.KeepAlive(path)
	runtime.KeepAlive(pv)
	runtime.KeepAlive(&params)
	if hrFailed(hr) {
		comCall(hPtr, 2)
		return 0, fmt.Errorf("mic: ActivateAudioInterfaceAsync failed (HRESULT %s): %v", formatHRESULT(hr), callErr)
	}
	if operation == 0 {
		comCall(hPtr, 2)
		return 0, fmt.Errorf("mic: ActivateAudioInterfaceAsync returned nil operation")
	}

	select {
	case <-h.done:
	case <-time.After(timeout):
		// 超时后不能释放回调对象：系统可能稍后仍会回调。释放 operation，
		// 由后台协程在回调完成后释放调用方初始引用；若系统一直不回调则保留
		// 该小对象，避免悬空函数指针导致崩溃。
		go func() {
			select {
			case <-h.done:
				comCall(hPtr, 2)
			case <-time.After(30 * time.Second):
			}
		}()
		comRelease(operation)
		return 0, fmt.Errorf("mic: process loopback activation timed out after %v (pid=%d)", time.Since(start).Round(time.Millisecond), pid)
	}
	comRelease(operation)
	callHR := h.activateCallHR
	resultHR := h.activateResultHR
	iface := h.iface
	// 释放调用方初始引用；系统引用在 operation 释放后自行释放。
	comCall(hPtr, 2)

	if hrFailed(callHR) {
		if iface != 0 {
			comRelease(iface)
		}
		return 0, fmt.Errorf("mic: GetActivateResult failed (HRESULT %s)", formatHRESULT(callHR))
	}
	if hrFailed(resultHR) {
		if iface != 0 {
			comRelease(iface)
		}
		return 0, fmt.Errorf("mic: process loopback activation failed (HRESULT %s, pid=%d)", formatHRESULT(resultHR), pid)
	}
	if iface == 0 {
		return 0, fmt.Errorf("mic: process loopback activation returned nil interface")
	}

	var client uintptr
	qiHR := comCall(iface, 0,
		uintptr(unsafe.Pointer(&iidIAudioClient)),
		uintptr(unsafe.Pointer(&client)))
	comRelease(iface)
	if hrFailed(qiHR) || client == 0 {
		return 0, fmt.Errorf("mic: query IAudioClient failed (HRESULT %s)", formatHRESULT(qiHR))
	}
	return client, nil
}

// processLoopbackWaveFormat 生成显式 48kHz/2ch/32-bit float WAVEFORMATEXTENSIBLE。
// 进程回环虚拟设备的 GetMixFormat 返回 E_NOTIMPL，必须显式提供格式。
func processLoopbackWaveFormat() []byte {
	b := make([]byte, 40)
	binary.LittleEndian.PutUint16(b[0:2], procLoopbackFormatExtensible)
	binary.LittleEndian.PutUint16(b[2:4], procLoopbackFormatChannels)
	binary.LittleEndian.PutUint32(b[4:8], procLoopbackFormatSampleRate)
	binary.LittleEndian.PutUint32(b[8:12], procLoopbackFormatSampleRate*procLoopbackFormatBlockAlign)
	binary.LittleEndian.PutUint16(b[12:14], procLoopbackFormatBlockAlign)
	binary.LittleEndian.PutUint16(b[14:16], procLoopbackFormatBits)
	binary.LittleEndian.PutUint16(b[16:18], 22)
	binary.LittleEndian.PutUint16(b[18:20], procLoopbackFormatBits)
	binary.LittleEndian.PutUint32(b[20:24], procLoopbackStereoSpeakerMask)
	binary.LittleEndian.PutUint32(b[24:28], procLoopbackFormatIEEEFloat)
	b[30] = 0x10
	copy(b[32:40], []byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71})
	return b
}

func openProcessLoopbackStream(pid uint32) (*wasapiLoopback, error) {
	s := &wasapiLoopback{}
	fail := func(err error) (*wasapiLoopback, error) {
		s.close()
		return nil, err
	}
	client, err := activateProcessLoopback(pid, procLoopbackActivateTimeout)
	if err != nil {
		return fail(err)
	}
	s.audioClient = client

	fmtBytes := processLoopbackWaveFormat()
	mix, err := audio.ParseWaveFormatBytes(fmtBytes)
	if err != nil {
		return fail(fmt.Errorf("mic: invalid process loopback format: %w", err))
	}
	s.mix = mix
	fmtPtr := uintptr(unsafe.Pointer(&fmtBytes[0]))
	hr := comCall(client, iaudioClientInitialize,
		uintptr(audclntShareModeShared),
		uintptr(audclntStreamFlagsLoopback),
		0,
		0,
		fmtPtr,
		0,
	)
	if hrFailed(hr) && uint32(hr) == eInvalidArg {
		hr = comCall(client, iaudioClientInitialize,
			uintptr(audclntShareModeShared),
			uintptr(audclntStreamFlagsLoopback),
			uintptr(100000), // 10ms in 100ns units
			0,
			fmtPtr,
			0,
		)
	}
	runtime.KeepAlive(fmtBytes)
	if hrFailed(hr) {
		return fail(fmt.Errorf("mic: process loopback IAudioClient.Initialize failed (HRESULT %s, pid=%d)", formatHRESULT(hr), pid))
	}

	hr = comCall(client, iaudioClientGetService,
		uintptr(unsafe.Pointer(&iidIAudioCaptureClient)),
		uintptr(unsafe.Pointer(&s.capture)),
	)
	if hrFailed(hr) || s.capture == 0 {
		return fail(fmt.Errorf("mic: process loopback GetService(IAudioCaptureClient) failed (HRESULT %s)", formatHRESULT(hr)))
	}
	hr = comCall(client, iaudioClientStart)
	if hrFailed(hr) {
		return fail(fmt.Errorf("mic: process loopback IAudioClient.Start failed (HRESULT %s)", formatHRESULT(hr)))
	}
	s.started = true
	return s, nil
}

// isProcessLoopbackBuildSupported 按 Windows 版本判断是否值得尝试进程回环。
// 官方最低 Build 20348，实际 Windows 10 2004 (19041) 起可尝试，失败由调用方回退。
func isProcessLoopbackBuildSupported(major, build uint32) bool {
	if major == 0 {
		return false
	}
	if major > 10 {
		return true
	}
	return major == 10 && build >= processLoopbackMinimumBuild
}

// IsProcessLoopbackSupported 返回当前 Windows 是否可能支持指定程序声音采集。
// 仅做版本判断；真正的可用性仍以 ActivateAudioInterfaceAsync 激活结果为准。
func IsProcessLoopbackSupported() bool {
	var info osVersionInfoW
	info.Size = uint32(unsafe.Sizeof(info))
	r, _, _ := procLoopbackRtlGetVersion.Call(uintptr(unsafe.Pointer(&info)))
	if r != 0 || info.Major == 0 {
		// 无法可靠取得版本时不直接禁用，交给运行期激活失败回退。
		return true
	}
	return isProcessLoopbackBuildSupported(info.Major, info.Build)
}

// CaptureProcessRecord 采集指定进程及其子进程树播放的声音（include-tree）。
// 输出与 CaptureSystemRecord 完全一致：16-bit signed little-endian PCM 帧，
// 默认 16000Hz 单声道 20ms 一帧（640 字节）；进程静音/退出时按实时节奏补静音帧。
// 注意：目标进程不存在或中途退出时系统仍会持续返回静音且不报错，调用方需先用
// ResolveAudioProcess 校验，并用 WaitProcessExit 监控退出（返回 ErrTargetProcessExited）。
func CaptureProcessRecord(ctx context.Context, pid uint32, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
	if pid == 0 {
		return fmt.Errorf("mic: invalid process id 0")
	}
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

	stream, err := openProcessLoopbackStream(pid)
	if err != nil {
		return err
	}
	defer stream.close()

	return runSystemLoopback(ctx, stream, sampleRate, outChannels, frameSamples, frameDurationMs, onFrame)
}
