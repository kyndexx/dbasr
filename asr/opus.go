package asr

import "online_asr_go/opusenc"

type OpusEncoder struct {
	enc        *opusenc.Encoder
	sampleRate int
	channels   int
	frameSize  int
	pcm16      []int16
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
	// opusenc 内部缓冲会被下一帧覆盖，这里复制出独立切片供异步队列持有。
	out := make([]byte, len(encoded))
	copy(out, encoded)
	return out, nil
}

func (e *OpusEncoder) FrameSize() int {
	return e.frameSize * 2
}

func (e *OpusEncoder) Close() {
	e.enc.Close()
}

func (e *OpusEncoder) fillPCM(pcm []byte) {
	samples := len(pcm) / 2
	if samples > e.frameSize {
		samples = e.frameSize
	}
	for i := 0; i < samples; i++ {
		e.pcm16[i] = int16(pcm[i*2]) | int16(pcm[i*2+1])<<8
	}
	for i := samples; i < e.frameSize; i++ {
		e.pcm16[i] = 0
	}
}
