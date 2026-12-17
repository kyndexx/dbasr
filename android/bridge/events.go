//go:build android && cgo

package main

import (
	"encoding/json"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"online_asr_go/internal/core/delivery"
	"online_asr_go/internal/core/engine"
)

// Bounds for the ordered event queue. Display-only events (overlay level/text,
// subtitle text) are capped at eventQueueSoftLimit total entries; critical
// control events may overflow into the reserved headroom up to
// eventQueueHardLimit.
const (
	eventQueueSoftLimit = 1024
	eventQueueHardLimit = 4096
)

type queuedEvent struct {
	payload     string
	displayOnly bool
}

// eventQueue is an ordered, bounded, concurrency-safe FIFO of JSON event
// strings. Engine/UI goroutines push without blocking; the Java poll thread
// blocks in popWait up to its timeout. Closing discards pending events (so
// pollEvent returns null promptly after shutdown) and rejects new pushes.
//
// Backpressure policy:
//   - At the soft limit, display-only events (overlay level/text, subtitle
//     text/full_text) are dropped oldest-first to make room; if every queued
//     event is critical, a new display-only event is discarded.
//   - At the soft limit, critical/control events (init, credentials, delivery
//     commands, overlay show/update/status/finishable/hide/reset, subtitle
//     show/update/status/hide/active, delivery set_last_result/show_toast) drop
//     the oldest display-only event if one exists; otherwise they may use the
//     reserved critical-only headroom up to eventQueueHardLimit.
//   - Only if the hard limit is reached with an all-critical backlog is the
//     oldest critical event evicted (bounded memory guarantee; not reachable
//     under normal poll rates). Relative order of all remaining events is
//     preserved.
type eventQueue struct {
	mu          sync.Mutex
	items       []queuedEvent
	closed      bool
	closedFlag  atomic.Bool
	notify      chan struct{}
	closedCh    chan struct{}
	droppedDisp uint64 // diagnostic counters, guarded by mu
	droppedCrit uint64
}

func newEventQueue() *eventQueue {
	return &eventQueue{
		notify:   make(chan struct{}, 1),
		closedCh: make(chan struct{}),
	}
}

func (q *eventQueue) push(item string, displayOnly bool) bool {
	if q.closedFlag.Load() {
		return false
	}
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return false
	}
	if len(q.items) >= eventQueueSoftLimit {
		if displayOnly {
			if !q.dropOldestDisplayLocked() {
				// Queue is full of critical events; discard this display-only
				// update instead of overflowing.
				q.droppedDisp++
				q.mu.Unlock()
				return false
			}
		} else if !q.dropOldestDisplayLocked() && len(q.items) >= eventQueueHardLimit {
			// Pathological all-critical backlog: keep queue memory bounded by
			// evicting the oldest control event. Normal UI rates never hit this.
			q.removeAtLocked(0)
			q.droppedCrit++
		}
	}
	q.items = append(q.items, queuedEvent{payload: item, displayOnly: displayOnly})
	q.mu.Unlock()
	select {
	case q.notify <- struct{}{}:
	default:
	}
	return true
}

func (q *eventQueue) dropOldestDisplayLocked() bool {
	for i := range q.items {
		if q.items[i].displayOnly {
			q.removeAtLocked(i)
			q.droppedDisp++
			return true
		}
	}
	return false
}

func (q *eventQueue) removeAtLocked(idx int) {
	copy(q.items[idx:], q.items[idx+1:])
	last := len(q.items) - 1
	q.items[last] = queuedEvent{}
	q.items = q.items[:last]
}

