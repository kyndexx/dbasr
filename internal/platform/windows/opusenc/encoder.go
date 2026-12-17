//go:build windows

package opusenc

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var (
	opusOnce    sync.Once
	opusLoadErr error
	opusFns     opusAPI
	opusImage   uintptr // keep the loaded image alive for the process lifetime
)

func loadOpus() error {
	opusOnce.Do(func() {
		api, base, err := loadEmbeddedOpus()
		if err != nil {
			opusLoadErr = err
			return
		}
		opusFns = api
		opusImage = base
	})
	return opusLoadErr
}

const (
	OPUS_OK                     = 0
	OPUS_APPLICATION_VOIP       = 2048
	OPUS_APPLICATION_AUDIO      = 2049
	OPUS_APPLICATION_RESTRICTED = 2051

	maxEncodedBytes = 4000
)

type Application int

const (
	AppVoIP       Application = OPUS_APPLICATION_VOIP
	AppAudio      Application = OPUS_APPLICATION_AUDIO
	AppRestricted Application = OPUS_APPLICATION_RESTRICTED
)

type Encoder struct {
	ptr uintptr
	out []byte
}

func NewEncoder(sampleRate, channels int, app Application) (*Encoder, error) {
	if err := loadOpus(); err != nil {
		return nil, err
	}

	var errCode int32
	ptr, _, _ := syscall.SyscallN(opusFns.encoderCreate,
		uintptr(sampleRate),
		uintptr(channels),
		uintptr(app),
		uintptr(unsafe.Pointer(&errCode)),
	)
	runtime.KeepAlive(&errCode)
	if ptr == 0 || errCode != OPUS_OK {
		if ptr != 0 {
			syscall.SyscallN(opusFns.encoderDestroy, ptr)
		}
		return nil, fmt.Errorf("opus_encoder_create failed: errCode=%d ptr=%d", errCode, ptr)
	}
	return &Encoder{ptr: ptr, out: make([]byte, maxEncodedBytes)}, nil
}

func (e *Encoder) Encode(pcm []int16) ([]byte, error) {
	if e.ptr == 0 {
		return nil, fmt.Errorf("encoder not initialized")
	}
	frameSize := len(pcm)
	if frameSize == 0 {
		return nil, fmt.Errorf("empty PCM data")
	}

	if cap(e.out) < maxEncodedBytes {
		e.out = make([]byte, maxEncodedBytes)
	}
	out := e.out[:maxEncodedBytes]

	n, _, _ := syscall.SyscallN(opusFns.encode,
		e.ptr,
		uintptr(unsafe.Pointer(&pcm[0])),
		uintptr(frameSize),
		uintptr(unsafe.Pointer(&out[0])),
		uintptr(maxEncodedBytes),
	)
	runtime.KeepAlive(pcm)
	runtime.KeepAlive(out)

	// opus_encode returns number of bytes on success, negative on error
	bytesWritten := int(int32(n))
	if bytesWritten < 0 {
		return nil, fmt.Errorf("opus_encode failed: %d", bytesWritten)
	}
	if bytesWritten > maxEncodedBytes {
		bytesWritten = maxEncodedBytes
	}
	// 返回的切片复用了内部缓冲，调用方需在下一次 Encode 前消费或复制。
	return out[:bytesWritten], nil
}

func (e *Encoder) Close() {
	if e.ptr != 0 {
		syscall.SyscallN(opusFns.encoderDestroy, e.ptr)
		e.ptr = 0
	}
}
