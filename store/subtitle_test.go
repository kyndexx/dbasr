package store

import (
	"os"
	"reflect"
	"testing"
)

func assertNoFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("unexpected files created in %s: %v", dir, entries)
	}
}

func TestSubtitleDefaultsWhenMissing(t *testing.T) {
	withTestRegistry(t)
	dir := t.TempDir()
	t.Chdir(dir)

	got, err := LoadSubtitleConfig()
	if err != nil {
		t.Fatalf("LoadSubtitleConfig: %v", err)
	}
	want := DefaultSubtitleConfig()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LoadSubtitleConfig() = %+v, want %+v", got, want)
	}
	if want.Hotkey != "Ctrl+Alt+H" || want.FontSize != 17 || want.Lines != 2 ||
		want.Opacity != 50 || want.Width != 540 || !want.ClickThrough || !want.Locked || want.HasCustomPos {
		t.Fatalf("unexpected defaults: %+v", want)
	}
	if registryKeyExists(t, registrySubKey) {
		t.Fatalf("read-only load must not create registry key %s", registrySubKey)
	}
	assertNoFiles(t, dir)
}

func TestSubtitleRoundTrip(t *testing.T) {
	withTestRegistry(t)
	dir := t.TempDir()
	t.Chdir(dir)

	want := SubtitleConfig{
		Hotkey:       "Ctrl+Shift+J",
		FontSize:     22,
		Lines:        3,
		Opacity:      72,
		Width:        680,
		ClickThrough: false,
		Locked:       false,
		PosX:         -320,
		PosY:         180,
		HasCustomPos: true,
	}
	if err := SaveSubtitleConfig(want); err != nil {
		t.Fatalf("SaveSubtitleConfig: %v", err)
	}
	if !registryKeyExists(t, registrySubKey) {
		t.Fatal("SaveSubtitleConfig did not create registry key")
	}
	got, err := LoadSubtitleConfig()
	if err != nil {
		t.Fatalf("LoadSubtitleConfig: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LoadSubtitleConfig() = %+v, want %+v", got, want)
	}

	// Overwrite back to boundary values.
	second := SubtitleConfig{
		Hotkey:       "Ctrl+Alt+H",
		FontSize:     SubtitleMinFontSize,
		Lines:        SubtitleMaxLines,
		Opacity:      SubtitleMinOpacity,
		Width:        SubtitleMaxWidth,
		ClickThrough: true,
		Locked:       true,
	}
	if err := SaveSubtitleConfig(second); err != nil {
		t.Fatalf("SaveSubtitleConfig overwrite: %v", err)
	}
	got, err = LoadSubtitleConfig()
	if err != nil {
		t.Fatalf("LoadSubtitleConfig after overwrite: %v", err)
	}
	if !reflect.DeepEqual(got, second) {
		t.Fatalf("LoadSubtitleConfig after overwrite = %+v, want %+v", got, second)
	}
	assertNoFiles(t, dir)
}

func TestSubtitleSaveNormalizes(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	cfg := SubtitleConfig{
		Hotkey:       "  ",
		FontSize:     99,
		Lines:        -2,
		Opacity:      10,
		Width:        2000,
		ClickThrough: false,
		Locked:       false,
	}
	if err := SaveSubtitleConfig(cfg); err != nil {
		t.Fatalf("SaveSubtitleConfig: %v", err)
	}
	got, err := LoadSubtitleConfig()
	if err != nil {
		t.Fatalf("LoadSubtitleConfig: %v", err)
	}
	if got.Hotkey != DefaultSubtitleHotkey ||
		got.FontSize != SubtitleMaxFontSize ||
		got.Lines != SubtitleMinLines ||
		got.Opacity != SubtitleMinOpacity ||
		got.Width != SubtitleMaxWidth ||
		got.ClickThrough || got.Locked {
		t.Fatalf("unexpected normalized config: %+v", got)
	}
}

func TestSubtitleInvalidValuesFallbackDefaults(t *testing.T) {
	withTestRegistry(t)
	dir := t.TempDir()
	t.Chdir(dir)

	hKey, err := createKey()
	if err != nil {
		t.Fatalf("createKey: %v", err)
	}
	raw := map[string]string{
		valueSubtitleHotkey:       "   ",
		valueSubtitleFontSize:     "abc",
		valueSubtitleLines:        "9",
		valueSubtitleOpacity:      "0",
		valueSubtitleWidth:        "-5",
		valueSubtitleClickThrough: "maybe",
		valueSubtitleLocked:       "2",
		valueSubtitlePosX:         "not-a-number",
		valueSubtitlePosY:         "12.5",
		valueSubtitleHasCustomPos: "perhaps",
	}
	for name, value := range raw {
		if err := setString(hKey, name, value); err != nil {
			procRegCloseKey.Call(hKey)
			t.Fatalf("setString(%s): %v", name, err)
		}
	}
	procRegCloseKey.Call(hKey)

	got, err := LoadSubtitleConfig()
	if err != nil {
		t.Fatalf("LoadSubtitleConfig: %v", err)
	}
	want := DefaultSubtitleConfig()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LoadSubtitleConfig() = %+v, want defaults %+v", got, want)
	}
	assertNoFiles(t, dir)
}

func TestSubtitlePartialValuesKeepDefaults(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	hKey, err := createKey()
	if err != nil {
		t.Fatalf("createKey: %v", err)
	}
	valid := map[string]string{
		valueSubtitleHotkey:   "Ctrl+Alt+J",
		valueSubtitleFontSize: "20",
		valueSubtitleOpacity:  "65",
		valueSubtitleLocked:   "false",
	}
	for name, value := range valid {
		if err := setString(hKey, name, value); err != nil {
			procRegCloseKey.Call(hKey)
			t.Fatalf("setString(%s): %v", name, err)
		}
	}
	procRegCloseKey.Call(hKey)

	got, err := LoadSubtitleConfig()
	if err != nil {
		t.Fatalf("LoadSubtitleConfig: %v", err)
	}
	if got.Hotkey != "Ctrl+Alt+J" || got.FontSize != 20 || got.Opacity != 65 || got.Locked {
		t.Fatalf("valid partial values not loaded: %+v", got)
	}
	if got.Lines != SubtitleDefaultLines || got.Width != SubtitleDefaultWidth ||
		!got.ClickThrough || got.HasCustomPos || got.PosX != 0 || got.PosY != 0 {
		t.Fatalf("missing values did not fall back to defaults: %+v", got)
	}
}
