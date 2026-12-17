//go:build android && cgo

package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"online_asr_go/internal/core/audio"
	"online_asr_go/internal/core/config"
	"online_asr_go/internal/core/engine"
)

const (
	// Audio kinds match PcmCapture.KIND_* in the Java app.
	audioKindDictation = 0
	audioKindSubtitle  = 1

	// PCM16 matches PcmCapture.ENCODING_PCM16 / AudioFormat.ENCODING_PCM_16BIT.
	pcmEncoding16 = 2

	// audioPipeCapacity bounds each per-session pipe. At 20 ms Java chunks
	// this absorbs ~2.5 s of audio while the engine starts its capture loop.
	// When full, feedAudio drops the oldest queued chunk to keep latency low.
	audioPipeCapacity = 128
)

var (
	errAudioPipeClosed  = errors.New("android bridge: audio pipe closed")
	errNoAudioPipe      = errors.New("android bridge: audio capture not prepared")
	errProcessUnsupport = errors.New("android bridge: process loopback unsupported")
)

type audioChunk struct {
	data       []byte // owned copy produced by JNI GoBytes; never reused
	sampleRate int
	channels   int
	encoding   int
}

// audioPipe is a bounded, single-consumer, multi-producer chunk queue for one
// dictation or subtitle session. A fresh pipe is created on each session start
// so audio from an old session can never leak into a new one. The chunk channel
// is intentionally never closed (producers only send while closed is false), so
// a racing feedAudio can never panic on a closed channel.
type audioPipe struct {
	kind      int
	ch        chan audioChunk
	done      chan struct{}
	closeOnce sync.Once
	closed    atomic.Bool
	dropped   atomic.Uint64
}

func newAudioPipe(kind int) *audioPipe {
	return &audioPipe{
		kind: kind,
		ch:   make(chan audioChunk, audioPipeCapacity),
		done: make(chan struct{}),
	}
}

func (p *audioPipe) close() {
	if p == nil {
		return
	}
	p.closed.Store(true)
	p.closeOnce.Do(func() { close(p.done) })
}

// push enqueues a chunk without blocking. If the queue is full, the oldest
// queued chunk is discarded (and counted in dropped) before retrying once.
func (p *audioPipe) push(chunk audioChunk) bool {
	if p == nil || p.closed.Load() {
		return false
	}
	select {
	case p.ch <- chunk:
		return true
	default:
	}
	select {
	case <-p.ch:
		p.dropped.Add(1)
	default:
	}
	select {
	case p.ch <- chunk:
		return true
	default:
		p.dropped.Add(1)
		return false
	}
}

func (p *audioPipe) receive(ctx context.Context) (audioChunk, error) {
	if err := ctx.Err(); err != nil {
		return audioChunk{}, err
	}
	if p.closed.Load() {
		if err := ctx.Err(); err != nil {
			return audioChunk{}, err
		}
		return audioChunk{}, errAudioPipeClosed
	}
	select {
	case <-ctx.Done():
		return audioChunk{}, ctx.Err()
	case <-p.done:
		if err := ctx.Err(); err != nil {
			return audioChunk{}, err
		}
		return audioChunk{}, errAudioPipeClosed
	case chunk := <-p.ch:
		if err := ctx.Err(); err != nil {
			return audioChunk{}, err
		}
		if p.closed.Load() {
			if err := ctx.Err(); err != nil {
				return audioChunk{}, err
			}
			return audioChunk{}, errAudioPipeClosed
		}
		return chunk, nil
	}
}

// ---- bridge pipe management ----

func (b *bridge) installPipe(kind int, p *audioPipe) *audioPipe {
	b.mu.Lock()
	var old *audioPipe
	switch kind {
	case audioKindDictation:
		old = b.dictPipe
		b.dictPipe = p
	case audioKindSubtitle:
		old = b.subPipe
		b.subPipe = p
	}
	b.mu.Unlock()
	return old
}

func (b *bridge) currentPipe(kind int) *audioPipe {
	b.mu.RLock()
	var p *audioPipe
	switch kind {
	case audioKindDictation:
		p = b.dictPipe
	case audioKindSubtitle:
		p = b.subPipe
	}
	b.mu.RUnlock()
	return p
}

func (b *bridge) takePipe(kind int) *audioPipe {
	b.mu.Lock()
	var p *audioPipe
	switch kind {
	case audioKindDictation:
		p = b.dictPipe
		b.dictPipe = nil
	case audioKindSubtitle:
		p = b.subPipe
		b.subPipe = nil
	}
	b.mu.Unlock()
	return p
}

func (b *bridge) closePipe(kind int) {
	if p := b.takePipe(kind); p != nil {
		p.close()
	}
}

func (b *bridge) closePipeIfCurrent(kind int, p *audioPipe) {
	if p == nil {
		return
	}
	b.mu.Lock()
	switch kind {
	case audioKindDictation:
		if b.dictPipe == p {
			b.dictPipe = nil
		}
	case audioKindSubtitle:
		if b.subPipe == p {
			b.subPipe = nil
		}
	}
	b.mu.Unlock()
	p.close()
}

