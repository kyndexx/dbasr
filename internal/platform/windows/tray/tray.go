//go:build windows

package tray

import (
	"errors"
	"fmt"
	"log"
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"online_asr_go/internal/core/config"
	"online_asr_go/internal/core/delivery"
	"online_asr_go/internal/platform/windows/store"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	dwmapi   = syscall.NewLazyDLL("dwmapi.dll")

	procCreateWindowExW          = user32.NewProc("CreateWindowExW")
	procDefWindowProcW           = user32.NewProc("DefWindowProcW")
	procDestroyWindow            = user32.NewProc("DestroyWindow")
	procRegisterClassExW         = user32.NewProc("RegisterClassExW")
	procGetMessageW              = user32.NewProc("GetMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessageW         = user32.NewProc("DispatchMessageW")
	procPostQuitMessage          = user32.NewProc("PostQuitMessage")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procRegisterHotKey           = user32.NewProc("RegisterHotKey")
	procSetWindowPos             = user32.NewProc("SetWindowPos")
	procShowWindow               = user32.NewProc("ShowWindow")
	procBeginPaint               = user32.NewProc("BeginPaint")
	procEndPaint                 = user32.NewProc("EndPaint")
	procFillRect                 = user32.NewProc("FillRect")
	procDrawTextW                = user32.NewProc("DrawTextW")
	procGetClientRect            = user32.NewProc("GetClientRect")
	procInvalidateRect           = user32.NewProc("InvalidateRect")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procGetCursorPos             = user32.NewProc("GetCursorPos")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	procGetForegroundWindow      = user32.NewProc("GetForegroundWindow")
	procSendInput                = user32.NewProc("SendInput")
	procKeybd_event              = user32.NewProc("keybd_event")
	procGetAsyncKeyState         = user32.NewProc("GetAsyncKeyState")
	procMapVirtualKeyW           = user32.NewProc("MapVirtualKeyW")
	procCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	procAppendMenuW              = user32.NewProc("AppendMenuW")
	procTrackPopupMenu           = user32.NewProc("TrackPopupMenu")
	procDestroyMenu              = user32.NewProc("DestroyMenu")
	procMessageBoxW              = user32.NewProc("MessageBoxW")
	procMonitorFromWindow        = user32.NewProc("MonitorFromWindow")
	procMonitorFromPoint         = user32.NewProc("MonitorFromPoint")
	procGetMonitorInfoW          = user32.NewProc("GetMonitorInfoW")
	procGetWindowLongW           = user32.NewProc("GetWindowLongW")
	procSetWindowLongW           = user32.NewProc("SetWindowLongW")
	procSetCapture               = user32.NewProc("SetCapture")
	procReleaseCapture           = user32.NewProc("ReleaseCapture")
	procLoadCursorW              = user32.NewProc("LoadCursorW")
	procSetCursor                = user32.NewProc("SetCursor")
	procTrackMouseEvent          = user32.NewProc("TrackMouseEvent")
	procGetDpiForWindow          = user32.NewProc("GetDpiForWindow")
	procGetDpiForSystem          = user32.NewProc("GetDpiForSystem")
	procSetProcessDpiContext     = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware       = user32.NewProc("SetProcessDPIAware")
	procGetDC                    = user32.NewProc("GetDC")
	procReleaseDC                = user32.NewProc("ReleaseDC")
	procSetLayeredWindowAttr     = user32.NewProc("SetLayeredWindowAttributes")
	procUpdateLayeredWindow      = user32.NewProc("UpdateLayeredWindow")
	procSetTimer                 = user32.NewProc("SetTimer")
	procKillTimer                = user32.NewProc("KillTimer")
	procSetWindowRgn             = user32.NewProc("SetWindowRgn")
	procCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon              = user32.NewProc("DestroyIcon")

	procDwmSetWindowAttribute = dwmapi.NewProc("DwmSetWindowAttribute")

	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
	procCreateMutexW     = kernel32.NewProc("CreateMutexW")
	procCloseHandle      = kernel32.NewProc("CloseHandle")

	// Clipboard
	procOpenClipboard        = user32.NewProc("OpenClipboard")
	procCloseClipboard       = user32.NewProc("CloseClipboard")
	procEmptyClipboard       = user32.NewProc("EmptyClipboard")
	procSetClipboardData     = user32.NewProc("SetClipboardData")
	procGetClipboardData     = user32.NewProc("GetClipboardData")
	procEnumClipboardFormats = user32.NewProc("EnumClipboardFormats")
	procGetClipboardSeq      = user32.NewProc("GetClipboardSequenceNumber")
	procGlobalAlloc          = kernel32.NewProc("GlobalAlloc")
	procGlobalLock           = kernel32.NewProc("GlobalLock")
	procGlobalUnlock         = kernel32.NewProc("GlobalUnlock")
	procGlobalFree           = kernel32.NewProc("GlobalFree")
	procGlobalSize           = kernel32.NewProc("GlobalSize")

	// GDI
	procCreateSolidBrush    = gdi32.NewProc("CreateSolidBrush")
	procDeleteObject        = gdi32.NewProc("DeleteObject")
	procSetBkMode           = gdi32.NewProc("SetBkMode")
	procSetTextColor        = gdi32.NewProc("SetTextColor")
	procCreateFontW         = gdi32.NewProc("CreateFontW")
	procSelectObject        = gdi32.NewProc("SelectObject")
	procCreateCompatibleDC  = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBmp = gdi32.NewProc("CreateCompatibleBitmap")
	procCreateDIBSection    = gdi32.NewProc("CreateDIBSection")
	procBitBlt              = gdi32.NewProc("BitBlt")
	procDeleteDC            = gdi32.NewProc("DeleteDC")
	procGetDeviceCaps       = gdi32.NewProc("GetDeviceCaps")
	procGetStockObject      = gdi32.NewProc("GetStockObject")
	procEllipse             = gdi32.NewProc("Ellipse")
	procCreateRoundRectRgn  = gdi32.NewProc("CreateRoundRectRgn")
	procSaveDC              = gdi32.NewProc("SaveDC")
	procRestoreDC           = gdi32.NewProc("RestoreDC")
	procIntersectClipRect   = gdi32.NewProc("IntersectClipRect")

	procShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
)

const (
	WS_POPUP          = 0x80000000
	WS_EX_TOOLWINDOW  = 0x00000080
	WS_EX_TOPMOST     = 0x00000008
	WS_EX_NOACTIVATE  = 0x08000000
	WS_EX_LAYERED     = 0x00080000
	WS_EX_TRANSPARENT = 0x00000020

	WM_DESTROY        = 0x0002
	WM_PAINT          = 0x000F
	WM_CONTEXTMENU    = 0x007B
	WM_SETCURSOR      = 0x0020
	WM_CANCELMODE     = 0x001F
	WM_HOTKEY         = 0x0312
	WM_USER           = 0x0400
	WM_UPDATE_OVERLAY = WM_USER + 103
	WM_TRAYICON       = WM_USER + 104
	WM_TRAY_UPDATE    = WM_USER + 105
	WM_TOAST_UPDATE   = WM_USER + 106
	WM_TOAST_DISMISS  = WM_USER + 107
	WM_BALL_UPDATE    = WM_USER + 108

	WM_ERASEBKGND     = 0x0014
	WM_DISPLAYCHANGE  = 0x007E
	WM_NCHITTEST      = 0x0084
	WM_TIMER          = 0x0113
	WM_DPICHANGED     = 0x02E0
	WM_LBUTTONDBLCLK  = 0x0203
	WM_RBUTTONUP      = 0x0205
	WM_MOUSEMOVE      = 0x0200
	WM_LBUTTONDOWN    = 0x0201
	WM_LBUTTONUP      = 0x0202
	WM_MOUSELEAVE     = 0x02A3
	WM_CAPTURECHANGED = 0x0215
	WM_MOUSEACTIVATE  = 0x0021

	hotkeyIDDictation = 1
	hotkeyIDSubtitle  = 2

	MOD_ALT = 1

	TRANSPARENT     = 1
	DT_CENTER       = 0x00000001
	DT_RIGHT        = 0x00000002
	DT_VCENTER      = 0x00000004
	DT_LEFT         = 0x00000000
	DT_SINGLELINE   = 0x00000020
	DT_WORDBREAK    = 0x00000010
	DT_CALCRECT     = 0x00000400
	DT_END_ELLIPSIS = 0x00008000
	DT_NOPREFIX     = 0x00000800

	SW_HIDE           = 0
	SW_SHOWNOACTIVATE = 4
	SW_SHOW           = 5
	SWP_NOSIZE        = 0x0001
	SWP_NOMOVE        = 0x0002
	SWP_NOZORDER      = 0x0004
	SWP_NOACTIVATE    = 0x0010
	SWP_SHOWWINDOW    = 0x0040
	HWND_TOPMOST      = ^uintptr(0)

	TME_LEAVE = 0x0002

	INPUT_KEYBOARD    = 1
	KEYEVENTF_KEYUP   = 2
	KEYEVENTF_UNICODE = 4

	CF_UNICODETEXT = 13
	GMEM_MOVEABLE  = 0x0002
	GMEM_ZEROINIT  = 0x0040

	VK_CONTROL = 0x11
	VK_MENU    = 0x12
	VK_SHIFT   = 0x10
	VK_LWIN    = 0x5B
	VK_RWIN    = 0x5C
	VK_V       = 0x56

	HTTRANSPARENT = -1
	HTCLIENT      = 1
	MA_NOACTIVATE = 3
	IDC_SIZEALL   = 32644
	IDC_HAND      = 32649

	NIM_ADD     = 0
	NIM_MODIFY  = 1
	NIM_DELETE  = 2
	NIF_MESSAGE = 0x00000001
	NIF_ICON    = 0x00000002
	NIF_TIP     = 0x00000004
	SM_CXSMICON = 49
	NULL_PEN    = 8

	timerIDAnim = 1
	animTimerMs = 33

	ULW_ALPHA                       = 0x00000002
	AC_SRC_OVER                     = 0x00
	AC_SRC_ALPHA                    = 0x01
	DIB_RGB_COLORS                  = 0
	BI_RGB                          = 0
	WCA_ACCENT_POLICY               = 19
	ACCENT_ENABLE_ACRYLICBLURBEHIND = 4

	DWMWA_WINDOW_CORNER_PREFERENCE = 33
	DWMWCP_ROUND                   = 2

	MF_STRING       = 0x00000000
	MF_SEPARATOR    = 0x00000800
	TPM_RIGHTBUTTON = 0x0002
	TPM_RETURNCMD   = 0x0100

	MB_OK          = 0x00000000
	MB_ICONERROR   = 0x00000010
	MB_ICONWARNING = 0x00000030

	SRCCOPY                  = 0x00CC0020
	MONITOR_DEFAULTTOPRIMARY = 1
	MONITOR_DEFAULTTONEAREST = 2
	ERROR_ALREADY_EXISTS     = 183
)

// OverlayLevel 控制悬浮窗状态栏的颜色/语气。
type OverlayLevel int

const (
	OverlayPreparing OverlayLevel = iota
	OverlayRecording
	OverlayWorking
	OverlaySuccess
	OverlayWarning
	OverlayError
)

type POINT struct{ X, Y int32 }

type MSG struct {
	HWND    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      POINT
}

type WNDCLASSEX struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type RECT struct {
	Left, Top, Right, Bottom int32
}

type PAINTSTRUCT struct {
	HDC         uintptr
	FErase      int32
	RcPaint     RECT
	FRestore    int32
	FIncUpdate  int32
	RGBReserved [32]byte
}

type MONITORINFO struct {
	CbSize    uint32
	RcMonitor RECT
	RcWork    RECT
	DwFlags   uint32
}

type NOTIFYICONDATA struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

type KEYBDINPUT struct {
	WVk         uint16
	WScan       uint16
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

type INPUT_UNION struct {
	Ki KEYBDINPUT
	_  [8]byte
}

type INPUT struct {
	Type uint32
	_    [4]byte
	U    INPUT_UNION
}

type OverlayState struct {
	Status     string
	Text       string
	Level      OverlayLevel
	Anchor     uintptr
	Visible    bool
	Subtitle   bool
	Finishable bool
}

type App struct {
	instance uintptr
	hwnd     uintptr
	overHwnd uintptr
	hotkeyID int
	dpi      int

	mu               sync.Mutex
	recording        bool
	overlay          OverlayState
	overlayPosted    bool
	lastResult       string
	subtitleCfg      config.SubtitleConfig
	subtitleActive   bool
	subtitleHidden   bool
	subtitleFullText string
	subStatus        string
	subText          string
	subLevel         OverlayLevel

	audioLevel atomic.Uint64 // math.Float64bits(level)，供任意线程写入

	onStart          func(target uintptr)
	onStop           func()
	onTextUpdate     func(string)
	onSubtitleToggle func()

	// 仅 UI 线程访问：悬浮窗位置
	overAnchor   uintptr
	overX        int32
	overY        int32
	overW        int32
	overH        int32
	overSubtitle bool
	overBtnHwnd  uintptr
	finishBtn    finishButtonState

	// Toast 通知窗口：toastHwnd/toast 仅 UI 线程访问；pending 队列由 toastMu 保护。
	toastHwnd  uintptr
	toast      toastRuntime
	toastMu    sync.Mutex
	toastQ     toastQueue
	toastReady bool

	// 常驻悬浮球：ballCfg 由 mu 保护；ballHwnd/ball 运行时仅 UI 线程访问。
	ballCfg  config.FloatingBallConfig
	ballHwnd uintptr
	ball     floatingBallRuntime

	// 仅 UI 线程访问：字幕窗拖动与快捷键状态
	dragActive               bool
	dragStartCursor          POINT
	dragStartX               int32
	dragStartY               int32
	subtitleHotkeyRegistered bool

	// 字体与绘制资源（仅 UI 线程访问）
	hwndFont       uintptr
	hwndSubFont    uintptr
	subFontSize    int
	hwndHintFont   uintptr
	hwndStatusFont uintptr
	hwndTimeFont   uintptr
	hwndBtnFont    uintptr
	measureDC      uintptr
	layerDC        uintptr
	layerBmp       uintptr
	layerOldBmp    uintptr
	layerBits      unsafe.Pointer
	layerDCW       int32
	layerDCH       int32
	layerPix       []byte
	updateWarned   bool

	// 布局与文字测量缓存（仅 UI 线程访问）
	layoutCache      overlayLayout
	layoutCacheValid bool
	mainMaskText     string
	mainMaskW        int32
	mainMaskDpi      int
	mainMaskSub      bool
	mainMask         *textMask
	mainShadow       *textMask
	smallMasks       map[string]*cachedMask

	// 悬浮窗动画/滚动/计时状态（仅 UI 线程访问）
	overVisible        bool
	overLevel          OverlayLevel
	animTimerOn        bool
	lastAnimTick       time.Time
	animPhase          float64
	levelSmooth        float64
	barLevels          [5]float64
	scrollText         string
	scrollTextW        int32
	scrollViewH        int32
	scrollTextDpi      int
	scrollContentH     int32
	scrollMetricsValid bool
	scrollCur          float64
	scrollTarget       float64
	cardHCur           float64
	cardHTarget        float64
	recTiming          bool
	recStart           time.Time
	recEnd             time.Time
	lastDurationSec    int

	// 托盘图标（仅 UI 线程访问）
	trayAdded bool
	iconIdle  uintptr
	iconRec   uintptr
}

var (
	hotkeyCfg struct {
		Key     string
		Mod     uintptr
		Vk      uintptr
		enabled bool
	}
	singleMutex uintptr
)

func NewApp() *App {
	return &App{
		hotkeyID:    hotkeyIDDictation,
		dpi:         96,
		subtitleCfg: config.DefaultSubtitleConfig(),
		ballCfg:     config.DefaultFloatingBallConfig(),
	}
}
func (a *App) OnStart(fn func(target uintptr)) {
	a.mu.Lock()
	a.onStart = fn
	a.mu.Unlock()
}
func (a *App) OnStop(fn func()) {
	a.mu.Lock()
	a.onStop = fn
	a.mu.Unlock()
}
func (a *App) OnTextUpdate(fn func(string)) {
	a.mu.Lock()
	a.onTextUpdate = fn
	a.mu.Unlock()
}

func init() {
	hotkeyCfg.Key = "Alt+H"
	hotkeyCfg.Mod = MOD_ALT
	hotkeyCfg.Vk = 0x48
	hotkeyCfg.enabled = true
}

// ---- Helpers ----

func utf16Ptr(s string) *uint16 {
	return syscall.StringToUTF16Ptr(s)
}

func utf16Encode(s string) []uint16 {
	return syscall.StringToUTF16(s)
}

func utf16Units(s string) []uint16 {
	return utf16.Encode([]rune(s))
}

func copyUTF16Z(dst []uint16, s string) {
	for i := range dst {
		dst[i] = 0
	}
	u := utf16Units(s)
	if len(u) >= len(dst) {
		u = u[:len(dst)-1]
	}
	copy(dst, u)
}

func getSystemMetrics(idx int) int {
	r, _, _ := procGetSystemMetrics.Call(uintptr(idx))
	return int(r)
}

// EnsureSingleInstance 返回 false 表示已有实例在运行。
func EnsureSingleInstance(name string) bool {
	p := utf16Ptr(name)
	h, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(p)))
	if h == 0 {
		return true
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == ERROR_ALREADY_EXISTS {
		procCloseHandle.Call(h)
		return false
	}
	singleMutex = h
	return true
}

func ShowMessage(title, text string, isError bool) {
	flags := uintptr(MB_OK | MB_ICONWARNING)
	if isError {
		flags = MB_OK | MB_ICONERROR
	}
	t := utf16Ptr(text)
	cap := utf16Ptr(title)
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(cap)), flags)
}

