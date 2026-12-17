//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"time"

	"online_asr_go/asr"
	"online_asr_go/device"
	"online_asr_go/internal/core/audio"
	"online_asr_go/internal/core/delivery"
	"online_asr_go/internal/core/engine"
	"online_asr_go/internal/core/subtitle"
	"online_asr_go/internal/platform/windows/mic"
	"online_asr_go/internal/platform/windows/opus"
	"online_asr_go/internal/platform/windows/store"
	"online_asr_go/internal/platform/windows/tray"
)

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

	// 启动时应用已保存的麦克风选择（早于 Runtime 创建及任何采集）。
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

	// 平台桥接层负责注册设备/准备凭证并创建作为 Runtime 所有物的 ASR 客户端。
	client := asr.NewClient(cfg)
	eng, err := newWindowsRuntime(app, client)
	if err != nil {
		client.Close()
		log.Printf("[INIT] engine init failed: %v", err)
		tray.ShowMessage("豆包语音输入", "初始化失败：\n"+err.Error(), true)
		return
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := eng.Close(ctx); err != nil {
			log.Printf("[MAIN] engine close: %v", err)
		}
	}()
	app.OnStart(func(target uintptr) {
		_ = eng.StartDictation(delivery.TargetID(target))
	})
	app.OnStop(func() {
		_ = eng.StopDictation()
	})
	app.OnSubtitleToggle(func() {
		_ = eng.ToggleSubtitle()
	})

	// 首次启动后台预热连接，不阻塞 UI/热键
	_ = eng.Prewarm()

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

// ---- Windows platform adapters for internal/core/engine ----

type windowsDictationCapture struct{}

func (windowsDictationCapture) CaptureRecord(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
	return mic.CaptureRecord(ctx, sampleRate, channels, frameDurationMs, onFrame)
}

// windowsDeliveryBackend holds the Win32/tray side effects used by
// windowsDeliveryPort so tests can inject fakes without touching real
// clipboard/input/foreground state.
type windowsDeliveryBackend struct {
	foreground    func() uintptr
	send          func(text string, target uintptr) (delivery.InputResult, string)
	copyClipboard func(text string) error
}

var defaultWindowsDeliveryBackend = windowsDeliveryBackend{
	foreground:    tray.GetForegroundWindow,
	send:          tray.SendTextToTarget,
	copyClipboard: tray.CopyToClipboard,
}

// windowsDeliveryPort executes engine delivery commands synchronously using
// the existing Windows tray input/clipboard helpers.
type windowsDeliveryPort struct {
	backend *windowsDeliveryBackend
}

func (p windowsDeliveryPort) resolveBackend() windowsDeliveryBackend {
	if p.backend != nil {
		return *p.backend
	}
	return defaultWindowsDeliveryBackend
}

func (p windowsDeliveryPort) Execute(ctx context.Context, cmd engine.DeliveryCommand) (engine.DeliveryResponse, error) {
	if err := ctx.Err(); err != nil {
		return engine.DeliveryResponse{}, err
	}
	resp := engine.DeliveryResponse{ID: cmd.ID}
	backend := p.resolveBackend()
	switch cmd.Kind {
	case engine.DeliveryCommandForeground:
		resp.Foreground = delivery.TargetID(backend.foreground())
	case engine.DeliveryCommandSend:
		res, reason := backend.send(cmd.Text, uintptr(cmd.Target))
		switch res {
		case delivery.InputInserted:
			resp.InputResult = delivery.InputInserted
		case delivery.InputNotInserted:
			resp.InputResult = delivery.InputNotInserted
			resp.Reason = reason
		default:
			// Fail-safe: unknown/zero/invalid results must never look inserted.
			resp.InputResult = delivery.InputNotInserted
			resp.Reason = delivery.InputFailPaste
		}
	case engine.DeliveryCommandCopyClipboard:
		if err := backend.copyClipboard(cmd.Text); err != nil {
			return resp, err
		}
	default:
		return resp, fmt.Errorf("engine: unknown delivery command kind %d", cmd.Kind)
	}
	return resp, nil
}

