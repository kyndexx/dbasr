//go:build windows

package opus

import (
	"bytes"
	"math"
	"testing"
)

func makeTestPCM(frameSize, freq, amp int) []byte {
	pcm := make([]byte, frameSize*2)
	for i := 0; i < frameSize; i++ {
		v := int16(float64(amp) * math.Sin(2*math.Pi*float64(freq)*float64(i)/16000))
		pcm[i*2] = byte(v)
		pcm[i*2+1] = byte(v >> 8)
	}
	return pcm
}

func TestOpusEncoderEncodeOwnership(t *testing.T) {
	enc, err := NewOpusEncoder(16000, 1, 20)
	if err != nil {
		t.Skipf("opus encoder unavailable: %v", err)
	}
	defer enc.Close()
	if enc.FrameSize() != 640 {
		t.Fatalf("FrameSize = %d, want 640", enc.FrameSize())
	}

	frames := [][]byte{
		makeTestPCM(320, 440, 12000),
		makeTestPCM(320, 880, 10000),
		makeTestPCM(320, 1320, 8000),
		makeTestPCM(320, 660, 9000),
	}
	encoded := make([][]byte, len(frames))
	snapshots := make([][]byte, len(frames))
	for i, pcm := range frames {
		out, err := enc.Encode(pcm)
		if err != nil {
			t.Fatalf("Encode frame %d: %v", i, err)
		}
		if len(out) == 0 {
			t.Fatalf("Encode frame %d returned empty data", i)
		}
		encoded[i] = out
		snapshots[i] = append([]byte(nil), out...)
	}
	for i := range encoded {
		if !bytes.Equal(encoded[i], snapshots[i]) {
			t.Fatalf("frame %d was overwritten by a later Encode call", i)
		}
	}

	// 调用方对前一帧 append 不应破坏后续帧数据（返回切片需为独立所有权）。
	if len(encoded) > 1 {
		before := append([]byte(nil), encoded[1]...)
		_ = append(encoded[0], 0xaa)
		next, err := enc.Encode(frames[0])
		if err != nil {
			t.Fatalf("Encode after append: %v", err)
		}
		if len(next) == 0 || !bytes.Equal(encoded[1], before) {
			t.Fatal("append on previous frame corrupted later frame")
		}
	}
}

var benchmarkOpusFrame []byte

func BenchmarkOpusEncoderEncode(b *testing.B) {
	enc, err := NewOpusEncoder(16000, 1, 20)
	if err != nil {
		b.Skipf("opus encoder unavailable: %v", err)
	}
	defer enc.Close()
	pcm := makeTestPCM(320, 440, 12000)
	b.ReportAllocs()
	b.SetBytes(int64(len(pcm)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := enc.Encode(pcm)
		if err != nil {
			b.Fatal(err)
		}
		if len(out) == 0 {
			b.Fatal("empty encoded frame")
		}
		benchmarkOpusFrame = out
	}
}
