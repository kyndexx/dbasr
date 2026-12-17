//go:build windows

package store

import (
	"strconv"

	"online_asr_go/internal/core/config"
)

const (
	valueFloatingBallEnabled      = "FloatingBallEnabled"
	valueFloatingBallPosX         = "FloatingBallPosX"
	valueFloatingBallPosY         = "FloatingBallPosY"
	valueFloatingBallHasCustomPos = "FloatingBallHasCustomPos"
)

// LoadFloatingBallConfig 从 HKCU\Software\DoubaoIME 读取常驻悬浮球配置。
// 缺失的注册表键/值或非法的单个值会回退到对应默认值，且只读不创建键。
func LoadFloatingBallConfig() (config.FloatingBallConfig, error) {
	cfg := config.DefaultFloatingBallConfig()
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

	if v, ok := read(valueFloatingBallEnabled); ok {
		cfg.Enabled = config.ParseBool(v, cfg.Enabled)
	}
	if v, ok := read(valueFloatingBallPosX); ok {
		if n, ok := config.ParseOptionalInt(v); ok {
			cfg.PosX = n
		}
	}
	if v, ok := read(valueFloatingBallPosY); ok {
		if n, ok := config.ParseOptionalInt(v); ok {
			cfg.PosY = n
		}
	}
	if v, ok := read(valueFloatingBallHasCustomPos); ok {
		cfg.HasCustomPos = config.ParseBool(v, cfg.HasCustomPos)
	}
	return cfg, nil
}

// SaveFloatingBallConfig 将常驻悬浮球配置写入 HKCU\Software\DoubaoIME。
func SaveFloatingBallConfig(cfg config.FloatingBallConfig) error {
	hKey, err := createKey()
	if err != nil {
		return err
	}
	defer procRegCloseKey.Call(hKey)

	values := []struct {
		name  string
		value string
	}{
		{valueFloatingBallEnabled, config.FormatBool(cfg.Enabled)},
		{valueFloatingBallPosX, strconv.Itoa(cfg.PosX)},
		{valueFloatingBallPosY, strconv.Itoa(cfg.PosY)},
		{valueFloatingBallHasCustomPos, config.FormatBool(cfg.HasCustomPos)},
	}
	for _, v := range values {
		if err := setString(hKey, v.name, v.value); err != nil {
			return err
		}
	}
	return nil
}
