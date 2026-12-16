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
	valueInputDeviceID             = "InputDeviceID"
	valueSubtitleAudioSource       = "SubtitleAudioSource"
	valueSubtitleAudioDeviceID     = "SubtitleAudioDeviceID"
	valueSubtitleAudioProcessPath  = "SubtitleAudioProcessPath"
	valueSubtitleAudioProcessPID   = "SubtitleAudioProcessPID"
	valueSubtitleAudioProcessStart = "SubtitleAudioProcessStart"
	regDWORD                       = 4
	regQWORD                       = 11

	// AudioSourceSystem 表示采集系统播放声音（WASAPI Loopback）。
	AudioSourceSystem = "system"
	// AudioSourceMic 表示采集指定麦克风输入设备（waveIn）。
	AudioSourceMic = "mic"
	// AudioSourceProcess 表示采集指定进程树播放的声音（Windows Process Loopback）。
	AudioSourceProcess = "process"
)

// SubtitleAudioConfig 保存实时字幕的音频输入源配置。
// Source 为 system/mic/process；仅 mic 使用 DeviceID，仅 process 使用 Process* 字段。
type SubtitleAudioConfig struct {
	Source           string
	DeviceID         uint32
	ProcessPath      string
	ProcessPID       uint32
	ProcessStartTime uint64
}

func defaultSubtitleAudioConfig() SubtitleAudioConfig {
	return SubtitleAudioConfig{
		Source:   AudioSourceSystem,
		DeviceID: mic.DefaultDeviceID,
	}
}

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

// queryStringTolerant 读取字符串值；值缺失或类型不是字符串时返回 present=false, nil。
func queryStringTolerant(hKey uintptr, name string) (string, bool, error) {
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
			return "", false, nil
		}
		if size == 0 {
			return "", true, nil
		}
		if size > maxValueBytes {
			return "", false, fmt.Errorf("store: registry value %q too large (%d bytes)", name, size)
		}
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
			return "", false, nil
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

// queryDWORDTolerant 读取 REG_DWORD 值；值缺失、类型不符或长度不足时返回 present=false, nil。
func queryDWORDTolerant(hKey uintptr, name string) (uint32, bool, error) {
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
		if typ != regDWORD || size < 4 || size > maxValueBytes {
			return 0, false, nil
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
			return 0, false, nil
		}
		return binary.LittleEndian.Uint32(buf[:4]), true, nil
	}
	return 0, false, fmt.Errorf("store: registry value %q changed while being read", name)
}

func normalizeAudioSource(source string) string {
	switch strings.TrimSpace(source) {
	case AudioSourceMic:
		return AudioSourceMic
	case AudioSourceProcess:
		return AudioSourceProcess
	case AudioSourceSystem:
		return AudioSourceSystem
	default:
		return AudioSourceSystem
	}
}

func normalizeSubtitleAudioConfig(cfg SubtitleAudioConfig) SubtitleAudioConfig {
	out := SubtitleAudioConfig{
		Source:   normalizeAudioSource(cfg.Source),
		DeviceID: mic.DefaultDeviceID,
	}
	switch out.Source {
	case AudioSourceMic:
		out.DeviceID = cfg.DeviceID
		if out.DeviceID == 0 {
			out.DeviceID = mic.DefaultDeviceID
		}
	case AudioSourceProcess:
		path := strings.TrimSpace(cfg.ProcessPath)
		if path == "" {
			return defaultSubtitleAudioConfig()
		}
		out.ProcessPath = path
		out.ProcessPID = cfg.ProcessPID
		out.ProcessStartTime = cfg.ProcessStartTime
	}
	return out
}

func queryQWORDTolerant(hKey uintptr, name string) (uint64, bool, error) {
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
		if typ != regQWORD || size < 8 || size > maxValueBytes {
			return 0, false, nil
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
		if typ != regQWORD || cbData < 8 {
			return 0, false, nil
		}
		return binary.LittleEndian.Uint64(buf[:8]), true, nil
	}
	return 0, false, fmt.Errorf("store: registry value %q changed while being read", name)
}

func setQWORD(hKey uintptr, name string, value uint64) error {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return fmt.Errorf("store: encode value name %q: %w", name, err)
	}
	v := value
	r, _, _ := procRegSetValueExW.Call(
		hKey,
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(regQWORD),
		uintptr(unsafe.Pointer(&v)),
		uintptr(8),
	)
	if r != errorSuccess {
		return fmt.Errorf("store: set registry value %q: %w", name, syscall.Errno(r))
	}
	return nil
}

func setDWORD(hKey uintptr, name string, value uint32) error {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return fmt.Errorf("store: encode value name %q: %w", name, err)
	}
	v := value
	r, _, _ := procRegSetValueExW.Call(
		hKey,
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(regDWORD),
		uintptr(unsafe.Pointer(&v)),
		uintptr(4),
	)
	if r != errorSuccess {
		return fmt.Errorf("store: set registry value %q: %w", name, syscall.Errno(r))
	}
	return nil
}

func deleteRegistryValue(hKey uintptr, name string) error {
	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return fmt.Errorf("store: encode value name %q: %w", name, err)
	}
	r, _, _ := procRegDeleteValueW.Call(hKey, uintptr(unsafe.Pointer(namePtr)))
	if r == errorSuccess || isNotFound(r) {
		return nil
	}
	return fmt.Errorf("store: delete registry value %q: %w", name, syscall.Errno(r))
}

