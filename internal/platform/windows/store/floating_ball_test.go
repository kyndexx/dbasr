//go:build windows

package store

import (
	"os"
	"reflect"
	"testing"

	"online_asr_go/internal/core/config"
)

func TestFloatingBallDefaultsWhenMissing(t *testing.T) {
	withTestRegistry(t)
	dir := t.TempDir()
	t.Chdir(dir)

	got, err := LoadFloatingBallConfig()
	if err != nil {
		t.Fatalf("LoadFloatingBallConfig: %v", err)
	}
	want := config.DefaultFloatingBallConfig()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LoadFloatingBallConfig() = %+v, want %+v", got, want)
	}
	if want.Enabled || want.HasCustomPos || want.PosX != 0 || want.PosY != 0 {
		t.Fatalf("unexpected defaults: %+v", want)
	}
	if registryKeyExists(t, registrySubKey) {
		t.Fatalf("read-only load must not create registry key %s", registrySubKey)
	}
	assertNoFiles(t, dir)
}

func TestFloatingBallRoundTrip(t *testing.T) {
	withTestRegistry(t)
	dir := t.TempDir()
	t.Chdir(dir)

	want := config.FloatingBallConfig{Enabled: true, PosX: -320, PosY: 180, HasCustomPos: true}
	if err := SaveFloatingBallConfig(want); err != nil {
		t.Fatalf("SaveFloatingBallConfig: %v", err)
	}
	if !registryKeyExists(t, registrySubKey) {
		t.Fatal("SaveFloatingBallConfig did not create registry key")
	}
	got, err := LoadFloatingBallConfig()
	if err != nil {
		t.Fatalf("LoadFloatingBallConfig: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LoadFloatingBallConfig() = %+v, want %+v", got, want)
	}

	second := config.FloatingBallConfig{Enabled: false, PosX: 1912, PosY: 968, HasCustomPos: true}
	if err := SaveFloatingBallConfig(second); err != nil {
		t.Fatalf("SaveFloatingBallConfig overwrite: %v", err)
	}
	got, err = LoadFloatingBallConfig()
	if err != nil {
		t.Fatalf("LoadFloatingBallConfig after overwrite: %v", err)
	}
	if !reflect.DeepEqual(got, second) {
		t.Fatalf("LoadFloatingBallConfig after overwrite = %+v, want %+v", got, second)
	}
	assertNoFiles(t, dir)
}

func TestFloatingBallInvalidValuesFallbackDefaults(t *testing.T) {
	withTestRegistry(t)
	dir := t.TempDir()
	t.Chdir(dir)

	hKey, err := createKey()
	if err != nil {
		t.Fatalf("createKey: %v", err)
	}
	raw := map[string]string{
		valueFloatingBallEnabled:      "maybe",
		valueFloatingBallPosX:         "not-a-number",
		valueFloatingBallPosY:         "12.5",
		valueFloatingBallHasCustomPos: "perhaps",
	}
	for name, value := range raw {
		if err := setString(hKey, name, value); err != nil {
			procRegCloseKey.Call(hKey)
			t.Fatalf("setString(%s): %v", name, err)
		}
	}
	procRegCloseKey.Call(hKey)

	got, err := LoadFloatingBallConfig()
	if err != nil {
		t.Fatalf("LoadFloatingBallConfig: %v", err)
	}
	want := config.DefaultFloatingBallConfig()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LoadFloatingBallConfig() = %+v, want defaults %+v", got, want)
	}
	assertNoFiles(t, dir)
}

func TestFloatingBallPartialValuesKeepDefaults(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	hKey, err := createKey()
	if err != nil {
		t.Fatalf("createKey: %v", err)
	}
	valid := map[string]string{
		valueFloatingBallEnabled: "true",
		valueFloatingBallPosY:    "500",
	}
	for name, value := range valid {
		if err := setString(hKey, name, value); err != nil {
			procRegCloseKey.Call(hKey)
			t.Fatalf("setString(%s): %v", name, err)
		}
	}
	procRegCloseKey.Call(hKey)

	got, err := LoadFloatingBallConfig()
	if err != nil {
		t.Fatalf("LoadFloatingBallConfig: %v", err)
	}
	if !got.Enabled || got.PosY != 500 {
		t.Fatalf("valid partial values not loaded: %+v", got)
	}
	if got.PosX != 0 || got.HasCustomPos {
		t.Fatalf("missing values did not fall back to defaults: %+v", got)
	}
}

func TestFloatingBallLoadReadOnlyOnEmptyKey(t *testing.T) {
	withTestRegistry(t)
	dir := t.TempDir()
	t.Chdir(dir)

	hKey, err := createKey()
	if err != nil {
		t.Fatalf("createKey: %v", err)
	}
	procRegCloseKey.Call(hKey)

	got, err := LoadFloatingBallConfig()
	if err != nil {
		t.Fatalf("LoadFloatingBallConfig: %v", err)
	}
	if !reflect.DeepEqual(got, config.DefaultFloatingBallConfig()) {
		t.Fatalf("empty key = %+v, want defaults", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("unexpected files created: %v", entries)
	}
}
