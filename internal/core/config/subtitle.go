package config

import (
	"strconv"
	"strings"
)

// 实时字幕配置的默认值与合法范围。
const (
	DefaultSubtitleHotkey = "Ctrl+Alt+H"

	SubtitleMinFontSize     = 13
	SubtitleMaxFontSize     = 24
	SubtitleDefaultFontSize = 17

	SubtitleMinLines     = 1
	SubtitleMaxLines     = 10
	SubtitleDefaultLines = 4

	SubtitleMinOpacity     = 35
	SubtitleMaxOpacity     = 90
	SubtitleDefaultOpacity = 50

	SubtitleMinWidth     = 360
	SubtitleMaxWidth     = 760
	SubtitleDefaultWidth = 540

	// SubtitleConfigVersion is the current persisted schema version. Version 3
	// changed the default subtitle lines from 3 to 4 and raised the maximum to 10.
	SubtitleConfigVersion = "3"
)

// SubtitleConfig 保存实时字幕悬浮窗的快捷键、外观与位置设置。
// 平台持久化层负责将这些字段写入各自的配置存储，不写任何文件。
type SubtitleConfig struct {
	Hotkey       string
	FontSize     int
	Lines        int
	Opacity      int // 背景不透明度百分比，35..90
	Width        int // 逻辑像素宽度，360..760
	ClickThrough bool
	Locked       bool
	PosX         int
	PosY         int
	HasCustomPos bool

	TranslateToChinese bool // 自动将英文识别结果翻译为中文，默认关闭
}

// DefaultSubtitleConfig 返回实时字幕的默认配置。
func DefaultSubtitleConfig() SubtitleConfig {
	return SubtitleConfig{
		Hotkey:       DefaultSubtitleHotkey,
		FontSize:     SubtitleDefaultFontSize,
		Lines:        SubtitleDefaultLines,
		Opacity:      SubtitleDefaultOpacity,
		Width:        SubtitleDefaultWidth,
		ClickThrough: false,
		Locked:       false,

		TranslateToChinese: false,
	}
}

func clampInt(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func rangeOrDefault(v, def, min, max int) int {
	if v == 0 {
		return def
	}
	return clampInt(v, min, max)
}

// NormalizeSubtitleConfig 修正内存/待保存配置中的空值与越界值。
// 不修改布尔开关（默认 false/false 允许拖动，旧配置中显式保存的 true/false 会被保留）。
func NormalizeSubtitleConfig(c SubtitleConfig) SubtitleConfig {
	d := DefaultSubtitleConfig()
	c.Hotkey = strings.TrimSpace(c.Hotkey)
	if c.Hotkey == "" {
		c.Hotkey = d.Hotkey
	}
	c.FontSize = rangeOrDefault(c.FontSize, d.FontSize, SubtitleMinFontSize, SubtitleMaxFontSize)
	c.Lines = rangeOrDefault(c.Lines, d.Lines, SubtitleMinLines, SubtitleMaxLines)
	c.Opacity = rangeOrDefault(c.Opacity, d.Opacity, SubtitleMinOpacity, SubtitleMaxOpacity)
	c.Width = rangeOrDefault(c.Width, d.Width, SubtitleMinWidth, SubtitleMaxWidth)
	return c
}

// ParseSubtitleInt parses a subtitle integer setting within its valid range.
func ParseSubtitleInt(raw string, def, min, max int) int {
	return ParseInt(raw, def, min, max)
}

// ParseSubtitleBool parses a subtitle boolean setting.
func ParseSubtitleBool(raw string, def bool) bool {
	return ParseBool(raw, def)
}

// FormatSubtitleBool serializes a subtitle boolean setting.
func FormatSubtitleBool(v bool) string {
	return FormatBool(v)
}

// ApplySubtitleLinesMigration migrates legacy default line counts to the
// current default. Configs saved without a version (default 2 lines) and
// version 1/2 configs holding the old default 3 lines migrate to 4 lines;
// explicit user choices and version >= 3 configs are preserved.
func ApplySubtitleLinesMigration(cfg SubtitleConfig, version string) SubtitleConfig {
	version = strings.TrimSpace(version)
	if version == "" {
		if cfg.Lines == 2 {
			cfg.Lines = SubtitleDefaultLines
		}
	} else if v, err := strconv.Atoi(version); err == nil && v < 3 && cfg.Lines == 3 {
		cfg.Lines = SubtitleDefaultLines
	}
	return cfg
}
