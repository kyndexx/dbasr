package engine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"online_asr_go/asr"
	"online_asr_go/internal/core/audio"
	"online_asr_go/internal/core/delivery"
	"online_asr_go/sami"
)

const (
	maxAutoRetries      = 3
	replayFrameInterval = 5 * time.Millisecond
)

type session struct {
	ctx    context.Context
	cancel context.CancelFunc

	captureCtx    context.Context
	captureCancel context.CancelFunc
	captureDone   chan struct{}

	deliveryCtx      context.Context
	deliveryCancel   context.CancelFunc
	suppressDelivery atomic.Bool

	hist *frameHistory

	finishCh   chan struct{}
	finishOnce sync.Once

	startedAt time.Time
	stopAt    atomic.Int64

	dropped       atomic.Uint64
	captureFailed atomic.Bool
}

func (s *session) abort() {
	if s.cancel != nil {
		s.cancel()
	}
	if s.captureCancel != nil {
		s.captureCancel()
	}
	if s.deliveryCancel != nil {
		s.deliveryCancel()
	}
}

func (s *session) requestFinish() {
	s.finishOnce.Do(func() { close(s.finishCh) })
}

func (s *session) finishRequested() bool {
	select {
	case <-s.finishCh:
		return true
	default:
		return false
	}
}

func (s *session) captureFinished() bool {
	select {
	case <-s.captureDone:
		return true
	default:
		return false
	}
}

func (s *session) stopTime(now time.Time) time.Time {
	if ns := s.stopAt.Load(); ns != 0 {
		return time.Unix(0, ns)
	}
	return now
}

// DictationState is the observable dictation lifecycle state.
type DictationState int

const (
	DictationIdle DictationState = iota
	DictationStarting
	DictationRecording
	DictationCanceling
	DictationFinishing
)

// StartDictation begins a dictation session for the given opaque target
// (Windows HWND wrapped as delivery.TargetID; Android numeric bridge token).
// If dictation or live subtitles are active it preserves the busy UI reset
// behavior and returns ErrBusy. Returns ErrClosed after Close begins.
func (r *Runtime) StartDictation(target delivery.TargetID) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrClosed
	}
	if r.state != DictationIdle || r.subtitle.isBusy() {
		r.mu.Unlock()
		r.ui.ResetRecording()
		return ErrBusy
	}
	ctx, cancel := context.WithCancel(r.lifeCtx)
	captureCtx, captureCancel := context.WithCancel(r.lifeCtx)
	deliveryCtx, deliveryCancel := context.WithCancel(r.lifeCtx)
	s := &session{
		ctx:            ctx,
		cancel:         cancel,
		captureCtx:     captureCtx,
		captureCancel:  captureCancel,
		captureDone:    make(chan struct{}),
		deliveryCtx:    deliveryCtx,
		deliveryCancel: deliveryCancel,
		hist:           newFrameHistory(),
		finishCh:       make(chan struct{}),
		startedAt:      r.now(),
	}
	r.state = DictationStarting
	r.sess = s
	r.target = target
	r.lastText = ""
	r.gen++
	gen := r.gen
	r.wg.Add(1)
	// 热键按下立即显示悬浮窗，随后采集与建连并行
	r.ui.ShowOverlayAt("正在准备…", "请稍候…", OverlayPreparing, target)
	r.mu.Unlock()
	log.Printf("[START] targetId=%d gen=%d", target, gen)
	go func() {
		defer r.wg.Done()
		r.startSession(s)
	}()
	return nil
}

// StopDictation requests stop of the active dictation session. Startup is
// canceled; recording transitions to finishing and drains captured frames
// before FinishSession. Idempotent in finishing/idle states.
func (r *Runtime) StopDictation() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrClosed
	}
	switch r.state {
	case DictationStarting:
		r.state = DictationCanceling
		if r.sess != nil {
			r.sess.abort()
		}
		r.mu.Unlock()
		log.Printf("[STOP] canceling startup")
	case DictationRecording:
		r.state = DictationFinishing
		s := r.sess
		text := r.lastText
		if text == "" {
			text = "正在处理语音…"
		}
		r.ui.UpdateOverlay("识别中…", text, OverlayWorking)
		if s != nil {
			s.stopAt.Store(r.now().UnixNano())
			s.captureCancel()
			s.requestFinish()
		}
		r.mu.Unlock()
		r.ui.SetOverlayAudioLevel(0)
		log.Printf("[STOP] Ending ASR...")
	default:
		r.mu.Unlock()
	}
	return nil
}

