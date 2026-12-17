package audio

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"
)

func testSineInterleavedS16(sampleRate, channels, frames int, freq, amp float64) []byte {
	out := make([]byte, frames*channels*2)
	off := 0
	for i := 0; i < frames; i++ {
		v := int16(amp * 32768.0 * math.Sin(2*math.Pi*freq*float64(i)/float64(sampleRate)))
		for c := 0; c < channels; c++ {
			binary.LittleEndian.PutUint16(out[off:off+2], uint16(v))
			off += 2
		}
	}
	return out
}

func testSineInterleavedF32(sampleRate, channels, frames int, freq, amp float64) []byte {
	out := make([]byte, frames*channels*4)
	off := 0
	for i := 0; i < frames; i++ {
		v := float32(amp * math.Sin(2*math.Pi*freq*float64(i)/float64(sampleRate)))
		bits := math.Float32bits(v)
		for c := 0; c < channels; c++ {
			binary.LittleEndian.PutUint32(out[off:off+4], bits)
			off += 4
		}
	}
	return out
}

func feedConverterChunks(conv *FrameConverter, raw []byte, chunk int) ([][]byte, error) {
	var frames [][]byte
	for i := 0; i < len(raw); i += chunk {
		end := i + chunk
		if end > len(raw) {
			end = len(raw)
		}
		got, err := conv.Feed(raw[i:end])
		if err != nil {
			return nil, err
		}
		frames = append(frames, got...)
	}
	return frames, nil
}

func assertTargetFrames(t *testing.T, frames [][]byte) {
	t.Helper()
	for i, f := range frames {
		if len(f) != TargetFrameBytes {
			t.Fatalf("frame %d len = %d, want %d", i, len(f), TargetFrameBytes)
		}
	}
}

