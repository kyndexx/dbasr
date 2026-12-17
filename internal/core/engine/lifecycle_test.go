package engine

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"online_asr_go/internal/core/audio"
	"online_asr_go/internal/core/delivery"
)

func statsTuple(start, finish, reset, warmup, frames int) [5]int {
	return [5]int{start, finish, reset, warmup, frames}
}

type resetProbeUI struct {
	recordingUI
	onReset func()
}

func (u *resetProbeUI) ResetRecording() {
	u.recordingUI.ResetRecording()
	if u.onReset != nil {
		u.onReset()
	}
}

func TestStartDictationBusyUnlocksBeforeResetRecording(t *testing.T) {
	ui := &resetProbeUI{}
	rt := mustNewRuntime(t, baseTestOptions(ui))
	t.Cleanup(func() { closeTestRuntime(t, rt) })

	rt.mu.Lock()
	rt.state = DictationRecording
	rt.sess = &session{}
	rt.mu.Unlock()

	var resetCalled bool
	lockFree := make(chan bool, 1)
	ui.onReset = func() {
		resetCalled = true
		done := make(chan struct{})
		go func() {
			_ = rt.DictationState()
			close(done)
		}()
		select {
		case <-done:
			lockFree <- true
		case <-time.After(time.Second):
			lockFree <- false
		}
	}
	if err := rt.StartDictation(5); !errors.Is(err, ErrBusy) {
		t.Fatalf("StartDictation busy = %v, want ErrBusy", err)
	}
	if !resetCalled {
		t.Fatal("ResetRecording was not called in busy branch")
	}
	if !<-lockFree {
		t.Fatal("Runtime.mu was still held during ResetRecording")
	}
	rt.mu.Lock()
	state, sess := rt.state, rt.sess
	rt.mu.Unlock()
	if state != DictationRecording || sess == nil {
		t.Fatalf("busy StartDictation mutated state/session: %v/%v", state, sess)
	}
	for _, c := range ui.snapshot() {
		if c.kind == "ShowOverlayAt" {
			t.Fatalf("busy StartDictation showed overlay: %+v", c)
		}
	}
}

func TestNewRuntimeValidatesOptions(t *testing.T) {
	valid := baseTestOptions(&fakeUI{})
	rt, err := NewRuntime(valid)
	if err != nil {
		t.Fatalf("NewRuntime(valid): %v", err)
	}
	closeTestRuntime(t, rt)

	cases := []struct {
		name   string
		mutate func(*Options)
	}{
		{"nil UI", func(o *Options) { o.UI = nil }},
		{"nil client", func(o *Options) { o.Client = nil }},
		{"nil encoder", func(o *Options) { o.NewEncoder = nil }},
		{"nil dictation capture", func(o *Options) { o.DictationCapture = nil }},
		{"nil subtitle capture", func(o *Options) { o.SubtitleCapture = nil }},
		{"nil delivery", func(o *Options) { o.Delivery = nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := baseTestOptions(&fakeUI{})
			tc.mutate(&opts)
			if err := opts.Validate(); !errors.Is(err, ErrInvalidOptions) {
				t.Fatalf("Validate() = %v, want ErrInvalidOptions", err)
			}
			rt, err := NewRuntime(opts)
			if rt != nil || !errors.Is(err, ErrInvalidOptions) {
				t.Fatalf("NewRuntime() = (%v, %v), want (nil, ErrInvalidOptions)", rt, err)
			}
		})
	}
}

