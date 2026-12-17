//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strconv"
	"time"

	"online_asr_go/asr"
	"online_asr_go/device"
	"online_asr_go/internal/platform/windows/mic"
	"online_asr_go/internal/platform/windows/opus"
	"online_asr_go/sami"
)

const (
	sampleRate    = 16000
	channels      = 1
	frameDuration = 20 // ms
)

func main() {
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds | log.Lshortfile)

	if len(os.Args) < 2 || len(os.Args) > 3 {
		fmt.Fprintf(os.Stderr, "Usage: %s <reg.json> [duration_sec]\n", os.Args[0])
		os.Exit(1)
	}

	credFile := os.Args[1]
	duration := 10
	if len(os.Args) == 3 {
		var err error
		duration, err = strconv.Atoi(os.Args[2])
		if err != nil {
			fmt.Fprintf(os.Stderr, "invalid duration: %v\n", err)
			os.Exit(1)
		}
	}

	credData, err := os.ReadFile(credFile)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read cred: %v\n", err)
		os.Exit(1)
	}

	var creds device.DeviceCredentials
	if err := json.Unmarshal(credData, &creds); err != nil {
		fmt.Fprintf(os.Stderr, "parse cred: %v\n", err)
		os.Exit(1)
	}

	cfg := asr.DefaultConfig()
	cfg.DeviceID = creds.DeviceID
	cfg.InstallID = creds.InstallID
	cfg.Token = device.ASRAppKey
	cfg.AppName = "com.miui.notes"
	cfg.DeviceBrand = "xiaomi"
	cfg.DeviceModel = "Redmi Note 7"
	cfg.OSVersion = "9"

	client := asr.NewClient(cfg)
	ctx := context.Background()

	if err := client.StartSession(ctx); err != nil {
		log.Fatalf("StartSession: %v", err)
	}

	log.Printf("[MIC] Capturing for %d seconds... Speak now!", duration)

	opusEncoder, err := opus.NewOpusEncoder(sampleRate, channels, frameDuration)
	if err != nil {
		log.Fatalf("opus encoder: %v", err)
	}
	defer opusEncoder.Close()

	frameCount := 0
	err = mic.SimpleCaptureRecord(sampleRate, channels, frameDuration, duration,
		func(pcm []byte) error {
			opusData, err := opusEncoder.Encode(pcm)
			if err != nil {
				log.Printf("[OPUS] Encode error: %v", err)
				return nil
			}

			state := sami.FrameStateMiddle
			if frameCount == 0 {
				state = sami.FrameStateFirst
			}

			ts := time.Now().UnixMilli()
			if err := client.SendOpusFrame(opusData, state, ts); err != nil {
				log.Printf("[SEND] Error: %v", err)
			}

			frameCount++
			if frameCount%50 == 0 {
				fmt.Printf("\r%d frames sent", frameCount)
			}
			return nil
		},
	)

	fmt.Printf("\nDone! %d frames\n", frameCount)
	if err != nil {
		log.Printf("[MIC] Capture error: %v", err)
	}

	log.Printf("[DONE] Sent %d Opus frames", frameCount)
	log.Printf("[FINISH] Sending FinishSession...")

	result, err := client.FinishSession(ctx)
	if err != nil {
		log.Printf("[FINISH] Error: %v", err)
	}

	fmt.Println("\n=== ASR RESULT ===")
	fmt.Println(result)
	fmt.Println("==================")
	client.Close()
}
