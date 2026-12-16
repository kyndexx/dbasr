package main

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"sync"
	"time"

	"online_asr_go/asr"
	"online_asr_go/device"
	"online_asr_go/mic"
	"online_asr_go/sami"
	"online_asr_go/tray"
)

const (
	sampleRate    = 16000
	channels      = 1
	frameDuration = 20 // ms
)

type Engine struct {
	creds *device.DeviceCredentials
	app   *tray.App

	mu           sync.Mutex
	running      bool
	targetHwnd   uintptr // foreground window when hotkey pressed
	cancel       context.CancelFunc
	client       *asr.Client
	opusEnc      *asr.OpusEncoder
	finalText    string
	listenerDone chan struct{}
}

func main() {
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds | log.Lshortfile)

	credPath := "reg.json"
	if len(os.Args) > 1 {
		credPath = os.Args[1]
	}

	creds := loadOrRegister(credPath)
	log.Printf("[INIT] DeviceID=%s Token=%s...", creds.DeviceID, creds.Token[:min(8, len(creds.Token))])

	eng := &Engine{creds: creds}
	app := tray.NewApp()
	eng.app = app

	// Create persistent ASR client (connection stays alive between sessions)
	cfg := asr.DefaultConfig()
	cfg.DeviceID = eng.creds.DeviceID
	cfg.InstallID = eng.creds.InstallID
	cfg.Token = eng.creds.Token
	cfg.AppName = "com.miui.notes"
	cfg.DeviceBrand = "xiaomi"
	cfg.DeviceModel = "Redmi Note 7"
	cfg.OSVersion = "9"

	persistentClient := asr.NewClient(cfg)
	eng.mu.Lock()
	eng.client = persistentClient
	eng.mu.Unlock()

	// Connect at startup (persistent WebSocket, ~3s delay on first use, then instant)
	ctx := context.Background()
	log.Printf("[INIT] Establishing persistent WebSocket connection...")
	if err := persistentClient.EnsureConnected(ctx); err != nil {
		log.Printf("[WARN] Initial connection failed: %v (will retry on use)", err)
	} else {
		log.Printf("[INIT] Persistent connection established")
	}

	app.OnStart(func() {
		eng.mu.Lock()
		if eng.running {
			eng.mu.Unlock()
			log.Printf("[SKIP] already running")
			return
		}
		eng.running = true
		eng.mu.Unlock()

		// Capture the foreground window NOW (before any overlay)
		eng.targetHwnd = tray.GetForegroundWindow()
		log.Printf("[START] targetHwnd=%d", eng.targetHwnd)

		go eng.beginASR()
	})

	app.OnStop(func() {
		go eng.endASR()
	})

	log.Printf("[READY] 豆包语音输入 - Alt+H 录音")
	if err := app.Run(); err != nil {
		log.Printf("[MAIN] Run() returned: %v", err)
		log.Printf("[MAIN] Program will exit now")
		log.Fatalf("Run: %v", err)
	}
}

func loadOrRegister(path string) *device.DeviceCredentials {
	if data, err := os.ReadFile(path); err == nil {
		var c device.DeviceCredentials
		if json.Unmarshal(data, &c) == nil && c.DeviceID != "" {
			if c.Token != device.ASRAppKey {
				// 兼容旧 reg.json：里面可能是 settings 接口下发的旧 app_key，
				// 现在会导致 50700000 service discovery failure，统一迁移到固定 key。
				c.Token = device.ASRAppKey
				if updated, err := json.MarshalIndent(&c, "", "  "); err == nil {
					os.WriteFile(path, updated, 0644)
				}
			}
			log.Printf("[AUTH] Loaded %s", path)
			return &c
		}
	}
	log.Printf("[AUTH] %s not found, registering...", path)
	c := device.NewCredentials()
	if err := c.Register(); err != nil {
		log.Fatalf("Register: %v", err)
	}
	if err := c.GetToken(); err != nil {
		log.Fatalf("GetToken: %v", err)
	}
	data, _ := json.MarshalIndent(c, "", "  ")
	os.WriteFile(path, data, 0644)
	log.Printf("[AUTH] Registered! DeviceID=%s Token=%s...", c.DeviceID, c.Token[:min(8, len(c.Token))])
	return c
}

