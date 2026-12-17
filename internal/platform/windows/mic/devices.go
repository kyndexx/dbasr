//go:build windows

package mic

import (
	"sync/atomic"
	"unicode/utf16"
	"unsafe"

	"online_asr_go/internal/core/config"
)

// DefaultDeviceID 表示跟随系统默认输入设备（WAVE_MAPPER）。
const DefaultDeviceID uint32 = config.DefaultInputDeviceID

// DeviceInfo 描述一个 waveIn 输入设备。
type DeviceInfo struct {
	ID        uint32
	Name      string
	IsDefault bool
}

// waveInCapsW 对应 Win32 WAVEINCAPSW（80 字节）：
//
//	WORD wMid; WORD wPid; UINT vDriverVersion;
//	WCHAR szPname[MAXPNAMELEN]; DWORD dwFormats;
//	WORD wChannels; WORD wReserved1;
type waveInCapsW struct {
	wMid           uint16
	wPid           uint16
	vDriverVersion uint32
	szPname        [32]uint16
	dwFormats      uint32
	wChannels      uint16
	wReserved1     uint16
}

var (
	procWaveInGetNumDevs  = winmm.NewProc("waveInGetNumDevs")
	procWaveInGetDevCapsW = winmm.NewProc("waveInGetDevCapsW")
	procWaveInGetID       = winmm.NewProc("waveInGetID")

	preferredDeviceID atomic.Uint32
)

func init() {
	preferredDeviceID.Store(DefaultDeviceID)
}

// SetPreferredDeviceID 设置优先使用的输入设备 ID。
// DefaultDeviceID 或 0 表示使用系统默认输入设备（WAVE_MAPPER）。
func SetPreferredDeviceID(id uint32) {
	preferredDeviceID.Store(id)
}

// PreferredDeviceID 返回当前优先使用的输入设备 ID。
func PreferredDeviceID() uint32 {
	return preferredDeviceID.Load()
}

// ListDevices 枚举所有 waveIn 输入设备，并检测当前系统默认输入设备。
// 设备列表为空时返回空切片和 nil 错误；检测默认设备失败时不会让 API 失败。
func ListDevices() ([]DeviceInfo, error) {
	num, _, _ := procWaveInGetNumDevs.Call()
	count := int(uint32(num))
	if count <= 0 {
		return []DeviceInfo{}, nil
	}

	devices := make([]DeviceInfo, 0, count)
	for i := 0; i < count; i++ {
		var caps waveInCapsW
		ret, _, _ := procWaveInGetDevCapsW.Call(
			uintptr(uint32(i)),
			uintptr(unsafe.Pointer(&caps)),
			unsafe.Sizeof(caps),
		)
		if ret != MMSYSERR_NOERROR {
			continue
		}
		end := len(caps.szPname)
		for j, u := range caps.szPname {
			if u == 0 {
				end = j
				break
			}
		}
		name := string(utf16.Decode(caps.szPname[:end]))
		devices = append(devices, DeviceInfo{
			ID:   uint32(i),
			Name: name,
		})
	}
	if len(devices) == 0 {
		return devices, nil
	}

	if defID, ok := detectDefaultInputDeviceID(); ok {
		for i := range devices {
			if devices[i].ID == defID {
				devices[i].IsDefault = true
				return devices, nil
			}
		}
	}
	// 无法通过 WAVE_MAPPER 查询系统默认设备时，至少把第一个可用设备标为默认。
	devices[0].IsDefault = true
	return devices, nil
}

func detectDefaultInputDeviceID() (uint32, bool) {
	wf := WaveFormatEx{
		wFormatTag:     WAVE_FORMAT_PCM,
		nChannels:      1,
		nSamplesPerSec: 16000,
		nBlockAlign:    2,
		wBitsPerSample: 16,
	}
	wf.nAvgBytesPerSec = wf.nSamplesPerSec * uint32(wf.nBlockAlign)

	var h uintptr
	ret, _, _ := procWaveInOpen.Call(
		uintptr(unsafe.Pointer(&h)),
		WAVE_MAPPER,
		uintptr(unsafe.Pointer(&wf)),
		0,
		0,
		0, // CALLBACK_NULL
	)
	if ret != MMSYSERR_NOERROR || h == 0 {
		return 0, false
	}
	defer procWaveInClose.Call(h)

	var id uint32
	ret, _, _ = procWaveInGetID.Call(h, uintptr(unsafe.Pointer(&id)))
	if ret != MMSYSERR_NOERROR {
		return 0, false
	}
	return id, true
}
