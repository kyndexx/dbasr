package engine

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"online_asr_go/internal/core/config"
	"online_asr_go/internal/core/delivery"
	"online_asr_go/internal/core/subtitle"
	"online_asr_go/translate"
)

// Runtime coordinates dictation and live-subtitle sessions for one app
// instance. Its exported methods are safe to call from UI threads while
// session goroutines run. Close must be called to release the owned ASR client
// and all background goroutines.
type Runtime struct {
	client ASRClient
	ui     UI

	newEncoder       EncoderFactory
	dictationCapture DictationCapturePort
	subtitleCapture  SubtitleCapturePort

	delivery        DeliveryPort
	deliveryTimeout time.Duration
	deliverySeq     atomic.Uint64

	loadSubtitleConfig      func() (config.SubtitleConfig, error)
	loadSubtitleAudioConfig func() (config.SubtitleAudioConfig, error)
	newTranslateClient      func() subtitle.TranslatorClient

	clock Clock

	lifeCtx    context.Context
	lifeCancel context.CancelFunc
	wg         sync.WaitGroup
	closeOnce  sync.Once
	closeDone  chan struct{}

	mu       sync.Mutex
	closed   bool
	state    DictationState
	sess     *session
	target   delivery.TargetID
	lastText string
	gen      uint64

	subtitle subtitleManager
}

// NewRuntime validates options and builds a Runtime. Nil config loaders default
// to core/config defaults; nil translation factory defaults to
// translate.NewClient (called lazily only when subtitle auto-translation is
// enabled); nil Clock defaults to the real wall clock. Runtime takes ownership
// of Options.Client.
func NewRuntime(opts Options) (*Runtime, error) {
	if err := opts.Validate(); err != nil {
		return nil, err
	}
	if opts.Clock == nil {
		opts.Clock = realClock{}
	}
	if opts.NewTranslateClient == nil {
		opts.NewTranslateClient = func() subtitle.TranslatorClient {
			return translate.NewClient()
		}
	}
	if opts.LoadSubtitleConfig == nil {
		opts.LoadSubtitleConfig = func() (config.SubtitleConfig, error) {
			return config.DefaultSubtitleConfig(), nil
		}
	}
	if opts.LoadSubtitleAudioConfig == nil {
		opts.LoadSubtitleAudioConfig = func() (config.SubtitleAudioConfig, error) {
			return config.DefaultSubtitleAudioConfig(), nil
		}
	}
	if opts.DeliveryTimeout <= 0 {
		opts.DeliveryTimeout = DefaultDeliveryTimeout
	}
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	return &Runtime{
		client:                  opts.Client,
		ui:                      opts.UI,
		newEncoder:              opts.NewEncoder,
		dictationCapture:        opts.DictationCapture,
		subtitleCapture:         opts.SubtitleCapture,
		delivery:                opts.Delivery,
		deliveryTimeout:         opts.DeliveryTimeout,
		loadSubtitleConfig:      opts.LoadSubtitleConfig,
		loadSubtitleAudioConfig: opts.LoadSubtitleAudioConfig,
		newTranslateClient:      opts.NewTranslateClient,
		clock:                   opts.Clock,
		lifeCtx:                 lifeCtx,
		lifeCancel:              lifeCancel,
		closeDone:               make(chan struct{}),
	}, nil
}

func (r *Runtime) now() time.Time {
	return r.clock.Now()
}

func (r *Runtime) sleepCtx(ctx context.Context, d time.Duration) bool {
	return r.clock.Sleep(ctx, d)
}

func (r *Runtime) isClosed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

// Closed reports whether Close has begun.
func (r *Runtime) Closed() bool {
	return r.isClosed()
}

// DictationState returns the current dictation state.
func (r *Runtime) DictationState() DictationState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state
}

// startTracked runs fn in a new goroutine tracked by Runtime.Close's wait
// group, unless the runtime is already closed. Add happens under r.mu so Close
// cannot begin wg.Wait before the count is registered.
func (r *Runtime) startTracked(fn func()) bool {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return false
	}
	r.wg.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.wg.Done()
		fn()
	}()
	return true
}

// Prewarm starts a background ASR connection warmup with an 8s timeout.
// Returns ErrClosed if Close has begun.
func (r *Runtime) Prewarm() error {
	if !r.startTracked(func() {
		ctx, cancel := context.WithTimeout(r.lifeCtx, 8*time.Second)
		defer cancel()
		r.client.Warmup(ctx)
	}) {
		return ErrClosed
	}
	return nil
}

// Close stops accepting new sessions, cancels dictation/subtitle/prewarm/hide
// timers, waits for all owned goroutines and captures, then closes the owned
// ASRClient. It is idempotent and safe to call repeatedly or from a UI thread;
// no Runtime goroutine/UI/client calls remain after Close returns nil. If ctx
// expires first, Close returns ctx.Err() while cleanup continues in the
// background; call Close again with a fresh context to await completion.
func (r *Runtime) Close(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		if r.sess != nil {
			r.sess.suppressDelivery.Store(true)
			if r.sess.deliveryCancel != nil {
				r.sess.deliveryCancel()
			}
			r.sess.abort()
			if r.state != DictationIdle {
				r.state = DictationCanceling
			}
		}
		r.mu.Unlock()

		r.lifeCancel()
		r.subtitle.abortAll()
		go func() {
			r.wg.Wait()
			r.client.Close()
			close(r.closeDone)
		}()
	})
	select {
	case <-r.closeDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func overlayLevelFromDelivery(level delivery.OverlayLevel) OverlayLevel {
	switch level {
	case delivery.OverlaySuccess:
		return OverlaySuccess
	case delivery.OverlayWarning:
		return OverlayWarning
	case delivery.OverlayError:
		return OverlayError
	default:
		return OverlayPreparing
	}
}
