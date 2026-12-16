package store

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"online_asr_go/mic"
)

const (
	valueInputDeviceID = "InputDeviceID"
	regDWORD           = 4
)

func parseInputDeviceIDString(raw string) (uint32, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("store: empty InputDeviceID")
	}
	if strings.HasPrefix(s, "-") {
		// 兼容旧值把 WAVE_MAPPER 写成 -1 的情况。
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n == -1 {
			return mic.DefaultDeviceID, nil
		}
	}
	base := 10
	if len(s) > 2 && s[0] == '0' && (s[1] == 'x' || s[1] == 'X') {
		s = s[2:]
		base = 16
	}
	v, err := strconv.ParseUint(s, base, 32)
	if err != nil {
		return 0, fmt.Errorf("store: invalid InputDeviceID %q: %w", raw, err)
	}
	return uint32(v), nil
}

// queryInputDeviceID 读取 InputDeviceID 值，兼容 REG_DWORD 与旧的 REG_SZ/REG_EXPAND_SZ。
func queryInputDeviceID(hKey uintptr, name string) (uint32, bool, error) {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, false, fmt.Errorf("store: encode value name %q: %w", name, err)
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
			return 0, false, nil
		}
		if r != errorSuccess {
			return 0, false, fmt.Errorf("store: query registry value %q: %w", name, syscall.Errno(r))
		}

		switch typ {
		case regDWORD:
			if size < 4 || size > maxValueBytes {
				return 0, false, fmt.Errorf("store: registry value %q has invalid DWORD size %d", name, size)
			}
			buf := make([]byte, size)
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
				return 0, false, fmt.Errorf("store: read registry value %q: %w", name, syscall.Errno(r))
			}
			if typ != regDWORD {
				continue
			}
			return binary.LittleEndian.Uint32(buf[:4]), true, nil

		case regSZ, regExpandSZ:
			if size == 0 {
				return 0, false, fmt.Errorf("store: registry value %q is empty", name)
			}
			if size > maxValueBytes {
				return 0, false, fmt.Errorf("store: registry value %q too large (%d bytes)", name, size)
			}
			// 额外一个码元，保证即使数据缺少结尾 NUL 也不会越界。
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
				return 0, false, fmt.Errorf("store: read registry value %q: %w", name, syscall.Errno(r))
			}
			if typ != regSZ && typ != regExpandSZ {
				continue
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
			id, err := parseInputDeviceIDString(string(utf16.Decode(units)))
			if err != nil {
				return 0, false, err
			}
			return id, true, nil

		default:
			return 0, false, fmt.Errorf("store: registry value %q has unsupported type %d", name, typ)
		}
	}
	return 0, false, fmt.Errorf("store: registry value %q changed while being read", name)
}

// LoadInputDeviceID 从 HKCU\Software\DoubaoIME 读取麦克风输入设备 ID。
// 不存在时返回 ok=false, nil；只读不创建键。兼容 REG_DWORD 与旧的 REG_SZ。
func LoadInputDeviceID() (uint32, bool, error) {
	hKey, ok, err := openKey(true)
	if err != nil {
		return 0, false, err
	}
	if !ok {
		return 0, false, nil
	}
	defer procRegCloseKey.Call(hKey)
	return queryInputDeviceID(hKey, valueInputDeviceID)
}

// SaveInputDeviceID 将麦克风输入设备 ID 以 REG_DWORD 写入 HKCU\Software\DoubaoIME。
// 传入 mic.DefaultDeviceID 时删除该值以恢复系统默认（键或值不存在均不报错）。
func SaveInputDeviceID(id uint32) error {
	if id == mic.DefaultDeviceID {
		return deleteInputDeviceID()
	}

	hKey, err := createKey()
	if err != nil {
		return err
	}
	defer procRegCloseKey.Call(hKey)

	namePtr, err := syscall.UTF16PtrFromString(valueInputDeviceID)
	if err != nil {
		return fmt.Errorf("store: encode value name %q: %w", valueInputDeviceID, err)
	}
	v := id
	r, _, _ := procRegSetValueExW.Call(
		hKey,
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(regDWORD),
		uintptr(unsafe.Pointer(&v)),
		uintptr(4),
	)
	if r != errorSuccess {
		return fmt.Errorf("store: set registry value %q: %w", valueInputDeviceID, syscall.Errno(r))
	}
	return nil
}

func deleteInputDeviceID() error {
	subKey, err := syscall.UTF16PtrFromString(registrySubKey)
	if err != nil {
		return fmt.Errorf("store: encode registry path: %w", err)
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
		return fmt.Errorf("store: open registry key for delete: %w", syscall.Errno(r))
	}
	defer procRegCloseKey.Call(hKey)

	namePtr, err := syscall.UTF16PtrFromString(valueInputDeviceID)
	if err != nil {
		return fmt.Errorf("store: encode value name %q: %w", valueInputDeviceID, err)
	}
	r, _, _ = procRegDeleteValueW.Call(hKey, uintptr(unsafe.Pointer(namePtr)))
	if r == errorSuccess || isNotFound(r) {
		return nil
	}
	return fmt.Errorf("store: delete registry value %q: %w", valueInputDeviceID, syscall.Errno(r))
}
