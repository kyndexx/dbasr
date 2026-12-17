package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"online_asr_go/asr"
	"online_asr_go/device"
	"online_asr_go/mic"
	"online_asr_go/sami"
	"online_asr_go/store"
	"online_asr_go/tray"
)

const (
	sampleRate    = 16000
	channels      = 1
	frameDuration = 20 // ms

	maxHistoryFrames    = 1500 // 30 秒 @ 20ms，重连时用于补发
	maxAutoRetries      = 3
	replayFrameInterval = 5 * time.Millisecond
)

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

type session struct {
	ctx    context.Context
	cancel context.CancelFunc

	captureCtx    context.Context
	captureCancel context.CancelFunc

	hist *frameHistory

	captureDone chan struct{}
	finishCh    chan struct{}
	finishOnce  sync.Once

	startedAt time.Time
	stopAt    atomic.Int64

	dropped       atomic.Uint64
	captureFailed atomic.Bool
}

func (s *session) abort() {
	s.cancel()
	if s.captureCancel != nil {
		s.captureCancel()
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

func (s *session) stopTime() time.Time {
	if ns := s.stopAt.Load(); ns != 0 {
		return time.Unix(0, ns)
	}
	return time.Now()
}

type engineState int

const (
	stateIdle engineState = iota
	stateStarting
	stateRecording
	stateCanceling
	stateFinishing
)

type Engine struct {
	creds  *device.DeviceCredentials
	app    *tray.App
	client *asr.Client

	mu         sync.Mutex
	state      engineState
	sess       *session
	targetHwnd uintptr
	lastText   string
	gen        uint64

	subtitle subtitleManager
}

func setupLogging() func() {
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds | log.Lshortfile)
	// 默认零文件落地：只有显式开启调试时才写 %TEMP%\doubaoime-debug.log。
	if os.Getenv("DOUBAOIME_DEBUG") != "1" {
		log.SetOutput(io.Discard)
		return func() {}
	}
	logPath := filepath.Join(os.TempDir(), "doubaoime-debug.log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		log.SetOutput(io.Discard)
		return func() {}
	}
	var w io.Writer = f
	if _, err := os.Stderr.Stat(); err == nil {
		w = io.MultiWriter(f, os.Stderr)
	}
	log.SetOutput(w)
	return func() { f.Close() }
}

func main() {
	closeLog := setupLogging()
	defer closeLog()

	if !tray.EnsureSingleInstance("Local\\DoubaoIMEASR") {
		log.Printf("[INIT] already running")
		tray.ShowMessage("豆包语音输入", "程序已在运行中。", false)
		return
	}

	creds, err := loadOrRegister()
	if err != nil {
		log.Printf("[AUTH] init failed: %v", err)
		tray.ShowMessage("豆包语音输入", "初始化设备失败，请检查网络后重试。\n"+err.Error(), true)
		return
	}
	log.Printf("[INIT] DeviceID=%s", creds.DeviceID)

	// 启动时应用已保存的麦克风选择（早于 Engine 创建及任何采集）。
	if id, ok, err := store.LoadInputDeviceID(); err == nil && ok {
		mic.SetPreferredDeviceID(id)
	}

	app := tray.NewApp()
	cfg := asr.DefaultConfig()
	cfg.DeviceID = creds.DeviceID
	cfg.InstallID = creds.InstallID
	cfg.Token = creds.Token
	cfg.AppName = "com.miui.notes"
	cfg.DeviceBrand = "xiaomi"
	cfg.DeviceModel = "Redmi Note 7"
	cfg.OSVersion = "9"

	eng := &Engine{
		creds:  creds,
		app:    app,
		client: asr.NewClient(cfg),
	}
	defer eng.client.Close()
	app.OnStart(eng.onStart)
	app.OnStop(eng.onStop)
	app.OnSubtitleToggle(eng.onSubtitleToggle)

	// 首次启动后台预热连接，不阻塞 UI/热键
	eng.prewarm()

	log.Printf("[READY] 豆包语音输入 - 按热键开始/停止录音")
	if err := app.Run(); err != nil {
		log.Printf("[MAIN] Run() returned: %v", err)
		tray.ShowMessage("豆包语音输入", "程序异常退出：\n"+err.Error(), true)
	}
}

// explicitCredPath 保留可选命令行参数兼容：若显式传入 reg.json 路径，
// 仅只读加载并迁移到注册表，不会回写文件。
func explicitCredPath() string {
	if len(os.Args) > 1 && os.Args[1] != "" {
		return os.Args[1]
	}
	return ""
}

func loadCredentialsFile(path string) (*device.DeviceCredentials, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var c device.DeviceCredentials
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	if c.DeviceID == "" {
		return nil, nil
	}
	if c.Token != device.ASRAppKey {
		c.Token = device.ASRAppKey
	}
	return &c, nil
}

func loadOrRegister() (*device.DeviceCredentials, error) {
	if path := explicitCredPath(); path != "" {
		creds, err := loadCredentialsFile(path)
		if err != nil {
			log.Printf("[AUTH] load %s failed: %v", path, err)
		} else if creds != nil {
			log.Printf("[AUTH] Loaded %s", path)
			if err := store.SaveCredentials(creds); err != nil {
				log.Printf("[AUTH] save credentials to registry failed: %v", err)
			}
			return creds, nil
		}
	}

	creds, ok, err := store.LoadCredentials()
	if err != nil {
		return nil, fmt.Errorf("load credentials: %w", err)
	}
	if ok {
		log.Printf("[AUTH] Loaded from registry")
		return creds, nil
	}

	log.Printf("[AUTH] no credentials in registry, registering...")
	c := device.NewCredentials()
	if err := c.Register(); err != nil {
		return nil, err
	}
	if err := c.GetToken(); err != nil {
		return nil, err
	}
	if err := store.SaveCredentials(c); err != nil {
		return nil, fmt.Errorf("save credentials: %w", err)
	}
	log.Printf("[AUTH] Registered! DeviceID=%s", c.DeviceID)
	return c, nil
}

func (eng *Engine) prewarm() {
	if eng.client == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		eng.client.Warmup(ctx)
	}()
}

