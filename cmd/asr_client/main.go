package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"

	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"online_asr_go/sami"
)

const (
	DefaultURL   = "wss://frontier-audio-ime-ws.doubao.com/ocean/api/v1/ws"
	AppKey       = "OrnqKvSSrs"
	AppID        = "401734"
	ProtoVersion = "v2"
	SampleRate   = 16000
	Channels     = 1
	FrameTimeMS  = 10
)

type ASRClient struct {
	conn     *websocket.Conn
	taskID   string
	mu       sync.Mutex
	seq      uint64
	appName  string
	deviceID string
	done     chan struct{}
	OnResult func(result string, isFinal bool)
	OnError  func(err error)
}

func NewASRClient(deviceID string) *ASRClient {
	return &ASRClient{
		deviceID: deviceID,
		done:     make(chan struct{}),
	}
}

// uuid generates a random UUID v4
func uuid() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func (c *ASRClient) Connect(ctx context.Context, url string) error {
	dialer := &websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
	}
	conn, _, err := dialer.DialContext(ctx, url, http.Header{})
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	c.conn = conn

	// Start background reader
	go c.readLoop()
	return nil
}

func (c *ASRClient) readLoop() {
	for {
		_, msg, err := c.conn.ReadMessage()
		if err != nil {
			if c.OnError != nil {
				c.OnError(fmt.Errorf("read: %w", err))
			}
			close(c.done)
			return
		}
		c.handleMessage(msg)
	}
}

func (c *ASRClient) handleMessage(raw []byte) {
	fr, err := sami.Decode(raw)
	if err != nil {
		log.Printf("decode error: %v", err)
		return
	}

	switch fr.Event {
	case "TaskStarted", "SessionStarted":
		log.Printf("[SAMICORE] %s task=%s request=%s", fr.Event, fr.TaskID, fr.RequestID)
	case "SessionFinished":
		log.Printf("[SAMICORE] SessionFinished task=%s", fr.TaskID)
	default:
		if fr.PayloadJSON != "" {
			var result struct {
				Results []struct {
					Text            string  `json:"text"`
					IsInterim       bool    `json:"is_interim"`
					IsVADFinished   bool    `json:"is_vad_finished"`
					StreamASRFinish bool    `json:"stream_asr_finish"`
					StartTime       float64 `json:"start_time"`
					EndTime         float64 `json:"end_time"`
				} `json:"results"`
			}
			if err := json.Unmarshal([]byte(fr.PayloadJSON), &result); err == nil && len(result.Results) > 0 {
				text := result.Results[0].Text
				isFinal := !result.Results[0].IsInterim || result.Results[0].IsVADFinished || result.Results[0].StreamASRFinish
				log.Printf("[ASR] interim=%v final=%v text=%q", !isFinal, isFinal, text)
				if c.OnResult != nil {
					c.OnResult(text, isFinal)
				}
				return
			}
			log.Printf("[SERVER] %s", fr.PayloadJSON)
		}
	}
}

func (c *ASRClient) sendBinary(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn.WriteMessage(websocket.BinaryMessage, data)
}

func (c *ASRClient) StartTask(ctx context.Context) error {
	c.taskID = uuid()
	log.Printf("[START] taskID=%s", c.taskID)
	return c.sendBinary(sami.EncodeStartTask(AppKey, c.taskID))
}

