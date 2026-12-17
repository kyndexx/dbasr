package config

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	// AudioSourceSystem 表示采集系统播放声音（Windows WASAPI Loopback，Android 为 REMOTE_SUBMIX/系统内录）。
	AudioSourceSystem = "system"
	// AudioSourceMic 表示采集指定麦克风输入设备。
	AudioSourceMic = "mic"
	// AudioSourceProcess 表示采集指定进程树播放的声音（Windows Process Loopback）。
	AudioSourceProcess = "process"
)

// SubtitleAudioConfig 保存实时字幕的音频输入源配置。
// Source 为 system/mic/process；仅 mic 使用 DeviceID，仅 process 使用 Process* 字段。
type SubtitleAudioConfig struct {
	Source           string
	DeviceID         uint32
	ProcessPath      string
	ProcessPID       uint32
	ProcessStartTime uint64
}

// DefaultSubtitleAudioConfig 返回实时字幕音频源的默认配置（系统声音）。
func DefaultSubtitleAudioConfig() SubtitleAudioConfig {
	return SubtitleAudioConfig{
		Source:   AudioSourceSystem,
		DeviceID: DefaultInputDeviceID,
	}
}

// ParseInputDeviceIDString parses a stored input device ID string. Decimal is
// the default; 0x-prefixed hexadecimal is accepted, and legacy "-1" maps to
// the system default device ID.
func ParseInputDeviceIDString(raw string) (uint32, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("store: empty InputDeviceID")
	}
	if strings.HasPrefix(s, "-") {
		// 兼容旧值把 WAVE_MAPPER 写成 -1 的情况。
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n == -1 {
			return DefaultInputDeviceID, nil
		}
	}
	base := 10
	if len(s) > 2 && s[0] == '0' && (s[1] == 'x' || s[1] == 'X') {
		s = s[2:]
		base = 16
	}
	v, err := strconv.ParseUint(s, base, 32)
	if err != nil {
		return 0, fmt.Errorf("store: invalid InputDeviceID %q: %w", raw, err)
	}
	return uint32(v), nil
}

// NormalizeAudioSource maps any source value to system/mic/process, defaulting
// to system for unknown or blank values.
func NormalizeAudioSource(source string) string {
	switch strings.TrimSpace(source) {
	case AudioSourceMic:
		return AudioSourceMic
	case AudioSourceProcess:
		return AudioSourceProcess
	case AudioSourceSystem:
		return AudioSourceSystem
	default:
		return AudioSourceSystem
	}
}

// NormalizeSubtitleAudioConfig normalizes source and mode-specific fields.
// A process source without a path falls back to the default system source.
func NormalizeSubtitleAudioConfig(cfg SubtitleAudioConfig) SubtitleAudioConfig {
	out := SubtitleAudioConfig{
		Source:   NormalizeAudioSource(cfg.Source),
		DeviceID: DefaultInputDeviceID,
	}
	switch out.Source {
	case AudioSourceMic:
		out.DeviceID = cfg.DeviceID
		if out.DeviceID == 0 {
			out.DeviceID = DefaultInputDeviceID
		}
	case AudioSourceProcess:
		path := strings.TrimSpace(cfg.ProcessPath)
		if path == "" {
			return DefaultSubtitleAudioConfig()
		}
		out.ProcessPath = path
		out.ProcessPID = cfg.ProcessPID
		out.ProcessStartTime = cfg.ProcessStartTime
	}
	return out
}