// ---- Hotkey config ----

func ParseHotkey(s string) (mod uintptr, vk uintptr, name string, err error) {
	parts := strings.Split(s, "+")
	if len(parts) < 2 {
		return 0, 0, "", fmt.Errorf("invalid hotkey, expected Mod+Key (e.g. Alt+H)")
	}
	key := strings.ToUpper(strings.TrimSpace(parts[len(parts)-1]))
	for _, p := range parts[:len(parts)-1] {
		switch strings.ToUpper(strings.TrimSpace(p)) {
		case "ALT":
			mod |= MOD_ALT
		case "CTRL", "CONTROL":
			mod |= 2
		case "SHIFT":
			mod |= 4
		case "WIN", "META":
			mod |= 8
		default:
			return 0, 0, "", fmt.Errorf("unknown modifier: %s", p)
		}
	}
	if len(key) == 1 && key >= "A" && key <= "Z" {
		vk = uintptr(key[0])
	} else if len(key) == 1 && key >= "0" && key <= "9" {
		vk = uintptr(key[0])
	} else {
		switch key {
		case "F1":
			vk = 0x70
		case "F2":
			vk = 0x71
		case "F3":
			vk = 0x72
		case "F4":
			vk = 0x73
		case "F5":
			vk = 0x74
		case "F6":
			vk = 0x75
		case "F7":
			vk = 0x76
		case "F8":
			vk = 0x77
		case "F9":
			vk = 0x78
		case "F10":
			vk = 0x79
		case "F11":
			vk = 0x7A
		case "F12":
			vk = 0x7B
		case "SPACE":
			vk = 0x20
		case "ENTER":
			vk = 0x0D
		case "TAB":
			vk = 0x09
		case "ESC", "ESCAPE":
			vk = 0x1B
		case "BACK":
			vk = 0x08
		case "DEL", "DELETE":
			vk = 0x2E
		case "HOME":
			vk = 0x24
		case "END":
			vk = 0x23
		case "PGUP":
			vk = 0x21
		case "PGDN":
			vk = 0x22
		case "LEFT":
			vk = 0x25
		case "RIGHT":
			vk = 0x27
		case "UP":
			vk = 0x26
		case "DOWN":
			vk = 0x28
		default:
			return 0, 0, "", fmt.Errorf("unknown key: %s", key)
		}
	}
	name = s
	return
}