func (q *eventQueue) close() {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	q.closed = true
	q.closedFlag.Store(true)
	for i := range q.items {
		q.items[i] = queuedEvent{}
	}
	q.items = nil
	close(q.closedCh)
	q.mu.Unlock()
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

func (q *eventQueue) isOpen() bool {
	q.mu.Lock()
	open := !q.closed
	q.mu.Unlock()
	return open
}

// popWait returns the next queued event, or ok=false on timeout/close. A
// timeout <= 0 performs a non-blocking poll.
func (q *eventQueue) popWait(timeout time.Duration) (string, bool) {
	if timeout <= 0 {
		q.mu.Lock()
		defer q.mu.Unlock()
		if q.closed || len(q.items) == 0 {
			return "", false
		}
		return q.popLocked(), true
	}
	deadline := time.Now().Add(timeout)
	for {
		q.mu.Lock()
		if q.closed {
			q.mu.Unlock()
			return "", false
		}
		if len(q.items) > 0 {
			item := q.popLocked()
			q.mu.Unlock()
			return item, true
		}
		q.mu.Unlock()

		remaining := time.Until(deadline)
		if remaining <= 0 {
			return "", false
		}
		timer := time.NewTimer(remaining)
		select {
		case <-q.notify:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-q.closedCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
		}
	}
}

func (q *eventQueue) popLocked() string {
	item := q.items[0]
	q.items[0] = queuedEvent{}
	if len(q.items) == 1 {
		q.items = nil
	} else {
		q.items = q.items[1:]
	}
	return item.payload
}

// isDisplayOnlyEvent reports whether v is a display-only event that may be
// dropped first under queue backpressure. Control events always return false.
func isDisplayOnlyEvent(v any) bool {
	switch v.(type) {
	case overlayLevelEvent, overlayTextEvent, subtitleTextEvent:
		return true
	default:
		return false
	}
}

// enqueue marshals v to JSON and pushes it onto the event queue. It never
// blocks on Java or on engine locks. Display-only events may be dropped under
// queue backpressure; control events are retained.
func (b *bridge) enqueue(v any) bool {
	if !b.events.isOpen() {
		return false
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return false
	}
	return b.events.push(escapeNonBMPForJNI(string(raw)), isDisplayOnlyEvent(v))
}

const hexDigits = "0123456789abcdef"

// escapeNonBMPForJNI rewrites raw supplementary-plane UTF-8 runes (> U+FFFF)
// inside JSON strings as JSON \uXXXX surrogate escapes. The resulting event is
// pure ASCII (plus BMP UTF-8), which is valid for both standard UTF-8 and JNI
// NewStringUTF (modified UTF-8). encoding/json only emits raw UTF-8 inside JSON
// string literals, never for syntax, so rewriting runes is safe.
func escapeNonBMPForJNI(s string) string {
	needs := false
	for _, r := range s {
		if r > 0xFFFF {
			needs = true
			break
		}
	}
	if !needs {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s) + 24)
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r > 0xFFFF {
			v := r - 0x10000
			hi := 0xD800 + (v >> 10)
			lo := 0xDC00 + (v & 0x3FF)
			writeUnicodeEscape(&sb, hi)
			writeUnicodeEscape(&sb, lo)
		} else {
			sb.WriteString(s[i : i+size])
		}
		i += size
	}
	return sb.String()
}

func writeUnicodeEscape(sb *strings.Builder, v rune) {
	sb.WriteString(`\u`)
	sb.WriteByte(hexDigits[(v>>12)&0xF])
	sb.WriteByte(hexDigits[(v>>8)&0xF])
	sb.WriteByte(hexDigits[(v>>4)&0xF])
	sb.WriteByte(hexDigits[v&0xF])
}

func overlayLevelString(level engine.OverlayLevel) string {
	switch level {
	case engine.OverlayPreparing:
		return "preparing"
	case engine.OverlayRecording:
		return "recording"
	case engine.OverlayWorking:
		return "working"
	case engine.OverlaySuccess:
		return "success"
	case engine.OverlayWarning:
		return "warning"
	case engine.OverlayError:
		return "error"
	default:
		return "preparing"
	}
}

// ---- JSON event payloads (exact field names consumed by the Java app) ----

type initEvent struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

type credentialsEvent struct {
	Type string `json:"type"`
	JSON string `json:"json"`
}

type overlayShowEvent struct {
	Type   string `json:"type"`
	Op     string `json:"op"`
	Status string `json:"status"`
	Text   string `json:"text"`
	Level  string `json:"level"`
	Target uint64 `json:"target"`
}

type overlayUpdateEvent struct {
	Type   string `json:"type"`
	Op     string `json:"op"`
	Status string `json:"status"`
	Text   string `json:"text"`
	Level  string `json:"level"`
}

type overlayStatusEvent struct {
	Type   string `json:"type"`
	Op     string `json:"op"`
	Status string `json:"status"`
	Level  string `json:"level"`
}

