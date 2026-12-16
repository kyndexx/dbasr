package tray

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")

	procCreateWindowExW      = user32.NewProc("CreateWindowExW")
	procDefWindowProcW       = user32.NewProc("DefWindowProcW")
	procDestroyWindow        = user32.NewProc("DestroyWindow")
	procRegisterClassExW     = user32.NewProc("RegisterClassExW")
	procGetMessageW          = user32.NewProc("GetMessageW")
	procTranslateMessage     = user32.NewProc("TranslateMessage")
	procDispatchMessageW     = user32.NewProc("DispatchMessageW")
	procPostQuitMessage      = user32.NewProc("PostQuitMessage")
	procPostMessageW         = user32.NewProc("PostMessageW")
	procRegisterHotKey       = user32.NewProc("RegisterHotKey")
	procSetWindowPos         = user32.NewProc("SetWindowPos")
	procShowWindow           = user32.NewProc("ShowWindow")
	procBeginPaint           = user32.NewProc("BeginPaint")
	procEndPaint             = user32.NewProc("EndPaint")
	procFillRect             = user32.NewProc("FillRect")
	procDrawTextW            = user32.NewProc("DrawTextW")
	procGetClientRect        = user32.NewProc("GetClientRect")
	procInvalidateRect       = user32.NewProc("InvalidateRect")
	procSetForegroundWindow  = user32.NewProc("SetForegroundWindow")
	procGetCursorPos         = user32.NewProc("GetCursorPos")
	procGetSystemMetrics     = user32.NewProc("GetSystemMetrics")
	procGetForegroundWindow  = user32.NewProc("GetForegroundWindow")
	procSendInput            = user32.NewProc("SendInput")
	procKeybd_event          = user32.NewProc("keybd_event")
	procGetAsyncKeyState     = user32.NewProc("GetAsyncKeyState")
	procMapVirtualKeyW       = user32.NewProc("MapVirtualKeyW")
	procLoadIconW            = user32.NewProc("LoadIconW")
	procCreatePopupMenu      = user32.NewProc("CreatePopupMenu")
	procAppendMenuW          = user32.NewProc("AppendMenuW")
	procTrackPopupMenu       = user32.NewProc("TrackPopupMenu")
	procDestroyMenu          = user32.NewProc("DestroyMenu")
	procMessageBoxW          = user32.NewProc("MessageBoxW")
	procMonitorFromWindow    = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW      = user32.NewProc("GetMonitorInfoW")
	procGetDpiForSystem      = user32.NewProc("GetDpiForSystem")
	procSetProcessDpiContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware   = user32.NewProc("SetProcessDPIAware")
	procGetDC                = user32.NewProc("GetDC")
	procReleaseDC            = user32.NewProc("ReleaseDC")
	procSetLayeredWindowAttr = user32.NewProc("SetLayeredWindowAttributes")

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
	procBitBlt              = gdi32.NewProc("BitBlt")
	procDeleteDC            = gdi32.NewProc("DeleteDC")
	procGetDeviceCaps       = gdi32.NewProc("GetDeviceCaps")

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
	WM_HOTKEY         = 0x0312
	WM_USER           = 0x0400
	WM_UPDATE_OVERLAY = WM_USER + 103
	WM_TRAYICON       = WM_USER + 104

	WM_ERASEBKGND    = 0x0014
	WM_NCHITTEST     = 0x0084
	WM_DPICHANGED    = 0x02E0
	WM_LBUTTONDBLCLK = 0x0203
	WM_RBUTTONUP     = 0x0205

	MOD_ALT = 1

	TRANSPARENT     = 1
	DT_CENTER       = 0x00000001
	DT_LEFT         = 0x00000000
	DT_SINGLELINE   = 0x00000020
	DT_WORDBREAK    = 0x00000010
	DT_END_ELLIPSIS = 0x00008000
	DT_NOPREFIX     = 0x00000800

	SW_HIDE        = 0
	SW_SHOW        = 5
	SWP_NOSIZE     = 0x0001
	SWP_NOMOVE     = 0x0002
	SWP_NOACTIVATE = 0x0010
	HWND_TOPMOST   = ^uintptr(0)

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

	NIM_ADD         = 0
	NIM_DELETE      = 2
	NIF_MESSAGE     = 0x00000001
	NIF_ICON        = 0x00000002
	NIF_TIP         = 0x00000004
	IDI_APPLICATION = 32512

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
	Status  string
	Text    string
	Level   OverlayLevel
	Anchor  uintptr
	Visible bool
}

