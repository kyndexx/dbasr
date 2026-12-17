package audio

import "fmt"

// Target pipeline format constants: 16 kHz mono signed 16-bit little-endian
// PCM in 20 ms (320-sample / 640-byte) frames.
const (
	TargetSampleRate      = 16000
	TargetChannels        = 1
	TargetFrameDurationMs = 20
	TargetFrameSamples    = TargetSampleRate * TargetFrameDurationMs / 1000
	TargetFrameBytes      = TargetFrameSamples * TargetChannels * 2
)

// PCM16MixFormat builds a MixFormat for PCM16LE input with the given rate and
// channel count (useful for platform capture adapters feeding FrameConverter).
func PCM16MixFormat(sampleRate, channels int) MixFormat {
	if channels < 1 {
		channels = 1
	}
	blockAlign := channels * 2
	return MixFormat{
		FormatTag:     WaveFormatTagPCM,
		Channels:      channels,
		SampleRate:    sampleRate,
		BlockAlign:    blockAlign,
		FrameStride:   blockAlign,
		SampleStride:  2,
		BitsPerSample: 16,
	}
}

// FrameConverter converts arbitrary PCM chunks (any supported MixFormat
// sample rate/channel count/encoding) into the engine's fixed 20 ms 16 kHz
// mono s16le frames. Feed accepts arbitrary byte boundaries, buffers partial
// input frames, downmixes with DecodeMixToMono, resamples with
// StreamingResampler when needed, and emits 640-byte frames via
// EncodeFramePCM16.
//
// Partial-tail semantics: Feed only emits complete 20 ms target frames. Any
// incomplete source frame bytes and any trailing target samples shorter than
// one target frame (pending < TargetFrameSamples) are retained internally
// across subsequent Feed calls. There is currently no Flush method: when the
// input stream ends the caller drops the final partial frame (< 1 target
// frame), and Reset discards both partial source bytes and pending target
// samples/resampler state immediately.
type FrameConverter struct {
	format    MixFormat
	raw       []byte
	direct    bool
	resampler *StreamingResampler
	pending   []int16
}

// NewFrameConverter validates format completely and creates a streaming
// converter. Malformed formats (inconsistent tag/float/bits, bad strides,
// block-align mismatch, unsupported encoding) return an error and never panic.
func NewFrameConverter(format MixFormat) (*FrameConverter, error) {
	if err := validateMixFormat(format); err != nil {
		return nil, fmt.Errorf("audio: invalid input frame format %+v: %w", format, err)
	}
	c := &FrameConverter{
		format: format,
		direct: format.SampleRate == TargetSampleRate,
	}
	if !c.direct {
		c.resampler = NewStreamingResampler(format.SampleRate, TargetSampleRate)
	}
	return c, nil
}

// Reset clears buffered input/output samples and resampler state.
func (c *FrameConverter) Reset() {
	c.raw = nil
	c.pending = nil
	if c.resampler != nil {
		c.resampler.Reset()
	}
}

// Feed consumes a chunk of raw PCM bytes and returns any completed 20 ms
// 16 kHz mono s16le frames. Chunk boundaries may split samples or frames.
func (c *FrameConverter) Feed(chunk []byte) ([][]byte, error) {
	if len(chunk) == 0 {
		return nil, nil
	}
	c.raw = append(c.raw, chunk...)
	frames := len(c.raw) / c.format.FrameStride
	if frames == 0 {
		return nil, nil
	}
	consume := frames * c.format.FrameStride
	mono, err := DecodeMixToMono(c.raw[:consume], frames, c.format)
	remaining := len(c.raw) - consume
	copy(c.raw, c.raw[consume:])
	c.raw = c.raw[:remaining]
	if err != nil {
		return nil, err
	}
	if !c.direct {
		mono = c.resampler.Process(mono)
	}
	c.pending = AppendPCM16Mono(c.pending, mono)
	var out [][]byte
	for len(c.pending) >= TargetFrameSamples {
		out = append(out, EncodeFramePCM16(c.pending[:TargetFrameSamples], TargetChannels))
		c.pending = c.pending[TargetFrameSamples:]
	}
	return out, nil
}
