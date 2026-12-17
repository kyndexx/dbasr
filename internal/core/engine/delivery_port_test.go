package engine

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"online_asr_go/internal/core/delivery"
)

func newDirectDeliveryRuntime(t *testing.T, ui *recordingUI, port DeliveryPort, timeout time.Duration) *Runtime {
	t.Helper()
	opts := baseTestOptions(ui)
	opts.Delivery = port
	opts.DeliveryTimeout = timeout
	rt := mustNewRuntime(t, opts)
	t.Cleanup(func() { closeTestRuntime(t, rt) })
	return rt
}

func newDirectDeliverySession(t *testing.T) *session {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	dctx, dcancel := context.WithCancel(context.Background())
	s := &session{
		ctx:            ctx,
		cancel:         cancel,
		captureDone:    make(chan struct{}),
		deliveryCtx:    dctx,
		deliveryCancel: dcancel,
		hist:           newFrameHistory(),
		finishCh:       make(chan struct{}),
	}
	t.Cleanup(func() {
		cancel()
		dcancel()
	})
	return s
}

func commandKinds(cmds []DeliveryCommand) []DeliveryCommandKind {
	out := make([]DeliveryCommandKind, len(cmds))
	for i, c := range cmds {
		out[i] = c.Kind
		if c.ID != uint64(i+1) && i < len(cmds) {
			// checked by caller helper too
		}
	}
	return out
}

func assertCommandIDs(t *testing.T, cmds []DeliveryCommand, start uint64) {
	t.Helper()
	for i, c := range cmds {
		want := start + uint64(i)
		if c.ID != want {
			t.Fatalf("command[%d] ID = %d, want %d (cmds=%+v)", i, c.ID, want, cmds)
		}
	}
}

func uiKinds(ui *recordingUI) []string {
	calls := ui.snapshot()
	out := make([]string, len(calls))
	for i, c := range calls {
		out[i] = c.kind
	}
	return out
}

