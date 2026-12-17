//go:build windows

package main

import (
	"errors"
	"testing"

	"online_asr_go/internal/core/delivery"
	"online_asr_go/internal/platform/windows/tray"
)

func TestDeliveryOverlayLevelMapping(t *testing.T) {
	tests := []struct {
		name string
		in   delivery.OverlayLevel
		want tray.OverlayLevel
	}{
		{"none defaults to preparing", delivery.OverlayNone, tray.OverlayPreparing},
		{"success", delivery.OverlaySuccess, tray.OverlaySuccess},
		{"warning", delivery.OverlayWarning, tray.OverlayWarning},
		{"error", delivery.OverlayError, tray.OverlayError},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := deliveryOverlayLevel(tc.in); got != tc.want {
				t.Fatalf("deliveryOverlayLevel(%v) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestDeliveryPlanOverlayLevelsMapToTray(t *testing.T) {
	const target delivery.TargetID = 100
	tests := []struct {
		name      string
		result    string
		target    delivery.TargetID
		ops       delivery.Ops
		wantOut   delivery.Outcome
		wantLevel tray.OverlayLevel
	}{
		{
			name:   "inserted success",
			result: "识别结果",
			target: target,
			ops: delivery.Ops{
				Foreground: func() delivery.TargetID { return target },
				Send: func(string, delivery.TargetID) (delivery.InputResult, string) {
					return delivery.InputInserted, ""
				},
			},
			wantOut:   delivery.OutcomeInserted,
			wantLevel: tray.OverlaySuccess,
		},
		{
			name:   "copied fallback warning",
			result: "识别结果",
			target: target,
			ops: delivery.Ops{
				Foreground:    func() delivery.TargetID { return 200 },
				CopyClipboard: func(string) error { return nil },
				ToastAvailable: func() bool {
					return false
				},
			},
			wantOut:   delivery.OutcomeCopiedOverlayWarning,
			wantLevel: tray.OverlayWarning,
		},
		{
			name:   "copy failed error",
			result: "识别结果",
			target: target,
			ops: delivery.Ops{
				Foreground:    func() delivery.TargetID { return 200 },
				CopyClipboard: func(string) error { return errors.New("clipboard locked") },
			},
			wantOut:   delivery.OutcomeCopyFailed,
			wantLevel: tray.OverlayError,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			plan := delivery.DeliverDictationResult(tc.result, nil, tc.target, tc.ops)
			if plan.Outcome != tc.wantOut {
				t.Fatalf("outcome = %v, want %v", plan.Outcome, tc.wantOut)
			}
			if plan.OverlayStatus == "" {
				t.Fatal("expected non-empty overlay status for overlay plan")
			}
			if got := deliveryOverlayLevel(plan.OverlayLevel); got != tc.wantLevel {
				t.Fatalf("deliveryOverlayLevel(%v) = %v, want %v", plan.OverlayLevel, got, tc.wantLevel)
			}
		})
	}
}