func (eng *Engine) onStart() {
	eng.mu.Lock()
	if eng.state != stateIdle || eng.subtitle.isBusy() {
		eng.mu.Unlock()
		eng.app.ResetRecording()
		return
	}
	target := tray.GetForegroundWindow()
	ctx, cancel := context.WithCancel(context.Background())
	captureCtx, captureCancel := context.WithCancel(context.Background())
	s := &session{
		ctx:           ctx,
		cancel:        cancel,
		captureCtx:    captureCtx,
		captureCancel: captureCancel,
		hist:          newFrameHistory(),
		captureDone:   make(chan struct{}),
		finishCh:      make(chan struct{}),
		startedAt:     time.Now(),
	}
	eng.state = stateStarting
	eng.sess = s
	eng.targetHwnd = target
	eng.lastText = ""
	eng.gen++
	gen := eng.gen
	// 热键按下立即显示悬浮窗，随后采集与建连并行
	eng.app.ShowOverlayAt("正在准备…", "请稍候…", tray.OverlayPreparing, target)
	eng.mu.Unlock()
	log.Printf("[START] targetHwnd=%d gen=%d", target, gen)
	go eng.startSession(s)
}

func (eng *Engine) onStop() {
	eng.mu.Lock()
	switch eng.state {
	case stateStarting:
		eng.state = stateCanceling
		if eng.sess != nil {
			eng.sess.abort()
		}
		eng.mu.Unlock()
		log.Printf("[STOP] canceling startup")
	case stateRecording:
		eng.state = stateFinishing
		s := eng.sess
		text := eng.lastText
		if text == "" {
			text = "正在处理语音…"
		}
		eng.app.UpdateOverlay("识别中…", text, tray.OverlayWorking)
		if s != nil {
			s.stopAt.Store(time.Now().UnixNano())
			s.captureCancel()
			s.requestFinish()
		}
		eng.mu.Unlock()
		eng.app.SetOverlayAudioLevel(0)
		log.Printf("[STOP] Ending ASR...")
	default:
		eng.mu.Unlock()
	}
}

