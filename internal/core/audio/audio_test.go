package audio

import (
	"encoding/binary"
	"math"
	"testing"
)

func putU16(b []byte, off int, v uint16) { binary.LittleEndian.PutUint16(b[off:off+2], v) }
func putU32(b []byte, off int, v uint32) { binary.LittleEndian.PutUint32(b[off:off+4], v) }

func buildPCM16Format(channels int, rate int) []byte {
	align := channels * 2
	b := make([]byte, 18)
	putU16(b, 0, WaveFormatTagPCM)
	putU16(b, 2, uint16(channels))
	putU32(b, 4, uint32(rate))
	putU32(b, 8, uint32(rate*align))
	putU16(b, 12, uint16(align))
	putU16(b, 14, 16)
	putU16(b, 16, 0)
	return b
}

func buildExtensibleFormat(channels, rate, bits int, subTag uint32) []byte {
	align := channels * (bits / 8)
	b := make([]byte, 40)
	putU16(b, 0, WaveFormatTagExtensible)
	putU16(b, 2, uint16(channels))
	putU32(b, 4, uint32(rate))
	putU32(b, 8, uint32(rate*align))
	putU16(b, 12, uint16(align))
	putU16(b, 14, uint16(bits))
	putU16(b, 16, 22)
	putU16(b, 18, uint16(bits)) // wValidBitsPerSample
	putU32(b, 20, 3)            // dwChannelMask
	putU32(b, 24, subTag)       // SubFormat Data1
	// Data2=0, Data3=0x0010, Data4=8000 00AA 0038 9B71
	b[30] = 0x10
	copy(b[32:40], []byte{0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71})
	return b
}

func TestParseWaveFormat(t *testing.T) {
	pcm := buildPCM16Format(2, 44100)
	f, err := ParseWaveFormatBytes(pcm)
	if err != nil {
		t.Fatalf("parse PCM16: %v", err)
	}
	if f.Channels != 2 || f.SampleRate != 44100 || f.BitsPerSample != 16 || f.IsFloat ||
		f.FrameStride != 4 || f.SampleStride != 2 {
		t.Fatalf("unexpected PCM format: %+v", f)
	}

	extFloat := buildExtensibleFormat(2, 48000, 32, WaveFormatTagIEEEFloat)
	f, err = ParseWaveFormatBytes(extFloat)
	if err != nil {
		t.Fatalf("parse extensible float: %v", err)
	}
	if f.Channels != 2 || f.SampleRate != 48000 || f.BitsPerSample != 32 || !f.IsFloat ||
		f.FrameStride != 8 || f.SampleStride != 4 {
		t.Fatalf("unexpected extensible float format: %+v", f)
	}

	extPCM := buildExtensibleFormat(1, 16000, 24, WaveFormatTagPCM)
	f, err = ParseWaveFormatBytes(extPCM)
	if err != nil {
		t.Fatalf("parse extensible PCM24: %v", err)
	}
	if f.Channels != 1 || f.IsFloat || f.BitsPerSample != 24 || f.FrameStride != 3 {
		t.Fatalf("unexpected extensible PCM format: %+v", f)
	}

	badTag := buildPCM16Format(1, 16000)
	putU16(badTag, 0, 2) // ADPCM
	if _, err := ParseWaveFormatBytes(badTag); err == nil {
		t.Fatal("expected error for unsupported format tag")
	}
	badSub := buildExtensibleFormat(2, 48000, 32, 0x99)
	if _, err := ParseWaveFormatBytes(badSub); err == nil {
		t.Fatal("expected error for unsupported extensible subformat")
	}
	if _, err := ParseWaveFormatBytes(pcm[:12]); err == nil {
		t.Fatal("expected error for truncated format")
	}
}

