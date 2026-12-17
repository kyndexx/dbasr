//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"online_asr_go/asr"
	"online_asr_go/internal/core/audio"
	"online_asr_go/internal/core/config"
	"online_asr_go/internal/core/subtitle"
	"online_asr_go/internal/platform/windows/mic"
	"online_asr_go/internal/platform/windows/opus"
	"online_asr_go/internal/platform/windows/store"
	"online_asr_go/internal/platform/windows/tray"
	"online_asr_go/sami"
	"online_asr_go/translate"
)

const (
	subtitleStatusListening          = "实时字幕 · 聆听中"
	subtitleStatusReconnecting       = "网络波动，正在重连…"
	subtitleStatusStopped            = "已停止"
	subtitleStatusMicError           = "麦克风异常"
	subtitleStatusInitError          = "初始化失败"
	subtitleStatusSystemFallback     = "系统无声音，已切麦克风"
	subtitleStatusProcessNotFound    = "目标程序未运行，已切系统声音"
	subtitleStatusProcessExited      = "目标程序已退出，已切系统声音"
	subtitleStatusProcessFailure     = "指定程序采集失败，已切系统声音"
	subtitleStatusProcessUnsupported = "系统不支持按程序采集，已切系统声音"

	// 悬浮窗正文只渲染最近一小段（最多 10 行字幕 + 换行/滚动缓冲），
	// 完整文本另行同步给托盘“复制全部字幕”。
	subtitleTailRunes = 2000

	// 轮换/重连后回退发送的历史帧数（每帧 20ms，100 帧 = 2 秒），
	// 配合跨段文本前后缀重叠去重，避免切点丢字或重复。
	subtitleReplayFrames        = 100
	subtitleReplayFrameInterval = 5 * time.Millisecond
	subtitleFinishTimeout       = 3000 * time.Millisecond
	subtitleSendStallTimeout    = 6 * time.Second
	subtitleStableConnDuration  = 5 * time.Second
)

// subtitleNewTranslateClient 仅在用户开启字幕自动翻译时才会被调用，
// 关闭时不会创建 translate.Client，也不会发起任何网络请求。
var subtitleNewTranslateClient = func() subtitle.TranslatorClient {
	return translate.NewClient()
}

// subtitleManager 管理字幕运行的启停与互斥；由 Engine.mu 串行化与听写模式的切换。
type subtitleManager struct {
	mu     sync.Mutex
	run    *subtitleRun
	active bool
}

// isBusy 表示字幕正在运行或正在清理旧会话，听写模式需要避让。
func (m *subtitleManager) isBusy() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.run != nil || m.active
}

func (m *subtitleManager) deactivate(r *subtitleRun) {
	m.mu.Lock()
	if m.run == r {
		m.active = false
	}
	m.mu.Unlock()
}

// finishRun 清理运行引用；返回 true 表示此前仍处于 active 状态（异常退出需要复位托盘）。
func (m *subtitleManager) finishRun(r *subtitleRun) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.run != r {
		return false
	}
	wasActive := m.active
	m.run = nil
	m.active = false
	return wasActive
}

// toggle 在 Engine.mu 持有时调用。active 时停止，否则启动。
func (m *subtitleManager) toggle(eng *Engine) {
	m.mu.Lock()
	if m.active {
		m.active = false
		run := m.run
		m.mu.Unlock()
		if run != nil {
			run.requestStop(subtitleStatusStopped, tray.OverlayPreparing)
		}
		return
	}
	old := m.run
	if old != nil {
		// 上一轮已停止但仍在短超时收尾：强制中止并等它释放共享 client。
		old.forceAbort()
	}
	m.mu.Unlock()

	if old != nil {
		<-old.done
	}

	m.mu.Lock()
	if m.active || m.run != nil {
		m.mu.Unlock()
		return
	}
	run := newSubtitleRun(eng)
	m.run = run
	m.active = true
	m.mu.Unlock()
	run.start()
}

func (eng *Engine) onSubtitleToggle() {
	eng.mu.Lock()
	if eng.state != stateIdle || eng.sess != nil {
		// 听写进行中忽略字幕开关；听写的托盘 recording 状态保持不变。
		eng.mu.Unlock()
		return
	}
	eng.subtitle.toggle(eng)
	eng.mu.Unlock()
}

