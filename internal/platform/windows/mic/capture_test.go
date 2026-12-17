//go:build windows

package mic

import (
	"context"
	"errors"
	"testing"
)

func TestCaptureRecordValidationAndCanceledContext(t *testing.T) {
	cb := func([]byte) error { return nil }
	invalid := []struct {
		name       string
		sampleRate int
		channels   int
		frameMs    int
		onFrame    func([]byte) error
	}{
		{"zero sample rate", 0, 1, 20, cb},
		{"negative sample rate", -16000, 1, 20, cb},
		{"zero channels", 16000, 0, 20, cb},
		{"negative channels", 16000, -1, 20, cb},
		{"zero frame duration", 16000, 1, 0, cb},
		{"negative frame duration", 16000, 1, -20, cb},
		{"frame rounds to zero samples", 1, 1, 1, cb},
		{"nil callback", 16000, 1, 20, nil},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if err := CaptureRecord(context.Background(), tc.sampleRate, tc.channels, tc.frameMs, tc.onFrame); err == nil {
				t.Fatalf("CaptureRecord(%d, %d, %d) succeeded, want error", tc.sampleRate, tc.channels, tc.frameMs)
			}
			if err := CaptureRecordDevice(context.Background(), tc.sampleRate, tc.channels, tc.frameMs, DefaultDeviceID, tc.onFrame); err == nil {
				t.Fatalf("CaptureRecordDevice(%d, %d, %d) succeeded, want error", tc.sampleRate, tc.channels, tc.frameMs)
			}
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := CaptureRecord(ctx, 16000, 1, 20, cb); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled CaptureRecord = %v, want context.Canceled", err)
	}
	if err := CaptureRecordDevice(ctx, 16000, 1, 20, 3, cb); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled CaptureRecordDevice = %v, want context.Canceled", err)
	}
}

func TestCaptureStartRejectsInvalidParamsWithoutOpeningDevice(t *testing.T) {
	for _, c := range []*Capture{
		NewCapture(0, 1, 20),
		NewCapture(16000, 0, 20),
		NewCapture(16000, 1, 0),
		NewCapture(1, 1, 1),
	} {
		if err := c.Start(); err == nil {
			t.Fatal("Start() succeeded with invalid capture params")
		}
		if c.waveIn != 0 || c.event != 0 {
			t.Fatalf("invalid Start() touched device handles: waveIn=%d event=%d", c.waveIn, c.event)
		}
	}
}

func TestCaptureWaveFormat(t *testing.T) {
	mono := NewCapture(16000, 1, 20)
	if mono.frameBytes != 640 {
		t.Fatalf("mono frameBytes = %d, want 640", mono.frameBytes)
	}
	wf := mono.waveFormat()
	if wf.wFormatTag != WAVE_FORMAT_PCM || wf.nChannels != 1 || wf.nSamplesPerSec != 16000 ||
		wf.wBitsPerSample != 16 || wf.nBlockAlign != 2 || wf.nAvgBytesPerSec != 32000 {
		t.Fatalf("mono waveFormat = %+v", wf)
	}

	stereo := newCaptureWithDevice(44100, 2, 10, 3, true)
	if stereo.frameBytes != 1764 {
		t.Fatalf("stereo frameBytes = %d, want 1764", stereo.frameBytes)
	}
	wf = stereo.waveFormat()
	if wf.nChannels != 2 || wf.nSamplesPerSec != 44100 || wf.wBitsPerSample != 16 ||
		wf.nBlockAlign != 4 || wf.nAvgBytesPerSec != 176400 {
		t.Fatalf("stereo waveFormat = %+v", wf)
	}
}