func LoadHotkeyConfig() {
	// 默认值
	hotkeyCfg.Key = "Alt+H"
	hotkeyCfg.Mod = MOD_ALT
	hotkeyCfg.Vk = 0x48
	hotkeyCfg.enabled = true

	value, ok, err := store.LoadHotkey()
	if err != nil {
		log.Printf("[CONFIG] load hotkey failed: %v (using default Alt+H)", err)
	}
	if !ok || strings.TrimSpace(value) == "" {
		log.Printf("[CONFIG] Hotkey: Alt+H (default)")
		return
	}
	mod, vk, name, err := ParseHotkey(value)
	if err != nil {
		log.Printf("[CONFIG] bad hotkey %q: %v (using default Alt+H)", value, err)
		return
	}
	hotkeyCfg.Key = name
	hotkeyCfg.Mod = mod
	hotkeyCfg.Vk = vk
	hotkeyCfg.enabled = true
	log.Printf("[CONFIG] Hotkey: %s", name)
}

// ---- UI ----

func enableDPIAwareness() {
	if err := procSetProcessDpiContext.Find(); err == nil {
		// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
		procSetProcessDpiContext.Call(^uintptr(3))
		return
	}
	if err := procSetProcessDPIAware.Find(); err == nil {
		procSetProcessDPIAware.Call()
	}
}

