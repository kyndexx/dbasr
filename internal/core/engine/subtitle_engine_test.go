package engine

import (
	"context"
	"testing"

	"online_asr_go/internal/core/audio"
	"online_asr_go/internal/core/config"
	"online_asr_go/internal/core/subtitle"
)

func TestSubtitleToggleStartStopAndBusy(t *testing.T) {
	client := newFakeASRClient()
	client.blockStart = true
	ui := &recordingUI{}
	clock := newFakeClock()
	capture := &fakeSubtitleCapture{systemFn: func(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	opts := baseTestOptions(ui)
	opts.Client = client
	opts.NewEncoder = func(sampleRate, channels, frameDurationMs int) (audio.FrameEncoder, error) {
		return &fakeEncoder{}, nil
	}
	opts.SubtitleCapture = capture
	opts.Clock = clock
	opts.LoadSubtitleConfig = func() (config.SubtitleConfig, error) {
		return config.DefaultSubtitleConfig(), nil
	}
	opts.LoadSubtitleAudioConfig = func() (config.SubtitleAudioConfig, error) {
		return config.DefaultSubtitleAudioConfig(), nil
	}
	opts.NewTranslateClient = func() subtitle.TranslatorClient { return nil }
	rt := mustNewRuntime(t, opts)
	t.Cleanup(func() { closeTestRuntime(t, rt) })

	rt.ToggleSubtitle()
	waitUICall(t, ui, "ShowSubtitleOverlay listening", func(c uiCall) bool {
		return c.kind == "ShowSubtitleOverlay" && c.status == subtitleStatusListening && c.level == OverlayRecording
	})
	waitUICall(t, ui, "SetSubtitleActive true", func(c uiCall) bool {
		return c.kind == "SetSubtitleActive" && c.active
	})
	waitCondition(t, "subtitle StartSession attempt", func() bool {
		calls, _, _, _, _ := client.stats()
		return calls >= 1
	})
	if !rt.subtitle.isBusy() {
		t.Fatal("subtitle should be busy after start")
	}

	// Dictation start is ignored while subtitles are active and resets recording UI.
	rt.StartDictation(9)
	waitUICall(t, ui, "ResetRecording while subtitle active", func(c uiCall) bool {
		return c.kind == "ResetRecording"
	})
	for _, c := range ui.snapshot() {
		if c.kind == "ShowOverlayAt" {
			t.Fatalf("unexpected dictation overlay while subtitle busy: %+v", c)
		}
	}

	rt.ToggleSubtitle()
	waitUICall(t, ui, "UpdateSubtitleOverlay stopped", func(c uiCall) bool {
		return c.kind == "UpdateSubtitleOverlay" && c.status == subtitleStatusStopped && c.level == OverlayPreparing
	})
	waitUICall(t, ui, "SetSubtitleActive false", func(c uiCall) bool {
		return c.kind == "SetSubtitleActive" && !c.active
	})
	waitCondition(t, "subtitle not busy after stop", func() bool {
		return !rt.subtitle.isBusy()
	})
}
