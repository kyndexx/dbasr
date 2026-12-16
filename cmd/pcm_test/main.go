package main

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"time"

	"online_asr_go/sami"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

func main() {
	log.SetFlags(log.Lmicroseconds)
	if len(os.Args) < 2 {
		log.Fatalf("usage: pcm_test <audio.raw>")
	}

	audioPath := os.Args[1]
	audioRaw, err := os.ReadFile(audioPath)
	if err != nil {
		log.Fatalf("read audio: %v", err)
	}
	log.Printf("audio: %d bytes (%.2f seconds at 16kHz 16bit mono)", len(audioRaw), float64(len(audioRaw))/32000.0)

	deviceID := "885530496344809"
	taskID := uuid.New().String()
	appKey := "OrnqKvSSrs"

	u := url.URL{
		Scheme: "wss",
		Host:   "frontier-audio-ime-ws.doubao.com",
		Path:   "/ocean/api/v1/ws",
	}
	q := u.Query()
	q.Set("aid", "401734")
	q.Set("app_name", "oime")
	q.Set("version_name", "1.3.11")
	q.Set("version_code", "100311008")
	q.Set("device_platform", "android")
	q.Set("os_version", "9")
	q.Set("device_type", "Redmi Note 7")
	q.Set("brand", "xiaomi")
	q.Set("uid", "0")
	q.Set("did", deviceID)
	q.Set("iid", "885530496348905")
	q.Set("install_id", "885530496348905")

	q.Set("token", `{"device_id":"885530496344809","aid":"401734"}`)
	q.Set("user_agent", "")
	q.Set("forwarded", "")
	q.Set("target", "")
	q.Set("mobile", "")
	q.Set("update_version_code", "100311008")
	q.Set("channel", "official")

	q.Set("ip", "0")
	u.RawQuery = q.Encode()

	log.Printf("connecting to %s", u.String())
	log.Printf("taskID=%s deviceID=%s", taskID, deviceID)

	dialer := &websocket.Dialer{
		TLSClientConfig:  &tls.Config{InsecureSkipVerify: false},
		HandshakeTimeout: 10 * time.Second,
	}

	httpHeader := make(map[string][]string)
	httpHeader["proto-version"] = []string{"v2"}

	conn, _, err := dialer.Dial(u.String(), httpHeader)
	if err != nil {
		log.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	log.Printf("connected!")
	conn.SetReadDeadline(time.Now().Add(30 * time.Second))

	outbox := make(chan []byte, 100)
	go func() {
		for msg := range outbox {
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if err := conn.WriteMessage(websocket.BinaryMessage, msg); err != nil {
				log.Printf("write error: %v", err)
				return
			}
		}
	}()

	sendAndRead := func(data []byte, label string) *sami.Frame {
		log.Printf("[>>] %s (%d bytes)", label, len(data))
		outbox <- data
		_, msg, err := conn.ReadMessage()
		if err != nil {
			log.Fatalf("read after %s: %v", label, err)
		}
		fr, err := sami.Decode(msg)
		if err != nil {
			log.Printf("[<<] %s - decode error: %v", label, err)
		} else {
			js, _ := json.MarshalIndent(fr, "", "  ")
			log.Printf("[<<] %s:\n%s", label, string(js))
		}
		return fr
	}

	// 1. StartTask
	startTask := sami.EncodeStartTask(appKey, taskID)
	resp := sendAndRead(startTask, "StartTask")
	if resp == nil || resp.Event != "TaskStarted" {
		log.Fatalf("StartTask failed, got event=%s status=%s code=%d", resp.Event, resp.StatusText, resp.StatusCode)
	}

	// 2. StartSession with format=pcm
	sessionJSON := fmt.Sprintf(`{"audio_info":{"channel":1,"format":"pcm","sample_rate":16000},"enable_punctuation":true,"enable_speech_rejection":false,"extra":{"device_model":"Redmi Note 7","device_brand":"xiaomi","os":"Android","os_version":"9","did":"%s","aid":"401734","app_name":"oime","app_version":"1.3.11"}}`, deviceID)
	startSession := sami.EncodeStartSession(appKey, taskID, []byte(sessionJSON))
	resp2 := sendAndRead(startSession, "StartSession")
	if resp2 == nil || resp2.Event != "SessionStarted" {
		log.Fatalf("StartSession failed, got event=%s status=%s code=%d", resp2.Event, resp2.StatusText, resp2.StatusCode)
	}

	// 3. TaskRequest with PCM audio
	seq := uint64(1)
	chunkSize := 3200
	if chunkSize > len(audioRaw) {
		chunkSize = len(audioRaw)
	}
	offset := 0
	chunkIdx := 0
	for offset < len(audioRaw) {
		end := offset + chunkSize
		if end > len(audioRaw) {
			end = len(audioRaw)
		}
		audioChunk := audioRaw[offset:end]

		frameState := sami.FrameStateMiddle
		if chunkIdx == 0 {
			frameState = sami.FrameStateFirst
		} else if end == len(audioRaw) {
			frameState = sami.FrameStateLast
		}
		taskReq := sami.EncodeTaskRequest(taskID, time.Now().UnixMilli(), frameState, audioChunk)
		sendAndRead(taskReq, fmt.Sprintf("TaskRequest seq=%d len=%d", seq, len(audioChunk)))

		seq++
		offset = end
		chunkIdx++
		if chunkIdx%5 == 0 {
			time.Sleep(50 * time.Millisecond)
		}
	}

	// 4. FinishSession
	finish := sami.EncodeFinishSession(appKey, taskID)
	sendAndRead(finish, "FinishSession")

	// Wait for final results
	log.Printf("waiting for final results...")
	conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	for {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			log.Printf("read final: %v", err)
			break
		}
		fr, err := sami.Decode(msg)
		if err != nil {
			log.Printf("[<< final] decode error: %v", err)
			continue
		}
		js, _ := json.MarshalIndent(fr, "", "  ")
		log.Printf("[<< final]:\n%s", string(js))

		if fr.Event == "SessionFinished" || fr.Event == "TaskFinished" {
			break
		}
		if fr.PayloadJSON != "" {
			var result struct {
				Results []struct {
					Text string `json:"text"`
				} `json:"results"`
			}
			if json.Unmarshal([]byte(fr.PayloadJSON), &result) == nil && len(result.Results) > 0 {
				log.Printf("ASR RESULT: %s", result.Results[0].Text)
			}
		}
	}
	log.Printf("DONE")
}
