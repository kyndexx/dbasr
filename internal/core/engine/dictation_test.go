package engine

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"online_asr_go/asr"
	"online_asr_go/internal/core/audio"
	"online_asr_go/internal/core/delivery"
	"online_asr_go/sami"
)

type uiCall struct {
	kind       string
	status     string
	text       string
	reason     string
	level      OverlayLevel
	target     delivery.TargetID
	anchor     delivery.TargetID
	active     bool
	finishable bool
	audioLevel float64
}

type recordingUI struct {
	mu             sync.Mutex
	calls          []uiCall
	toastAvailable bool
	toastShow      bool
}

func (u *recordingUI) record(c uiCall) {
	u.mu.Lock()
	u.calls = append(u.calls, c)
	u.mu.Unlock()
}

func (u *recordingUI) ShowOverlayAt(status, text string, level OverlayLevel, target delivery.TargetID) {
	u.record(uiCall{kind: "ShowOverlayAt", status: status, text: text, level: level, target: target})
}
func (u *recordingUI) UpdateOverlay(status, text string, level OverlayLevel) {
	u.record(uiCall{kind: "UpdateOverlay", status: status, text: text, level: level})
}
func (u *recordingUI) SetOverlayStatus(status string, level OverlayLevel) {
	u.record(uiCall{kind: "SetOverlayStatus", status: status, level: level})
}
func (u *recordingUI) SetOverlayText(text string) {
	u.record(uiCall{kind: "SetOverlayText", text: text})
}
func (u *recordingUI) SetOverlayAudioLevel(level float64) {
	u.record(uiCall{kind: "SetOverlayAudioLevel", audioLevel: level})
}
func (u *recordingUI) SetOverlayFinishable(finishable bool) {
	u.record(uiCall{kind: "SetOverlayFinishable", finishable: finishable})
}
func (u *recordingUI) HideOverlay() {
	u.record(uiCall{kind: "HideOverlay"})
}
func (u *recordingUI) ResetRecording() {
	u.record(uiCall{kind: "ResetRecording"})
}
func (u *recordingUI) ShowSubtitleOverlay(status, text string, level OverlayLevel) {
	u.record(uiCall{kind: "ShowSubtitleOverlay", status: status, text: text, level: level})
}
func (u *recordingUI) UpdateSubtitleOverlay(status, text string, level OverlayLevel) {
	u.record(uiCall{kind: "UpdateSubtitleOverlay", status: status, text: text, level: level})
}
func (u *recordingUI) SetSubtitleStatus(status string, level OverlayLevel) {
	u.record(uiCall{kind: "SetSubtitleStatus", status: status, level: level})
}
func (u *recordingUI) SetSubtitleText(text string) {
	u.record(uiCall{kind: "SetSubtitleText", text: text})
}
func (u *recordingUI) SetSubtitleFullText(text string) {
	u.record(uiCall{kind: "SetSubtitleFullText", text: text})
}
func (u *recordingUI) HideSubtitleOverlay() {
	u.record(uiCall{kind: "HideSubtitleOverlay"})
}
func (u *recordingUI) SetSubtitleActive(active bool) {
	u.record(uiCall{kind: "SetSubtitleActive", active: active})
}
func (u *recordingUI) SetLastResult(text string) {
	u.record(uiCall{kind: "SetLastResult", text: text})
}
func (u *recordingUI) ToastAvailable() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.toastAvailable
}
func (u *recordingUI) ShowClipboardToast(reason string, anchor delivery.TargetID) bool {
	u.mu.Lock()
	show := u.toastShow
	u.mu.Unlock()
	u.record(uiCall{kind: "ShowClipboardToast", reason: reason, anchor: anchor})
	return show
}

func (u *recordingUI) snapshot() []uiCall {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]uiCall, len(u.calls))
	copy(out, u.calls)
	return out
}

