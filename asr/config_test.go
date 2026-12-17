package asr

import (
	"testing"

	"online_asr_go/device"
)

func TestConfigForCredentialsProfile(t *testing.T) {
	creds := &device.DeviceCredentials{
		DeviceID:   "4465538169052652",
		InstallID:  "4465538169056748",
		CDID:       "cdid",
		OpenUDID:   "open",
		ClientUDID: "client",
		Token:      "legacy-app-key",
	}
	cfg := ConfigForCredentials(creds)
	want := DefaultConfig()
	want.DeviceID = "4465538169052652"
	want.InstallID = "4465538169056748"
	want.Token = device.ASRAppKey
	want.AppName = "com.miui.notes"
	want.DeviceBrand = "xiaomi"
	want.DeviceModel = "Redmi Note 7"
	want.OSVersion = "9"
	if *cfg != *want {
		t.Fatalf("ConfigForCredentials(creds) = %+v, want %+v", *cfg, *want)
	}
	if creds.Token != "legacy-app-key" {
		t.Fatalf("ConfigForCredentials mutated input token: %q", creds.Token)
	}

	for _, tc := range []struct {
		name  string
		creds *device.DeviceCredentials
	}{
		{"nil credentials", nil},
		{"empty token", &device.DeviceCredentials{DeviceID: "d1", InstallID: "i1"}},
		{"wrong token", &device.DeviceCredentials{DeviceID: "d2", InstallID: "i2", Token: "wrong"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ConfigForCredentials(tc.creds)
			if got.Token != device.ASRAppKey {
				t.Fatalf("Token = %q, want %q", got.Token, device.ASRAppKey)
			}
			if got.AppName != "com.miui.notes" || got.DeviceBrand != "xiaomi" ||
				got.DeviceModel != "Redmi Note 7" || got.OSVersion != "9" {
				t.Fatalf("profile = %+v", *got)
			}
			if tc.creds != nil && (got.DeviceID != tc.creds.DeviceID || got.InstallID != tc.creds.InstallID) {
				t.Fatalf("credential ids = %q/%q, want %q/%q", got.DeviceID, got.InstallID, tc.creds.DeviceID, tc.creds.InstallID)
			}
			if tc.creds == nil && (got.DeviceID != "" || got.InstallID != "") {
				t.Fatalf("nil credentials ids = %q/%q, want empty", got.DeviceID, got.InstallID)
			}
		})
	}

	profile := ConfigWithProfile("app", "brand", "model", "10")
	if profile.AppName != "app" || profile.DeviceBrand != "brand" || profile.DeviceModel != "model" || profile.OSVersion != "10" {
		t.Fatalf("ConfigWithProfile fields = %+v", *profile)
	}
	if profile.URL != want.URL || profile.SampleRate != want.SampleRate || profile.Channels != want.Channels {
		t.Fatalf("ConfigWithProfile altered non-profile fields: %+v", *profile)
	}
}
