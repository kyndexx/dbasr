//go:build windows

// Package opus adapts the embedded Windows opus.dll encoder to the shared
// PCM frame encoder boundary used by audio pipelines.
package opus

import (
	"online_asr_go/internal/core/audio"
	"online_asr_go/internal/platform/windows/opusenc"
)

var _ audio.FrameEncoder = (*OpusEncoder)(nil)

// frameSlabSize 是帧输出缓冲区的分配粒度。每帧仍返回独立所有权的切片
// （互不覆盖、无需调用方释放），但多帧共享同一块 slab，显著减少小对象数量
// 和 GC 扫描开销。
const frameSlabSize = 32 * 1024

type OpusEncoder struct {
	enc        *opusenc.Encoder
	sampleRate int
	channels   int
	frameSize  int
	pcm16      []int16
	slab       []byte // 当前尚未切分的帧所有权区域
}

func NewOpusEncoder(sampleRate, channels, frameDurationMs int) (*OpusEncoder, error) {
	enc, err := opusenc.NewEncoder(sampleRate, channels, opusenc.AppAudio)
	if err != nil {
		return nil, err
	}
	frameSize := sampleRate * frameDurationMs / 1000
	return &OpusEncoder{
		enc:        enc,
		sampleRate: sampleRate,
		channels:   channels,
		frameSize:  frameSize,
		pcm16:      make([]int16, frameSize),
	}, nil
}

func (e *OpusEncoder) Encode(pcm []byte) ([]byte, error) {
	e.fillPCM(pcm)
	encoded, err := e.enc.Encode(e.pcm16)
	if err != nil {
		return nil, err
	}
	// opusenc 内部缓冲会被下一帧覆盖，这里从 slab 切出独立区域并复制，
	// 返回的切片归调用方所有，可安全放入异步队列。
	n := len(encoded)
	if n == 0 {
		return []byte{}, nil
	}
	if len(e.slab) < n {
		size := frameSlabSize
		if n > size {
			size = n
		}
		e.slab = make([]byte, size)
	}
	out := e.slab[:n:n] // 限制 cap，防止调用方 append 覆盖同一 slab 的后续帧
	copy(out, encoded)
	e.slab = e.slab[n:]
	return out, nil
}

func (e *OpusEncoder) FrameSize() int {
	return e.frameSize * 2
}

func (e *OpusEncoder) Close() {
	e.enc.Close()
	e.slab = nil
}

func (e *OpusEncoder) fillPCM(pcm []byte) {
	samples := len(pcm) / 2
	if samples > e.frameSize {
		samples = e.frameSize
	}
	dst := e.pcm16[:samples]
	for i := range dst {
		dst[i] = int16(pcm[i*2]) | int16(pcm[i*2+1])<<8
	}
	clear(e.pcm16[samples:])
}
