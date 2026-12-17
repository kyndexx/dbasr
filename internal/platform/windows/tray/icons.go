//go:build windows

package tray

import (
	_ "embed"
	"encoding/binary"
	"unsafe"
)

// 多尺寸 ICO（16/20/24/32/48/256，32bpp DIB），直接内嵌进可执行文件，
// 运行时不释放到磁盘。
//
//go:embed tray_idle.ico
var trayIdleICO []byte

//go:embed tray_recording.ico
var trayRecordingICO []byte

// createIconFromICO 从内存中的 ICO 数据里挑选与 desired 最接近的尺寸，
// 用 CreateIconFromResourceExW 直接创建 HICON（不落盘、不依赖资源编译）。
func createIconFromICO(ico []byte, desired int) uintptr {
	if len(ico) < 6 {
		return 0
	}
	if binary.LittleEndian.Uint16(ico[0:2]) != 0 || binary.LittleEndian.Uint16(ico[2:4]) != 1 {
		return 0
	}
	count := int(binary.LittleEndian.Uint16(ico[4:6]))
	if count <= 0 || 6+count*16 > len(ico) {
		return 0
	}

	bestIdx := -1
	bestDiff := 0
	bestSize := 0
	bestOff := 0
	bestLen := 0
	for i := 0; i < count; i++ {
		off := 6 + i*16
		w := int(ico[off])
		if w == 0 {
			w = 256
		}
		h := int(ico[off+1])
		if h == 0 {
			h = 256
		}
		if w <= 0 || w != h {
			continue
		}
		size := int(binary.LittleEndian.Uint32(ico[off+8 : off+12]))
		imgOff := int(binary.LittleEndian.Uint32(ico[off+12 : off+16]))
		if size <= 0 || imgOff < 0 || imgOff+size > len(ico) {
			continue
		}
		diff := w - desired
		if diff < 0 {
			diff = -diff
		}
		// 距离相同时优先较大尺寸（向下缩放比放大更清晰）。
		if bestIdx < 0 || diff < bestDiff || (diff == bestDiff && w > bestSize) {
			bestIdx = i
			bestDiff = diff
			bestSize = w
			bestOff = imgOff
			bestLen = size
		}
	}
	if bestIdx < 0 || bestLen <= 0 {
		return 0
	}

	img := ico[bestOff : bestOff+bestLen]
	h, _, _ := procCreateIconFromResourceEx.Call(
		uintptr(unsafe.Pointer(&img[0])),
		uintptr(len(img)),
		1,          // fIcon = TRUE
		0x00030000, // dwVer
		uintptr(bestSize),
		uintptr(bestSize),
		0, // LR_DEFAULTCOLOR
	)
	return h
}