func waitUICall(t *testing.T, u *recordingUI, desc string, match func(uiCall) bool) uiCall {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		for _, c := range u.snapshot() {
			if match(c) {
				return c
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for UI call %s; calls=%+v", desc, u.snapshot())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

type sentFrame struct {
	data  []byte
	state int
	ts    int64
}

type fakeASRClient struct {
	mu          sync.Mutex
	warmupCh    chan context.Context
	startCalls  int
	startErr    func(call int) error
	blockStart  bool
	startGate   chan struct{}
	warmupBlock bool
	sendFn      func(frameData []byte, frameState int, timestampMS int64) error
	finishText  string
	finishErr   error
	finishCalls int
	resetCalls  int
	warmupCalls int
	closeCalls  int
	sendCalls   int
	sendSuccess int
	frames      []sentFrame
	results     chan asr.ASRResult
}

func newFakeASRClient() *fakeASRClient {
	return &fakeASRClient{
		warmupCh: make(chan context.Context, 8),
		results:  make(chan asr.ASRResult, 16),
	}
}

func (c *fakeASRClient) Warmup(ctx context.Context) {
	c.mu.Lock()
	c.warmupCalls++
	block := c.warmupBlock
	c.mu.Unlock()
	select {
	case c.warmupCh <- ctx:
	default:
	}
	if block {
		<-ctx.Done()
	}
}

func (c *fakeASRClient) StartSession(ctx context.Context) error {
	c.mu.Lock()
	call := c.startCalls
	c.startCalls++
	errFn := c.startErr
	block := c.blockStart
	gate := c.startGate
	c.mu.Unlock()
	if errFn != nil {
		return errFn(call)
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
		return nil
	}
	if block {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func (c *fakeASRClient) FinishSession(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.finishCalls++
	return c.finishText, c.finishErr
}

func (c *fakeASRClient) SendOpusFrame(frameData []byte, frameState int, timestampMS int64) error {
	c.mu.Lock()
	c.sendCalls++
	c.frames = append(c.frames, sentFrame{
		data:  append([]byte(nil), frameData...),
		state: frameState,
		ts:    timestampMS,
	})
	fn := c.sendFn
	c.mu.Unlock()
	if fn != nil {
		if err := fn(frameData, frameState, timestampMS); err != nil {
			return err
		}
	}
	c.mu.Lock()
	c.sendSuccess++
	c.mu.Unlock()
	return nil
}

func (c *fakeASRClient) Reset() {
	c.mu.Lock()
	c.resetCalls++
	c.mu.Unlock()
}

func (c *fakeASRClient) Results() <-chan asr.ASRResult {
	return c.results
}

func (c *fakeASRClient) Close() {
	c.mu.Lock()
	c.closeCalls++
	c.mu.Unlock()
}

func (c *fakeASRClient) closeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeCalls
}

func (c *fakeASRClient) sendSuccessCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sendSuccess
}

func (c *fakeASRClient) stats() (startCalls, finishCalls, resetCalls, warmupCalls, frameCount int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.startCalls, c.finishCalls, c.resetCalls, c.warmupCalls, len(c.frames)
}

func (c *fakeASRClient) sentFrames() []sentFrame {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]sentFrame, len(c.frames))
	copy(out, c.frames)
	return out
}

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	sleeps []time.Duration
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Unix(1000, 0)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) bool {
	c.mu.Lock()
	c.sleeps = append(c.sleeps, d)
	c.mu.Unlock()
	if d <= 0 {
		return ctx.Err() == nil
	}
	select {
	case <-ctx.Done():
		return false
	default:
		return true
	}
}

func (c *fakeClock) sleepDurations() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]time.Duration, len(c.sleeps))
	copy(out, c.sleeps)
	return out
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type recordingDelivery struct {
	mu         sync.Mutex
	foreground delivery.TargetID
	sendResult delivery.InputResult
	sendReason string
	copyErr    error

	lastResults []string
	sendCalls   int
	sendText    string
	sendTarget  delivery.TargetID
	copyCalls   int
	toastCalls  int
}

func (d *recordingDelivery) ops() delivery.Ops {
	return delivery.Ops{
		Foreground: func() delivery.TargetID {
			d.mu.Lock()
			defer d.mu.Unlock()
			return d.foreground
		},
		Send: func(text string, target delivery.TargetID) (delivery.InputResult, string) {
			d.mu.Lock()
			defer d.mu.Unlock()
			d.sendCalls++
			d.sendText = text
			d.sendTarget = target
			return d.sendResult, d.sendReason
		},
		CopyClipboard: func(text string) error {
			d.mu.Lock()
			defer d.mu.Unlock()
			d.copyCalls++
			return d.copyErr
		},
		SetLastResult: func(text string) {
			d.mu.Lock()
			d.lastResults = append(d.lastResults, text)
			d.mu.Unlock()
		},
		ToastAvailable: func() bool { return true },
		HideOverlay:    func() {},
		ShowClipboardToast: func(reason string, anchor delivery.TargetID) bool {
			d.mu.Lock()
			d.toastCalls++
			d.mu.Unlock()
			return true
		},
	}
}

func (d *recordingDelivery) snapshot() (sendCalls int, sendText string, sendTarget delivery.TargetID, copyCalls, toastCalls int, lastResults []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := append([]string(nil), d.lastResults...)
	return d.sendCalls, d.sendText, d.sendTarget, d.copyCalls, d.toastCalls, out
}

