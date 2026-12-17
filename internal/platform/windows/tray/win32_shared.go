//go:build windows

package tray

import (
	"unicode/utf16"
	"unsafe"
)

// tray.go 已有的 user32/gdi32/kernel32 句柄之外，设置/麦克风/字幕对话框共用的 Win32 过程。
var (
	procUnregisterHotKey         = user32.NewProc("UnregisterHotKey")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procAttachThreadInput        = user32.NewProc("AttachThreadInput")
	procGetKeyState              = user32.NewProc("GetKeyState")
	procSetFocus                 = user32.NewProc("SetFocus")
	procScreenToClient           = user32.NewProc("ScreenToClient")
	procRoundRect                = gdi32.NewProc("RoundRect")
	procCreatePen                = gdi32.NewProc("CreatePen")
	procGetCurrentThreadId       = kernel32.NewProc("GetCurrentThreadId")
)

const (
	CS_VREDRAW = 0x0001
	CS_HREDRAW = 0x0002

	WM_CLOSE      = 0x0010
	WM_KEYDOWN    = 0x0100
	WM_CHAR       = 0x0102
	WM_SYSKEYDOWN = 0x0104
	WM_SYSCHAR    = 0x0106
	WM_MOUSEWHEEL = 0x020A

	HTCAPTION = 2
	IDC_ARROW = 32512

	MB_ICONINFORMATION = 0x00000040
	MB_SETFOREGROUND   = 0x00010000

	ERROR_CLASS_ALREADY_EXISTS = 1410

	VK_BACK     = 0x08
	VK_TAB      = 0x09
	VK_RETURN   = 0x0D
	VK_ESCAPE   = 0x1B
	VK_PRIOR    = 0x21
	VK_NEXT     = 0x22
	VK_END      = 0x23
	VK_HOME     = 0x24
	VK_LEFT     = 0x25
	VK_UP       = 0x26
	VK_RIGHT    = 0x27
	VK_DOWN     = 0x28
	VK_DELETE   = 0x2E
	VK_SPACE    = 0x20
	VK_LSHIFT   = 0xA0
	VK_RSHIFT   = 0xA1
	VK_LCONTROL = 0xA2
	VK_RCONTROL = 0xA3
	VK_LMENU    = 0xA4
	VK_RMENU    = 0xA5

	PS_SOLID          = 0
	GB2312_CHARSET    = 134
	CLEARTYPE_QUALITY = 5
)

// trackMouseEventData 对应 Win32 TRACKMOUSEEVENT。
type trackMouseEventData struct {
	CbSize      uint32
	DwFlags     uint32
	HwndTrack   uintptr
	DwHoverTime uint32
}

func normalizeDPI(dpi int) int {
	if dpi < 96 {
		return 96
	}
	return dpi
}

func scaleDPI(dpi int, v int32) int32 {
	return scaleAtDPI(normalizeDPI(dpi), v)
}

func scaleAtDPI(dpi int, v int32) int32 {
	return int32(float64(v)*float64(dpi)/96.0 + 0.5)
}

func scaleUnit(unit float64, v int32) int32 {
	if unit <= 0 {
		unit = 1
	}
	return int32(float64(v)*unit + 0.5)
}

func rectContains(r RECT, x, y int32) bool {
	return x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom
}

func pointFromLParam(lParam uintptr) (int32, int32) {
	x := int32(int16(uint16(lParam & 0xffff)))
	y := int32(int16(uint16((lParam >> 16) & 0xffff)))
	return x, y
}

func fillRectBrush(hdc uintptr, r RECT, brush uintptr) {
	if hdc == 0 || brush == 0 || r.Right <= r.Left || r.Bottom <= r.Top {
		return
	}
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), brush)
}

func fillEllipseBrush(hdc uintptr, cx, cy, dx, dy int32, brush, nullPen uintptr) {
	if hdc == 0 || brush == 0 || dx <= 0 || dy <= 0 {
		return
	}
	r := RECT{Left: cx - dx/2, Top: cy - dy/2, Right: cx - dx/2 + dx, Bottom: cy - dy/2 + dy}
	oldBrush, _, _ := procSelectObject.Call(hdc, brush)
	var oldPen uintptr
	if nullPen != 0 {
		oldPen, _, _ = procSelectObject.Call(hdc, nullPen)
	}
	procEllipse.Call(hdc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom))
	if oldBrush != 0 {
		procSelectObject.Call(hdc, oldBrush)
	}
	if oldPen != 0 {
		procSelectObject.Call(hdc, oldPen)
	}
}