func newWindowsRuntime(app *tray.App, client *asr.Client) (*engine.Runtime, error) {
	return engine.NewRuntime(engine.Options{
		Client: client,
		UI:     &trayUI{app: app},
		NewEncoder: func(sampleRate, channels, frameDurationMs int) (audio.FrameEncoder, error) {
			return opus.NewOpusEncoder(sampleRate, channels, frameDurationMs)
		},
		DictationCapture:        windowsDictationCapture{},
		SubtitleCapture:         windowsSubtitleCapture{},
		Delivery:                windowsDeliveryPort{},
		LoadSubtitleConfig:      store.LoadSubtitleConfig,
		LoadSubtitleAudioConfig: store.LoadSubtitleAudioConfig,
		NewTranslateClient: func() subtitle.TranslatorClient {
			return subtitleNewTranslateClient()
		},
	})
}

var (
	_ engine.DictationCapturePort = windowsDictationCapture{}
	_ engine.UI                   = (*trayUI)(nil)
	_ engine.DeliveryPort         = windowsDeliveryPort{}
)

type trayUI struct {
	app *tray.App
}

func (u *trayUI) ShowOverlayAt(status, text string, level engine.OverlayLevel, target delivery.TargetID) {
	u.app.ShowOverlayAt(status, text, trayOverlayLevel(level), uintptr(target))
}

func (u *trayUI) UpdateOverlay(status, text string, level engine.OverlayLevel) {
	u.app.UpdateOverlay(status, text, trayOverlayLevel(level))
}

func (u *trayUI) SetOverlayStatus(status string, level engine.OverlayLevel) {
	u.app.SetOverlayStatus(status, trayOverlayLevel(level))
}

func (u *trayUI) SetOverlayText(text string) {
	u.app.SetOverlayText(text)
}

func (u *trayUI) SetOverlayAudioLevel(level float64) {
	u.app.SetOverlayAudioLevel(level)
}

func (u *trayUI) SetOverlayFinishable(finishable bool) {
	u.app.SetOverlayFinishable(finishable)
}

func (u *trayUI) HideOverlay() {
	u.app.HideOverlay()
}

func (u *trayUI) ResetRecording() {
	u.app.ResetRecording()
}

func (u *trayUI) SetLastResult(text string) {
	u.app.SetLastResult(text)
}

func (u *trayUI) ToastAvailable() bool {
	return u.app.ToastAvailable()
}

func (u *trayUI) ShowClipboardToast(reason string, anchor delivery.TargetID) bool {
	return u.app.ShowClipboardToast(reason, uintptr(anchor))
}

func (u *trayUI) ShowSubtitleOverlay(status, text string, level engine.OverlayLevel) {
	u.app.ShowSubtitleOverlay(status, text, trayOverlayLevel(level))
}

func (u *trayUI) UpdateSubtitleOverlay(status, text string, level engine.OverlayLevel) {
	u.app.UpdateSubtitleOverlay(status, text, trayOverlayLevel(level))
}

func (u *trayUI) SetSubtitleStatus(status string, level engine.OverlayLevel) {
	u.app.SetSubtitleStatus(status, trayOverlayLevel(level))
}

func (u *trayUI) SetSubtitleText(text string) {
	u.app.SetSubtitleText(text)
}

func (u *trayUI) SetSubtitleFullText(text string) {
	u.app.SetSubtitleFullText(text)
}

func (u *trayUI) HideSubtitleOverlay() {
	u.app.HideSubtitleOverlay()
}

func (u *trayUI) SetSubtitleActive(active bool) {
	u.app.SetSubtitleActive(active)
}

func deliveryOverlayLevel(level delivery.OverlayLevel) tray.OverlayLevel {
	switch level {
	case delivery.OverlaySuccess:
		return tray.OverlaySuccess
	case delivery.OverlayWarning:
		return tray.OverlayWarning
	case delivery.OverlayError:
		return tray.OverlayError
	default:
		return tray.OverlayPreparing
	}
}

func trayOverlayLevel(level engine.OverlayLevel) tray.OverlayLevel {
	switch level {
	case engine.OverlayPreparing:
		return tray.OverlayPreparing
	case engine.OverlayRecording:
		return tray.OverlayRecording
	case engine.OverlayWorking:
		return tray.OverlayWorking
	case engine.OverlaySuccess:
		return deliveryOverlayLevel(delivery.OverlaySuccess)
	case engine.OverlayWarning:
		return deliveryOverlayLevel(delivery.OverlayWarning)
	case engine.OverlayError:
		return deliveryOverlayLevel(delivery.OverlayError)
	default:
		return tray.OverlayPreparing
	}
}
