//go:build windows

package store

import (
	"strconv"
	"strings"

	"online_asr_go/internal/core/config"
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
)

// LoadSubtitleConfig 从 HKCU\Software\DoubaoIME 读取实时字幕配置。
// 缺失的注册表键/值或非法的单个值会回退到对应默认值，且只读不创建键。
func LoadSubtitleConfig() (config.SubtitleConfig, error) {
	cfg := config.DefaultSubtitleConfig()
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
		cfg.FontSize = config.ParseSubtitleInt(v, cfg.FontSize, config.SubtitleMinFontSize, config.SubtitleMaxFontSize)
	}
	if v, ok := read(valueSubtitleLines); ok {
		cfg.Lines = config.ParseSubtitleInt(v, cfg.Lines, config.SubtitleMinLines, config.SubtitleMaxLines)
	}
	if v, ok := read(valueSubtitleOpacity); ok {
		cfg.Opacity = config.ParseSubtitleInt(v, cfg.Opacity, config.SubtitleMinOpacity, config.SubtitleMaxOpacity)
	}
	if v, ok := read(valueSubtitleWidth); ok {
		cfg.Width = config.ParseSubtitleInt(v, cfg.Width, config.SubtitleMinWidth, config.SubtitleMaxWidth)
	}
	if v, ok := read(valueSubtitleClickThrough); ok {
		cfg.ClickThrough = config.ParseSubtitleBool(v, cfg.ClickThrough)
	}
	if v, ok := read(valueSubtitleLocked); ok {
		cfg.Locked = config.ParseSubtitleBool(v, cfg.Locked)
	}
	if v, ok := read(valueSubtitlePosX); ok {
		if n, ok := config.ParseOptionalInt(v); ok {
			cfg.PosX = n
		}
	}
	if v, ok := read(valueSubtitlePosY); ok {
		if n, ok := config.ParseOptionalInt(v); ok {
			cfg.PosY = n
		}
	}
	if v, ok := read(valueSubtitleHasCustomPos); ok {
		cfg.HasCustomPos = config.ParseSubtitleBool(v, cfg.HasCustomPos)
	}
	if v, ok := read(valueSubtitleTranslateToChinese); ok {
		cfg.TranslateToChinese = config.ParseSubtitleBool(v, cfg.TranslateToChinese)
	}
	// 行数默认值迁移：旧版无版本号的默认 2 行、版本 2 的默认 3 行迁移为新默认 4 行；
	// 已显式保存的 2 行等用户设置保留，已保存版本 3 的配置不再迁移。
	version := ""
	if v, ok := read(valueSubtitleConfigVersion); ok {
		version = strings.TrimSpace(v)
	}
	cfg = config.ApplySubtitleLinesMigration(cfg, version)
	return cfg, nil
}

// SaveSubtitleConfig 将实时字幕配置写入 HKCU\Software\DoubaoIME。
func SaveSubtitleConfig(cfg config.SubtitleConfig) error {
	cfg = config.NormalizeSubtitleConfig(cfg)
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
		{valueSubtitleClickThrough, config.FormatSubtitleBool(cfg.ClickThrough)},
		{valueSubtitleLocked, config.FormatSubtitleBool(cfg.Locked)},
		{valueSubtitlePosX, strconv.Itoa(cfg.PosX)},
		{valueSubtitlePosY, strconv.Itoa(cfg.PosY)},
		{valueSubtitleHasCustomPos, config.FormatSubtitleBool(cfg.HasCustomPos)},
		{valueSubtitleTranslateToChinese, config.FormatSubtitleBool(cfg.TranslateToChinese)},
		{valueSubtitleConfigVersion, config.SubtitleConfigVersion},
	}
	for _, v := range values {
		if err := setString(hKey, v.name, v.value); err != nil {
			return err
		}
	}
	return nil
}
