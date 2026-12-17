package engine

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"online_asr_go/internal/core/audio"
	"online_asr_go/internal/core/config"
)

func TestDictationSkipsInvalidFrameLengths(t *testing.T) {
	client := newFakeASRClient()
	ui := &recordingUI{}

	good := make([]byte, FrameBytes)
	badShort := make([]byte, FrameBytes-2)
	badLong := make([]byte, FrameBytes+2)
	opts := baseTestOptions(ui)
	opts.Client = client
	opts.DictationCapture = &fakeDictationCapture{fn: func(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
		for _, frame := range [][]byte{badShort, badLong, good} {
			if err := onFrame(frame); err != nil {
				return err
			}
		}
		<-ctx.Done()
		return ctx.Err()
	}}
	rt := mustNewRuntime(t, opts)
	t.Cleanup(func() { closeTestRuntime(t, rt) })

	if err := rt.StartDictation(21); err != nil {
		t.Fatalf("StartDictation: %v", err)
	}
	waitUICall(t, ui, "recording overlay", func(c uiCall) bool {
		return c.kind == "UpdateOverlay" && c.status == "录音中" && c.level == OverlayRecording
	})
	waitCondition(t, "valid frame sent", func() bool {
		return client.sendSuccessCount() == 1
	})
	// Give the capture loop time to process any (incorrectly) accepted extra frames.
	time.Sleep(20 * time.Millisecond)
	if got := client.sendSuccessCount(); got != 1 {
		t.Fatalf("valid frames sent = %d, want 1 (invalid frames must be skipped)", got)
	}
	rt.StopDictation()
	waitCondition(t, "idle after stop", func() bool {
		return rt.DictationState() == DictationIdle
	})
}

func TestSubtitleSkipsInvalidFrameLengths(t *testing.T) {
	client := newFakeASRClient()
	ui := &recordingUI{}
	clock := newFakeClock()
	good := make([]byte, FrameBytes)
	bad := make([]byte, FrameBytes-1)
	var captureDone atomic.Bool
	opts := baseTestOptions(ui)
	opts.Client = client
	opts.Clock = clock
	opts.NewEncoder = func(sampleRate, channels, frameDurationMs int) (audio.FrameEncoder, error) {
		return &fakeEncoder{frameSize: sampleRate / 1000 * frameDurationMs * channels * 2}, nil
	}
	opts.SubtitleCapture = &fakeSubtitleCapture{systemFn: func(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
		if err := onFrame(bad); err != nil {
			return err
		}
		if err := onFrame(good); err != nil {
			return err
		}
		captureDone.Store(true)
		<-ctx.Done()
		return ctx.Err()
	}}
	rt := mustNewRuntime(t, opts)
	t.Cleanup(func() { closeTestRuntime(t, rt) })

	if err := rt.ToggleSubtitle(); err != nil {
		t.Fatalf("ToggleSubtitle: %v", err)
	}
	waitCondition(t, "subtitle capture pushed frames", func() bool {
		return captureDone.Load() && client.sendSuccessCount() >= 1
	})
	// One invalid frame + one valid frame => exactly one successful send.
	time.Sleep(20 * time.Millisecond)
	if got := client.sendSuccessCount(); got != 1 {
		t.Fatalf("subtitle valid frames sent = %d, want 1", got)
	}
	if err := rt.StopSubtitle(); err != nil {
		t.Fatalf("StopSubtitle: %v", err)
	}
	waitCondition(t, "subtitle stopped", func() bool {
		return !rt.SubtitleBusy() && !rt.SubtitleActive()
	})
}

func TestSubtitleConfigLoadOutsideRuntimeLock(t *testing.T) {
	ui := &recordingUI{}
	loaderEntered := make(chan struct{})
	releaseLoader := make(chan struct{})
	opts := baseTestOptions(ui)
	opts.LoadSubtitleConfig = func() (config.SubtitleConfig, error) {
		close(loaderEntered)
		<-releaseLoader
		return config.DefaultSubtitleConfig(), nil
	}
	opts.LoadSubtitleAudioConfig = func() (config.SubtitleAudioConfig, error) {
		return config.DefaultSubtitleAudioConfig(), nil
	}
	opts.SubtitleCapture = &fakeSubtitleCapture{systemFn: func(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	rt := mustNewRuntime(t, opts)
	t.Cleanup(func() { closeTestRuntime(t, rt) })

	toggleDone := make(chan error, 1)
	go func() { toggleDone <- rt.ToggleSubtitle() }()
	select {
	case <-loaderEntered:
	case <-time.After(time.Second):
		t.Fatal("subtitle config loader did not start")
	}

	// Runtime queries and stop paths must remain responsive while config loads.
	quick := make(chan struct{})
	go func() {
		_ = rt.Closed()
		_ = rt.DictationState()
		_ = rt.SubtitleActive()
		_ = rt.StopSubtitle()
		close(quick)
	}()
	select {
	case <-quick:
	case <-time.After(time.Second):
		t.Fatal("runtime lock blocked by subtitle config loading")
	}

	close(releaseLoader)
	select {
	case err := <-toggleDone:
		if err != nil {
			t.Fatalf("ToggleSubtitle: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("ToggleSubtitle did not return after config load")
	}
	waitCondition(t, "subtitle stopped after early stop during config load", func() bool {
		return !rt.SubtitleBusy() && !rt.SubtitleActive()
	})
}
