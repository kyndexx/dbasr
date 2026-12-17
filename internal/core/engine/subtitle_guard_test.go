package engine

import (
	"context"
	"sync"
	"testing"
	"time"

	"online_asr_go/internal/core/audio"
)

// gatedNoticeClock blocks Sleep calls until the test releases them. Returning
// true even after cancellation simulates a notice timer that woke just before
// teardown; the run guard must reject the stale UI write.
type gatedNoticeClock struct {
	mu           sync.Mutex
	now          time.Time
	sleepStarted chan time.Duration
	release      chan struct{}
}

func newGatedNoticeClock() *gatedNoticeClock {
	return &gatedNoticeClock{
		now:          time.Unix(1000, 0),
		sleepStarted: make(chan time.Duration, 1),
		release:      make(chan struct{}),
	}
}

func (c *gatedNoticeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *gatedNoticeClock) Sleep(ctx context.Context, d time.Duration) bool {
	select {
	case c.sleepStarted <- d:
	default:
	}
	<-c.release
	return true
}

type finalizeOrderUI struct {
	*recordingUI
	onInactive func()
}

func (u *finalizeOrderUI) SetSubtitleActive(active bool) {
	if !active && u.onInactive != nil {
		u.onInactive()
	}
	u.recordingUI.SetSubtitleActive(active)
}

func TestSubtitleFinalizeDeactivatesBeforeClearingRunAndDropsStaleNotice(t *testing.T) {
	clock := newGatedNoticeClock()
	ui := &finalizeOrderUI{recordingUI: &recordingUI{}}
	opts := baseTestOptions(ui)
	opts.Client = newFakeASRClient()
	opts.Clock = clock
	rt := mustNewRuntime(t, opts)
	t.Cleanup(func() { closeTestRuntime(t, rt) })

	run := newSubtitleRun(rt)
	rt.subtitle.mu.Lock()
	rt.subtitle.run = run
	rt.subtitle.active = true
	rt.subtitle.mu.Unlock()

	var inactiveCalls int
	var busyAtInactive, activeAtInactive bool
	ui.onInactive = func() {
		inactiveCalls++
		busyAtInactive = rt.SubtitleBusy()
		activeAtInactive = rt.SubtitleActive()
	}

	run.notifyAudioFallback("警告")
	select {
	case d := <-clock.sleepStarted:
		if d <= 0 {
			t.Fatalf("notice timer sleep duration = %v, want > 0", d)
		}
	case <-time.After(time.Second):
		t.Fatal("notice timer did not start sleeping")
	}

	run.finalize()
	close(clock.release)
	rt.wg.Wait()

	if inactiveCalls != 1 {
		t.Fatalf("SetSubtitleActive(false) calls = %d, want 1", inactiveCalls)
	}
	if !busyAtInactive || activeAtInactive {
		t.Fatalf("state during SetSubtitleActive(false): busy=%v active=%v, want busy=true active=false", busyAtInactive, activeAtInactive)
	}
	if rt.SubtitleBusy() || rt.SubtitleActive() {
		t.Fatalf("after finalize: busy=%v active=%v, want false/false", rt.SubtitleBusy(), rt.SubtitleActive())
	}

	statusCalls := 0
	for _, c := range ui.snapshot() {
		if c.kind == "SetSubtitleStatus" {
			statusCalls++
			if c.status != "警告" || c.level != OverlayWarning {
				t.Fatalf("stale notice UI write after finalize: %+v", c)
			}
		}
	}
	if statusCalls != 1 {
		t.Fatalf("SetSubtitleStatus calls = %d, want 1 (warning only)", statusCalls)
	}
}

func TestSubtitleNoticeTimerIgnoredAfterStopAndRestart(t *testing.T) {
	clock := newGatedNoticeClock()
	ui := &recordingUI{}
	client := newFakeASRClient()
	client.blockStart = true
	opts := baseTestOptions(ui)
	opts.Client = client
	opts.Clock = clock
	opts.NewEncoder = func(sampleRate, channels, frameDurationMs int) (audio.FrameEncoder, error) {
		return &fakeEncoder{}, nil
	}
	opts.SubtitleCapture = &fakeSubtitleCapture{systemFn: func(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	rt := mustNewRuntime(t, opts)
	t.Cleanup(func() { closeTestRuntime(t, rt) })

	if err := rt.ToggleSubtitle(); err != nil {
		t.Fatalf("ToggleSubtitle first start: %v", err)
	}
	waitUICall(t, ui, "first ShowSubtitleOverlay", func(c uiCall) bool {
		return c.kind == "ShowSubtitleOverlay" && c.status == subtitleStatusListening
	})
	waitCondition(t, "first StartSession call", func() bool {
		calls, _, _, _, _ := client.stats()
		return calls >= 1
	})
	rt.subtitle.mu.Lock()
	run1 := rt.subtitle.run
	rt.subtitle.mu.Unlock()
	if run1 == nil {
		t.Fatal("first subtitle run is nil")
	}
	run1.notifyAudioFallback("警告")
	select {
	case <-clock.sleepStarted:
	case <-time.After(time.Second):
		t.Fatal("notice timer did not start sleeping")
	}

	if err := rt.StopSubtitle(); err != nil {
		t.Fatalf("StopSubtitle first: %v", err)
	}
	waitCondition(t, "first subtitle run finalized", func() bool {
		return !rt.SubtitleBusy() && !rt.SubtitleActive()
	})

	if err := rt.ToggleSubtitle(); err != nil {
		t.Fatalf("ToggleSubtitle restart: %v", err)
	}
	waitCondition(t, "second run active and shown", func() bool {
		shows := 0
		for _, c := range ui.snapshot() {
			if c.kind == "ShowSubtitleOverlay" {
				shows++
			}
		}
		return shows >= 2 && rt.SubtitleActive()
	})
	waitCondition(t, "second StartSession call", func() bool {
		calls, _, _, _, _ := client.stats()
		return calls >= 2
	})

	// Release the old notice timer after the new run is active. Its stale
	// restore callback must not touch the UI.
	close(clock.release)
	if err := rt.StopSubtitle(); err != nil {
		t.Fatalf("StopSubtitle second: %v", err)
	}
	waitCondition(t, "second subtitle run finalized", func() bool {
		return !rt.SubtitleBusy() && !rt.SubtitleActive()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := rt.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}

	statusCalls := 0
	for _, c := range ui.snapshot() {
		if c.kind == "SetSubtitleStatus" {
			statusCalls++
			if c.status != "警告" || c.level != OverlayWarning {
				t.Fatalf("stale notice UI write after stop/restart: %+v", c)
			}
		}
	}
	if statusCalls != 1 {
		t.Fatalf("SetSubtitleStatus calls = %d, want 1 (warning only)", statusCalls)
	}
}