func TestEngineDeliveryFallbacks(t *testing.T) {
	t.Run("inserted success", func(t *testing.T) {
		target := delivery.TargetID(100)
		ui := &recordingUI{}
		port := &fakeDeliveryPort{execute: func(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error) {
			resp := DeliveryResponse{ID: cmd.ID}
			switch cmd.Kind {
			case DeliveryCommandForeground:
				resp.Foreground = target
			case DeliveryCommandSend:
				resp.InputResult = delivery.InputInserted
			default:
				t.Fatalf("unexpected command %v", cmd.Kind)
			}
			return resp, nil
		}}
		rt := newDirectDeliveryRuntime(t, ui, port, 0)
		s := newDirectDeliverySession(t)

		plan, ok := rt.deliverDictationResult(s, "你好", nil, target)
		if !ok {
			t.Fatal("delivery unexpectedly canceled")
		}
		want := delivery.Plan{
			Outcome:       delivery.OutcomeInserted,
			OverlayStatus: "已输入",
			OverlayText:   "你好",
			OverlayLevel:  delivery.OverlaySuccess,
			OverlayDelay:  delivery.InsertedOverlayDelay,
		}
		if plan != want {
			t.Fatalf("plan = %+v, want %+v", plan, want)
		}
		cmds := port.commands()
		assertCommandIDs(t, cmds, 1)
		if got := commandKinds(cmds); !reflect.DeepEqual(got, []DeliveryCommandKind{DeliveryCommandForeground, DeliveryCommandSend}) {
			t.Fatalf("command kinds = %v", got)
		}
		if got := uiKinds(ui); !reflect.DeepEqual(got, []string{"SetLastResult", "UpdateOverlay"}) {
			t.Fatalf("UI order = %v", got)
		}
		calls := ui.snapshot()
		if calls[0].text != "你好" || calls[1].status != "已输入" || calls[1].text != "你好" || calls[1].level != OverlaySuccess {
			t.Fatalf("UI calls = %+v", calls)
		}
	})

	t.Run("copied to toast with foreground anchor", func(t *testing.T) {
		target := delivery.TargetID(100)
		ui := &recordingUI{toastAvailable: true, toastShow: true}
		port := &fakeDeliveryPort{execute: func(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error) {
			resp := DeliveryResponse{ID: cmd.ID}
			switch cmd.Kind {
			case DeliveryCommandForeground:
				resp.Foreground = 200
			case DeliveryCommandCopyClipboard:
			default:
				t.Fatalf("unexpected command %v", cmd.Kind)
			}
			return resp, nil
		}}
		rt := newDirectDeliveryRuntime(t, ui, port, 0)
		s := newDirectDeliverySession(t)

		plan, ok := rt.deliverDictationResult(s, "内容", nil, target)
		if !ok {
			t.Fatal("delivery unexpectedly canceled")
		}
		if plan != (delivery.Plan{Outcome: delivery.OutcomeCopiedToast, SkipScheduleHide: true}) {
			t.Fatalf("plan = %+v", plan)
		}
		cmds := port.commands()
		assertCommandIDs(t, cmds, 1)
		if got := commandKinds(cmds); !reflect.DeepEqual(got, []DeliveryCommandKind{DeliveryCommandForeground, DeliveryCommandCopyClipboard}) {
			t.Fatalf("command kinds = %v", got)
		}
		if got := uiKinds(ui); !reflect.DeepEqual(got, []string{"SetLastResult", "HideOverlay", "ShowClipboardToast"}) {
			t.Fatalf("UI order = %v", got)
		}
		calls := ui.snapshot()
		if calls[2].reason != delivery.InputFailWindowChanged || calls[2].anchor != 200 {
			t.Fatalf("toast call = %+v", calls[2])
		}
	})

	t.Run("copied without toast falls back to warning overlay", func(t *testing.T) {
		ui := &recordingUI{toastAvailable: false}
		port := &fakeDeliveryPort{execute: func(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error) {
			resp := DeliveryResponse{ID: cmd.ID}
			switch cmd.Kind {
			case DeliveryCommandForeground:
				resp.Foreground = 200
			case DeliveryCommandCopyClipboard:
			default:
				t.Fatalf("unexpected command %v", cmd.Kind)
			}
			return resp, nil
		}}
		rt := newDirectDeliveryRuntime(t, ui, port, 0)
		s := newDirectDeliverySession(t)

		plan, ok := rt.deliverDictationResult(s, "内容", nil, 100)
		if !ok {
			t.Fatal("delivery unexpectedly canceled")
		}
		if plan.Outcome != delivery.OutcomeCopiedOverlayWarning || plan.OverlayStatus != "窗口已切换" ||
			plan.OverlayText != "结果已复制到剪贴板" || plan.OverlayLevel != delivery.OverlayWarning ||
			plan.OverlayDelay != delivery.DefaultOverlayDelay || plan.SkipScheduleHide {
			t.Fatalf("plan = %+v", plan)
		}
		if got := uiKinds(ui); !reflect.DeepEqual(got, []string{"SetLastResult", "UpdateOverlay"}) {
			t.Fatalf("UI order = %v", got)
		}
	})

	t.Run("toast attempt failure restores warning overlay", func(t *testing.T) {
		ui := &recordingUI{toastAvailable: true, toastShow: false}
		port := &fakeDeliveryPort{execute: func(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error) {
			resp := DeliveryResponse{ID: cmd.ID}
			switch cmd.Kind {
			case DeliveryCommandForeground:
				resp.Foreground = 200
			case DeliveryCommandCopyClipboard:
			default:
				t.Fatalf("unexpected command %v", cmd.Kind)
			}
			return resp, nil
		}}
		rt := newDirectDeliveryRuntime(t, ui, port, 0)
		s := newDirectDeliverySession(t)

		plan, ok := rt.deliverDictationResult(s, "内容", nil, 100)
		if !ok || plan.Outcome != delivery.OutcomeCopiedOverlayWarning || plan.OverlayStatus != "窗口已切换" {
			t.Fatalf("plan = %+v ok=%v", plan, ok)
		}
		if got := uiKinds(ui); !reflect.DeepEqual(got, []string{"SetLastResult", "HideOverlay", "ShowClipboardToast", "UpdateOverlay"}) {
			t.Fatalf("UI order = %v", got)
		}
	})

	t.Run("copy failure paste detail", func(t *testing.T) {
		ui := &recordingUI{toastAvailable: true}
		port := &fakeDeliveryPort{execute: func(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error) {
			resp := DeliveryResponse{ID: cmd.ID}
			switch cmd.Kind {
			case DeliveryCommandForeground:
				resp.Foreground = 100
			case DeliveryCommandSend:
				resp.InputResult = delivery.InputNotInserted
				resp.Reason = delivery.InputFailPaste
			case DeliveryCommandCopyClipboard:
				return resp, errors.New("clipboard locked")
			}
			return resp, nil
		}}
		rt := newDirectDeliveryRuntime(t, ui, port, 0)
		s := newDirectDeliverySession(t)

		plan, ok := rt.deliverDictationResult(s, "内容", nil, 100)
		if !ok || plan.Outcome != delivery.OutcomeCopyFailed || plan.OverlayStatus != "输入失败" ||
			plan.OverlayText != "请检查目标窗口权限" || plan.OverlayLevel != delivery.OverlayError ||
			plan.OverlayDelay != delivery.DefaultOverlayDelay {
			t.Fatalf("plan = %+v ok=%v", plan, ok)
		}
		cmds := port.commands()
		assertCommandIDs(t, cmds, 1)
		if got := commandKinds(cmds); !reflect.DeepEqual(got, []DeliveryCommandKind{DeliveryCommandForeground, DeliveryCommandSend, DeliveryCommandCopyClipboard}) {
			t.Fatalf("command kinds = %v", got)
		}
		if got := uiKinds(ui); !reflect.DeepEqual(got, []string{"SetLastResult", "UpdateOverlay"}) {
			t.Fatalf("UI order = %v", got)
		}
	})

	t.Run("copy failure window changed detail", func(t *testing.T) {
		ui := &recordingUI{}
		port := &fakeDeliveryPort{execute: func(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error) {
			resp := DeliveryResponse{ID: cmd.ID}
			switch cmd.Kind {
			case DeliveryCommandForeground:
				resp.Foreground = 200
			case DeliveryCommandCopyClipboard:
				return resp, errors.New("clipboard locked")
			}
			return resp, nil
		}}
		rt := newDirectDeliveryRuntime(t, ui, port, 0)
		s := newDirectDeliverySession(t)

		plan, ok := rt.deliverDictationResult(s, "内容", nil, 100)
		if !ok || plan.Outcome != delivery.OutcomeCopyFailed || plan.OverlayText != "无法写入剪贴板" {
			t.Fatalf("plan = %+v ok=%v", plan, ok)
		}
	})

	t.Run("send timeout falls back to clipboard", func(t *testing.T) {
		ui := &recordingUI{toastAvailable: false}
		var sendCtxErr error
		port := &fakeDeliveryPort{execute: func(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error) {
			resp := DeliveryResponse{ID: cmd.ID}
			switch cmd.Kind {
			case DeliveryCommandForeground:
				resp.Foreground = 100
			case DeliveryCommandSend:
				<-ctx.Done()
				sendCtxErr = ctx.Err()
				return resp, ctx.Err()
			case DeliveryCommandCopyClipboard:
			}
			return resp, nil
		}}
		rt := newDirectDeliveryRuntime(t, ui, port, 15*time.Millisecond)
		s := newDirectDeliverySession(t)
		start := time.Now()
		plan, ok := rt.deliverDictationResult(s, "内容", nil, 100)
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("delivery timeout took %v", elapsed)
		}
		if !ok || plan.Outcome != delivery.OutcomeCopiedOverlayWarning || plan.OverlayStatus != "无法粘贴" {
			t.Fatalf("plan = %+v ok=%v", plan, ok)
		}
		if !errors.Is(sendCtxErr, context.DeadlineExceeded) {
			t.Fatalf("send ctx err = %v, want DeadlineExceeded", sendCtxErr)
		}
		if got := commandKinds(port.commands()); !reflect.DeepEqual(got, []DeliveryCommandKind{DeliveryCommandForeground, DeliveryCommandSend, DeliveryCommandCopyClipboard}) {
			t.Fatalf("command kinds = %v", got)
		}
	})

	t.Run("protocol id mismatch falls back to clipboard", func(t *testing.T) {
		ui := &recordingUI{toastAvailable: false}
		port := &fakeDeliveryPort{execute: func(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error) {
			resp := DeliveryResponse{ID: cmd.ID}
			switch cmd.Kind {
			case DeliveryCommandForeground:
				resp.Foreground = 100
			case DeliveryCommandSend:
				resp.ID = cmd.ID + 99
				resp.InputResult = delivery.InputInserted
			case DeliveryCommandCopyClipboard:
			}
			return resp, nil
		}}
		rt := newDirectDeliveryRuntime(t, ui, port, 0)
		s := newDirectDeliverySession(t)

		plan, ok := rt.deliverDictationResult(s, "内容", nil, 100)
		if !ok || plan.Outcome != delivery.OutcomeCopiedOverlayWarning || plan.OverlayStatus != "无法粘贴" {
			t.Fatalf("plan = %+v ok=%v", plan, ok)
		}
	})

	t.Run("empty result plans", func(t *testing.T) {
		ui := &recordingUI{}
		port := &fakeDeliveryPort{}
		rt := newDirectDeliveryRuntime(t, ui, port, 0)
		s := newDirectDeliverySession(t)

		plan, ok := rt.deliverDictationResult(s, "", nil, 100)
		if !ok || plan.Outcome != delivery.OutcomeNoSpeech || plan.OverlayStatus != "未识别到语音" ||
			plan.OverlayText != "请靠近麦克风重试" || plan.OverlayLevel != delivery.OverlayWarning {
			t.Fatalf("no-speech plan = %+v ok=%v", plan, ok)
		}
		if len(port.commands()) != 0 {
			t.Fatalf("empty result issued commands: %+v", port.commands())
		}
		if got := uiKinds(ui); !reflect.DeepEqual(got, []string{"UpdateOverlay"}) {
			t.Fatalf("UI calls = %v", got)
		}

		ui2 := &recordingUI{}
		rt2 := newDirectDeliveryRuntime(t, ui2, &fakeDeliveryPort{}, 0)
		s2 := newDirectDeliverySession(t)
		plan, ok = rt2.deliverDictationResult(s2, "", errors.New("network"), 100)
		if !ok || plan.Outcome != delivery.OutcomeError || plan.OverlayStatus != "识别失败" ||
			plan.OverlayText != "请检查网络后重试" || plan.OverlayLevel != delivery.OverlayError {
			t.Fatalf("error plan = %+v ok=%v", plan, ok)
		}
	})

	t.Run("canceled session aborts without UI", func(t *testing.T) {
		ui := &recordingUI{}
		port := &fakeDeliveryPort{}
		rt := newDirectDeliveryRuntime(t, ui, port, 0)
		s := newDirectDeliverySession(t)
		s.suppressDelivery.Store(true)
		plan, ok := rt.deliverDictationResult(s, "内容", nil, 100)
		if ok || plan != (delivery.Plan{}) {
			t.Fatalf("canceled delivery = (%+v, %v), want zero,false", plan, ok)
		}
		if len(port.commands()) != 0 || len(ui.snapshot()) != 0 {
			t.Fatalf("canceled delivery had side effects: cmds=%+v ui=%+v", port.commands(), ui.snapshot())
		}
	})

	t.Run("in-flight command canceled by CancelDictation route", func(t *testing.T) {
		ui := &recordingUI{toastAvailable: true, toastShow: true}
		sendStarted := make(chan struct{})
		port := &fakeDeliveryPort{execute: func(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error) {
			resp := DeliveryResponse{ID: cmd.ID}
			switch cmd.Kind {
			case DeliveryCommandForeground:
				resp.Foreground = 100
			case DeliveryCommandSend:
				close(sendStarted)
				<-ctx.Done()
				return resp, ctx.Err()
			}
			return resp, nil
		}}
		rt := newDirectDeliveryRuntime(t, ui, port, 0)
		s := newDirectDeliverySession(t)
		type result struct {
			plan delivery.Plan
			ok   bool
		}
		done := make(chan result, 1)
		go func() {
			plan, ok := rt.deliverDictationResult(s, "内容", nil, 100)
			done <- result{plan, ok}
		}()
		select {
		case <-sendStarted:
		case <-time.After(time.Second):
			t.Fatal("send command did not start")
		}
		s.suppressDelivery.Store(true)
		s.deliveryCancel()
		select {
		case res := <-done:
			if res.ok || res.plan != (delivery.Plan{}) {
				t.Fatalf("in-flight cancel = (%+v,%v), want zero,false", res.plan, res.ok)
			}
		case <-time.After(time.Second):
			t.Fatal("deliverDictationResult did not return after cancel")
		}
		for _, c := range ui.snapshot() {
			if c.kind == "UpdateOverlay" || c.kind == "HideOverlay" || c.kind == "ShowClipboardToast" {
				t.Fatalf("canceled in-flight delivery updated UI: %+v", c)
			}
		}
	})

	t.Run("unknown or invalid send result falls back to clipboard", func(t *testing.T) {
		cases := []struct {
			name       string
			result     delivery.InputResult
			sendReason string
		}{
			{"zero default", delivery.InputResultUnknown, ""},
			{"zero with window reason", delivery.InputResultUnknown, delivery.InputFailWindowChanged},
			{"invalid value", delivery.InputResult(77), delivery.InputFailWindowChanged},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ui := &recordingUI{toastAvailable: true, toastShow: true}
				port := &fakeDeliveryPort{execute: func(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error) {
					resp := DeliveryResponse{ID: cmd.ID}
					switch cmd.Kind {
					case DeliveryCommandForeground:
						resp.Foreground = 100
					case DeliveryCommandSend:
						resp.InputResult = tc.result
						resp.Reason = tc.sendReason
					case DeliveryCommandCopyClipboard:
					default:
						t.Fatalf("unexpected command %v", cmd.Kind)
					}
					return resp, nil
				}}
				rt := newDirectDeliveryRuntime(t, ui, port, 0)
				s := newDirectDeliverySession(t)

				plan, ok := rt.deliverDictationResult(s, "内容", nil, 100)
				if !ok || plan.Outcome != delivery.OutcomeCopiedToast || !plan.SkipScheduleHide {
					t.Fatalf("plan = %+v ok=%v, want copied toast fallback", plan, ok)
				}
				cmds := port.commands()
				if got := commandKinds(cmds); !reflect.DeepEqual(got, []DeliveryCommandKind{
					DeliveryCommandForeground, DeliveryCommandSend, DeliveryCommandCopyClipboard,
				}) {
					t.Fatalf("command kinds = %v", got)
				}
				if got := uiKinds(ui); !reflect.DeepEqual(got, []string{"SetLastResult", "HideOverlay", "ShowClipboardToast"}) {
					t.Fatalf("UI calls = %v", got)
				}
				calls := ui.snapshot()
				if calls[2].reason != delivery.InputFailPaste {
					t.Fatalf("toast reason = %q, want %q", calls[2].reason, delivery.InputFailPaste)
				}
				for _, c := range calls {
					if c.kind == "UpdateOverlay" && c.status == "已输入" {
						t.Fatalf("unknown/invalid send result produced inserted overlay: %+v", c)
					}
				}
			})
		}
	})

	t.Run("explicit not-inserted keeps adapter reason", func(t *testing.T) {
		ui := &recordingUI{toastAvailable: false}
		port := &fakeDeliveryPort{execute: func(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error) {
			resp := DeliveryResponse{ID: cmd.ID}
			switch cmd.Kind {
			case DeliveryCommandForeground:
				resp.Foreground = 100
			case DeliveryCommandSend:
				resp.InputResult = delivery.InputNotInserted
				resp.Reason = delivery.InputFailWindowChanged
			case DeliveryCommandCopyClipboard:
			default:
				t.Fatalf("unexpected command %v", cmd.Kind)
			}
			return resp, nil
		}}
		rt := newDirectDeliveryRuntime(t, ui, port, 0)
		s := newDirectDeliverySession(t)

		plan, ok := rt.deliverDictationResult(s, "内容", nil, 100)
		if !ok || plan.Outcome != delivery.OutcomeCopiedOverlayWarning || plan.OverlayStatus != "窗口已切换" {
			t.Fatalf("plan = %+v ok=%v, want window-changed warning fallback", plan, ok)
		}
	})

	t.Run("send succeeds then cancel suppresses delivery UI", func(t *testing.T) {
		ui := &recordingUI{toastAvailable: true, toastShow: true}
		var s *session
		port := &fakeDeliveryPort{execute: func(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error) {
			resp := DeliveryResponse{ID: cmd.ID}
			switch cmd.Kind {
			case DeliveryCommandForeground:
				resp.Foreground = 100
			case DeliveryCommandSend:
				resp.InputResult = delivery.InputInserted
				s.suppressDelivery.Store(true)
				s.deliveryCancel()
			default:
				t.Fatalf("unexpected command after canceled send: %v", cmd.Kind)
			}
			return resp, nil
		}}
		rt := newDirectDeliveryRuntime(t, ui, port, 0)
		s = newDirectDeliverySession(t)

		plan, ok := rt.deliverDictationResult(s, "内容", nil, 100)
		if ok || plan != (delivery.Plan{}) {
			t.Fatalf("delivery after send cancel = (%+v,%v), want zero,false", plan, ok)
		}
		if got := commandKinds(port.commands()); !reflect.DeepEqual(got, []DeliveryCommandKind{
			DeliveryCommandForeground, DeliveryCommandSend,
		}) {
			t.Fatalf("command kinds = %v", got)
		}
		for _, c := range ui.snapshot() {
			if c.kind == "UpdateOverlay" || c.kind == "HideOverlay" || c.kind == "ShowClipboardToast" {
				t.Fatalf("canceled send delivery performed UI side effect: %+v", c)
			}
		}
	})

	t.Run("copy succeeds then cancel suppresses delivery UI", func(t *testing.T) {
		ui := &recordingUI{toastAvailable: true, toastShow: true}
		var s *session
		port := &fakeDeliveryPort{execute: func(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error) {
			resp := DeliveryResponse{ID: cmd.ID}
			switch cmd.Kind {
			case DeliveryCommandForeground:
				resp.Foreground = 200
			case DeliveryCommandCopyClipboard:
				s.suppressDelivery.Store(true)
				s.deliveryCancel()
			default:
				t.Fatalf("unexpected command after canceled copy: %v", cmd.Kind)
			}
			return resp, nil
		}}
		rt := newDirectDeliveryRuntime(t, ui, port, 0)
		s = newDirectDeliverySession(t)

		plan, ok := rt.deliverDictationResult(s, "内容", nil, 100)
		if ok || plan != (delivery.Plan{}) {
			t.Fatalf("delivery after copy cancel = (%+v,%v), want zero,false", plan, ok)
		}
		if got := commandKinds(port.commands()); !reflect.DeepEqual(got, []DeliveryCommandKind{
			DeliveryCommandForeground, DeliveryCommandCopyClipboard,
		}) {
			t.Fatalf("command kinds = %v", got)
		}
		for _, c := range ui.snapshot() {
			if c.kind == "UpdateOverlay" || c.kind == "HideOverlay" || c.kind == "ShowClipboardToast" {
				t.Fatalf("canceled copy delivery performed UI side effect: %+v", c)
			}
		}
	})

	t.Run("monotonic command IDs across deliveries", func(t *testing.T) {
		ui := &recordingUI{}
		port := &fakeDeliveryPort{execute: func(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error) {
			resp := DeliveryResponse{ID: cmd.ID}
			if cmd.Kind == DeliveryCommandForeground {
				resp.Foreground = 100
			} else if cmd.Kind == DeliveryCommandSend {
				resp.InputResult = delivery.InputInserted
			}
			return resp, nil
		}}
		rt := newDirectDeliveryRuntime(t, ui, port, 0)
		s := newDirectDeliverySession(t)
		if _, ok := rt.deliverDictationResult(s, "一", nil, 100); !ok {
			t.Fatal("first delivery canceled")
		}
		if _, ok := rt.deliverDictationResult(s, "二", nil, 100); !ok {
			t.Fatal("second delivery canceled")
		}
		cmds := port.commands()
		if len(cmds) != 4 {
			t.Fatalf("commands len = %d, want 4", len(cmds))
		}
		assertCommandIDs(t, cmds, 1)
	})
}