// LoadSubtitleAudioConfig 读取实时字幕的音频输入源完整配置（system/mic/process）。
// 默认/缺失/非法 source、process 缺少路径均归一为 system；全程只读，
// 不创建注册表键，不写文件。
func LoadSubtitleAudioConfig() (SubtitleAudioConfig, error) {
	cfg := defaultSubtitleAudioConfig()
	hKey, ok, err := openKey(true)
	if err != nil {
		return cfg, err
	}
	if !ok {
		return cfg, nil
	}
	defer procRegCloseKey.Call(hKey)

	raw, present, err := queryStringTolerant(hKey, valueSubtitleAudioSource)
	if err != nil {
		return cfg, err
	}
	if !present {
		return cfg, nil
	}
	switch strings.TrimSpace(raw) {
	case AudioSourceMic:
		cfg.Source = AudioSourceMic
	case AudioSourceSystem:
		return cfg, nil
	case AudioSourceProcess:
		path, presentPath, err := queryStringTolerant(hKey, valueSubtitleAudioProcessPath)
		if err != nil {
			return defaultSubtitleAudioConfig(), err
		}
		path = strings.TrimSpace(path)
		if !presentPath || path == "" {
			return defaultSubtitleAudioConfig(), nil
		}
		cfg.Source = AudioSourceProcess
		cfg.ProcessPath = path
		if pid, presentPID, err := queryDWORDTolerant(hKey, valueSubtitleAudioProcessPID); err != nil {
			return defaultSubtitleAudioConfig(), err
		} else if presentPID {
			cfg.ProcessPID = pid
		}
		if start, presentStart, err := queryQWORDTolerant(hKey, valueSubtitleAudioProcessStart); err != nil {
			return defaultSubtitleAudioConfig(), err
		} else if presentStart {
			cfg.ProcessStartTime = start
		}
		return cfg, nil
	default:
		return cfg, nil
	}

	id, presentID, err := queryDWORDTolerant(hKey, valueSubtitleAudioDeviceID)
	if err != nil {
		return SubtitleAudioConfig{Source: AudioSourceMic, DeviceID: mic.DefaultDeviceID}, err
	}
	if presentID {
		cfg.DeviceID = id
	}
	return cfg, nil
}

// SaveSubtitleAudioConfig 保存实时字幕音频输入源配置并清理其他模式遗留值。
// 不写任何文件。
func SaveSubtitleAudioConfig(cfg SubtitleAudioConfig) error {
	cfg = normalizeSubtitleAudioConfig(cfg)
	hKey, err := createKey()
	if err != nil {
		return err
	}
	defer procRegCloseKey.Call(hKey)

	if err := setString(hKey, valueSubtitleAudioSource, cfg.Source); err != nil {
		return err
	}
	switch cfg.Source {
	case AudioSourceMic:
		if err := deleteRegistryValue(hKey, valueSubtitleAudioProcessPath); err != nil {
			return err
		}
		if err := deleteRegistryValue(hKey, valueSubtitleAudioProcessPID); err != nil {
			return err
		}
		if err := deleteRegistryValue(hKey, valueSubtitleAudioProcessStart); err != nil {
			return err
		}
		if cfg.DeviceID == mic.DefaultDeviceID {
			return deleteRegistryValue(hKey, valueSubtitleAudioDeviceID)
		}
		return setDWORD(hKey, valueSubtitleAudioDeviceID, cfg.DeviceID)
	case AudioSourceProcess:
		if err := deleteRegistryValue(hKey, valueSubtitleAudioDeviceID); err != nil {
			return err
		}
		if err := setString(hKey, valueSubtitleAudioProcessPath, cfg.ProcessPath); err != nil {
			return err
		}
		if cfg.ProcessPID == 0 {
			if err := deleteRegistryValue(hKey, valueSubtitleAudioProcessPID); err != nil {
				return err
			}
		} else if err := setDWORD(hKey, valueSubtitleAudioProcessPID, cfg.ProcessPID); err != nil {
			return err
		}
		if cfg.ProcessStartTime == 0 {
			return deleteRegistryValue(hKey, valueSubtitleAudioProcessStart)
		}
		return setQWORD(hKey, valueSubtitleAudioProcessStart, cfg.ProcessStartTime)
	default:
		if err := deleteRegistryValue(hKey, valueSubtitleAudioDeviceID); err != nil {
			return err
		}
		if err := deleteRegistryValue(hKey, valueSubtitleAudioProcessPath); err != nil {
			return err
		}
		if err := deleteRegistryValue(hKey, valueSubtitleAudioProcessPID); err != nil {
			return err
		}
		return deleteRegistryValue(hKey, valueSubtitleAudioProcessStart)
	}
}

// LoadSubtitleAudioSource 兼容旧调用：读取 source 与 deviceID。
// 对 mic 返回设备 ID；对 system/process 返回 mic.DefaultDeviceID。新代码应使用 LoadSubtitleAudioConfig。
func LoadSubtitleAudioSource() (source string, deviceID uint32, err error) {
	cfg, err := LoadSubtitleAudioConfig()
	if err != nil {
		return AudioSourceSystem, mic.DefaultDeviceID, err
	}
	return cfg.Source, cfg.DeviceID, nil
}

// SaveSubtitleAudioSource 兼容旧调用：只支持 system/mic，非法 source 归一为 system。
func SaveSubtitleAudioSource(source string, deviceID uint32) error {
	cfg := SubtitleAudioConfig{
		Source:   normalizeAudioSource(source),
		DeviceID: deviceID,
	}
	return SaveSubtitleAudioConfig(cfg)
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