type overlayTextEvent struct {
	Type string `json:"type"`
	Op   string `json:"op"`
	Text string `json:"text"`
}

type overlayLevelEvent struct {
	Type  string  `json:"type"`
	Op    string  `json:"op"`
	Value float64 `json:"value"`
}

type overlayFinishableEvent struct {
	Type  string `json:"type"`
	Op    string `json:"op"`
	Value bool   `json:"value"`
}

type overlaySimpleEvent struct {
	Type string `json:"type"`
	Op   string `json:"op"`
}

type subtitleShowEvent struct {
	Type   string `json:"type"`
	Op     string `json:"op"`
	RunID  uint64 `json:"runId"`
	Status string `json:"status"`
	Text   string `json:"text"`
	Level  string `json:"level"`
}

type subtitleUpdateEvent struct {
	Type   string `json:"type"`
	Op     string `json:"op"`
	RunID  uint64 `json:"runId"`
	Status string `json:"status"`
	Text   string `json:"text"`
	Level  string `json:"level"`
}

type subtitleStatusEvent struct {
	Type   string `json:"type"`
	Op     string `json:"op"`
	RunID  uint64 `json:"runId"`
	Status string `json:"status"`
	Level  string `json:"level"`
}

type subtitleTextEvent struct {
	Type  string `json:"type"`
	Op    string `json:"op"`
	RunID uint64 `json:"runId"`
	Text  string `json:"text"`
}

type subtitleActiveEvent struct {
	Type  string `json:"type"`
	Op    string `json:"op"`
	RunID uint64 `json:"runId"`
	Value bool   `json:"value"`
}

type subtitleHideEvent struct {
	Type  string `json:"type"`
	Op    string `json:"op"`
	RunID uint64 `json:"runId"`
}

type deliverySetLastResultEvent struct {
	Type string `json:"type"`
	Op   string `json:"op"`
	Text string `json:"text"`
}

type deliveryToastEvent struct {
	Type   string `json:"type"`
	Op     string `json:"op"`
	Reason string `json:"reason"`
	Anchor uint64 `json:"anchor"`
}

type deliveryForegroundEvent struct {
	Type      string `json:"type"`
	Op        string `json:"op"`
	RequestID uint64 `json:"requestId"`
}

type deliveryTryInsertEvent struct {
	Type      string `json:"type"`
	Op        string `json:"op"`
	RequestID uint64 `json:"requestId"`
	Text      string `json:"text"`
	Target    uint64 `json:"target"`
}

type deliveryCopyEvent struct {
	Type      string `json:"type"`
	Op        string `json:"op"`
	RequestID uint64 `json:"requestId"`
	Text      string `json:"text"`
}

// ---- engine.UI adapter ----

// overlayLevelMinInterval caps overlay audio-level events at ~20/s. A zero
// level is always emitted (final/reset sample) and bypasses throttling.
const overlayLevelMinInterval = 50 * time.Millisecond

type bridgeUI struct {
	b *bridge

	levelMu        sync.Mutex
	lastLevelEmit  int64 // UnixNano of the last emitted level event
	lastLevelValue float64
	hasLevel       bool
}

var _ engine.UI = (*bridgeUI)(nil)

func (u *bridgeUI) ShowOverlayAt(status, text string, level engine.OverlayLevel, target delivery.TargetID) {
	u.b.enqueue(overlayShowEvent{
		Type:   "overlay",
		Op:     "show",
		Status: status,
		Text:   text,
		Level:  overlayLevelString(level),
		Target: uint64(target),
	})
}

func (u *bridgeUI) UpdateOverlay(status, text string, level engine.OverlayLevel) {
	u.b.enqueue(overlayUpdateEvent{
		Type:   "overlay",
		Op:     "update",
		Status: status,
		Text:   text,
		Level:  overlayLevelString(level),
	})
}

func (u *bridgeUI) SetOverlayStatus(status string, level engine.OverlayLevel) {
	u.b.enqueue(overlayStatusEvent{
		Type:   "overlay",
		Op:     "status",
		Status: status,
		Level:  overlayLevelString(level),
	})
}

func (u *bridgeUI) SetOverlayText(text string) {
	u.b.enqueue(overlayTextEvent{Type: "overlay", Op: "text", Text: text})
}