type subtitleRun struct {
	eng *Engine

	ctx        context.Context
	cancel     context.CancelFunc
	stopCtx    context.Context
	stopCancel context.CancelFunc

	captureCtx     context.Context
	captureCancel  context.CancelFunc
	captureDone    chan struct{}
	captureStarted atomic.Bool

	hist *frameHistory

	stopCh   chan struct{}
	stopOnce sync.Once
	stopAt   atomic.Int64
	done     chan struct{}

	dropped       atomic.Uint64
	captureFailed atomic.Bool

	mu               sync.Mutex
	text             subtitle.TextBuffer
	provisional      string    // 仅显示的流式临时尾部；绝不进入 r.text 或翻译缓存
	provisionalSince time.Time // 当前 provisional 从空变为非空的起点，供主动切块计时
	silence          subtitle.SilenceTracker
	stopping         bool
	status           string
	level            tray.OverlayLevel

	// baseStatus/baseLevel 是当前会话真实状态；notice* 是短时警告（系统/程序回退），
	// 显示时 notice 优先，到期后只恢复到最新的 base 状态，避免被轮换/重连吞掉或恢复出旧警告。
	baseStatus  string
	baseLevel   tray.OverlayLevel
	noticeSeq   uint64
	noticeText  string
	noticeLevel tray.OverlayLevel

	// displayMu 串行化悬浮窗/托盘字幕推送：ASR 更新与翻译异步回调
	// 都从最新状态刷新显示，避免旧译文或旧文本覆盖新字幕。
	displayMu  sync.Mutex
	translator *subtitle.Translation // 仅在开启自动翻译时创建；受 mu 保护
}

func newSubtitleRun(eng *Engine) *subtitleRun {
	ctx, cancel := context.WithCancel(context.Background())
	stopCtx, stopCancel := context.WithCancel(ctx)
	captureCtx, captureCancel := context.WithCancel(context.Background())
	return &subtitleRun{
		eng:           eng,
		ctx:           ctx,
		cancel:        cancel,
		stopCtx:       stopCtx,
		stopCancel:    stopCancel,
		captureCtx:    captureCtx,
		captureCancel: captureCancel,
		captureDone:   make(chan struct{}),
		hist:          newFrameHistory(),
		stopCh:        make(chan struct{}),
		done:          make(chan struct{}),
		status:        subtitleStatusListening,
		level:         tray.OverlayRecording,
		baseStatus:    subtitleStatusListening,
		baseLevel:     tray.OverlayRecording,
	}
}

// initTranslation 在字幕开始时读取一次配置；关闭时完全不创建客户端。
func (r *subtitleRun) initTranslation() {
	cfg, err := store.LoadSubtitleConfig()
	if err != nil {
		log.Printf("[SUB][TRANS] load config failed: %v", err)
		return
	}
	opts := subtitle.DefaultTranslateOptions()
	if cfg.Lines >= config.SubtitleMinLines && cfg.Lines <= config.SubtitleMaxLines {
		// 翻译活跃窗口 = 当前显示行数 + 1 行进入缓冲，避免 10 行模式下可见旧行不翻译。
		opts.ActiveLines = cfg.Lines + 1
	}
	tr := subtitle.NewTranslationIfEnabled(
		r.stopCtx,
		cfg.TranslateToChinese,
		subtitleNewTranslateClient,
		r.onTranslationUpdate,
		opts,
	)
	if tr == nil {
		return
	}
	r.mu.Lock()
	r.translator = tr
	r.mu.Unlock()
	log.Printf("[SUB][TRANS] enabled translate-to-chinese")
}

func (r *subtitleRun) start() {
	r.initTranslation()
	app := r.eng.app
	app.SetSubtitleFullText("")
	app.ShowSubtitleOverlay(subtitleStatusListening, "", tray.OverlayRecording)
	app.SetSubtitleActive(true)
	go r.run()
}

func (r *subtitleRun) onTranslationUpdate() {
	r.refreshDisplay()
}

func (r *subtitleRun) cancelTranslationInFlight() {
	r.mu.Lock()
	tr := r.translator
	r.mu.Unlock()
	if tr != nil {
		tr.CancelInFlight()
	}
}

func (r *subtitleRun) stopRequested() bool {
	select {
	case <-r.stopCh:
		return true
	default:
		return false
	}
}

func (r *subtitleRun) forceAbort() {
	r.cancel()
	r.captureCancel()
}

// requestStop 立即更新界面为停止状态并通知采集/重连/会话循环退出。
// 若当前仍连接，会话循环会短超时 FinishSession 收尾后退出；若在重连则直接取消。
func (r *subtitleRun) requestStop(status string, level tray.OverlayLevel) {
	r.stopOnce.Do(func() {
		r.stopAt.Store(time.Now().UnixNano())
		r.mu.Lock()
		r.stopping = true
		r.noticeSeq++
		r.noticeText = ""
		r.noticeLevel = 0
		r.baseStatus = status
		r.baseLevel = level
		r.status = status
		r.level = level
		// 停止时保留当前最优显示文本（已翻译部分 + 未翻译 fallback + 临时尾部）供复制/显示。
		full := r.displayTextLocked()
		translator := r.translator
		r.mu.Unlock()
		if translator != nil {
			translator.Stop()
		}

		r.captureCancel()
		close(r.stopCh)
		r.stopCancel()

		app := r.eng.app
		stopSubtitleUI(
			app.SetOverlayAudioLevel,
			app.SetSubtitleFullText,
			app.UpdateSubtitleOverlay,
			app.HideSubtitleOverlay,
			app.SetSubtitleActive,
			full, status, level,
		)
	})
}

