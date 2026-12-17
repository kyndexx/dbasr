//go:build android && cgo

package main

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"online_asr_go/internal/core/delivery"
	"online_asr_go/internal/core/engine"
)

// deliveryKindToast is a sentinel kind for deliveryToastResult completion.
// The engine UI.ShowClipboardToast contract is synchronous acceptance only
// (the bridge enqueues show_toast with requestId 0), so no pending requests of
// this kind are normally created; completing an unknown/mismatched id is a
// safe no-op.
const deliveryKindToast engine.DeliveryCommandKind = -1

var errClipboardCopyFailed = errors.New("android bridge: clipboard copy failed")

type deliveryResult struct {
	id          uint64
	foreground  delivery.TargetID
	inputResult delivery.InputResult
	reason      string
	copied      bool
	shown       bool
	err         error
}

type deliveryPending struct {
	id   uint64
	kind engine.DeliveryCommandKind
	ch   chan deliveryResult
}

// deliveryPort implements engine.DeliveryPort over the polling bridge: it
// enqueues a delivery event for Java, then waits for Java to call one of the
// delivery*Result JNI methods with the matching request id. All state is
// guarded by mu; completion methods never block.
type deliveryPort struct {
	b *bridge

	mu      sync.Mutex
	pending map[uint64]*deliveryPending
	closed  bool
}

var _ engine.DeliveryPort = (*deliveryPort)(nil)

func newDeliveryPort(b *bridge) *deliveryPort {
	return &deliveryPort{
		b:       b,
		pending: make(map[uint64]*deliveryPending),
	}
}

func (d *deliveryPort) Execute(ctx context.Context, cmd engine.DeliveryCommand) (engine.DeliveryResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return engine.DeliveryResponse{}, err
	}

	var event any
	switch cmd.Kind {
	case engine.DeliveryCommandForeground:
		event = deliveryForegroundEvent{
			Type:      "delivery",
			Op:        "foreground",
			RequestID: cmd.ID,
		}
	case engine.DeliveryCommandSend:
		event = deliveryTryInsertEvent{
			Type:      "delivery",
			Op:        "try_insert",
			RequestID: cmd.ID,
			Text:      cmd.Text,
			Target:    uint64(cmd.Target),
		}
	case engine.DeliveryCommandCopyClipboard:
		event = deliveryCopyEvent{
			Type:      "delivery",
			Op:        "copy",
			RequestID: cmd.ID,
			Text:      cmd.Text,
		}
	default:
		return engine.DeliveryResponse{}, fmt.Errorf("android bridge: unknown delivery command kind %d", cmd.Kind)
	}

	p := &deliveryPending{
		id:   cmd.ID,
		kind: cmd.Kind,
		ch:   make(chan deliveryResult, 1),
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return engine.DeliveryResponse{}, err
		}
		return engine.DeliveryResponse{}, engine.ErrClosed
	}
	if _, exists := d.pending[cmd.ID]; exists {
		d.mu.Unlock()
		return engine.DeliveryResponse{}, fmt.Errorf("android bridge: duplicate delivery request id %d", cmd.ID)
	}
	d.pending[cmd.ID] = p
	d.mu.Unlock()
	defer d.remove(cmd.ID, p)

	if !d.b.enqueue(event) {
		if err := ctx.Err(); err != nil {
			return engine.DeliveryResponse{}, err
		}
		return engine.DeliveryResponse{}, engine.ErrClosed
	}

	select {
	case res := <-p.ch:
		if res.err != nil {
			return engine.DeliveryResponse{}, res.err
		}
		switch cmd.Kind {
		case engine.DeliveryCommandForeground:
			return engine.DeliveryResponse{ID: cmd.ID, Foreground: res.foreground}, nil
		case engine.DeliveryCommandSend:
			return engine.DeliveryResponse{ID: cmd.ID, InputResult: res.inputResult, Reason: res.reason}, nil
		case engine.DeliveryCommandCopyClipboard:
			if !res.copied {
				return engine.DeliveryResponse{}, errClipboardCopyFailed
			}
			return engine.DeliveryResponse{ID: cmd.ID}, nil
		default:
			return engine.DeliveryResponse{}, fmt.Errorf("android bridge: unknown delivery command kind %d", cmd.Kind)
		}
	case <-ctx.Done():
		d.remove(cmd.ID, p)
		return engine.DeliveryResponse{}, ctx.Err()
	}
}

func (d *deliveryPort) remove(id uint64, p *deliveryPending) {
	d.mu.Lock()
	if cur := d.pending[id]; cur == p {
		delete(d.pending, id)
	}
	d.mu.Unlock()
}

func (d *deliveryPort) complete(id uint64, kind engine.DeliveryCommandKind, fill func(*deliveryResult)) {
	if d == nil || id == 0 {
		return
	}
	d.mu.Lock()
	p := d.pending[id]
	if p == nil || p.kind != kind {
		d.mu.Unlock()
		return
	}
	delete(d.pending, id)
	d.mu.Unlock()

	res := deliveryResult{id: id}
	if fill != nil {
		fill(&res)
	}
	select {
	case p.ch <- res:
	default:
	}
}

func (d *deliveryPort) completeForeground(id uint64, token delivery.TargetID) {
	d.complete(id, engine.DeliveryCommandForeground, func(r *deliveryResult) {
		r.foreground = token
	})
}

func (d *deliveryPort) completeInsert(id uint64, inserted bool, reason string) {
	d.complete(id, engine.DeliveryCommandSend, func(r *deliveryResult) {
		if inserted {
			r.inputResult = delivery.InputInserted
			r.reason = ""
			return
		}
		r.inputResult = delivery.InputNotInserted
		r.reason = reason
	})
}

func (d *deliveryPort) completeCopy(id uint64, copied bool) {
	d.complete(id, engine.DeliveryCommandCopyClipboard, func(r *deliveryResult) {
		r.copied = copied
	})
}

func (d *deliveryPort) completeToast(id uint64, shown bool) {
	d.complete(id, deliveryKindToast, func(r *deliveryResult) {
		r.shown = shown
	})
}

// CloseAll marks the delivery port closed, fails every pending command so
// waiting engine goroutines unblock, and ignores future completions.
func (d *deliveryPort) CloseAll() {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.closed = true
	pending := d.pending
	d.pending = make(map[uint64]*deliveryPending)
	d.mu.Unlock()

	for _, p := range pending {
		select {
		case p.ch <- deliveryResult{id: p.id, err: engine.ErrClosed}:
		default:
		}
	}
}