func waitCondition(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", desc)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestRuntimePrewarmCallsWarmupWithTimeout(t *testing.T) {
	client := newFakeASRClient()
	opts := baseTestOptions(&fakeUI{})
	opts.Client = client
	rt := mustNewRuntime(t, opts)
	defer closeTestRuntime(t, rt)
	_ = rt.Prewarm()
	select {
	case ctx := <-client.warmupCh:
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Fatal("warmup context has no deadline")
		}
		if remaining := time.Until(deadline); remaining <= 7*time.Second || remaining > 9*time.Second {
			t.Fatalf("warmup deadline remaining = %v, want ~8s", remaining)
		}
	case <-time.After(time.Second):
		t.Fatal("Prewarm did not call Warmup")
	}
}

func TestDictationStartReplayResultFinishDelivery(t *testing.T) {
	const target delivery.TargetID = 77
	client := newFakeASRClient()
	client.finishText = "最终结果"
	ui := &recordingUI{}
	clock := newFakeClock()
	deliv := &recordingDelivery{foreground: target, sendResult: delivery.InputInserted}

	frameBytes := make([]byte, SampleRate/1000*FrameDuration*Channels*2)
	capture := &fakeDictationCapture{fn: func(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
		if sampleRate != SampleRate || channels != Channels || frameDurationMs != FrameDuration {
			t.Errorf("capture args = %d/%d/%d, want %d/%d/%d", sampleRate, channels, frameDurationMs, SampleRate, Channels, FrameDuration)
		}
		if err := onFrame(frameBytes); err != nil {
			return err
		}
		if err := onFrame(frameBytes); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}}
	opts := baseTestOptions(ui)
	opts.Client = client
	opts.NewEncoder = func(sampleRate, channels, frameDurationMs int) (audio.FrameEncoder, error) {
		return &fakeEncoder{frameSize: sampleRate / 1000 * frameDurationMs * channels * 2}, nil
	}
	opts.DictationCapture = capture
	opts.Delivery = &fakeDeliveryPort{execute: func(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error) {
		resp := DeliveryResponse{ID: cmd.ID}
		switch cmd.Kind {
		case DeliveryCommandForeground:
			resp.Foreground = target
		case DeliveryCommandSend:
			resp.InputResult, resp.Reason = deliv.ops().Send(cmd.Text, cmd.Target)
		case DeliveryCommandCopyClipboard:
			return resp, deliv.ops().CopyClipboard(cmd.Text)
		}
		return resp, nil
	}}
	opts.Clock = clock
	// Route UI delivery events into the same recorder while preserving UI order.
	opts.UI = ui
	rt := mustNewRuntime(t, opts)
	rt.ui = ui
	t.Cleanup(func() { closeTestRuntime(t, rt) })
	rt.Prewarm()
	waitCondition(t, "initial warmup", func() bool {
		_, _, _, warmupCalls, _ := client.stats()
		return warmupCalls >= 1
	})

	rt.StartDictation(target)
	show := waitUICall(t, ui, "ShowOverlayAt preparing", func(c uiCall) bool {
		return c.kind == "ShowOverlayAt" && c.status == "正在准备…" && c.text == "请稍候…" && c.level == OverlayPreparing && c.target == target
	})
	_ = show
	waitUICall(t, ui, "UpdateOverlay recording", func(c uiCall) bool {
		return c.kind == "UpdateOverlay" && c.status == "录音中" && c.text == "请开始说话…" && c.level == OverlayRecording
	})
	waitUICall(t, ui, "SetOverlayFinishable true", func(c uiCall) bool {
		return c.kind == "SetOverlayFinishable" && c.finishable
	})

	waitCondition(t, "two replayed frames sent", func() bool {
		_, _, _, _, n := client.stats()
		return n >= 2
	})
	frames := client.sentFrames()
	if frames[0].state != sami.FrameStateFirst || frames[1].state != sami.FrameStateMiddle {
		t.Fatalf("frame states = %v/%v, want First/Middle", frames[0].state, frames[1].state)
	}
	if len(frames[0].data) == 0 || len(frames[1].data) == 0 {
		t.Fatal("sent frames should not be empty")
	}
	if frames[1].ts-frames[0].ts != FrameDuration {
		t.Fatalf("frame ts delta = %d, want %d", frames[1].ts-frames[0].ts, FrameDuration)
	}

	client.results <- asr.ASRResult{Type: asr.RespInterimResult, Text: "你好", Optimized: true}
	waitUICall(t, ui, "SetOverlayText result", func(c uiCall) bool {
		return c.kind == "SetOverlayText" && c.text == "你好"
	})

	rt.StopDictation()
	waitUICall(t, ui, "UpdateOverlay finishing", func(c uiCall) bool {
		return c.kind == "UpdateOverlay" && c.status == "识别中…" && c.text == "你好" && c.level == OverlayWorking
	})
	waitUICall(t, ui, "UpdateOverlay delivered", func(c uiCall) bool {
		return c.kind == "UpdateOverlay" && c.status == "已输入" && c.text == "最终结果" && c.level == OverlaySuccess
	})

	startCalls, finishCalls, resetCalls, warmupCalls, _ := client.stats()
	if startCalls != 1 || finishCalls != 1 {
		t.Fatalf("client start/finish = %d/%d, want 1/1", startCalls, finishCalls)
	}
	if resetCalls < 1 {
		t.Fatalf("client reset calls = %d, want >= 1", resetCalls)
	}
	waitCondition(t, "prewarm after finish", func() bool {
		_, _, _, w, _ := client.stats()
		return w > warmupCalls || w >= 2
	})
	sendCalls, sendText, sendTarget, copyCalls, toastCalls, lastResults := deliv.snapshot()
	if sendCalls != 1 || sendText != "最终结果" || sendTarget != target {
		t.Fatalf("delivery send = calls:%d text:%q target:%d", sendCalls, sendText, sendTarget)
	}
	if copyCalls != 0 || toastCalls != 0 {
		t.Fatalf("delivery copy/toast = %d/%d, want 0/0", copyCalls, toastCalls)
	}
	_ = lastResults
	waitUICall(t, ui, "SetLastResult delivered", func(c uiCall) bool {
		return c.kind == "SetLastResult" && c.text == "最终结果"
	})
	// SetLastResult must precede the final delivery overlay update.
	calls := ui.snapshot()
	lastSetIdx, deliveredIdx := -1, -1
	for i, c := range calls {
		if c.kind == "SetLastResult" && c.text == "最终结果" {
			lastSetIdx = i
		}
		if c.kind == "UpdateOverlay" && c.status == "已输入" && c.text == "最终结果" {
			deliveredIdx = i
		}
	}
	if lastSetIdx < 0 || deliveredIdx < 0 || lastSetIdx > deliveredIdx {
		t.Fatalf("SetLastResult/overlay order invalid: set=%d delivered=%d calls=%v", lastSetIdx, deliveredIdx, calls)
	}
	rt.mu.Lock()
	state := rt.state
	rt.mu.Unlock()
	if state != DictationIdle {
		t.Fatalf("runtime state = %v, want idle", state)
	}
}