type App struct {
	instance       uintptr
	hwnd           uintptr
	overHwnd       uintptr
	hwndFont       uintptr
	hwndStatusFont uintptr
	hotkeyID       int
	dpi            int

	mu            sync.Mutex
	recording     bool
	overlay       OverlayState
	overlayPosted bool
	lastResult    string

	onStart      func()
	onStop       func()
	onTextUpdate func(string)

	// 仅 UI 线程访问
	overAnchor uintptr
	overX      int32
	overY      int32
	overW      int32
	overH      int32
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
	return &App{hotkeyID: 1, dpi: 96}
}
func (a *App) OnStart(fn func())            { a.onStart = fn }
func (a *App) OnStop(fn func())             { a.onStop = fn }
func (a *App) OnTextUpdate(fn func(string)) { a.onTextUpdate = fn }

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

func configPath() string {
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), "config.json")
	}
	return "config.json"
}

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

	path := configPath()
	data, err := os.ReadFile(path)
	if err != nil {
		// 兼容旧版本从 CWD 读取的配置，迁移到 exe 同目录
		if cwdData, cwdErr := os.ReadFile("config.json"); cwdErr == nil {
			data = cwdData
			os.WriteFile(path, data, 0644)
		} else {
			os.WriteFile(path, []byte("{\"hotkey\":\"Alt+H\"}"), 0644)
			log.Printf("[CONFIG] Hotkey: Alt+H (default)")
			return
		}
	}
	var cfg struct {
		Hotkey string `json:"hotkey"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil || cfg.Hotkey == "" {
		log.Printf("[CONFIG] invalid config, using default Alt+H")
		return
	}
	mod, vk, name, err := ParseHotkey(cfg.Hotkey)
	if err != nil {
		log.Printf("[CONFIG] bad hotkey %q: %v (using default Alt+H)", cfg.Hotkey, err)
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

func (a *App) Run() error {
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

	hwnd, _, _ := procCreateWindowExW.Call(0,
		uintptr(unsafe.Pointer(clsName)), 0, 0,
		0, 0, 0, 0, 0, 0, instance, 0)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowEx failed")
	}
	a.hwnd = hwnd

	// 预创建隐藏悬浮窗，首次热键零延迟显示
	a.ensureOverlayWindow()

	LoadHotkeyConfig()
	a.registerHotkeyWithFallback(hwnd)
	a.addTrayIcon()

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

func (a *App) handleToggle() {
	a.mu.Lock()
	rec := a.recording
	a.recording = !rec
	onStart := a.onStart
	onStop := a.onStop
	a.mu.Unlock()

	if rec {
		if onStop != nil {
			go onStop()
		}
	} else {
		if onStart != nil {
			go onStart()
		}
	}
}

func (a *App) wndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case WM_HOTKEY:
		a.handleToggle()
		return 0
	case WM_UPDATE_OVERLAY:
		a.handleOverlayUpdate()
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

func (a *App) addTrayIcon() {
	icon, _, _ := procLoadIconW.Call(0, IDI_APPLICATION)
	nid := a.trayNID()
	nid.UFlags = NIF_MESSAGE | NIF_ICON | NIF_TIP
	nid.UCallbackMessage = WM_TRAYICON
	nid.HIcon = icon
	copyUTF16Z(nid.SzTip[:], "豆包语音输入 ("+hotkeyCfg.Key+")")
	r, _, _ := procShellNotifyIconW.Call(NIM_ADD, uintptr(unsafe.Pointer(&nid)))
	if r == 0 {
		log.Printf("[TRAY] add icon failed")
	}
}

func (a *App) removeTrayIcon() {
	nid := a.trayNID()
	procShellNotifyIconW.Call(NIM_DELETE, uintptr(unsafe.Pointer(&nid)))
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
	appendMenuString(menu, MF_STRING, 1, "开始/停止录音 ("+hotkeyCfg.Key+")")
	appendMenuString(menu, MF_STRING, 2, "复制上次结果")
	procAppendMenuW.Call(menu, MF_SEPARATOR, 0, 0)
	appendMenuString(menu, MF_STRING, 3, "退出")

	var pt POINT
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(a.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(menu, TPM_RIGHTBUTTON|TPM_RETURNCMD, uintptr(pt.X), uintptr(pt.Y), 0, a.hwnd, 0)
	procDestroyMenu.Call(menu)
	procPostMessageW.Call(a.hwnd, 0, 0, 0)

	switch uint32(cmd) {
	case 1:
		a.handleToggle()
	case 2:
		a.mu.Lock()
		text := a.lastResult
		a.mu.Unlock()
		if text != "" {
			if err := CopyToClipboard(text); err != nil {
				log.Printf("[TRAY] copy last result failed: %v", err)
			}
		}
	case 3:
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
}

func (a *App) UpdateOverlay(status, text string, level OverlayLevel) {
	a.mu.Lock()
	a.overlay.Status = status
	a.overlay.Text = text
	a.overlay.Level = level
	a.overlay.Visible = true
	post := a.postOverlayUpdateLocked()
	a.mu.Unlock()
	if post {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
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
}

func (a *App) HideOverlay() {
	a.mu.Lock()
	a.overlay.Visible = false
	post := a.postOverlayUpdateLocked()
	a.mu.Unlock()
	if post {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
}

func (a *App) ResetRecording() {
	a.mu.Lock()
	a.recording = false
	a.mu.Unlock()
}

func (a *App) SetLastResult(text string) {
	a.mu.Lock()
	a.lastResult = text
	a.mu.Unlock()
}

func (a *App) handleOverlayUpdate() {
	a.mu.Lock()
	a.overlayPosted = false
	st := a.overlay
	a.mu.Unlock()

	if a.overHwnd == 0 {
		return
	}
	if !st.Visible {
		procShowWindow.Call(a.overHwnd, SW_HIDE)
		return
	}
	a.positionOverlay(st.Anchor)
	procShowWindow.Call(a.overHwnd, SW_SHOW)
	procSetWindowPos.Call(a.overHwnd, HWND_TOPMOST, 0, 0, 0, 0, SWP_NOMOVE|SWP_NOSIZE|SWP_NOACTIVATE)
	procInvalidateRect.Call(a.overHwnd, 0, 1)
}

func (a *App) recreateFonts() {
	if a.hwndFont != 0 {
		procDeleteObject.Call(a.hwndFont)
		a.hwndFont = 0
	}
	if a.hwndStatusFont != 0 {
		procDeleteObject.Call(a.hwndStatusFont)
		a.hwndStatusFont = 0
	}
	name := utf16Ptr("Microsoft YaHei UI")
	statusH := -a.scale(17)
	textH := -a.scale(23)
	// 14 args: height,width,escapement,orientation,weight,italic,underline,strikeout,charset,outprec,clipprec,quality,pitch,face
	f, _, _ := procCreateFontW.Call(uintptr(statusH), 0, 0, 0, 600, 0, 0, 0, 134, 0, 0, 5, 0, uintptr(unsafe.Pointer(name)))
	if f != 0 {
		a.hwndStatusFont = f
	}
	f2, _, _ := procCreateFontW.Call(uintptr(textH), 0, 0, 0, 500, 0, 0, 0, 134, 0, 0, 5, 0, uintptr(unsafe.Pointer(name)))
	if f2 != 0 {
		a.hwndFont = f2
	}
}

func (a *App) ensureOverlayWindow() {
	if a.overHwnd != 0 {
		return
	}
	a.recreateFonts()

	winW := a.scale(460)
	winH := a.scale(150)
	exStyle := uintptr(WS_EX_TOOLWINDOW | WS_EX_TOPMOST | WS_EX_NOACTIVATE | WS_EX_LAYERED | WS_EX_TRANSPARENT)
	cls := utf16Ptr("DoubaoIMEOverlay")
	hwnd, _, _ := procCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(cls)),
		0,
		uintptr(WS_POPUP),
		0, 0, uintptr(winW), uintptr(winH),
		0, 0, a.instance, 0)
	if hwnd == 0 {
		log.Printf("[OVERLAY] CreateWindowEx failed")
		return
	}
	a.overHwnd = hwnd
	procSetLayeredWindowAttr.Call(hwnd, 0, 0xF2, 0x00000002) // LWA_ALPHA
}

func (a *App) positionOverlay(anchor uintptr) {
	if a.overHwnd == 0 {
		return
	}
	winW := a.scale(460)
	winH := a.scale(150)

	var work RECT
	var mon uintptr
	if anchor != 0 {
		mon, _, _ = procMonitorFromWindow.Call(anchor, MONITOR_DEFAULTTONEAREST)
	} else {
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
		work = RECT{0, 0, int32(sw), int32(sh)}
	}

	x := work.Left + (work.Right-work.Left-winW)/2
	y := work.Bottom - winH - a.scale(56)
	if y < work.Top+a.scale(8) {
		y = work.Top + a.scale(8)
	}
	if a.overW == winW && a.overH == winH && a.overX == x && a.overY == y && a.overAnchor == anchor {
		return
	}
	procSetWindowPos.Call(a.overHwnd, HWND_TOPMOST, uintptr(x), uintptr(y), uintptr(winW), uintptr(winH), SWP_NOACTIVATE)
	a.overAnchor = anchor
	a.overX, a.overY, a.overW, a.overH = x, y, winW, winH
}

func (a *App) overlayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case WM_PAINT:
		var ps PAINTSTRUCT
		hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if hdc == 0 {
			return 0
		}
		a.drawOverlay(hdc, hwnd)
		procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case WM_ERASEBKGND:
		return 1
	case WM_NCHITTEST:
		return ^uintptr(0) // HTTRANSPARENT
	case WM_DPICHANGED:
		dpi := int(wParam & 0xffff)
		if dpi >= 96 {
			a.dpi = dpi
			a.recreateFonts()
			anchor := a.overAnchor
			a.overAnchor = 0 // 强制重新定位/缩放
			a.positionOverlay(anchor)
			procInvalidateRect.Call(hwnd, 0, 1)
		}
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func levelColor(level OverlayLevel) uintptr {
	// COLORREF = 0x00BBGGRR
	switch level {
	case OverlayRecording:
		return 0x004D4DFF // 红
	case OverlayWorking:
		return 0x00FFA64D // 蓝
	case OverlaySuccess:
		return 0x0082D94D // 绿
	case OverlayWarning:
		return 0x004DC4FF // 橙黄
	case OverlayError:
		return 0x004D4DFF // 红
	default:
		return 0x004DB8FF // 琥珀
	}
}

func drawTextUnits(hdc uintptr, text string, r RECT, flags uintptr) {
	if hdc == 0 || text == "" {
		return
	}
	u := utf16Units(text)
	if len(u) == 0 {
		return
	}
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), uintptr(unsafe.Pointer(&r)), flags)
}

func (a *App) drawOverlay(hdc, hwnd uintptr) {
	var rect RECT
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rect)))

	a.mu.Lock()
	st := a.overlay
	a.mu.Unlock()

	memDC, _, _ := procCreateCompatibleDC.Call(hdc)
	if memDC != 0 {
		w := uintptr(rect.Right - rect.Left)
		h := uintptr(rect.Bottom - rect.Top)
		bmp, _, _ := procCreateCompatibleBmp.Call(hdc, w, h)
		if bmp != 0 {
			oldBmp, _, _ := procSelectObject.Call(memDC, bmp)
			a.paintOverlay(memDC, rect, st)
			procBitBlt.Call(hdc, 0, 0, w, h, memDC, 0, 0, SRCCOPY)
			procSelectObject.Call(memDC, oldBmp)
			procDeleteObject.Call(bmp)
		} else {
			a.paintOverlay(hdc, rect, st)
		}
		procDeleteDC.Call(memDC)
		return
	}
	a.paintOverlay(hdc, rect, st)
}

func (a *App) paintOverlay(hdc uintptr, rect RECT, st OverlayState) {
	bg, _, _ := procCreateSolidBrush.Call(0x002C2020) // BGR #20202C
	if bg != 0 {
		procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rect)), bg)
		procDeleteObject.Call(bg)
	}

	accent := levelColor(st.Level)
	abr, _, _ := procCreateSolidBrush.Call(accent)
	if abr != 0 {
		bar := rect
		bar.Bottom = bar.Top + a.scale(4)
		procFillRect.Call(hdc, uintptr(unsafe.Pointer(&bar)), abr)
		procDeleteObject.Call(abr)
	}

	procSetBkMode.Call(hdc, TRANSPARENT)

	status := st.Status
	if status == "" {
		status = "豆包语音输入"
	}
	statusRect := rect
	statusRect.Left += a.scale(18)
	statusRect.Right -= a.scale(18)
	statusRect.Top += a.scale(11)
	statusRect.Bottom = statusRect.Top + a.scale(26)
	if a.hwndStatusFont != 0 {
		old, _, _ := procSelectObject.Call(hdc, a.hwndStatusFont)
		procSetTextColor.Call(hdc, accent)
		drawTextUnits(hdc, status, statusRect, DT_LEFT|DT_SINGLELINE|DT_END_ELLIPSIS|DT_NOPREFIX)
		procSelectObject.Call(hdc, old)
	}

	textRect := rect
	textRect.Left += a.scale(18)
	textRect.Right -= a.scale(18)
	textRect.Top += a.scale(43)
	textRect.Bottom -= a.scale(14)
	if textRect.Bottom < textRect.Top {
		textRect.Bottom = textRect.Top
	}
	if a.hwndFont != 0 {
		old, _, _ := procSelectObject.Call(hdc, a.hwndFont)
		procSetTextColor.Call(hdc, 0x00F2F2F2)
		drawTextUnits(hdc, st.Text, textRect, DT_LEFT|DT_WORDBREAK|DT_END_ELLIPSIS|DT_NOPREFIX)
		procSelectObject.Call(hdc, old)
	}
}

func (a *App) cleanupUI() {
	if a.overHwnd != 0 {
		procDestroyWindow.Call(a.overHwnd)
		a.overHwnd = 0
	}
	if a.hwndFont != 0 {
		procDeleteObject.Call(a.hwndFont)
		a.hwndFont = 0
	}
	if a.hwndStatusFont != 0 {
		procDeleteObject.Call(a.hwndStatusFont)
		a.hwndStatusFont = 0
	}
}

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

type clipboardSnapshot struct {
	hadData    bool
	savedText  string
	hadTextFmt bool
}

func readClipboardSnapshot() (clipboardSnapshot, error) {
	var snap clipboardSnapshot
	if !openClipboardRetry() {
		return snap, fmt.Errorf("OpenClipboard failed")
	}
	defer procCloseClipboard.Call()

	snap.hadData = true
	for f, _, _ := procEnumClipboardFormats.Call(0); f != 0; f, _, _ = procEnumClipboardFormats.Call(f) {
		switch uint32(f) {
		case CF_UNICODETEXT:
			snap.hadTextFmt = true
		case 1, 7, 16: // CF_TEXT, CF_OEMTEXT, CF_LOCALE 视为文本相关
		default:
			// 含图片、文件、HTML/RTF 等格式时不破坏原剪贴板
			return snap, errClipboardUnsupported
		}
	}
	if !snap.hadTextFmt {
		// 空剪贴板可以直接使用，无需回退到逐字符输入
		return snap, nil
	}
	hData, _, _ := procGetClipboardData.Call(CF_UNICODETEXT)
	if hData == 0 {
		return snap, errClipboardUnsupported
	}
	text, ok := readClipboardText(hData)
	if !ok {
		return snap, errClipboardUnsupported
	}
	snap.savedText = text
	return snap, nil
}

func writeClipboardTextLocked(text string) error {
	u := utf16Encode(text)
	if len(u) == 0 {
		return nil
	}
	bufSize := len(u) * 2
	hMem, _, _ := procGlobalAlloc.Call(GMEM_MOVEABLE|GMEM_ZEROINIT, uintptr(bufSize))
	if hMem == 0 {
		return fmt.Errorf("GlobalAlloc failed")
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		procGlobalFree.Call(hMem)
		return fmt.Errorf("GlobalLock failed")
	}
	src := unsafe.Slice((*byte)(unsafe.Pointer(&u[0])), bufSize)
	dst := unsafe.Slice((*byte)(unsafe.Pointer(ptr)), bufSize)
	copy(dst, src)
	procGlobalUnlock.Call(hMem)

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
	if snap.savedText != "" {
		_ = writeClipboardTextLocked(snap.savedText)
	} else {
		procEmptyClipboard.Call()
	}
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

func pasteToForeground() error {
	waitModifiersReleased(180 * time.Millisecond)
	inputs := makeInputCtrlV()
	sent, _, lastErr := procSendInput.Call(4, uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(INPUT{}))
	if sent == 4 {
		return nil
	}
	if errno, ok := lastErr.(syscall.Errno); ok && errno == 5 { // ERROR_ACCESS_DENIED (UIPI)
		return fmt.Errorf("无法向目标窗口发送键盘输入（可能为管理员权限窗口）")
	}

	procKeybd_event.Call(VK_CONTROL, 0, 0, 0)
	procKeybd_event.Call(VK_V, 0, 0, 0)
	time.Sleep(10 * time.Millisecond)
	procKeybd_event.Call(VK_V, 0, KEYEVENTF_KEYUP, 0)
	procKeybd_event.Call(VK_CONTROL, 0, KEYEVENTF_KEYUP, 0)
	// keybd_event 无法返回失败信息，已作为兜底执行，避免再回退造成重复输入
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

func SendTextViaUnicode(text string) error {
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

func SendText(text string) error {
	if text == "" {
		return nil
	}
	log.Printf("[SEND] %d chars", len([]rune(text)))
	if err := SendTextViaClipboard(text); err == nil {
		return nil
	} else {
		log.Printf("[CLIP] fallback to unicode: %v", err)
	}
	return SendTextViaUnicode(text)
}