// stopSubtitleUI 统一停止时的 UI 收尾顺序：电平归零、保留完整字幕、
// 更新状态正文后隐藏悬浮窗并复位托盘状态。
func stopSubtitleUI(
	setLevel func(float64),
	setFullText func(string),
	updateOverlay func(string, string, tray.OverlayLevel),
	hideOverlay func(),
	setActive func(bool),
	full, status string, level tray.OverlayLevel,
) {
	setLevel(0)
	setFullText(full)
	updateOverlay(status, subtitle.TailWindow(full, subtitleTailRunes), level)
	hideOverlay()
	setActive(false)
}

func (r *subtitleRun) setStatusIfNotStopping(status string, level tray.OverlayLevel) {
	r.mu.Lock()
	if r.stopping {
		r.mu.Unlock()
		return
	}
	r.baseStatus = status
	r.baseLevel = level
	effStatus, effLevel := status, level
	if r.noticeText != "" {
		effStatus, effLevel = r.noticeText, r.noticeLevel
	}
	if r.status == effStatus && r.level == effLevel {
		r.mu.Unlock()
		return
	}
	r.status = effStatus
	r.level = effLevel
	r.mu.Unlock()
	r.eng.app.SetSubtitleStatus(effStatus, effLevel)
}

var subtitleFallbackNoticeDuration = 2500 * time.Millisecond

// notifyAudioFallback 显示短时警告（回退到系统声音/麦克风等），不改变 base 状态。
// 轮换、重连或新的优化结果更新 base 时不会提前覆盖该警告；到期仅清除序号匹配的通知。
func (r *subtitleRun) notifyAudioFallback(text string) {
	if text == "" {
		text = subtitleStatusSystemFallback
	}
	r.mu.Lock()
	if r.stopping {
		r.mu.Unlock()
		return
	}
	r.noticeSeq++
	seq := r.noticeSeq
	r.noticeText = text
	r.noticeLevel = tray.OverlayWarning
	r.status = text
	r.level = tray.OverlayWarning
	r.mu.Unlock()
	r.eng.app.SetSubtitleStatus(text, tray.OverlayWarning)

	go func() {
		d := subtitleFallbackNoticeDuration
		if d <= 0 {
			d = 2500 * time.Millisecond
		}
		if !sleepCtx(r.stopCtx, d) {
			return
		}
		r.mu.Lock()
		if r.stopping || r.noticeSeq != seq || r.noticeText == "" {
			r.mu.Unlock()
			return
		}
		r.noticeText = ""
		r.noticeLevel = 0
		restoreStatus, restoreLevel := r.baseStatus, r.baseLevel
		if restoreStatus == "" {
			restoreStatus = subtitleStatusListening
			restoreLevel = tray.OverlayRecording
		}
		r.status = restoreStatus
		r.level = restoreLevel
		r.mu.Unlock()
		r.eng.app.SetSubtitleStatus(restoreStatus, restoreLevel)
	}()
}

func (r *subtitleRun) notifySystemAudioFallback() {
	r.notifyAudioFallback(subtitleStatusSystemFallback)
}

func (r *subtitleRun) resetSilenceForSourceSwitch() {
	r.mu.Lock()
	r.silence = subtitle.SilenceTracker{}
	r.mu.Unlock()
}

func (r *subtitleRun) pushDisplay(full string) {
	app := r.eng.app
	app.SetSubtitleFullText(full)
	app.SetSubtitleText(subtitle.TailWindow(full, subtitleTailRunes))
}

// displayTextLocked 组合稳定行（已翻译优先）与仅显示的流式临时尾部，并仅对显示副本做
// 长句软换行（翻译输入/缓存键/源文本不受影响）。调用方需持有 r.mu。
func (r *subtitleRun) displayTextLocked() string {
	var stable string
	if r.translator != nil {
		stable = r.translator.Display()
	} else {
		stable = subtitle.FormatLines(r.text.Full())
	}
	provisional := subtitle.FormatLines(r.provisional)
	var display string
	switch {
	case stable == "":
		display = provisional
	case provisional == "":
		display = stable
	default:
		display = stable + "\n" + provisional
	}
	return subtitle.WrapDisplayText(display)
}

// refreshDisplay 从最新源文本/译文缓存/临时尾部刷新悬浮窗与“复制全部字幕”。
func (r *subtitleRun) refreshDisplay() {
	r.displayMu.Lock()
	defer r.displayMu.Unlock()
	r.mu.Lock()
	full := r.displayTextLocked()
	r.mu.Unlock()
	r.pushDisplay(full)
}

// applyStreamingResult 仅更新临时显示尾部，不修改稳定源缓冲/翻译/gotFinal。
// provisional 从空变非空时记录起始时间；非空持续更新保持起点；变空则清零。
func (r *subtitleRun) applyStreamingResult(text string) {
	r.mu.Lock()
	provisional := subtitle.ProvisionalTailFromStreaming(r.text.Committed, r.text.Segment, text)
	if provisional == r.provisional {
		r.mu.Unlock()
		return
	}
	now := time.Now()
	if provisional == "" {
		r.provisionalSince = time.Time{}
	} else if r.provisional == "" {
		r.provisionalSince = now
	}
	r.provisional = provisional
	r.mu.Unlock()
	r.refreshDisplay()
}

