// Package engine contains platform-neutral orchestration for dictation and
// live subtitle sessions. Platform shells (Windows tray, Android JNI bridge)
// implement the ports below and inject concrete audio capture, Opus encoder,
// UI/event sink, and delivery command execution.
package engine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"online_asr_go/asr"
	"online_asr_go/internal/core/audio"
	"online_asr_go/internal/core/config"
	"online_asr_go/internal/core/delivery"
	"online_asr_go/internal/core/subtitle"
)

// Pipeline PCM frame contract: 16 kHz mono signed 16-bit little-endian PCM in
// 20 ms frames (320 samples / 640 bytes). Capture ports must invoke onFrame
// with exactly FrameBytes bytes per call; adapters for other input formats
// must convert with audio.FrameConverter before calling the port callback.
const (
	SampleRate    = audio.TargetSampleRate
	Channels      = audio.TargetChannels
	FrameDuration = audio.TargetFrameDurationMs
	FrameBytes    = audio.TargetFrameBytes
)

// DefaultDeliveryTimeout bounds each asynchronous delivery command when
// Options.DeliveryTimeout is zero or negative.
const DefaultDeliveryTimeout = 10 * time.Second

var (
	// ErrClosed is returned when an operation cannot start because Runtime.Close
	// has begun or completed.
	ErrClosed = errors.New("engine: runtime closed")
	// ErrBusy is returned when a start/toggle request conflicts with an active
	// or cleaning-up session.
	ErrBusy = errors.New("engine: busy")
	// ErrInvalidOptions wraps required-port validation failures from NewRuntime.
	ErrInvalidOptions = errors.New("engine: invalid options")
)

// OverlayLevel is the platform-neutral UI tone passed to UI callbacks. Values
// mirror the Windows tray.OverlayLevel ordering; platform adapters must map
// them explicitly.
type OverlayLevel int

const (
	OverlayPreparing OverlayLevel = iota
	OverlayRecording
	OverlayWorking
	OverlaySuccess
	OverlayWarning
	OverlayError
)

// UI is the engine's UI/event sink. Engine calls are synchronous Go calls in a
// defined order, but implementations must be non-blocking, concurrency-safe,
// and must not invoke Java synchronously (Android enqueues events for polling;
// Windows forwards to thread-safe tray.App methods). HideOverlay is the single
// ordered overlay-hide route for dictation/subtitle cleanup and clipboard-toast
// fallback; delivery commands never hide the overlay. Target IDs are opaque
// delivery.TargetID numeric tokens (0 = no target), never raw Java pointers.
type UI interface {
	ShowOverlayAt(status, text string, level OverlayLevel, target delivery.TargetID)
	UpdateOverlay(status, text string, level OverlayLevel)
	SetOverlayStatus(status string, level OverlayLevel)
	SetOverlayText(text string)
	SetOverlayAudioLevel(level float64)
	SetOverlayFinishable(finishable bool)
	HideOverlay()
	ResetRecording()

	ShowSubtitleOverlay(status, text string, level OverlayLevel)
	UpdateSubtitleOverlay(status, text string, level OverlayLevel)
	SetSubtitleStatus(status string, level OverlayLevel)
	SetSubtitleText(text string)
	SetSubtitleFullText(text string)
	HideSubtitleOverlay()
	SetSubtitleActive(active bool)

	// Dictation delivery UI events (ordered after input/clipboard commands):
	// SetLastResult runs first for every non-empty result; ToastAvailable and
	// ShowClipboardToast report toast capability/queue acceptance (cached/enqueue
	// state, never a blocking Java query).
	SetLastResult(text string)
	ToastAvailable() bool
	ShowClipboardToast(reason string, anchor delivery.TargetID) bool
}

// ASRClient is the subset of asr.Client used by the orchestration engines.
// *asr.Client satisfies this interface directly.
//
// Ownership: Options.Client must be created and configured by the platform
// bridge only after device registration/credential retrieval has succeeded
// (DeviceID/InstallID/Token configured; engine never reads credentials or
// triggers registration). Runtime takes ownership of Client and invokes
// Close() exactly once during Runtime.Close; Close must be idempotent and must
// release underlying connections/goroutines.
type ASRClient interface {
	Warmup(ctx context.Context)
	StartSession(ctx context.Context) error
	FinishSession(ctx context.Context) (string, error)
	SendOpusFrame(frameData []byte, frameState int, timestampMS int64) error
	Reset()
	Results() <-chan asr.ASRResult
	Close()
}

