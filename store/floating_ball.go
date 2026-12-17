package store

import (
	"strconv"
	"strings"
)

const (
	valueFloatingBallEnabled      = "FloatingBallEnabled"
	valueFloatingBallPosX         = "FloatingBallPosX"
	valueFloatingBallPosY         = "FloatingBallPosY"
	valueFloatingBallHasCustomPos = "FloatingBallHasCustomPos"
)

// FloatingBallConfig 保存常驻悬浮球的开关与位置设置。
// 所有字段都以字符串值保存在 HKCU\Software\DoubaoIME 下，不写任何文件。
type FloatingBallConfig struct {
	Enabled      bool
	PosX         int
	PosY         int
	HasCustomPos bool
}

// DefaultFloatingBallConfig 返回常驻悬浮球的默认配置（默认关闭）。
func DefaultFloatingBallConfig() FloatingBallConfig {
	return FloatingBallConfig{}
}

// LoadFloatingBallConfig 从 HKCU\Software\DoubaoIME 读取常驻悬浮球配置。
// 缺失的注册表键/值或非法的单个值会回退到对应默认值，且只读不创建键。
func LoadFloatingBallConfig() (FloatingBallConfig, error) {
	cfg := DefaultFloatingBallConfig()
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
		cfg.Enabled = parseSubtitleBool(v, cfg.Enabled)
	}
	if v, ok := read(valueFloatingBallPosX); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			cfg.PosX = n
		}
	}
	if v, ok := read(valueFloatingBallPosY); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			cfg.PosY = n
		}
	}
	if v, ok := read(valueFloatingBallHasCustomPos); ok {
		cfg.HasCustomPos = parseSubtitleBool(v, cfg.HasCustomPos)
	}
	return cfg, nil
}

// SaveFloatingBallConfig 将常驻悬浮球配置写入 HKCU\Software\DoubaoIME。
func SaveFloatingBallConfig(cfg FloatingBallConfig) error {
	hKey, err := createKey()
	if err != nil {
		return err
	}
	defer procRegCloseKey.Call(hKey)

	values := []struct {
		name  string
		value string
	}{
		{valueFloatingBallEnabled, formatSubtitleBool(cfg.Enabled)},
		{valueFloatingBallPosX, strconv.Itoa(cfg.PosX)},
		{valueFloatingBallPosY, strconv.Itoa(cfg.PosY)},
		{valueFloatingBallHasCustomPos, formatSubtitleBool(cfg.HasCustomPos)},
	}
	for _, v := range values {
		if err := setString(hKey, v.name, v.value); err != nil {
			return err
		}
	}
	return nil
}
