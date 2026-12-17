//go:build windows

package tray

import (
	"fmt"
	"testing"

	"online_asr_go/internal/core/config"
)

func TestParseHotkeySupportedKeysAndModifiers(t *testing.T) {
	type tc struct {
		in      string
		wantMod uintptr
		wantVK  uintptr
	}
	cases := []tc{
		{"Alt+H", MOD_ALT, 'H'},
		{"alt+h", MOD_ALT, 'H'},
		{" Ctrl + Shift + z ", 2 | 4, 'Z'},
		{"control+0", 2, '0'},
		{"Win+9", 8, '9'},
		{"META+a", 8, 'A'},
		{"Alt+Alt+H", MOD_ALT, 'H'},
		{"Ctrl+Alt+Shift+Win+X", 2 | MOD_ALT | 4 | 8, 'X'},
		{"Alt+SPACE", MOD_ALT, 0x20},
		{"Alt+ENTER", MOD_ALT, 0x0D},
		{"Alt+TAB", MOD_ALT, 0x09},
		{"Alt+ESC", MOD_ALT, 0x1B},
		{"Alt+ESCAPE", MOD_ALT, 0x1B},
		{"Alt+BACK", MOD_ALT, 0x08},
		{"Alt+DEL", MOD_ALT, 0x2E},
		{"Alt+DELETE", MOD_ALT, 0x2E},
		{"Alt+HOME", MOD_ALT, 0x24},
		{"Alt+END", MOD_ALT, 0x23},
		{"Alt+PGUP", MOD_ALT, 0x21},
		{"Alt+PGDN", MOD_ALT, 0x22},
		{"Alt+LEFT", MOD_ALT, 0x25},
		{"Alt+RIGHT", MOD_ALT, 0x27},
		{"Alt+UP", MOD_ALT, 0x26},
		{"Alt+DOWN", MOD_ALT, 0x28},
	}
	for i := 1; i <= 12; i++ {
		cases = append(cases, tc{fmt.Sprintf("Alt+F%d", i), MOD_ALT, uintptr(0x6F + i)})
	}
	for _, c := range cases {
		mod, vk, name, err := ParseHotkey(c.in)
		if err != nil {
			t.Fatalf("ParseHotkey(%q) error: %v", c.in, err)
		}
		if mod != c.wantMod || vk != c.wantVK {
			t.Fatalf("ParseHotkey(%q) = mod %d vk %#x, want mod %d vk %#x", c.in, mod, vk, c.wantMod, c.wantVK)
		}
		if name != c.in {
			t.Fatalf("ParseHotkey(%q) name = %q, want original input", c.in, name)
		}
	}
}

func TestParseHotkeyInvalidInputs(t *testing.T) {
	cases := []struct {
		in      string
		wantErr string
	}{
		{"", "invalid hotkey, expected Mod+Key (e.g. Alt+H)"},
		{"H", "invalid hotkey, expected Mod+Key (e.g. Alt+H)"},
		{"Ctrl", "invalid hotkey, expected Mod+Key (e.g. Alt+H)"},
		{"Foo+H", "unknown modifier: Foo"},
		{"Alt+Ctrl+Bar+H", "unknown modifier: Bar"},
		{"Alt+?", "unknown key: ?"},
		{"Alt+", "unknown key: "},
		{"Alt+1A", "unknown key: 1A"},
		{"Alt+CTRL", "unknown key: CTRL"},
		{"Alt+ä", "unknown key: Ä"},
	}
	for _, c := range cases {
		mod, vk, name, err := ParseHotkey(c.in)
		if err == nil || err.Error() != c.wantErr {
			t.Fatalf("ParseHotkey(%q) error = %v, want %q", c.in, err, c.wantErr)
		}
		if mod != 0 || vk != 0 || name != "" {
			t.Fatalf("ParseHotkey(%q) on error returned (%d,%#x,%q)", c.in, mod, vk, name)
		}
	}
}

