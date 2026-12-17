package engine

import (
	"sync"
)

const maxHistoryFrames = 1500 // 30 秒 @ 20ms，重连时用于补发

type audioFrame struct {
	data []byte
	ts   int64
}

// frameHistory 是当前会话的有界 Opus 帧环形缓冲。
type frameHistory struct {
	mu      sync.Mutex
	buf     []audioFrame
	head    int
	nextSeq int64
	notify  chan struct{}
}

func newFrameHistory() *frameHistory {
	return &frameHistory{notify: make(chan struct{}, 1)}
}

func (h *frameHistory) add(data []byte, ts int64) (evicted bool) {
	h.mu.Lock()
	f := audioFrame{data: data, ts: ts}
	if len(h.buf) < maxHistoryFrames {
		h.buf = append(h.buf, f)
	} else {
		h.buf[h.head] = f
		h.head = (h.head + 1) % maxHistoryFrames
		evicted = true
	}
	h.nextSeq++
	h.mu.Unlock()
	select {
	case h.notify <- struct{}{}:
	default:
	}
	return evicted
}

func (h *frameHistory) bounds() (oldest, next int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.nextSeq - int64(len(h.buf)), h.nextSeq
}

func (h *frameHistory) next() int64 {
	_, n := h.bounds()
	return n
}

func (h *frameHistory) oldest() int64 {
	o, _ := h.bounds()
	return o
}

func (h *frameHistory) get(seq int64) (audioFrame, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	oldest := h.nextSeq - int64(len(h.buf))
	if len(h.buf) == 0 || seq < oldest || seq >= h.nextSeq {
		return audioFrame{}, false
	}
	idx := int(seq - oldest)
	return h.buf[(h.head+idx)%len(h.buf)], true
}