func (u *bridgeUI) SetOverlayAudioLevel(level float64) {
	if math.IsNaN(level) || math.IsInf(level, 0) {
		level = 0
	}
	now := time.Now().UnixNano()
	u.levelMu.Lock()
	if level == 0 {
		if u.hasLevel && u.lastLevelValue == 0 {
			// Already emitted a zero level (e.g. silence); avoid 50 Hz flood.
			u.levelMu.Unlock()
			return
		}
		// Zero transitions (final/reset levels) always pass through.
		u.lastLevelEmit = now
		u.lastLevelValue = 0
		u.hasLevel = true
		u.levelMu.Unlock()
		u.b.enqueue(overlayLevelEvent{Type: "overlay", Op: "level", Value: 0})
		return
	}
	if last := u.lastLevelEmit; last != 0 && now-last < int64(overlayLevelMinInterval) {
		u.levelMu.Unlock()
		return
	}
	u.lastLevelEmit = now
	u.lastLevelValue = level
	u.hasLevel = true
	u.levelMu.Unlock()
	u.b.enqueue(overlayLevelEvent{Type: "overlay", Op: "level", Value: level})
}

func (u *bridgeUI) SetOverlayFinishable(finishable bool) {
	u.b.enqueue(overlayFinishableEvent{Type: "overlay", Op: "finishable", Value: finishable})
}

func (u *bridgeUI) HideOverlay() {
	u.b.enqueue(overlaySimpleEvent{Type: "overlay", Op: "hide"})
}

func (u *bridgeUI) ResetRecording() {
	u.b.enqueue(overlaySimpleEvent{Type: "overlay", Op: "reset"})
}

func (u *bridgeUI) ShowSubtitleOverlay(status, text string, level engine.OverlayLevel) {
	u.b.enqueue(subtitleShowEvent{
		Type:   "subtitle",
		Op:     "show",
		RunID:  u.b.currentSubtitleRunID(),
		Status: status,
		Text:   text,
		Level:  overlayLevelString(level),
	})
}

func (u *bridgeUI) UpdateSubtitleOverlay(status, text string, level engine.OverlayLevel) {
	u.b.enqueue(subtitleUpdateEvent{
		Type:   "subtitle",
		Op:     "update",
		RunID:  u.b.currentSubtitleRunID(),
		Status: status,
		Text:   text,
		Level:  overlayLevelString(level),
	})
}

func (u *bridgeUI) SetSubtitleStatus(status string, level engine.OverlayLevel) {
	u.b.enqueue(subtitleStatusEvent{
		Type:   "subtitle",
		Op:     "status",
		RunID:  u.b.currentSubtitleRunID(),
		Status: status,
		Level:  overlayLevelString(level),
	})
}

func (u *bridgeUI) SetSubtitleText(text string) {
	u.b.enqueue(subtitleTextEvent{
		Type:  "subtitle",
		Op:    "text",
		RunID: u.b.currentSubtitleRunID(),
		Text:  text,
	})
}

func (u *bridgeUI) SetSubtitleFullText(text string) {
	// Intentionally a no-op: the Android MVP does not render full transcripts,
	// and serializing the growing full text on every refresh floods the queue.
	_ = text
}

func (u *bridgeUI) HideSubtitleOverlay() {
	u.b.enqueue(subtitleHideEvent{
		Type:  "subtitle",
		Op:    "hide",
		RunID: u.b.currentSubtitleRunID(),
	})
}

func (u *bridgeUI) SetSubtitleActive(active bool) {
	u.b.enqueue(subtitleActiveEvent{
		Type:  "subtitle",
		Op:    "active",
		RunID: u.b.currentSubtitleRunID(),
		Value: active,
	})
}

func (u *bridgeUI) SetLastResult(text string) {
	u.b.enqueue(deliverySetLastResultEvent{Type: "delivery", Op: "set_last_result", Text: text})
}

func (u *bridgeUI) ToastAvailable() bool {
	return u.b.events.isOpen()
}

func (u *bridgeUI) ShowClipboardToast(reason string, anchor delivery.TargetID) bool {
	return u.b.enqueue(deliveryToastEvent{
		Type:   "delivery",
		Op:     "show_toast",
		Reason: reason,
		Anchor: uint64(anchor),
	})
}
