//go:build android && cgo

// Command doubaoime (android/bridge) builds libdoubaoime.so as a Go c-shared
// JNI bridge for the Android app. Every Go file in this package is tagged
// `android && cgo` so desktop tests/builds skip the directory; the root module
// is shared (no separate go.mod). libopus is linked statically via the build
// script's CGO_CFLAGS/CGO_LDFLAGS (include dir and per-ABI -L path); only
// system library names (-lopus -lm -llog) are declared here.
package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"online_asr_go/asr"
	"online_asr_go/device"
	"online_asr_go/internal/core/audio"
	"online_asr_go/internal/core/config"
	"online_asr_go/internal/core/delivery"
	"online_asr_go/internal/core/engine"
	"online_asr_go/internal/core/subtitle"
	"online_asr_go/translate"
)

// maxFeedChunkBytes bounds one JNI feedAudio copy (typical Java chunks are
// 20 ms, <= ~2 KB). Larger calls are ignored safely before allocation/copy.
const maxFeedChunkBytes = 1 << 20

type bridge struct {
	mu     sync.RWMutex
	events *eventQueue
	ui     *bridgeUI

	filesDir          string
	subtitleTranslate bool
	subtitleSource    string
	cfgCreds          *device.DeviceCredentials
	credsEpoch        uint64

	delivery *deliveryPort

	rt               *engine.Runtime
	bootstrapRunning bool
	bootstrapGen     uint64

	// subtitleRunSeq is the monotonic current subtitle run ID (0 before any
	// run). It is allocated before starting a new run and read atomically by
	// every subtitle UI callback so late events from an older run keep its ID.
	subtitleRunSeq atomic.Uint64

	dictPipe *audioPipe
	subPipe  *audioPipe

	closed       bool
	opMu         sync.Mutex
	shutdownOnce sync.Once
	shutdownDone chan struct{}
}

func newBridge() *bridge {
	b := &bridge{
		events:         newEventQueue(),
		subtitleSource: config.AudioSourceSystem,
		shutdownDone:   make(chan struct{}),
	}
	b.ui = &bridgeUI{b: b}
	b.delivery = newDeliveryPort(b)
	return b
}

var globalBridge = newBridge()

func init() {
	// Upstream asr/client logs WebSocket URLs containing device_id/install_id.
	// The Android bridge has no debug log file: discard all Go log output so
	// identifiers, tokens, and credentials are never written to logcat/stderr.
	log.SetOutput(io.Discard)
}

// ---- JNI exported C ABI (called only by jni.c) ----

//export GoBridgeInit
func GoBridgeInit(filesDir *C.char, configJSON *C.char) C.int {
	if configJSON == nil {
		return 0
	}
	dir := ""
	if filesDir != nil {
		dir = C.GoString(filesDir)
	}
	cfg := C.GoString(configJSON)
	if globalBridge.Init(dir, cfg) {
		return 1
	}
	return 0
}

//export GoBridgePollEvent
func GoBridgePollEvent(timeoutMs C.int) *C.char {
	ms := int64(timeoutMs)
	if ms < 0 {
		ms = 0
	}
	ev, ok := globalBridge.events.popWait(time.Duration(ms) * time.Millisecond)
	if !ok {
		return nil
	}
	return C.CString(ev)
}

//export GoBridgeFreeCString
func GoBridgeFreeCString(p *C.char) {
	if p != nil {
		C.free(unsafe.Pointer(p))
	}
}

//export GoBridgeConfigure
func GoBridgeConfigure(configJSON *C.char) {
	if configJSON == nil {
		return
	}
	globalBridge.Configure(C.GoString(configJSON))
}

//export GoBridgeEnsureCredentials
func GoBridgeEnsureCredentials() {
	globalBridge.EnsureCredentials()
}

//export GoBridgeStartDictation
func GoBridgeStartDictation(targetToken C.longlong) {
	token := int64(targetToken)
	if token < 0 {
		token = 0
	}
	globalBridge.StartDictation(uint64(token))
}

//export GoBridgeStopDictation
func GoBridgeStopDictation() {
	globalBridge.StopDictation()
}

//export GoBridgeCancelDictation
func GoBridgeCancelDictation() {
	globalBridge.CancelDictation()
}

//export GoBridgeToggleSubtitle
func GoBridgeToggleSubtitle() C.longlong {
	return C.longlong(int64(globalBridge.ToggleSubtitle()))
}

//export GoBridgeStopSubtitle
func GoBridgeStopSubtitle() {
	globalBridge.StopSubtitle()
}

