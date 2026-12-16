package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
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
)

type audioFrame struct {
	data []byte
	ts   int64
}

type session struct {
	ctx    context.Context
	cancel context.CancelFunc

	audioCh       chan audioFrame
	captureDone   chan struct{}
	listenerDone  chan struct{}
	senderDone    chan struct{}
	dropped       atomic.Uint64
	captureFailed atomic.Bool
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
	app.OnStart(eng.onStart)
	app.OnStop(eng.onStop)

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

func (eng *Engine) onStart() {
	eng.mu.Lock()
	if eng.state != stateIdle {
		eng.mu.Unlock()
		eng.app.ResetRecording()
		return
	}
	target := tray.GetForegroundWindow()
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{ctx: ctx, cancel: cancel}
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
			eng.sess.cancel()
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
		eng.mu.Unlock()
		log.Printf("[STOP] Ending ASR...")
		go eng.finishSession(s)
	default:
		eng.mu.Unlock()
	}
}

func (eng *Engine) startSession(s *session) {
	s.audioCh = make(chan audioFrame, 256) // 约 5 秒开头音频缓冲
	s.captureDone = make(chan struct{})
	enc, err := asr.NewOpusEncoder(sampleRate, channels, frameDuration)
	if err != nil {
		close(s.audioCh)
		close(s.captureDone)
		eng.failStart(s, "初始化失败", "音频编码不可用", false, err)
		return
	}

	// 先启动采集，把建连期间的语音缓存下来，避免吞掉开头
	go eng.captureLoop(s, enc)

	log.Printf("[CONNECT] Starting session...")
	if err := eng.client.StartSession(s.ctx); err != nil {
		eng.failStart(s, "连接失败", "无法连接语音服务，请重试", errors.Is(err, context.Canceled), err)
		return
	}

	eng.mu.Lock()
	if eng.state != stateStarting || eng.sess != s {
		eng.mu.Unlock()
		s.cancel()
		eng.failStart(s, "已取消", "", true, nil)
		return
	}
	if s.captureFailed.Load() {
		eng.mu.Unlock()
		s.cancel()
		eng.failStart(s, "麦克风不可用", "请检查麦克风设备和权限", false, nil)
		return
	}
	s.listenerDone = make(chan struct{})
	s.senderDone = make(chan struct{})
	eng.state = stateRecording
	eng.app.UpdateOverlay("录音中", "请开始说话…", tray.OverlayRecording)
	go eng.listenLoop(s)
	go eng.sendLoop(s)
	eng.mu.Unlock()
	log.Printf("[OVERLAY] Shown")
}

