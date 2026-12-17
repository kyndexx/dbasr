//go:build windows

package opusenc

import (
	"math"
	"testing"
)

func testPCM16(frameSize int) []int16 {
	pcm := make([]int16, frameSize)
	for i := range pcm {
		pcm[i] = int16(10000 * math.Sin(2*math.Pi*440*float64(i)/16000))
	}
	return pcm
}

func TestEncoderEncodeErrorsAndClose(t *testing.T) {
	enc, err := NewEncoder(16000, 1, AppAudio)
	if err != nil {
		t.Skipf("opus encoder unavailable: %v", err)
	}
	if _, err := enc.Encode(nil); err == nil {
		t.Fatal("Encode(nil) succeeded, want error")
	}
	pcm := testPCM16(320)
	out, err := enc.Encode(pcm)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(out) == 0 {
		t.Fatal("Encode returned empty output")
	}
	if len(out) > maxEncodedBytes {
		t.Fatalf("output length %d exceeds %d", len(out), maxEncodedBytes)
	}
	enc.Close()
	enc.Close()
	if _, err := enc.Encode(pcm); err == nil {
		t.Fatal("Encode after Close succeeded, want error")
	}
}

var benchmarkOpusencOut []byte

func BenchmarkEncoderEncode(b *testing.B) {
	enc, err := NewEncoder(16000, 1, AppAudio)
	if err != nil {
		b.Skipf("opus encoder unavailable: %v", err)
	}
	defer enc.Close()
	pcm := testPCM16(320)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := enc.Encode(pcm)
		if err != nil {
			b.Fatal(err)
		}
		benchmarkOpusencOut = out
	}
}