func TestDictationRetriesThenFailsStart(t *testing.T) {
	client := newFakeASRClient()
	client.startErr = func(int) error { return errors.New("network down") }
	ui := &recordingUI{}
	clock := newFakeClock()
	capture := &fakeDictationCapture{}
	opts := baseTestOptions(ui)
	opts.Client = client
	opts.NewEncoder = func(sampleRate, channels, frameDurationMs int) (audio.FrameEncoder, error) {
		return &fakeEncoder{}, nil
	}
	opts.DictationCapture = capture
	opts.Clock = clock
	rt := mustNewRuntime(t, opts)
	t.Cleanup(func() { closeTestRuntime(t, rt) })
	rt.StartDictation(42)
	waitUICall(t, ui, "connect failure overlay", func(c uiCall) bool {
		return c.kind == "UpdateOverlay" && c.status == "连接失败" && c.text == "无法连接语音服务，请重试" && c.level == OverlayError
	})
	startCalls, _, _, _, _ := client.stats()
	if startCalls != 4 { // initial + maxAutoRetries (3)
		t.Fatalf("StartSession calls = %d, want 4", startCalls)
	}
	sleeps := clock.sleepDurations()
	wantBackoffs := []time.Duration{200 * time.Millisecond, 500 * time.Millisecond, time.Second}
	if len(sleeps) < len(wantBackoffs) {
		t.Fatalf("sleeps = %v, want at least %v", sleeps, wantBackoffs)
	}
	if sleeps[0] != wantBackoffs[0] || sleeps[1] != wantBackoffs[1] || sleeps[2] != wantBackoffs[2] {
		t.Fatalf("retry backoff order = %v, want %v", sleeps[:3], wantBackoffs)
	}
	retrySleeps := 0
	for _, d := range sleeps {
		if d == 200*time.Millisecond || d == 500*time.Millisecond || d == time.Second {
			retrySleeps++
		}
	}
	if retrySleeps != len(wantBackoffs) {
		t.Fatalf("retry sleep count = %d in %v, want %d", retrySleeps, sleeps, len(wantBackoffs))
	}
	rt.mu.Lock()
	state := rt.state
	rt.mu.Unlock()
	if state != DictationIdle {
		t.Fatalf("runtime state after failure = %v, want idle", state)
	}
}