// applyOptimizedSegmentResult 仅接收服务端优化后的整句结果（非流式优化结果或终稿），
// 用整体替换源缓冲并刷新分行显示/翻译；StreamingTail 作为仅显示的临时尾部。
func (r *subtitleRun) applyOptimizedSegmentResult(text, streamingTail string) {
	r.mu.Lock()
	full := r.text.SetSegment(text)
	r.provisional = strings.TrimSpace(streamingTail)
	if r.provisional != "" {
		r.provisionalSince = time.Now()
	} else {
		r.provisionalSince = time.Time{}
	}
	if r.translator != nil {
		r.translator.UpdateOptimized(full)
	}
	r.mu.Unlock()
	r.refreshDisplay()
	r.setStatusIfNotStopping(subtitleStatusListening, tray.OverlayRecording)
}

// commitSegment 将当前会话文本合并进完整字幕，返回更新后的完整文本。
// override 为空时使用当前段文本；提交后清除仅显示的流式临时尾部。
func (r *subtitleRun) commitSegment(override string) string {
	r.mu.Lock()
	r.provisional = ""
	r.provisionalSince = time.Time{}
	full := r.text.CommitSegment(override)
	if r.translator != nil {
		r.translator.UpdateOptimized(full)
	}
	r.mu.Unlock()
	r.refreshDisplay()
	return full
}

func (r *subtitleRun) clearProvisional() {
	r.mu.Lock()
	r.provisional = ""
	r.provisionalSince = time.Time{}
	r.mu.Unlock()
}

func (r *subtitleRun) currentSegment() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.text.Segment
}

func (r *subtitleRun) currentProvisional() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.provisional
}

// finishCommitText 计算 FinishSession/轮换收尾要提交的当前段文本：
// FinishSession 失败/返回空时用临时流式尾部兜底，避免丢弃已显示内容。
func (r *subtitleRun) finishCommitText(res string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	current := r.text.Segment
	latest := subtitle.PickFinishSegmentText(current, res)
	if strings.TrimSpace(res) == "" {
		if prov := strings.TrimSpace(r.provisional); prov != "" {
			latest = subtitle.MergeSegmentText(current, prov)
		}
	}
	return latest
}

func (r *subtitleRun) shouldRotate(now time.Time, sessionStart time.Time, gotFinal bool) (bool, string) {
	r.mu.Lock()
	segRunes := r.text.SegmentRunes()
	silenceHeld := r.silence.HeldNow()
	r.mu.Unlock()
	decision := subtitle.EvaluateRotation(subtitle.RotationInput{
		Elapsed:      now.Sub(sessionStart),
		SegmentRunes: segRunes,
		GotFinal:     gotFinal,
		SilenceHeld:  silenceHeld,
	}, subtitle.DefaultRotationPolicy)
	return decision.Rotate, decision.Reason
}

// shouldStreamChunk 判断是否因长时间只有流式临时尾部而主动切块：
// pendingRunes = 当前稳定段 rune 数 + provisional rune 数；provisional 为空或
// 尚未记录起点时不触发。
func (r *subtitleRun) shouldStreamChunk(now time.Time) (bool, string) {
	r.mu.Lock()
	hasProvisional := r.provisional != ""
	since := r.provisionalSince
	pendingRunes := r.text.SegmentRunes() + utf8.RuneCountInString(r.provisional)
	softPauseHeld := r.silence.SoftHeldNow()
	r.mu.Unlock()
	if !hasProvisional || since.IsZero() {
		return false, ""
	}
	age := now.Sub(since)
	if age < 0 {
		age = 0
	}
	decision := subtitle.EvaluateStreamChunk(subtitle.StreamChunkInput{
		HasProvisional: hasProvisional,
		ProvisionalAge: age,
		PendingRunes:   pendingRunes,
		SoftPauseHeld:  softPauseHeld,
	}, subtitle.DefaultStreamChunkPolicy)
	return decision.Rotate, decision.Reason
}

// shouldRotateSession 统一会话轮换判定：停止/回放期间不切；旧 60/120s 轮换策略
// 优先，其次才是流式临时尾部主动切块。
func (r *subtitleRun) shouldRotateSession(now time.Time, cs *subtitleConnState) (bool, string) {
	if cs.replaying || r.stopRequested() {
		return false, ""
	}
	if rotate, reason := r.shouldRotate(now, cs.connectedSince, cs.gotFinal); rotate {
		return true, reason
	}
	return r.shouldStreamChunk(now)
}

func (r *subtitleRun) run() {
	defer r.finalize()
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("[SUB][PANIC] %v", rec)
			r.eng.app.SetOverlayAudioLevel(0)
			r.eng.app.SetSubtitleActive(false)
		}
	}()
	r.loop()
}

