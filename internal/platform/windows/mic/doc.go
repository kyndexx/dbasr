//go:build windows

// Package mic implements Windows audio capture: Win32 waveIn microphone input,
// WASAPI system loopback, Windows process-tree loopback, and input device /
// audio session enumeration. Pure PCM format parsing, downmixing, resampling,
// and frame encoding helpers live in internal/core/audio.
package mic