func systemDPI() int {
	if err := procGetDpiForSystem.Find(); err == nil {
		if dpi, _, _ := procGetDpiForSystem.Call(); dpi >= 96 {
			return int(dpi)
		}
	}
	hdc, _, _ := procGetDC.Call(0)
	if hdc != 0 {
		dpi, _, _ := procGetDeviceCaps.Call(hdc, 88) // LOGPIXELSX
		procReleaseDC.Call(0, hdc)
		if dpi >= 96 {
			return int(dpi)
		}
	}
	return 96
}

func (a *App) scale(v int32) int32 {
	if a.dpi <= 0 {
		return v
	}
	return int32(float64(v)*float64(a.dpi)/96.0 + 0.5)
}

func rgb(r, g, b byte) uintptr {
	return uintptr(r) | uintptr(g)<<8 | uintptr(b)<<16
}

func (a *App) Run() error {
	// Win32 窗口与消息队列绑定到创建它的 OS 线程，锁定防止 Go 调度器迁移导致消息循环卡死。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	enableDPIAwareness()
	a.dpi = systemDPI()

	instance, _, _ := procGetModuleHandleW.Call(0)
	a.instance = instance

	clsName := utf16Ptr("DoubaoIMEMsgWindow")
	wc := WNDCLASSEX{
		Size:       uint32(unsafe.Sizeof(WNDCLASSEX{})),
		WndProc:    syscall.NewCallback(a.wndProc),
		Instance:   instance,
		Background: 6,
		ClassName:  clsName,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	ovCls := utf16Ptr("DoubaoIMEOverlay")
	wc2 := wc
	wc2.ClassName = ovCls
	wc2.WndProc = syscall.NewCallback(a.overlayWndProc)
	wc2.Background = 0
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc2)))

	btnCls := utf16Ptr(overlayFinishButtonClass)
	wc3 := wc2
	wc3.ClassName = btnCls
	wc3.WndProc = syscall.NewCallback(a.overlayFinishButtonWndProc)
	wc3.Cursor = 0
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc3)))

	toastCls := utf16Ptr(toastWindowClass)
	wc4 := wc2
	wc4.ClassName = toastCls
	wc4.WndProc = syscall.NewCallback(a.toastWndProc)
	wc4.Cursor = 0
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc4)))

	ballCls := utf16Ptr(floatingBallWindowClass)
	wc5 := wc2
	wc5.ClassName = ballCls
	wc5.WndProc = syscall.NewCallback(a.floatingBallWndProc)
	wc5.Cursor = 0
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc5)))

	hwnd, _, _ := procCreateWindowExW.Call(0,
		uintptr(unsafe.Pointer(clsName)), 0, 0,
		0, 0, 0, 0, 0, 0, instance, 0)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowEx failed")
	}
	a.hwnd = hwnd

	// 读取字幕与悬浮球配置（仅内存；缺失/非法回退默认），预创建隐藏悬浮窗
	a.loadSubtitleConfig()
	a.loadFloatingBallConfig()

	// 预创建隐藏悬浮窗、完成按钮、Toast 与悬浮球窗口，首次热键零延迟显示
	a.ensureOverlayWindow()
	a.ensureOverlayFinishButtonWindow()
	a.ensureToastWindow()
	a.ensureFloatingBallWindow()
	a.syncFloatingBallUI()

	LoadHotkeyConfig()
	a.registerHotkeyWithFallback(hwnd)
	a.registerSubtitleHotkeyWithFallback(hwnd)
	if a.addTrayIcon() && a.ToastAvailable() {
		a.ShowStartupToast()
	}

	var msg MSG
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		switch int(ret) {
		case -1:
			log.Printf("[LOOP] GetMessage error, continuing...")
			continue
		case 0:
			return nil
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[LOOP] Panic: %v", r)
				}
			}()
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}()
	}
}

func (a *App) registerHotkeyWithFallback(hwnd uintptr) {
	if hotkeyCfg.enabled {
		r1, _, _ := procRegisterHotKey.Call(hwnd, uintptr(a.hotkeyID), hotkeyCfg.Mod, hotkeyCfg.Vk)
		if r1 != 0 {
			log.Printf("[HOTKEY] %s ready", hotkeyCfg.Key)
			return
		}
		log.Printf("[WARN] Hotkey %s failed, trying defaults", hotkeyCfg.Key)
	}

	for _, hk := range []struct {
		mod, vk uintptr
		name    string
	}{
		{MOD_ALT, 0x48, "Alt+H"},
		{MOD_ALT | 4, 0x48, "Alt+Shift+H"},
		{2 | MOD_ALT, 0x48, "Ctrl+Alt+H"},
	} {
		r1, _, _ := procRegisterHotKey.Call(hwnd, uintptr(a.hotkeyID), hk.mod, hk.vk)
		if r1 != 0 {
			hotkeyCfg.Key = hk.name
			hotkeyCfg.Mod = hk.mod
			hotkeyCfg.Vk = hk.vk
			log.Printf("[HOTKEY] %s ready (fallback)", hk.name)
			return
		}
	}
	log.Printf("[ERROR] Could not register any hotkey!")
}

// stopRecordingLocked 只在调用方持有 a.mu 时调用。
// requireFinishable 为 true 时仅允许“完成”按钮在录音/可完成状态下停止。
func (a *App) stopRecordingLocked(requireFinishable bool) (onStop func(), postOverlay bool, ok bool) {
	if !a.recording {
		return nil, false, false
	}
	if requireFinishable && (!a.overlay.Finishable || a.overlay.Subtitle) {
		return nil, false, false
	}
	a.recording = false
	if a.overlay.Finishable {
		a.overlay.Finishable = false
		postOverlay = a.postOverlayUpdateLocked()
	}
	return a.onStop, postOverlay, true
}