func TestOverlayLevelFromDelivery(t *testing.T) {
	tests := []struct {
		in   delivery.OverlayLevel
		want OverlayLevel
	}{
		{delivery.OverlayNone, OverlayPreparing},
		{delivery.OverlaySuccess, OverlaySuccess},
		{delivery.OverlayWarning, OverlayWarning},
		{delivery.OverlayError, OverlayError},
		{delivery.OverlayLevel(99), OverlayPreparing},
	}
	for _, tc := range tests {
		if got := overlayLevelFromDelivery(tc.in); got != tc.want {
			t.Fatalf("overlayLevelFromDelivery(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestRuntimeCloseLifecycleAndClientOwnership(t *testing.T) {
	client := newFakeASRClient()
	client.warmupBlock = true
	ui := &recordingUI{}
	opts := baseTestOptions(ui)
	opts.Client = client
	rt := mustNewRuntime(t, opts)

	if err := rt.Prewarm(); err != nil {
		t.Fatalf("Prewarm: %v", err)
	}
	select {
	case <-client.warmupCh:
	case <-time.After(time.Second):
		t.Fatal("Prewarm did not start Warmup")
	}
	if err := rt.StartDictation(7); err != nil {
		t.Fatalf("StartDictation: %v", err)
	}
	waitUICall(t, ui, "ShowOverlayAt", func(c uiCall) bool {
		return c.kind == "ShowOverlayAt" && c.target == 7
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := rt.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !rt.Closed() {
		t.Fatal("Closed() = false after Close")
	}
	if got := client.closeCount(); got != 1 {
		t.Fatalf("client close calls = %d, want 1", got)
	}
	if got := rt.DictationState(); got != DictationIdle {
		t.Fatalf("state after Close = %v, want idle", got)
	}
	if cmds := rt.delivery.(*fakeDeliveryPort).commands(); len(cmds) != 0 {
		t.Fatalf("Close/cancel must not deliver dictation, got commands %+v", cmds)
	}

	// No goroutine/UI/client activity after Close returns.
	uiCount := len(ui.snapshot())
	startBefore, finishBefore, resetBefore, warmupBefore, framesBefore := client.stats()
	time.Sleep(30 * time.Millisecond)
	if got := len(ui.snapshot()); got != uiCount {
		t.Fatalf("UI calls after Close: before=%d after=%d", uiCount, got)
	}
	startAfter, finishAfter, resetAfter, warmupAfter, framesAfter := client.stats()
	if startAfter != startBefore || finishAfter != finishBefore || resetAfter != resetBefore ||
		warmupAfter != warmupBefore || framesAfter != framesBefore {
		t.Fatalf("client calls after Close: before=%v after=%v", statsTuple(startBefore, finishBefore, resetBefore, warmupBefore, framesBefore), statsTuple(startAfter, finishAfter, resetAfter, warmupAfter, framesAfter))
	}

	// New operations are rejected without side effects; Close is idempotent.
	if err := rt.StartDictation(8); !errors.Is(err, ErrClosed) {
		t.Fatalf("StartDictation after Close = %v, want ErrClosed", err)
	}
	if err := rt.StopDictation(); !errors.Is(err, ErrClosed) {
		t.Fatalf("StopDictation after Close = %v, want ErrClosed", err)
	}
	if err := rt.CancelDictation(); !errors.Is(err, ErrClosed) {
		t.Fatalf("CancelDictation after Close = %v, want ErrClosed", err)
	}
	if err := rt.ToggleSubtitle(); !errors.Is(err, ErrClosed) {
		t.Fatalf("ToggleSubtitle after Close = %v, want ErrClosed", err)
	}
	if err := rt.StopSubtitle(); !errors.Is(err, ErrClosed) {
		t.Fatalf("StopSubtitle after Close = %v, want ErrClosed", err)
	}
	if err := rt.Prewarm(); !errors.Is(err, ErrClosed) {
		t.Fatalf("Prewarm after Close = %v, want ErrClosed", err)
	}
	if err := rt.Close(context.Background()); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if got := client.closeCount(); got != 1 {
		t.Fatalf("client close calls after second Close = %d, want 1", got)
	}
	if got := len(ui.snapshot()); got != uiCount {
		t.Fatalf("rejected operations after Close changed UI: before=%d after=%d", uiCount, got)
	}
}

func TestStopSubtitleIdempotentAndToggleCleanup(t *testing.T) {
	t.Run("stop active subtitles is idempotent", func(t *testing.T) {
		client := newFakeASRClient()
		client.blockStart = true
		ui := &recordingUI{}
		opts := baseTestOptions(ui)
		opts.Client = client
		opts.Clock = newFakeClock()
		opts.SubtitleCapture = &fakeSubtitleCapture{systemFn: func(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
			<-ctx.Done()
			return ctx.Err()
		}}
		rt := mustNewRuntime(t, opts)
		t.Cleanup(func() { closeTestRuntime(t, rt) })

		if err := rt.ToggleSubtitle(); err != nil {
			t.Fatalf("ToggleSubtitle start: %v", err)
		}
		waitUICall(t, ui, "ShowSubtitleOverlay", func(c uiCall) bool {
			return c.kind == "ShowSubtitleOverlay" && c.status == subtitleStatusListening
		})
		if err := rt.StopSubtitle(); err != nil {
			t.Fatalf("StopSubtitle first: %v", err)
		}
		if err := rt.StopSubtitle(); err != nil {
			t.Fatalf("StopSubtitle second: %v", err)
		}
		waitUICall(t, ui, "UpdateSubtitleOverlay stopped", func(c uiCall) bool {
			return c.kind == "UpdateSubtitleOverlay" && c.status == subtitleStatusStopped
		})
		waitCondition(t, "subtitle run cleared", func() bool {
			return !rt.SubtitleBusy() && !rt.SubtitleActive()
		})
		shows := 0
		for _, c := range ui.snapshot() {
			if c.kind == "ShowSubtitleOverlay" {
				shows++
			}
		}
		if shows != 1 {
			t.Fatalf("ShowSubtitleOverlay calls = %d, want 1", shows)
		}
	})

	t.Run("toggle during cleanup does not restart", func(t *testing.T) {
		ui := &recordingUI{}
		rt := mustNewRuntime(t, baseTestOptions(ui))
		t.Cleanup(func() { closeTestRuntime(t, rt) })
		run := newSubtitleRun(rt)
		rt.subtitle.mu.Lock()
		rt.subtitle.run = run
		rt.subtitle.active = false
		rt.subtitle.mu.Unlock()
		if err := rt.ToggleSubtitle(); !errors.Is(err, ErrBusy) {
			t.Fatalf("ToggleSubtitle during cleanup = %v, want ErrBusy", err)
		}
		rt.subtitle.mu.Lock()
		gotRun, active := rt.subtitle.run, rt.subtitle.active
		rt.subtitle.mu.Unlock()
		if gotRun != run || active {
			t.Fatalf("manager changed during cleanup toggle: run=%p active=%v", gotRun, active)
		}
		for _, c := range ui.snapshot() {
			if c.kind == "ShowSubtitleOverlay" {
				t.Fatalf("cleanup toggle restarted subtitles: %+v", c)
			}
		}
		// Cleanup the synthetic untracked run before Close.
		rt.subtitle.finishRun(run)
	})

	t.Run("stop during cleanup aborts without restart", func(t *testing.T) {
		ui := &recordingUI{}
		rt := mustNewRuntime(t, baseTestOptions(ui))
		t.Cleanup(func() { closeTestRuntime(t, rt) })
		run := newSubtitleRun(rt)
		rt.subtitle.mu.Lock()
		rt.subtitle.run = run
		rt.subtitle.active = false
		rt.subtitle.mu.Unlock()
		if err := rt.StopSubtitle(); err != nil {
			t.Fatalf("StopSubtitle cleanup: %v", err)
		}
		if run.ctx.Err() == nil {
			t.Fatal("StopSubtitle cleanup should abort finishing run")
		}
		for _, c := range ui.snapshot() {
			if c.kind == "ShowSubtitleOverlay" {
				t.Fatalf("stop restarted subtitles: %+v", c)
			}
		}
		rt.subtitle.finishRun(run)
	})
}

func TestDictationStartCanceledWhileStarting(t *testing.T) {
	client := newFakeASRClient()
	client.blockStart = true
	ui := &recordingUI{}
	opts := baseTestOptions(ui)
	opts.Client = client
	opts.DictationCapture = &fakeDictationCapture{fn: func(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	rt := mustNewRuntime(t, opts)
	t.Cleanup(func() { closeTestRuntime(t, rt) })

	if err := rt.StartDictation(11); err != nil {
		t.Fatalf("StartDictation: %v", err)
	}
	waitUICall(t, ui, "ShowOverlayAt", func(c uiCall) bool {
		return c.kind == "ShowOverlayAt" && c.target == 11
	})
	if err := rt.StopDictation(); err != nil {
		t.Fatalf("StopDictation: %v", err)
	}
	waitUICall(t, ui, "UpdateOverlay canceled hide", func(c uiCall) bool {
		return c.kind == "HideOverlay"
	})
	waitCondition(t, "dictation idle after cancel startup", func() bool {
		return rt.DictationState() == DictationIdle
	})
	_, finishCalls, _, _, _ := client.stats()
	if finishCalls != 0 {
		t.Fatalf("FinishSession calls = %d, want 0", finishCalls)
	}
	if cmds := rt.delivery.(*fakeDeliveryPort).commands(); len(cmds) != 0 {
		t.Fatalf("canceled startup must not deliver, got commands %+v", cmds)
	}
}

func TestDictationEncoderInitFailure(t *testing.T) {
	ui := &recordingUI{}
	opts := baseTestOptions(ui)
	opts.Clock = newFakeClock()
	opts.NewEncoder = func(sampleRate, channels, frameDurationMs int) (audio.FrameEncoder, error) {
		return nil, errors.New("no encoder")
	}
	var captureCalled atomic.Bool
	opts.DictationCapture = &fakeDictationCapture{fn: func(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
		captureCalled.Store(true)
		return nil
	}}
	rt := mustNewRuntime(t, opts)
	t.Cleanup(func() { closeTestRuntime(t, rt) })

	if err := rt.StartDictation(12); err != nil {
		t.Fatalf("StartDictation: %v", err)
	}
	waitUICall(t, ui, "encoder init failure cleanup hide", func(c uiCall) bool {
		return c.kind == "HideOverlay"
	})
	waitCondition(t, "idle after encoder failure", func() bool {
		return rt.DictationState() == DictationIdle
	})
	waitUICall(t, ui, "ResetRecording after encoder failure", func(c uiCall) bool {
		return c.kind == "ResetRecording"
	})
	if captureCalled.Load() {
		t.Fatal("capture must not start when encoder init fails")
	}
	startCalls, _, _, _, _ := rt.client.(*fakeASRClient).stats()
	if startCalls != 0 {
		t.Fatalf("StartSession calls = %d, want 0", startCalls)
	}
	if cmds := rt.delivery.(*fakeDeliveryPort).commands(); len(cmds) != 0 {
		t.Fatalf("encoder failure must not deliver, got commands %+v", cmds)
	}
}

func TestDictationMicCaptureErrorFailsStart(t *testing.T) {
	client := newFakeASRClient()
	client.startGate = make(chan struct{})
	ui := &recordingUI{}
	opts := baseTestOptions(ui)
	opts.Client = client
	opts.Clock = newFakeClock()
	opts.DictationCapture = &fakeDictationCapture{fn: func(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
		return errors.New("mic broken")
	}}
	rt := mustNewRuntime(t, opts)
	t.Cleanup(func() { closeTestRuntime(t, rt) })

	if err := rt.StartDictation(13); err != nil {
		t.Fatalf("StartDictation: %v", err)
	}
	waitUICall(t, ui, "capture error status", func(c uiCall) bool {
		return c.kind == "SetOverlayStatus" && c.status == "麦克风异常" && c.level == OverlayError
	})
	rt.mu.Lock()
	sess := rt.sess
	rt.mu.Unlock()
	if sess == nil {
		t.Fatal("missing dictation session")
	}
	waitCondition(t, "captureFailed flag", func() bool {
		return sess.captureFailed.Load()
	})
	close(client.startGate)
	waitCondition(t, "idle after capture failure", func() bool {
		return rt.DictationState() == DictationIdle
	})
	waitUICall(t, ui, "ResetRecording after capture failure", func(c uiCall) bool {
		return c.kind == "ResetRecording"
	})
	waitUICall(t, ui, "HideOverlay after capture failure", func(c uiCall) bool {
		return c.kind == "HideOverlay"
	})
	_, _, resetCalls, _, _ := client.stats()
	if resetCalls < 1 {
		t.Fatalf("client reset calls = %d, want >= 1", resetCalls)
	}
	if cmds := rt.delivery.(*fakeDeliveryPort).commands(); len(cmds) != 0 {
		t.Fatalf("capture failure must not deliver, got commands %+v", cmds)
	}
}

func TestDictationCancelWithoutDelivery(t *testing.T) {
	client := newFakeASRClient()
	ui := &recordingUI{}
	opts := baseTestOptions(ui)
	opts.Client = client
	opts.Clock = newFakeClock()
	opts.DictationCapture = &fakeDictationCapture{fn: func(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	rt := mustNewRuntime(t, opts)
	t.Cleanup(func() { closeTestRuntime(t, rt) })

	if err := rt.StartDictation(14); err != nil {
		t.Fatalf("StartDictation: %v", err)
	}
	waitUICall(t, ui, "recording overlay", func(c uiCall) bool {
		return c.kind == "UpdateOverlay" && c.status == "录音中" && c.level == OverlayRecording
	})
	if err := rt.CancelDictation(); err != nil {
		t.Fatalf("CancelDictation: %v", err)
	}
	waitCondition(t, "idle after CancelDictation", func() bool {
		return rt.DictationState() == DictationIdle
	})
	_, finishCalls, resetCalls, _, _ := client.stats()
	if finishCalls != 0 {
		t.Fatalf("FinishSession calls = %d, want 0 after CancelDictation", finishCalls)
	}
	if resetCalls < 1 {
		t.Fatalf("client reset calls = %d, want >= 1", resetCalls)
	}
	if cmds := rt.delivery.(*fakeDeliveryPort).commands(); len(cmds) != 0 {
		t.Fatalf("CancelDictation must not deliver, got commands %+v", cmds)
	}
	for _, c := range ui.snapshot() {
		if c.kind == "UpdateOverlay" && c.status == "已输入" {
			t.Fatalf("CancelDictation delivered overlay: %+v", c)
		}
	}
}