func TestDecodeMixToMono(t *testing.T) {
	t.Run("float32 stereo", func(t *testing.T) {
		raw := make([]byte, 2*8)
		putFloat32 := func(off int, v float32) { binary.LittleEndian.PutUint32(raw[off:off+4], math.Float32bits(v)) }
		putFloat32(0, 0.5)
		putFloat32(4, 0.1)
		putFloat32(8, -0.5)
		putFloat32(12, -0.1)
		f := MixFormat{
			FormatTag:     WaveFormatTagIEEEFloat,
			Channels:      2,
			SampleRate:    48000,
			BlockAlign:    8,
			FrameStride:   8,
			SampleStride:  4,
			BitsPerSample: 32,
			IsFloat:       true,
		}
		mono, err := DecodeMixToMono(raw, 2, f)
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(mono) != 2 || math.Abs(mono[0]-0.3) > 1e-6 || math.Abs(mono[1]+0.3) > 1e-6 {
			t.Fatalf("mono = %v, want [0.3 -0.3]", mono)
		}
	})

	t.Run("int16 stereo and NaN", func(t *testing.T) {
		raw := make([]byte, 2*4)
		putU16(raw, 0, 0x4000) // L 0.5
		putU16(raw, 2, 0)      // R 0
		putU16(raw, 4, 0)
		putU16(raw, 6, 0x8000) // R -1
		f := PCM16MixFormat(16000, 2)
		mono, err := DecodeMixToMono(raw, 2, f)
		if err != nil {
			t.Fatalf("decode: %v", err)
		}
		if math.Abs(mono[0]-0.25) > 1e-6 || math.Abs(mono[1]+0.5) > 1e-6 {
			t.Fatalf("mono = %v, want [0.25 -0.5]", mono)
		}

		fraw := make([]byte, 8)
		binary.LittleEndian.PutUint32(fraw[0:4], math.Float32bits(float32(math.NaN())))
		binary.LittleEndian.PutUint32(fraw[4:8], math.Float32bits(0.5))
		ff := MixFormat{
			FormatTag:     WaveFormatTagIEEEFloat,
			Channels:      2,
			SampleRate:    48000,
			BlockAlign:    8,
			FrameStride:   8,
			SampleStride:  4,
			BitsPerSample: 32,
			IsFloat:       true,
		}
		mono, err = DecodeMixToMono(fraw, 1, ff)
		if err != nil || len(mono) != 1 || mono[0] != 0.25 {
			t.Fatalf("NaN decode = %v, %v; want [0.25]", mono, err)
		}
	})

	t.Run("int24 and errors", func(t *testing.T) {
		raw := []byte{0x00, 0x00, 0x80} // -8388608
		f := MixFormat{
			FormatTag:     WaveFormatTagPCM,
			Channels:      1,
			SampleRate:    16000,
			BlockAlign:    3,
			FrameStride:   3,
			SampleStride:  3,
			BitsPerSample: 24,
		}
		mono, err := DecodeMixToMono(raw, 1, f)
		if err != nil || len(mono) != 1 || math.Abs(mono[0]+1.0) > 1e-6 {
			t.Fatalf("int24 decode = %v, %v", mono, err)
		}
		if _, err := DecodeMixToMono(raw[:2], 1, f); err == nil {
			t.Fatal("expected short buffer error")
		}
	})
}

func TestFloatToPCM16(t *testing.T) {
	cases := []struct {
		in   float64
		want int16
	}{
		{0, 0},
		{1.0, 32767},
		{2.0, 32767},
		{-1.0, -32768},
		{-2.0, -32768},
		{0.5, 16384},
		{-0.5, -16384},
		{math.NaN(), 0},
		{math.Inf(1), 0},
	}
	for _, c := range cases {
		if got := FloatToPCM16(c.in); got != c.want {
			t.Errorf("FloatToPCM16(%v) = %d, want %d", c.in, got, c.want)
		}
	}
}

func rms(samples []float64) float64 {
	if len(samples) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range samples {
		sum += v * v
	}
	return math.Sqrt(sum / float64(len(samples)))
}

func goertzelPower(samples []float64, sampleRate int, freq float64) float64 {
	w := 2 * math.Pi * freq / float64(sampleRate)
	coeff := 2 * math.Cos(w)
	var s0, s1, s2 float64
	for _, x := range samples {
		s0 = x + coeff*s1 - s2
		s2 = s1
		s1 = s0
	}
	return s1*s1 + s2*s2 - coeff*s1*s2
}

func sine(n, sampleRate int, freq, amp float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = amp * math.Sin(2*math.Pi*freq*float64(i)/float64(sampleRate))
	}
	return out
}

func feedChunks(r *StreamingResampler, in []float64, chunk int) []float64 {
	var out []float64
	for i := 0; i < len(in); i += chunk {
		end := i + chunk
		if end > len(in) {
			end = len(in)
		}
		out = append(out, r.Process(in[i:end])...)
	}
	return out
}