func (eng *Engine) failStart(s *session, status, detail string, canceled bool, cause error) {
	if cause != nil {
		log.Printf("[ERR] %s: %v", status, cause)
	}
	canceled = canceled || errors.Is(cause, context.Canceled) || s.ctx.Err() != nil
	s.cancel()
	if s.listenerDone != nil {
		<-s.listenerDone
	}
	if s.captureDone != nil {
		<-s.captureDone
	}
	if s.senderDone != nil {
		<-s.senderDone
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
	eng.mu.Unlock()
	eng.app.ResetRecording()
	if !canceled {
		eng.scheduleHide(gen, 2600*time.Millisecond)
	}
}

func (eng *Engine) captureLoop(s *session, enc *asr.OpusEncoder) {
	defer func() {
		enc.Close()
		close(s.audioCh)
		close(s.captureDone)
	}()

	startMs := time.Now().UnixMilli()
	var frameIdx int64
	err := mic.CaptureRecord(s.ctx, sampleRate, channels, frameDuration, func(pcm []byte) error {
		select {
		case <-s.ctx.Done():
			return context.Canceled
		default:
		}
		opusData, encErr := enc.Encode(pcm)
		if encErr != nil {
			return nil // skip bad frame
		}
		ts := startMs + frameIdx*int64(frameDuration)
		frameIdx++
		f := audioFrame{data: opusData, ts: ts}
		select {
		case s.audioCh <- f:
		default:
			// 队列满时丢最旧帧，保证延迟不累积
			s.dropped.Add(1)
			select {
			case <-s.audioCh:
			default:
			}
			select {
			case s.audioCh <- f:
			default:
			}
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

func (eng *Engine) sendLoop(s *session) {
	defer close(s.senderDone)
	first := true
	for frame := range s.audioCh {
		state := sami.FrameStateMiddle
		if first {
			state = sami.FrameStateFirst
			first = false
		}
		if err := eng.client.SendOpusFrame(frame.data, state, frame.ts); err != nil {
			if errors.Is(err, asr.ErrSendQueueFull) {
				s.dropped.Add(1)
				continue
			}
			if s.ctx.Err() == nil {
				log.Printf("[SEND] error: %v", err)
			}
		}
	}
}

func (eng *Engine) listenLoop(s *session) {
	defer close(s.listenerDone)
	for {
		select {
		case <-s.ctx.Done():
			return
		case r, ok := <-eng.client.Results():
			if !ok {
				return
			}
			switch r.Type {
			case asr.RespInterimResult:
				if r.Text == "" {
					continue
				}
				eng.mu.Lock()
				if eng.sess == s {
					eng.lastText = r.Text
				}
				eng.mu.Unlock()
				eng.app.SetOverlayText(r.Text)
			case asr.RespFinalResult:
				if r.Text == "" {
					continue
				}
				eng.mu.Lock()
				if eng.sess == s {
					eng.lastText = r.Text
				}
				eng.mu.Unlock()
				eng.app.SetOverlayText(r.Text)
			case asr.RespError:
				log.Printf("[ERR] %s", r.Error)
				eng.app.SetOverlayStatus("连接异常", tray.OverlayError)
			}
		}
	}
}

func (eng *Engine) finishSession(s *session) {
	if s == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[PANIC] finishSession: %v", r)
			eng.mu.Lock()
			if eng.sess == s {
				eng.sess = nil
				eng.state = stateIdle
			}
			eng.mu.Unlock()
			eng.app.ResetRecording()
			eng.app.HideOverlay()
		}
	}()

	// 停止采集和监听，并等待最后几帧全部发送完
	s.cancel()
	if s.listenerDone != nil {
		<-s.listenerDone
	}
	if s.captureDone != nil {
		<-s.captureDone
	}
	if s.senderDone != nil {
		<-s.senderDone
	}

	var result string
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	res, err := eng.client.FinishSession(ctx)
	cancel()
	if err != nil {
		log.Printf("[FINISH] error: %v", err)
	}
	if res != "" {
		result = res
		log.Printf("[FINISH] result %d chars", len([]rune(res)))
	}

	eng.mu.Lock()
	text := eng.lastText
	target := eng.targetHwnd
	eng.mu.Unlock()
	if result == "" {
		result = text
	}

	delay := 1600 * time.Millisecond
	if result != "" {
		if target != 0 && tray.GetForegroundWindow() != target {
			if cerr := tray.CopyToClipboard(result); cerr == nil {
				eng.app.UpdateOverlay("窗口已切换", "结果已复制到剪贴板", tray.OverlayWarning)
			} else {
				eng.app.UpdateOverlay("输入失败", "无法写入剪贴板", tray.OverlayError)
			}
		} else if serr := tray.SendText(result); serr != nil {
			if cerr := tray.CopyToClipboard(result); cerr == nil {
				eng.app.UpdateOverlay("无法粘贴", "结果已复制到剪贴板", tray.OverlayWarning)
			} else {
				eng.app.UpdateOverlay("输入失败", "请检查目标窗口权限", tray.OverlayError)
			}
		} else {
			eng.app.SetLastResult(result)
			eng.app.UpdateOverlay("已输入", result, tray.OverlaySuccess)
			delay = 800 * time.Millisecond
		}
	} else if err != nil {
		eng.app.UpdateOverlay("识别失败", "请检查网络后重试", tray.OverlayError)
	} else {
		eng.app.UpdateOverlay("未识别到语音", "请靠近麦克风重试", tray.OverlayWarning)
	}

	eng.mu.Lock()
	if eng.sess == s {
		eng.sess = nil
		eng.state = stateIdle
	}
	gen := eng.gen
	eng.mu.Unlock()
	eng.app.ResetRecording()
	eng.scheduleHide(gen, delay)
}

func (eng *Engine) scheduleHide(gen uint64, delay time.Duration) {
	go func() {
		time.Sleep(delay)
		eng.mu.Lock()
		if eng.state == stateIdle && eng.gen == gen {
			eng.app.HideOverlay()
		}
		eng.mu.Unlock()
	}()
}
