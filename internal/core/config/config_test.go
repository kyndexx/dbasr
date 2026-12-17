package config

import (
	"reflect"
	"testing"
)

func TestSubtitleDefaults(t *testing.T) {
	cfg := DefaultSubtitleConfig()
	if cfg.Hotkey != "Ctrl+Alt+H" || cfg.FontSize != 17 || cfg.Lines != 4 ||
		cfg.Opacity != 50 || cfg.Width != 540 || cfg.ClickThrough || cfg.Locked || cfg.HasCustomPos ||
		cfg.TranslateToChinese {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestNormalizeSubtitleConfig(t *testing.T) {
	d := DefaultSubtitleConfig()
	tests := []struct {
		name string
		in   SubtitleConfig
		want SubtitleConfig
	}{
		{
			name: "zero values fall back to defaults",
			in:   SubtitleConfig{},
			want: d,
		},
		{
			name: "out of range values clamp",
			in: SubtitleConfig{
				Hotkey:       "  ",
				FontSize:     99,
				Lines:        -2,
				Opacity:      10,
				Width:        2000,
				ClickThrough: false,
				Locked:       false,
			},
			want: SubtitleConfig{
				Hotkey:       DefaultSubtitleHotkey,
				FontSize:     SubtitleMaxFontSize,
				Lines:        SubtitleMinLines,
				Opacity:      SubtitleMinOpacity,
				Width:        SubtitleMaxWidth,
				ClickThrough: false,
				Locked:       false,
			},
		},
		{
			name: "valid values and booleans preserved",
			in: SubtitleConfig{
				Hotkey:             " Ctrl+Alt+J ",
				FontSize:           20,
				Lines:              10,
				Opacity:            SubtitleMaxOpacity,
				Width:              SubtitleMinWidth,
				ClickThrough:       true,
				Locked:             true,
				PosX:               -100,
				PosY:               200,
				HasCustomPos:       true,
				TranslateToChinese: true,
			},
			want: SubtitleConfig{
				Hotkey:             "Ctrl+Alt+J",
				FontSize:           20,
				Lines:              10,
				Opacity:            SubtitleMaxOpacity,
				Width:              SubtitleMinWidth,
				ClickThrough:       true,
				Locked:             true,
				PosX:               -100,
				PosY:               200,
				HasCustomPos:       true,
				TranslateToChinese: true,
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeSubtitleConfig(tc.in); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("NormalizeSubtitleConfig(%+v) = %+v, want %+v", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseSubtitleBool(t *testing.T) {
	cases := []struct {
		raw  string
		def  bool
		want bool
	}{
		{"1", false, true},
		{"true", false, true},
		{"TRUE", false, true},
		{"yes", false, true},
		{"on", false, true},
		{"0", true, false},
		{"false", true, false},
		{"no", true, false},
		{"off", true, false},
		{"maybe", false, false},
		{"maybe", true, true},
		{"", false, false},
		{"", true, true},
		{" true ", false, true},
	}
	for _, tc := range cases {
		if got := ParseSubtitleBool(tc.raw, tc.def); got != tc.want {
			t.Fatalf("ParseSubtitleBool(%q, %v) = %v, want %v", tc.raw, tc.def, got, tc.want)
		}
	}
	if FormatSubtitleBool(true) != "1" || FormatSubtitleBool(false) != "0" {
		t.Fatal("unexpected bool serialization")
	}
}

func TestParseSubtitleInt(t *testing.T) {
	cases := []struct {
		raw  string
		def  int
		min  int
		max  int
		want int
	}{
		{" 20 ", 17, 13, 24, 20},
		{"13", 17, 13, 24, 13},
		{"24", 17, 13, 24, 24},
		{"12", 17, 13, 24, 17},
		{"25", 17, 13, 24, 17},
		{"abc", 17, 13, 24, 17},
		{"12.5", 17, 13, 24, 17},
		{"", 17, 13, 24, 17},
	}
	for _, tc := range cases {
		if got := ParseSubtitleInt(tc.raw, tc.def, tc.min, tc.max); got != tc.want {
			t.Fatalf("ParseSubtitleInt(%q, %d, %d, %d) = %d, want %d", tc.raw, tc.def, tc.min, tc.max, got, tc.want)
		}
	}
}

func TestParseOptionalInt(t *testing.T) {
	cases := []struct {
		raw  string
		want int
		ok   bool
	}{
		{" 100 ", 100, true},
		{"-320", -320, true},
		{"0", 0, true},
		{"12.5", 0, false},
		{"not-a-number", 0, false},
		{"", 0, false},
	}
	for _, tc := range cases {
		got, ok := ParseOptionalInt(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("ParseOptionalInt(%q) = (%d, %v), want (%d, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestApplySubtitleLinesMigration(t *testing.T) {
	cases := []struct {
		name    string
		lines   int
		version string
		want    int
	}{
		{"unversioned default 2 migrates", 2, "", SubtitleDefaultLines},
		{"unversioned explicit 2 also migrates", 2, " ", SubtitleDefaultLines},
		{"unversioned 3 stays", 3, "", 3},
		{"version 2 default 3 migrates", 3, "2", SubtitleDefaultLines},
		{"version 1 default 3 migrates", 3, "1", SubtitleDefaultLines},
		{"version 0 default 3 migrates", 3, "0", SubtitleDefaultLines},
		{"version 2 explicit 2 persists", 2, "2", 2},
		{"version 3 explicit 3 persists", 3, "3", 3},
		{"version 3 explicit 2 persists", 2, "3", 2},
		{"invalid version preserves", 3, "abc", 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultSubtitleConfig()
			cfg.Lines = tc.lines
			got := ApplySubtitleLinesMigration(cfg, tc.version)
			if got.Lines != tc.want {
				t.Fatalf("lines = %d, want %d", got.Lines, tc.want)
			}
		})
	}
}

func TestFloatingBallDefaults(t *testing.T) {
	want := FloatingBallConfig{}
	if got := DefaultFloatingBallConfig(); got != want {
		t.Fatalf("DefaultFloatingBallConfig() = %+v, want %+v", got, want)
	}
}

func TestParseInputDeviceIDString(t *testing.T) {
	cases := []struct {
		raw     string
		want    uint32
		wantErr bool
	}{
		{"12", 12, false},
		{" 0xFFFFFFFF ", 0xFFFFFFFF, false},
		{"0x0A", 10, false},
		{"-1", DefaultInputDeviceID, false},
		{"", 0, true},
		{"-2", 0, true},
		{"abc", 0, true},
		{"4294967296", 0, true},
	}
	for _, tc := range cases {
		got, err := ParseInputDeviceIDString(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("ParseInputDeviceIDString(%q) = %d, want error", tc.raw, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("ParseInputDeviceIDString(%q) = (%d, %v), want (%d, nil)", tc.raw, got, err, tc.want)
		}
	}
}

func TestNormalizeAudioSource(t *testing.T) {
	cases := map[string]string{
		"system":       AudioSourceSystem,
		" mic ":        AudioSourceMic,
		"PROCESS":      AudioSourceSystem,
		"process":      AudioSourceProcess,
		"bogus":        AudioSourceSystem,
		"":             AudioSourceSystem,
		"audio/source": AudioSourceSystem,
	}
	for raw, want := range cases {
		if got := NormalizeAudioSource(raw); got != want {
			t.Fatalf("NormalizeAudioSource(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestNormalizeSubtitleAudioConfig(t *testing.T) {
	defaultCfg := DefaultSubtitleAudioConfig()
	if defaultCfg != (SubtitleAudioConfig{Source: AudioSourceSystem, DeviceID: DefaultInputDeviceID}) {
		t.Fatalf("DefaultSubtitleAudioConfig() = %+v", defaultCfg)
	}
	tests := []struct {
		name string
		in   SubtitleAudioConfig
		want SubtitleAudioConfig
	}{
		{
			name: "empty falls back to system default",
			in:   SubtitleAudioConfig{},
			want: defaultCfg,
		},
		{
			name: "mic keeps device",
			in:   SubtitleAudioConfig{Source: AudioSourceMic, DeviceID: 7},
			want: SubtitleAudioConfig{Source: AudioSourceMic, DeviceID: 7},
		},
		{
			name: "mic zero device becomes default",
			in:   SubtitleAudioConfig{Source: AudioSourceMic, DeviceID: 0},
			want: SubtitleAudioConfig{Source: AudioSourceMic, DeviceID: DefaultInputDeviceID},
		},
		{
			name: "system clears device and process fields",
			in:   SubtitleAudioConfig{Source: AudioSourceSystem, DeviceID: 7, ProcessPath: "x", ProcessPID: 2, ProcessStartTime: 3},
			want: defaultCfg,
		},
		{
			name: "process keeps path and hints",
			in:   SubtitleAudioConfig{Source: AudioSourceProcess, DeviceID: 7, ProcessPath: "  C:\\Apps\\player.exe ", ProcessPID: 42, ProcessStartTime: 99},
			want: SubtitleAudioConfig{Source: AudioSourceProcess, DeviceID: DefaultInputDeviceID, ProcessPath: `C:\Apps\player.exe`, ProcessPID: 42, ProcessStartTime: 99},
		},
		{
			name: "process without path falls back to system",
			in:   SubtitleAudioConfig{Source: AudioSourceProcess, ProcessPath: "   ", ProcessPID: 1},
			want: defaultCfg,
		},
		{
			name: "unknown source normalizes to system",
			in:   SubtitleAudioConfig{Source: "bogus", DeviceID: 5},
			want: defaultCfg,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeSubtitleAudioConfig(tc.in); got != tc.want {
				t.Fatalf("NormalizeSubtitleAudioConfig(%+v) = %+v, want %+v", tc.in, got, tc.want)
			}
		})
	}
}
