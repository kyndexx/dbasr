//go:build windows

// Package store persists credentials and UI settings in the Windows registry
// so the application never needs to create files next to the executable.
// Platform-neutral configuration models, defaults, and normalization live in
// internal/core/config.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"online_asr_go/device"
)

const (
	hkeyCurrentUser = uintptr(0x80000001)

	keyRead  = 0x20019
	keyWrite = 0x20006

	regSZ       = 1
	regExpandSZ = 2

	errorSuccess      = 0
	errorFileNotFound = 2
	errorPathNotFound = 3
	errorMoreData     = 234

	maxValueBytes = 1 << 20
)

// registrySubKey is a variable so tests can point it at a throwaway key.
var registrySubKey = `Software\DoubaoIME`

const (
	valueDeviceID   = "DeviceID"
	valueInstallID  = "InstallID"
	valueCDID       = "CDID"
	valueOpenUDID   = "OpenUDID"
	valueClientUDID = "ClientUDID"
	valueToken      = "Token"
	valueHotkey     = "Hotkey"
)

var (
	advapi32             = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW    = advapi32.NewProc("RegOpenKeyExW")
	procRegCreateKeyExW  = advapi32.NewProc("RegCreateKeyExW")
	procRegCloseKey      = advapi32.NewProc("RegCloseKey")
	procRegQueryValueExW = advapi32.NewProc("RegQueryValueExW")
	procRegSetValueExW   = advapi32.NewProc("RegSetValueExW")
)

func isNotFound(code uintptr) bool {
	return code == errorFileNotFound || code == errorPathNotFound
}

func openKey(readOnly bool) (uintptr, bool, error) {
	subKey, err := syscall.UTF16PtrFromString(registrySubKey)
	if err != nil {
		return 0, false, fmt.Errorf("store: encode registry path: %w", err)
	}
	access := uintptr(keyRead)
	if !readOnly {
		access = uintptr(keyWrite)
	}
	var hKey uintptr
	r, _, _ := procRegOpenKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(subKey)),
		0,
		access,
		uintptr(unsafe.Pointer(&hKey)),
	)
	if isNotFound(r) {
		return 0, false, nil
	}
	if r != errorSuccess {
		return 0, false, fmt.Errorf("store: open registry key: %w", syscall.Errno(r))
	}
	return hKey, true, nil
}

func createKey() (uintptr, error) {
	subKey, err := syscall.UTF16PtrFromString(registrySubKey)
	if err != nil {
		return 0, fmt.Errorf("store: encode registry path: %w", err)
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
		return 0, fmt.Errorf("store: create registry key: %w", syscall.Errno(r))
	}
	return hKey, nil
}

func queryString(hKey uintptr, name string) (string, bool, error) {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", false, fmt.Errorf("store: encode value name %q: %w", name, err)
	}

	for attempt := 0; attempt < 3; attempt++ {
		var typ uint32
		var size uint32
		r, _, _ := procRegQueryValueExW.Call(
			hKey,
			uintptr(unsafe.Pointer(namePtr)),
			0,
			uintptr(unsafe.Pointer(&typ)),
			0,
			uintptr(unsafe.Pointer(&size)),
		)
		if isNotFound(r) {
			return "", false, nil
		}
		if r != errorSuccess {
			return "", false, fmt.Errorf("store: query registry value %q: %w", name, syscall.Errno(r))
		}
		if typ != regSZ && typ != regExpandSZ {
			return "", false, fmt.Errorf("store: registry value %q has unsupported type %d", name, typ)
		}
		if size == 0 {
			return "", true, nil
		}
		if size > maxValueBytes {
			return "", false, fmt.Errorf("store: registry value %q too large (%d bytes)", name, size)
		}

		// One extra code unit guarantees space for a terminating NUL even if
		// the stored data is malformed or changed between the two calls.
		buf := make([]uint16, int(size/2)+1)
		cbData := size
		r, _, _ = procRegQueryValueExW.Call(
			hKey,
			uintptr(unsafe.Pointer(namePtr)),
			0,
			uintptr(unsafe.Pointer(&typ)),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&cbData)),
		)
		if r == errorMoreData {
			continue
		}
		if r != errorSuccess {
			return "", false, fmt.Errorf("store: read registry value %q: %w", name, syscall.Errno(r))
		}
		if typ != regSZ && typ != regExpandSZ {
			return "", false, fmt.Errorf("store: registry value %q has unsupported type %d", name, typ)
		}
		n := int(cbData / 2)
		if n > len(buf) {
			n = len(buf)
		}
		units := buf[:n]
		for i, v := range units {
			if v == 0 {
				units = units[:i]
				break
			}
		}
		return string(utf16.Decode(units)), true, nil
	}
	return "", false, fmt.Errorf("store: registry value %q changed while being read", name)
}

func setString(hKey uintptr, name, value string) error {
	if strings.IndexByte(value, 0) >= 0 {
		return fmt.Errorf("store: value %q contains NUL", name)
	}
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return fmt.Errorf("store: encode value name %q: %w", name, err)
	}
	units := utf16.Encode([]rune(value))
	data := make([]uint16, len(units)+1) // includes trailing NUL
	copy(data, units)

	r, _, _ := procRegSetValueExW.Call(
		hKey,
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(regSZ),
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)*2),
	)
	if r != errorSuccess {
		return fmt.Errorf("store: set registry value %q: %w", name, syscall.Errno(r))
	}
	return nil
}

