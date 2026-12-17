package engine

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"online_asr_go/asr"
	"online_asr_go/internal/core/audio"
)

func newSubtitleLoopRuntime(t *testing.T, client *fakeASRClient, ui *recordingUI, clock Clock, capture *fakeSubtitleCapture) *Runtime {
	t.Helper()
	opts := baseTestOptions(ui)
	opts.Client = client
	opts.Clock = clock
	opts.SubtitleCapture = capture
	opts.NewEncoder = func(sampleRate, channels, frameDurationMs int) (audio.FrameEncoder, error) {
		return &fakeEncoder{frameSize: sampleRate / 1000 * frameDurationMs * channels * 2}, nil
	}
	rt := mustNewRuntime(t, opts)
	t.Cleanup(func() { closeTestRuntime(t, rt) })
	return rt
}

func TestSubtitleLoopReconnectEndToEnd(t *testing.T) {
	client := newFakeASRClient()
	var sendCalls atomic.Int32
	client.sendFn = func(frameData []byte, frameState int, timestampMS int64) error {
		if sendCalls.Add(1) == 1 {
			return errors.New("send failed")
		}
		return nil
	}
	ui := &recordingUI{}
	clock := newFakeClock()
	capture := &fakeSubtitleCapture{systemFn: func(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
		if err := onFrame(make([]byte, FrameBytes)); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}}
	rt := newSubtitleLoopRuntime(t, client, ui, clock, capture)

	if err := rt.ToggleSubtitle(); err != nil {
		t.Fatalf("ToggleSubtitle start: %v", err)
	}
	waitUICall(t, ui, "ShowSubtitleOverlay", func(c uiCall) bool {
		return c.kind == "ShowSubtitleOverlay" && c.status == subtitleStatusListening && c.level == OverlayRecording
	})
	waitUICall(t, ui, "reconnect status", func(c uiCall) bool {
		return c.kind == "SetSubtitleStatus" && c.status == subtitleStatusReconnecting && c.level == OverlayRecording
	})
	waitCondition(t, "second session connection with replay", func() bool {
		calls, _, _, _, _ := client.stats()
		return calls >= 2 && client.sendSuccessCount() >= 1
	})

	if err := rt.StopSubtitle(); err != nil {
		t.Fatalf("StopSubtitle: %v", err)
	}
	waitUICall(t, ui, "stopped overlay", func(c uiCall) bool {
		return c.kind == "UpdateSubtitleOverlay" && c.status == subtitleStatusStopped && c.level == OverlayPreparing
	})
	waitCondition(t, "subtitle stopped", func() bool {
		return !rt.SubtitleBusy() && !rt.SubtitleActive()
	})
	_, finishCalls, resetCalls, _, _ := client.stats()
	if finishCalls < 1 || resetCalls < 1 {
		t.Fatalf("finish/reset calls = %d/%d, want >=1", finishCalls, resetCalls)
	}
}

func TestSubtitleLoopRotationEndToEnd(t *testing.T) {
	client := newFakeASRClient()
	ui := &recordingUI{}
	clock := newFakeClock()
	capture := &fakeSubtitleCapture{systemFn: func(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	rt := newSubtitleLoopRuntime(t, client, ui, clock, capture)

	if err := rt.ToggleSubtitle(); err != nil {
		t.Fatalf("ToggleSubtitle start: %v", err)
	}
	waitUICall(t, ui, "ShowSubtitleOverlay", func(c uiCall) bool {
		return c.kind == "ShowSubtitleOverlay" && c.status == subtitleStatusListening
	})
	waitCondition(t, "initial StartSession", func() bool {
		calls, _, _, _, _ := client.stats()
		return calls >= 1
	})

	longText := strings.Repeat("word ", 50) // 250 runes > hard-text/soft thresholds
	client.results <- asr.ASRResult{Type: asr.RespInterimResult, Text: longText, Optimized: true}
	waitUICall(t, ui, "optimized text pushed to UI", func(c uiCall) bool {
		return c.kind == "SetSubtitleText" && c.text != ""
	})

	// Advance fake clock past the 60s soft rotation interval, then wake the loop
	// with another optimized result so it evaluates rotation at the loop top.
	clock.advance(61 * time.Second)
	client.results <- asr.ASRResult{Type: asr.RespInterimResult, Text: longText, Optimized: true}
	waitCondition(t, "rotation reconnect session start", func() bool {
		calls, finishCalls, _, _, _ := client.stats()
		return calls >= 2 && finishCalls >= 1
	})

	if err := rt.StopSubtitle(); err != nil {
		t.Fatalf("StopSubtitle: %v", err)
	}
	waitCondition(t, "subtitle stopped after rotation", func() bool {
		return !rt.SubtitleBusy() && !rt.SubtitleActive()
	})
	_, finishCalls, _, _, _ := client.stats()
	if finishCalls < 2 {
		t.Fatalf("FinishSession calls after rotation+stop = %d, want >= 2", finishCalls)
	}
	waitUICall(t, ui, "SetSubtitleActive false", func(c uiCall) bool {
		return c.kind == "SetSubtitleActive" && !c.active
	})
}
