//go:build windows

package tray

import (
	"fmt"
	"strings"
)

const (
	hotkeyModCtrl  uintptr = 2
	hotkeyModAlt   uintptr = MOD_ALT
	hotkeyModShift uintptr = 4
	hotkeyModWin   uintptr = 8
)

type hotkeyModDef struct {
	mask    uintptr
	names   []string
	display string
	vks     []uintptr
}

var hotkeyModDefs = []hotkeyModDef{
	{mask: hotkeyModCtrl, names: []string{"CTRL", "CONTROL"}, display: "Ctrl", vks: []uintptr{VK_CONTROL, VK_LCONTROL, VK_RCONTROL}},
	{mask: hotkeyModAlt, names: []string{"ALT"}, display: "Alt", vks: []uintptr{VK_MENU, VK_LMENU, VK_RMENU}},
	{mask: hotkeyModShift, names: []string{"SHIFT"}, display: "Shift", vks: []uintptr{VK_SHIFT, VK_LSHIFT, VK_RSHIFT}},
	{mask: hotkeyModWin, names: []string{"WIN", "META"}, display: "Win", vks: []uintptr{VK_LWIN, VK_RWIN}},
}

type hotkeyKeyDef struct {
	vk         uintptr
	name       string
	aliases    []string
	capturable bool
}

var hotkeyKeyDefs = []hotkeyKeyDef{
	{vk: VK_SPACE, name: "SPACE", capturable: true},
	{vk: VK_RETURN, name: "ENTER", capturable: true},
	{vk: VK_TAB, name: "TAB", capturable: true},
	{vk: VK_ESCAPE, name: "ESC", aliases: []string{"ESCAPE"}},
	{vk: VK_BACK, name: "BACK", capturable: true},
	{vk: VK_DELETE, name: "DEL", aliases: []string{"DELETE"}, capturable: true},
	{vk: VK_HOME, name: "HOME", capturable: true},
	{vk: VK_END, name: "END", capturable: true},
	{vk: VK_PRIOR, name: "PGUP", capturable: true},
	{vk: VK_NEXT, name: "PGDN", capturable: true},
	{vk: VK_LEFT, name: "LEFT", capturable: true},
	{vk: VK_RIGHT, name: "RIGHT", capturable: true},
	{vk: VK_UP, name: "UP", capturable: true},
	{vk: VK_DOWN, name: "DOWN", capturable: true},
	{vk: 0x70, name: "F1", capturable: true},
	{vk: 0x71, name: "F2", capturable: true},
	{vk: 0x72, name: "F3", capturable: true},
	{vk: 0x73, name: "F4", capturable: true},
	{vk: 0x74, name: "F5", capturable: true},
	{vk: 0x75, name: "F6", capturable: true},
	{vk: 0x76, name: "F7", capturable: true},
	{vk: 0x77, name: "F8", capturable: true},
	{vk: 0x78, name: "F9", capturable: true},
	{vk: 0x79, name: "F10", capturable: true},
	{vk: 0x7A, name: "F11", capturable: true},
	{vk: 0x7B, name: "F12", capturable: true},
}

