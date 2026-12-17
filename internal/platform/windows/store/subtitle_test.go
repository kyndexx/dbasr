//go:build windows

package store

import (
	"os"
	"reflect"
	"testing"

	"online_asr_go/internal/core/config"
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
	want := config.DefaultSubtitleConfig()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("LoadSubtitleConfig() = %+v, want %+v", got, want)
	}
	if want.Hotkey != "Ctrl+Alt+H" || want.FontSize != 17 || want.Lines != 4 ||
		want.Opacity != 50 || want.Width != 540 || want.ClickThrough || want.Locked || want.HasCustomPos ||
		want.TranslateToChinese {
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

	want := config.SubtitleConfig{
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

		TranslateToChinese: true,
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
	second := config.SubtitleConfig{
		Hotkey:       "Ctrl+Alt+H",
		FontSize:     config.SubtitleMinFontSize,
		Lines:        config.SubtitleMaxLines,
		Opacity:      config.SubtitleMinOpacity,
		Width:        config.SubtitleMaxWidth,
		ClickThrough: true,
		Locked:       true,

		TranslateToChinese: false,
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

	cfg := config.SubtitleConfig{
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
	if got.Hotkey != config.DefaultSubtitleHotkey ||
		got.FontSize != config.SubtitleMaxFontSize ||
		got.Lines != config.SubtitleMinLines ||
		got.Opacity != config.SubtitleMinOpacity ||
		got.Width != config.SubtitleMaxWidth ||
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
		valueSubtitleHotkey:             "   ",
		valueSubtitleFontSize:           "abc",
		valueSubtitleLines:              "11",
		valueSubtitleOpacity:            "0",
		valueSubtitleWidth:              "-5",
		valueSubtitleClickThrough:       "maybe",
		valueSubtitleLocked:             "2",
		valueSubtitlePosX:               "not-a-number",
		valueSubtitlePosY:               "12.5",
		valueSubtitleHasCustomPos:       "perhaps",
		valueSubtitleTranslateToChinese: "maybe",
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
	want := config.DefaultSubtitleConfig()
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
		valueSubtitleLocked:   "true",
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
	if got.Hotkey != "Ctrl+Alt+J" || got.FontSize != 20 || got.Opacity != 65 || !got.Locked {
		t.Fatalf("valid partial values not loaded: %+v", got)
	}
	if got.Lines != config.SubtitleDefaultLines || got.Width != config.SubtitleDefaultWidth ||
		got.ClickThrough || got.HasCustomPos || got.PosX != 0 || got.PosY != 0 ||
		got.TranslateToChinese {
		t.Fatalf("missing values did not fall back to defaults: %+v", got)
	}
}

func TestSubtitleTranslateToChineseBoolParsing(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"1", true},
		{"true", true},
		{"TRUE", true},
		{"yes", true},
		{"on", true},
		{"0", false},
		{"false", false},
		{"no", false},
		{"off", false},
		{"maybe", false},
		{"", false},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			withTestRegistry(t)
			t.Chdir(t.TempDir())
			hKey, err := createKey()
			if err != nil {
				t.Fatalf("createKey: %v", err)
			}
			if err := setString(hKey, valueSubtitleTranslateToChinese, tc.raw); err != nil {
				procRegCloseKey.Call(hKey)
				t.Fatalf("setString: %v", err)
			}
			procRegCloseKey.Call(hKey)

			got, err := LoadSubtitleConfig()
			if err != nil {
				t.Fatalf("LoadSubtitleConfig: %v", err)
			}
			if got.TranslateToChinese != tc.want {
				t.Fatalf("TranslateToChinese for %q = %v, want %v", tc.raw, got.TranslateToChinese, tc.want)
			}
		})
	}
}