// ---- JNI feed path ----

// FeedAudio validates a copied Java PCM chunk and pushes it to the active
// session pipe for kind (0 dictation, 1 subtitle). Invalid formats, inactive
// pipes, and full queues never block or panic.
func (b *bridge) FeedAudio(kind, sampleRate, channels, encoding int, data []byte) {
	if len(data) == 0 || encoding != pcmEncoding16 {
		return
	}
	if sampleRate < 8000 || sampleRate > 192000 {
		return
	}
	if channels < 1 || channels > 2 {
		return
	}
	p := b.currentPipe(kind)
	if p == nil {
		return
	}
	p.push(audioChunk{
		data:       data,
		sampleRate: sampleRate,
		channels:   channels,
		encoding:   encoding,
	})
}

// ---- capture ports ----

func (b *bridge) captureFromPipe(ctx context.Context, kind int, onFrame func([]byte) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if onFrame == nil {
		return errors.New("android bridge: nil frame callback")
	}
	p := b.currentPipe(kind)
	if p == nil {
		return errNoAudioPipe
	}

	var conv *audio.FrameConverter
	convRate, convChannels := 0, 0
	for {
		chunk, err := p.receive(ctx)
		if err != nil {
			return err
		}
		if chunk.encoding != pcmEncoding16 || chunk.sampleRate <= 0 || chunk.channels < 1 {
			continue
		}
		if conv == nil || chunk.sampleRate != convRate || chunk.channels != convChannels {
			// Fresh stream start or input format change: reset converter so
			// partial samples/resampler state from the previous rate/channel
			// layout never bleed into the new layout.
			next, cerr := audio.NewFrameConverter(audio.PCM16MixFormat(chunk.sampleRate, chunk.channels))
			if cerr != nil {
				continue
			}
			conv = next
			convRate = chunk.sampleRate
			convChannels = chunk.channels
		}
		frames, ferr := conv.Feed(chunk.data)
		if ferr != nil {
			conv.Reset()
			continue
		}
		for _, frame := range frames {
			if err := ctx.Err(); err != nil {
				return err
			}
			if p.closed.Load() {
				if err := ctx.Err(); err != nil {
					return err
				}
				return errAudioPipeClosed
			}
			if len(frame) != engine.FrameBytes {
				continue
			}
			if err := onFrame(frame); err != nil {
				return err
			}
		}
	}
}

type androidDictationCapture struct {
	b *bridge
}

var _ engine.DictationCapturePort = androidDictationCapture{}

func (c androidDictationCapture) CaptureRecord(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
	return c.b.captureFromPipe(ctx, audioKindDictation, onFrame)
}

type androidSubtitleCapture struct {
	b *bridge
}

var _ engine.SubtitleCapturePort = androidSubtitleCapture{}

func (c androidSubtitleCapture) CaptureSystem(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
	return c.b.captureFromPipe(ctx, audioKindSubtitle, onFrame)
}

func (c androidSubtitleCapture) CaptureDevice(ctx context.Context, sampleRate, channels, frameDurationMs int, deviceID uint32, onFrame func([]byte) error) error {
	// Android has a single bridge-managed subtitle capture pipe fed by Java;
	// deviceID (always config.DefaultInputDeviceID) is not used.
	_ = deviceID
	return c.b.captureFromPipe(ctx, audioKindSubtitle, onFrame)
}

func (c androidSubtitleCapture) CaptureProcess(ctx context.Context, rootPID uint32, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
	_ = ctx
	_ = rootPID
	_ = sampleRate
	_ = channels
	_ = frameDurationMs
	_ = onFrame
	return errProcessUnsupport
}

func (c androidSubtitleCapture) ResolveAudioProcess(path string, hintPID uint32, hintStartTime uint64) (engine.AudioProcessInfo, bool, error) {
	_ = path
	_ = hintPID
	_ = hintStartTime
	return engine.AudioProcessInfo{}, false, nil
}

func (c androidSubtitleCapture) WaitProcessExit(ctx context.Context, rootPID uint32) error {
	_ = ctx
	_ = rootPID
	return errProcessUnsupport
}

func (c androidSubtitleCapture) IsProcessLoopbackSupported() bool {
	return false
}

// ---- subtitle config loaders (pure in-memory cache reads) ----

func (b *bridge) loadSubtitleConfig() (config.SubtitleConfig, error) {
	b.mu.RLock()
	translate := b.subtitleTranslate
	b.mu.RUnlock()
	cfg := config.DefaultSubtitleConfig()
	cfg.TranslateToChinese = translate
	// Lines stays at config.SubtitleDefaultLines (4).
	return cfg, nil
}

func (b *bridge) loadSubtitleAudioConfig() (config.SubtitleAudioConfig, error) {
	b.mu.RLock()
	source := b.subtitleSource
	b.mu.RUnlock()
	if source != config.AudioSourceMic {
		source = config.AudioSourceSystem
	}
	return config.SubtitleAudioConfig{
		Source:   source,
		DeviceID: config.DefaultInputDeviceID,
	}, nil
}