// EncoderFactory creates a PCM frame encoder for the pipeline format. Windows
// returns *opus.OpusEncoder; Android returns an NDK/libopus-backed encoder.
// Every Encode call receives exactly FrameBytes of 16 kHz mono s16le PCM.
type EncoderFactory func(sampleRate, channels, frameDurationMs int) (audio.FrameEncoder, error)

// DictationCapturePort records microphone PCM for dictation sessions. The
// callback onFrame must be invoked with exactly FrameBytes bytes (16 kHz mono
// s16le 20 ms) per call; converters should use audio.FrameConverter for other
// capture formats. Invalid lengths are skipped and logged by the engine.
type DictationCapturePort interface {
	CaptureRecord(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error
}

// AudioProcessInfo describes a root audio process target (mirrors the Windows
// mic.AudioProcessInfo fields; portable for other adapters).
type AudioProcessInfo struct {
	RootPID   uint32
	ExePath   string
	Name      string
	Active    bool
	State     int32
	StartTime uint64
}

// ErrTargetProcessExited signals that a process captured by
// SubtitleCapturePort has exited; engines translate this into a seamless
// system-audio fallback without marking capture failed.
var ErrTargetProcessExited = errors.New("engine: target process exited")

// SubtitleCapturePort provides subtitle audio capture sources and process
// lookup/watcher helpers. All capture callbacks (onFrame) must receive exactly
// FrameBytes bytes (16 kHz mono s16le 20 ms) per call; use audio.FrameConverter
// for arbitrary platform chunk formats. Windows wraps the mic package and
// translates mic.ErrTargetProcessExited to ErrTargetProcessExited.
type SubtitleCapturePort interface {
	// CaptureSystem captures system playback audio; onFrame receives 640-byte
	// 16 kHz mono s16le 20 ms frames.
	CaptureSystem(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error
	// CaptureDevice captures the selected input device; onFrame receives
	// 640-byte 16 kHz mono s16le 20 ms frames.
	CaptureDevice(ctx context.Context, sampleRate, channels, frameDurationMs int, deviceID uint32, onFrame func([]byte) error) error
	// CaptureProcess captures the process tree rooted at rootPID; onFrame
	// receives 640-byte 16 kHz mono s16le 20 ms frames. It returns
	// ErrTargetProcessExited (directly or wrapped) if the process exits.
	CaptureProcess(ctx context.Context, rootPID uint32, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error
	ResolveAudioProcess(path string, hintPID uint32, hintStartTime uint64) (AudioProcessInfo, bool, error)
	WaitProcessExit(ctx context.Context, rootPID uint32) error
	IsProcessLoopbackSupported() bool
}

// DeliveryCommandKind identifies one platform input-delivery action.
type DeliveryCommandKind int

const (
	// DeliveryCommandForeground asks for the current foreground target token.
	DeliveryCommandForeground DeliveryCommandKind = iota
	// DeliveryCommandSend asks to insert Text into Target. The adapter must
	// validate at execution time that Target is still focused/editable (focus
	// validation hook) and return explicit delivery.InputInserted or
	// delivery.InputNotInserted+reason on mismatch/failure. Unknown/zero/invalid
	// InputResult values are treated as failed insertion with InputFailPaste.
	DeliveryCommandSend
	// DeliveryCommandCopyClipboard asks to write Text to the clipboard; nil
	// Execute error means copied, non-nil error means copy failure.
	DeliveryCommandCopyClipboard
)

// DeliveryCommand is a monotonic-ID command from Runtime to DeliveryPort.
// ID starts at 1 and strictly increases per Runtime; the adapter must echo it
// in DeliveryResponse.ID and must respect ctx cancellation/deadlines.
type DeliveryCommand struct {
	ID     uint64
	Kind   DeliveryCommandKind
	Text   string
	Target delivery.TargetID
}

// DeliveryResponse is the completion for one DeliveryCommand.
type DeliveryResponse struct {
	ID         uint64
	Foreground delivery.TargetID
	// InputResult is the Send outcome; only explicit delivery.InputInserted
	// counts as success. InputResultUnknown (zero), missing, or invalid values
	// are treated as InputNotInserted with InputFailPaste clipboard fallback.
	InputResult delivery.InputResult
	Reason      string
}

// DeliveryPort executes delivery commands. Implementations must not invoke
// Java/UI callbacks and must respect ctx cancellation (Runtime.Close cancels
// all in-flight commands; per-command timeouts are DeadlineExceeded).
//
// Android polling bridge contract: the Go adapter enqueues each
// DeliveryCommand for Java polling (exposing a non-blocking poll JNI command),
// blocks Execute on the matching completion channel, and Java calls a sync
// JNI completion with the same ID/fields; ctx cancellation removes/completes
// the pending request with ctx.Err(). Windows executes synchronously using
// tray.GetForegroundWindow/SendTextToTarget/CopyToClipboard and returns
// ID=cmd.ID. Protocol errors (nil error with mismatched ID) and non-cancel
// timeouts are handled by Runtime fallbacks: foreground=0, send treated as
// InputNotInserted/InputFailPaste (including unknown/zero/invalid InputResult),
// copy failure treated as clipboard error.
type DeliveryPort interface {
	Execute(ctx context.Context, cmd DeliveryCommand) (DeliveryResponse, error)
}

// Clock abstracts time for deterministic orchestration tests. The production
// default uses the real wall clock.
type Clock interface {
	Now() time.Time
	// Sleep waits for d or returns false when ctx is done first. A non-positive
	// duration returns ctx.Err() == nil immediately.
	Sleep(ctx context.Context, d time.Duration) bool
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }
func (realClock) Sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// Options configures a Runtime. Required fields are validated by
// Options.Validate/NewRuntime; nil required ports return an error instead of
// panicking later. No registry/environment/file I/O happens inside the engine;
// configuration, credentials, and platform actions are injected by the caller.
type Options struct {
	// Client is the shared ASR session connection manager. Runtime takes
	// ownership and closes it on Runtime.Close. Credentials/device registration
	// are the caller/bridge's responsibility and must be completed before
	// creating/configuring Client (engine never reads credential storage).
	Client ASRClient
	// UI receives session UI/event sink calls; must be non-blocking and safe
	// for concurrent calls.
	UI UI

	// NewEncoder creates the PCM frame encoder (Windows: *opus.OpusEncoder;
	// Android: NDK/libopus implementation). Receives the 640-byte frame contract.
	NewEncoder EncoderFactory
	// DictationCapture records 640-byte 16 kHz mono s16le 20 ms PCM frames.
	DictationCapture DictationCapturePort

	// SubtitleCapture provides system/device/process audio sources with the same
	// 640-byte frame contract.
	SubtitleCapture SubtitleCapturePort

	// Delivery executes asynchronous delivery commands (Window sync or Android
	// command/response polling). Required.
	Delivery DeliveryPort
	// DeliveryTimeout bounds each delivery command; <=0 uses DefaultDeliveryTimeout.
	DeliveryTimeout time.Duration

	// LoadSubtitleConfig loads subtitle display/translation settings once per
	// run. It must be a non-blocking in-memory cache read (no Java/registry/disk
	// I/O in engine goroutines); bridge updates caches via sync JNI/configure.
	LoadSubtitleConfig func() (config.SubtitleConfig, error)
	// LoadSubtitleAudioConfig loads subtitle audio source settings once per
	// capture loop; same non-blocking cache contract as LoadSubtitleConfig.
	LoadSubtitleAudioConfig func() (config.SubtitleAudioConfig, error)
	// NewTranslateClient lazily creates the translation client only when enabled.
	NewTranslateClient func() subtitle.TranslatorClient

	// Clock defaults to the real wall clock; tests may inject a fake clock.
	Clock Clock
}

// Validate checks required options and returns an error wrapping
// ErrInvalidOptions when a required port is missing.
func (o Options) Validate() error {
	if o.UI == nil {
		return fmt.Errorf("%w: UI is required", ErrInvalidOptions)
	}
	if o.Client == nil {
		return fmt.Errorf("%w: ASR client is required (register/configure credentials before creating runtime)", ErrInvalidOptions)
	}
	if o.NewEncoder == nil {
		return fmt.Errorf("%w: encoder factory is required", ErrInvalidOptions)
	}
	if o.DictationCapture == nil {
		return fmt.Errorf("%w: dictation capture port is required", ErrInvalidOptions)
	}
	if o.SubtitleCapture == nil {
		return fmt.Errorf("%w: subtitle capture port is required", ErrInvalidOptions)
	}
	if o.Delivery == nil {
		return fmt.Errorf("%w: delivery port is required", ErrInvalidOptions)
	}
	return nil
}
