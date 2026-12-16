package store

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"online_asr_go/mic"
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
	if err != nil || !ok || id != mic.DefaultDeviceID {
		t.Fatalf("LoadInputDeviceID() from hex REG_SZ = (%d, %v, %v), want (%d, true, nil)", id, ok, err, mic.DefaultDeviceID)
	}
}

func TestInputDeviceResetToDefault(t *testing.T) {
	withTestRegistry(t)

	// 键不存在时恢复默认不应报错，也不应创建键。
	if err := SaveInputDeviceID(mic.DefaultDeviceID); err != nil {
		t.Fatalf("SaveInputDeviceID(default) on missing key: %v", err)
	}
	if registryKeyExists(t, registrySubKey) {
		t.Fatal("resetting to default must not create registry key")
	}

	if err := SaveInputDeviceID(5); err != nil {
		t.Fatalf("SaveInputDeviceID(5): %v", err)
	}
	if err := SaveInputDeviceID(mic.DefaultDeviceID); err != nil {
		t.Fatalf("SaveInputDeviceID(default): %v", err)
	}
	id, ok, err := LoadInputDeviceID()
	if err != nil || ok || id != 0 {
		t.Fatalf("LoadInputDeviceID() after reset = (%d, %v, %v), want (0, false, nil)", id, ok, err)
	}
	// 再次删除不存在的值仍应成功。
	if err := SaveInputDeviceID(mic.DefaultDeviceID); err != nil {
		t.Fatalf("second SaveInputDeviceID(default): %v", err)
	}
}

