package tray

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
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
	procSendMessageW         = user32.NewProc("SendMessageW")
	procRegisterHotKey       = user32.NewProc("RegisterHotKey")
	procSetWindowPos         = user32.NewProc("SetWindowPos")
	procShowWindow           = user32.NewProc("ShowWindow")
	procSetWindowTextW       = user32.NewProc("SetWindowTextW")
	procBeginPaint           = user32.NewProc("BeginPaint")
	procEndPaint             = user32.NewProc("EndPaint")
	procCreateSolidBrush     = gdi32.NewProc("CreateSolidBrush")
	procDeleteObject         = gdi32.NewProc("DeleteObject")
	procFillRect             = user32.NewProc("FillRect")
	procDrawTextW            = user32.NewProc("DrawTextW")
	procSetBkMode            = gdi32.NewProc("SetBkMode")
	procSetTextColor         = gdi32.NewProc("SetTextColor")
	procCreateFontW          = gdi32.NewProc("CreateFontW")
	procSelectObject         = gdi32.NewProc("SelectObject")
	procGetClientRect        = user32.NewProc("GetClientRect")
	procInvalidateRect       = user32.NewProc("InvalidateRect")
	procSetForegroundWindow  = user32.NewProc("SetForegroundWindow")
	procGetCursorPos         = user32.NewProc("GetCursorPos")
	procGetSystemMetrics     = user32.NewProc("GetSystemMetrics")
	procGetModuleHandleW     = kernel32.NewProc("GetModuleHandleW")
	procGetForegroundWindow  = user32.NewProc("GetForegroundWindow")
	procGetFocus             = user32.NewProc("GetFocus")
	procSendInput            = user32.NewProc("SendInput")
	procKeybd_event          = user32.NewProc("keybd_event")

	// Clipboard
	procOpenClipboard      = user32.NewProc("OpenClipboard")
	procCloseClipboard     = user32.NewProc("CloseClipboard")
	procEmptyClipboard     = user32.NewProc("EmptyClipboard")
	procSetClipboardData   = user32.NewProc("SetClipboardData")
	procGetClipboardData   = user32.NewProc("GetClipboardData")
	procGlobalAlloc        = kernel32.NewProc("GlobalAlloc")
	procGlobalLock         = kernel32.NewProc("GlobalLock")
	procGlobalUnlock       = kernel32.NewProc("GlobalUnlock")
	procGlobalFree         = kernel32.NewProc("GlobalFree")
	procGlobalSize         = kernel32.NewProc("GlobalSize")
	procGetLastError       = kernel32.NewProc("GetLastError")
)