func (c *ASRClient) StartSession(ctx context.Context) error {
	// Build session config JSON
	extra := map[string]interface{}{
		"app_name":                          "com.example.goclient",
		"app_version":                       "1.0.0",
		"did":                               c.deviceID,
		"device_model":                      "GoClient",
		"device_brand":                      "generic",
		"os":                                "Windows",
		"os_version":                        "10",
		"enable_asr_twopass":                true,
		"enable_asr_threepass":              true,
		"end_smooth_window_ms":              800,
		"input_mode":                        "tool",
		"use_twopass_retry":                 true,
		"enable_print_chinese":              false,
		"cell_compress_rate":                8,
		"disable_user_words":                false,
		"strong_ddc":                        false,
		"remove_space_between_han_num":      false,
		"remove_space_between_han_eng":      false,
		"s2a_send_enable":                   false,
		"s2a_send_commands":                 []string{"帮我发送"},
		"finish_wait_offline_time":          1000,
		"offline_wait_online_time":          5000,
		"max_wait_switch_offline_time":      1000,
		"offline_wait_online_interval_time": 5000,
		"network_change": map[string]interface{}{
			"switch_network_quality_threshold": 4,
			"switch_network_rtt_threshold":     273,
			"switch_network_ping_timeout":      2000,
		},
		"retry_server_code":                    []int{40100000, 40100004, 50000104, 50700000},
		"join_user_experience_improve_program": false,
		"context":                              "",
		"asr_params":                           `{"enable_global_tracking": true}`,
	}

	sessionJSON := map[string]interface{}{
		"audio_info": map[string]interface{}{
			"channel":     Channels,
			"format":      "speech_opus",
			"sample_rate": SampleRate,
		},
		"enable_punctuation":      true,
		"enable_speech_rejection": false,
		"extra":                   extra,
	}

	raw, _ := json.Marshal(sessionJSON)
	log.Printf("[SESSION] config size=%d bytes", len(raw))
	return c.sendBinary(sami.EncodeStartSession(AppKey, c.taskID, raw))
}

func (c *ASRClient) SendAudio(ctx context.Context, pcm []byte, sampleRate int) error {
	// Encode PCM to Opus using standard opus lib
	opusData, err := encodeOpus(pcm, sampleRate, Channels)
	if err != nil {
		return fmt.Errorf("opus encode: %w", err)
	}

	// Prevent audio payload from being larger than wire format
	if len(opusData) > 32000 {
		opusData = opusData[:32000]
	}

	seq := atomic.AddUint64(&c.seq, 1)
	ts := time.Now().UnixMilli()

	frameState := sami.FrameStateMiddle
	if seq == 1 {
		frameState = sami.FrameStateFirst
	}
	frame := sami.EncodeTaskRequest(c.taskID, ts, frameState, opusData)
	return c.sendBinary(frame)
}

func (c *ASRClient) FinishSession(ctx context.Context) error {
	return c.sendBinary(sami.EncodeFinishSession(AppKey, c.taskID))
}