func (r *subtitleRun) finalize() {
	defer close(r.done)
	if r.cancel != nil {
		r.cancel()
	}
	if r.captureCancel != nil {
		r.captureCancel()
	}
	r.mu.Lock()
	translator := r.translator
	r.mu.Unlock()
	if translator != nil {
		translator.Stop()
	}
	if r.captureStarted.Load() {
		<-r.captureDone
	}
	if translator != nil {
		// 等待后台翻译 goroutine 退出，防止停止/强制中止/退出时泄漏。
		translator.Close()
	}
	app := r.eng.app
	app.SetOverlayAudioLevel(0)
	app.HideSubtitleOverlay()
	r.eng.client.Reset()
	wasActive := r.eng.subtitle.finishRun(r)
	if wasActive {
		app.SetSubtitleActive(false)
	}
	r.eng.prewarm()
}

type subtitleFallbackNotifyKey struct{}
type subtitleSourceSwitchKey struct{}

var (
	subtitleCaptureSystemFn    = mic.CaptureSystemRecord
	subtitleCaptureDeviceFn    = mic.CaptureRecordDevice
	subtitleCaptureProcessFn   = mic.CaptureProcessRecord
	subtitleResolveProcessFn   = mic.ResolveAudioProcess
	subtitleWaitProcessExitFn  = mic.WaitProcessExit
	subtitleProcessSupportedFn = mic.IsProcessLoopbackSupported
	subtitleLoadAudioConfigFn  = store.LoadSubtitleAudioConfig
)

func notifySubtitleFallback(ctx context.Context, text string) {
	if notify, ok := ctx.Value(subtitleFallbackNotifyKey{}).(func(string)); ok && notify != nil {
		notify(text)
	}
}

func notifySubtitleSourceSwitch(ctx context.Context) {
	if fn, ok := ctx.Value(subtitleSourceSwitchKey{}).(func()); ok && fn != nil {
		fn()
	}
}

// captureSubtitleSystemWithMicFallback 采集系统声音；失败且非 context 取消时
// 显示警告并回退到默认麦克风继续采集。
func captureSubtitleSystemWithMicFallback(ctx context.Context, cb func([]byte) error) error {
	err := subtitleCaptureSystemFn(ctx, sampleRate, channels, frameDuration, cb)
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	log.Printf("[SUB][AUDIO] system capture failed: %v, fallback mic", err)
	notifySubtitleFallback(ctx, subtitleStatusSystemFallback)
	notifySubtitleSourceSwitch(ctx)
	return subtitleCaptureDeviceFn(ctx, sampleRate, channels, frameDuration, mic.DefaultDeviceID, cb)
}

// captureSubtitleProcessSource 采集保存的指定程序根进程树；启动前先校验支持与
// 进程解析，失败回退系统声音（系统声音失败再走现有麦克风回退）。运行期间通过
// WaitProcessExit 监控目标退出，退出后取消本次进程采集并无缝切换系统回环；
// 这些都发生在同一采集 goroutine 内，不重启 encode/history，也不置 captureFailed。
func captureSubtitleProcessSource(ctx context.Context, cfg config.SubtitleAudioConfig, cb func([]byte) error) error {
	if !subtitleProcessSupportedFn() {
		log.Printf("[SUB][AUDIO] process loopback unsupported, path=%q fallback=system reason=unsupported", cfg.ProcessPath)
		notifySubtitleFallback(ctx, subtitleStatusProcessUnsupported)
		notifySubtitleSourceSwitch(ctx)
		return captureSubtitleSystemWithMicFallback(ctx, cb)
	}
	target, ok, err := subtitleResolveProcessFn(cfg.ProcessPath, cfg.ProcessPID, cfg.ProcessStartTime)
	if err != nil {
		log.Printf("[SUB][AUDIO] resolve target process failed path=%q pid=%d: %v", cfg.ProcessPath, cfg.ProcessPID, err)
		ok = false
	}
	if !ok || target.RootPID == 0 {
		log.Printf("[SUB][AUDIO] target process not found path=%q pid=%d, fallback=system reason=not-found", cfg.ProcessPath, cfg.ProcessPID)
		notifySubtitleFallback(ctx, subtitleStatusProcessNotFound)
		notifySubtitleSourceSwitch(ctx)
		return captureSubtitleSystemWithMicFallback(ctx, cb)
	}
	log.Printf("[SUB][AUDIO] source=process path=%q resolvedPID=%d name=%q active=%v", cfg.ProcessPath, target.RootPID, target.Name, target.Active)

	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var exited atomic.Bool
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		werr := subtitleWaitProcessExitFn(pctx, target.RootPID)
		if errors.Is(werr, mic.ErrTargetProcessExited) {
			exited.Store(true)
			cancel()
			return
		}
		if werr != nil && pctx.Err() == nil {
			log.Printf("[SUB][AUDIO] wait target process exit pid=%d failed: %v", target.RootPID, werr)
		}
	}()

	capErr := subtitleCaptureProcessFn(pctx, target.RootPID, sampleRate, channels, frameDuration, cb)
	cancel()
	<-watcherDone

	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if exited.Load() || errors.Is(capErr, mic.ErrTargetProcessExited) {
		log.Printf("[SUB][AUDIO] target process exited pid=%d, fallback=system", target.RootPID)
		notifySubtitleFallback(ctx, subtitleStatusProcessExited)
		notifySubtitleSourceSwitch(ctx)
		return captureSubtitleSystemWithMicFallback(ctx, cb)
	}
	if capErr == nil {
		return nil
	}
	if errors.Is(capErr, context.Canceled) || errors.Is(capErr, context.DeadlineExceeded) {
		return capErr
	}
	log.Printf("[SUB][AUDIO] process capture failed pid=%d: %v, fallback=system reason=capture-error", target.RootPID, capErr)
	notifySubtitleFallback(ctx, subtitleStatusProcessFailure)
	notifySubtitleSourceSwitch(ctx)
	return captureSubtitleSystemWithMicFallback(ctx, cb)
}