//export GoBridgeFeedAudio
func GoBridgeFeedAudio(kind C.int, sampleRate C.int, channels C.int, encoding C.int, data *C.char, length C.int) {
	if data == nil || length <= 0 {
		return
	}
	n := int(length)
	if n > maxFeedChunkBytes {
		return
	}
	copied := C.GoBytes(unsafe.Pointer(data), length)
	globalBridge.FeedAudio(int(kind), int(sampleRate), int(channels), int(encoding), copied)
}

//export GoBridgeDeliveryForegroundResult
func GoBridgeDeliveryForegroundResult(requestID C.longlong, foregroundToken C.longlong) {
	id := int64(requestID)
	if id <= 0 {
		return
	}
	token := int64(foregroundToken)
	if token < 0 {
		token = 0
	}
	globalBridge.DeliveryForegroundResult(uint64(id), uint64(token))
}

//export GoBridgeDeliveryInsertResult
func GoBridgeDeliveryInsertResult(requestID C.longlong, inserted C.int, reason *C.char) {
	id := int64(requestID)
	if id <= 0 {
		return
	}
	r := ""
	if reason != nil {
		r = C.GoString(reason)
	}
	globalBridge.DeliveryInsertResult(uint64(id), inserted != 0, r)
}

//export GoBridgeDeliveryCopyResult
func GoBridgeDeliveryCopyResult(requestID C.longlong, copied C.int) {
	id := int64(requestID)
	if id <= 0 {
		return
	}
	globalBridge.DeliveryCopyResult(uint64(id), copied != 0)
}

//export GoBridgeDeliveryToastResult
func GoBridgeDeliveryToastResult(requestID C.longlong, shown C.int) {
	id := int64(requestID)
	if id <= 0 {
		return
	}
	globalBridge.DeliveryToastResult(uint64(id), shown != 0)
}

//export GoBridgeShutdown
func GoBridgeShutdown() {
	globalBridge.Shutdown()
}

// ---- configuration parsing / cache ----

type parsedBridgeConfig struct {
	CredentialsSet     bool
	Credentials        *device.DeviceCredentials
	TranslateSet       bool
	TranslateToChinese bool
	SourceSet          bool
	Source             string
}

func parseBridgeConfig(raw string) (parsedBridgeConfig, error) {
	var out parsedBridgeConfig
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed[0] != '{' {
		return out, fmt.Errorf("android bridge: config is not a JSON object")
	}
	var top struct {
		Credentials   json.RawMessage `json:"credentials"`
		Subtitle      json.RawMessage `json:"subtitle"`
		SubtitleAudio json.RawMessage `json:"subtitle_audio"`
	}
	if err := json.Unmarshal([]byte(trimmed), &top); err != nil {
		return out, fmt.Errorf("android bridge: parse config: %w", err)
	}

	if len(top.Credentials) > 0 {
		out.CredentialsSet = true
		credRaw := bytes.TrimSpace(top.Credentials)
		if !bytes.Equal(credRaw, []byte("null")) {
			var creds device.DeviceCredentials
			if err := json.Unmarshal(credRaw, &creds); err != nil {
				return out, fmt.Errorf("android bridge: parse credentials: %w", err)
			}
			if creds.DeviceID != "" {
				out.Credentials = normalizeCredentials(&creds)
			}
		}
	}

	if len(top.Subtitle) > 0 {
		subRaw := bytes.TrimSpace(top.Subtitle)
		if !bytes.Equal(subRaw, []byte("null")) {
			var sub struct {
				TranslateToChinese *bool `json:"translate_to_chinese"`
			}
			if err := json.Unmarshal(subRaw, &sub); err != nil {
				return out, fmt.Errorf("android bridge: parse subtitle config: %w", err)
			}
			if sub.TranslateToChinese != nil {
				out.TranslateSet = true
				out.TranslateToChinese = *sub.TranslateToChinese
			}
		}
	}

	if len(top.SubtitleAudio) > 0 {
		audioRaw := bytes.TrimSpace(top.SubtitleAudio)
		if !bytes.Equal(audioRaw, []byte("null")) {
			var acfg struct {
				Source *string `json:"source"`
			}
			if err := json.Unmarshal(audioRaw, &acfg); err != nil {
				return out, fmt.Errorf("android bridge: parse subtitle audio config: %w", err)
			}
			if acfg.Source != nil {
				out.SourceSet = true
				out.Source = normalizeSubtitleSource(*acfg.Source)
			}
		}
	}
	return out, nil
}

func normalizeCredentials(c *device.DeviceCredentials) *device.DeviceCredentials {
	if c == nil {
		return nil
	}
	cp := *c
	if cp.Token != device.ASRAppKey {
		cp.Token = device.ASRAppKey
	}
	return &cp
}