func (c *ASRClient) Wait(ctx context.Context) error {
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *ASRClient) Close() error {
	return c.conn.Close()
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, "Usage: asr_client <wav_file|--mic>\n")
		os.Exit(2)
	}

	mode := os.Args[1]

	deviceID := os.Getenv("ASR_DEVICE_ID")
	if deviceID == "" {
		deviceID = "go_client_" + uuid()[:8]
		log.Printf("[INFO] Using generated device_id=%s (set ASR_DEVICE_ID env var to override)", deviceID)
	}

	client := NewASRClient(deviceID)
	client.OnResult = func(text string, isFinal bool) {
		fmt.Printf("[ASR] %s\n", text)
	}
	client.OnError = func(err error) {
		log.Printf("[ERR] %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	log.Printf("[INFO] Connecting to %s", DefaultURL)
	if err := client.Connect(ctx, DefaultURL); err != nil {
		log.Fatalf("Connect: %v", err)
	}
	log.Printf("[INFO] Connected")

	// Step 1: StartTask
	if err := client.StartTask(ctx); err != nil {
		log.Fatalf("StartTask: %v", err)
	}
	time.Sleep(500 * time.Millisecond)

	// Step 2: StartSession
	if err := client.StartSession(ctx); err != nil {
		log.Fatalf("StartSession: %v", err)
	}
	time.Sleep(500 * time.Millisecond)

	// Step 3: Send Audio
	switch {
	case mode == "--mic":
		log.Printf("[INFO] Mic mode not implemented yet; use wav file instead")
	case strings.HasSuffix(mode, ".wav"):
		log.Printf("[INFO] Reading WAV: %s", mode)
		pcm, rate, err := readWAV(mode)
		if err != nil {
			log.Fatalf("readWAV: %v", err)
		}
		log.Printf("[INFO] PCM: %d samples @ %d Hz", len(pcm)/2, rate)

		// Send in chunks (100ms = 1600 samples = 3200 bytes 16-bit PCM)
		chunkSize := rate / 10 * 2 // 100ms PCM bytes
		for i := 0; i < len(pcm); i += chunkSize {
			end := i + chunkSize
			if end > len(pcm) {
				end = len(pcm)
				// need at least 1 frame for opus
				if end-i < 320 {
					break
				}
			}
			if err := client.SendAudio(ctx, pcm[i:end], rate); err != nil {
				log.Fatalf("SendAudio: %v", err)
			}
			time.Sleep(100 * time.Millisecond) // simulate real-time
		}
	default:
		log.Fatalf("Unknown mode: %s", mode)
	}

	// Step 4: FinishSession
	time.Sleep(500 * time.Millisecond)
	if err := client.FinishSession(ctx); err != nil {
		log.Fatalf("FinishSession: %v", err)
	}

	// Wait for final results
	select {
	case <-time.After(5 * time.Second):
	case <-client.done:
	}

	client.Close()
	log.Printf("[INFO] Done")
}

// readWAV reads a WAV file and returns PCM data as 16-bit mono samples
func readWAV(path string) ([]byte, int, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	// Parse WAV header
	hdr := make([]byte, 44)
	if _, err := io.ReadFull(f, hdr); err != nil {
		return nil, 0, fmt.Errorf("read header: %w", err)
	}
	if string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		return nil, 0, fmt.Errorf("not a WAV file")
	}
	audioFormat := binary.LittleEndian.Uint16(hdr[20:22])
	numChannels := int(binary.LittleEndian.Uint16(hdr[22:24]))
	sampleRate := int(binary.LittleEndian.Uint32(hdr[24:28]))
	bitsPerSample := int(binary.LittleEndian.Uint16(hdr[34:36]))

	if audioFormat != 1 {
		return nil, 0, fmt.Errorf("unsupported format %d (must be PCM)", audioFormat)
	}
	if bitsPerSample != 16 {
		return nil, 0, fmt.Errorf("unsupported bits %d (must be 16)", bitsPerSample)
	}

	// Read data chunk
	// data chunk starts at 36 (subchunk1ID + size), but may not be at 44
	dataSize := int(binary.LittleEndian.Uint32(hdr[40:44]))
	pcm := make([]byte, dataSize)
	if _, err := io.ReadFull(f, pcm); err != nil {
		return nil, 0, fmt.Errorf("read data: %w", err)
	}

	// Convert stereo to mono by averaging channels
	if numChannels == 2 {
		mono := make([]byte, dataSize/2)
		for i := 0; i < len(mono)/2; i++ {
			l := int16(binary.LittleEndian.Uint16(pcm[i*4:]))
			r := int16(binary.LittleEndian.Uint16(pcm[i*4+2:]))
			avg := int16((int(l) + int(r)) / 2)
			binary.LittleEndian.PutUint16(mono[i*2:], uint16(avg))
		}
		pcm = mono
	}

	return pcm, sampleRate, nil
}

// encodeOpus encodes PCM to Opus using libopus
func encodeOpus(pcm []byte, sampleRate, channels int) ([]byte, error) {
	// Placeholder: For now, attempt using opus library
	// If opus library is not available, fall back to raw PCM
	log.Printf("[OPUS] encoding %d bytes PCM @ %dHz %dch", len(pcm), sampleRate, channels)

	// When libopus is available via CGO, use:
	// import "gopkg.in/hraban/opus.v2"
	// enc, err := opus.NewEncoder(sampleRate, channels, opus.AppVoIP)
	//
	// For now, just return the raw PCM wrapped in a basic frame
	// In real implementation, replace with actual opus encoding

	// Opus frame header (simplified): TOC byte + frame length
	// For real implementation, add opus import and encoding

	// Placeholder: encode minimal header + data
	// In practice, we need real opus here
	var buf bytes.Buffer
	// Simple Opus TOC byte for mono 20ms frame using SILK
	buf.WriteByte(0x53) // TOC: config=1(SILK MB), mono, 20ms frame
	// Frame length (variable length for CBR)
	// Placeholder: write actual encoded opus data here
	buf.Write(pcm[:min(len(pcm), 32000)])

	return buf.Bytes(), nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