// CancelDictation immediately cancels any active/starting/finishing dictation
// session without final result delivery. Returns ErrClosed if Close has begun.
func (r *Runtime) CancelDictation() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrClosed
	}
	s := r.sess
	if s == nil {
		r.mu.Unlock()
		return nil
	}
	s.suppressDelivery.Store(true)
	if s.deliveryCancel != nil {
		s.deliveryCancel()
	}
	if r.state == DictationStarting || r.state == DictationRecording || r.state == DictationFinishing {
		r.state = DictationCanceling
	}
	s.abort()
	r.mu.Unlock()
	return nil
}

func (r *Runtime) startSession(s *session) {
	enc, err := r.newEncoder(SampleRate, Channels, FrameDuration)
	if err != nil {
		s.abort()
		close(s.captureDone)
		r.failStart(s, "初始化失败", "音频编码不可用", false, err)
		return
	}
	if s.captureCtx.Err() != nil {
		enc.Close()
		close(s.captureDone)
		r.failStart(s, "已取消", "", true, nil)
		return
	}

	// 先启动采集，把建连/重连期间的语音缓存下来，避免吞掉开头
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.captureLoop(s, enc)
	}()
	r.runSession(s)
}

func (r *Runtime) captureLoop(s *session, enc audio.FrameEncoder) {
	defer func() {
		enc.Close()
		close(s.captureDone)
		r.ui.SetOverlayAudioLevel(0)
	}()

	startMs := r.now().UnixMilli()
	var frameIdx int64
	var level float64
	err := r.dictationCapture.CaptureRecord(s.captureCtx, SampleRate, Channels, FrameDuration, func(pcm []byte) error {
		select {
		case <-s.captureCtx.Done():
			return context.Canceled
		default:
		}
		if len(pcm) != FrameBytes {
			log.Printf("[MIC] invalid frame bytes=%d want=%d", len(pcm), FrameBytes)
			return nil
		}
		raw := pcmLevel(pcm)
		if raw > level {
			level = level*0.35 + raw*0.65
		} else {
			level = level*0.8 + raw*0.2
		}
		r.ui.SetOverlayAudioLevel(level)

		opusData, encErr := enc.Encode(pcm)
		if encErr != nil {
			return nil // skip bad frame
		}
		ts := startMs + frameIdx*int64(FrameDuration)
		frameIdx++
		if s.hist.add(opusData, ts) {
			s.dropped.Add(1)
		}
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		log.Printf("[MIC] capture error: %v", err)
		s.captureFailed.Store(true)
		r.ui.SetOverlayStatus("麦克风异常", OverlayError)
	}
	log.Printf("[MIC] capture stopped frames=%d dropped=%d", frameIdx, s.dropped.Load())
}

func retryBackoff(attempt int) time.Duration {
	switch attempt {
	case 1:
		return 200 * time.Millisecond
	case 2:
		return 500 * time.Millisecond
	default:
		return time.Second
	}
}

func tryClientResult(client ASRClient) (asr.ASRResult, bool) {
	select {
	case r, ok := <-client.Results():
		if !ok {
			return asr.ASRResult{}, false
		}
		return r, true
	default:
		return asr.ASRResult{}, false
	}
}

func (r *Runtime) sessionStage(s *session) DictationState {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sess != s {
		return DictationIdle
	}
	return r.state
}

func (r *Runtime) markReady(s *session) bool {
	r.mu.Lock()
	if r.sess != s || r.state != DictationStarting {
		r.mu.Unlock()
		return false
	}
	r.state = DictationRecording
	r.ui.UpdateOverlay("录音中", "请开始说话…", OverlayRecording)
	r.ui.SetOverlayFinishable(true)
	r.mu.Unlock()
	log.Printf("[LATENCY] hotkey->SessionReady=%dms", r.now().Sub(s.startedAt).Milliseconds())
	log.Printf("[OVERLAY] Shown")
	return true
}

func (r *Runtime) showReconnectStatus(s *session) {
	r.mu.Lock()
	st := r.state
	active := r.sess == s
	r.mu.Unlock()
	if !active {
		return
	}
	switch st {
	case DictationStarting:
		r.ui.SetOverlayStatus("网络波动，正在重连…", OverlayPreparing)
	case DictationRecording:
		r.ui.SetOverlayStatus("网络波动，正在重连…", OverlayRecording)
	case DictationFinishing:
		r.ui.SetOverlayStatus("网络波动，正在重连…", OverlayWorking)
	}
}

func (r *Runtime) showReconnectedStatus(s *session) {
	r.mu.Lock()
	st := r.state
	active := r.sess == s
	failed := s.captureFailed.Load()
	r.mu.Unlock()
	if !active {
		return
	}
	switch st {
	case DictationRecording:
		if failed {
			r.ui.SetOverlayStatus("麦克风异常", OverlayError)
		} else {
			r.ui.SetOverlayStatus("录音中", OverlayRecording)
		}
	case DictationFinishing:
		r.ui.SetOverlayStatus("识别中…", OverlayWorking)
	}
}

func (r *Runtime) handleResult(s *session, res asr.ASRResult) bool {
	switch res.Type {
	case asr.RespInterimResult, asr.RespFinalResult:
		if res.Text == "" {
			return false
		}
		r.mu.Lock()
		if r.sess == s {
			r.lastText = res.Text
		}
		r.mu.Unlock()
		r.ui.SetOverlayText(res.Text)
	case asr.RespError:
		log.Printf("[ERR] %s", res.Error)
		return true
	}
	return false
}

type connState struct {
	cursor         int64
	firstOnConn    bool
	connectedSince time.Time
	gotResult      bool
	replayUntil    int64
	replaying      bool
	lastErr        error
}

type connExit int

const (
	exitFinish connExit = iota
	exitReconnect
	exitAbort
)

func (r *Runtime) connectedLoop(s *session, cs *connState) connExit {
	var blockedSince time.Time
	for {
		if s.ctx.Err() != nil {
			cs.lastErr = s.ctx.Err()
			return exitAbort
		}

		// 发送可用的历史/实时帧
		for {
			oldest, next := s.hist.bounds()
			if cs.cursor < oldest {
				cs.cursor = oldest
			}
			if cs.cursor >= next {
				break
			}
			f, ok := s.hist.get(cs.cursor)
			if !ok {
				cs.cursor = s.hist.oldest()
				continue
			}
			state := sami.FrameStateMiddle
			if cs.firstOnConn {
				state = sami.FrameStateFirst
				cs.firstOnConn = false
			}
			if err := r.client.SendOpusFrame(f.data, state, f.ts); err != nil {
				if errors.Is(err, asr.ErrSendQueueFull) {
					if blockedSince.IsZero() {
						blockedSince = r.now()
					}
					if r.now().Sub(blockedSince) > 6*time.Second {
						cs.lastErr = fmt.Errorf("send queue stalled: %w", err)
						return exitReconnect
					}
					if res, ok := tryClientResult(r.client); ok {
						if res.Type == asr.RespInterimResult || res.Type == asr.RespFinalResult {
							if res.Text != "" {
								cs.gotResult = true
							}
						}
						if r.handleResult(s, res) {
							cs.lastErr = errors.New(res.Error)
							return exitReconnect
						}
					}
					if !r.sleepCtx(s.ctx, 2*time.Millisecond) {
						cs.lastErr = s.ctx.Err()
						return exitAbort
					}
					continue
				}
				if s.ctx.Err() == nil {
					log.Printf("[SEND] error: %v", err)
				}
				cs.lastErr = err
				return exitReconnect
			}
			blockedSince = time.Time{}
			cs.cursor++

			if res, ok := tryClientResult(r.client); ok {
				if res.Type == asr.RespInterimResult || res.Type == asr.RespFinalResult {
					if res.Text != "" {
						cs.gotResult = true
					}
				}
				if r.handleResult(s, res) {
					cs.lastErr = errors.New(res.Error)
					return exitReconnect
				}
			}

			if cs.replaying {
				if cs.cursor >= cs.replayUntil {
					cs.replaying = false
				} else if !r.sleepCtx(s.ctx, replayFrameInterval) {
					cs.lastErr = s.ctx.Err()
					return exitAbort
				}
			}
		}

		// 停止且采集已结束、历史帧已全部补发完毕 -> 进入 FinishSession
		if s.finishRequested() && s.captureFinished() && cs.cursor >= s.hist.next() {
			// 先消费掉已到达的结果/错误，避免连接在 FinishSession 前已失效却被漏检
			for {
				res, ok := tryClientResult(r.client)
				if !ok {
					break
				}
				if res.Type == asr.RespInterimResult || res.Type == asr.RespFinalResult {
					if res.Text != "" {
						cs.gotResult = true
					}
				}
				if r.handleResult(s, res) {
					cs.lastErr = errors.New(res.Error)
					return exitReconnect
				}
			}
			return exitFinish
		}

		var captureCh <-chan struct{}
		if !s.captureFinished() {
			captureCh = s.captureDone
		}
		var finishCh <-chan struct{}
		if !s.finishRequested() {
			finishCh = s.finishCh
		}

		select {
		case <-s.ctx.Done():
			cs.lastErr = s.ctx.Err()
			return exitAbort
		case <-finishCh:
			// 用户已松键，循环顶部会继续排空已采集帧
		case <-captureCh:
			// 采集结束（正常停止或麦克风错误），循环顶部检查 finish
		case <-s.hist.notify:
		case res, ok := <-r.client.Results():
			if !ok {
				cs.lastErr = errors.New("results channel closed")
				return exitReconnect
			}
			if res.Type == asr.RespInterimResult || res.Type == asr.RespFinalResult {
				if res.Text != "" {
					cs.gotResult = true
				}
			}
			if r.handleResult(s, res) {
				cs.lastErr = errors.New(res.Error)
				return exitReconnect
			}
		}
	}
}

func (r *Runtime) retryOrExhaust(s *session, everReady bool, retries *int, lastErr error) bool {
	stage := r.sessionStage(s)
	if stage == DictationCanceling || s.ctx.Err() != nil {
		r.failStart(s, "已取消", "", true, lastErr)
		return false
	}
	if *retries >= maxAutoRetries {
		r.handleFailureExhausted(s, everReady, lastErr)
		return false
	}
	*retries++
	r.showReconnectStatus(s)
	backoff := retryBackoff(*retries)
	log.Printf("[RETRY] attempt %d/%d in %dms: %v", *retries, maxAutoRetries, backoff.Milliseconds(), lastErr)
	if !r.sleepCtx(s.ctx, backoff) {
		if !everReady {
			r.failStart(s, "已取消", "", true, s.ctx.Err())
		} else {
			r.handleFailureExhausted(s, everReady, s.ctx.Err())
		}
		return false
	}
	return true
}

func (r *Runtime) handleFailureExhausted(s *session, everReady bool, lastErr error) {
	if !everReady {
		r.failStart(s, "连接失败", "无法连接语音服务，请重试", false, lastErr)
		return
	}
	log.Printf("[RETRY] giving up after %d retries: %v", maxAutoRetries, lastErr)
	if s.stopAt.Load() == 0 {
		s.stopAt.Store(r.now().UnixNano())
	}
	s.captureCancel()
	if s.captureDone != nil {
		<-s.captureDone
	}
	r.completeSession(s, "", lastErr)
}

func (r *Runtime) runSession(s *session) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("[PANIC] runSession: %v", rec)
			r.ui.SetOverlayAudioLevel(0)
			s.abort()
			if s.captureDone != nil {
				select {
				case <-s.captureDone:
				case <-time.After(500 * time.Millisecond):
				}
			}
			r.mu.Lock()
			if r.sess == s {
				r.sess = nil
				r.state = DictationIdle
			}
			r.ui.ResetRecording()
			r.ui.HideOverlay()
			r.mu.Unlock()
			_ = r.Prewarm()
		}
	}()

	retries := 0
	everReady := false
	var lastErr error
	for {
		if s.ctx.Err() != nil {
			if !everReady {
				r.failStart(s, "已取消", "", true, s.ctx.Err())
			} else {
				r.completeSession(s, "", s.ctx.Err())
			}
			return
		}
		if r.sessionStage(s) == DictationCanceling {
			r.failStart(s, "已取消", "", true, nil)
			return
		}

		connectStart := r.now()
		if err := r.client.StartSession(s.ctx); err != nil {
			if s.ctx.Err() != nil || r.sessionStage(s) == DictationCanceling {
				r.failStart(s, "已取消", "", true, err)
				return
			}
			lastErr = err
			log.Printf("[CONN] StartSession failed: %v", err)
			if !r.retryOrExhaust(s, everReady, &retries, lastErr) {
				return
			}
			continue
		}

		if !everReady {
			if s.captureFailed.Load() {
				r.client.Reset()
				s.abort()
				r.failStart(s, "麦克风不可用", "请检查麦克风设备和权限", false, nil)
				return
			}
			if !r.markReady(s) {
				r.client.Reset()
				s.abort()
				r.failStart(s, "已取消", "", true, nil)
				return
			}
			everReady = true
		} else {
			r.showReconnectedStatus(s)
			log.Printf("[CONN] Reconnected in %dms", r.now().Sub(connectStart).Milliseconds())
		}

		oldest, next := s.hist.bounds()
		cs := &connState{
			cursor:         oldest,
			firstOnConn:    true,
			connectedSince: r.now(),
			replayUntil:    next,
			replaying:      oldest < next,
		}
		log.Printf("[CONN] Session ready, pendingFrames=%d", next-oldest)

		exit := r.connectedLoop(s, cs)
		switch exit {
		case exitFinish:
			stopAt := s.stopTime(r.now())
			log.Printf("[LATENCY] stop->FinishSession=%dms", r.now().Sub(stopAt).Milliseconds())
			ctx, cancel := context.WithTimeout(s.ctx, 12*time.Second)
			finishStart := r.now()
			res, err := r.client.FinishSession(ctx)
			cancel()
			if err != nil {
				log.Printf("[FINISH] error: %v", err)
			}
			if err != nil && res == "" && s.ctx.Err() == nil {
				// 收尾阶段连接失效：重连、补发历史音频后再 FinishSession
				lastErr = err
				if r.retryOrExhaust(s, everReady, &retries, lastErr) {
					continue
				}
				return
			}
			log.Printf("[LATENCY] stop->FinishSessionDone=%dms (finish=%dms)",
				r.now().Sub(stopAt).Milliseconds(), r.now().Sub(finishStart).Milliseconds())
			r.completeSession(s, res, err)
			return

		case exitAbort:
			if !everReady {
				r.failStart(s, "已取消", "", true, cs.lastErr)
			} else {
				s.captureCancel()
				if s.captureDone != nil {
					<-s.captureDone
				}
				r.completeSession(s, "", cs.lastErr)
			}
			return

		case exitReconnect:
			lastErr = cs.lastErr
			if lastErr == nil {
				lastErr = errors.New("connection lost")
			}
			if cs.gotResult || r.now().Sub(cs.connectedSince) >= 5*time.Second {
				retries = 0
			}
			log.Printf("[CONN] Session connection lost: %v", lastErr)
			if !r.retryOrExhaust(s, everReady, &retries, lastErr) {
				return
			}
		}
	}
}

