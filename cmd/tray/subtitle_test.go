//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"online_asr_go/internal/core/engine"
	"online_asr_go/internal/platform/windows/mic"
	"online_asr_go/internal/platform/windows/tray"
)

func TestTrayOverlayLevelMapping(t *testing.T) {
	tests := []struct {
		name string
		in   engine.OverlayLevel
		want tray.OverlayLevel
	}{
		{"preparing", engine.OverlayPreparing, tray.OverlayPreparing},
		{"recording", engine.OverlayRecording, tray.OverlayRecording},
		{"working", engine.OverlayWorking, tray.OverlayWorking},
		{"success", engine.OverlaySuccess, tray.OverlaySuccess},
		{"warning", engine.OverlayWarning, tray.OverlayWarning},
		{"error", engine.OverlayError, tray.OverlayError},
		{"unknown defaults to preparing", engine.OverlayLevel(99), tray.OverlayPreparing},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := trayOverlayLevel(tc.in); got != tc.want {
				t.Fatalf("trayOverlayLevel(%v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestTranslateSubtitleCaptureError(t *testing.T) {
	if got := translateSubtitleCaptureError(nil); got != nil {
		t.Fatalf("translateSubtitleCaptureError(nil) = %v, want nil", got)
	}
	plain := errors.New("capture failed")
	if got := translateSubtitleCaptureError(plain); got != plain {
		t.Fatalf("plain error changed: %v", got)
	}
	if got := translateSubtitleCaptureError(mic.ErrTargetProcessExited); !errors.Is(got, engine.ErrTargetProcessExited) {
		t.Fatalf("target exit error = %v, want engine.ErrTargetProcessExited", got)
	}
	wrapped := fmt.Errorf("watch: %w", mic.ErrTargetProcessExited)
	if got := translateSubtitleCaptureError(wrapped); !errors.Is(got, engine.ErrTargetProcessExited) {
		t.Fatalf("wrapped target exit error = %v, want engine.ErrTargetProcessExited", got)
	}
}

func TestWindowsAdapterContracts(t *testing.T) {
	// Empty path resolution is read-only and returns not-found without scanning.
	target, ok, err := windowsSubtitleCapture{}.ResolveAudioProcess("", 0, 0)
	if err != nil || ok || target.RootPID != 0 {
		t.Fatalf("ResolveAudioProcess(empty) = (%+v, %v, %v), want zero/false/nil", target, ok, err)
	}

	// Unknown delivery command kind fails without touching Win32 input/clipboard.
	if _, err := (windowsDeliveryPort{}).Execute(context.Background(), engine.DeliveryCommand{ID: 1, Kind: engine.DeliveryCommandKind(99)}); err == nil {
		t.Fatal("unknown delivery command kind should return error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (windowsDeliveryPort{}).Execute(ctx, engine.DeliveryCommand{ID: 2, Kind: engine.DeliveryCommandForeground}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled delivery execute err = %v, want context.Canceled", err)
	}
}
