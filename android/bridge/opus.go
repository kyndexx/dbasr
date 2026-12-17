//go:build android && cgo

package main

/*
#cgo LDFLAGS: -lopus -lm -llog
#include <opus.h>
*/
import "C"

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"online_asr_go/internal/core/audio"
)

const opusMaxPacketBytes = 4000

// androidOpusEncoder adapts the statically linked libopus encoder to the
// shared audio.FrameEncoder contract. It only accepts the engine pipeline
// format (16 kHz mono s16le 20 ms = 640 bytes per frame) and returns a fresh
// caller-owned copy for every encoded packet.
type androidOpusEncoder struct {
	mu     sync.Mutex
	enc    *C.OpusEncoder
	pcm    []int16
	out    []byte
	closed bool
}

var _ audio.FrameEncoder = (*androidOpusEncoder)(nil)

func newAndroidOpusEncoder(sampleRate, channels, frameDurationMs int) (audio.FrameEncoder, error) {
	if sampleRate != audio.TargetSampleRate || channels != audio.TargetChannels || frameDurationMs != audio.TargetFrameDurationMs {
		return nil, fmt.Errorf("android opus: unsupported pipeline format %dHz/%dch/%dms", sampleRate, channels, frameDurationMs)
	}
	var errCode C.int
	enc := C.opus_encoder_create(C.opus_int32(sampleRate), C.int(channels), C.OPUS_APPLICATION_AUDIO, &errCode)
	if enc == nil || errCode != C.OPUS_OK {
		if enc != nil {
			C.opus_encoder_destroy(enc)
		}
		return nil, fmt.Errorf("android opus: encoder create failed code=%d", int(errCode))
	}
	return &androidOpusEncoder{
		enc: enc,
		pcm: make([]int16, audio.TargetFrameSamples),
		out: make([]byte, opusMaxPacketBytes),
	}, nil
}

func (e *androidOpusEncoder) Encode(pcm []byte) ([]byte, error) {
	if e == nil {
		return nil, errors.New("android opus: nil encoder")
	}
	if len(pcm) != audio.TargetFrameBytes {
		return nil, fmt.Errorf("android opus: invalid frame bytes=%d want=%d", len(pcm), audio.TargetFrameBytes)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.enc == nil {
		return nil, errors.New("android opus: encoder closed")
	}
	for i := 0; i < audio.TargetFrameSamples; i++ {
		e.pcm[i] = int16(pcm[i*2]) | int16(pcm[i*2+1])<<8
	}
	n := C.opus_encode(
		e.enc,
		(*C.opus_int16)(unsafe.Pointer(&e.pcm[0])),
		C.int(audio.TargetFrameSamples),
		(*C.uchar)(unsafe.Pointer(&e.out[0])),
		C.opus_int32(len(e.out)),
	)
	runtime.KeepAlive(e)
	if n < 0 {
		return nil, fmt.Errorf("android opus: encode failed code=%d", int(n))
	}
	if n == 0 {
		return []byte{}, nil
	}
	if int(n) > len(e.out) {
		return nil, fmt.Errorf("android opus: encoded bytes=%d exceed buffer=%d", int(n), len(e.out))
	}
	out := make([]byte, int(n))
	copy(out, e.out[:int(n)])
	return out, nil
}

func (e *androidOpusEncoder) FrameSize() int {
	return audio.TargetFrameBytes
}

func (e *androidOpusEncoder) Close() {
	if e == nil {
		return
	}
	e.mu.Lock()
	if e.enc != nil {
		C.opus_encoder_destroy(e.enc)
		e.enc = nil
	}
	e.closed = true
	e.mu.Unlock()
}
