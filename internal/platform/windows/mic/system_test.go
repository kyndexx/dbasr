//go:build windows

package mic

import (
	"context"
	"errors"
	"testing"
)

func TestCaptureSystemRecordCanceledAndInvalidArgs(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	err := CaptureSystemRecord(ctx, 16000, 1, 20, func([]byte) error {
		called = true
		return nil
	})
	if !errors.Is(err, context.Canceled) || called {
		t.Fatalf("canceled CaptureSystemRecord = (%v, called=%v), want context.Canceled", err, called)
	}
	if err := CaptureSystemRecord(context.Background(), 0, 1, 20, func([]byte) error { return nil }); err == nil {
		t.Fatal("expected error for invalid sample rate")
	}
	if err := CaptureSystemRecord(context.Background(), 16000, 1, 0, func([]byte) error { return nil }); err == nil {
		t.Fatal("expected error for invalid frame duration")
	}
	if err := CaptureSystemRecord(context.Background(), 16000, 1, 20, nil); err == nil {
		t.Fatal("expected error for nil callback")
	}
}