// LoadCredentials reads credentials from HKCU\Software\DoubaoIME.
// The bool result is false (with a nil error) when no credentials are stored.
// If the registry has no credentials, legacy read-only reg.json files next to
// the executable or in the current directory are checked and, when valid,
// automatically migrated to the registry. Legacy files are never modified.
func LoadCredentials() (*device.DeviceCredentials, bool, error) {
	hKey, ok, err := openKey(true)
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return migrateLegacyCredentials()
	}
	defer procRegCloseKey.Call(hKey)

	deviceID, ok, err := queryString(hKey, valueDeviceID)
	if err != nil {
		return nil, false, err
	}
	if !ok || deviceID == "" {
		return migrateLegacyCredentials()
	}

	c := &device.DeviceCredentials{DeviceID: deviceID}
	fields := []struct {
		name string
		dst  *string
	}{
		{valueInstallID, &c.InstallID},
		{valueCDID, &c.CDID},
		{valueOpenUDID, &c.OpenUDID},
		{valueClientUDID, &c.ClientUDID},
		{valueToken, &c.Token},
	}
	for _, f := range fields {
		v, present, err := queryString(hKey, f.name)
		if err != nil {
			return nil, false, err
		}
		if present {
			*f.dst = v
		}
	}
	if c.Token != device.ASRAppKey {
		c.Token = device.ASRAppKey
	}
	return c, true, nil
}

// SaveCredentials writes credentials to HKCU\Software\DoubaoIME.
// Token is always normalized to device.ASRAppKey.
func SaveCredentials(c *device.DeviceCredentials) error {
	if c == nil {
		return errors.New("store: nil credentials")
	}
	creds := *c
	if creds.Token != device.ASRAppKey {
		creds.Token = device.ASRAppKey
	}

	hKey, err := createKey()
	if err != nil {
		return err
	}
	defer procRegCloseKey.Call(hKey)

	values := []struct {
		name  string
		value string
	}{
		{valueDeviceID, creds.DeviceID},
		{valueInstallID, creds.InstallID},
		{valueCDID, creds.CDID},
		{valueOpenUDID, creds.OpenUDID},
		{valueClientUDID, creds.ClientUDID},
		{valueToken, creds.Token},
	}
	for _, v := range values {
		if err := setString(hKey, v.name, v.value); err != nil {
			return err
		}
	}
	return nil
}

// LoadHotkey reads the hotkey from HKCU\Software\DoubaoIME.
// The bool result is false (with a nil error) when no hotkey is stored.
// If the registry has no hotkey, legacy read-only config.json files next to
// the executable or in the current directory are checked and, when valid,
// automatically migrated to the registry. Legacy files are never modified.
func LoadHotkey() (string, bool, error) {
	hKey, ok, err := openKey(true)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return migrateLegacyHotkey()
	}
	defer procRegCloseKey.Call(hKey)

	hotkey, ok, err := queryString(hKey, valueHotkey)
	if err != nil {
		return "", false, err
	}
	if !ok || hotkey == "" {
		return migrateLegacyHotkey()
	}
	return hotkey, true, nil
}

// SaveHotkey writes the hotkey to HKCU\Software\DoubaoIME.
func SaveHotkey(hotkey string) error {
	if strings.TrimSpace(hotkey) == "" {
		return errors.New("store: empty hotkey")
	}
	hKey, err := createKey()
	if err != nil {
		return err
	}
	defer procRegCloseKey.Call(hKey)

	return setString(hKey, valueHotkey, hotkey)
}

func legacyFilePaths(name string) []string {
	var paths []string
	seen := make(map[string]bool)
	add := func(dir string) {
		if dir == "" {
			return
		}
		p := filepath.Join(dir, name)
		key := strings.ToLower(filepath.Clean(p))
		if abs, err := filepath.Abs(p); err == nil {
			key = strings.ToLower(abs)
		}
		if seen[key] {
			return
		}
		seen[key] = true
		paths = append(paths, p)
	}
	if exe, err := os.Executable(); err == nil {
		add(filepath.Dir(exe))
	}
	if cwd, err := os.Getwd(); err == nil {
		add(cwd)
	}
	return paths
}

func migrateLegacyCredentials() (*device.DeviceCredentials, bool, error) {
	for _, p := range legacyFilePaths("reg.json") {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var c device.DeviceCredentials
		if err := json.Unmarshal(data, &c); err != nil || c.DeviceID == "" {
			continue
		}
		if c.Token != device.ASRAppKey {
			c.Token = device.ASRAppKey
		}
		// Best effort: the legacy file stays in place, so a failed save will
		// simply be retried on the next start.
		_ = SaveCredentials(&c)
		return &c, true, nil
	}
	return nil, false, nil
}

func migrateLegacyHotkey() (string, bool, error) {
	for _, p := range legacyFilePaths("config.json") {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var cfg struct {
			Hotkey string `json:"hotkey"`
		}
		if err := json.Unmarshal(data, &cfg); err != nil || cfg.Hotkey == "" {
			continue
		}
		// Best effort, same rationale as migrateLegacyCredentials.
		_ = SaveHotkey(cfg.Hotkey)
		return cfg.Hotkey, true, nil
	}
	return "", false, nil
}