func roundRectGDI(hdc uintptr, r RECT, radius int32, brush, pen uintptr) {
	if hdc == 0 || r.Right <= r.Left || r.Bottom <= r.Top || brush == 0 {
		return
	}
	oldBrush, _, _ := procSelectObject.Call(hdc, brush)
	var oldPen uintptr
	if pen != 0 {
		oldPen, _, _ = procSelectObject.Call(hdc, pen)
	}
	d := uintptr(radius * 2)
	procRoundRect.Call(
		hdc,
		uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom),
		d, d,
	)
	if oldBrush != 0 {
		procSelectObject.Call(hdc, oldBrush)
	}
	if oldPen != 0 {
		procSelectObject.Call(hdc, oldPen)
	}
}

func drawTextUnits(hdc uintptr, text string, r RECT, flags uintptr) RECT {
	if hdc == 0 || text == "" {
		return r
	}
	u := utf16.Encode([]rune(text))
	if len(u) == 0 {
		return r
	}
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), uintptr(unsafe.Pointer(&r)), flags)
	return r
}

func drawTextGDI(hdc, font, color uintptr, text string, r RECT, flags uintptr) {
	if hdc == 0 || font == 0 || text == "" || r.Right <= r.Left {
		return
	}
	old, _, _ := procSelectObject.Call(hdc, font)
	procSetTextColor.Call(hdc, color)
	drawTextUnits(hdc, text, r, flags)
	if old != 0 {
		procSelectObject.Call(hdc, old)
	}
}

// workAreaAtCursor 返回光标所在显示器工作区；失败时回退主屏尺寸。
func workAreaAtCursor() RECT {
	var work RECT
	var mon uintptr
	var pt POINT
	if ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok != 0 {
		packed := uintptr(uint32(pt.X)) | uintptr(uint32(pt.Y))<<32
		mon, _, _ = procMonitorFromPoint.Call(packed, MONITOR_DEFAULTTONEAREST)
	}
	if mon == 0 {
		mon, _, _ = procMonitorFromWindow.Call(0, MONITOR_DEFAULTTOPRIMARY)
	}
	if mon != 0 {
		var mi MONITORINFO
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		if ok, _, _ := procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
			work = mi.RcWork
		}
	}
	if work.Right <= work.Left || work.Bottom <= work.Top {
		sw := getSystemMetrics(0)
		sh := getSystemMetrics(1)
		work = RECT{Left: 0, Top: 0, Right: int32(sw), Bottom: int32(sh)}
	}
	return work
}

// activateDialogWindow 将模态对话框显示并尽量切到前台，不保留永久 topmost。
func activateDialogWindow(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	procShowWindow.Call(hwnd, SW_SHOW)

	curThread, _, _ := procGetCurrentThreadId.Call()
	fg, _, _ := procGetForegroundWindow.Call()
	fgThread := uintptr(0)
	if fg != 0 {
		fgThread, _, _ = procGetWindowThreadProcessId.Call(fg, 0)
	}
	attached := false
	if fgThread != 0 && fgThread != curThread {
		if ok, _, _ := procAttachThreadInput.Call(curThread, fgThread, 1); ok != 0 {
			attached = true
		}
	}
	procSetForegroundWindow.Call(hwnd)
	procSetFocus.Call(hwnd)
	if attached {
		procAttachThreadInput.Call(curThread, fgThread, 0)
	}

	// If the shell still refuses foreground activation, at least surface the
	// dialog above normal windows without leaving it permanently topmost.
	if now, _, _ := procGetForegroundWindow.Call(); now != hwnd {
		procSetWindowPos.Call(hwnd, ^uintptr(0), 0, 0, 0, 0,
			uintptr(SWP_NOMOVE|SWP_NOSIZE))
		procSetWindowPos.Call(hwnd, ^uintptr(1), 0, 0, 0, 0,
			uintptr(SWP_NOMOVE|SWP_NOSIZE|SWP_NOACTIVATE))
	}
}

// applyRoundedWindowShape 优先使用 DWM 圆角，旧系统回退为圆角窗口区域。
func applyRoundedWindowShape(hwnd uintptr, w, h int32, dpi int) {
	if hwnd == 0 {
		return
	}
	if procDwmSetWindowAttribute.Find() == nil {
		var pref int32 = DWMWCP_ROUND
		if hr, _, _ := procDwmSetWindowAttribute.Call(
			hwnd,
			DWMWA_WINDOW_CORNER_PREFERENCE,
			uintptr(unsafe.Pointer(&pref)),
			4,
		); int32(hr) == 0 {
			return
		}
	}
	diam := scaleDPI(dpi, 14) * 2
	if diam < 4 {
		diam = 4
	}
	rgn, _, _ := procCreateRoundRectRgn.Call(
		0, 0,
		uintptr(w+1), uintptr(h+1),
		uintptr(diam), uintptr(diam),
	)
	if rgn != 0 {
		if r, _, _ := procSetWindowRgn.Call(hwnd, rgn, 1); r == 0 {
			procDeleteObject.Call(rgn)
		}
	}
}
