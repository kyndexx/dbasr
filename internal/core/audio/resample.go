package audio

import (
	"encoding/binary"
	"fmt"
	"math"
)

const (
	WaveFormatTagPCM        = 1
	WaveFormatTagIEEEFloat  = 3
	WaveFormatTagExtensible = 0xFFFE
)

// MixFormat 是从 WASAPI GetMixFormat 解析出的混音格式（纯值类型，便于单测）。
type MixFormat struct {
	FormatTag     uint16
	Channels      int
	SampleRate    int
	BlockAlign    int
	FrameStride   int
	SampleStride  int
	BitsPerSample int
	IsFloat       bool
}

// ParseWaveFormatBytes 解析 WAVEFORMATEX / WAVEFORMATEXTENSIBLE 原始字节。
// Windows 头文件中 WAVEFORMATEX 按 1 字节紧凑对齐（18 字节），
// WAVEFORMATEXTENSIBLE 的 SubFormat GUID 位于偏移 24。
func ParseWaveFormatBytes(b []byte) (MixFormat, error) {
	var f MixFormat
	if len(b) < 18 {
		return f, fmt.Errorf("mic: WAVEFORMATEX too short (%d bytes)", len(b))
	}
	u16 := func(off int) uint16 { return binary.LittleEndian.Uint16(b[off : off+2]) }
	u32 := func(off int) uint32 { return binary.LittleEndian.Uint32(b[off : off+4]) }

	tag := u16(0)
	f.Channels = int(u16(2))
	f.SampleRate = int(u32(4))
	f.BlockAlign = int(u16(12))
	f.BitsPerSample = int(u16(14))
	cbSize := int(u16(16))

	if f.Channels <= 0 || f.SampleRate <= 0 || f.BlockAlign <= 0 || f.BitsPerSample <= 0 {
		return MixFormat{}, fmt.Errorf("mic: invalid mix format (channels=%d rate=%d blockAlign=%d bits=%d)",
			f.Channels, f.SampleRate, f.BlockAlign, f.BitsPerSample)
	}

	if tag == WaveFormatTagExtensible {
		if cbSize < 22 || len(b) < 40 {
			return MixFormat{}, fmt.Errorf("mic: truncated WAVEFORMATEXTENSIBLE (cbSize=%d, len=%d)", cbSize, len(b))
		}
		// 偏移 18: wValidBitsPerSample，20: dwChannelMask，24: SubFormat GUID (16 字节)
		subTag := binary.LittleEndian.Uint32(b[24:28])
		rest := b[28:40]
		knownGUID := rest[0] == 0x00 && rest[1] == 0x00 && rest[2] == 0x10 && rest[3] == 0x00 &&
			rest[4] == 0x80 && rest[5] == 0x00 && rest[6] == 0x00 && rest[7] == 0xAA &&
			rest[8] == 0x00 && rest[9] == 0x38 && rest[10] == 0x9B && rest[11] == 0x71
		if !knownGUID {
			return MixFormat{}, fmt.Errorf("mic: unsupported WAVEFORMATEXTENSIBLE SubFormat %x", b[24:40])
		}
		switch subTag {
		case WaveFormatTagPCM:
			tag = WaveFormatTagPCM
		case WaveFormatTagIEEEFloat:
			tag = WaveFormatTagIEEEFloat
		default:
			return MixFormat{}, fmt.Errorf("mic: unsupported WAVEFORMATEXTENSIBLE SubFormat tag %d", subTag)
		}
	}

	bytesPerSample := (f.BitsPerSample + 7) / 8
	if bytesPerSample <= 0 {
		return MixFormat{}, fmt.Errorf("mic: invalid bits per sample %d", f.BitsPerSample)
	}

	switch tag {
	case WaveFormatTagPCM:
		switch f.BitsPerSample {
		case 8, 16, 24, 32:
		default:
			return MixFormat{}, fmt.Errorf("mic: unsupported PCM mix format: %d-bit", f.BitsPerSample)
		}
	case WaveFormatTagIEEEFloat:
		f.IsFloat = true
		if f.BitsPerSample != 32 && f.BitsPerSample != 64 {
			return MixFormat{}, fmt.Errorf("mic: unsupported float mix format: %d-bit", f.BitsPerSample)
		}
	default:
		return MixFormat{}, fmt.Errorf("mic: unsupported mix format tag 0x%04X", tag)
	}
	f.FormatTag = tag

	sampleStride := bytesPerSample
	if f.BlockAlign%f.Channels == 0 {
		if s := f.BlockAlign / f.Channels; s >= bytesPerSample {
			sampleStride = s
		}
	}
	if f.BlockAlign < (f.Channels-1)*sampleStride+bytesPerSample {
		return MixFormat{}, fmt.Errorf("mic: invalid mix block align %d for %d channels", f.BlockAlign, f.Channels)
	}
	f.FrameStride = f.BlockAlign
	f.SampleStride = sampleStride
	return f, nil
}