// afterStopRequested 在停止标志已原子更新后执行 UI 侧收尾与回调。
func (a *App) afterStopRequested(onStop func(), postOverlay bool) {
	a.hideFinishButtonUI()
	if postOverlay && a.hwnd != 0 {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
	a.updateTrayIcon()
	a.syncFloatingBallUI()
	if onStop != nil {
		go onStop()
	}
}

// startDictationUI 是热键/托盘/悬浮球共用的启动入口（UI 线程调用）。
// 在启动任何 goroutine 之前同步抓取当前前台窗口作为输入目标，确保不抢焦点时投递回原窗口。
// checkSubtitle 为 true 时在字幕占用期间直接拒绝启动（悬浮球点击语义）。
func (a *App) startDictationUI(checkSubtitle bool) bool {
	a.mu.Lock()
	if a.recording {
		a.mu.Unlock()
		return false
	}
	if checkSubtitle && floatingBallSubtitleBlocked(floatingBallSnapshot{
		OverlayVisible:  a.overlay.Visible,
		OverlaySubtitle: a.overlay.Subtitle,
		SubtitleActive:  a.subtitleActive,
	}) {
		a.mu.Unlock()
		return false
	}
	target := GetForegroundWindow()
	a.recording = true
	onStart := a.onStart
	a.mu.Unlock()

	a.updateTrayIcon()
	a.syncFloatingBallUI()
	if onStart != nil {
		go onStart(target)
	}
	return true
}

func (a *App) handleToggle() {
	a.mu.Lock()
	if a.recording {
		onStop, postOverlay, _ := a.stopRecordingLocked(false)
		a.mu.Unlock()
		a.afterStopRequested(onStop, postOverlay)
		return
	}
	a.mu.Unlock()
	a.startDictationUI(false)
}

// finishFromButton 是听写悬浮窗“完成”按钮的 stop-only 入口，仅 UI 线程调用。
func (a *App) finishFromButton() bool {
	a.mu.Lock()
	onStop, postOverlay, ok := a.stopRecordingLocked(true)
	a.mu.Unlock()
	if !ok {
		return false
	}
	a.afterStopRequested(onStop, postOverlay)
	return true
}

func (a *App) wndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case WM_HOTKEY:
		if uint32(wParam) == hotkeyIDSubtitle {
			a.handleSubtitleToggle()
		} else {
			a.handleToggle()
		}
		return 0
	case WM_UPDATE_OVERLAY:
		a.handleOverlayUpdate()
		return 0
	case WM_TOAST_UPDATE:
		a.handleToastUpdate(uint64(wParam))
		return 0
	case WM_TOAST_DISMISS:
		a.handleToastDismiss(uint64(wParam))
		return 0
	case WM_BALL_UPDATE:
		a.syncFloatingBallUI()
		return 0
	case WM_TRAY_UPDATE:
		a.updateTrayIcon()
		a.syncFloatingBallUI()
		return 0
	case WM_TRAYICON:
		switch uint32(lParam) {
		case WM_RBUTTONUP, WM_CONTEXTMENU:
			a.showTrayMenu()
		case WM_LBUTTONDBLCLK:
			a.handleToggle()
		}
		return 0
	case WM_DESTROY:
		a.removeTrayIcon()
		a.cleanupToast()
		a.cleanupFloatingBallUI()
		a.cleanupUI()
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

// ---- Tray icon ----

func (a *App) trayNID() NOTIFYICONDATA {
	var nid NOTIFYICONDATA
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = a.hwnd
	nid.UID = 1
	return nid
}

func (a *App) currentRecording() bool {
	a.mu.Lock()
	rec := a.recording
	a.mu.Unlock()
	return rec
}

func (a *App) currentTrayStates() (recording, subtitle bool) {
	a.mu.Lock()
	recording = a.recording
	subtitle = a.subtitleActive
	a.mu.Unlock()
	return recording, subtitle
}

func (a *App) trayTip(recording bool) string {
	a.mu.Lock()
	subActive := a.subtitleActive
	subStatus := strings.TrimSpace(a.overlay.Status)
	cfg := a.subtitleCfg
	a.mu.Unlock()
	subKey := strings.TrimSpace(cfg.Hotkey)
	if subKey == "" {
		subKey = config.DefaultSubtitleHotkey
	}
	if subActive {
		state := "聆听中"
		if strings.Contains(subStatus, "重连") {
			state = "重连中"
		}
		if recording {
			return "豆包语音输入 - 录音中 / 实时字幕 · " + state + " (" + subKey + " 停止字幕)"
		}
		return "豆包语音输入 - 实时字幕 · " + state + " (" + subKey + " 停止)"
	}
	if recording {
		return "豆包语音输入 - 录音中 (" + hotkeyCfg.Key + " 停止)"
	}
	return "豆包语音输入 (" + hotkeyCfg.Key + " 听写 / " + subKey + " 字幕)"
}

func (a *App) addTrayIcon() bool {
	desired := getSystemMetrics(SM_CXSMICON)
	if desired <= 0 {
		desired = 16
	}
	a.iconIdle = createIconFromICO(trayIdleICO, desired)
	a.iconRec = createIconFromICO(trayRecordingICO, desired)
	if a.iconIdle == 0 || a.iconRec == 0 {
		log.Printf("[TRAY] create icons failed: idle=%d rec=%d (desired=%d)", a.iconIdle, a.iconRec, desired)
	}

	rec, sub := a.currentTrayStates()
	icon := a.iconIdle
	if (rec || sub) && a.iconRec != 0 {
		icon = a.iconRec
	}
	if icon == 0 {
		icon = a.iconRec
	}

	nid := a.trayNID()
	nid.UFlags = NIF_MESSAGE | NIF_ICON | NIF_TIP
	nid.UCallbackMessage = WM_TRAYICON
	nid.HIcon = icon
	copyUTF16Z(nid.SzTip[:], a.trayTip(rec))
	r, _, _ := procShellNotifyIconW.Call(NIM_ADD, uintptr(unsafe.Pointer(&nid)))
	if r == 0 {
		log.Printf("[TRAY] add icon failed")
		return false
	}
	a.trayAdded = true
	log.Printf("[TRAY] icon added (size=%d)", desired)
	return true
}

func (a *App) updateTrayIcon() {
	if !a.trayAdded {
		return
	}
	rec, sub := a.currentTrayStates()
	icon := a.iconIdle
	if (rec || sub) && a.iconRec != 0 {
		icon = a.iconRec
	}
	if icon == 0 {
		return
	}
	nid := a.trayNID()
	nid.UFlags = NIF_ICON | NIF_TIP
	nid.HIcon = icon
	copyUTF16Z(nid.SzTip[:], a.trayTip(rec))
	r, _, _ := procShellNotifyIconW.Call(NIM_MODIFY, uintptr(unsafe.Pointer(&nid)))
	if r == 0 {
		log.Printf("[TRAY] modify icon failed (recording=%v subtitle=%v)", rec, sub)
	}
}

func (a *App) removeTrayIcon() {
	if a.trayAdded {
		nid := a.trayNID()
		procShellNotifyIconW.Call(NIM_DELETE, uintptr(unsafe.Pointer(&nid)))
		a.trayAdded = false
	}
	if a.iconIdle != 0 {
		procDestroyIcon.Call(a.iconIdle)
		a.iconIdle = 0
	}
	if a.iconRec != 0 {
		procDestroyIcon.Call(a.iconRec)
		a.iconRec = 0
	}
}

func appendMenuString(menu uintptr, flags uintptr, id uintptr, text string) {
	p := utf16Ptr(text)
	procAppendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(p)))
}

