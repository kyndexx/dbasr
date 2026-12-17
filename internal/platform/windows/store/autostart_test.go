//go:build windows

package store

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func withTestAutostartKey(t *testing.T) string {
	t.Helper()
	old := autostartRunSubKey
	sub := fmt.Sprintf(`Software\DoubaoIME_test_autostart_%d_%d`, os.Getpid(), time.Now().UnixNano())
	autostartRunSubKey = sub
	t.Cleanup(func() {
		autostartRunSubKey = old
		_ = exec.Command("reg", "delete", `HKCU\`+sub, "/f").Run()
	})
	return sub
}

func TestAutostartReadOnlyMissing(t *testing.T) {
	sub := withTestAutostartKey(t)
	on, err := AutostartEnabled()
	if err != nil || on {
		t.Fatalf("AutostartEnabled() = (%v, %v), want (false, nil)", on, err)
	}
	if registryKeyExists(t, sub) {
		t.Fatalf("read-only autostart check must not create registry key %s", sub)
	}
}

func TestAutostartRoundTrip(t *testing.T) {
	sub := withTestAutostartKey(t)

	if err := SetAutostart(false); err != nil {
		t.Fatalf("SetAutostart(false) on missing key: %v", err)
	}
	if err := SetAutostart(true); err != nil {
		t.Fatalf("SetAutostart(true): %v", err)
	}
	value, ok, err := readAutostartValue()
	if err != nil || !ok {
		t.Fatalf("readAutostartValue() = (%q, %v, %v), want present", value, ok, err)
	}
	cmd, err := autostartCommand()
	if err != nil {
		t.Fatalf("autostartCommand: %v", err)
	}
	if value != cmd {
		t.Fatalf("autostart value = %q, want %q", value, cmd)
	}
	if !strings.HasPrefix(value, `"`) || !strings.HasSuffix(value, `"`) {
		t.Fatalf("autostart value must quote the exe path: %q", value)
	}
	if !registryKeyExists(t, sub) {
		t.Fatal("SetAutostart(true) did not create registry key")
	}
	on, err := AutostartEnabled()
	if err != nil || !on {
		t.Fatalf("AutostartEnabled() = (%v, %v), want (true, nil)", on, err)
	}

	if err := SetAutostart(false); err != nil {
		t.Fatalf("SetAutostart(false): %v", err)
	}
	if _, ok, err := readAutostartValue(); err != nil || ok {
		t.Fatalf("readAutostartValue after disable = (_, %v, %v), want absent", ok, err)
	}
	on, err = AutostartEnabled()
	if err != nil || on {
		t.Fatalf("AutostartEnabled() after disable = (%v, %v), want (false, nil)", on, err)
	}
	if err := SetAutostart(false); err != nil {
		t.Fatalf("second SetAutostart(false): %v", err)
	}
}

func TestAutostartValueMatches(t *testing.T) {
	exe := `C:\Apps\DoubaoIME\doubaoime.exe`
	cases := []struct {
		value string
		want  bool
	}{
		{`"C:\Apps\DoubaoIME\doubaoime.exe"`, true},
		{`"c:\apps\doubaoime\DOUBAOIME.EXE"`, true},
		{`C:\Apps\DoubaoIME\doubaoime.exe`, true},
		{`"C:\Apps\DoubaoIME\doubaoime.exe" --minimized`, true},
		{`"C:\Other\doubaoime.exe"`, false},
		{``, false},
		{`"`, false},
	}
	for _, c := range cases {
		if got := autostartValueMatches(c.value, exe); got != c.want {
			t.Errorf("autostartValueMatches(%q) = %v, want %v", c.value, got, c.want)
		}
	}
}