// DecodeMixToMono 将 WASAPI 混音格式的原始字节流下混为单声道 float64（范围约 [-1,1]）。
func DecodeMixToMono(raw []byte, frames int, f MixFormat) ([]float64, error) {
	if frames <= 0 {
		return nil, nil
	}
	if f.Channels <= 0 || f.FrameStride <= 0 || f.SampleStride <= 0 {
		return nil, fmt.Errorf("mic: invalid mix format for decoding")
	}
	need := frames * f.FrameStride
	if len(raw) < need {
		return nil, fmt.Errorf("mic: audio buffer too short: got %d bytes, need %d", len(raw), need)
	}
	out := make([]float64, frames)
	invCh := 1.0 / float64(f.Channels)
	for i := 0; i < frames; i++ {
		base := i * f.FrameStride
		sum := 0.0
		for c := 0; c < f.Channels; c++ {
			off := base + c*f.SampleStride
			var v float64
			if f.IsFloat {
				switch f.BitsPerSample {
				case 32:
					v = float64(math.Float32frombits(binary.LittleEndian.Uint32(raw[off : off+4])))
				case 64:
					v = math.Float64frombits(binary.LittleEndian.Uint64(raw[off : off+8]))
				default:
					return nil, fmt.Errorf("mic: unsupported float sample width %d", f.BitsPerSample)
				}
				if math.IsNaN(v) || math.IsInf(v, 0) {
					v = 0
				}
			} else {
				switch f.BitsPerSample {
				case 8:
					v = (float64(raw[off]) - 128.0) / 128.0
				case 16:
					v = float64(int16(binary.LittleEndian.Uint16(raw[off:off+2]))) / 32768.0
				case 24:
					u := uint32(raw[off]) | uint32(raw[off+1])<<8 | uint32(raw[off+2])<<16
					if u&0x800000 != 0 {
						u |= 0xFF000000
					}
					v = float64(int32(u)) / 8388608.0
				case 32:
					v = float64(int32(binary.LittleEndian.Uint32(raw[off:off+4]))) / 2147483648.0
				default:
					return nil, fmt.Errorf("mic: unsupported PCM sample width %d", f.BitsPerSample)
				}
			}
			sum += v
		}
		out[i] = sum * invCh
	}
	return out, nil
}

func FloatToPCM16(v float64) int16 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	if v >= 1.0 {
		return 32767
	}
	if v <= -1.0 {
		return -32768
	}
	s := math.Round(v * 32768.0)
	if s > 32767 {
		s = 32767
	} else if s < -32768 {
		s = -32768
	}
	return int16(s)
}

func AppendPCM16Mono(dst []int16, mono []float64) []int16 {
	for _, v := range mono {
		dst = append(dst, FloatToPCM16(v))
	}
	return dst
}

