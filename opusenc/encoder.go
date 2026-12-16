package opusenc

import (
	"fmt"
	"sync"
	"syscall"
	"unsafe"
)

var (
	opusOnce sync.Once
	opusDLL  *syscall.LazyDLL

	procEncoderCreate *syscall.LazyProc
	procEncode        *syscall.LazyProc
	procEncoderDestroy *syscall.LazyProc
)

func loadOpus() error {
	opusOnce.Do(func() {
		opusDLL = syscall.NewLazyDLL("opus.dll")
		procEncoderCreate = opusDLL.NewProc("opus_encoder_create")
		procEncode = opusDLL.NewProc("opus_encode")
		procEncoderDestroy = opusDLL.NewProc("opus_encoder_destroy")
	})
	return nil
}

const (
	OPUS_OK                     = 0
	OPUS_APPLICATION_VOIP       = 2048
	OPUS_APPLICATION_AUDIO      = 2049
	OPUS_APPLICATION_RESTRICTED = 2051
)

type Application int

const (
	AppVoIP       Application = OPUS_APPLICATION_VOIP
	AppAudio      Application = OPUS_APPLICATION_AUDIO
	AppRestricted Application = OPUS_APPLICATION_RESTRICTED
)

type Encoder struct {
	ptr uintptr
}

func NewEncoder(sampleRate, channels int, app Application) (*Encoder, error) {
	if err := loadOpus(); err != nil {
		return nil, err
	}

	var errCode int32
	ptr, _, _ := procEncoderCreate.Call(
		uintptr(sampleRate),
		uintptr(channels),
		uintptr(app),
		uintptr(unsafe.Pointer(&errCode)),
	)
	if ptr == 0 || errCode != OPUS_OK {
		return nil, fmt.Errorf("opus_encoder_create failed: errCode=%d ptr=%d", errCode, ptr)
	}
	return &Encoder{ptr: ptr}, nil
}

func (e *Encoder) Encode(pcm []int16) ([]byte, error) {
	if e.ptr == 0 {
		return nil, fmt.Errorf("encoder not initialized")
	}
	frameSize := len(pcm)
	if frameSize == 0 {
		return nil, fmt.Errorf("empty PCM data")
	}

	maxDataBytes := 4000
	out := make([]byte, maxDataBytes)

	n, _, _ := procEncode.Call(
		e.ptr,
		uintptr(unsafe.Pointer(&pcm[0])),
		uintptr(frameSize),
		uintptr(unsafe.Pointer(&out[0])),
		uintptr(maxDataBytes),
	)

	// opus_encode returns number of bytes on success, negative on error
	bytesWritten := int(int32(n))
	if bytesWritten < 0 {
		return nil, fmt.Errorf("opus_encode failed: %d", bytesWritten)
	}
	if bytesWritten > maxDataBytes {
		bytesWritten = maxDataBytes
	}
	return out[:bytesWritten], nil
}

func (e *Encoder) Close() {
	if e.ptr != 0 {
		procEncoderDestroy.Call(e.ptr)
		e.ptr = 0
	}
}
