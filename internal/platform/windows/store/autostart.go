//go:build windows

package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	autostartValueName = "DoubaoIME"
	keySetValue        = 0x0002
)

// autostartRunSubKey is a variable so tests can point it at a throwaway key.
var (
	autostartRunSubKey  = `Software\Microsoft\Windows\CurrentVersion\Run`
	procRegDeleteValueW = advapi32.NewProc("RegDeleteValueW")
)

// autostartExecutable returns the clean, absolute path of the running exe.
func autostartExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("store: locate executable: %w", err)
	}
	exe = filepath.Clean(exe)
	if exe == "" || exe == "." {
		return "", fmt.Errorf("store: empty executable path")
	}
	if strings.IndexByte(exe, '"') >= 0 {
		return "", fmt.Errorf("store: executable path contains quote")
	}
	return exe, nil
}

// autostartCommand returns the quoted executable path stored in the Run key.
func autostartCommand() (string, error) {
	exe, err := autostartExecutable()
	if err != nil {
		return "", err
	}
	return `"` + exe + `"`, nil
}

// readAutostartValue reads the Run value without creating any registry key.
func readAutostartValue() (string, bool, error) {
	subKey, err := syscall.UTF16PtrFromString(autostartRunSubKey)
	if err != nil {
		return "", false, fmt.Errorf("store: encode autostart key: %w", err)
	}
	var hKey uintptr
	r, _, _ := procRegOpenKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(subKey)),
		0,
		uintptr(keyRead),
		uintptr(unsafe.Pointer(&hKey)),
	)
	if isNotFound(r) {
		return "", false, nil
	}
	if r != errorSuccess {
		return "", false, fmt.Errorf("store: open autostart key: %w", syscall.Errno(r))
	}
	defer procRegCloseKey.Call(hKey)
	return queryString(hKey, autostartValueName)
}

// autostartValueMatches reports whether a Run value launches the given exe.
func autostartValueMatches(value, exe string) bool {
	v := strings.TrimSpace(value)
	if v == "" {
		return false
	}
	var target string
	if strings.HasPrefix(v, `"`) {
		if end := strings.IndexByte(v[1:], '"'); end >= 0 {
			target = v[1 : 1+end]
		} else {
			target = strings.Trim(v, `"`)
		}
	} else {
		target = v
		if !strings.EqualFold(filepath.Clean(v), filepath.Clean(exe)) {
			fields := strings.Fields(v)
			if len(fields) > 0 {
				target = strings.Trim(fields[0], `"`)
			}
		}
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(target), filepath.Clean(exe))
}

// AutostartEnabled reports whether HKCU\...\Run contains a DoubaoIME value
// that launches the current executable. It is strictly read-only: missing
// keys are never created.
func AutostartEnabled() (bool, error) {
	value, ok, err := readAutostartValue()
	if err != nil || !ok {
		return false, err
	}
	exe, err := autostartExecutable()
	if err != nil {
		return false, err
	}
	return autostartValueMatches(value, exe), nil
}

// SetAutostart enables or disables automatic startup for the current
// executable by writing or deleting HKCU\...\Run\DoubaoIME.
func SetAutostart(enabled bool) error {
	subKey, err := syscall.UTF16PtrFromString(autostartRunSubKey)
	if err != nil {
		return fmt.Errorf("store: encode autostart key: %w", err)
	}
	if enabled {
		cmd, err := autostartCommand()
		if err != nil {
			return err
		}
		var hKey uintptr
		r, _, _ := procRegCreateKeyExW.Call(
			hkeyCurrentUser,
			uintptr(unsafe.Pointer(subKey)),
			0,
			0,
			0,
			uintptr(keyWrite),
			0,
			uintptr(unsafe.Pointer(&hKey)),
			0,
		)
		if r != errorSuccess {
			return fmt.Errorf("store: open autostart key for write: %w", syscall.Errno(r))
		}
		defer procRegCloseKey.Call(hKey)
		if err := setString(hKey, autostartValueName, cmd); err != nil {
			return fmt.Errorf("store: save autostart: %w", err)
		}
		return nil
	}

	var hKey uintptr
	r, _, _ := procRegOpenKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(subKey)),
		0,
		uintptr(keySetValue),
		uintptr(unsafe.Pointer(&hKey)),
	)
	if isNotFound(r) {
		return nil
	}
	if r != errorSuccess {
		return fmt.Errorf("store: open autostart key: %w", syscall.Errno(r))
	}
	defer procRegCloseKey.Call(hKey)
	namePtr, err := syscall.UTF16PtrFromString(autostartValueName)
	if err != nil {
		return fmt.Errorf("store: encode autostart value name: %w", err)
	}
	r, _, _ = procRegDeleteValueW.Call(hKey, uintptr(unsafe.Pointer(namePtr)))
	if r == errorSuccess || isNotFound(r) {
		return nil
	}
	return fmt.Errorf("store: delete autostart value: %w", syscall.Errno(r))
}