func ParseHotkey(s string) (mod uintptr, vk uintptr, name string, err error) {
	parts := strings.Split(s, "+")
	if len(parts) < 2 {
		return 0, 0, "", fmt.Errorf("invalid hotkey, expected Mod+Key (e.g. Alt+H)")
	}
	key := strings.ToUpper(strings.TrimSpace(parts[len(parts)-1]))
	for _, p := range parts[:len(parts)-1] {
		upper := strings.ToUpper(strings.TrimSpace(p))
		matched := false
		for _, def := range hotkeyModDefs {
			for _, alias := range def.names {
				if upper == alias {
					mod |= def.mask
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			return 0, 0, "", fmt.Errorf("unknown modifier: %s", p)
		}
	}
	if len(key) == 1 && ((key >= "A" && key <= "Z") || (key >= "0" && key <= "9")) {
		vk = uintptr(key[0])
	} else {
		matched := false
		for _, def := range hotkeyKeyDefs {
			if key == def.name {
				vk = def.vk
				matched = true
				break
			}
			for _, alias := range def.aliases {
				if key == alias {
					vk = def.vk
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			return 0, 0, "", fmt.Errorf("unknown key: %s", key)
		}
	}
	name = s
	return
}

func hotkeyKeyName(vk uintptr) (string, bool) {
	if (vk >= 'A' && vk <= 'Z') || (vk >= '0' && vk <= '9') {
		return string(rune(vk)), true
	}
	for _, def := range hotkeyKeyDefs {
		if def.vk == vk && def.capturable {
			return def.name, true
		}
	}
	return "", false
}

func hotkeyFormat(mod uintptr, key string) string {
	parts := make([]string, 0, 5)
	for _, def := range hotkeyModDefs {
		if mod&def.mask != 0 {
			parts = append(parts, def.display)
		}
	}
	parts = append(parts, key)
	return strings.Join(parts, "+")
}

func settingsVKDown(vk uintptr) bool {
	r, _, _ := procGetKeyState.Call(vk)
	if uint16(r)&0x8000 != 0 {
		return true
	}
	r2, _, _ := procGetAsyncKeyState.Call(vk)
	return uint16(r2)&0x8000 != 0
}

func hotkeyCurrentModifiers() uintptr {
	var mod uintptr
	for _, def := range hotkeyModDefs {
		for _, vk := range def.vks {
			if settingsVKDown(vk) {
				mod |= def.mask
				break
			}
		}
	}
	return mod
}

type hotkeyCandidate struct {
	mod, vk uintptr
	name    string
}

var (
	dictationFallbackHotkeys = []hotkeyCandidate{
		{mod: MOD_ALT, vk: 0x48, name: "Alt+H"},
		{mod: MOD_ALT | hotkeyModShift, vk: 0x48, name: "Alt+Shift+H"},
		{mod: hotkeyModCtrl | MOD_ALT, vk: 0x48, name: "Ctrl+Alt+H"},
	}
	subtitleFallbackHotkeys = []hotkeyCandidate{
		{mod: hotkeyModCtrl | MOD_ALT, vk: 0x48, name: "Ctrl+Alt+H"},
		{mod: hotkeyModCtrl | MOD_ALT, vk: 0x4A, name: "Ctrl+Alt+J"},
		{mod: hotkeyModCtrl | hotkeyModShift, vk: 0x48, name: "Ctrl+Shift+H"},
		{mod: hotkeyModCtrl | hotkeyModShift, vk: 0x4A, name: "Ctrl+Shift+J"},
	}
)

// tryRegisterHotkey 可通过 registerHotKeyFn 在测试中替换。
func tryRegisterHotkey(hwnd uintptr, id int, mod, vk uintptr) bool {
	r, _, _ := procRegisterHotKey.Call(hwnd, uintptr(id), mod, vk)
	return r != 0
}

var registerHotKeyFn = tryRegisterHotkey

// buildHotkeyCandidates 合并配置候选与回退候选，按给定顺序去重并过滤冲突组合。
func buildHotkeyCandidates(configured *hotkeyCandidate, fallbacks []hotkeyCandidate, exclude func(mod, vk uintptr) bool) []hotkeyCandidate {
	candidates := make([]hotkeyCandidate, 0, len(fallbacks)+1)
	add := func(c hotkeyCandidate) {
		if exclude != nil && exclude(c.mod, c.vk) {
			return
		}
		for _, existing := range candidates {
			if existing.mod == c.mod && existing.vk == c.vk {
				return
			}
		}
		candidates = append(candidates, c)
	}
	if configured != nil {
		add(*configured)
	}
	for _, fb := range fallbacks {
		add(fb)
	}
	return candidates
}

// registerFirstHotkeyCandidate 按顺序尝试注册，返回首个成功的下标与候选。
func registerFirstHotkeyCandidate(candidates []hotkeyCandidate, register func(mod, vk uintptr) bool) (int, hotkeyCandidate, bool) {
	for i, c := range candidates {
		if register(c.mod, c.vk) {
			return i, c, true
		}
	}
	return 0, hotkeyCandidate{}, false
}