func TestFrameConverterDirect16kArbitraryChunks(t *testing.T) {
	format := PCM16MixFormat(16000, 1)
	conv, err := NewFrameConverter(format)
	if err != nil {
		t.Fatalf("NewFrameConverter: %v", err)
	}
	// Three complete frames, fed with boundaries splitting samples and frames.
	raw := testSineInterleavedS16(16000, 1, TargetFrameSamples*3, 440, 12000)
	got, err := feedConverterChunks(conv, raw, 73)
	if err != nil {
		t.Fatalf("Feed: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("frame count = %d, want 3", len(got))
	}
	assertTargetFrames(t, got)
	var joined []byte
	for _, f := range got {
		joined = append(joined, f...)
	}
	if string(joined) != string(raw) {
		t.Fatal("direct 16k conversion changed samples")
	}
}

func TestFrameConverter48kStereoPCM16(t *testing.T) {
	format := PCM16MixFormat(48000, 2)
	conv, err := NewFrameConverter(format)
	if err != nil {
		t.Fatalf("NewFrameConverter: %v", err)
	}
	raw := testSineInterleavedS16(48000, 2, 48000, 1000, 0.8)
	var got [][]byte
	for i := 0; i < len(raw); i += 997 {
		end := i + 997
		if end > len(raw) {
			end = len(raw)
		}
		frames, err := conv.Feed(raw[i:end])
		if err != nil {
			t.Fatalf("Feed: %v", err)
		}
		got = append(got, frames...)
	}
	if len(got) < 48 || len(got) > 50 {
		t.Fatalf("frame count = %d, want ~50 (1s @ 20ms)", len(got))
	}
	assertTargetFrames(t, got)
	// Check mid-stream RMS is close to 0.8/sqrt(2) (RMS*4 clamped to 1 in pcmLevel; check raw samples).
	var sum float64
	var n int
	for _, f := range got[5 : len(got)-5] {
		for i := 0; i+1 < len(f); i += 2 {
			v := float64(int16(binary.LittleEndian.Uint16(f[i:i+2]))) / 32768.0
			sum += v * v
			n++
		}
	}
	rms := math.Sqrt(sum / float64(n))
	if math.Abs(rms-0.8/math.Sqrt2) > 0.06 {
		t.Fatalf("rms = %.4f, want ~0.5657", rms)
	}
}

func TestFrameConverter48kStereoFloat32(t *testing.T) {
	format := MixFormat{
		FormatTag:     WaveFormatTagIEEEFloat,
		Channels:      2,
		SampleRate:    48000,
		BlockAlign:    8,
		FrameStride:   8,
		SampleStride:  4,
		BitsPerSample: 32,
		IsFloat:       true,
	}
	conv, err := NewFrameConverter(format)
	if err != nil {
		t.Fatalf("NewFrameConverter: %v", err)
	}
	raw := testSineInterleavedF32(48000, 2, 48000, 1000, 0.5)
	got, err := feedConverterChunks(conv, raw, 1003)
	if err != nil {
		t.Fatalf("Feed: %v", err)
	}
	if len(got) < 48 || len(got) > 50 {
		t.Fatalf("frame count = %d, want ~50", len(got))
	}
	assertTargetFrames(t, got)
	// 0.5 amplitude sine -> 0.5/sqrt(2) ≈ 0.3536 RMS.
	var sum float64
	var n int
	for _, f := range got[5 : len(got)-5] {
		for i := 0; i+1 < len(f); i += 2 {
			v := float64(int16(binary.LittleEndian.Uint16(f[i:i+2]))) / 32768.0
			sum += v * v
			n++
		}
	}
	rms := math.Sqrt(sum / float64(n))
	if math.Abs(rms-0.5/math.Sqrt2) > 0.05 {
		t.Fatalf("rms = %.4f, want ~0.3536", rms)
	}
}

func TestFrameConverter44k1MonoPCM16(t *testing.T) {
	format := PCM16MixFormat(44100, 1)
	conv, err := NewFrameConverter(format)
	if err != nil {
		t.Fatalf("NewFrameConverter: %v", err)
	}
	raw := testSineInterleavedS16(44100, 1, 44100, 1000, 0.5)
	got, err := feedConverterChunks(conv, raw, 441) // also test boundaries at exact period chunks
	if err != nil {
		t.Fatalf("Feed: %v", err)
	}
	if len(got) < 48 || len(got) > 50 {
		t.Fatalf("frame count = %d, want ~50 (1s @ 20ms)", len(got))
	}
	assertTargetFrames(t, got)
	var sum float64
	var n int
	for _, f := range got[5 : len(got)-5] {
		for i := 0; i+1 < len(f); i += 2 {
			v := float64(int16(binary.LittleEndian.Uint16(f[i:i+2]))) / 32768.0
			sum += v * v
			n++
		}
	}
	rms := math.Sqrt(sum / float64(n))
	if math.Abs(rms-0.5/math.Sqrt2) > 0.05 {
		t.Fatalf("rms = %.4f, want ~0.3536", rms)
	}
}

func TestFrameConverterValidationAndReset(t *testing.T) {
	if _, err := NewFrameConverter(MixFormat{}); err == nil {
		t.Fatal("expected error for invalid format")
	}
	conv, err := NewFrameConverter(PCM16MixFormat(16000, 1))
	if err != nil {
		t.Fatalf("NewFrameConverter: %v", err)
	}
	raw := make([]byte, TargetFrameBytes+100)
	got, err := conv.Feed(raw)
	if err != nil || len(got) != 1 {
		t.Fatalf("Feed = %d/%v, want 1/nil", len(got), err)
	}
	conv.Reset()
	raw = make([]byte, TargetFrameBytes)
	got, err = conv.Feed(raw)
	if err != nil || len(got) != 1 {
		t.Fatalf("Feed after reset = %d/%v, want 1/nil", len(got), err)
	}
}

func malformedMixFormats() []struct {
	name   string
	format MixFormat
} {
	base := PCM16MixFormat(16000, 1)
	withBase := func(mutate func(*MixFormat)) MixFormat {
		f := base
		mutate(&f)
		return f
	}
	return []struct {
		name   string
		format MixFormat
	}{
		{
			name:   "zero format",
			format: MixFormat{},
		},
		{
			// Reviewer repro: valid-looking fields but frame stride too small for 2 channels.
			name: "stride too small for stereo 16-bit",
			format: MixFormat{
				FormatTag:     WaveFormatTagPCM,
				Channels:      2,
				SampleRate:    48000,
				BlockAlign:    2,
				FrameStride:   2,
				SampleStride:  2,
				BitsPerSample: 16,
			},
		},
		{
			name:   "missing format tag",
			format: withBase(func(f *MixFormat) { f.FormatTag = 0 }),
		},
		{
			name:   "unsupported format tag",
			format: withBase(func(f *MixFormat) { f.FormatTag = 2 }),
		},
		{
			name:   "extensible tag unresolved",
			format: withBase(func(f *MixFormat) { f.FormatTag = WaveFormatTagExtensible }),
		},
		{
			name:   "PCM tag with float flag",
			format: withBase(func(f *MixFormat) { f.IsFloat = true }),
		},
		{
			name: "float tag without float flag",
			format: MixFormat{
				FormatTag:     WaveFormatTagIEEEFloat,
				Channels:      1,
				SampleRate:    48000,
				BlockAlign:    4,
				FrameStride:   4,
				SampleStride:  4,
				BitsPerSample: 32,
				IsFloat:       false,
			},
		},
		{
			name:   "unsupported PCM bit width",
			format: withBase(func(f *MixFormat) { f.BitsPerSample = 12 }),
		},
		{
			name: "unsupported float bit width",
			format: MixFormat{
				FormatTag:     WaveFormatTagIEEEFloat,
				Channels:      1,
				SampleRate:    48000,
				BlockAlign:    2,
				FrameStride:   2,
				SampleStride:  2,
				BitsPerSample: 16,
				IsFloat:       true,
			},
		},
		{
			name:   "zero channels",
			format: withBase(func(f *MixFormat) { f.Channels = 0 }),
		},
		{
			name:   "zero sample rate",
			format: withBase(func(f *MixFormat) { f.SampleRate = 0 }),
		},
		{
			name:   "negative sample rate",
			format: withBase(func(f *MixFormat) { f.SampleRate = -48000 }),
		},
		{
			name:   "zero block align",
			format: withBase(func(f *MixFormat) { f.BlockAlign = 0 }),
		},
		{
			name:   "zero frame stride",
			format: withBase(func(f *MixFormat) { f.FrameStride = 0 }),
		},
		{
			name:   "zero sample stride",
			format: withBase(func(f *MixFormat) { f.SampleStride = 0 }),
		},
		{
			name:   "sample stride smaller than sample bytes",
			format: withBase(func(f *MixFormat) { f.SampleStride = 1 }),
		},
		{
			name:   "sample stride exceeds frame stride",
			format: withBase(func(f *MixFormat) { f.SampleStride = 4 }),
		},
		{
			name:   "block align mismatches frame stride",
			format: withBase(func(f *MixFormat) { f.BlockAlign = 4 }),
		},
		{
			name: "frame stride too small for three channels",
			format: MixFormat{
				FormatTag:     WaveFormatTagPCM,
				Channels:      3,
				SampleRate:    48000,
				BlockAlign:    4,
				FrameStride:   4,
				SampleStride:  2,
				BitsPerSample: 16,
			},
		},
	}
}

func TestFrameConverterRejectsMalformedFormats(t *testing.T) {
	for _, tc := range malformedMixFormats() {
		t.Run(tc.name, func(t *testing.T) {
			if conv, err := NewFrameConverter(tc.format); err == nil || conv != nil {
				t.Fatalf("NewFrameConverter(%+v) = (%v, %v), want nil,error", tc.format, conv, err)
			}
		})
	}
}

func TestFrameConverterAcceptsValidFormatVariants(t *testing.T) {
	valid := []struct {
		name   string
		format MixFormat
	}{
		{"pcm16 mono 16k", PCM16MixFormat(16000, 1)},
		{"pcm16 stereo 48k", PCM16MixFormat(48000, 2)},
		{"pcm16 stereo 44.1k", PCM16MixFormat(44100, 2)},
		{"pcm24 in 32-bit container", MixFormat{
			FormatTag:     WaveFormatTagPCM,
			Channels:      2,
			SampleRate:    48000,
			BlockAlign:    8,
			FrameStride:   8,
			SampleStride:  4,
			BitsPerSample: 24,
		}},
		{"pcm32 mono", MixFormat{
			FormatTag:     WaveFormatTagPCM,
			Channels:      1,
			SampleRate:    48000,
			BlockAlign:    4,
			FrameStride:   4,
			SampleStride:  4,
			BitsPerSample: 32,
		}},
		{"pcm8 stereo", MixFormat{
			FormatTag:     WaveFormatTagPCM,
			Channels:      2,
			SampleRate:    16000,
			BlockAlign:    2,
			FrameStride:   2,
			SampleStride:  1,
			BitsPerSample: 8,
		}},
		{"ieee float32 stereo 48k", MixFormat{
			FormatTag:     WaveFormatTagIEEEFloat,
			Channels:      2,
			SampleRate:    48000,
			BlockAlign:    8,
			FrameStride:   8,
			SampleStride:  4,
			BitsPerSample: 32,
			IsFloat:       true,
		}},
		{"ieee float64 mono 48k", MixFormat{
			FormatTag:     WaveFormatTagIEEEFloat,
			Channels:      1,
			SampleRate:    48000,
			BlockAlign:    8,
			FrameStride:   8,
			SampleStride:  8,
			BitsPerSample: 64,
			IsFloat:       true,
		}},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			conv, err := NewFrameConverter(tc.format)
			if err != nil {
				t.Fatalf("NewFrameConverter(%+v): %v", tc.format, err)
			}
			// Feed 100 ms of silence; valid formats must emit target-sized frames.
			raw := make([]byte, tc.format.SampleRate/10*tc.format.FrameStride)
			got, err := conv.Feed(raw)
			if err != nil {
				t.Fatalf("Feed: %v", err)
			}
			if len(got) == 0 {
				t.Fatalf("Feed produced no frames for %+v", tc.format)
			}
			assertTargetFrames(t, got)
		})
	}
}

