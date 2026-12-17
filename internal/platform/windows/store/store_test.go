//go:build windows

package store

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"online_asr_go/device"
)

// withTestRegistry redirects the store package to a throwaway registry key so
// tests never touch the user's real HKCU\Software\DoubaoIME configuration.
func withTestRegistry(t *testing.T) {
	t.Helper()
	old := registrySubKey
	registrySubKey = fmt.Sprintf(`Software\DoubaoIME_test_%d_%d`, os.Getpid(), time.Now().UnixNano())
	full := `HKCU\` + registrySubKey
	t.Cleanup(func() {
		registrySubKey = old
		_ = exec.Command("reg", "delete", full, "/f").Run()
	})
}

func registryKeyExists(t *testing.T, subKey string) bool {
	t.Helper()
	cmd := exec.Command("reg", "query", `HKCU\`+subKey)
	return cmd.Run() == nil
}

func TestMissingReturnsFalse(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	c, ok, err := LoadCredentials()
	if err != nil || ok || c != nil {
		t.Fatalf("LoadCredentials() = (%v, %v, %v), want (nil, false, nil)", c, ok, err)
	}
	h, ok, err := LoadHotkey()
	if err != nil || ok || h != "" {
		t.Fatalf("LoadHotkey() = (%q, %v, %v), want (\"\", false, nil)", h, ok, err)
	}
	if registryKeyExists(t, registrySubKey) {
		t.Fatalf("read-only loads must not create registry key %s", registrySubKey)
	}
}

func TestCredentialsRoundTrip(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	want := &device.DeviceCredentials{
		DeviceID:   "4465538169052652",
		InstallID:  "4465538169056748",
		CDID:       "22017a71-8ee4-421a-bbb7-758bff54e87e",
		OpenUDID:   "7e061de151c46507",
		ClientUDID: "ebd055f8-0f20-44c3-bd0d-06861c5ca461",
		Token:      "legacy-app-key",
	}
	if err := SaveCredentials(want); err != nil {
		t.Fatalf("SaveCredentials: %v", err)
	}
	got, ok, err := LoadCredentials()
	if err != nil || !ok {
		t.Fatalf("LoadCredentials: (%v, %v)", ok, err)
	}
	want.Token = device.ASRAppKey
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LoadCredentials = %+v, want %+v", got, want)
	}

	// Empty token is normalized on save as well.
	empty := *want
	empty.DeviceID = "other-device"
	empty.Token = ""
	if err := SaveCredentials(&empty); err != nil {
		t.Fatalf("SaveCredentials(empty token): %v", err)
	}
	got, ok, err = LoadCredentials()
	if err != nil || !ok {
		t.Fatalf("LoadCredentials after overwrite: (%v, %v)", ok, err)
	}
	if got.DeviceID != "other-device" || got.Token != device.ASRAppKey {
		t.Fatalf("unexpected overwritten credentials: %+v", got)
	}

	if err := SaveCredentials(nil); err == nil {
		t.Fatal("SaveCredentials(nil) should fail")
	}
}

func TestLoadCredentialsNormalizesStoredToken(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	setTestRegistryString(t, registrySubKey, valueDeviceID, "123")
	setTestRegistryString(t, registrySubKey, valueInstallID, "456")
	setTestRegistryString(t, registrySubKey, valueToken, "stale-token")

	creds, ok, err := LoadCredentials()
	if err != nil || !ok {
		t.Fatalf("LoadCredentials() = (%v, %v, %v)", creds, ok, err)
	}
	if creds.DeviceID != "123" || creds.InstallID != "456" || creds.Token != device.ASRAppKey {
		t.Fatalf("LoadCredentials() = %+v, want normalized token %q", creds, device.ASRAppKey)
	}
}

func TestHotkeyRoundTrip(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	if err := SaveHotkey("Ctrl+Shift+Space"); err != nil {
		t.Fatalf("SaveHotkey: %v", err)
	}
	got, ok, err := LoadHotkey()
	if err != nil || !ok || got != "Ctrl+Shift+Space" {
		t.Fatalf("LoadHotkey() = (%q, %v, %v), want (Ctrl+Shift+Space, true, nil)", got, ok, err)
	}
	if err := SaveHotkey("Alt+Shift+H"); err != nil {
		t.Fatalf("SaveHotkey overwrite: %v", err)
	}
	got, ok, err = LoadHotkey()
	if err != nil || !ok || got != "Alt+Shift+H" {
		t.Fatalf("LoadHotkey() after overwrite = (%q, %v, %v)", got, ok, err)
	}
	if err := SaveHotkey(""); err == nil {
		t.Fatal("SaveHotkey(\"\") should fail")
	}
}

func TestLegacyFileMigrationReadOnly(t *testing.T) {
	withTestRegistry(t)
	dir := t.TempDir()
	t.Chdir(dir)

	regJSON := []byte(`{"device_id":"123","install_id":"456","cdid":"c","openudid":"o","clientudid":"u","token":"old-key"}`)
	cfgJSON := []byte(`{"hotkey":"Alt+Shift+H"}`)
	regPath := filepath.Join(dir, "reg.json")
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(regPath, regJSON, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, cfgJSON, 0644); err != nil {
		t.Fatal(err)
	}

	creds, ok, err := LoadCredentials()
	if err != nil || !ok {
		t.Fatalf("LoadCredentials migration: (%v, %v)", ok, err)
	}
	if creds.DeviceID != "123" || creds.InstallID != "456" || creds.Token != device.ASRAppKey {
		t.Fatalf("unexpected migrated credentials: %+v", creds)
	}
	if !registryKeyExists(t, registrySubKey) {
		t.Fatal("migration did not write registry key")
	}

	hk, ok, err := LoadHotkey()
	if err != nil || !ok || hk != "Alt+Shift+H" {
		t.Fatalf("LoadHotkey migration: (%q, %v, %v)", hk, ok, err)
	}

	// Legacy files must be left untouched and no new files may appear.
	if data, err := os.ReadFile(regPath); err != nil || string(data) != string(regJSON) {
		t.Fatalf("reg.json was modified: %q, %v", data, err)
	}
	if data, err := os.ReadFile(cfgPath); err != nil || string(data) != string(cfgJSON) {
		t.Fatalf("config.json was modified: %q, %v", data, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("unexpected files created in legacy dir: %v", entries)
	}

	// Values now live in the registry: loading from an unrelated directory works.
	t.Chdir(t.TempDir())
	creds, ok, err = LoadCredentials()
	if err != nil || !ok || creds.DeviceID != "123" {
		t.Fatalf("registry load after migration: (%v, %v, %v)", creds, ok, err)
	}
	hk, ok, err = LoadHotkey()
	if err != nil || !ok || hk != "Alt+Shift+H" {
		t.Fatalf("registry hotkey load after migration: (%q, %v, %v)", hk, ok, err)
	}
}