func normalizeSubtitleSource(source string) string {
	if strings.TrimSpace(source) == config.AudioSourceMic {
		return config.AudioSourceMic
	}
	return config.AudioSourceSystem
}

func (b *bridge) applySubtitleLocked(p parsedBridgeConfig, resetMissing bool) {
	if p.TranslateSet {
		b.subtitleTranslate = p.TranslateToChinese
	} else if resetMissing {
		b.subtitleTranslate = false
	}
	if p.SourceSet {
		b.subtitleSource = p.Source
	} else if resetMissing {
		b.subtitleSource = config.AudioSourceSystem
	}
}

// ---- lifecycle commands ----

func (b *bridge) Init(filesDir, configJSON string) bool {
	parsed, err := parseBridgeConfig(configJSON)
	if err != nil {
		return false
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return false
	}
	if filesDir != "" {
		b.filesDir = filesDir
	}
	b.applySubtitleLocked(parsed, true)
	b.cfgCreds = parsed.Credentials
	if parsed.Credentials != nil {
		b.credsEpoch++
	}

	if b.rt != nil {
		b.mu.Unlock()
		b.enqueue(initEvent{Type: "init", Status: "ready", Message: ""})
		return true
	}
	msg := "正在初始化…"
	if b.cfgCreds == nil {
		msg = "正在注册设备…"
	}
	// Enqueue while holding mu so "registering" always precedes worker events.
	b.enqueue(initEvent{Type: "init", Status: "registering", Message: msg})
	b.triggerBootstrapLocked()
	b.mu.Unlock()
	return true
}

func (b *bridge) Configure(configJSON string) {
	parsed, err := parseBridgeConfig(configJSON)
	if err != nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.applySubtitleLocked(parsed, false)
	if parsed.CredentialsSet {
		b.cfgCreds = parsed.Credentials
		if parsed.Credentials != nil {
			b.credsEpoch++
		}
	}
}

func (b *bridge) EnsureCredentials() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	if b.rt != nil {
		b.mu.Unlock()
		b.enqueue(initEvent{Type: "init", Status: "ready", Message: ""})
		return
	}
	msg := "正在注册设备…"
	if b.cfgCreds != nil && b.cfgCreds.DeviceID != "" {
		msg = "正在初始化…"
	}
	b.enqueue(initEvent{Type: "init", Status: "registering", Message: msg})
	b.triggerBootstrapLocked()
	b.mu.Unlock()
}

func (b *bridge) triggerBootstrapLocked() {
	if b.closed || b.rt != nil || b.bootstrapRunning {
		return
	}
	b.bootstrapRunning = true
	b.bootstrapGen++
	gen := b.bootstrapGen
	go b.bootstrapLoop(gen)
}

// finishBootstrapLocked clears the running flag only when gen is still the
// active worker, so a stale worker exiting after a retry started a new worker
// cannot clear the new worker's flag.
func (b *bridge) finishBootstrapLocked(gen uint64) {
	if b.bootstrapGen == gen {
		b.bootstrapRunning = false
	}
}

func buildASRConfig(creds *device.DeviceCredentials) *asr.Config {
	cfg := asr.DefaultConfig()
	if creds != nil {
		cfg.DeviceID = creds.DeviceID
		cfg.InstallID = creds.InstallID
		cfg.Token = creds.Token
	}
	if cfg.Token == "" {
		cfg.Token = device.ASRAppKey
	}
	cfg.AppName = "com.miui.notes"
	cfg.DeviceBrand = "xiaomi"
	cfg.DeviceModel = "Redmi Note 7"
	cfg.OSVersion = "9"
	return cfg
}

func (b *bridge) newRuntimeLocked(client *asr.Client) (*engine.Runtime, error) {
	return engine.NewRuntime(engine.Options{
		Client: client,
		UI:     b.ui,
		NewEncoder: func(sampleRate, channels, frameDurationMs int) (audio.FrameEncoder, error) {
			return newAndroidOpusEncoder(sampleRate, channels, frameDurationMs)
		},
		DictationCapture:        androidDictationCapture{b: b},
		SubtitleCapture:         androidSubtitleCapture{b: b},
		Delivery:                b.delivery,
		LoadSubtitleConfig:      b.loadSubtitleConfig,
		LoadSubtitleAudioConfig: b.loadSubtitleAudioConfig,
		NewTranslateClient: func() subtitle.TranslatorClient {
			return translate.NewClient()
		},
	})
}