// EncodeFramePCM16 将单声道样本编码为 16-bit signed little-endian PCM，
// 多声道输出时每个单声道样本复制到各声道（保持与 waveIn 帧长度公式一致）。
func EncodeFramePCM16(mono []int16, channels int) []byte {
	if channels < 1 {
		channels = 1
	}
	out := make([]byte, len(mono)*channels*2)
	off := 0
	for _, s := range mono {
		u := uint16(s)
		lo := byte(u)
		hi := byte(u >> 8)
		for c := 0; c < channels; c++ {
			out[off] = lo
			out[off+1] = hi
			off += 2
		}
	}
	return out
}

// StreamingResampler 是带 Blackman 窗 sinc 低通抗混叠的流式重采样器。
type StreamingResampler struct {
	ratio float64 // srcRate / dstRate
	half  float64 // 核半宽（输入采样数）
	fc    float64 // 截止频率（cycles/输入采样）
	buf   []float64
	base  int64
	pos   float64
}

func NewStreamingResampler(srcRate, dstRate int) *StreamingResampler {
	if srcRate <= 0 {
		srcRate = 1
	}
	if dstRate <= 0 {
		dstRate = 1
	}
	ratio := float64(srcRate) / float64(dstRate)
	scale := 1.0
	if ratio > 1.0 {
		scale = ratio
	}
	return &StreamingResampler{
		ratio: ratio,
		half:  12.0 * scale,
		fc:    0.48 / scale,
	}
}

func (r *StreamingResampler) Reset() {
	r.buf = nil
	r.base = 0
	r.pos = 0
}

func (r *StreamingResampler) kernel(x float64) float64 {
	if x <= -r.half || x >= r.half {
		return 0
	}
	t := 2.0 * r.fc * x
	var s float64
	if math.Abs(t) < 1e-9 {
		s = 1.0
	} else {
		p := math.Pi * t
		s = math.Sin(p) / p
	}
	u := math.Pi * x / r.half
	win := 0.42 + 0.5*math.Cos(u) + 0.08*math.Cos(2*u)
	return 2.0 * r.fc * s * win
}

func (r *StreamingResampler) Process(in []float64) []float64 {
	if len(in) == 0 {
		return nil
	}
	r.buf = append(r.buf, in...)
	return r.processAvailable()
}

func (r *StreamingResampler) ProcessSilence(frames int) []float64 {
	if frames <= 0 {
		return nil
	}
	if cap(r.buf)-len(r.buf) < frames {
		nb := make([]float64, len(r.buf)+frames)
		copy(nb, r.buf)
		r.buf = nb
	} else {
		oldLen := len(r.buf)
		r.buf = r.buf[:oldLen+frames]
		clear(r.buf[oldLen:])
	}
	return r.processAvailable()
}

func (r *StreamingResampler) processAvailable() []float64 {
	var out []float64
	for {
		iMax := int(math.Floor(r.pos + r.half))
		if int64(iMax) >= r.base+int64(len(r.buf)) {
			break
		}
		iMin := int(math.Ceil(r.pos - r.half))
		sum := 0.0
		wsum := 0.0
		for i := iMin; i <= iMax; i++ {
			w := r.kernel(r.pos - float64(i))
			if w == 0 {
				continue
			}
			wsum += w
			idx := int64(i) - r.base
			if idx >= 0 && idx < int64(len(r.buf)) {
				sum += r.buf[idx] * w
			}
		}
		if wsum != 0 {
			out = append(out, sum/wsum)
		} else {
			out = append(out, 0)
		}
		r.pos += r.ratio

		keepFrom := int64(math.Floor(r.pos-r.half)) - 1
		if keepFrom > r.base {
			cut := int(keepFrom - r.base)
			if cut > len(r.buf) {
				cut = len(r.buf)
			}
			r.buf = r.buf[cut:]
			r.base += int64(cut)
			if len(r.buf) == 0 {
				r.buf = nil
			}
		}
	}
	return out
}