func TestHotkeyKeyNameFormatRoundTrip(t *testing.T) {
	vks := []uintptr{'A', 'Z', '0', '9'}
	for _, def := range hotkeyKeyDefs {
		if def.capturable {
			vks = append(vks, def.vk)
		}
	}
	mods := []uintptr{2, MOD_ALT, 4, 8, 2 | MOD_ALT, 2 | 4, 2 | 8, MOD_ALT | 4, MOD_ALT | 8, 4 | 8, 2 | MOD_ALT | 4, 2 | MOD_ALT | 8, 2 | 4 | 8, MOD_ALT | 4 | 8, 2 | MOD_ALT | 4 | 8}
	for _, vk := range vks {
		keyName, ok := hotkeyKeyName(vk)
		if !ok {
			t.Fatalf("hotkeyKeyName(%#x) not capturable", vk)
		}
		for _, mod := range mods {
			formatted := hotkeyFormat(mod, keyName)
			parsedMod, parsedVK, parsedName, err := ParseHotkey(formatted)
			if err != nil {
				t.Fatalf("ParseHotkey(%q) error: %v", formatted, err)
			}
			if parsedMod != mod || parsedVK != vk || parsedName != formatted {
				t.Fatalf("roundtrip %q = (mod %d vk %#x name %q), want (mod %d vk %#x name %q)",
					formatted, parsedMod, parsedVK, parsedName, mod, vk, formatted)
			}
		}
	}

	if _, ok := hotkeyKeyName(VK_ESCAPE); ok {
		t.Fatal("VK_ESCAPE should not be capturable in settings key-name mapping")
	}
	if _, ok := hotkeyKeyName(0x99); ok {
		t.Fatal("unknown VK should not map to a key name")
	}
	if got := hotkeyFormat(2|MOD_ALT|4|8, "H"); got != "Ctrl+Alt+Shift+Win+H" {
		t.Fatalf("modifier display order = %q", got)
	}
	if got := hotkeyFormat(0, "H"); got != "H" {
		t.Fatalf("empty modifier format = %q", got)
	}
}

func TestBuildHotkeyCandidatesFilterDedupeOrder(t *testing.T) {
	configured := &hotkeyCandidate{mod: 2, vk: 0x41, name: "Ctrl+A"}
	fallbacks := []hotkeyCandidate{
		{mod: 2, vk: 0x41, name: "dup configured"},
		{mod: 1, vk: 0x42, name: "Alt+B"},
		{mod: 1, vk: 0x42, name: "dup fallback"},
		{mod: 3, vk: 0x43, name: "Ctrl+Alt+C"},
	}
	got := buildHotkeyCandidates(configured, fallbacks, nil)
	wantNames := []string{"Ctrl+A", "Alt+B", "Ctrl+Alt+C"}
	if len(got) != len(wantNames) {
		t.Fatalf("candidates = %+v, want names %v", got, wantNames)
	}
	for i, name := range wantNames {
		if got[i].name != name {
			t.Fatalf("candidate[%d] = %+v, want name %q", i, got[i], name)
		}
	}

	got = buildHotkeyCandidates(configured, fallbacks, func(mod, vk uintptr) bool { return mod == 1 && vk == 0x42 })
	if len(got) != 2 || got[0].name != "Ctrl+A" || got[1].name != "Ctrl+Alt+C" {
		t.Fatalf("filtered candidates = %+v", got)
	}
	if got := buildHotkeyCandidates(nil, nil, nil); len(got) != 0 {
		t.Fatalf("empty candidates = %+v", got)
	}

	// 字幕回退候选：配置项与回退项同组合时只保留首次出现位置。
	sub := buildHotkeyCandidates(
		&hotkeyCandidate{mod: 3, vk: 0x4A, name: "Ctrl+Alt+J"},
		subtitleFallbackHotkeys,
		nil,
	)
	wantSub := []string{"Ctrl+Alt+J", "Ctrl+Alt+H", "Ctrl+Shift+H", "Ctrl+Shift+J"}
	if len(sub) != len(wantSub) {
		t.Fatalf("subtitle candidates = %+v, want %v", sub, wantSub)
	}
	for i, name := range wantSub {
		if sub[i].name != name {
			t.Fatalf("subtitle candidate[%d] = %+v, want %q", i, sub[i], name)
		}
	}
}

func TestRegisterFirstHotkeyCandidateStopsOnSuccess(t *testing.T) {
	candidates := []hotkeyCandidate{
		{mod: 1, vk: 0x48, name: "Alt+H"},
		{mod: 3, vk: 0x48, name: "Ctrl+Alt+H"},
		{mod: 6, vk: 0x4A, name: "Ctrl+Shift+J"},
	}
	var attempts []string
	idx, got, ok := registerFirstHotkeyCandidate(candidates, func(mod, vk uintptr) bool {
		attempts = append(attempts, fmt.Sprintf("%d:%#x", mod, vk))
		return mod == 3
	})
	if !ok || idx != 1 || got.name != "Ctrl+Alt+H" {
		t.Fatalf("result = idx %d candidate %+v ok %v", idx, got, ok)
	}
	if len(attempts) != 2 || attempts[0] != "1:0x48" || attempts[1] != "3:0x48" {
		t.Fatalf("attempts = %v, want configured order stopping at success", attempts)
	}

	attempts = nil
	idx, got, ok = registerFirstHotkeyCandidate(candidates, func(mod, vk uintptr) bool {
		attempts = append(attempts, fmt.Sprintf("%d:%#x", mod, vk))
		return false
	})
	if ok || idx != 0 || got != (hotkeyCandidate{}) {
		t.Fatalf("all-fail result = idx %d candidate %+v ok %v", idx, got, ok)
	}
	if len(attempts) != len(candidates) {
		t.Fatalf("all-fail attempts = %v, want %d attempts", attempts, len(candidates))
	}

	if _, _, ok := registerFirstHotkeyCandidate(nil, func(mod, vk uintptr) bool {
		t.Fatal("register must not be called for empty candidate list")
		return true
	}); ok {
		t.Fatal("empty candidate list should fail")
	}
}