func (r *Runtime) failStart(s *session, status, detail string, canceled bool, cause error) {
	if cause != nil {
		log.Printf("[ERR] %s: %v", status, cause)
	}
	canceled = canceled || errors.Is(cause, context.Canceled) || s.ctx.Err() != nil
	r.ui.SetOverlayAudioLevel(0)
	s.abort()
	if s.captureDone != nil {
		<-s.captureDone
	}

	r.mu.Lock()
	if r.sess == s {
		r.sess = nil
		r.state = DictationIdle
	}
	gen := r.gen
	if canceled {
		r.ui.HideOverlay()
	} else {
		r.ui.UpdateOverlay(status, detail, OverlayError)
	}
	r.ui.ResetRecording()
	r.mu.Unlock()
	if !canceled {
		r.scheduleHide(gen, 2600*time.Millisecond)
	}
	_ = r.Prewarm()
}

func (r *Runtime) applyDeliveryOverlayPlan(plan delivery.Plan) {
	if plan.OverlayStatus == "" {
		return
	}
	r.ui.UpdateOverlay(plan.OverlayStatus, plan.OverlayText, overlayLevelFromDelivery(plan.OverlayLevel))
}

func (r *Runtime) deliveryCanceled(s *session) bool {
	if s != nil {
		if s.suppressDelivery.Load() {
			return true
		}
		if s.deliveryCtx != nil && s.deliveryCtx.Err() != nil {
			return true
		}
	}
	return r.isClosed()
}