func (a *App) showTrayMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	const (
		menuSubtitleToggle = 1
		menuSubtitleCopy   = 2
		menuSubtitleHide   = 3
		menuSubtitleClear  = 4
		menuToggle         = 5
		menuCopyLast       = 6
		menuSettings       = 7
		menuStatus         = 8
		menuExit           = 9
	)
	a.mu.Lock()
	subActive := a.subtitleActive
	subShown := a.overlay.Subtitle && a.overlay.Visible
	a.mu.Unlock()
	subKey := a.subtitleHotkeyKey()

	subToggleLabel := "开始实时字幕 (" + subKey + ")"
	if subActive {
		subToggleLabel = "停止实时字幕 (" + subKey + ")"
	}
	hideLabel := "显示字幕窗口"
	if subShown {
		hideLabel = "隐藏字幕窗口"
	}
	appendMenuString(menu, MF_STRING, menuSubtitleToggle, subToggleLabel)
	appendMenuString(menu, MF_STRING, menuSubtitleCopy, "复制全部字幕")
	appendMenuString(menu, MF_STRING, menuSubtitleHide, hideLabel)
	appendMenuString(menu, MF_STRING, menuSubtitleClear, "清除字幕")
	procAppendMenuW.Call(menu, MF_SEPARATOR, 0, 0)
	appendMenuString(menu, MF_STRING, menuToggle, "开始/停止录音 ("+hotkeyCfg.Key+")")
	appendMenuString(menu, MF_STRING, menuCopyLast, "复制上次结果")
	procAppendMenuW.Call(menu, MF_SEPARATOR, 0, 0)
	appendMenuString(menu, MF_STRING, menuSettings, "设置…")
	appendMenuString(menu, MF_STRING, menuStatus, "状态/关于")
	procAppendMenuW.Call(menu, MF_SEPARATOR, 0, 0)
	appendMenuString(menu, MF_STRING, menuExit, "退出")

	var pt POINT
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(a.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(menu, TPM_RIGHTBUTTON|TPM_RETURNCMD, uintptr(pt.X), uintptr(pt.Y), 0, a.hwnd, 0)
	procDestroyMenu.Call(menu)
	procPostMessageW.Call(a.hwnd, 0, 0, 0)

	switch uint32(cmd) {
	case menuSubtitleToggle:
		a.handleSubtitleToggle()
	case menuSubtitleCopy:
		a.mu.Lock()
		text := a.subtitleFullText
		a.mu.Unlock()
		if text != "" {
			if err := CopyToClipboard(text); err != nil {
				log.Printf("[TRAY] copy subtitle failed: %v", err)
			}
		}
	case menuSubtitleHide:
		if subShown {
			a.hideSubtitleWindow()
		} else {
			a.showSubtitleWindow()
		}
	case menuSubtitleClear:
		a.clearSubtitle()
	case menuToggle:
		a.handleToggle()
	case menuCopyLast:
		a.mu.Lock()
		text := a.lastResult
		a.mu.Unlock()
		if text != "" {
			if err := CopyToClipboard(text); err != nil {
				log.Printf("[TRAY] copy last result failed: %v", err)
			}
		}
	case menuSettings:
		a.showSettingsDialog()
	case menuStatus:
		a.showStatusDialog()
	case menuExit:
		procDestroyWindow.Call(a.hwnd)
	}
}

// ---- Overlay ----

func (a *App) postOverlayUpdateLocked() bool {
	if a.hwnd == 0 || a.overlayPosted {
		return false
	}
	a.overlayPosted = true
	return true
}

