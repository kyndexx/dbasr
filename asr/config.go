package asr

import (
	"encoding/json"
	"fmt"
	"net/url"

	"online_asr_go/device"
)

type Config struct {
	URL               string
	AID               string
	DeviceID          string
	InstallID         string
	Token             string
	SampleRate        int
	Channels          int
	FrameDurationMs   int
	EnablePunctuation bool
	AppName           string
	DeviceBrand       string
	DeviceModel       string
	OSVersion         string
	Channel           string
	ConnectTimeout    int
	RecvTimeout       int
}

func DefaultConfig() *Config {
	return &Config{
		URL:               "wss://frontier-audio-ime-ws.doubao.com/ocean/api/v1/ws",
		AID:               "401734",
		SampleRate:        16000,
		Channels:          1,
		FrameDurationMs:   20,
		EnablePunctuation: true,
		AppName:           "com.android.chrome",
		DeviceBrand:       "xiaomi",
		DeviceModel:       "Redmi Note 7",
		OSVersion:         "9",
		Channel:           "official",
		ConnectTimeout:    10,
		RecvTimeout:       10,
	}
}

// ConfigWithProfile returns a default config with the device/client profile
// fields replaced.
func ConfigWithProfile(appName, brand, model, osVersion string) *Config {
	cfg := DefaultConfig()
	cfg.AppName = appName
	cfg.DeviceBrand = brand
	cfg.DeviceModel = model
	cfg.OSVersion = osVersion
	return cfg
}

// ConfigForCredentials builds the Windows tray ASR client config from stored
// device credentials, applying the official client profile and fixed app key.
func ConfigForCredentials(creds *device.DeviceCredentials) *Config {
	cfg := ConfigWithProfile("com.miui.notes", "xiaomi", "Redmi Note 7", "9")
	if creds != nil {
		cfg.DeviceID = creds.DeviceID
		cfg.InstallID = creds.InstallID
		cfg.Token = creds.Token
	}
	cfg.Token = device.NormalizeToken(cfg.Token)
	return cfg
}

func (c *Config) WsURL() string {
	params := map[string]string{
		"aid":                 c.AID,
		"app_name":            "oime",
		"did":                 c.DeviceID,
		"iid":                 c.InstallID,
		"install_id":          c.InstallID,
		"channel":             c.Channel,
		"os_version":          c.OSVersion,
		"version_code":        "100311008",
		"update_version_code": "100311008",
		"version_name":        "1.3.11",
		"device_platform":     "android",
		"device_type":         c.DeviceModel,
		"brand":               c.DeviceBrand,
		"uid":                 "0",
		"ip":                  "0",
		"user_agent":          "",
		"forwarded":           "",
		"target":              "",
		"mobile":              "",
		"device_id":           c.DeviceID,
	}

	q := "?"
	first := true
	keys := []string{"uid", "aid", "app_name", "did", "iid", "install_id", "channel",
		"os_version", "version_code", "update_version_code", "version_name",
		"device_platform", "device_type", "brand", "device_id",
		"ip", "user_agent", "forwarded", "target", "mobile"}
	for _, k := range keys {
		if !first {
			q += "&"
		}
		q += url.QueryEscape(k) + "=" + url.QueryEscape(params[k])
		first = false
	}
	return c.URL + q
}

func (c *Config) Headers() map[string]string {
	ua := fmt.Sprintf("com.bytedance.android.doubaoime/100311008 (Linux; U; Android %s; zh_CN; %s; Build/PKQ1.181121.001; Cronet/TTNetVersion:94cf429a 2025-11-17 QuicVersion:1f89f732 2025-05-08)",
		c.OSVersion, c.DeviceModel)
	return map[string]string{
		"User-Agent":         ua,
		"proto-version":      "v2",
		"x-custom-keepalive": "true",
	}
}

func (c *Config) SessionConfigJSON() string {
	extra := map[string]interface{}{
		"app_name":                             c.AppName,
		"app_version":                          "1.3.11",
		"cell_compress_rate":                   8,
		"device_brand":                         c.DeviceBrand,
		"device_model":                         c.DeviceModel,
		"did":                                  c.DeviceID,
		"disable_user_words":                   false,
		"enable_asr_threepass":                 true,
		"enable_asr_twopass":                   true,
		"enable_print_chinese":                 false,
		"end_smooth_window_ms":                 800,
		"finish_wait_offline_time":             1000,
		"input_mode":                           "tool",
		"join_user_experience_improve_program": false,
		"max_wait_switch_offline_time":         1000,
		"network_change": map[string]interface{}{
			"switch_network_ping_timeout":      2000,
			"switch_network_quality_threshold": 4,
			"switch_network_rtt_threshold":     273,
		},
		"offline_wait_online_interval_time": 5000,
		"offline_wait_online_time":          5000,
		"os":                                "Android",
		"os_version":                        c.OSVersion,
		"remove_space_between_han_eng":      false,
		"remove_space_between_han_num":      false,
		"retry_server_code":                 []int{40100000, 40100004, 50000104, 50700000},
		"s2a_send_commands":                 []string{"帮我发送"},
		"s2a_send_enable":                   false,
		"strong_ddc":                        false,
		"use_twopass_retry":                 true,
	}

	session := map[string]interface{}{
		"audio_info": map[string]interface{}{
			"channel":     c.Channels,
			"format":      "speech_opus",
			"sample_rate": c.SampleRate,
		},
		"enable_punctuation":      c.EnablePunctuation,
		"enable_speech_rejection": false,
		"extra":                   extra,
	}

	b, _ := json.Marshal(session)
	return string(b)
}