func TestSubtitleLegacyRegistryMissingTranslateDefaultsOff(t *testing.T) {
	withTestRegistry(t)
	dir := t.TempDir()
	t.Chdir(dir)

	// Simulate a legacy registry layout written before the translation toggle existed.
	hKey, err := createKey()
	if err != nil {
		t.Fatalf("createKey: %v", err)
	}
	legacy := map[string]string{
		valueSubtitleHotkey:       "Ctrl+Alt+H",
		valueSubtitleFontSize:     "17",
		valueSubtitleLines:        "2",
		valueSubtitleOpacity:      "50",
		valueSubtitleWidth:        "540",
		valueSubtitleClickThrough: "0",
		valueSubtitleLocked:       "0",
		valueSubtitlePosX:         "100",
		valueSubtitlePosY:         "200",
		valueSubtitleHasCustomPos: "1",
	}
	for name, value := range legacy {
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
	if got.TranslateToChinese {
		t.Fatalf("legacy config without translate value should default off: %+v", got)
	}
	if got.Hotkey != "Ctrl+Alt+H" || got.FontSize != 17 || got.Lines != config.SubtitleDefaultLines ||
		got.Opacity != 50 || got.Width != 540 || got.PosX != 100 || got.PosY != 200 || !got.HasCustomPos {
		t.Fatalf("legacy config fields changed/migration mismatch: %+v", got)
	}
	// Re-saving should add the new value without disturbing existing ones.
	if err := SaveSubtitleConfig(got); err != nil {
		t.Fatalf("SaveSubtitleConfig: %v", err)
	}
	reloaded, err := LoadSubtitleConfig()
	if err != nil {
		t.Fatalf("LoadSubtitleConfig after resave: %v", err)
	}
	if !reflect.DeepEqual(reloaded, got) {
		t.Fatalf("reloaded = %+v, want %+v", reloaded, got)
	}
	assertNoFiles(t, dir)
}

func TestSubtitleExplicitTwoLinesPersistsAfterVersionSave(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	cfg := config.DefaultSubtitleConfig()
	cfg.Lines = 2
	if err := SaveSubtitleConfig(cfg); err != nil {
		t.Fatalf("SaveSubtitleConfig: %v", err)
	}
	got, err := LoadSubtitleConfig()
	if err != nil {
		t.Fatalf("LoadSubtitleConfig: %v", err)
	}
	if got.Lines != 2 {
		t.Fatalf("explicit 2 lines was overwritten: %+v", got)
	}
}

func TestSubtitleLinesDefaultMigrationAndMaxTen(t *testing.T) {
	withTestRegistry(t)
	t.Chdir(t.TempDir())

	// 版本 2 保存的旧默认 3 行迁移为新的默认 4 行。
	hKey, err := createKey()
	if err != nil {
		t.Fatalf("createKey: %v", err)
	}
	if err := setString(hKey, valueSubtitleLines, "3"); err != nil {
		procRegCloseKey.Call(hKey)
		t.Fatalf("setString lines: %v", err)
	}
	if err := setString(hKey, valueSubtitleConfigVersion, "2"); err != nil {
		procRegCloseKey.Call(hKey)
		t.Fatalf("setString version: %v", err)
	}
	procRegCloseKey.Call(hKey)

	got, err := LoadSubtitleConfig()
	if err != nil {
		t.Fatalf("LoadSubtitleConfig: %v", err)
	}
	if got.Lines != 4 {
		t.Fatalf("version 2 default 3 lines migrated to %d, want 4", got.Lines)
	}

	// 版本 2 显式保存的 2 行保留。
	hKey, err = createKey()
	if err != nil {
		t.Fatalf("createKey: %v", err)
	}
	if err := setString(hKey, valueSubtitleLines, "2"); err != nil {
		procRegCloseKey.Call(hKey)
		t.Fatalf("setString lines: %v", err)
	}
	if err := setString(hKey, valueSubtitleConfigVersion, "2"); err != nil {
		procRegCloseKey.Call(hKey)
		t.Fatalf("setString version: %v", err)
	}
	procRegCloseKey.Call(hKey)
	got, err = LoadSubtitleConfig()
	if err != nil {
		t.Fatalf("LoadSubtitleConfig explicit 2: %v", err)
	}
	if got.Lines != 2 {
		t.Fatalf("explicit 2 lines under version 2 = %d, want 2", got.Lines)
	}

	// 版本 3 保存的显式 3 行不再被迁移，10 行上限可正常读写。
	for _, lines := range []int{3, config.SubtitleMaxLines} {
		cfg := config.DefaultSubtitleConfig()
		cfg.Lines = lines
		if err := SaveSubtitleConfig(cfg); err != nil {
			t.Fatalf("SaveSubtitleConfig(%d): %v", lines, err)
		}
		got, err := LoadSubtitleConfig()
		if err != nil {
			t.Fatalf("LoadSubtitleConfig(%d): %v", lines, err)
		}
		if got.Lines != lines {
			t.Fatalf("saved lines %d loaded as %d", lines, got.Lines)
		}
	}
}
