package main

/*
#cgo LDFLAGS: -lopus -lm -llog
#include <opus.h>
#include <stdlib.h>
*/
import "C"

import (
	"encoding/hex"
	"fmt"
	"unsafe"
)

// GoOpusHello creates a 16 kHz mono Opus encoder, encodes one 20 ms frame of
// constant PCM using the statically linked libopus 1.5.2, and returns a
// printable proof string including the libopus version and encoded byte count.
//
//export GoOpusHello
func GoOpusHello() *C.char {
	const (
		sampleRate = 16000
		channels   = 1
		frameSize  = 320 // 20 ms at 16 kHz
	)
	var errCode C.int
	enc := C.opus_encoder_create(sampleRate, channels, C.OPUS_APPLICATION_AUDIO, &errCode)
	if enc == nil || errCode != C.OPUS_OK {
		return C.CString(fmt.Sprintf("opus_encoder_create failed err=%d", int(errCode)))
	}
	defer C.opus_encoder_destroy(enc)

	pcm := make([]C.opus_int16, frameSize)
	for i := range pcm {
		pcm[i] = C.opus_int16(1000)
	}
	out := make([]byte, 4000)
	n := C.opus_encode(enc, (*C.opus_int16)(unsafe.Pointer(&pcm[0])), C.int(frameSize), (*C.uchar)(unsafe.Pointer(&out[0])), C.int(len(out)))
	if n < 0 {
		return C.CString(fmt.Sprintf("opus_encode failed err=%d", int(n)))
	}
	version := C.GoString(C.opus_get_version_string())
	return C.CString(fmt.Sprintf("%s encoded=%d hex=%s", version, int(n), hex.EncodeToString(out[:int(n)])))
}

//export GoFreeCString
func GoFreeCString(p *C.char) {
	C.free(unsafe.Pointer(p))
}

func main() {}