func (b *bridge) bootstrapLoop(gen uint64) {
	defer func() {
		b.mu.Lock()
		b.finishBootstrapLocked(gen)
		b.mu.Unlock()
	}()

	for {
		b.mu.Lock()
		if b.closed || b.rt != nil {
			b.mu.Unlock()
			return
		}
		creds := b.cfgCreds
		if creds != nil && creds.DeviceID == "" {
			creds = nil
		}
		epoch := b.credsEpoch
		b.mu.Unlock()

		var fresh *device.DeviceCredentials
		if creds == nil {
			c := device.NewCredentials()
			err := c.Register()
			if err == nil {
				err = c.GetToken()
			}
			if err != nil {
				b.mu.Lock()
				if b.closed {
					b.mu.Unlock()
					return
				}
				superseded := b.cfgCreds != nil && b.credsEpoch != epoch
				if !superseded {
					// Clear before publishing the terminal error so a retry
					// triggered by the error event can start a fresh worker.
					b.finishBootstrapLocked(gen)
				}
				b.mu.Unlock()
				if superseded {
					continue
				}
				b.enqueue(initEvent{
					Type:    "init",
					Status:  "error",
					Message: "设备注册失败，请检查网络后重试",
				})
				return
			}
			b.mu.Lock()
			if b.closed {
				b.mu.Unlock()
				return
			}
			if b.cfgCreds != nil && b.credsEpoch != epoch {
				// Config delivered usable credentials while registering.
				b.mu.Unlock()
				continue
			}
			b.cfgCreds = c
			fresh = c
			b.mu.Unlock()

			// Never log credentials or the token; hand the raw JSON to Java.
			if payload, merr := json.Marshal(c); merr == nil {
				b.enqueue(credentialsEvent{Type: "credentials", JSON: string(payload)})
			}
		}

		b.mu.Lock()
		if b.closed || b.rt != nil {
			b.mu.Unlock()
			return
		}
		chosen := b.cfgCreds
		if chosen == nil || chosen.DeviceID == "" {
			chosen = fresh
		}
		if chosen == nil || chosen.DeviceID == "" {
			chosen = creds
		}
		if chosen == nil || chosen.DeviceID == "" {
			b.mu.Unlock()
			continue
		}
		client := asr.NewClient(buildASRConfig(chosen))
		rt, err := b.newRuntimeLocked(client)
		if err != nil {
			b.finishBootstrapLocked(gen)
			b.mu.Unlock()
			client.Close()
			b.enqueue(initEvent{Type: "init", Status: "error", Message: "初始化失败"})
			return
		}
		b.rt = rt
		b.mu.Unlock()

		b.enqueue(initEvent{Type: "init", Status: "ready", Message: ""})
		_ = rt.Prewarm()
		return
	}
}

// ---- session commands ----

func (b *bridge) emitDictationStartFailure() {
	// reset lets Java stop its local AudioRecord capture and clear session
	// state; hide removes any stale dictation panel.
	b.enqueue(overlaySimpleEvent{Type: "overlay", Op: "reset"})
	b.enqueue(overlaySimpleEvent{Type: "overlay", Op: "hide"})
}

func (b *bridge) currentSubtitleRunID() uint64 {
	return b.subtitleRunSeq.Load()
}

func (b *bridge) nextSubtitleRunID() uint64 {
	return b.subtitleRunSeq.Add(1)
}

func (b *bridge) emitSubtitleStartFailure() {
	id := b.currentSubtitleRunID()
	b.enqueue(subtitleHideEvent{Type: "subtitle", Op: "hide", RunID: id})
	b.enqueue(subtitleActiveEvent{Type: "subtitle", Op: "active", Value: false, RunID: id})
}

func (b *bridge) StartDictation(targetToken uint64) {
	b.opMu.Lock()
	defer b.opMu.Unlock()

	b.mu.RLock()
	rt := b.rt
	closed := b.closed
	b.mu.RUnlock()
	if rt == nil || closed {
		b.closePipe(audioKindDictation)
		b.emitDictationStartFailure()
		return
	}

	// Avoid replacing the active session's pipe when engine reports busy; the
	// engine still gets the call so its ResetRecording busy behavior runs.
	if rt.DictationState() != engine.DictationIdle || rt.SubtitleBusy() {
		_ = rt.StartDictation(delivery.TargetID(targetToken))
		b.emitDictationStartFailure()
		return
	}

	fresh := newAudioPipe(audioKindDictation)
	if old := b.installPipe(audioKindDictation, fresh); old != nil {
		old.close()
	}
	if err := rt.StartDictation(delivery.TargetID(targetToken)); err != nil {
		b.closePipeIfCurrent(audioKindDictation, fresh)
		b.emitDictationStartFailure()
		return
	}
}

