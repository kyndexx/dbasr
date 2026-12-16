package store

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
)

const (
	valueSubtitleHotkey       = "SubtitleHotkey"
	valueSubtitleFontSize     = "SubtitleFontSize"
	valueSubtitleLines        = "SubtitleLines"
	valueSubtitleOpacity      = "SubtitleOpacity"
	valueSubtitleWidth        = "SubtitleWidth"
	valueSubtitleClickThrough = "SubtitleClickThrough"
	valueSubtitleLocked       = "SubtitleLocked"
	valueSubtitlePosX         = "SubtitlePosX"
	valueSubtitlePosY         = "SubtitlePosY"
	valueSubtitleHasCustomPos = "SubtitleHasCustomPos"

	valueSubtitleTranslateToChinese = "SubtitleTranslateToChinese"

	valueSubtitleConfigVersion = "SubtitleConfigVersion"
	// 版本 3：默认字幕行数由 3 行调整为 4 行、上限提升到 10 行，用于迁移旧默认值。
	subtitleConfigVersion = "3"
)

// SubtitleConfig 保存实时字幕悬浮窗的快捷键、外观与位置设置。
// 所有字段都以字符串值保存在 HKCU\Software\DoubaoIME 下，不写任何文件。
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

func clampSubtitleInt(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func subtitleRangeOrDefault(v, def, min, max int) int {
	if v == 0 {
		return def
	}
	return clampSubtitleInt(v, min, max)
}

// NormalizeSubtitleConfig 修正内存/待保存配置中的空值与越界值。
// 不修改布尔开关（默认 false/false 允许拖动，旧配置中显式保存的 true/false 会被保留）。
func NormalizeSubtitleConfig(c SubtitleConfig) SubtitleConfig {
	d := DefaultSubtitleConfig()
	c.Hotkey = strings.TrimSpace(c.Hotkey)
	if c.Hotkey == "" {
		c.Hotkey = d.Hotkey
	}
	c.FontSize = subtitleRangeOrDefault(c.FontSize, d.FontSize, SubtitleMinFontSize, SubtitleMaxFontSize)
	c.Lines = subtitleRangeOrDefault(c.Lines, d.Lines, SubtitleMinLines, SubtitleMaxLines)
	c.Opacity = subtitleRangeOrDefault(c.Opacity, d.Opacity, SubtitleMinOpacity, SubtitleMaxOpacity)
	c.Width = subtitleRangeOrDefault(c.Width, d.Width, SubtitleMinWidth, SubtitleMaxWidth)
	return c
}

func parseSubtitleInt(raw string, def, min, max int) int {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v < min || v > max {
		return def
	}
	return v
}

func parseSubtitleBool(raw string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func formatSubtitleBool(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

// LoadSubtitleConfig 从 HKCU\Software\DoubaoIME 读取实时字幕配置。
// 缺失的注册表键/值或非法的单个值会回退到对应默认值，且只读不创建键。
func LoadSubtitleConfig() (SubtitleConfig, error) {
	cfg := DefaultSubtitleConfig()
	hKey, ok, err := openKey(true)
	if err != nil {
		return cfg, err
	}
	if !ok {
		return cfg, nil
	}
	defer procRegCloseKey.Call(hKey)

	read := func(name string) (string, bool) {
		v, present, qerr := queryString(hKey, name)
		if qerr != nil || !present {
			return "", false
		}
		return v, true
	}

	if v, ok := read(valueSubtitleHotkey); ok {
		if s := strings.TrimSpace(v); s != "" {
			cfg.Hotkey = s
		}
	}
	if v, ok := read(valueSubtitleFontSize); ok {
		cfg.FontSize = parseSubtitleInt(v, cfg.FontSize, SubtitleMinFontSize, SubtitleMaxFontSize)
	}
	if v, ok := read(valueSubtitleLines); ok {
		cfg.Lines = parseSubtitleInt(v, cfg.Lines, SubtitleMinLines, SubtitleMaxLines)
	}
	if v, ok := read(valueSubtitleOpacity); ok {
		cfg.Opacity = parseSubtitleInt(v, cfg.Opacity, SubtitleMinOpacity, SubtitleMaxOpacity)
	}
	if v, ok := read(valueSubtitleWidth); ok {
		cfg.Width = parseSubtitleInt(v, cfg.Width, SubtitleMinWidth, SubtitleMaxWidth)
	}
	if v, ok := read(valueSubtitleClickThrough); ok {
		cfg.ClickThrough = parseSubtitleBool(v, cfg.ClickThrough)
	}
	if v, ok := read(valueSubtitleLocked); ok {
		cfg.Locked = parseSubtitleBool(v, cfg.Locked)
	}
	if v, ok := read(valueSubtitlePosX); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			cfg.PosX = n
		}
	}
	if v, ok := read(valueSubtitlePosY); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			cfg.PosY = n
		}
	}
	if v, ok := read(valueSubtitleHasCustomPos); ok {
		cfg.HasCustomPos = parseSubtitleBool(v, cfg.HasCustomPos)
	}
	if v, ok := read(valueSubtitleTranslateToChinese); ok {
		cfg.TranslateToChinese = parseSubtitleBool(v, cfg.TranslateToChinese)
	}
	// 行数默认值迁移：旧版无版本号的默认 2 行、版本 2 的默认 3 行迁移为新默认 4 行；
	// 已显式保存的 2 行等用户设置保留，已保存版本 3 的配置不再迁移。
	version := ""
	if v, ok := read(valueSubtitleConfigVersion); ok {
		version = strings.TrimSpace(v)
	}
	if version == "" {
		if cfg.Lines == 2 {
			cfg.Lines = SubtitleDefaultLines
		}
	} else if v, err := strconv.Atoi(version); err == nil && v < 3 && cfg.Lines == 3 {
		cfg.Lines = SubtitleDefaultLines
	}
	return cfg, nil
}

// SaveSubtitleConfig 将实时字幕配置写入 HKCU\Software\DoubaoIME。
func SaveSubtitleConfig(cfg SubtitleConfig) error {
	cfg = NormalizeSubtitleConfig(cfg)
	hKey, err := createKey()
	if err != nil {
		return err
	}
	defer procRegCloseKey.Call(hKey)

	values := []struct {
		name  string
		value string
	}{
		{valueSubtitleHotkey, cfg.Hotkey},
		{valueSubtitleFontSize, strconv.Itoa(cfg.FontSize)},
		{valueSubtitleLines, strconv.Itoa(cfg.Lines)},
		{valueSubtitleOpacity, strconv.Itoa(cfg.Opacity)},
		{valueSubtitleWidth, strconv.Itoa(cfg.Width)},
		{valueSubtitleClickThrough, formatSubtitleBool(cfg.ClickThrough)},
		{valueSubtitleLocked, formatSubtitleBool(cfg.Locked)},
		{valueSubtitlePosX, strconv.Itoa(cfg.PosX)},
		{valueSubtitlePosY, strconv.Itoa(cfg.PosY)},
		{valueSubtitleHasCustomPos, formatSubtitleBool(cfg.HasCustomPos)},
		{valueSubtitleTranslateToChinese, formatSubtitleBool(cfg.TranslateToChinese)},
		{valueSubtitleConfigVersion, subtitleConfigVersion},
	}
	for _, v := range values {
		if err := setString(hKey, v.name, v.value); err != nil {
			return err
		}
	}
	return nil
}
