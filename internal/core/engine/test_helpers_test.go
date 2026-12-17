package engine

import (
	"context"
	"sync"
	"testing"
	"time"

	"online_asr_go/internal/core/audio"
	"online_asr_go/internal/core/config"
	"online_asr_go/internal/core/delivery"
	"online_asr_go/internal/core/subtitle"
)

type fakeUI struct{}

func (*fakeUI) ShowOverlayAt(string, string, OverlayLevel, delivery.TargetID) {}
func (*fakeUI) UpdateOverlay(string, string, OverlayLevel)                    {}
func (*fakeUI) SetOverlayStatus(string, OverlayLevel)                         {}
func (*fakeUI) SetOverlayText(string)                                         {}
func (*fakeUI) SetOverlayAudioLevel(float64)                                  {}
func (*fakeUI) SetOverlayFinishable(bool)                                     {}
func (*fakeUI) HideOverlay()                                                  {}
func (*fakeUI) ResetRecording()                                               {}
func (*fakeUI) ShowSubtitleOverlay(string, string, OverlayLevel)              {}
func (*fakeUI) UpdateSubtitleOverlay(string, string, OverlayLevel)            {}
func (*fakeUI) SetSubtitleStatus(string, OverlayLevel)                        {}
func (*fakeUI) SetSubtitleText(string)                                        {}
func (*fakeUI) SetSubtitleFullText(string)                                    {}
func (*fakeUI) HideSubtitleOverlay()                                          {}
func (*fakeUI) SetSubtitleActive(bool)                                        {}
func (*fakeUI) SetLastResult(string)                                          {}
func (*fakeUI) ToastAvailable() bool                                          { return false }
func (*fakeUI) ShowClipboardToast(string, delivery.TargetID) bool             { return false }

type fakeDeliveryPort struct {
	mu      sync.Mutex
	execute func(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error)
	cmds    []DeliveryCommand
}

func (p *fakeDeliveryPort) Execute(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error) {
	p.mu.Lock()
	p.cmds = append(p.cmds, cmd)
	fn := p.execute
	p.mu.Unlock()
	if fn != nil {
		return fn(ctx, cmd)
	}
	resp := DeliveryResponse{ID: cmd.ID}
	if cmd.Kind == DeliveryCommandSend {
		resp.InputResult = delivery.InputInserted
	}
	return resp, nil
}

func (p *fakeDeliveryPort) commands() []DeliveryCommand {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]DeliveryCommand, len(p.cmds))
	copy(out, p.cmds)
	return out
}

type fakeEncoder struct {
	frameSize int
}

func (e *fakeEncoder) Encode(pcm []byte) ([]byte, error) {
	return append([]byte(nil), pcm...), nil
}
func (e *fakeEncoder) FrameSize() int { return e.frameSize }
func (e *fakeEncoder) Close()         {}

type fakeDictationCapture struct {
	fn func(context.Context, int, int, int, func([]byte) error) error
}

func (p *fakeDictationCapture) CaptureRecord(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
	if p.fn != nil {
		return p.fn(ctx, sampleRate, channels, frameDurationMs, onFrame)
	}
	<-ctx.Done()
	return ctx.Err()
}

type fakeSubtitleCapture struct {
	systemFn    func(context.Context, int, int, int, func([]byte) error) error
	deviceFn    func(context.Context, int, int, int, uint32, func([]byte) error) error
	processFn   func(context.Context, uint32, int, int, int, func([]byte) error) error
	resolveFn   func(string, uint32, uint64) (AudioProcessInfo, bool, error)
	waitFn      func(context.Context, uint32) error
	supportedFn func() bool
}

func (p *fakeSubtitleCapture) CaptureSystem(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
	if p.systemFn != nil {
		return p.systemFn(ctx, sampleRate, channels, frameDurationMs, onFrame)
	}
	return nil
}

func (p *fakeSubtitleCapture) CaptureDevice(ctx context.Context, sampleRate, channels, frameDurationMs int, deviceID uint32, onFrame func([]byte) error) error {
	if p.deviceFn != nil {
		return p.deviceFn(ctx, sampleRate, channels, frameDurationMs, deviceID, onFrame)
	}
	return nil
}

func (p *fakeSubtitleCapture) CaptureProcess(ctx context.Context, rootPID uint32, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
	if p.processFn != nil {
		return p.processFn(ctx, rootPID, sampleRate, channels, frameDurationMs, onFrame)
	}
	return nil
}

func (p *fakeSubtitleCapture) ResolveAudioProcess(path string, hintPID uint32, hintStartTime uint64) (AudioProcessInfo, bool, error) {
	if p.resolveFn != nil {
		return p.resolveFn(path, hintPID, hintStartTime)
	}
	return AudioProcessInfo{}, false, nil
}

func (p *fakeSubtitleCapture) WaitProcessExit(ctx context.Context, rootPID uint32) error {
	if p.waitFn != nil {
		return p.waitFn(ctx, rootPID)
	}
	return ctx.Err()
}

func (p *fakeSubtitleCapture) IsProcessLoopbackSupported() bool {
	if p.supportedFn != nil {
		return p.supportedFn()
	}
	return false
}

func baseTestOptions(ui UI) Options {
	return Options{
		Client: newFakeASRClient(),
		UI:     ui,
		NewEncoder: func(sampleRate, channels, frameDurationMs int) (audio.FrameEncoder, error) {
			return &fakeEncoder{frameSize: sampleRate / 1000 * frameDurationMs * channels * 2}, nil
		},
		DictationCapture: &fakeDictationCapture{},
		SubtitleCapture:  &fakeSubtitleCapture{},
		Delivery:         &fakeDeliveryPort{},
		NewTranslateClient: func() subtitle.TranslatorClient {
			return nil
		},
		LoadSubtitleConfig: func() (config.SubtitleConfig, error) {
			return config.DefaultSubtitleConfig(), nil
		},
		LoadSubtitleAudioConfig: func() (config.SubtitleAudioConfig, error) {
			return config.DefaultSubtitleAudioConfig(), nil
		},
	}
}

func mustNewRuntime(t *testing.T, opts Options) *Runtime {
	t.Helper()
	rt, err := NewRuntime(opts)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	return rt
}

func newTestRuntime() *Runtime {
	rt, err := NewRuntime(baseTestOptions(&fakeUI{}))
	if err != nil {
		panic(err)
	}
	return rt
}

// newTestRuntimeFor creates a test Runtime and guarantees Runtime.Close (and
// client Close exactly once) runs during test cleanup.
func newTestRuntimeFor(t *testing.T) *Runtime {
	t.Helper()
	rt := newTestRuntime()
	t.Cleanup(func() { closeTestRuntime(t, rt) })
	return rt
}

func closeTestRuntime(t *testing.T, rt *Runtime) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := rt.Close(ctx); err != nil && err != context.Canceled {
		t.Fatalf("Close: %v", err)
	}
}
