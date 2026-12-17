//go:build windows

package mic

import (
	"reflect"
	"testing"
)

func TestResolveProcessRoot(t *testing.T) {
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
	if got := resolveProcessRoot(15829, nodes); got != 45532 {
		t.Fatalf("chrome root = %d, want 45532", got)
	}
	if got := resolveProcessRoot(51356, nodes); got != 3004 {
		t.Fatalf("helper root = %d, want 3004", got)
	}
	if got := resolveProcessRoot(99999, nodes); got != 99999 {
		t.Fatalf("unknown pid root = %d, want itself", got)
	}

	// same basename fallback when full path unavailable; different parent exe breaks chain.
	fallbackNodes := map[uint32]procNode{
		10: {PID: 10, PPID: 20, Exe: "player.exe"},
		20: {PID: 20, PPID: 30, Exe: "PLAYER.EXE"},
		30: {PID: 30, PPID: 0, Exe: "explorer.exe"},
	}
	if got := resolveProcessRoot(10, fallbackNodes); got != 20 {
		t.Fatalf("fallback exe-name root = %d, want 20", got)
	}

	// cycle guard: A<->B same exe must terminate deterministically.
	cycle := map[uint32]procNode{
		1: {PID: 1, PPID: 2, Exe: "a.exe"},
		2: {PID: 2, PPID: 1, Exe: "a.exe"},
	}
	if got := resolveProcessRoot(1, cycle); got != 1 && got != 2 {
		t.Fatalf("cycle root = %d, want 1 or 2", got)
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
