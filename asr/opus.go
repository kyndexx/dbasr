package asr

import "online_asr_go/opusenc"

type OpusEncoder struct {
	enc        *opusenc.Encoder
	sampleRate int
	channels   int
	frameSize  int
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
	}, nil
}

func (e *OpusEncoder) Encode(pcm []byte) ([]byte, error) {
	pcm16 := pcmToInt16(pcm, e.frameSize)
	return e.enc.Encode(pcm16)
}

func (e *OpusEncoder) FrameSize() int {
	return e.frameSize * 2
}

func (e *OpusEncoder) Close() {
	e.enc.Close()
}

func pcmToInt16(pcm []byte, frameSize int) []int16 {
	samples := len(pcm) / 2
	if samples < frameSize {
		padded := make([]int16, frameSize)
		for i := 0; i < samples && i < frameSize; i++ {
			padded[i] = int16(pcm[i*2]) | int16(pcm[i*2+1])<<8
		}
		return padded
	}
	pcm16 := make([]int16, frameSize)
	for i := 0; i < frameSize; i++ {
		pcm16[i] = int16(pcm[i*2]) | int16(pcm[i*2+1])<<8
	}
	return pcm16
}
