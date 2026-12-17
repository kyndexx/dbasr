package device

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// 官方输入法 1.3.7+ 已将注册域名迁移到 log-klink，旧域名在部分网络环境下会被拦截。
	RegisterURL = "https://log-klink.zijieapi.com/service/2/device_register/"
	// RegisterFallbackURL 是主注册域名失败或超时后的兜底端点。
	RegisterFallbackURL = "https://log.snssdk.com/service/2/device_register/"
	SettingsURL         = "https://is.snssdk.com/service/settings/v3/"
	AppID               = 401734
	// 官方客户端内置的固定 ASR app key。
	// settings 接口返回的 asr_config.app_key 只是配置默认值，现在拿它做路由会报
	// 50700000 service discovery failure。
	ASRAppKey = "OrnqKvSSrs"
)

var (
	// registerEndpoints 可在测试中替换为本地 httptest 地址。
	registerEndpoints      = []string{RegisterURL, RegisterFallbackURL}
	registerAttemptTimeout = 6 * time.Second
	registerTotalTimeout   = 12 * time.Second
)

type DeviceCredentials struct {
	DeviceID   string `json:"device_id"`
	InstallID  string `json:"install_id"`
	CDID       string `json:"cdid"`
	OpenUDID   string `json:"openudid"`
	ClientUDID string `json:"clientudid"`
	Token      string `json:"token"`
}

// NormalizeToken returns the fixed ASR app key required for WebSocket auth.
func NormalizeToken(token string) string {
	if token == ASRAppKey {
		return token
	}
	return ASRAppKey
}

// NormalizeCredentials forces c.Token to the fixed ASR app key. A nil receiver
// is a no-op.
func NormalizeCredentials(c *DeviceCredentials) {
	if c == nil {
		return
	}
	c.Token = NormalizeToken(c.Token)
}

func NewCredentials() *DeviceCredentials {
	return &DeviceCredentials{
		CDID:       uuidV4(),
		OpenUDID:   randomHex(8),
		ClientUDID: uuidV4(),
	}
}

func ua() string {
	return "com.bytedance.android.doubaoime/100311008 (Linux; U; Android 9; zh_CN; Redmi Note 7; Build/PKQ1.181121.001; Cronet/TTNetVersion:94cf429a 2025-11-17 QuicVersion:1f89f732 2025-05-08)"
}

func uuidV4() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func (c *DeviceCredentials) Register() error {
	header := map[string]interface{}{
		"device_id": 0, "install_id": 0, "aid": AppID,
		"app_name": "oime", "version_code": 100311008,
		"version_name": "1.3.11", "manifest_version_code": 100311008,
		"update_version_code": 100311008, "channel": "official",
		"package":         "com.bytedance.android.doubaoime",
		"device_platform": "android", "os": "android", "os_api": "28",
		"os_version": "9", "device_type": "Redmi Note 7",
		"device_brand": "xiaomi", "device_model": "Redmi Note 7",
		"resolution": "1080*2340", "dpi": "440", "language": "zh",
		"timezone": 8, "access": "wifi",
		"rom": "PKQ1.181121.001", "rom_version": "PKQ1.181121.001",
		"openudid": c.OpenUDID, "clientudid": c.ClientUDID,
		"cdid": c.CDID, "region": "CN", "tz_name": "Asia/Shanghai",
		"tz_offset": 28800, "sim_region": "cn", "carrier_region": "cn",
		"cpu_abi": "arm64-v8a", "build_serial": "unknown",
		"not_request_sender": 0, "sig_hash": "", "google_aid": "",
		"mc": "", "serial_number": "",
	}
	body := map[string]interface{}{
		"magic_tag": "ss_app_log",
		"header":    header,
		"_gen_time": time.Now().UnixMilli(),
	}

	params := url.Values{}
	params.Set("device_platform", "android")
	params.Set("os", "android")
	params.Set("ssmix", "a")
	params.Set("_rticket", fmt.Sprintf("%d", time.Now().UnixMilli()))
	params.Set("cdid", c.CDID)
	params.Set("aid", fmt.Sprintf("%d", AppID))
	params.Set("app_name", "oime")
	params.Set("version_code", "100311008")
	params.Set("version_name", "1.3.11")
	params.Set("channel", "official")
	params.Set("ac", "wifi")
	params.Set("resolution", "1080*2340")
	params.Set("dpi", "440")
	params.Set("device_type", "Redmi Note 7")
	params.Set("device_brand", "xiaomi")
	params.Set("language", "zh")
	params.Set("os_api", "28")
	params.Set("os_version", "9")

	bodyJSON, _ := json.Marshal(body)
	query := params.Encode()
	endpoints := registerEndpoints
	if len(endpoints) == 0 {
		return fmt.Errorf("register failed: no endpoint configured")
	}

	ctx, cancel := context.WithTimeout(context.Background(), registerTotalTimeout)
	defer cancel()

	errs := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		if ctx.Err() != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", endpoint, ctx.Err()))
			continue
		}
		deviceID, installID, err := registerAt(ctx, endpoint, query, bodyJSON)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", endpoint, err))
			continue
		}
		c.DeviceID = deviceID
		c.InstallID = installID
		return nil
	}
	return fmt.Errorf("register failed: %s", strings.Join(errs, "; "))
}

func registerAt(ctx context.Context, endpoint, query string, bodyJSON []byte) (deviceID, installID string, err error) {
	attemptCtx, cancel := context.WithTimeout(ctx, registerAttemptTimeout)
	defer cancel()

	reqURL := endpoint + "?" + query
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, reqURL, bytes.NewReader(bodyJSON))
	if err != nil {
		return "", "", fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("User-Agent", ua())
	req.Header.Set("Content-Type", "application/json")

	httpClient := &http.Client{}
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("http post: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", "", fmt.Errorf("read body: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("register http=%d body=%s", resp.StatusCode, string(respBody))
	}
	var result struct {
		DeviceID    int    `json:"device_id"`
		InstallID   int    `json:"install_id"`
		DeviceIDStr string `json:"device_id_str"`
		InstallStr  string `json:"install_id_str"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return "", "", fmt.Errorf("parse body=%s: %w", string(respBody), err)
	}
	deviceID = fmt.Sprintf("%d", result.DeviceID)
	if result.DeviceID == 0 && result.DeviceIDStr != "" && result.DeviceIDStr != "0" {
		deviceID = result.DeviceIDStr
	}
	if deviceID == "0" || deviceID == "" {
		return "", "", fmt.Errorf("register failed: body=%s", string(respBody))
	}
	installID = fmt.Sprintf("%d", result.InstallID)
	if result.InstallID == 0 && result.InstallStr != "" {
		installID = result.InstallStr
	}
	return deviceID, installID, nil
}

func (c *DeviceCredentials) GetToken() error {
	if c.DeviceID == "" {
		return fmt.Errorf("device_id is empty")
	}

	// ASR WebSocket 现在直接用官方客户端内置的固定 app key 鉴权，
	// 不再使用 settings 接口下发的 app_key（该值已不能用于后端路由）。
	c.Token = NormalizeToken(c.Token)
	return nil
}
