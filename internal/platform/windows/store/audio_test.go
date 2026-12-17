//go:build windows

package store

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"online_asr_go/internal/core/config"
)

func setTestRegistryString(t *testing.T, subKey, name, value string) {
	t.Helper()
	cmd := exec.Command("reg", "add", `HKCU\`+subKey, "/v", name, "/t", "REG_SZ", "/d", value, "/f")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("reg add REG_SZ failed: %v: %s", err, out)
	}
}

func setTestRegistryDWORD(t *testing.T, subKey, name string, value uint32) {
	t.Helper()
	cmd := exec.Command("reg", "add", `HKCU\`+subKey, "/v", name, "/t", "REG_DWORD", "/d", fmt.Sprintf("%d", value), "/f")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("reg add REG_DWORD failed: %v: %s", err, out)
	}
}

func registryValueExists(t *testing.T, subKey, name string) bool {
	t.Helper()
	cmd := exec.Command("reg", "query", `HKCU\`+subKey, "/v", name)
	return cmd.Run() == nil
}

func loadSubtitleAudioSourceForTest() (source string, deviceID uint32, err error) {
	cfg, err := LoadSubtitleAudioConfig()
	if err != nil {
		return config.AudioSourceSystem, config.DefaultInputDeviceID, err
	}
	return cfg.Source, cfg.DeviceID, nil
}

func saveSubtitleAudioSourceForTest(source string, deviceID uint32) error {
	return SaveSubtitleAudioConfig(config.SubtitleAudioConfig{
		Source:   source,
		DeviceID: deviceID,
	})
}

func TestInputDeviceMissingReadOnly(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	id, ok, err := LoadInputDeviceID()
	if err != nil || ok || id != 0 {
		t.Fatalf("LoadInputDeviceID() = (%d, %v, %v), want (0, false, nil)", id, ok, err)
	}
	if registryKeyExists(t, registrySubKey) {
		t.Fatalf("read-only LoadInputDeviceID must not create registry key %s", registrySubKey)
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("unexpected files created: %v", entries)
	}
}

func TestInputDeviceRoundTrip(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	if err := SaveInputDeviceID(3); err != nil {
		t.Fatalf("SaveInputDeviceID(3): %v", err)
	}
	if !registryKeyExists(t, registrySubKey) {
		t.Fatal("SaveInputDeviceID did not create registry key")
	}
	id, ok, err := LoadInputDeviceID()
	if err != nil || !ok || id != 3 {
		t.Fatalf("LoadInputDeviceID() = (%d, %v, %v), want (3, true, nil)", id, ok, err)
	}

	// 确认按 REG_DWORD 存储。
	out, err := exec.Command("reg", "query", `HKCU\`+registrySubKey, "/v", valueInputDeviceID).CombinedOutput()
	if err != nil {
		t.Fatalf("reg query failed: %v: %s", err, out)
	}
	if !strings.Contains(string(out), "REG_DWORD") {
		t.Fatalf("InputDeviceID is not REG_DWORD: %s", out)
	}

	if err := SaveInputDeviceID(7); err != nil {
		t.Fatalf("SaveInputDeviceID(7): %v", err)
	}
	id, ok, err = LoadInputDeviceID()
	if err != nil || !ok || id != 7 {
		t.Fatalf("LoadInputDeviceID() after overwrite = (%d, %v, %v), want (7, true, nil)", id, ok, err)
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("unexpected files created: %v", entries)
	}
}

func TestInputDeviceLegacyStringValue(t *testing.T) {
	withTestRegistry(t)

	setTestRegistryString(t, registrySubKey, valueInputDeviceID, "12")
	id, ok, err := LoadInputDeviceID()
	if err != nil || !ok || id != 12 {
		t.Fatalf("LoadInputDeviceID() from REG_SZ = (%d, %v, %v), want (12, true, nil)", id, ok, err)
	}

	setTestRegistryString(t, registrySubKey, valueInputDeviceID, " 0xFFFFFFFF ")
	id, ok, err = LoadInputDeviceID()
	if err != nil || !ok || id != config.DefaultInputDeviceID {
		t.Fatalf("LoadInputDeviceID() from hex REG_SZ = (%d, %v, %v), want (%d, true, nil)", id, ok, err, config.DefaultInputDeviceID)
	}
}

func TestInputDeviceResetToDefault(t *testing.T) {
	withTestRegistry(t)

	// 键不存在时恢复默认不应报错，也不应创建键。
	if err := SaveInputDeviceID(config.DefaultInputDeviceID); err != nil {
		t.Fatalf("SaveInputDeviceID(default) on missing key: %v", err)
	}
	if registryKeyExists(t, registrySubKey) {
		t.Fatal("resetting to default must not create registry key")
	}

	if err := SaveInputDeviceID(5); err != nil {
		t.Fatalf("SaveInputDeviceID(5): %v", err)
	}
	if err := SaveInputDeviceID(config.DefaultInputDeviceID); err != nil {
		t.Fatalf("SaveInputDeviceID(default): %v", err)
	}
	id, ok, err := LoadInputDeviceID()
	if err != nil || ok || id != 0 {
		t.Fatalf("LoadInputDeviceID() after reset = (%d, %v, %v), want (0, false, nil)", id, ok, err)
	}
	// 再次删除不存在的值仍应成功。
	if err := SaveInputDeviceID(config.DefaultInputDeviceID); err != nil {
		t.Fatalf("second SaveInputDeviceID(default): %v", err)
	}
}

func TestSubtitleAudioSourceDefaultsReadOnly(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	source, deviceID, err := loadSubtitleAudioSourceForTest()
	if err != nil || source != config.AudioSourceSystem || deviceID != config.DefaultInputDeviceID {
		t.Fatalf("loadSubtitleAudioSourceForTest() = (%q, %d, %v), want (%q, %d, nil)",
			source, deviceID, err, config.AudioSourceSystem, config.DefaultInputDeviceID)
	}
	if registryKeyExists(t, registrySubKey) {
		t.Fatalf("read-only LoadSubtitleAudioSource must not create registry key %s", registrySubKey)
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("unexpected files created: %v", entries)
	}
}

func TestSubtitleAudioSourceMicDefaultOnFreshKey(t *testing.T) {
	withTestRegistry(t)

	if err := saveSubtitleAudioSourceForTest(config.AudioSourceMic, config.DefaultInputDeviceID); err != nil {
		t.Fatalf("saveSubtitleAudioSourceForTest(mic,default) on missing key: %v", err)
	}
	if !registryValueExists(t, registrySubKey, valueSubtitleAudioSource) {
		t.Fatal("SubtitleAudioSource should be written")
	}
	if registryValueExists(t, registrySubKey, valueSubtitleAudioDeviceID) {
		t.Fatal("SubtitleAudioDeviceID should not be written for default device")
	}
	source, deviceID, err := loadSubtitleAudioSourceForTest()
	if err != nil || source != config.AudioSourceMic || deviceID != config.DefaultInputDeviceID {
		t.Fatalf("loadSubtitleAudioSourceForTest() = (%q, %d, %v), want (mic, %d, nil)",
			source, deviceID, err, config.DefaultInputDeviceID)
	}
}

func TestSubtitleAudioSourceRoundTrip(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	if err := saveSubtitleAudioSourceForTest(config.AudioSourceMic, 3); err != nil {
		t.Fatalf("saveSubtitleAudioSourceForTest(mic,3): %v", err)
	}
	if !registryKeyExists(t, registrySubKey) {
		t.Fatal("SaveSubtitleAudioSource did not create registry key")
	}
	source, deviceID, err := loadSubtitleAudioSourceForTest()
	if err != nil || source != config.AudioSourceMic || deviceID != 3 {
		t.Fatalf("loadSubtitleAudioSourceForTest() = (%q, %d, %v), want (mic, 3, nil)", source, deviceID, err)
	}

	out, err := exec.Command("reg", "query", `HKCU\`+registrySubKey, "/v", valueSubtitleAudioSource).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "REG_SZ") {
		t.Fatalf("SubtitleAudioSource should be REG_SZ: %v: %s", err, out)
	}
	out, err = exec.Command("reg", "query", `HKCU\`+registrySubKey, "/v", valueSubtitleAudioDeviceID).CombinedOutput()
	if err != nil || !strings.Contains(string(out), "REG_DWORD") {
		t.Fatalf("SubtitleAudioDeviceID should be REG_DWORD: %v: %s", err, out)
	}

	// 覆盖麦克风设备 ID。
	if err := saveSubtitleAudioSourceForTest(config.AudioSourceMic, 7); err != nil {
		t.Fatalf("saveSubtitleAudioSourceForTest(mic,7): %v", err)
	}
	source, deviceID, err = loadSubtitleAudioSourceForTest()
	if err != nil || source != config.AudioSourceMic || deviceID != 7 {
		t.Fatalf("loadSubtitleAudioSourceForTest() overwrite = (%q, %d, %v), want (mic, 7, nil)", source, deviceID, err)
	}

	// mic + 默认设备：删除设备值，读取返回 DefaultDeviceID。
	if err := saveSubtitleAudioSourceForTest(config.AudioSourceMic, config.DefaultInputDeviceID); err != nil {
		t.Fatalf("saveSubtitleAudioSourceForTest(mic,default): %v", err)
	}
	if registryValueExists(t, registrySubKey, valueSubtitleAudioDeviceID) {
		t.Fatal("SubtitleAudioDeviceID should be deleted for default device")
	}
	source, deviceID, err = loadSubtitleAudioSourceForTest()
	if err != nil || source != config.AudioSourceMic || deviceID != config.DefaultInputDeviceID {
		t.Fatalf("loadSubtitleAudioSourceForTest() mic/default = (%q, %d, %v), want (mic, %d, nil)",
			source, deviceID, err, config.DefaultInputDeviceID)
	}

	// 切回 system：读取忽略旧的设备值。
	if err := saveSubtitleAudioSourceForTest(config.AudioSourceMic, 9); err != nil {
		t.Fatalf("saveSubtitleAudioSourceForTest(mic,9): %v", err)
	}
	if err := saveSubtitleAudioSourceForTest(config.AudioSourceSystem, 9); err != nil {
		t.Fatalf("saveSubtitleAudioSourceForTest(system,9): %v", err)
	}
	source, deviceID, err = loadSubtitleAudioSourceForTest()
	if err != nil || source != config.AudioSourceSystem || deviceID != config.DefaultInputDeviceID {
		t.Fatalf("loadSubtitleAudioSourceForTest() system = (%q, %d, %v), want (system, %d, nil)",
			source, deviceID, err, config.DefaultInputDeviceID)
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("unexpected files created: %v", entries)
	}
}

func TestSubtitleAudioSourceInvalidAndMissingDevice(t *testing.T) {
	withTestRegistry(t)

	// 非法 source 归一为 system。
	if err := saveSubtitleAudioSourceForTest("bogus", 4); err != nil {
		t.Fatalf("saveSubtitleAudioSourceForTest(bogus): %v", err)
	}
	out, err := exec.Command("reg", "query", `HKCU\`+registrySubKey, "/v", valueSubtitleAudioSource).CombinedOutput()
	if err != nil || !strings.Contains(string(out), config.AudioSourceSystem) {
		t.Fatalf("invalid source should be normalized to system: %v: %s", err, out)
	}
	source, deviceID, err := loadSubtitleAudioSourceForTest()
	if err != nil || source != config.AudioSourceSystem || deviceID != config.DefaultInputDeviceID {
		t.Fatalf("loadSubtitleAudioSourceForTest() after invalid = (%q, %d, %v)", source, deviceID, err)
	}

	// 注册表里被手工写入非法字符串 / 错误类型时按默认处理，不报错。
	setTestRegistryString(t, registrySubKey, valueSubtitleAudioSource, "unknown")
	source, deviceID, err = loadSubtitleAudioSourceForTest()
	if err != nil || source != config.AudioSourceSystem || deviceID != config.DefaultInputDeviceID {
		t.Fatalf("loadSubtitleAudioSourceForTest() invalid string = (%q, %d, %v)", source, deviceID, err)
	}
	setTestRegistryDWORD(t, registrySubKey, valueSubtitleAudioSource, 1)
	source, deviceID, err = loadSubtitleAudioSourceForTest()
	if err != nil || source != config.AudioSourceSystem || deviceID != config.DefaultInputDeviceID {
		t.Fatalf("loadSubtitleAudioSourceForTest() wrong type = (%q, %d, %v)", source, deviceID, err)
	}

	// source=mic 但缺少 SubtitleAudioDeviceID 时返回 DefaultDeviceID。
	setTestRegistryString(t, registrySubKey, valueSubtitleAudioSource, config.AudioSourceMic)
	source, deviceID, err = loadSubtitleAudioSourceForTest()
	if err != nil || source != config.AudioSourceMic || deviceID != config.DefaultInputDeviceID {
		t.Fatalf("loadSubtitleAudioSourceForTest() mic missing device = (%q, %d, %v)", source, deviceID, err)
	}

	// 设备值类型错误也回退默认，不报错。
	setTestRegistryString(t, registrySubKey, valueSubtitleAudioDeviceID, "not-a-dword")
	source, deviceID, err = loadSubtitleAudioSourceForTest()
	if err != nil || source != config.AudioSourceMic || deviceID != config.DefaultInputDeviceID {
		t.Fatalf("loadSubtitleAudioSourceForTest() mic bad device = (%q, %d, %v)", source, deviceID, err)
	}
}

func TestSubtitleAudioConfigDefaultsReadOnly(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	cfg, err := LoadSubtitleAudioConfig()
	want := config.SubtitleAudioConfig{Source: config.AudioSourceSystem, DeviceID: config.DefaultInputDeviceID}
	if err != nil || cfg != want {
		t.Fatalf("LoadSubtitleAudioConfig() = (%+v, %v), want (%+v, nil)", cfg, err, want)
	}
	if registryKeyExists(t, registrySubKey) {
		t.Fatalf("read-only LoadSubtitleAudioConfig must not create registry key %s", registrySubKey)
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("unexpected files created: %v", entries)
	}
}

func TestSubtitleAudioProcessConfigRoundTripAndCleanup(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	processCfg := config.SubtitleAudioConfig{
		Source:           config.AudioSourceProcess,
		DeviceID:         config.DefaultInputDeviceID,
		ProcessPath:      `C:\Program Files\Google\Chrome\Application\chrome.exe`,
		ProcessPID:       45532,
		ProcessStartTime: 133000000000000000,
	}
	if err := SaveSubtitleAudioConfig(processCfg); err != nil {
		t.Fatalf("SaveSubtitleAudioConfig(process): %v", err)
	}
	got, err := LoadSubtitleAudioConfig()
	if err != nil || got != processCfg {
		t.Fatalf("LoadSubtitleAudioConfig(process) = (%+v, %v), want (%+v, nil)", got, err, processCfg)
	}
	if !registryValueExists(t, registrySubKey, valueSubtitleAudioProcessPath) ||
		!registryValueExists(t, registrySubKey, valueSubtitleAudioProcessPID) ||
		!registryValueExists(t, registrySubKey, valueSubtitleAudioProcessStart) {
		t.Fatal("process config values should be written")
	}
	if registryValueExists(t, registrySubKey, valueSubtitleAudioDeviceID) {
		t.Fatal("process config should clear SubtitleAudioDeviceID")
	}
	for value, wantType := range map[string]string{
		valueSubtitleAudioSource:       "REG_SZ",
		valueSubtitleAudioProcessPath:  "REG_SZ",
		valueSubtitleAudioProcessPID:   "REG_DWORD",
		valueSubtitleAudioProcessStart: "REG_QWORD",
	} {
		out, err := exec.Command("reg", "query", `HKCU\`+registrySubKey, "/v", value).CombinedOutput()
		if err != nil || !strings.Contains(string(out), wantType) {
			t.Fatalf("registry value %s type = %s, want %s (err=%v): %s", value, strings.TrimSpace(string(out)), wantType, err, out)
		}
	}
	source, deviceID, err := loadSubtitleAudioSourceForTest()
	if err != nil || source != config.AudioSourceProcess || deviceID != config.DefaultInputDeviceID {
		t.Fatalf("LoadSubtitleAudioSource(process) = (%q, %d, %v)", source, deviceID, err)
	}

	// 切到 mic：写入设备值并清理 process 遗留值。
	if err := SaveSubtitleAudioConfig(config.SubtitleAudioConfig{Source: config.AudioSourceMic, DeviceID: 7}); err != nil {
		t.Fatalf("SaveSubtitleAudioConfig(mic): %v", err)
	}
	got, err = LoadSubtitleAudioConfig()
	if err != nil || got.Source != config.AudioSourceMic || got.DeviceID != 7 || got.ProcessPath != "" || got.ProcessPID != 0 || got.ProcessStartTime != 0 {
		t.Fatalf("LoadSubtitleAudioConfig(mic) = (%+v, %v)", got, err)
	}
	if registryValueExists(t, registrySubKey, valueSubtitleAudioProcessPath) ||
		registryValueExists(t, registrySubKey, valueSubtitleAudioProcessPID) ||
		registryValueExists(t, registrySubKey, valueSubtitleAudioProcessStart) {
		t.Fatal("mic config should clear process values")
	}

	// 切到 system：清理 mic 与 process 值。
	if err := SaveSubtitleAudioConfig(config.SubtitleAudioConfig{Source: config.AudioSourceSystem}); err != nil {
		t.Fatalf("SaveSubtitleAudioConfig(system): %v", err)
	}
	got, err = LoadSubtitleAudioConfig()
	wantSystem := config.SubtitleAudioConfig{Source: config.AudioSourceSystem, DeviceID: config.DefaultInputDeviceID}
	if err != nil || got != wantSystem {
		t.Fatalf("LoadSubtitleAudioConfig(system) = (%+v, %v)", got, err)
	}
	if registryValueExists(t, registrySubKey, valueSubtitleAudioDeviceID) ||
		registryValueExists(t, registrySubKey, valueSubtitleAudioProcessPath) {
		t.Fatal("system config should clear device and process values")
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("unexpected files created: %v", entries)
	}
}

func TestSubtitleAudioProcessInvalidFallback(t *testing.T) {
	withTestRegistry(t)

	// Save process without path normalizes to system and clears process values.
	if err := SaveSubtitleAudioConfig(config.SubtitleAudioConfig{Source: config.AudioSourceProcess, ProcessPath: "   ", ProcessPID: 1}); err != nil {
		t.Fatalf("SaveSubtitleAudioConfig(empty path): %v", err)
	}
	got, err := LoadSubtitleAudioConfig()
	if err != nil || got.Source != config.AudioSourceSystem || got.ProcessPath != "" {
		t.Fatalf("empty path config = (%+v, %v), want system", got, err)
	}
	if registryValueExists(t, registrySubKey, valueSubtitleAudioProcessPath) ||
		registryValueExists(t, registrySubKey, valueSubtitleAudioProcessPID) {
		t.Fatal("empty process path should not leave process values")
	}

	// Registry manually set to process without path -> system.
	setTestRegistryString(t, registrySubKey, valueSubtitleAudioSource, config.AudioSourceProcess)
	got, err = LoadSubtitleAudioConfig()
	if err != nil || got.Source != config.AudioSourceSystem || got.ProcessPath != "" {
		t.Fatalf("process source missing path = (%+v, %v), want system", got, err)
	}
	if registryValueExists(t, registrySubKey, valueSubtitleAudioProcessPath) {
		t.Fatal("read-only load must not create process path")
	}

	// Wrong PID/QWORD types are tolerated as zero hints but keep path.
	setTestRegistryString(t, registrySubKey, valueSubtitleAudioProcessPath, `C:\Apps\player.exe`)
	setTestRegistryString(t, registrySubKey, valueSubtitleAudioProcessPID, "not-a-dword")
	setTestRegistryString(t, registrySubKey, valueSubtitleAudioProcessStart, "not-a-qword")
	got, err = LoadSubtitleAudioConfig()
	want := config.SubtitleAudioConfig{
		Source:      config.AudioSourceProcess,
		DeviceID:    config.DefaultInputDeviceID,
		ProcessPath: `C:\Apps\player.exe`,
	}
	if err != nil || got != want {
		t.Fatalf("process config bad hints = (%+v, %v), want (%+v, nil)", got, err, want)
	}
}
