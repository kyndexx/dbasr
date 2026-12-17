//go:build windows

package main

import (
	"context"
	"errors"

	"online_asr_go/internal/core/engine"
	"online_asr_go/internal/core/subtitle"
	"online_asr_go/internal/platform/windows/mic"
	"online_asr_go/translate"
)

// subtitleNewTranslateClient 仅在用户开启字幕自动翻译时才会被调用，
// 关闭时不会创建 translate.Client，也不会发起任何网络请求。
var subtitleNewTranslateClient = func() subtitle.TranslatorClient {
	return translate.NewClient()
}

// windowsSubtitleCapture adapts the Windows mic package to the portable
// engine.SubtitleCapturePort, translating process-exit sentinel errors.
type windowsSubtitleCapture struct{}

var _ engine.SubtitleCapturePort = windowsSubtitleCapture{}

func translateSubtitleCaptureError(err error) error {
	if errors.Is(err, mic.ErrTargetProcessExited) {
		return engine.ErrTargetProcessExited
	}
	return err
}

func (windowsSubtitleCapture) CaptureSystem(ctx context.Context, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
	return mic.CaptureSystemRecord(ctx, sampleRate, channels, frameDurationMs, onFrame)
}

func (windowsSubtitleCapture) CaptureDevice(ctx context.Context, sampleRate, channels, frameDurationMs int, deviceID uint32, onFrame func([]byte) error) error {
	return mic.CaptureRecordDevice(ctx, sampleRate, channels, frameDurationMs, deviceID, onFrame)
}

func (windowsSubtitleCapture) CaptureProcess(ctx context.Context, rootPID uint32, sampleRate, channels, frameDurationMs int, onFrame func([]byte) error) error {
	return translateSubtitleCaptureError(mic.CaptureProcessRecord(ctx, rootPID, sampleRate, channels, frameDurationMs, onFrame))
}

func (windowsSubtitleCapture) ResolveAudioProcess(path string, hintPID uint32, hintStartTime uint64) (engine.AudioProcessInfo, bool, error) {
	info, ok, err := mic.ResolveAudioProcess(path, hintPID, hintStartTime)
	if err != nil {
		return engine.AudioProcessInfo{}, ok, err
	}
	return engine.AudioProcessInfo{
		RootPID:   info.RootPID,
		ExePath:   info.ExePath,
		Name:      info.Name,
		Active:    info.Active,
		State:     info.State,
		StartTime: info.StartTime,
	}, ok, nil
}

func (windowsSubtitleCapture) WaitProcessExit(ctx context.Context, rootPID uint32) error {
	return translateSubtitleCaptureError(mic.WaitProcessExit(ctx, rootPID))
}

func (windowsSubtitleCapture) IsProcessLoopbackSupported() bool {
	return mic.IsProcessLoopbackSupported()
}