func TestSubtitleAudioSourceDefaultsReadOnly(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	source, deviceID, err := LoadSubtitleAudioSource()
	if err != nil || source != AudioSourceSystem || deviceID != mic.DefaultDeviceID {
		t.Fatalf("LoadSubtitleAudioSource() = (%q, %d, %v), want (%q, %d, nil)",
			source, deviceID, err, AudioSourceSystem, mic.DefaultDeviceID)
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

	if err := SaveSubtitleAudioSource(AudioSourceMic, mic.DefaultDeviceID); err != nil {
		t.Fatalf("SaveSubtitleAudioSource(mic,default) on missing key: %v", err)
	}
	if !registryValueExists(t, registrySubKey, valueSubtitleAudioSource) {
		t.Fatal("SubtitleAudioSource should be written")
	}
	if registryValueExists(t, registrySubKey, valueSubtitleAudioDeviceID) {
		t.Fatal("SubtitleAudioDeviceID should not be written for default device")
	}
	source, deviceID, err := LoadSubtitleAudioSource()
	if err != nil || source != AudioSourceMic || deviceID != mic.DefaultDeviceID {
		t.Fatalf("LoadSubtitleAudioSource() = (%q, %d, %v), want (mic, %d, nil)",
			source, deviceID, err, mic.DefaultDeviceID)
	}
}

func TestSubtitleAudioSourceRoundTrip(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	if err := SaveSubtitleAudioSource(AudioSourceMic, 3); err != nil {
		t.Fatalf("SaveSubtitleAudioSource(mic,3): %v", err)
	}
	if !registryKeyExists(t, registrySubKey) {
		t.Fatal("SaveSubtitleAudioSource did not create registry key")
	}
	source, deviceID, err := LoadSubtitleAudioSource()
	if err != nil || source != AudioSourceMic || deviceID != 3 {
		t.Fatalf("LoadSubtitleAudioSource() = (%q, %d, %v), want (mic, 3, nil)", source, deviceID, err)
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
	if err := SaveSubtitleAudioSource(AudioSourceMic, 7); err != nil {
		t.Fatalf("SaveSubtitleAudioSource(mic,7): %v", err)
	}
	source, deviceID, err = LoadSubtitleAudioSource()
	if err != nil || source != AudioSourceMic || deviceID != 7 {
		t.Fatalf("LoadSubtitleAudioSource() overwrite = (%q, %d, %v), want (mic, 7, nil)", source, deviceID, err)
	}

	// mic + 默认设备：删除设备值，读取返回 DefaultDeviceID。
	if err := SaveSubtitleAudioSource(AudioSourceMic, mic.DefaultDeviceID); err != nil {
		t.Fatalf("SaveSubtitleAudioSource(mic,default): %v", err)
	}
	if registryValueExists(t, registrySubKey, valueSubtitleAudioDeviceID) {
		t.Fatal("SubtitleAudioDeviceID should be deleted for default device")
	}
	source, deviceID, err = LoadSubtitleAudioSource()
	if err != nil || source != AudioSourceMic || deviceID != mic.DefaultDeviceID {
		t.Fatalf("LoadSubtitleAudioSource() mic/default = (%q, %d, %v), want (mic, %d, nil)",
			source, deviceID, err, mic.DefaultDeviceID)
	}

	// 切回 system：读取忽略旧的设备值。
	if err := SaveSubtitleAudioSource(AudioSourceMic, 9); err != nil {
		t.Fatalf("SaveSubtitleAudioSource(mic,9): %v", err)
	}
	if err := SaveSubtitleAudioSource(AudioSourceSystem, 9); err != nil {
		t.Fatalf("SaveSubtitleAudioSource(system,9): %v", err)
	}
	source, deviceID, err = LoadSubtitleAudioSource()
	if err != nil || source != AudioSourceSystem || deviceID != mic.DefaultDeviceID {
		t.Fatalf("LoadSubtitleAudioSource() system = (%q, %d, %v), want (system, %d, nil)",
			source, deviceID, err, mic.DefaultDeviceID)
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
	if err := SaveSubtitleAudioSource("bogus", 4); err != nil {
		t.Fatalf("SaveSubtitleAudioSource(bogus): %v", err)
	}
	out, err := exec.Command("reg", "query", `HKCU\`+registrySubKey, "/v", valueSubtitleAudioSource).CombinedOutput()
	if err != nil || !strings.Contains(string(out), AudioSourceSystem) {
		t.Fatalf("invalid source should be normalized to system: %v: %s", err, out)
	}
	source, deviceID, err := LoadSubtitleAudioSource()
	if err != nil || source != AudioSourceSystem || deviceID != mic.DefaultDeviceID {
		t.Fatalf("LoadSubtitleAudioSource() after invalid = (%q, %d, %v)", source, deviceID, err)
	}

	// 注册表里被手工写入非法字符串 / 错误类型时按默认处理，不报错。
	setTestRegistryString(t, registrySubKey, valueSubtitleAudioSource, "unknown")
	source, deviceID, err = LoadSubtitleAudioSource()
	if err != nil || source != AudioSourceSystem || deviceID != mic.DefaultDeviceID {
		t.Fatalf("LoadSubtitleAudioSource() invalid string = (%q, %d, %v)", source, deviceID, err)
	}
	setTestRegistryDWORD(t, registrySubKey, valueSubtitleAudioSource, 1)
	source, deviceID, err = LoadSubtitleAudioSource()
	if err != nil || source != AudioSourceSystem || deviceID != mic.DefaultDeviceID {
		t.Fatalf("LoadSubtitleAudioSource() wrong type = (%q, %d, %v)", source, deviceID, err)
	}

	// source=mic 但缺少 SubtitleAudioDeviceID 时返回 DefaultDeviceID。
	setTestRegistryString(t, registrySubKey, valueSubtitleAudioSource, AudioSourceMic)
	source, deviceID, err = LoadSubtitleAudioSource()
	if err != nil || source != AudioSourceMic || deviceID != mic.DefaultDeviceID {
		t.Fatalf("LoadSubtitleAudioSource() mic missing device = (%q, %d, %v)", source, deviceID, err)
	}

	// 设备值类型错误也回退默认，不报错。
	setTestRegistryString(t, registrySubKey, valueSubtitleAudioDeviceID, "not-a-dword")
	source, deviceID, err = LoadSubtitleAudioSource()
	if err != nil || source != AudioSourceMic || deviceID != mic.DefaultDeviceID {
		t.Fatalf("LoadSubtitleAudioSource() mic bad device = (%q, %d, %v)", source, deviceID, err)
	}
}
