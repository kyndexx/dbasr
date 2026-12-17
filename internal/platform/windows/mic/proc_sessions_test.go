//go:build windows

package mic

import (
	"reflect"
	"testing"
)

func TestProcessPathResolverRootInfo(t *testing.T) {
	chrome := `C:\Program Files\Google\Chrome\Application\chrome.exe`
	helper := `C:\Apps\helper.exe`
	nodes := map[uint32]procNode{
		1:     {PID: 1, PPID: 0, Exe: "explorer.exe", Path: `C:\Windows\explorer.exe`},
		45532: {PID: 45532, PPID: 1, Exe: "chrome.exe", Path: chrome},
		15828: {PID: 15828, PPID: 45532, Exe: "chrome.exe", Path: chrome},
		15829: {PID: 15829, PPID: 15828, Exe: "chrome.exe", Path: `C:\Program Files\Google\Chrome\Application\CHROME.EXE`},
		3004:  {PID: 3004, PPID: 100, Exe: "helper.exe", Path: helper},
		51356: {PID: 51356, PPID: 3004, Exe: "helper.exe", Path: helper},
		100:   {PID: 100, PPID: 0, Exe: "powershell.exe", Path: `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`},
	}
	resolver := newProcessPathResolver(nodes)
	// Seed the resolver path cache so the test does not depend on real processes.
	resolver.cache[45532] = chrome
	resolver.cache[15828] = chrome
	resolver.cache[15829] = `C:\Program Files\Google\Chrome\Application\CHROME.EXE`
	resolver.cache[3004] = helper
	resolver.cache[51356] = helper
	resolver.cache[1] = `C:\Windows\explorer.exe`
	resolver.cache[100] = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`

	if root, path, name := resolver.rootInfo(15829); root != 45532 || path != chrome || name != "chrome.exe" {
		t.Fatalf("chrome rootInfo = (%d, %q, %q), want (45532, %q, chrome.exe)", root, path, name, chrome)
	}
	if root, path, name := resolver.rootInfo(51356); root != 3004 || path != helper || name != "helper.exe" {
		t.Fatalf("helper rootInfo = (%d, %q, %q), want (3004, %q, helper.exe)", root, path, name, helper)
	}
	resolver.cache[99999] = `C:\Apps\ghost.exe`
	if root, path, name := resolver.rootInfo(99999); root != 99999 || path != `C:\Apps\ghost.exe` || name != "ghost.exe" {
		t.Fatalf("unknown pid rootInfo = (%d, %q, %q), want cached path", root, path, name)
	}
	if root, path, name := resolver.rootInfo(88888); root != 88888 || path != "" || name != "PID 88888" {
		t.Fatalf("missing pid rootInfo = (%d, %q, %q)", root, path, name)
	}
	if info := resolver.audioProcessInfo(15829, audioSessionStateActive); info.RootPID != 45532 || info.ExePath != chrome || info.Name != "chrome.exe" || !info.Active {
		t.Fatalf("audioProcessInfo = %+v", info)
	}

	// Same basename fallback when full paths are unavailable; different parent exe breaks chain.
	fallbackNodes := map[uint32]procNode{
		10: {PID: 10, PPID: 20, Exe: "player.exe"},
		20: {PID: 20, PPID: 30, Exe: "PLAYER.EXE"},
		30: {PID: 30, PPID: 0, Exe: "explorer.exe"},
	}
	fallback := newProcessPathResolver(fallbackNodes)
	fallback.cache[10] = ""
	fallback.cache[20] = ""
	fallback.cache[30] = ""
	if root, path, name := fallback.rootInfo(10); root != 20 || path != "" || name != "PLAYER.EXE" {
		t.Fatalf("fallback exe-name rootInfo = (%d, %q, %q), want root 20", root, path, name)
	}

	// Cycle guard: A<->B same exe must terminate deterministically.
	cycle := map[uint32]procNode{
		1: {PID: 1, PPID: 2, Exe: "a.exe"},
		2: {PID: 2, PPID: 1, Exe: "a.exe"},
	}
	cycleResolver := newProcessPathResolver(cycle)
	cycleResolver.cache[1] = ""
	cycleResolver.cache[2] = ""
	if root, _, _ := cycleResolver.rootInfo(1); root != 1 && root != 2 {
		t.Fatalf("cycle root = %d, want 1 or 2", root)
	}
}

func TestDedupeAndSortProcesses(t *testing.T) {
	rows := []AudioProcessInfo{
		{RootPID: 300, ExePath: `C:\Apps\z.exe`, Name: "z.exe", Active: false, State: audioSessionStateInactive},
		{RootPID: 200, ExePath: `C:\Apps\chrome.exe`, Name: "chrome.exe", Active: false, State: audioSessionStateInactive},
		{RootPID: 200, ExePath: `C:\Apps\chrome.exe`, Name: "chrome.exe", Active: true, State: audioSessionStateActive, StartTime: 99},
		{RootPID: 100, ExePath: `C:\Apps\b.exe`, Name: "b.exe", Active: false, State: audioSessionStateInactive},
		{RootPID: 0, ExePath: ``, Name: "SystemSounds", Active: true, State: audioSessionStateActive},
	}
	got := dedupeAndSortProcesses(rows)
	if len(got) != 3 {
		t.Fatalf("deduped len = %d, want 3: %+v", len(got), got)
	}
	if got[0].RootPID != 200 || !got[0].Active || got[0].State != audioSessionStateActive || got[0].StartTime != 99 {
		t.Fatalf("first should be merged active chrome: %+v", got[0])
	}
	if got[1].RootPID != 100 || got[1].Name != "b.exe" {
		t.Fatalf("second = %+v, want inactive b.exe", got[1])
	}
	if got[2].RootPID != 300 || got[2].Active {
		t.Fatalf("third = %+v, want inactive z.exe", got[2])
	}

	empty := dedupeAndSortProcesses(nil)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("nil rows should return non-nil empty slice: %#v", empty)
	}
}

func TestSelectProcessCandidate(t *testing.T) {
	inactive := AudioProcessInfo{RootPID: 10, Active: false, StartTime: 100}
	activeA := AudioProcessInfo{RootPID: 20, Active: true, StartTime: 200}
	activeB := AudioProcessInfo{RootPID: 30, Active: true, StartTime: 300}

	got, ok := selectProcessCandidate([]AudioProcessInfo{inactive, activeA, activeB}, 0, 0)
	if !ok || got.RootPID != 20 {
		t.Fatalf("no hint selection = (%+v, %v), want active lowest pid 20", got, ok)
	}
	got, ok = selectProcessCandidate([]AudioProcessInfo{inactive, activeA, activeB}, 0, 300)
	if !ok || got.RootPID != 30 {
		t.Fatalf("start hint selection = (%+v, %v), want 30", got, ok)
	}
	got, ok = selectProcessCandidate([]AudioProcessInfo{inactive, activeA, activeB}, 30, 0)
	if !ok || got.RootPID != 30 {
		t.Fatalf("pid hint selection = (%+v, %v), want 30", got, ok)
	}
	got, ok = selectProcessCandidate([]AudioProcessInfo{inactive}, 0, 0)
	if !ok || got.RootPID != 10 {
		t.Fatalf("only inactive selection = (%+v, %v), want 10", got, ok)
	}
	if _, ok := selectProcessCandidate(nil, 0, 0); ok {
		t.Fatal("empty candidates should return ok=false")
	}
}

func TestProcessPathHelpers(t *testing.T) {
	if got := normalizeProcessPath(`  C:\Apps\Player.exe  `); got != `C:\Apps\Player.exe` {
		t.Fatalf("normalizeProcessPath = %q", got)
	}
	if !sameProcessPath(`C:\Apps\Player.exe`, `c:\apps\player.EXE`) {
		t.Fatal("sameProcessPath should ignore case")
	}
	if sameProcessPath(`C:\Apps\Player.exe`, "") || sameProcessPath(`C:\Apps\a.exe`, `C:\Apps\b.exe`) {
		t.Fatal("sameProcessPath should reject empty/different paths")
	}
	if got := procNodeName(procNode{PID: 5}); got != "PID 5" {
		t.Fatalf("procNodeName fallback = %q", got)
	}
	if got := procNodeName(procNode{PID: 5, Path: `C:\Apps\chrome.exe`}); got != "chrome.exe" {
		t.Fatalf("procNodeName path = %q", got)
	}
	if !reflect.DeepEqual(dedupeAndSortProcesses([]AudioProcessInfo{}), []AudioProcessInfo{}) {
		t.Fatal("empty slice should remain empty non-nil")
	}
}