// captureSubtitleSource 根据字幕输入源配置选择麦克风、指定程序或系统声音（默认）。
// 系统声音采集失败且非 context 取消时，自动回退到默认麦克风继续采集；
// 指定程序不可用/未运行/退出/采集失败时回退系统声音，再失败才走麦克风回退。
func captureSubtitleSource(ctx context.Context, cfg config.SubtitleAudioConfig, cb func([]byte) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch cfg.Source {
	case config.AudioSourceMic:
		return subtitleCaptureDeviceFn(ctx, sampleRate, channels, frameDuration, cfg.DeviceID, cb)
	case config.AudioSourceProcess:
		return captureSubtitleProcessSource(ctx, cfg, cb)
	default:
		return captureSubtitleSystemWithMicFallback(ctx, cb)
	}
}

func (r *subtitleRun) captureLoop(enc audio.FrameEncoder) {
	defer func() {
		enc.Close()
		close(r.captureDone)
		r.eng.app.SetOverlayAudioLevel(0)
	}()

	cfg, srcErr := subtitleLoadAudioConfigFn()
	if srcErr != nil {
		log.Printf("[SUB][AUDIO] load subtitle audio config failed: %v, default system", srcErr)
		cfg = config.SubtitleAudioConfig{Source: config.AudioSourceSystem, DeviceID: mic.DefaultDeviceID}
	}
	switch cfg.Source {
	case config.AudioSourceMic:
		log.Printf("[SUB][AUDIO] source=mic device=%d", cfg.DeviceID)
	case config.AudioSourceProcess:
		log.Printf("[SUB][AUDIO] source=process path=%q pid=%d start=%d", cfg.ProcessPath, cfg.ProcessPID, cfg.ProcessStartTime)
	default:
		log.Printf("[SUB][AUDIO] source=system")
	}

	startMs := time.Now().UnixMilli()
	var frameIdx int64
	var level float64
	fallbackCtx := context.WithValue(r.captureCtx, subtitleFallbackNotifyKey{}, r.notifyAudioFallback)
	fallbackCtx = context.WithValue(fallbackCtx, subtitleSourceSwitchKey{}, r.resetSilenceForSourceSwitch)
	err := captureSubtitleSource(fallbackCtx, cfg, func(pcm []byte) error {
		select {
		case <-r.captureCtx.Done():
			return context.Canceled
		default:
		}
		raw := pcmLevel(pcm)
		if raw > level {
			level = level*0.35 + raw*0.65
		} else {
			level = level*0.8 + raw*0.2
		}
		r.eng.app.SetOverlayAudioLevel(level)

		now := time.Now()
		r.mu.Lock()
		r.silence.Update(raw, now)
		r.mu.Unlock()

		opusData, encErr := enc.Encode(pcm)
		if encErr != nil {
			return nil
		}
		ts := startMs + frameIdx*int64(frameDuration)
		frameIdx++
		if r.hist.add(opusData, ts) {
			r.dropped.Add(1)
		}
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		log.Printf("[SUB][AUDIO] capture error: %v", err)
		if r.stopRequested() || r.ctx.Err() != nil {
			return
		}
		r.captureFailed.Store(true)
		r.eng.subtitle.deactivate(r)
		r.requestStop(subtitleStatusMicError, tray.OverlayError)
	}
	log.Printf("[SUB][MIC] capture stopped frames=%d dropped=%d", frameIdx, r.dropped.Load())
}

func (r *subtitleRun) finishSession() (string, error) {
	ctx, cancel := context.WithTimeout(r.ctx, subtitleFinishTimeout)
	defer cancel()
	start := time.Now()
	res, err := r.eng.client.FinishSession(ctx)
	log.Printf("[SUB][FINISH] done in %dms err=%v", time.Since(start).Milliseconds(), err)
	return res, err
}

func (r *subtitleRun) loop() {
	if r.ctx.Err() != nil || r.stopRequested() {
		return
	}
	enc, err := opus.NewOpusEncoder(sampleRate, channels, frameDuration)
	if err != nil {
		log.Printf("[SUB] encoder init failed: %v", err)
		r.mu.Lock()
		r.stopping = true
		r.noticeSeq++
		r.noticeText = ""
		r.noticeLevel = 0
		r.baseStatus = subtitleStatusInitError
		r.baseLevel = tray.OverlayError
		r.status = subtitleStatusInitError
		r.level = tray.OverlayError
		r.mu.Unlock()
		r.eng.subtitle.deactivate(r)
		r.eng.app.SetOverlayAudioLevel(0)
		r.eng.app.UpdateSubtitleOverlay(subtitleStatusInitError, "音频编码不可用", tray.OverlayError)
		r.eng.app.SetSubtitleActive(false)
		return
	}
	r.captureStarted.Store(true)
	go r.captureLoop(enc)

	attempt := 0
	nextStart := int64(-1)
	for {
		if r.ctx.Err() != nil || r.stopRequested() {
			return
		}

		// 建连：字幕模式网络失败无限重试，采集与历史缓存不中断。
		for {
			if r.ctx.Err() != nil || r.stopRequested() {
				return
			}
			err := r.eng.client.StartSession(r.stopCtx)
			if err == nil {
				break
			}
			if r.ctx.Err() != nil || r.stopRequested() || r.stopCtx.Err() != nil {
				return
			}
			log.Printf("[SUB][CONN] StartSession failed: %v", err)
			r.setStatusIfNotStopping(subtitleStatusReconnecting, tray.OverlayRecording)
			attempt++
			backoff := subtitle.RetryBackoff(attempt)
			log.Printf("[SUB][RETRY] attempt %d wait %dms: %v", attempt, backoff.Milliseconds(), err)
			r.eng.client.Reset()
			r.eng.prewarm()
			if !sleepCtx(r.stopCtx, backoff) {
				return
			}
		}

		if r.stopRequested() || r.ctx.Err() != nil {
			return
		}
		if r.captureFailed.Load() {
			r.eng.subtitle.deactivate(r)
			r.requestStop(subtitleStatusMicError, tray.OverlayError)
			return
		}

		oldest, next := r.hist.bounds()
		cursor := nextStart
		if cursor < 0 {
			cursor = oldest
		}
		if cursor < oldest {
			cursor = oldest
		}
		nextStart = -1
		cs := &subtitleConnState{
			cursor:         cursor,
			firstOnConn:    true,
			connectedSince: time.Now(),
			replayUntil:    next,
			replaying:      cursor < next,
		}
		r.setStatusIfNotStopping(subtitleStatusListening, tray.OverlayRecording)
		log.Printf("[SUB][CONN] Session ready, pendingFrames=%d", next-cursor)

		switch r.runConnected(cs) {
		case subtitleExitFinish:
			res, ferr := r.finishSession()
			if ferr != nil {
				log.Printf("[SUB][FINISH] error: %v", ferr)
			}
			latest := r.finishCommitText(res)
			r.commitSegment(latest)
			return

		case subtitleExitRotate:
			// 轮换时取消在途旧请求，但保留已完成句译文缓存供新段续接。
			r.cancelTranslationInFlight()
			boundary := cs.cursor
			res, ferr := r.finishSession()
			if ferr != nil {
				log.Printf("[SUB][ROTATE] finish error: %v", ferr)
			}
			latest := r.finishCommitText(res)
			r.commitSegment(latest)
			oldest := r.hist.oldest()
			startAt := subtitle.ReplayStart(boundary, oldest, subtitleReplayFrames)
			nextStart = startAt
			attempt = 0
			log.Printf("[SUB][ROTATE] committed, nextStart=%d replay=%d", startAt, boundary-startAt)
			r.eng.prewarm()
			continue

		case subtitleExitReconnect:
			if cs.gotResult || time.Since(cs.connectedSince) >= subtitleStableConnDuration {
				attempt = 0
			}
			// 重连取消在途翻译请求；源文本缓冲与已完成句译文缓存保留。
			r.cancelTranslationInFlight()
			boundary := cs.cursor
			r.clearProvisional()
			r.commitSegment("")
			oldest := r.hist.oldest()
			nextStart = subtitle.ReplayStart(boundary, oldest, subtitleReplayFrames)
			if r.stopRequested() || r.ctx.Err() != nil {
				return
			}
			r.setStatusIfNotStopping(subtitleStatusReconnecting, tray.OverlayRecording)
			attempt++
			backoff := subtitle.RetryBackoff(attempt)
			log.Printf("[SUB][RETRY] reconnect attempt %d wait %dms: %v", attempt, backoff.Milliseconds(), cs.lastErr)
			r.eng.client.Reset()
			r.eng.prewarm()
			if !sleepCtx(r.stopCtx, backoff) {
				return
			}

		case subtitleExitAbort:
			return
		}
	}
}

type subtitleConnState struct {
	cursor         int64
	firstOnConn    bool
	connectedSince time.Time
	gotResult      bool
	gotFinal       bool
	replayUntil    int64
	replaying      bool
	lastErr        error
}

type subtitleExit int

const (
	subtitleExitFinish subtitleExit = iota
	subtitleExitRotate
	subtitleExitReconnect
	subtitleExitAbort
)

func (r *subtitleRun) handleResult(cs *subtitleConnState, res asr.ASRResult) bool {
	switch res.Type {
	case asr.RespInterimResult, asr.RespFinalResult:
		if res.Text == "" {
			return false
		}
		cs.gotResult = true
		// 实时字幕稳定行只由服务端优化后的整句（extra.nonstream_result 或终稿）驱动；
		// 普通流式中间态仅生成底部临时尾部，绝不进入稳定缓冲/翻译或标记 gotFinal。
		if !res.Optimized && res.Type != asr.RespFinalResult {
			r.applyStreamingResult(res.Text)
			return false
		}
		cs.gotFinal = true
		r.applyOptimizedSegmentResult(res.Text, res.StreamingTail)
	case asr.RespError:
		log.Printf("[SUB][ERR] %s", res.Error)
		cs.lastErr = errors.New(res.Error)
		return true
	}
	return false
}

func (r *subtitleRun) handlePendingResult(cs *subtitleConnState) bool {
	if res, ok := tryClientResult(r.eng.client); ok {
		return r.handleResult(cs, res)
	}
	return false
}

func (r *subtitleRun) runConnected(cs *subtitleConnState) subtitleExit {
	var blockedSince time.Time
	for {
		if r.ctx.Err() != nil {
			return subtitleExitAbort
		}

		for {
			oldest, next := r.hist.bounds()
			if cs.cursor < oldest {
				cs.cursor = oldest
			}
			if cs.cursor >= next {
				break
			}
			f, ok := r.hist.get(cs.cursor)
			if !ok {
				cs.cursor = r.hist.oldest()
				continue
			}
			state := sami.FrameStateMiddle
			if cs.firstOnConn {
				state = sami.FrameStateFirst
				cs.firstOnConn = false
			}
			if err := r.eng.client.SendOpusFrame(f.data, state, f.ts); err != nil {
				if errors.Is(err, asr.ErrSendQueueFull) {
					if blockedSince.IsZero() {
						blockedSince = time.Now()
					}
					if time.Since(blockedSince) > subtitleSendStallTimeout {
						cs.lastErr = fmt.Errorf("send queue stalled: %w", err)
						return subtitleExitReconnect
					}
					if r.handlePendingResult(cs) {
						return subtitleExitReconnect
					}
					if r.stopRequested() {
						return subtitleExitFinish
					}
					if r.ctx.Err() != nil {
						return subtitleExitAbort
					}
					if !sleepCtx(r.ctx, 2*time.Millisecond) {
						return subtitleExitAbort
					}
					continue
				}
				if r.ctx.Err() == nil {
					log.Printf("[SUB][SEND] error: %v", err)
				}
				cs.lastErr = err
				return subtitleExitReconnect
			}
			blockedSince = time.Time{}
			cs.cursor++

			if r.handlePendingResult(cs) {
				return subtitleExitReconnect
			}
			if cs.replaying {
				if cs.cursor >= cs.replayUntil {
					cs.replaying = false
				} else if !sleepCtx(r.ctx, subtitleReplayFrameInterval) {
					return subtitleExitAbort
				}
			}
		}

		if r.stopRequested() {
			if r.captureFinished() && cs.cursor >= r.hist.next() {
				return subtitleExitFinish
			}
		} else if !cs.replaying {
			if rotate, reason := r.shouldRotateSession(time.Now(), cs); rotate {
				log.Printf("[SUB][ROTATE] trigger=%s", reason)
				return subtitleExitRotate
			}
		}

		var captureCh <-chan struct{}
		if !r.captureFinished() {
			captureCh = r.captureDone
		}
		var stopCh <-chan struct{}
		if !r.stopRequested() {
			stopCh = r.stopCh
		}
		select {
		case <-r.ctx.Done():
			return subtitleExitAbort
		case <-stopCh:
		case <-captureCh:
		case <-r.hist.notify:
		case res, ok := <-r.eng.client.Results():
			if !ok {
				cs.lastErr = errors.New("results channel closed")
				return subtitleExitReconnect
			}
			if r.handleResult(cs, res) {
				return subtitleExitReconnect
			}
		}
	}
}

func (r *subtitleRun) captureFinished() bool {
	select {
	case <-r.captureDone:
		return true
	default:
		return false
	}
}

func (r *subtitleRun) stopTime() time.Time {
	if ns := r.stopAt.Load(); ns != 0 {
		return time.Unix(0, ns)
	}
	return time.Now()
}
