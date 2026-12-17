//go:build windows

package mic

import (
	"context"
	"encoding/binary"
	"errors"
	"testing"
	"unsafe"

	"online_asr_go/internal/core/audio"
)

func TestProcessLoopbackWaveFormat(t *testing.T) {
	b := processLoopbackWaveFormat()
	if len(b) != 40 {
		t.Fatalf("format len = %d, want 40", len(b))
	}
	if got := binary.LittleEndian.Uint16(b[0:2]); got != audio.WaveFormatTagExtensible {
		t.Fatalf("format tag = 0x%04X, want WAVE_FORMAT_EXTENSIBLE", got)
	}
	if got := binary.LittleEndian.Uint16(b[2:4]); got != 2 {
		t.Fatalf("channels = %d, want 2", got)
	}
	if got := binary.LittleEndian.Uint32(b[4:8]); got != 48000 {
		t.Fatalf("sample rate = %d, want 48000", got)
	}
	if got := binary.LittleEndian.Uint32(b[8:12]); got != 48000*8 {
		t.Fatalf("avg bytes/sec = %d, want %d", got, 48000*8)
	}
	if got := binary.LittleEndian.Uint16(b[12:14]); got != 8 {
		t.Fatalf("block align = %d, want 8", got)
	}
	if got := binary.LittleEndian.Uint16(b[14:16]); got != 32 {
		t.Fatalf("bits = %d, want 32", got)
	}
	if got := binary.LittleEndian.Uint16(b[16:18]); got != 22 {
		t.Fatalf("cbSize = %d, want 22", got)
	}
	if got := binary.LittleEndian.Uint16(b[18:20]); got != 32 {
		t.Fatalf("valid bits = %d, want 32", got)
	}
	if got := binary.LittleEndian.Uint32(b[20:24]); got != 3 {
		t.Fatalf("channel mask = %d, want stereo", got)
	}
	if got := binary.LittleEndian.Uint32(b[24:28]); got != audio.WaveFormatTagIEEEFloat {
		t.Fatalf("subformat tag = %d, want IEEE float", got)
	}
	f, err := audio.ParseWaveFormatBytes(b)
	if err != nil {
		t.Fatalf("parseWaveFormatBytes: %v", err)
	}
	if f.Channels != 2 || f.SampleRate != 48000 || f.BitsPerSample != 32 || !f.IsFloat ||
		f.FrameStride != 8 || f.SampleStride != 4 {
		t.Fatalf("parsed format = %+v", f)
	}
}

func TestBuildProcessLoopbackPropVariantLayout(t *testing.T) {
	params := audioClientActivationParams{
		ActivationType:      procLoopbackActivationType,
		TargetProcessId:     45532,
		ProcessLoopbackMode: procLoopbackModeIncludeTree,
	}
	pv, err := buildProcessLoopbackPropVariant(&params)
	if err != nil {
		t.Fatalf("buildProcessLoopbackPropVariant: %v", err)
	}
	ptrSize := int(unsafe.Sizeof(uintptr(0)))
	wantLen, wantPtrOff := 16, 12
	if ptrSize == 8 {
		wantLen, wantPtrOff = 24, 16
	}
	if len(pv) != wantLen {
		t.Fatalf("pv len = %d, want %d", len(pv), wantLen)
	}
	if got := binary.LittleEndian.Uint16(pv[0:2]); got != 65 {
		t.Fatalf("vt = %d, want VT_BLOB(65)", got)
	}
	if got := binary.LittleEndian.Uint32(pv[8:12]); got != 12 {
		t.Fatalf("blob cbSize = %d, want 12", got)
	}
	if got := *(*uintptr)(unsafe.Pointer(&pv[wantPtrOff])); got != uintptr(unsafe.Pointer(&params)) {
		t.Fatalf("blob pointer mismatch")
	}
	if unsafe.Sizeof(audioClientActivationParams{}) != 12 {
		t.Fatalf("activation params size = %d, want 12", unsafe.Sizeof(audioClientActivationParams{}))
	}
}

func TestIsProcessLoopbackBuildSupported(t *testing.T) {
	tests := []struct {
		name         string
		major, build uint32
		want         bool
	}{
		{"unknown", 0, 0, false},
		{"win7", 6, 7601, false},
		{"win10 1903", 10, 18362, false},
		{"win10 2004 min", 10, 19041, true},
		{"win10 22H2", 10, 19045, true},
		{"win10 server 2022", 10, 20348, true},
		{"win11 21H2", 10, 22000, true},
		{"win11 24H2", 10, 26100, true},
		{"future major", 11, 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isProcessLoopbackBuildSupported(tc.major, tc.build); got != tc.want {
				t.Fatalf("isProcessLoopbackBuildSupported(%d,%d) = %v, want %v", tc.major, tc.build, got, tc.want)
			}
		})
	}
}

func TestCaptureProcessRecordInvalidArgs(t *testing.T) {
	cb := func([]byte) error { return nil }
	if err := CaptureProcessRecord(context.Background(), 0, 16000, 1, 20, cb); err == nil {
		t.Fatal("expected error for pid 0")
	}
	if err := CaptureProcessRecord(context.Background(), 1234, 0, 1, 20, cb); err == nil {
		t.Fatal("expected error for invalid sample rate")
	}
	if err := CaptureProcessRecord(context.Background(), 1234, 16000, 1, 0, cb); err == nil {
		t.Fatal("expected error for invalid frame duration")
	}
	if err := CaptureProcessRecord(context.Background(), 1234, 16000, 1, 20, nil); err == nil {
		t.Fatal("expected error for nil callback")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := CaptureProcessRecord(ctx, 1234, 16000, 1, 20, cb); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled CaptureProcessRecord = %v, want context.Canceled", err)
	}
}

func TestWaitProcessExitValidationAndCancel(t *testing.T) {
	if err := WaitProcessExit(context.Background(), 0); err == nil {
		t.Fatal("expected error for pid 0")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := WaitProcessExit(ctx, 1234); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled WaitProcessExit = %v, want context.Canceled", err)
	}
}

func TestFormatHRESULTNewCases(t *testing.T) {
	cases := map[uintptr]string{
		0x8000000E: "E_ILLEGAL_METHOD_CALL",
		0x80004001: "E_NOTIMPL",
		0x88890008: "AUDCLNT_E_UNSUPPORTED_FORMAT",
		0x88890010: "AUDCLNT_E_SERVICE_NOT_RUNNING",
	}
	for hr, wantSubstr := range cases {
		if got := formatHRESULT(hr); got == "" || !containsFold(got, wantSubstr) {
			t.Fatalf("formatHRESULT(0x%08X) = %q, want contains %q", uint32(hr), got, wantSubstr)
		}
	}
}

func containsFold(s, sub string) bool {
	if len(sub) == 0 {
		return true
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		match := true
		for j := 0; j < len(sub); j++ {
			a, b := s[i+j], sub[j]
			if a >= 'a' && a <= 'z' {
				a -= 'a' - 'A'
			}
			if b >= 'a' && b <= 'z' {
				b -= 'a' - 'A'
			}
			if a != b {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
