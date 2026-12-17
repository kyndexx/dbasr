//go:build windows

package main

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"online_asr_go/internal/core/delivery"
	"online_asr_go/internal/core/engine"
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

func TestWindowsDeliveryPortBranches(t *testing.T) {
	var calls []string
	var gotText string
	var gotTarget uintptr
	backend := &windowsDeliveryBackend{
		foreground: func() uintptr {
			calls = append(calls, "foreground")
			return 0x1234
		},
		send: func(text string, target uintptr) (delivery.InputResult, string) {
			calls = append(calls, "send")
			gotText, gotTarget = text, target
			return delivery.InputInserted, ""
		},
		copyClipboard: func(text string) error {
			calls = append(calls, "copy:"+text)
			return nil
		},
	}
	port := windowsDeliveryPort{backend: backend}

	resp, err := port.Execute(context.Background(), engine.DeliveryCommand{ID: 11, Kind: engine.DeliveryCommandForeground})
	if err != nil || resp.ID != 11 || resp.Foreground != delivery.TargetID(0x1234) {
		t.Fatalf("foreground Execute = (%+v, %v), want ID=11 foreground=0x1234", resp, err)
	}
	if resp.InputResult != delivery.InputResultUnknown {
		t.Fatalf("foreground response InputResult = %v, want unknown/unset", resp.InputResult)
	}

	resp, err = port.Execute(context.Background(), engine.DeliveryCommand{
		ID:     12,
		Kind:   engine.DeliveryCommandSend,
		Text:   "你好",
		Target: delivery.TargetID(0x1234),
	})
	if err != nil || resp.ID != 12 || resp.InputResult != delivery.InputInserted || resp.Reason != "" {
		t.Fatalf("send Execute = (%+v, %v), want inserted", resp, err)
	}
	if gotText != "你好" || gotTarget != 0x1234 {
		t.Fatalf("send backend args = (%q, %#x), want (你好, 0x1234)", gotText, gotTarget)
	}

	resp, err = port.Execute(context.Background(), engine.DeliveryCommand{
		ID:   13,
		Kind: engine.DeliveryCommandCopyClipboard,
		Text: "内容",
	})
	if err != nil || resp.ID != 13 || resp.InputResult != delivery.InputResultUnknown {
		t.Fatalf("copy Execute = (%+v, %v), want ID=13 success", resp, err)
	}
	wantCalls := []string{"foreground", "send", "copy:内容"}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("backend calls = %v, want %v", calls, wantCalls)
	}
}

func TestWindowsDeliveryPortSendMapping(t *testing.T) {
	tests := []struct {
		name       string
		backendRes delivery.InputResult
		reason     string
		wantRes    delivery.InputResult
		wantReason string
	}{
		{
			name:       "explicit inserted",
			backendRes: delivery.InputInserted,
			reason:     "ignored",
			wantRes:    delivery.InputInserted,
			wantReason: "",
		},
		{
			name:       "explicit not inserted preserves reason",
			backendRes: delivery.InputNotInserted,
			reason:     delivery.InputFailWindowChanged,
			wantRes:    delivery.InputNotInserted,
			wantReason: delivery.InputFailWindowChanged,
		},
		{
			name:       "zero unknown fails safe",
			backendRes: delivery.InputResultUnknown,
			reason:     delivery.InputFailWindowChanged,
			wantRes:    delivery.InputNotInserted,
			wantReason: delivery.InputFailPaste,
		},
		{
			name:       "invalid value fails safe",
			backendRes: delivery.InputResult(99),
			reason:     "",
			wantRes:    delivery.InputNotInserted,
			wantReason: delivery.InputFailPaste,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			backend := &windowsDeliveryBackend{
				foreground: func() uintptr { return 0 },
				send: func(string, uintptr) (delivery.InputResult, string) {
					return tc.backendRes, tc.reason
				},
				copyClipboard: func(string) error { return nil },
			}
			port := windowsDeliveryPort{backend: backend}
			resp, err := port.Execute(context.Background(), engine.DeliveryCommand{
				ID:     21,
				Kind:   engine.DeliveryCommandSend,
				Text:   "文本",
				Target: delivery.TargetID(42),
			})
			if err != nil || resp.ID != 21 {
				t.Fatalf("Execute = (%+v, %v), want ID=21 nil error", resp, err)
			}
			if resp.InputResult != tc.wantRes || resp.Reason != tc.wantReason {
				t.Fatalf("send mapping = (%v, %q), want (%v, %q)",
					resp.InputResult, resp.Reason, tc.wantRes, tc.wantReason)
			}
		})
	}
}

func TestWindowsDeliveryPortErrors(t *testing.T) {
	t.Run("copy error propagates with response ID", func(t *testing.T) {
		clipErr := errors.New("clipboard locked")
		backend := &windowsDeliveryBackend{
			foreground:    func() uintptr { return 0 },
			send:          func(string, uintptr) (delivery.InputResult, string) { return delivery.InputInserted, "" },
			copyClipboard: func(string) error { return clipErr },
		}
		port := windowsDeliveryPort{backend: backend}
		resp, err := port.Execute(context.Background(), engine.DeliveryCommand{
			ID:   31,
			Kind: engine.DeliveryCommandCopyClipboard,
			Text: "内容",
		})
		if !errors.Is(err, clipErr) || resp.ID != 31 {
			t.Fatalf("copy Execute = (%+v, %v), want ID=31 clipErr", resp, err)
		}
	})

	t.Run("canceled context skips backend", func(t *testing.T) {
		called := false
		backend := &windowsDeliveryBackend{
			foreground: func() uintptr { called = true; return 1 },
			send: func(string, uintptr) (delivery.InputResult, string) {
				called = true
				return delivery.InputInserted, ""
			},
			copyClipboard: func(string) error { called = true; return nil },
		}
		port := windowsDeliveryPort{backend: backend}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		resp, err := port.Execute(ctx, engine.DeliveryCommand{ID: 32, Kind: engine.DeliveryCommandForeground})
		if !errors.Is(err, context.Canceled) || resp != (engine.DeliveryResponse{}) {
			t.Fatalf("canceled Execute = (%+v, %v), want zero/context.Canceled", resp, err)
		}
		if called {
			t.Fatal("canceled context invoked backend")
		}
	})

	t.Run("unknown command kind errors without side effects", func(t *testing.T) {
		called := false
		backend := &windowsDeliveryBackend{
			foreground: func() uintptr { called = true; return 1 },
			send: func(string, uintptr) (delivery.InputResult, string) {
				called = true
				return delivery.InputInserted, ""
			},
			copyClipboard: func(string) error { called = true; return nil },
		}
		port := windowsDeliveryPort{backend: backend}
		resp, err := port.Execute(context.Background(), engine.DeliveryCommand{ID: 33, Kind: engine.DeliveryCommandKind(123)})
		if err == nil || resp.ID != 33 {
			t.Fatalf("unknown kind Execute = (%+v, %v), want ID=33 error", resp, err)
		}
		if called {
			t.Fatal("unknown command kind invoked backend")
		}
	})
}