func (r *Runtime) executeDeliveryCommand(s *session, kind DeliveryCommandKind, text string, target delivery.TargetID) (DeliveryResponse, error) {
	parent := r.lifeCtx
	if s != nil && s.deliveryCtx != nil {
		parent = s.deliveryCtx
	}
	if err := parent.Err(); err != nil {
		return DeliveryResponse{}, err
	}
	ctx, cancel := context.WithTimeout(parent, r.deliveryTimeout)
	defer cancel()
	cmd := DeliveryCommand{
		ID:     r.deliverySeq.Add(1),
		Kind:   kind,
		Text:   text,
		Target: target,
	}
	resp, err := r.delivery.Execute(ctx, cmd)
	if err != nil {
		return DeliveryResponse{}, err
	}
	if resp.ID != cmd.ID {
		return DeliveryResponse{}, fmt.Errorf("engine: delivery response id mismatch: got %d want %d", resp.ID, cmd.ID)
	}
	return resp, nil
}

// deliverDictationResult drives the async delivery command protocol while
// applying the shared delivery.PlanFor* helpers for identical plan strings,
// levels, delays, and fallback order. Returns ok=false when CancelDictation or
// Close canceled the delivery (caller must skip final delivery UI).
func (r *Runtime) deliverDictationResult(s *session, result string, finishErr error, target delivery.TargetID) (delivery.Plan, bool) {
	if result == "" {
		if r.deliveryCanceled(s) {
			return delivery.Plan{}, false
		}
		plan := delivery.PlanForNoResult(finishErr)
		r.applyDeliveryOverlayPlan(plan)
		return plan, true
	}
	if r.deliveryCanceled(s) {
		return delivery.Plan{}, false
	}

	r.ui.SetLastResult(result)
	fg := delivery.TargetID(0)
	if resp, err := r.executeDeliveryCommand(s, DeliveryCommandForeground, "", 0); err != nil {
		if r.deliveryCanceled(s) {
			return delivery.Plan{}, false
		}
	} else {
		if r.deliveryCanceled(s) {
			return delivery.Plan{}, false
		}
		fg = resp.Foreground
	}

	send, reason := delivery.DecideInsertion(target, fg)
	inserted := false
	if send {
		if resp, err := r.executeDeliveryCommand(s, DeliveryCommandSend, result, target); err != nil {
			if r.deliveryCanceled(s) {
				return delivery.Plan{}, false
			}
			reason = delivery.InputFailPaste
		} else {
			if r.deliveryCanceled(s) {
				return delivery.Plan{}, false
			}
			switch resp.InputResult {
			case delivery.InputInserted:
				inserted = true
			case delivery.InputNotInserted:
				reason = resp.Reason
			default:
				// Fail-safe: missing/zero/invalid Send result must fall back to
				// clipboard with paste-failure detail, never count as inserted.
				reason = delivery.InputFailPaste
			}
		}
	}

	if inserted {
		if r.deliveryCanceled(s) {
			return delivery.Plan{}, false
		}
		plan := delivery.PlanForInserted(result)
		r.applyDeliveryOverlayPlan(plan)
		return plan, true
	}

	if r.deliveryCanceled(s) {
		return delivery.Plan{}, false
	}
	var copyErr error
	if _, err := r.executeDeliveryCommand(s, DeliveryCommandCopyClipboard, result, 0); err != nil {
		copyErr = err
	}
	if r.deliveryCanceled(s) {
		return delivery.Plan{}, false
	}
	if copyErr == nil {
		if r.deliveryCanceled(s) {
			return delivery.Plan{}, false
		}
		toastAvailable := r.ui.ToastAvailable()
		plan, tryToast := delivery.PlanForClipboardCopied(reason, toastAvailable)
		if tryToast {
			if r.deliveryCanceled(s) {
				return delivery.Plan{}, false
			}
			// 先隐藏听写悬浮窗（含完成按钮），再显示 Toast，避免重复提示与窗口叠加。
			r.ui.HideOverlay()
			if r.deliveryCanceled(s) {
				return delivery.Plan{}, false
			}
			ok := r.ui.ShowClipboardToast(reason, fg)
			if r.deliveryCanceled(s) {
				return delivery.Plan{}, false
			}
			plan = delivery.PlanForToastAttempt(ok, reason)
			r.applyDeliveryOverlayPlan(plan)
			return plan, true
		}
		if r.deliveryCanceled(s) {
			return delivery.Plan{}, false
		}
		r.applyDeliveryOverlayPlan(plan)
		return plan, true
	}

	if r.deliveryCanceled(s) {
		return delivery.Plan{}, false
	}
	plan := delivery.PlanForCopyFailed(reason)
	r.applyDeliveryOverlayPlan(plan)
	return plan, true
}