func (eng *Engine) beginASR() {
	// Reset previous result immediately
	eng.mu.Lock()
	eng.finalText = ""
	eng.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	eng.mu.Lock()
	eng.cancel = cancel
	eng.mu.Unlock()

	enc, err := asr.NewOpusEncoder(sampleRate, channels, frameDuration)
	if err != nil {
		log.Printf("[ERR] Opus init: %v", err)
		eng.cleanup()
		eng.app.HideOverlay()
		// Reset recording state so hotkey stays in sync
		eng.app.ResetRecording()
		return
	}
	eng.mu.Lock()
	eng.opusEnc = enc
	eng.mu.Unlock()

	eng.mu.Lock()
	client := eng.client
	eng.mu.Unlock()

	if client == nil {
		log.Printf("[ERR] No client available")
		eng.cleanup()
		eng.app.HideOverlay()
		// Reset recording state so hotkey stays in sync
		eng.app.ResetRecording()
		return
	}

	// Reconnect if needed, then start session
	if err := client.EnsureConnected(ctx); err != nil {
		log.Printf("[ERR] Connect: %v", err)
		eng.cleanup()
		eng.app.HideOverlay()
		// Reset recording state so hotkey stays in sync
		eng.app.ResetRecording()
		return
	}
	log.Printf("[CONNECT] Starting session...")
	if err := client.StartSession(ctx); err != nil {
		log.Printf("[ERR] Session: %v", err)
		eng.cleanup()
		eng.app.HideOverlay()
		// Reset recording state so hotkey stays in sync
		eng.app.ResetRecording()
		return
	}

	// WebSocket is ready! Now show the overlay
	eng.app.ShowOverlay("🎤 录音中...")
	log.Printf("[OVERLAY] Shown")

	frameCount := 0

	// Start mic capture in background
	go func() {
		err := mic.SimpleCaptureRecord(sampleRate, channels, frameDuration, 300,
			func(pcm []byte) error {
				select {
				case <-ctx.Done():
					return context.Canceled
				default:
				}
				opusData, err := enc.Encode(pcm)
				if err != nil {
					return nil // skip bad frames
				}
				state := sami.FrameStateMiddle
				if frameCount == 0 {
					state = sami.FrameStateFirst
				}
				client.SendOpusFrame(opusData, state, time.Now().UnixMilli())
				frameCount++
				return nil
			},
		)
		if err != nil && err != context.Canceled {
			log.Printf("[MIC] capture error: %v", err)
		}
		log.Printf("[MIC] Capture stopped, sent %d frames", frameCount)
	}()

	// Listen for results: 录音过程中只更新悬浮窗并缓存最新累计文本，
	// 等服务端返回终稿后在 endASR 里一次性输入到焦点窗口，避免重复上屏。
	listenerDone := make(chan struct{})
	eng.mu.Lock()
	eng.listenerDone = listenerDone
	eng.mu.Unlock()
	go func() {
		defer close(listenerDone)
		for {
			select {
			case <-ctx.Done():
				return
			case r, ok := <-client.Results():
				if !ok {
					return
				}
				switch r.Type {
				case asr.RespInterimResult:
					eng.mu.Lock()
					eng.finalText = r.Text
					eng.mu.Unlock()
					eng.app.SetOverlayText(r.Text)
				case asr.RespFinalResult:
					eng.mu.Lock()
					eng.finalText = r.Text
					eng.mu.Unlock()
					eng.app.SetOverlayText(r.Text)
				case asr.RespError:
					log.Printf("[ERR] %s", r.Error)
					eng.app.SetOverlayText("错误: " + r.Error)
				}
			}
		}
	}()
}

func (eng *Engine) endASR() {
	// Ensure we don't crash the program
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[PANIC] endASR: %v", r)
		}
		log.Printf("[ENDASR] Goroutine finished")
	}()
	// 1. Hide overlay immediately
	eng.app.HideOverlay()
	log.Printf("[STOP] Ending ASR...")

	// 2. Cancel capture context
	eng.mu.Lock()
	if eng.cancel != nil {
		eng.cancel()
		eng.cancel = nil
	}
	listenerDone := eng.listenerDone
	eng.listenerDone = nil
	eng.mu.Unlock()

	// 等结果监听协程退出，避免它和 FinishSession 抢同一个 resultCh 丢掉终稿
	if listenerDone != nil {
		<-listenerDone
	}

	// 3. Wait for capture to finish processing
	time.Sleep(500 * time.Millisecond)

	// 4. Finish session and get result (capture client under lock, then unlock before network call)
	var result string
	var asrClient *asr.Client
	eng.mu.Lock()
	asrClient = eng.client
	eng.mu.Unlock()

	if asrClient != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		r, err := asrClient.FinishSession(ctx)
		// Keep the connection alive for next session (don't Close())
		// asrClient.Close()
		if err == nil && r != "" {
			result = r
			log.Printf("[FINISH] Result from server: %s", r)
		} else if err != nil {
			log.Printf("[FINISH] FinishSession error: %v", err)
		}
	}

	// 5. Fallback to finalText (from interim results)
	if result == "" {
		eng.mu.Lock()
		result = eng.finalText
		eng.mu.Unlock()
	}

	// 6. 输入最终识别结果到当前焦点窗口
	if result != "" {
		log.Printf("[INPUT] Sending final result: %s", result)
		tray.SendText(result)
	} else {
		log.Printf("[INPUT] No text to send")
	}

	// 7. Cleanup
	eng.cleanup()
	eng.app.HideOverlay()
	// Reset recording state so hotkey stays in sync
	eng.app.ResetRecording()
}

func (eng *Engine) cleanup() {
	eng.mu.Lock()
	defer eng.mu.Unlock()
	if eng.cancel != nil {
		eng.cancel()
		eng.cancel = nil
	}
	// Note: client stays alive for the next session (persistent connection)
	if eng.opusEnc != nil {
		eng.opusEnc.Close()
		eng.opusEnc = nil
	}
	eng.running = false
}