func (a *App) ShowOverlayAt(status, text string, level OverlayLevel, anchor uintptr) {
	a.mu.Lock()
	a.overlay = OverlayState{Status: status, Text: text, Level: level, Anchor: anchor, Visible: true}
	post := a.postOverlayUpdateLocked()
	a.mu.Unlock()
	if post {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
	a.postFloatingBallSync()
	// 听写悬浮窗出现时让位关闭任何 Toast（启动或上一次剪贴板提示）。
	a.postToastDismiss()
}

func (a *App) UpdateOverlay(status, text string, level OverlayLevel) {
	a.mu.Lock()
	a.overlay.Status = status
	a.overlay.Text = text
	a.overlay.Level = level
	a.overlay.Visible = true
	a.overlay.Finishable = false
	post := a.postOverlayUpdateLocked()
	a.mu.Unlock()
	if post {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
	a.postFloatingBallSync()
}

// SetOverlayFinishable 控制听写录制中是否显示可点击的“完成”按钮。
// 由任意 goroutine 调用；悬浮窗隐藏或处于字幕模式时强制关闭。
func (a *App) SetOverlayFinishable(on bool) {
	a.mu.Lock()
	if a.overlay.Subtitle || !a.overlay.Visible {
		on = false
	}
	if a.overlay.Finishable == on {
		a.mu.Unlock()
		return
	}
	a.overlay.Finishable = on
	post := a.postOverlayUpdateLocked()
	a.mu.Unlock()
	if post {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
	a.postFloatingBallSync()
}

func (a *App) ShowOverlay(text string) {
	a.ShowOverlayAt("录音中", text, OverlayRecording, 0)
}

func (a *App) SetOverlayText(text string) {
	a.mu.Lock()
	a.overlay.Text = text
	a.overlay.Visible = true
	post := a.postOverlayUpdateLocked()
	a.mu.Unlock()
	if post {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
}

func (a *App) SetOverlayStatus(status string, level OverlayLevel) {
	a.mu.Lock()
	a.overlay.Status = status
	a.overlay.Level = level
	post := a.postOverlayUpdateLocked()
	a.mu.Unlock()
	if post {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
	a.postFloatingBallSync()
}

// SetOverlayAudioLevel 由音频线程持续写入当前 RMS 电平（0..1），
// 悬浮窗按 30fps 的动画定时器读取并驱动左侧波形。
func (a *App) SetOverlayAudioLevel(level float64) {
	if math.IsNaN(level) || level < 0 {
		level = 0
	} else if level > 1 {
		level = 1
	}
	a.audioLevel.Store(math.Float64bits(level))
}

func (a *App) currentAudioLevel() float64 {
	v := math.Float64frombits(a.audioLevel.Load())
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func (a *App) HideOverlay() {
	a.mu.Lock()
	// 字幕模式由字幕自身控制显隐；听写收尾隐藏时不要误隐藏字幕窗。
	if a.overlay.Subtitle {
		a.mu.Unlock()
		return
	}
	a.overlay.Visible = false
	a.overlay.Finishable = false
	post := a.postOverlayUpdateLocked()
	a.mu.Unlock()
	if post {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
	a.postFloatingBallSync()
}

func (a *App) ResetRecording() {
	a.mu.Lock()
	was := a.recording
	a.recording = false
	postOverlay := false
	if a.overlay.Finishable {
		a.overlay.Finishable = false
		postOverlay = a.postOverlayUpdateLocked()
	}
	a.mu.Unlock()
	if postOverlay {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
	a.postFloatingBallSync()
	if was && a.hwnd != 0 {
		procPostMessageW.Call(a.hwnd, WM_TRAY_UPDATE, 0, 0)
	}
}

func (a *App) SetLastResult(text string) {
	a.mu.Lock()
	a.lastResult = text
	a.mu.Unlock()
}

// ---- Overlay runtime (implemented in overlay.go / overlay_render.go) ----

func GetForegroundWindow() uintptr {
	h, _, _ := procGetForegroundWindow.Call()
	return h
}

// ---- Clipboard + Paste ----

var errClipboardUnsupported = errors.New("clipboard has unsupported formats")

func openClipboardRetry() bool {
	for i := 0; i < 5; i++ {
		if r, _, _ := procOpenClipboard.Call(0); r != 0 {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func readClipboardText(hData uintptr) (string, bool) {
	if hData == 0 {
		return "", false
	}
	pData, _, _ := procGlobalLock.Call(hData)
	if pData == 0 {
		return "", false
	}
	defer procGlobalUnlock.Call(hData)
	size, _, _ := procGlobalSize.Call(hData)
	if size < 2 || size > 1<<20 {
		return "", false
	}
	raw := unsafe.Slice((*byte)(unsafe.Pointer(pData)), int(size))
	n := int(size) / 2
	u := make([]uint16, 0, n)
	for i := 0; i < n; i++ {
		v := uint16(raw[i*2]) | uint16(raw[i*2+1])<<8
		if v == 0 {
			break
		}
		u = append(u, v)
	}
	return string(utf16.Decode(u)), true
}

const (
	clipboardMaxFormatBytes = 32 << 20
	clipboardMaxTotalBytes  = 64 << 20
)

type clipboardFormatData struct {
	format uint32
	data   []byte
}

type clipboardSnapshot struct {
	hadData bool
	formats []clipboardFormatData
}

func isGdiClipboardFormat(format uint32) bool {
	switch format {
	case 2, 3, 9, 14, 0x0080, 0x0082, 0x0083, 0x008E:
		// CF_BITMAP / CF_METAFILEPICT / CF_PALETTE / CF_ENHMETAFILE 等非 HGLOBAL 句柄格式
		return true
	}
	return false
}

func dupGlobalBytes(hData uintptr, maxBytes uintptr) ([]byte, bool) {
	if hData == 0 {
		return nil, false
	}
	size, _, _ := procGlobalSize.Call(hData)
	if size == 0 || size > maxBytes {
		return nil, false
	}
	ptr, _, _ := procGlobalLock.Call(hData)
	if ptr == 0 {
		return nil, false
	}
	defer procGlobalUnlock.Call(hData)
	out := make([]byte, int(size))
	copy(out, unsafe.Slice((*byte)(unsafe.Pointer(ptr)), int(size)))
	return out, true
}

func allocGlobalBytes(data []byte) (uintptr, error) {
	if len(data) == 0 {
		return 0, fmt.Errorf("empty global block")
	}
	hMem, _, _ := procGlobalAlloc.Call(GMEM_MOVEABLE|GMEM_ZEROINIT, uintptr(len(data)))
	if hMem == 0 {
		return 0, fmt.Errorf("GlobalAlloc failed")
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		procGlobalFree.Call(hMem)
		return 0, fmt.Errorf("GlobalLock failed")
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(ptr)), len(data)), data)
	procGlobalUnlock.Call(hMem)
	return hMem, nil
}

func readClipboardSnapshot() (clipboardSnapshot, error) {
	var snap clipboardSnapshot
	if !openClipboardRetry() {
		return snap, fmt.Errorf("OpenClipboard failed")
	}
	defer procCloseClipboard.Call()

	snap.hadData = true
	var total uintptr
	for f, _, _ := procEnumClipboardFormats.Call(0); f != 0; f, _, _ = procEnumClipboardFormats.Call(f) {
		format := uint32(f)
		if isGdiClipboardFormat(format) {
			return snap, errClipboardUnsupported
		}
		hData, _, _ := procGetClipboardData.Call(f)
		if hData == 0 {
			return snap, errClipboardUnsupported
		}
		size, _, _ := procGlobalSize.Call(hData)
		if size == 0 || size > clipboardMaxFormatBytes {
			return snap, errClipboardUnsupported
		}
		total += size
		if total > clipboardMaxTotalBytes {
			return snap, errClipboardUnsupported
		}
		data, ok := dupGlobalBytes(hData, clipboardMaxFormatBytes)
		if !ok {
			return snap, errClipboardUnsupported
		}
		snap.formats = append(snap.formats, clipboardFormatData{format: format, data: data})
	}
	return snap, nil
}

func freeGlobalHandles(handles []uintptr) {
	for _, h := range handles {
		if h != 0 {
			procGlobalFree.Call(h)
		}
	}
}

func writeClipboardFormatsLocked(formats []clipboardFormatData) error {
	handles := make([]uintptr, len(formats))
	for i, f := range formats {
		h, err := allocGlobalBytes(f.data)
		if err != nil {
			freeGlobalHandles(handles[:i])
			return err
		}
		handles[i] = h
	}
	if r, _, _ := procEmptyClipboard.Call(); r == 0 {
		freeGlobalHandles(handles)
		return fmt.Errorf("EmptyClipboard failed")
	}
	for i, f := range formats {
		if r, _, _ := procSetClipboardData.Call(uintptr(f.format), handles[i]); r == 0 {
			freeGlobalHandles(handles[i:])
			return fmt.Errorf("SetClipboardData failed (format=%d)", f.format)
		}
	}
	return nil
}

func writeClipboardTextLocked(text string) error {
	u := utf16Encode(text)
	if len(u) == 0 {
		return nil
	}
	data := make([]byte, len(u)*2)
	src := unsafe.Slice((*byte)(unsafe.Pointer(&u[0])), len(data))
	copy(data, src)
	hMem, err := allocGlobalBytes(data)
	if err != nil {
		return err
	}
	if r, _, _ := procEmptyClipboard.Call(); r == 0 {
		procGlobalFree.Call(hMem)
		return fmt.Errorf("EmptyClipboard failed")
	}
	if r, _, _ := procSetClipboardData.Call(CF_UNICODETEXT, hMem); r == 0 {
		procGlobalFree.Call(hMem)
		return fmt.Errorf("SetClipboardData failed")
	}
	return nil
}

func setClipboardText(text string) error {
	if !openClipboardRetry() {
		return fmt.Errorf("OpenClipboard failed")
	}
	defer procCloseClipboard.Call()
	return writeClipboardTextLocked(text)
}

// CopyToClipboard 仅写入剪贴板，不触发粘贴。
func CopyToClipboard(text string) error {
	if text == "" {
		return nil
	}
	return setClipboardText(text)
}

func restoreClipboard(snap clipboardSnapshot, seq uintptr) {
	if !snap.hadData {
		return
	}
	if seq != 0 {
		cur, _, _ := procGetClipboardSeq.Call()
		if cur != seq {
			// 用户/其它程序已经更新了剪贴板，不要覆盖
			return
		}
	}
	if !openClipboardRetry() {
		return
	}
	defer procCloseClipboard.Call()
	if len(snap.formats) == 0 {
		procEmptyClipboard.Call()
		return
	}
	if err := writeClipboardFormatsLocked(snap.formats); err != nil {
		log.Printf("[CLIP] restore clipboard failed: %v", err)
	}
}

// —— 听写结果输入投递 API ——

type InputResult = delivery.InputResult

const (
	InputInserted          = delivery.InputInserted
	InputNotInserted       = delivery.InputNotInserted
	InputFailWindowChanged = delivery.InputFailWindowChanged
	InputFailPaste         = delivery.InputFailPaste
)

var errForegroundChanged = errors.New("foreground window changed")

// SendTextToTarget 仅当目标窗口仍在前台时派发输入。
// 不会用无法报告失败的 keybd_event 兜底；前台切换或 SendInput 失败均返回 InputNotInserted。
func SendTextToTarget(text string, target uintptr) (InputResult, string) {
	if text == "" {
		return InputInserted, ""
	}
	if target == 0 {
		return InputNotInserted, ""
	}
	if GetForegroundWindow() != target {
		return InputNotInserted, InputFailWindowChanged
	}
	log.Printf("[SEND] %d chars", len([]rune(text)))

	snap, snapErr := readClipboardSnapshot()
	if snapErr == nil {
		if setErr := setClipboardText(text); setErr == nil {
			ourSeq, _, _ := procGetClipboardSeq.Call()
			if pasteErr := pasteToTarget(target); pasteErr == nil {
				time.Sleep(180 * time.Millisecond)
				restoreClipboard(snap, ourSeq)
				return InputInserted, ""
			} else {
				restoreClipboard(snap, ourSeq)
				if errors.Is(pasteErr, errForegroundChanged) {
					return InputNotInserted, InputFailWindowChanged
				}
				log.Printf("[CLIP] fallback to unicode: %v", pasteErr)
			}
		} else {
			log.Printf("[CLIP] fallback to unicode: %v", setErr)
		}
	} else if errors.Is(snapErr, errClipboardUnsupported) {
		log.Printf("[CLIP] unsupported formats, using unicode: %v", snapErr)
	} else {
		log.Printf("[CLIP] snapshot failed, using unicode: %v", snapErr)
	}

	if GetForegroundWindow() != target {
		return InputNotInserted, InputFailWindowChanged
	}
	if uerr := sendTextUnicodeToTarget(text, target); uerr == nil {
		return InputInserted, ""
	} else {
		log.Printf("[SEND] unicode failed: %v", uerr)
		if errors.Is(uerr, errForegroundChanged) || GetForegroundWindow() != target {
			return InputNotInserted, InputFailWindowChanged
		}
	}
	return InputNotInserted, InputFailPaste
}

func SendTextViaClipboard(text string) error {
	if text == "" {
		return nil
	}
	snap, err := readClipboardSnapshot()
	if err != nil {
		return err
	}
	if err := setClipboardText(text); err != nil {
		return err
	}
	ourSeq, _, _ := procGetClipboardSeq.Call()
	if err := pasteToForeground(); err != nil {
		restoreClipboard(snap, ourSeq)
		return err
	}
	time.Sleep(180 * time.Millisecond)
	restoreClipboard(snap, ourSeq)
	return nil
}

func waitModifiersReleased(maxWait time.Duration) {
	deadline := time.Now().Add(maxWait)
	for {
		down := false
		for _, vk := range []uintptr{VK_MENU, VK_CONTROL, VK_SHIFT, VK_LWIN, VK_RWIN, 0xA2 /*VK_LCONTROL*/, 0xA3 /*VK_RCONTROL*/} {
			state, _, _ := procGetAsyncKeyState.Call(vk)
			if state&0x8000 != 0 {
				down = true
				break
			}
		}
		if !down || time.Now().After(deadline) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// pasteToTarget 在释放修饰键后再次校验前台窗口，并仅在仍为目标窗口时发送 Ctrl+V。
func pasteToTarget(target uintptr) error {
	waitModifiersReleased(180 * time.Millisecond)
	if target == 0 || GetForegroundWindow() != target {
		return errForegroundChanged
	}
	inputs := makeInputCtrlV()
	sent, _, lastErr := procSendInput.Call(4, uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(INPUT{}))
	if sent == 4 {
		return nil
	}
	if errno, ok := lastErr.(syscall.Errno); ok && errno == 5 { // ERROR_ACCESS_DENIED (UIPI)
		return fmt.Errorf("无法向目标窗口发送键盘输入（可能为管理员权限窗口）")
	}
	return fmt.Errorf("SendInput Ctrl+V failed: sent=%d err=%v", sent, lastErr)
}

func pasteToForeground() error {
	target := GetForegroundWindow()
	if target == 0 {
		return fmt.Errorf("no foreground window")
	}
	if err := pasteToTarget(target); err != nil {
		if errors.Is(err, errForegroundChanged) {
			return fmt.Errorf("窗口已切换")
		}
		return err
	}
	return nil
}

func makeInputCtrlV() [4]INPUT {
	scanCtrl, _, _ := procMapVirtualKeyW.Call(VK_CONTROL, 0)
	scanV, _, _ := procMapVirtualKeyW.Call(VK_V, 0)
	var inputs [4]INPUT
	inputs[0].Type = INPUT_KEYBOARD
	inputs[0].U.Ki.WVk = VK_CONTROL
	inputs[0].U.Ki.WScan = uint16(scanCtrl)
	inputs[1].Type = INPUT_KEYBOARD
	inputs[1].U.Ki.WVk = VK_V
	inputs[1].U.Ki.WScan = uint16(scanV)
	inputs[2].Type = INPUT_KEYBOARD
	inputs[2].U.Ki.WVk = VK_V
	inputs[2].U.Ki.WScan = uint16(scanV)
	inputs[2].U.Ki.DwFlags = KEYEVENTF_KEYUP
	inputs[3].Type = INPUT_KEYBOARD
	inputs[3].U.Ki.WVk = VK_CONTROL
	inputs[3].U.Ki.WScan = uint16(scanCtrl)
	inputs[3].U.Ki.DwFlags = KEYEVENTF_KEYUP
	return inputs
}

func sendTextUnicodeToTarget(text string, target uintptr) error {
	units := utf16Units(text)
	if len(units) == 0 {
		return nil
	}
	inputs := make([]INPUT, 0, len(units)*2)
	for _, u := range units {
		down := INPUT{Type: INPUT_KEYBOARD}
		down.U.Ki.WScan = u
		down.U.Ki.DwFlags = KEYEVENTF_UNICODE
		up := INPUT{Type: INPUT_KEYBOARD}
		up.U.Ki.WScan = u
		up.U.Ki.DwFlags = KEYEVENTF_UNICODE | KEYEVENTF_KEYUP
		inputs = append(inputs, down, up)
	}
	const chunk = 64
	for i := 0; i < len(inputs); i += chunk {
		if target == 0 || GetForegroundWindow() != target {
			return errForegroundChanged
		}
		end := i + chunk
		if end > len(inputs) {
			end = len(inputs)
		}
		n := uintptr(end - i)
		sent, _, err := procSendInput.Call(n, uintptr(unsafe.Pointer(&inputs[i])), unsafe.Sizeof(INPUT{}))
		if sent != n {
			return fmt.Errorf("SendInput unicode failed: sent=%d err=%v", sent, err)
		}
		time.Sleep(time.Millisecond)
	}
	return nil
}

func SendTextViaUnicode(text string) error {
	target := GetForegroundWindow()
	if target == 0 {
		return fmt.Errorf("no foreground window")
	}
	if err := sendTextUnicodeToTarget(text, target); err != nil {
		if errors.Is(err, errForegroundChanged) {
			return fmt.Errorf("窗口已切换")
		}
		return err
	}
	return nil
}

// SendText 保留兼容包装：向当前前台窗口投递并返回错误。
func SendText(text string) error {
	if text == "" {
		return nil
	}
	res, reason := SendTextToTarget(text, GetForegroundWindow())
	if res != InputInserted {
		if reason == "" {
			reason = InputFailPaste
		}
		return fmt.Errorf("send failed: %s", reason)
	}
	return nil
}
