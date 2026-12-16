package store

import (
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