func (r *Runtime) finishSuppressedSession(s *session) {
	if s.deliveryCancel != nil {
		s.deliveryCancel()
	}
	r.ui.SetOverlayAudioLevel(0)
	r.ui.HideOverlay()
	r.ui.ResetRecording()
	r.client.Reset()
	r.mu.Lock()
	if r.sess == s {
		r.sess = nil
		r.state = DictationIdle
	}
	r.mu.Unlock()
	_ = r.Prewarm()
}

func (r *Runtime) completeSession(s *session, res string, err error) {
	r.mu.Lock()
	if r.sess != s {
		r.mu.Unlock()
		return
	}
	if r.state == DictationRecording {
		r.state = DictationFinishing
	}
	text := r.lastText
	target := r.target
	r.mu.Unlock()

	// 确保采集已停止、电平归零
	s.cancel()
	if s.captureCancel != nil {
		s.captureCancel()
	}
	if s.captureDone != nil {
		<-s.captureDone
	}
	r.ui.SetOverlayAudioLevel(0)

	if s.suppressDelivery.Load() || r.isClosed() {
		r.finishSuppressedSession(s)
		return
	}
	if res != "" {
		log.Printf("[FINISH] result %d chars", len([]rune(res)))
	}
	result := res
	if result == "" {
		result = text
	}
	stopAt := s.stopTime(r.now())

	plan, ok := r.deliverDictationResult(s, result, err, target)
	if !ok {
		r.finishSuppressedSession(s)
		return
	}
	log.Printf("[LATENCY] stop->SendText done=%dms", r.now().Sub(stopAt).Milliseconds())

	// 在回到 idle 之前清理旧连接，避免与紧接着的新会话竞争
	r.client.Reset()
	r.mu.Lock()
	if r.sess == s {
		r.sess = nil
		r.state = DictationIdle
	}
	gen := r.gen
	r.ui.ResetRecording()
	r.mu.Unlock()
	if !plan.SkipScheduleHide {
		r.scheduleHide(gen, plan.OverlayDelay)
	}
	_ = r.Prewarm()
}

func (r *Runtime) scheduleHide(gen uint64, delay time.Duration) {
	r.startTracked(func() {
		if !r.clock.Sleep(r.lifeCtx, delay) {
			return
		}
		if r.lifeCtx.Err() != nil {
			return
		}
		r.mu.Lock()
		if !r.closed && r.state == DictationIdle && r.gen == gen && !r.subtitle.isBusy() {
			r.ui.HideOverlay()
			r.ui.SetOverlayAudioLevel(0)
		}
		r.mu.Unlock()
	})
}