const (
	WS_POPUP       = 0x80000000
	WS_VISIBLE     = 0x10000000
	WS_EX_TOOLWINDOW = 0x00000080
	WS_EX_TOPMOST    = 0x00000008
	WS_EX_NOACTIVATE = 0x08000000
	WS_EX_LAYERED    = 0x00080000

	WM_DESTROY      = 0x0002
	WM_PAINT        = 0x000F
	WM_HOTKEY       = 0x0312
	WM_USER         = 0x0400
	WM_SHOW_OVERLAY  = WM_USER + 101

	WM_HIDE_OVERLAY  = WM_USER + 102

	WM_ERASEBKGND   = 0x0014
	WM_NCHITTEST    = 0x0084

	MOD_ALT = 1

	TRANSPARENT       = 1
	DT_CENTER         = 0x00000001
	DT_VCENTER        = 0x00000004
	DT_WORDBREAK      = 0x00000010
	DT_END_ELLIPSIS   = 0x00008000

	SW_HIDE = 0
	SW_SHOW = 5
	SWP_NOACTIVATE = 0x0010
	HWND_TOPMOST   = ^uintptr(0)

	INPUT_KEYBOARD    = 1
	KEYEVENTF_KEYUP   = 2
	KEYEVENTF_UNICODE = 4

	CF_UNICODETEXT = 13
	GMEM_MOVEABLE  = 0x0002
	GMEM_ZEROINIT  = 0x0040

	VK_CONTROL  = 0x11
	VK_V        = 0x56

	HTTRANSPARENT = -1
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
	HDC     uintptr
	FErase  int32
	RcPaint RECT
	_       [32]byte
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

type App struct {
	instance    uintptr
	hwnd        uintptr
	overHwnd    uintptr
	hwndFont    uintptr
	hotkeyID    int
	mu          sync.Mutex
	recording   bool
	currentText string
	onStart     func()
	onStop      func()
	onTextUpdate func(string)
}

var (
	hotkeyCfg struct {
		Key     string
		Mod     uintptr
		Vk      uintptr
		enabled bool
	}
)

func NewApp() *App { return &App{hotkeyID: 1} }
func (a *App) OnStart(fn func())            { a.onStart = fn }
func (a *App) OnStop(fn func())             { a.onStop = fn }
func (a *App) OnTextUpdate(fn func(string)) { a.onTextUpdate = fn }

func init() {
	hotkeyCfg.Key = "Alt+H"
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
		case "F1": vk = 0x70
		case "F2": vk = 0x71
		case "F3": vk = 0x72
		case "F4": vk = 0x73
		case "F5": vk = 0x74
		case "F6": vk = 0x75
		case "F7": vk = 0x76
		case "F8": vk = 0x77
		case "F9": vk = 0x78
		case "F10": vk = 0x79
		case "F11": vk = 0x7A
		case "F12": vk = 0x7B
		case "SPACE": vk = 0x20
		case "ENTER": vk = 0x0D
		case "TAB": vk = 0x09
		case "ESC", "ESCAPE": vk = 0x1B
		case "BACK": vk = 0x08
		case "DEL", "DELETE": vk = 0x2E
		case "HOME": vk = 0x24
		case "END": vk = 0x23
		case "PGUP": vk = 0x21
		case "PGDN": vk = 0x22
		case "LEFT": vk = 0x25
		case "RIGHT": vk = 0x27
		case "UP": vk = 0x26
		case "DOWN": vk = 0x28
		default:
			return 0, 0, "", fmt.Errorf("unknown key: %s", key)
		}
	}
	name = s
	return
}
func LoadHotkeyConfig() {
	data, err := os.ReadFile("config.json")
	if err != nil {
		os.WriteFile("config.json", []byte("{\"hotkey\":\"Alt+H\"}"), 0644)
		return
	}
	var cfg struct {
		Hotkey string `json:"hotkey"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil || cfg.Hotkey == "" {
		return
	}
	mod, vk, name, err := ParseHotkey(cfg.Hotkey)
	if err != nil {
		log.Printf("[CONFIG] bad hotkey %q: %v", cfg.Hotkey, err)
		return
	}
	hotkeyCfg.Key = name
	hotkeyCfg.Mod = mod
	hotkeyCfg.Vk = vk
	hotkeyCfg.enabled = true
	log.Printf("[CONFIG] Hotkey: %s", name)
}


// ---- UI ----

func (a *App) Run() error {
	instance, _, _ := procGetModuleHandleW.Call(0)
	a.instance = instance

	clsName := utf16Ptr("DoubaoIMEMsgWindow")
	wc := WNDCLASSEX{
		Size:     uint32(unsafe.Sizeof(WNDCLASSEX{})),
		WndProc:  syscall.NewCallback(a.wndProc),
		Instance: instance,
		Background: 6,
		ClassName: clsName,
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

	LoadHotkeyConfig()
	a.registerHotkeyWithFallback(hwnd)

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

	for _, hk := range []struct{ mod, vk uintptr; name string }{
		{MOD_ALT, 0x48, "Alt+H"},
		{MOD_ALT | 4, 0x48, "Alt+Shift+H"},
		{2, 0x48, "Ctrl+Alt+H"},
	} {
		r1, _, _ := procRegisterHotKey.Call(hwnd, uintptr(a.hotkeyID), hk.mod, hk.vk)
		if r1 != 0 {
			log.Printf("[HOTKEY] %s ready", hk.name)
			return
		}
	}
	log.Printf("[ERROR] Could not register any hotkey!")
}

func (a *App) wndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case WM_HOTKEY:
		a.mu.Lock()
		rec := a.recording
		a.recording = !rec
		a.mu.Unlock()
		if rec {
			if a.onStop != nil { go a.onStop() }
		} else {
			if a.onStart != nil { go a.onStart() }
		}
		return 0
	case WM_SHOW_OVERLAY:
		a.createOverlayWindow()
		return 0
	case WM_HIDE_OVERLAY:
		a.destroyOverlay()
		return 0
	case WM_DESTROY:
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

// ---- Overlay ----

func (a *App) createOverlayWindow() {
	a.mu.Lock()
	text := a.currentText
	a.mu.Unlock()
	if text == "" {
		text = "🎤"
	}

	if a.overHwnd != 0 {
		a.refreshOverlay()
		procShowWindow.Call(a.overHwnd, SW_SHOW)
		procSetWindowPos.Call(a.overHwnd, HWND_TOPMOST, 0, 0, 0, 0, SWP_NOACTIVATE|0x0001|0x0002)
		return
	}

	screenW := int32(getSystemMetrics(0))
	screenH := int32(getSystemMetrics(1))
	winW, winH := int32(420), int32(200)
	winX := (screenW - winW) / 2
	winY := screenH - winH - 80

	fh := int32(-24)
	fontHwnd, _, _ := procCreateFontW.Call(uintptr(fh), 0, 0, 0, 700, 0, 0, 0,
		0x86, 0, 0, 0, 0,
		uintptr(unsafe.Pointer(utf16Ptr("Microsoft YaHei UI"))))
	if fontHwnd != 0 {
		a.hwndFont = fontHwnd
	}

	hwnd, _, _ := procCreateWindowExW.Call(
		uintptr(WS_EX_TOOLWINDOW|WS_EX_TOPMOST|WS_EX_NOACTIVATE|WS_EX_LAYERED),
		uintptr(unsafe.Pointer(utf16Ptr("DoubaoIMEOverlay"))),
		uintptr(unsafe.Pointer(utf16Ptr(text))),
		uintptr(WS_POPUP|WS_VISIBLE),
		uintptr(winX), uintptr(winY), uintptr(winW), uintptr(winH),
		0, 0, a.instance, 0)
	if hwnd == 0 {
		return
	}
	a.overHwnd = hwnd
	user32.NewProc("SetLayeredWindowAttributes").Call(hwnd, 0, 0xDC, 0x00000002)
	procSetWindowPos.Call(hwnd, HWND_TOPMOST, uintptr(winX), uintptr(winY), uintptr(winW), uintptr(winH), SWP_NOACTIVATE)
	procShowWindow.Call(hwnd, SW_SHOW)
}

func (a *App) ShowOverlay(text string) {
	a.mu.Lock()
	a.currentText = text
	a.mu.Unlock()
	procPostMessageW.Call(a.hwnd, WM_SHOW_OVERLAY, 0, 0)
}

func (a *App) ResetRecording() {
	a.mu.Lock()
	a.recording = false
	a.mu.Unlock()
}

func (a *App) HideOverlay() {
	procPostMessageW.Call(a.hwnd, WM_HIDE_OVERLAY, 0, 0)
}

func (a *App) destroyOverlay() {
	if a.overHwnd != 0 {
		procDestroyWindow.Call(a.overHwnd)
		a.overHwnd = 0
	}
}

func (a *App) SetOverlayText(text string) {
	a.mu.Lock()
	a.currentText = text
	a.mu.Unlock()
	if a.overHwnd != 0 {
		a.refreshOverlay()
	}
}

func (a *App) AddFinalLine(text string) {
	// Same as SetOverlayText - just show latest text
	a.mu.Lock()
	a.currentText = text
	a.mu.Unlock()
	if a.overHwnd != 0 {
		a.refreshOverlay()
	}
}

func (a *App) refreshOverlay() {
	a.mu.Lock()
	text := a.currentText
	a.mu.Unlock()
	if text == "" {
		text = "🎤"
	}
	procSetWindowTextW.Call(a.overHwnd, uintptr(unsafe.Pointer(utf16Ptr(text))))
	procInvalidateRect.Call(a.overHwnd, 0, 1)
}

func (a *App) overlayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case WM_PAINT:
		var ps PAINTSTRUCT
		hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if hdc == 0 { return 0 }
		a.drawOverlay(hdc, hwnd)
		procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case WM_ERASEBKGND:
		return 1
	case WM_NCHITTEST:
		return ^uintptr(0) // HTTRANSPARENT = -1
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func (a *App) drawOverlay(hdc, hwnd uintptr) {
	var rect RECT
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rect)))

	bg, _, _ := procCreateSolidBrush.Call(0x00222233)
	if bg != 0 { procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rect)), bg); procDeleteObject.Call(bg) }
	abr, _, _ := procCreateSolidBrush.Call(0x003386FF)
	if abr != 0 { var tr RECT = rect; tr.Bottom = tr.Top + 3; procFillRect.Call(hdc, uintptr(unsafe.Pointer(&tr)), abr); procDeleteObject.Call(abr) }

	procSetBkMode.Call(hdc, TRANSPARENT)
	procSetTextColor.Call(hdc, 0x00FFFFFF)
	if a.hwndFont != 0 { procSelectObject.Call(hdc, a.hwndFont) }

	a.mu.Lock()
	text := a.currentText
	a.mu.Unlock()
	if text == "" { text = "🎤 录音中..." }

	var dr RECT = rect
	dr.Left += 12; dr.Right -= 12; dr.Top += 8; dr.Bottom -= 8
	tp := utf16Ptr(text)
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(tp)), uintptr(len([]rune(text))),
		uintptr(unsafe.Pointer(&dr)),
		DT_CENTER|DT_VCENTER|DT_WORDBREAK|DT_END_ELLIPSIS)
}

func GetForegroundWindow() uintptr {
	h, _, _ := procGetForegroundWindow.Call()
	return h
}

// ---- Clipboard + Paste ----

func SendTextViaClipboard(text string) error {
	if text == "" { return nil }

	savedText := ""
	hadClipboard := false
	if r, _, _ := procOpenClipboard.Call(0); r != 0 {
		hadClipboard = true
		hData, _, _ := procGetClipboardData.Call(CF_UNICODETEXT)
		if hData != 0 {
			pData, _, _ := procGlobalLock.Call(hData)
			if pData != 0 {
				size, _, _ := procGlobalSize.Call(hData)
				if size != 0 {
					raw := (*[1 << 20]byte)(unsafe.Pointer(pData))[:size:size]
					nullIdx := 0
					for nullIdx < len(raw)-1 && !(raw[nullIdx] == 0 && raw[nullIdx+1] == 0) {
						nullIdx += 2
					}
					if nullIdx > 0 {
						savedText = string(utf16.Decode(unsafe.Slice((*uint16)(unsafe.Pointer(&raw[0])), nullIdx/2)))
					}
				}
				procGlobalUnlock.Call(hData)
			}
		}
		procCloseClipboard.Call()
	}

	utf16 := utf16Encode(text)
	bufSize := len(utf16) * 2
	hMem, _, _ := procGlobalAlloc.Call(GMEM_MOVEABLE|GMEM_ZEROINIT, uintptr(bufSize))
	if hMem == 0 { return fmt.Errorf("GlobalAlloc failed") }
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 { procGlobalFree.Call(hMem); return fmt.Errorf("GlobalLock failed") }
	src := (*[1 << 20]byte)(unsafe.Pointer(&utf16[0]))[:bufSize]
	dst := (*[1 << 20]byte)(unsafe.Pointer(ptr))[:bufSize]
	copy(dst, src)
	procGlobalUnlock.Call(hMem)

	if r, _, _ := procOpenClipboard.Call(0); r == 0 { procGlobalFree.Call(hMem); return fmt.Errorf("OpenClipboard") }
	procEmptyClipboard.Call()
	procSetClipboardData.Call(CF_UNICODETEXT, hMem)
	procCloseClipboard.Call()

	pasteToForeground()
	time.Sleep(100 * time.Millisecond)

	if hadClipboard && savedText != "" {
		if r, _, _ := procOpenClipboard.Call(0); r != 0 {
			procEmptyClipboard.Call()
			utf16 := utf16Encode(savedText)
			bufSize := len(utf16) * 2
			hMem, _, _ := procGlobalAlloc.Call(GMEM_MOVEABLE|GMEM_ZEROINIT, uintptr(bufSize))
			if hMem != 0 {
				ptr, _, _ := procGlobalLock.Call(hMem)
				if ptr != 0 {
					src := (*[1 << 20]byte)(unsafe.Pointer(&utf16[0]))[:bufSize]
					dst := (*[1 << 20]byte)(unsafe.Pointer(ptr))[:bufSize]
					copy(dst, src)
					procGlobalUnlock.Call(hMem)
				}
				procSetClipboardData.Call(CF_UNICODETEXT, hMem)
			}
			procCloseClipboard.Call()
		}
	}
	return nil
}

func pasteToForeground() {
	inputs := makeInputCtrlV()
	sent, _, _ := procSendInput.Call(4, uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(INPUT{}))
	if sent != 0 { return }

	procKeybd_event.Call(VK_CONTROL, 0, 0, 0)
	procKeybd_event.Call(VK_V, 0, 0, 0)
	time.Sleep(10 * time.Millisecond)
	procKeybd_event.Call(VK_V, 0, KEYEVENTF_KEYUP, 0)
	procKeybd_event.Call(VK_CONTROL, 0, KEYEVENTF_KEYUP, 0)
}

func makeInputCtrlV() [4]INPUT {
	var inputs [4]INPUT
	inputs[0].Type = INPUT_KEYBOARD; inputs[0].U.Ki.WVk = VK_CONTROL
	inputs[1].Type = INPUT_KEYBOARD; inputs[1].U.Ki.WVk = VK_V
	inputs[2].Type = INPUT_KEYBOARD; inputs[2].U.Ki.WVk = VK_V; inputs[2].U.Ki.DwFlags = KEYEVENTF_KEYUP
	inputs[3].Type = INPUT_KEYBOARD; inputs[3].U.Ki.WVk = VK_CONTROL; inputs[3].U.Ki.DwFlags = KEYEVENTF_KEYUP
	return inputs
}

func SendTextViaUnicode(text string) {
	for _, r := range []rune(text) {
		inp := INPUT{Type: INPUT_KEYBOARD}
		inp.U.Ki.WScan = uint16(r)
		inp.U.Ki.DwFlags = KEYEVENTF_UNICODE
		procSendInput.Call(1, uintptr(unsafe.Pointer(&inp)), unsafe.Sizeof(INPUT{}))
		inp.U.Ki.DwFlags = KEYEVENTF_UNICODE | KEYEVENTF_KEYUP
		procSendInput.Call(1, uintptr(unsafe.Pointer(&inp)), unsafe.Sizeof(INPUT{}))
	}
}

func SendText(text string) {
	if text == "" { return }
	log.Printf("[SEND] %s", text)
	if err := SendTextViaClipboard(text); err != nil {
		SendTextViaUnicode(text)
	}
}

// ---- Utilities ----

func getSystemMetrics(idx int) int {
	r, _, _ := procGetSystemMetrics.Call(uintptr(idx))
	return int(r)
}

func getLastError() int {
	r, _, _ := procGetLastError.Call()
	return int(r)
}

func utf16Ptr(s string) *uint16 {
	return syscall.StringToUTF16Ptr(s)
}
func utf16Encode(s string) []uint16 {
	return syscall.StringToUTF16(s)
}