func TestRegisterSubtitleHotkeyFallbackFilterAndOrder(t *testing.T) {
	oldRegister := registerHotKeyFn
	oldHotkeyCfg := hotkeyCfg
	defer func() {
		registerHotKeyFn = oldRegister
		hotkeyCfg = oldHotkeyCfg
	}()

	// 配置项与听写快捷键冲突且与回退项重复：应过滤冲突组合、去重并保持回退顺序。
	hotkeyCfg.Key = "Ctrl+Alt+H"
	hotkeyCfg.Mod = 3
	hotkeyCfg.Vk = 0x48
	hotkeyCfg.enabled = true
	a := NewApp()
	cfg := config.DefaultSubtitleConfig()
	cfg.Hotkey = "Ctrl+Alt+H"
	a.setSubtitleConfig(cfg)
	var attempts []string
	registerHotKeyFn = func(hwnd uintptr, id int, mod, vk uintptr) bool {
		attempts = append(attempts, fmt.Sprintf("%d:%#x", mod, vk))
		return len(attempts) == 2
	}
	a.registerSubtitleHotkeyWithFallback(0x100)
	if len(attempts) != 2 || attempts[0] != "3:0x4a" || attempts[1] != "6:0x48" {
		t.Fatalf("conflict-filtered attempts = %v, want [3:0x4a 6:0x48]", attempts)
	}
	if got := a.subtitleConfig().Hotkey; got != "Ctrl+Shift+H" {
		t.Fatalf("subtitle hotkey after fallback = %q, want Ctrl+Shift+H", got)
	}

	// 配置项等于后续回退项时必须去重，且成功注册后更新配置。
	hotkeyCfg = struct {
		Key     string
		Mod     uintptr
		Vk      uintptr
		enabled bool
	}{Key: "Alt+H", Mod: 1, Vk: 0x48, enabled: true}
	a = NewApp()
	cfg = config.DefaultSubtitleConfig()
	cfg.Hotkey = "Ctrl+Alt+J"
	a.setSubtitleConfig(cfg)
	attempts = nil
	registerHotKeyFn = func(hwnd uintptr, id int, mod, vk uintptr) bool {
		attempts = append(attempts, fmt.Sprintf("%d:%#x", mod, vk))
		return len(attempts) == 2
	}
	a.registerSubtitleHotkeyWithFallback(0x200)
	if len(attempts) != 2 || attempts[0] != "3:0x4a" || attempts[1] != "3:0x48" {
		t.Fatalf("dedup attempts = %v, want [3:0x4a 3:0x48]", attempts)
	}
	if got := a.subtitleConfig().Hotkey; got != "Ctrl+Alt+H" {
		t.Fatalf("subtitle hotkey after dedup fallback = %q, want Ctrl+Alt+H", got)
	}
}

func TestRegisterDictationHotkeyFallbackOrder(t *testing.T) {
	oldRegister := registerHotKeyFn
	oldHotkeyCfg := hotkeyCfg
	defer func() {
		registerHotKeyFn = oldRegister
		hotkeyCfg = oldHotkeyCfg
	}()

	hotkeyCfg.Key = "Ctrl+Q"
	hotkeyCfg.Mod = 2
	hotkeyCfg.Vk = 'Q'
	hotkeyCfg.enabled = true
	a := NewApp()
	var attempts []string
	registerHotKeyFn = func(hwnd uintptr, id int, mod, vk uintptr) bool {
		if id != hotkeyIDDictation || hwnd != 0x300 {
			t.Fatalf("register called with hwnd=%#x id=%d", hwnd, id)
		}
		attempts = append(attempts, fmt.Sprintf("%d:%#x", mod, vk))
		return len(attempts) == 3
	}
	a.registerHotkeyWithFallback(0x300)
	want := []string{"2:0x51", "1:0x48", "5:0x48", "3:0x48"}
	if len(attempts) != 3 || attempts[0] != want[0] || attempts[1] != want[1] || attempts[2] != want[2] {
		t.Fatalf("dictation attempts = %v, want prefix of %v", attempts, want)
	}
	if hotkeyCfg.Key != "Alt+Shift+H" || hotkeyCfg.Mod != 5 || hotkeyCfg.Vk != 0x48 {
		t.Fatalf("hotkeyCfg after fallback = %+v, want Alt+Shift+H", hotkeyCfg)
	}
}