func TestDecodeMixToMonoRejectsMalformedFormats(t *testing.T) {
	raw := make([]byte, 64)
	for _, tc := range malformedMixFormats() {
		t.Run(tc.name, func(t *testing.T) {
			mono, err := DecodeMixToMono(raw, 1, tc.format)
			if err == nil || mono != nil {
				t.Fatalf("DecodeMixToMono(%+v) = (%v, %v), want nil,error", tc.format, mono, err)
			}
		})
	}
	valid := PCM16MixFormat(16000, 1)
	if mono, err := DecodeMixToMono(raw, 0, valid); err != nil || mono != nil {
		t.Fatalf("DecodeMixToMono(0 frames) = (%v, %v), want nil,nil", mono, err)
	}
	if _, err := DecodeMixToMono(raw, 1, MixFormat{}); err == nil {
		t.Fatal("invalid format with zero frames should still return error")
	}
}

func TestFrameConverterPartialTailRetainedAndDroppedOnReset(t *testing.T) {
	t.Run("partial target samples retained across Feed chunks", func(t *testing.T) {
		conv, err := NewFrameConverter(PCM16MixFormat(16000, 1))
		if err != nil {
			t.Fatalf("NewFrameConverter: %v", err)
		}
		raw := make([]byte, TargetFrameBytes)
		for i := range raw {
			raw[i] = byte(i)
		}
		got, err := conv.Feed(raw[:TargetFrameBytes-2]) // 319 samples -> partial target frame
		if err != nil || len(got) != 0 {
			t.Fatalf("first Feed = %d/%v, want 0/nil", len(got), err)
		}
		got, err = conv.Feed(raw[TargetFrameBytes-2:]) // final 2 bytes complete the frame
		if err != nil || len(got) != 1 || !bytes.Equal(got[0], raw) {
			t.Fatalf("second Feed = %d/%v, want 1 frame matching input", len(got), err)
		}
	})

	t.Run("partial source bytes retained across odd chunk split", func(t *testing.T) {
		conv, err := NewFrameConverter(PCM16MixFormat(16000, 1))
		if err != nil {
			t.Fatalf("NewFrameConverter: %v", err)
		}
		raw := make([]byte, TargetFrameBytes)
		for i := range raw {
			raw[i] = byte(255 - i)
		}
		got, err := conv.Feed(raw[:301]) // 150 samples + 1 leftover byte
		if err != nil || len(got) != 0 {
			t.Fatalf("first Feed = %d/%v, want 0/nil", len(got), err)
		}
		got, err = conv.Feed(raw[301:])
		if err != nil || len(got) != 1 || !bytes.Equal(got[0], raw) {
			t.Fatalf("second Feed = %d/%v, want 1 frame matching input", len(got), err)
		}
	})

	t.Run("Reset drops partial tail and pending samples", func(t *testing.T) {
		conv, err := NewFrameConverter(PCM16MixFormat(16000, 1))
		if err != nil {
			t.Fatalf("NewFrameConverter: %v", err)
		}
		// One full frame plus an incomplete source frame tail.
		withTail := make([]byte, TargetFrameBytes+100)
		for i := range withTail {
			withTail[i] = 0x5a
		}
		got, err := conv.Feed(withTail)
		if err != nil || len(got) != 1 {
			t.Fatalf("Feed with tail = %d/%v, want 1/nil", len(got), err)
		}
		conv.Reset()
		zeros := make([]byte, TargetFrameBytes)
		got, err = conv.Feed(zeros)
		if err != nil || len(got) != 1 || !bytes.Equal(got[0], zeros) {
			t.Fatalf("Feed after source-tail reset = %d/%v, want 1 zero frame", len(got), err)
		}

		// 319 pending target samples retained, then dropped by Reset.
		part := make([]byte, TargetFrameBytes-2)
		if got, err := conv.Feed(part); err != nil || len(got) != 0 {
			t.Fatalf("partial Feed = %d/%v, want 0/nil", len(got), err)
		}
		conv.Reset()
		got, err = conv.Feed(zeros)
		if err != nil || len(got) != 1 || !bytes.Equal(got[0], zeros) {
			t.Fatalf("Feed after pending reset = %d/%v, want 1 zero frame", len(got), err)
		}
	})
}
