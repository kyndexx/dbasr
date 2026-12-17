//go:build windows

package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"time"

	"online_asr_go/asr"
	"online_asr_go/device"
	"online_asr_go/internal/platform/windows/opus"
	"online_asr_go/sami"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, "Usage: transcribe <audio.wav|audio.raw> [reg.json]\n")
		os.Exit(2)
	}
	audioPath := os.Args[1]
	credPath := "reg.json"
	if len(os.Args) > 2 {
		credPath = os.Args[2]
	}

	var creds device.DeviceCredentials
	credData, err := os.ReadFile(credPath)
	if err != nil {
		log.Fatalf("Read credentials: %v", err)
	}
	if err := json.Unmarshal(credData, &creds); err != nil {
		log.Fatalf("Parse credentials: %v", err)
	}
	if creds.Token == "" {
		log.Fatalf("No token in credentials")
	}

	log.Printf("[INFO] DeviceID=%s Token=%s\n", creds.DeviceID, creds.Token)

	cfg := asr.DefaultConfig()
	cfg.DeviceID = creds.DeviceID
	cfg.InstallID = creds.InstallID
	cfg.Token = device.ASRAppKey
	cfg.AppName = "com.miui.notes"
	cfg.DeviceBrand = "xiaomi"
	cfg.DeviceModel = "Redmi Note 7"
	cfg.OSVersion = "9"

	client := asr.NewClient(cfg)
	defer client.Close()

	pcm, err := readAudioFile(audioPath)
	if err != nil {
		log.Fatalf("Read audio: %v", err)
	}
	log.Printf("[INFO] PCM: %d bytes (%.1f seconds)", len(pcm), float64(len(pcm))/32000.0)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	if err := client.StartSession(ctx); err != nil {
		log.Fatalf("StartSession: %v", err)
	}

	// Opus encoder (embedded opus.dll loaded from memory) with SAPE encapsulation (matching APK behavior)
	opusEnc, err := opus.NewOpusEncoder(16000, 1, 20)
	if err != nil {
		log.Fatalf("Opus encoder: %v", err)
	}
	defer opusEnc.Close()

	bytesPerFrame := opusEnc.FrameSize() // 640 bytes
	totalFrames := (len(pcm) + bytesPerFrame - 1) / bytesPerFrame
	log.Printf("[OPUS] Encoding %d frames (%d bytes each, with SAPE)", totalFrames, bytesPerFrame)

	timestampBase := time.Now().UnixMilli()
	for i := 0; i < totalFrames; i++ {
		start := i * bytesPerFrame
		end := start + bytesPerFrame
		if end > len(pcm) {
			frame := make([]byte, bytesPerFrame)
			copy(frame, pcm[start:])
			pcm = append(pcm[:start], frame...)
			end = start + bytesPerFrame
		}

		frameData := pcm[start:end]
		opusData, err := opusEnc.Encode(frameData)
		if err != nil {
			log.Printf("[OPUS] Encode error at frame %d: %v", i, err)
			continue
		}

		frameState := sami.FrameStateMiddle
		if totalFrames == 1 {
			frameState = sami.FrameStateFirst
		} else if i == 0 {
			frameState = sami.FrameStateFirst
		} else if i == totalFrames-1 {
			frameState = sami.FrameStateLast
		}

		ts := timestampBase + int64(i)*20
		if err := client.SendOpusFrame(opusData, frameState, ts); err != nil {
			log.Fatalf("Send frame %d: %v", i, err)
		}

		if totalFrames > 10 {
			time.Sleep(10 * time.Millisecond)
		}
	}

	log.Printf("[DONE] All %d frames sent", totalFrames)

	result, err := client.FinishSession(ctx)
	if err != nil {
		log.Printf("[WARN] FinishSession: %v", err)
	}

	if result != "" {
		fmt.Printf("\n=== ASR RESULT ===\n%s\n==================\n", result)
	} else {
		fmt.Println("\n=== ASR RESULT === (empty)")
	}
}

func readAudioFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	if len(data) > 44 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WAVE" {
		offset := 12
		for offset+8 < len(data) {
			chunkID := string(data[offset : offset+4])
			chunkSize := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
			if chunkID == "data" {
				pcm := data[offset+8 : offset+8+chunkSize]
				log.Printf("[WAV] data chunk: %d bytes", len(pcm))
				return pcm, nil
			}
			offset += 8 + chunkSize
		}
		return nil, fmt.Errorf("no data chunk in WAV")
	}
	return data, nil
}