func (b *bridge) StopDictation() {
	b.opMu.Lock()
	defer b.opMu.Unlock()

	b.mu.RLock()
	rt := b.rt
	closed := b.closed
	b.mu.RUnlock()
	if rt != nil && !closed {
		_ = rt.StopDictation()
	}
	// Close after StopDictation cancelled the capture context so the capture
	// port observes context.Canceled rather than a capture failure.
	b.closePipe(audioKindDictation)
}

func (b *bridge) CancelDictation() {
	b.opMu.Lock()
	defer b.opMu.Unlock()

	b.mu.RLock()
	rt := b.rt
	closed := b.closed
	b.mu.RUnlock()
	if rt != nil && !closed {
		_ = rt.CancelDictation()
	}
	b.closePipe(audioKindDictation)
}

// ToggleSubtitle returns the new monotonic subtitle run ID (>0) when a fresh
// subtitle run is started, or 0 when the runtime is unavailable, subtitles are
// already active/busy (stop/abort path), or the engine rejects the start.
// Stop/abort paths do not allocate a new run ID: late events from the old run
// keep the old ID so Java can filter them.
func (b *bridge) ToggleSubtitle() uint64 {
	b.opMu.Lock()
	defer b.opMu.Unlock()

	b.mu.RLock()
	rt := b.rt
	closed := b.closed
	b.mu.RUnlock()
	if rt == nil || closed {
		b.closePipe(audioKindSubtitle)
		b.emitSubtitleStartFailure()
		return 0
	}

	// Active or cleaning-up subtitles: ToggleSubtitle either stops the active
	// run or aborts cleanup; both cancel capture synchronously. No new run ID
	// is allocated; events keep the old run ID.
	if rt.SubtitleActive() || rt.SubtitleBusy() {
		err := rt.ToggleSubtitle()
		b.closePipe(audioKindSubtitle)
		if err != nil {
			b.emitSubtitleStartFailure()
		}
		return 0
	}

	// Allocate/publish the new run ID before ToggleSubtitle so every event
	// emitted synchronously from the new run is tagged with this ID.
	id := b.nextSubtitleRunID()
	fresh := newAudioPipe(audioKindSubtitle)
	if old := b.installPipe(audioKindSubtitle, fresh); old != nil {
		old.close()
	}
	if err := rt.ToggleSubtitle(); err != nil {
		b.closePipeIfCurrent(audioKindSubtitle, fresh)
		b.emitSubtitleStartFailure()
		return 0
	}
	return id
}

func (b *bridge) StopSubtitle() {
	b.opMu.Lock()
	defer b.opMu.Unlock()

	b.mu.RLock()
	rt := b.rt
	closed := b.closed
	b.mu.RUnlock()
	if rt != nil && !closed {
		_ = rt.StopSubtitle()
	}
	b.closePipe(audioKindSubtitle)
}

func (b *bridge) Shutdown() {
	b.shutdownOnce.Do(func() {
		defer close(b.shutdownDone)

		b.opMu.Lock()
		defer b.opMu.Unlock()

		b.mu.Lock()
		b.closed = true
		rt := b.rt
		b.rt = nil
		b.cfgCreds = nil
		b.mu.Unlock()

		// pollEvent returns null immediately once shutdown begins.
		b.events.close()

		if rt != nil {
			// Runtime.Close cancels sessions/contexts synchronously, which
			// unblocks any pending DeliveryPort.Execute waits before waiting on
			// goroutines, then closes the owned ASR client.
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = rt.Close(ctx)
			cancel()
		}
		b.delivery.CloseAll()

		dict := b.takePipe(audioKindDictation)
		sub := b.takePipe(audioKindSubtitle)
		if dict != nil {
			dict.close()
		}
		if sub != nil {
			sub.close()
		}
	})
	<-b.shutdownDone
}

// ---- delivery completion (called from JNI on Java threads) ----

func (b *bridge) DeliveryForegroundResult(id uint64, token uint64) {
	b.delivery.completeForeground(id, delivery.TargetID(token))
}

func (b *bridge) DeliveryInsertResult(id uint64, inserted bool, reason string) {
	b.delivery.completeInsert(id, inserted, reason)
}

func (b *bridge) DeliveryCopyResult(id uint64, copied bool) {
	b.delivery.completeCopy(id, copied)
}

func (b *bridge) DeliveryToastResult(id uint64, shown bool) {
	b.delivery.completeToast(id, shown)
}

func main() {}