func TestResamplerDownsample48kTo16k(t *testing.T) {
	in := sine(48000, 48000, 1000, 0.8)
	r := NewStreamingResampler(48000, 16000)
	out := feedChunks(r, in, 480)
	if len(out) < 15950 || len(out) > 16010 {
		t.Fatalf("downsample output count = %d, want ~16000", len(out))
	}
	mid := out[400 : len(out)-400]
	if got := rms(mid); math.Abs(got-0.8/math.Sqrt2) > 0.05 {
		t.Fatalf("downsample RMS = %.4f, want ~0.5657", got)
	}
	p1k := goertzelPower(mid[:4096], 16000, 1000)
	p5k := goertzelPower(mid[:4096], 16000, 5000)
	if p5k > p1k*1e-3 {
		t.Fatalf("unexpected 5kHz energy: 1k=%.3g 5k=%.3g", p1k, p5k)
	}
}

func TestResamplerDownsample44k1To16k(t *testing.T) {
	in := sine(44100, 44100, 1000, 0.5)
	r := NewStreamingResampler(44100, 16000)
	out := feedChunks(r, in, 441)
	if len(out) < 15880 || len(out) > 16010 {
		t.Fatalf("44.1k->16k output count = %d, want ~16000", len(out))
	}
	mid := out[400 : len(out)-400]
	if got := rms(mid); math.Abs(got-0.5/math.Sqrt2) > 0.05 {
		t.Fatalf("44.1k->16k RMS = %.4f, want ~0.3536", got)
	}
}

func TestResamplerAntiAlias(t *testing.T) {
	// 12kHz 高于 16kHz 输出的 Nyquist（8kHz），降采样时须被低通滤除。
	in := sine(48000, 48000, 12000, 1.0)
	r := NewStreamingResampler(48000, 16000)
	out := feedChunks(r, in, 480)
	mid := out[200 : len(out)-200]
	if got := rms(mid); got > 0.1 {
		t.Fatalf("aliased 12kHz RMS = %.4f, want strongly attenuated", got)
	}
}

func TestResamplerUpsample16kTo48k(t *testing.T) {
	in := sine(16000, 16000, 1000, 0.8)
	r := NewStreamingResampler(16000, 48000)
	out := feedChunks(r, in, 320)
	if len(out) < 47900 || len(out) > 48010 {
		t.Fatalf("upsample output count = %d, want ~48000", len(out))
	}
	mid := out[1000 : len(out)-1000]
	if got := rms(mid); math.Abs(got-0.8/math.Sqrt2) > 0.05 {
		t.Fatalf("upsample RMS = %.4f, want ~0.5657", got)
	}
	p1k := goertzelPower(mid[:8192], 48000, 1000)
	p4k := goertzelPower(mid[:8192], 48000, 4000)
	if p4k > p1k*1e-3 {
		t.Fatalf("unexpected 4kHz image: 1k=%.3g 4k=%.3g", p1k, p4k)
	}
}

func TestResamplerProcessSilence(t *testing.T) {
	r := NewStreamingResampler(48000, 16000)
	// 首次送入非零再送入静音，应产生静音输出而非错误或 NaN。
	_ = r.Process(sine(480, 48000, 1000, 1.0))
	out := r.ProcessSilence(480)
	if len(out) < 150 || len(out) > 165 {
		t.Fatalf("silence output count = %d, want ~160", len(out))
	}
	for i, v := range out {
		if math.IsNaN(v) {
			t.Fatalf("silence output[%d] is NaN", i)
		}
	}
	tail := out[len(out)-100:]
	if got := rms(tail); got > 1e-6 {
		t.Fatalf("silence tail RMS = %.6f, want 0", got)
	}
}

func TestEncodeFramePCM16(t *testing.T) {
	frame := EncodeFramePCM16([]int16{32767, -32768, 0}, 1)
	want := []byte{0xFF, 0x7F, 0x00, 0x80, 0x00, 0x00}
	if len(frame) != len(want) {
		t.Fatalf("frame len = %d, want %d", len(frame), len(want))
	}
	for i := range want {
		if frame[i] != want[i] {
			t.Fatalf("frame = %v, want %v", frame, want)
		}
	}
	stereo := EncodeFramePCM16([]int16{0x1234}, 2)
	if len(stereo) != 4 || stereo[0] != 0x34 || stereo[1] != 0x12 || stereo[2] != 0x34 || stereo[3] != 0x12 {
		t.Fatalf("stereo frame = %v", stereo)
	}
}