func (eng *Engine) startSession(s *session) {
	enc, err := asr.NewOpusEncoder(sampleRate, channels, frameDuration)
	if err != nil {
		s.abort()
		close(s.captureDone)
		eng.failStart(s, "初始化失败", "音频编码不可用", false, err)
		return
	}
	if s.captureCtx.Err() != nil {
		enc.Close()
		close(s.captureDone)
		eng.failStart(s, "已取消", "", true, nil)
		return
	}

	// 先启动采集，把建连/重连期间的语音缓存下来，避免吞掉开头
	go eng.captureLoop(s, enc)
	eng.runSession(s)
}

// pcmLevel 从 16-bit 单声道 PCM 计算 0..1 电平（带增益，无额外分配）。
func pcmLevel(pcm []byte) float64 {
	n := len(pcm) &^ 1
	if n == 0 {
		return 0
	}
	var sum float64
	for i := 0; i < n; i += 2 {
		v := int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8)
		x := float64(v) / 32768.0
		sum += x * x
	}
	rms := math.Sqrt(sum / float64(n/2))
	level := rms * 4.0
	if level > 1 {
		level = 1
	}
	return level
}

func (eng *Engine) captureLoop(s *session, enc *asr.OpusEncoder) {
	defer func() {
		enc.Close()
		close(s.captureDone)
		eng.app.SetOverlayAudioLevel(0)
	}()

	startMs := time.Now().UnixMilli()
	var frameIdx int64
	var level float64
	err := mic.CaptureRecord(s.captureCtx, sampleRate, channels, frameDuration, func(pcm []byte) error {
		select {
		case <-s.captureCtx.Done():
			return context.Canceled
		default:
		}
		raw := pcmLevel(pcm)
		if raw > level {
			level = level*0.35 + raw*0.65
		} else {
			level = level*0.8 + raw*0.2
		}
		eng.app.SetOverlayAudioLevel(level)

		opusData, encErr := enc.Encode(pcm)
		if encErr != nil {
			return nil // skip bad frame
		}
		ts := startMs + frameIdx*int64(frameDuration)
		frameIdx++
		if s.hist.add(opusData, ts) {
			s.dropped.Add(1)
		}
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		log.Printf("[MIC] capture error: %v", err)
		s.captureFailed.Store(true)
		eng.app.SetOverlayStatus("麦克风异常", tray.OverlayError)
	}
	log.Printf("[MIC] capture stopped frames=%d dropped=%d", frameIdx, s.dropped.Load())
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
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

func tryClientResult(client *asr.Client) (asr.ASRResult, bool) {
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

func (eng *Engine) sessionStage(s *session) engineState {
	eng.mu.Lock()
	defer eng.mu.Unlock()
	if eng.sess != s {
		return stateIdle
	}
	return eng.state
}

func (eng *Engine) markReady(s *session) bool {
	eng.mu.Lock()
	if eng.sess != s || eng.state != stateStarting {
		eng.mu.Unlock()
		return false
	}
	eng.state = stateRecording
	eng.app.UpdateOverlay("录音中", "请开始说话…", tray.OverlayRecording)
	eng.app.SetOverlayFinishable(true)
	eng.mu.Unlock()
	log.Printf("[LATENCY] hotkey->SessionReady=%dms", time.Since(s.startedAt).Milliseconds())
	log.Printf("[OVERLAY] Shown")
	return true
}

func (eng *Engine) showReconnectStatus(s *session) {
	eng.mu.Lock()
	st := eng.state
	active := eng.sess == s
	eng.mu.Unlock()
	if !active {
		return
	}
	switch st {
	case stateStarting:
		eng.app.SetOverlayStatus("网络波动，正在重连…", tray.OverlayPreparing)
	case stateRecording:
		eng.app.SetOverlayStatus("网络波动，正在重连…", tray.OverlayRecording)
	case stateFinishing:
		eng.app.SetOverlayStatus("网络波动，正在重连…", tray.OverlayWorking)
	}
}

func (eng *Engine) showReconnectedStatus(s *session) {
	eng.mu.Lock()
	st := eng.state
	active := eng.sess == s
	failed := s.captureFailed.Load()
	eng.mu.Unlock()
	if !active {
		return
	}
	switch st {
	case stateRecording:
		if failed {
			eng.app.SetOverlayStatus("麦克风异常", tray.OverlayError)
		} else {
			eng.app.SetOverlayStatus("录音中", tray.OverlayRecording)
		}
	case stateFinishing:
		eng.app.SetOverlayStatus("识别中…", tray.OverlayWorking)
	}
}

func (eng *Engine) handleResult(s *session, r asr.ASRResult) bool {
	switch r.Type {
	case asr.RespInterimResult, asr.RespFinalResult:
		if r.Text == "" {
			return false
		}
		eng.mu.Lock()
		if eng.sess == s {
			eng.lastText = r.Text
		}
		eng.mu.Unlock()
		eng.app.SetOverlayText(r.Text)
	case asr.RespError:
		log.Printf("[ERR] %s", r.Error)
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

func (eng *Engine) connectedLoop(s *session, cs *connState) connExit {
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
			if err := eng.client.SendOpusFrame(f.data, state, f.ts); err != nil {
				if errors.Is(err, asr.ErrSendQueueFull) {
					if blockedSince.IsZero() {
						blockedSince = time.Now()
					}
					if time.Since(blockedSince) > 6*time.Second {
						cs.lastErr = fmt.Errorf("send queue stalled: %w", err)
						return exitReconnect
					}
					if r, ok := tryClientResult(eng.client); ok {
						if r.Type == asr.RespInterimResult || r.Type == asr.RespFinalResult {
							if r.Text != "" {
								cs.gotResult = true
							}
						}
						if eng.handleResult(s, r) {
							cs.lastErr = errors.New(r.Error)
							return exitReconnect
						}
					}
					if !sleepCtx(s.ctx, 2*time.Millisecond) {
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

			if r, ok := tryClientResult(eng.client); ok {
				if r.Type == asr.RespInterimResult || r.Type == asr.RespFinalResult {
					if r.Text != "" {
						cs.gotResult = true
					}
				}
				if eng.handleResult(s, r) {
					cs.lastErr = errors.New(r.Error)
					return exitReconnect
				}
			}

			if cs.replaying {
				if cs.cursor >= cs.replayUntil {
					cs.replaying = false
				} else if !sleepCtx(s.ctx, replayFrameInterval) {
					cs.lastErr = s.ctx.Err()
					return exitAbort
				}
			}
		}

		// 停止且采集已结束、历史帧已全部补发完毕 -> 进入 FinishSession
		if s.finishRequested() && s.captureFinished() && cs.cursor >= s.hist.next() {
			// 先消费掉已到达的结果/错误，避免连接在 FinishSession 前已失效却被漏检
			for {
				r, ok := tryClientResult(eng.client)
				if !ok {
					break
				}
				if r.Type == asr.RespInterimResult || r.Type == asr.RespFinalResult {
					if r.Text != "" {
						cs.gotResult = true
					}
				}
				if eng.handleResult(s, r) {
					cs.lastErr = errors.New(r.Error)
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
		case r, ok := <-eng.client.Results():
			if !ok {
				cs.lastErr = errors.New("results channel closed")
				return exitReconnect
			}
			if r.Type == asr.RespInterimResult || r.Type == asr.RespFinalResult {
				if r.Text != "" {
					cs.gotResult = true
				}
			}
			if eng.handleResult(s, r) {
				cs.lastErr = errors.New(r.Error)
				return exitReconnect
			}
		}
	}
}

func (eng *Engine) retryOrExhaust(s *session, everReady bool, retries *int, lastErr error) bool {
	stage := eng.sessionStage(s)
	if stage == stateCanceling || s.ctx.Err() != nil {
		eng.failStart(s, "已取消", "", true, lastErr)
		return false
	}
	if *retries >= maxAutoRetries {
		eng.handleFailureExhausted(s, everReady, lastErr)
		return false
	}
	*retries++
	eng.showReconnectStatus(s)
	backoff := retryBackoff(*retries)
	log.Printf("[RETRY] attempt %d/%d in %dms: %v", *retries, maxAutoRetries, backoff.Milliseconds(), lastErr)
	if !sleepCtx(s.ctx, backoff) {
		if !everReady {
			eng.failStart(s, "已取消", "", true, s.ctx.Err())
		} else {
			eng.handleFailureExhausted(s, everReady, s.ctx.Err())
		}
		return false
	}
	return true
}

func (eng *Engine) handleFailureExhausted(s *session, everReady bool, lastErr error) {
	if !everReady {
		eng.failStart(s, "连接失败", "无法连接语音服务，请重试", false, lastErr)
		return
	}
	log.Printf("[RETRY] giving up after %d retries: %v", maxAutoRetries, lastErr)
	if s.stopAt.Load() == 0 {
		s.stopAt.Store(time.Now().UnixNano())
	}
	s.captureCancel()
	if s.captureDone != nil {
		<-s.captureDone
	}
	eng.completeSession(s, "", lastErr)
}

func (eng *Engine) runSession(s *session) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[PANIC] runSession: %v", r)
			eng.app.SetOverlayAudioLevel(0)
			s.abort()
			if s.captureDone != nil {
				select {
				case <-s.captureDone:
				case <-time.After(500 * time.Millisecond):
				}
			}
			eng.mu.Lock()
			if eng.sess == s {
				eng.sess = nil
				eng.state = stateIdle
			}
			eng.app.ResetRecording()
			eng.app.HideOverlay()
			eng.mu.Unlock()
			eng.prewarm()
		}
	}()

	retries := 0
	everReady := false
	var lastErr error
	for {
		if s.ctx.Err() != nil {
			if !everReady {
				eng.failStart(s, "已取消", "", true, s.ctx.Err())
			} else {
				eng.completeSession(s, "", s.ctx.Err())
			}
			return
		}
		if eng.sessionStage(s) == stateCanceling {
			eng.failStart(s, "已取消", "", true, nil)
			return
		}

		connectStart := time.Now()
		if err := eng.client.StartSession(s.ctx); err != nil {
			if s.ctx.Err() != nil || eng.sessionStage(s) == stateCanceling {
				eng.failStart(s, "已取消", "", true, err)
				return
			}
			lastErr = err
			log.Printf("[CONN] StartSession failed: %v", err)
			if !eng.retryOrExhaust(s, everReady, &retries, lastErr) {
				return
			}
			continue
		}

		if !everReady {
			if s.captureFailed.Load() {
				eng.client.Reset()
				s.abort()
				eng.failStart(s, "麦克风不可用", "请检查麦克风设备和权限", false, nil)
				return
			}
			if !eng.markReady(s) {
				eng.client.Reset()
				s.abort()
				eng.failStart(s, "已取消", "", true, nil)
				return
			}
			everReady = true
		} else {
			eng.showReconnectedStatus(s)
			log.Printf("[CONN] Reconnected in %dms", time.Since(connectStart).Milliseconds())
		}

		oldest, next := s.hist.bounds()
		cs := &connState{
			cursor:         oldest,
			firstOnConn:    true,
			connectedSince: time.Now(),
			replayUntil:    next,
			replaying:      oldest < next,
		}
		log.Printf("[CONN] Session ready, pendingFrames=%d", next-oldest)

		exit := eng.connectedLoop(s, cs)
		switch exit {
		case exitFinish:
			stopAt := s.stopTime()
			log.Printf("[LATENCY] stop->FinishSession=%dms", time.Since(stopAt).Milliseconds())
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			finishStart := time.Now()
			res, err := eng.client.FinishSession(ctx)
			cancel()
			if err != nil {
				log.Printf("[FINISH] error: %v", err)
			}
			if err != nil && res == "" && s.ctx.Err() == nil {
				// 收尾阶段连接失效：重连、补发历史音频后再 FinishSession
				lastErr = err
				if eng.retryOrExhaust(s, everReady, &retries, lastErr) {
					continue
				}
				return
			}
			log.Printf("[LATENCY] stop->FinishSessionDone=%dms (finish=%dms)",
				time.Since(stopAt).Milliseconds(), time.Since(finishStart).Milliseconds())
			eng.completeSession(s, res, err)
			return

		case exitAbort:
			if !everReady {
				eng.failStart(s, "已取消", "", true, cs.lastErr)
			} else {
				s.captureCancel()
				if s.captureDone != nil {
					<-s.captureDone
				}
				eng.completeSession(s, "", cs.lastErr)
			}
			return

		case exitReconnect:
			lastErr = cs.lastErr
			if lastErr == nil {
				lastErr = errors.New("connection lost")
			}
			if cs.gotResult || time.Since(cs.connectedSince) >= 5*time.Second {
				retries = 0
			}
			log.Printf("[CONN] Session connection lost: %v", lastErr)
			if !eng.retryOrExhaust(s, everReady, &retries, lastErr) {
				return
			}
		}
	}
}

func (eng *Engine) failStart(s *session, status, detail string, canceled bool, cause error) {
	if cause != nil {
		log.Printf("[ERR] %s: %v", status, cause)
	}
	canceled = canceled || errors.Is(cause, context.Canceled) || s.ctx.Err() != nil
	eng.app.SetOverlayAudioLevel(0)
	s.abort()
	if s.captureDone != nil {
		<-s.captureDone
	}

	eng.mu.Lock()
	if eng.sess == s {
		eng.sess = nil
		eng.state = stateIdle
	}
	gen := eng.gen
	if canceled {
		eng.app.HideOverlay()
	} else {
		eng.app.UpdateOverlay(status, detail, tray.OverlayError)
	}
	eng.app.ResetRecording()
	eng.mu.Unlock()
	if !canceled {
		eng.scheduleHide(gen, 2600*time.Millisecond)
	}
	eng.prewarm()
}

type deliveryOutcome int

const (
	deliveryInserted deliveryOutcome = iota
	deliveryCopiedToast
	deliveryCopiedOverlayWarning
	deliveryCopyFailed
	deliveryError
	deliveryNoSpeech
)

type deliveryPlan struct {
	outcome          deliveryOutcome
	overlayStatus    string
	overlayText      string
	overlayLevel     tray.OverlayLevel
	overlayDelay     time.Duration
	skipScheduleHide bool
}

type deliveryOps struct {
	foreground         func() uintptr
	send               func(text string, target uintptr) (tray.InputResult, string)
	copyClipboard      func(text string) error
	setLastResult      func(text string)
	toastAvailable     func() bool
	hideOverlay        func()
	showClipboardToast func(reason string, anchor uintptr) bool
}

// deliverDictationResult 是 completeSession 的纯决策/效果编排入口。
// 所有副作用通过 ops 注入，便于单测覆盖各失败与回退路径。
func deliverDictationResult(result string, finishErr error, target uintptr, ops deliveryOps) deliveryPlan {
	const defaultOverlayDelay = 1600 * time.Millisecond
	if result == "" {
		if finishErr != nil {
			return deliveryPlan{
				outcome:       deliveryError,
				overlayStatus: "识别失败",
				overlayText:   "请检查网络后重试",
				overlayLevel:  tray.OverlayError,
				overlayDelay:  defaultOverlayDelay,
			}
		}
		return deliveryPlan{
			outcome:       deliveryNoSpeech,
			overlayStatus: "未识别到语音",
			overlayText:   "请靠近麦克风重试",
			overlayLevel:  tray.OverlayWarning,
			overlayDelay:  defaultOverlayDelay,
		}
	}

	// 任何非空最终结果都先更新“上次结果”，复制/输入失败后仍可从托盘手动复制。
	if ops.setLastResult != nil {
		ops.setLastResult(result)
	}

	fg := uintptr(0)
	if ops.foreground != nil {
		fg = ops.foreground()
	}

	inserted := false
	reason := ""
	if target != 0 && fg == target {
		if ops.send != nil {
			res, r := ops.send(result, target)
			if res == tray.InputInserted {
				inserted = true
			} else {
				reason = r
			}
		} else {
			reason = tray.InputFailPaste
		}
	} else if target != 0 {
		reason = tray.InputFailWindowChanged
	}

	if inserted {
		return deliveryPlan{
			outcome:       deliveryInserted,
			overlayStatus: "已输入",
			overlayText:   result,
			overlayLevel:  tray.OverlaySuccess,
			overlayDelay:  800 * time.Millisecond,
		}
	}

	copyErr := errors.New("clipboard helper unavailable")
	if ops.copyClipboard != nil {
		copyErr = ops.copyClipboard(result)
	}
	if copyErr == nil {
		if ops.toastAvailable != nil && ops.toastAvailable() {
			// 先隐藏听写悬浮窗（含完成按钮），再显示 Toast，避免重复提示与窗口叠加。
			if ops.hideOverlay != nil {
				ops.hideOverlay()
			}
			if ops.showClipboardToast != nil && ops.showClipboardToast(reason, fg) {
				return deliveryPlan{outcome: deliveryCopiedToast, skipScheduleHide: true}
			}
			// Toast 入队失败：回退到悬浮窗警告（UpdateOverlay 会重新显示悬浮窗）。
		}
		status := "已复制到剪贴板"
		switch reason {
		case tray.InputFailWindowChanged:
			status = "窗口已切换"
		case tray.InputFailPaste:
			status = "无法粘贴"
		}
		return deliveryPlan{
			outcome:       deliveryCopiedOverlayWarning,
			overlayStatus: status,
			overlayText:   "结果已复制到剪贴板",
			overlayLevel:  tray.OverlayWarning,
			overlayDelay:  defaultOverlayDelay,
		}
	}

	detail := "无法写入剪贴板"
	if reason == tray.InputFailPaste {
		detail = "请检查目标窗口权限"
	}
	return deliveryPlan{
		outcome:       deliveryCopyFailed,
		overlayStatus: "输入失败",
		overlayText:   detail,
		overlayLevel:  tray.OverlayError,
		overlayDelay:  defaultOverlayDelay,
	}
}

func (eng *Engine) completeSession(s *session, res string, err error) {
	eng.mu.Lock()
	if eng.sess != s {
		eng.mu.Unlock()
		return
	}
	if eng.state == stateRecording {
		eng.state = stateFinishing
	}
	text := eng.lastText
	target := eng.targetHwnd
	eng.mu.Unlock()

	// 确保采集已停止、电平归零
	s.cancel()
	if s.captureCancel != nil {
		s.captureCancel()
	}
	if s.captureDone != nil {
		<-s.captureDone
	}
	eng.app.SetOverlayAudioLevel(0)

	if res != "" {
		log.Printf("[FINISH] result %d chars", len([]rune(res)))
	}
	result := res
	if result == "" {
		result = text
	}
	stopAt := s.stopTime()

	plan := deliverDictationResult(result, err, target, deliveryOps{
		foreground:         tray.GetForegroundWindow,
		send:               tray.SendTextToTarget,
		copyClipboard:      tray.CopyToClipboard,
		setLastResult:      eng.app.SetLastResult,
		toastAvailable:     eng.app.ToastAvailable,
		hideOverlay:        eng.app.HideOverlay,
		showClipboardToast: eng.app.ShowClipboardToast,
	})
	if plan.overlayStatus != "" {
		eng.app.UpdateOverlay(plan.overlayStatus, plan.overlayText, plan.overlayLevel)
	}
	log.Printf("[LATENCY] stop->SendText done=%dms", time.Since(stopAt).Milliseconds())

	// 在回到 idle 之前清理旧连接，避免与紧接着的新会话竞争
	eng.client.Reset()
	eng.mu.Lock()
	if eng.sess == s {
		eng.sess = nil
		eng.state = stateIdle
	}
	gen := eng.gen
	eng.app.ResetRecording()
	eng.mu.Unlock()
	if !plan.skipScheduleHide {
		eng.scheduleHide(gen, plan.overlayDelay)
	}
	eng.prewarm()
}

func (eng *Engine) scheduleHide(gen uint64, delay time.Duration) {
	go func() {
		time.Sleep(delay)
		eng.mu.Lock()
		if eng.state == stateIdle && eng.gen == gen && !eng.subtitle.isBusy() {
			eng.app.HideOverlay()
			eng.app.SetOverlayAudioLevel(0)
		}
		eng.mu.Unlock()
	}()
}