func TestDictationAndSubtitleMutualExclusion(t *testing.T) {
	t.Run("dictation start blocked while subtitle busy", func(t *testing.T) {
		ui := &recordingUI{}
		rt := mustNewRuntime(t, baseTestOptions(ui))
		defer closeTestRuntime(t, rt)
		rt.subtitle.mu.Lock()
		rt.subtitle.active = true
		rt.subtitle.run = newSubtitleRun(rt)
		rt.subtitle.mu.Unlock()
		rt.StartDictation(9)
		waitUICall(t, ui, "ResetRecording while subtitle busy", func(c uiCall) bool {
			return c.kind == "ResetRecording"
		})
		for _, c := range ui.snapshot() {
			if c.kind == "ShowOverlayAt" {
				t.Fatalf("start should be ignored while subtitle busy, got %+v", c)
			}
		}
		rt.mu.Lock()
		state, sess := rt.state, rt.sess
		rt.mu.Unlock()
		if state != DictationIdle || sess != nil {
			t.Fatalf("dictation state/session changed: %v/%v", state, sess)
		}
	})

	t.Run("subtitle toggle ignored while dictation active", func(t *testing.T) {
		ui := &recordingUI{}
		rt := mustNewRuntime(t, baseTestOptions(ui))
		defer closeTestRuntime(t, rt)
		rt.mu.Lock()
		rt.state = DictationRecording
		rt.sess = &session{}
		rt.mu.Unlock()
		if err := rt.ToggleSubtitle(); !errors.Is(err, ErrBusy) {
			t.Fatalf("ToggleSubtitle while dictation active = %v, want ErrBusy", err)
		}
		if rt.subtitle.isBusy() {
			t.Fatal("subtitle should not start while dictation is active")
		}
		for _, c := range ui.snapshot() {
			if c.kind == "ShowSubtitleOverlay" {
				t.Fatalf("unexpected subtitle overlay while dictation active: %+v", c)
			}
		}
	})
}

func TestFrameHistoryRingBuffer(t *testing.T) {
	h := newFrameHistory()
	if oldest, next := h.bounds(); oldest != 0 || next != 0 {
		t.Fatalf("empty bounds = %d/%d, want 0/0", oldest, next)
	}
	if _, ok := h.get(0); ok {
		t.Fatal("empty history get should fail")
	}
	if evicted := h.add([]byte{1}, 100); evicted {
		t.Fatal("first add should not evict")
	}
	h.add([]byte{2}, 120)
	if oldest, next := h.bounds(); oldest != 0 || next != 2 {
		t.Fatalf("bounds = %d/%d, want 0/2", oldest, next)
	}
	if f, ok := h.get(1); !ok || len(f.data) != 1 || f.data[0] != 2 || f.ts != 120 {
		t.Fatalf("get(1) = %+v/%v", f, ok)
	}
	if _, ok := h.get(2); ok {
		t.Fatal("out of range get should fail")
	}
	for i := 0; i < maxHistoryFrames+5; i++ {
		h.add([]byte{byte(i)}, int64(i))
	}
	oldest, next := h.bounds()
	if next-oldest != maxHistoryFrames {
		t.Fatalf("history length = %d, want %d", next-oldest, maxHistoryFrames)
	}
	if _, ok := h.get(oldest - 1); ok {
		t.Fatal("evicted frame should be unavailable")
	}
	if _, ok := h.get(oldest); !ok {
		t.Fatal("oldest retained frame should be available")
	}
}

func TestPCMLevel(t *testing.T) {
	if got := pcmLevel(nil); got != 0 {
		t.Fatalf("pcmLevel(nil) = %v, want 0", got)
	}
	quiet := make([]byte, 320)
	for i := 0; i < len(quiet); i += 2 {
		quiet[i] = 0x00
		quiet[i+1] = 0x10 // 0x1000 = 1/8 full scale -> rms*4 = 0.5
	}
	if got := pcmLevel(quiet); math.Abs(got-0.5) > 1e-6 {
		t.Fatalf("pcmLevel(quiet) = %v, want 0.5", got)
	}
	loud := []byte{0x00, 0x40} // 0.5 full scale -> clamped to 1
	if got := pcmLevel(loud); got != 1 {
		t.Fatalf("pcmLevel(loud) = %v, want 1", got)
	}
}
