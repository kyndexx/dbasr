//go:build windows

package tray

import (
	"fmt"
	"log"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"online_asr_go/internal/core/config"
	"online_asr_go/internal/platform/windows/mic"
	"online_asr_go/internal/platform/windows/store"
)

const settingsWindowClass = "DoubaoIMESettingsWindow"

const (
	settingsHitNone = iota
	settingsHitHotkey
	settingsHitToggle
	settingsHitClose
	settingsHitDone
	settingsHitSubHotkey
	settingsHitFontMinus
	settingsHitFontPlus
	settingsHitLinesMinus
	settingsHitLinesPlus
	settingsHitOpacityMinus
	settingsHitOpacityPlus
	settingsHitWidthMinus
	settingsHitWidthPlus
	settingsHitClickThrough
	settingsHitLocked
	settingsHitResetPos
	settingsHitTranslateToChinese
	settingsHitFloatingBall
	settingsHitDictMicRow
	settingsHitSubAudioRow
	settingsHitSubAudioSwitch
	settingsHitSubAudioRefresh
	settingsHitBack
)

// settingsHitSubItemBase 以上的命中值表示设备子页列表项：settingsHitSubItemBase + 索引。
const settingsHitSubItemBase = 1000

const (
	settingsStatusNeutral = iota
	settingsStatusSuccess
	settingsStatusError
)

const (
	settingsCSVRedraw    = 0x0001
	settingsCSHRedraw    = 0x0002
	settingsHTClient     = 1
	settingsHTCaption    = 2
	settingsTMELeave     = 0x0002
	settingsVKEscape     = 0x1B
	settingsVKReturn     = 0x0D
	settingsVKNavUp      = 0x26
	settingsVKNavDown    = 0x28
	settingsVKNavHome    = 0x24
	settingsVKNavEnd     = 0x23
	settingsVKNavPrior   = 0x21
	settingsVKNavNext    = 0x22
	settingsIDCArrow     = 32512
	settingsIDCHand      = 32649
	settingsMBOK         = 0x00000000
	settingsMBIconWarn   = 0x00000030
	settingsMBInfo       = 0x00000040
	settingsMBSetForgr   = 0x00010000
	settingsSWPNoZOrder  = 0x0004
	settingsSWPNoAct     = 0x0010
	settingsSWPNoSize    = 0x0001
	settingsSWPNoMove    = 0x0002
	settingsClassAlready = 1410
	settingsShow         = 5

	settingsWSPopup       = 0x80000000
	settingsWSExToolWin   = 0x00000080
	settingsModAlt        = 1
	settingsTransparent   = 1
	settingsNullPenStock  = 8
	settingsSRCCOPY       = 0x00CC0020
	settingsDTLeft        = 0x00000000
	settingsDTCenter      = 0x00000001
	settingsDTRight       = 0x00000002
	settingsDTVCenter     = 0x00000004
	settingsDTWordBreak   = 0x00000010
	settingsDTSingleLine  = 0x00000020
	settingsDTEndEllipsis = 0x00008000
	settingsDTNoPrefix    = 0x00000800

	settingsDWMCornerPref = 33
	settingsDWMRound      = 2
	settingsMonDefault    = 2
	settingsMonPrimary    = 1

	settingsWMClose         = 0x0010
	settingsWMPaint         = 0x000F
	settingsWMEraseBkgnd    = 0x0014
	settingsWMSetCursor     = 0x0020
	settingsWMNCHitTest     = 0x0084
	settingsWMKeyDown       = 0x0100
	settingsWMChar          = 0x0102
	settingsWMSysKeyDown    = 0x0104
	settingsWMSysChar       = 0x0106
	settingsWMMouseMove     = 0x0200
	settingsWMLButtonDown   = 0x0201
	settingsWMLButtonUp     = 0x0202
	settingsWMMouseWheel    = 0x020A
	settingsWMCaptureChange = 0x0215
	settingsWMMouseLeave    = 0x02A3
	settingsWMDPICHanged    = 0x02E0
	settingsWMDestroy       = 0x0002
)

var (
	settingsUser32   = syscall.NewLazyDLL("user32.dll")
	settingsGdi32    = syscall.NewLazyDLL("gdi32.dll")
	settingsDwmapi   = syscall.NewLazyDLL("dwmapi.dll")
	settingsKernel32 = syscall.NewLazyDLL("kernel32.dll")

	procSettingsCreateWindowExW     = settingsUser32.NewProc("CreateWindowExW")
	procSettingsDefWindowProcW      = settingsUser32.NewProc("DefWindowProcW")
	procSettingsDestroyWindow       = settingsUser32.NewProc("DestroyWindow")
	procSettingsRegisterClassExW    = settingsUser32.NewProc("RegisterClassExW")
	procSettingsGetMessageW         = settingsUser32.NewProc("GetMessageW")
	procSettingsTranslateMessage    = settingsUser32.NewProc("TranslateMessage")
	procSettingsDispatchMessageW    = settingsUser32.NewProc("DispatchMessageW")
	procSettingsPostQuitMessage     = settingsUser32.NewProc("PostQuitMessage")
	procSettingsRegisterHotKey      = settingsUser32.NewProc("RegisterHotKey")
	procSettingsUnregisterHotKey    = settingsUser32.NewProc("UnregisterHotKey")
	procSettingsSetWindowPos        = settingsUser32.NewProc("SetWindowPos")
	procSettingsShowWindow          = settingsUser32.NewProc("ShowWindow")
	procSettingsBeginPaint          = settingsUser32.NewProc("BeginPaint")
	procSettingsEndPaint            = settingsUser32.NewProc("EndPaint")
	procSettingsGetClientRect       = settingsUser32.NewProc("GetClientRect")
	procSettingsInvalidateRect      = settingsUser32.NewProc("InvalidateRect")
	procSettingsSetForegroundWindow = settingsUser32.NewProc("SetForegroundWindow")
	procSettingsGetForegroundWindow = settingsUser32.NewProc("GetForegroundWindow")
	procSettingsGetWindowThreadPID  = settingsUser32.NewProc("GetWindowThreadProcessId")
	procSettingsAttachThreadInput   = settingsUser32.NewProc("AttachThreadInput")
	procSettingsGetCursorPos        = settingsUser32.NewProc("GetCursorPos")
	procSettingsGetSystemMetrics    = settingsUser32.NewProc("GetSystemMetrics")
	procSettingsGetAsyncKeyState    = settingsUser32.NewProc("GetAsyncKeyState")
	procSettingsGetKeyState         = settingsUser32.NewProc("GetKeyState")
	procSettingsMessageBoxW         = settingsUser32.NewProc("MessageBoxW")
	procSettingsMonitorFromWindow   = settingsUser32.NewProc("MonitorFromWindow")
	procSettingsMonitorFromPoint    = settingsUser32.NewProc("MonitorFromPoint")
	procSettingsGetMonitorInfoW     = settingsUser32.NewProc("GetMonitorInfoW")
	procSettingsSetWindowRgn        = settingsUser32.NewProc("SetWindowRgn")
	procSettingsSetFocus            = settingsUser32.NewProc("SetFocus")
	procSettingsLoadCursorW         = settingsUser32.NewProc("LoadCursorW")
	procSettingsSetCursor           = settingsUser32.NewProc("SetCursor")
	procSettingsSetCapture          = settingsUser32.NewProc("SetCapture")
	procSettingsReleaseCapture      = settingsUser32.NewProc("ReleaseCapture")
	procSettingsTrackMouseEvent     = settingsUser32.NewProc("TrackMouseEvent")
	procSettingsScreenToClient      = settingsUser32.NewProc("ScreenToClient")
	procSettingsFillRect            = settingsUser32.NewProc("FillRect")
	procSettingsDrawTextW           = settingsUser32.NewProc("DrawTextW")

	procSettingsCreateSolidBrush    = settingsGdi32.NewProc("CreateSolidBrush")
	procSettingsDeleteObject        = settingsGdi32.NewProc("DeleteObject")
	procSettingsSetBkMode           = settingsGdi32.NewProc("SetBkMode")
	procSettingsSetTextColor        = settingsGdi32.NewProc("SetTextColor")
	procSettingsCreateFontW         = settingsGdi32.NewProc("CreateFontW")
	procSettingsSelectObject        = settingsGdi32.NewProc("SelectObject")
	procSettingsCreateCompatibleDC  = settingsGdi32.NewProc("CreateCompatibleDC")
	procSettingsCreateCompatibleBmp = settingsGdi32.NewProc("CreateCompatibleBitmap")
	procSettingsBitBlt              = settingsGdi32.NewProc("BitBlt")
	procSettingsDeleteDC            = settingsGdi32.NewProc("DeleteDC")
	procSettingsGetStockObject      = settingsGdi32.NewProc("GetStockObject")
	procSettingsEllipse             = settingsGdi32.NewProc("Ellipse")
	procSettingsCreateRoundRectRgn  = settingsGdi32.NewProc("CreateRoundRectRgn")
	procSettingsRoundRect           = settingsGdi32.NewProc("RoundRect")
	procSettingsCreatePen           = settingsGdi32.NewProc("CreatePen")

	procSettingsDwmSetWindowAttribute = settingsDwmapi.NewProc("DwmSetWindowAttribute")
	procSettingsGetModuleHandleW      = settingsKernel32.NewProc("GetModuleHandleW")
	procSettingsGetCurrentThreadId    = settingsKernel32.NewProc("GetCurrentThreadId")

	settingsWndProcAddr     uintptr
	settingsClassRegistered bool
	activeSettings          *settingsState
)

type settingsRECT struct {
	Left, Top, Right, Bottom int32
}

type settingsPOINT struct {
	X, Y int32
}

type settingsPAINTSTRUCT struct {
	HDC         uintptr
	FErase      int32
	RcPaint     settingsRECT
	FRestore    int32
	FIncUpdate  int32
	RGBReserved [32]byte
}

type settingsMSG struct {
	HWND    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      settingsPOINT
}

type settingsWNDCLASSEX struct {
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

type settingsMONITORINFO struct {
	CbSize    uint32
	RcMonitor settingsRECT
	RcWork    settingsRECT
	DwFlags   uint32
}

type settingsTrackMouseData struct {
	CbSize    uint32
	DwFlags   uint32
	HwndTrack uintptr
	HoverTime uint32
}

type settingsStepperLayout struct {
	label settingsRECT
	minus settingsRECT
	val   settingsRECT
	plus  settingsRECT
}

type settingsLayout struct {
	w, h            int32
	title           settingsRECT
	closeBtn        settingsRECT
	dictHotkeyLbl   settingsRECT
	dictHotkeyBtn   settingsRECT
	subHotkeyLbl    settingsRECT
	subHotkeyBtn    settingsRECT
	hint            settingsRECT
	divider1Y       int32
	subTitle        settingsRECT
	fontStep        settingsStepperLayout
	linesStep       settingsStepperLayout
	opacityStep     settingsStepperLayout
	widthStep       settingsStepperLayout
	clickLbl        settingsRECT
	clickToggle     settingsRECT
	lockLbl         settingsRECT
	lockToggle      settingsRECT
	posLbl          settingsRECT
	posResetBtn     settingsRECT
	translateLbl    settingsRECT
	translateDesc   settingsRECT
	translateToggle settingsRECT
	divider2Y       int32
	langLbl         settingsRECT
	langNote        settingsRECT
	divider3Y       int32
	audioTitle      settingsRECT
	dictMicRow      settingsRECT
	subAudioRow     settingsRECT
	divider4Y       int32
	autoLbl         settingsRECT
	autoDesc        settingsRECT
	autoToggle      settingsRECT
	ballLbl         settingsRECT
	ballDesc        settingsRECT
	ballToggle      settingsRECT
	divider5Y       int32
	status          settingsRECT
	doneBtn         settingsRECT
	escHint         settingsRECT
}

type settingsState struct {
	app  *App
	hwnd uintptr
	dpi  int

	fontTitle    uintptr
	fontSection  uintptr
	fontBody     uintptr
	fontBodyBold uintptr
	fontSmall    uintptr
	fontKey      uintptr
	fonts        []uintptr

	brBg             uintptr
	brSurface        uintptr
	brSurfaceHover   uintptr
	brSurfacePressed uintptr
	brRecordingBg    uintptr
	brBorder         uintptr
	brDivider        uintptr
	brAccent         uintptr
	brAccentHover    uintptr
	brAccentPressed  uintptr
	brToggleOff      uintptr
	brToggleOffHover uintptr
	brToggleOffDown  uintptr
	brCloseHover     uintptr
	brKnobOn         uintptr
	brKnobOff        uintptr
	brKnobOnHover    uintptr
	brSuccess        uintptr
	brError          uintptr
	brSelected       uintptr
	brScrollThumb    uintptr
	brushes          []uintptr

	penBorder uintptr
	penAccent uintptr
	pens      []uintptr
	nullPen   uintptr

	memDC     uintptr
	memBmp    uintptr
	memOldBmp uintptr
	memW      int32
	memH      int32

	cursorArrow uintptr
	cursorHand  uintptr

	recording    bool
	recordingSub bool
	subCfg       config.SubtitleConfig
	subInputName string
	dictMicName  string
	autoEnabled  bool
	ballCfg      config.FloatingBallConfig
	ballEnabled  bool
	hover        int
	pressed      int
	tracking     bool
	captured     bool
	status       string
	statusLevel  int

	// 设置窗口内当前页面与设备子页状态（仅 UI 线程访问）
	page             int
	audioItems       []settingsAudioOption
	audioCurrentIdx  int
	audioCurrentName string
	audioSelected    int
	audioScroll      int
	audioDevicesErr  error
	subStatus        string
	subStatusLevel   int
	subAudio         subtitleAudioState
}

func settingsScale(dpi int, v int32) int32 {
	if dpi < 96 {
		dpi = 96
	}
	return int32(float64(v)*float64(dpi)/96.0 + 0.5)
}

func (s *settingsState) scale(v int32) int32 {
	return settingsScale(s.dpi, v)
}

func (s *settingsState) stepperLayout(x, y, colW int32) settingsStepperLayout {
	h := s.scale(30)
	btnW := s.scale(26)
	valW := s.scale(62)
	gap := s.scale(4)
	plus := settingsRECT{Left: x + colW - btnW, Top: y, Right: x + colW, Bottom: y + h}
	val := settingsRECT{Left: plus.Left - gap - valW, Top: y, Right: plus.Left - gap, Bottom: y + h}
	minus := settingsRECT{Left: val.Left - gap - btnW, Top: y, Right: val.Left - gap, Bottom: y + h}
	label := settingsRECT{Left: x, Top: y, Right: minus.Left - s.scale(6), Bottom: y + h}
	return settingsStepperLayout{label: label, minus: minus, val: val, plus: plus}
}

func (s *settingsState) layout() settingsLayout {
	w := s.scale(520)
	h := s.scale(710)
	pad := s.scale(24)
	contentW := w - 2*pad
	colGap := s.scale(12)
	colW := (contentW - colGap) / 2
	leftX := pad
	rightX := pad + colW + colGap

	titleTop := s.scale(14)
	titleH := s.scale(28)
	closeSize := s.scale(32)
	closeTop := s.scale(12)

	hkLblTop := s.scale(48)
	hkLblH := s.scale(18)
	hkTop := s.scale(66)
	hkH := s.scale(42)
	hintTop := s.scale(114)
	hintH := s.scale(16)
	divider1Y := s.scale(136)

	subTitleTop := s.scale(146)
	subTitleH := s.scale(18)
	row1Y := s.scale(166)
	row2Y := s.scale(198)
	toggleTop := s.scale(234)
	toggleRowH := s.scale(30)
	toggleW := s.scale(44)
	toggleH := s.scale(24)
	toggleY := toggleTop + (toggleRowH-toggleH)/2
	posTop := s.scale(268)
	posH := s.scale(28)
	resetW := s.scale(132)

	translateTop := s.scale(304)
	translateLblH := s.scale(20)
	translateDescH := s.scale(18)
	translateRowH := translateLblH + translateDescH
	translateToggleW := s.scale(44)
	translateToggleH := s.scale(24)
	translateToggleTop := translateTop + (translateRowH-translateToggleH)/2
	divider2Y := s.scale(352)

	langLblTop := s.scale(362)
	langLblH := s.scale(18)
	langNoteTop := s.scale(382)
	langNoteH := s.scale(38)
	divider3Y := s.scale(430)

	audioTitleTop := s.scale(440)
	audioTitleH := s.scale(18)
	audioRowH := s.scale(40)
	dictMicRowTop := s.scale(464)
	subAudioRowTop := dictMicRowTop + audioRowH + s.scale(6)
	divider4Y := s.scale(560)

	autoTop := s.scale(570)
	autoToggleW := s.scale(52)
	autoToggleH := s.scale(28)
	autoToggleTop := s.scale(572)
	toggleTextGap := s.scale(12)
	autoToggleX := leftX + colW - autoToggleW
	ballToggleX := rightX + colW - autoToggleW
	divider5Y := s.scale(616)

	statusTop := s.scale(622)
	statusH := s.scale(24)
	doneW := s.scale(96)
	doneH := s.scale(38)
	doneTop := s.scale(652)

	return settingsLayout{
		w:             w,
		h:             h,
		title:         settingsRECT{Left: pad, Top: titleTop, Right: s.scale(280), Bottom: titleTop + titleH},
		closeBtn:      settingsRECT{Left: w - s.scale(22) - closeSize, Top: closeTop, Right: w - s.scale(22), Bottom: closeTop + closeSize},
		dictHotkeyLbl: settingsRECT{Left: leftX, Top: hkLblTop, Right: leftX + colW, Bottom: hkLblTop + hkLblH},
		dictHotkeyBtn: settingsRECT{Left: leftX, Top: hkTop, Right: leftX + colW, Bottom: hkTop + hkH},
		subHotkeyLbl:  settingsRECT{Left: rightX, Top: hkLblTop, Right: rightX + colW, Bottom: hkLblTop + hkLblH},
		subHotkeyBtn:  settingsRECT{Left: rightX, Top: hkTop, Right: rightX + colW, Bottom: hkTop + hkH},
		hint:          settingsRECT{Left: pad, Top: hintTop, Right: w - pad, Bottom: hintTop + hintH},
		divider1Y:     divider1Y,
		subTitle:      settingsRECT{Left: pad, Top: subTitleTop, Right: w - pad, Bottom: subTitleTop + subTitleH},
		fontStep:      s.stepperLayout(leftX, row1Y, colW),
		linesStep:     s.stepperLayout(rightX, row1Y, colW),
		opacityStep:   s.stepperLayout(leftX, row2Y, colW),
		widthStep:     s.stepperLayout(rightX, row2Y, colW),
		clickLbl:      settingsRECT{Left: leftX, Top: toggleTop, Right: leftX + colW - toggleW - s.scale(8), Bottom: toggleTop + toggleRowH},
		clickToggle:   settingsRECT{Left: leftX + colW - toggleW, Top: toggleY, Right: leftX + colW, Bottom: toggleY + toggleH},
		lockLbl:       settingsRECT{Left: rightX, Top: toggleTop, Right: rightX + colW - toggleW - s.scale(8), Bottom: toggleTop + toggleRowH},
		lockToggle:    settingsRECT{Left: rightX + colW - toggleW, Top: toggleY, Right: rightX + colW, Bottom: toggleY + toggleH},
		posLbl:        settingsRECT{Left: leftX, Top: posTop, Right: w - pad - resetW - s.scale(10), Bottom: posTop + posH},
		posResetBtn:   settingsRECT{Left: w - pad - resetW, Top: posTop, Right: w - pad, Bottom: posTop + posH},
		translateLbl:  settingsRECT{Left: pad, Top: translateTop, Right: w - pad - translateToggleW - s.scale(12), Bottom: translateTop + translateLblH},
		translateDesc: settingsRECT{Left: pad, Top: translateTop + translateLblH, Right: w - pad - translateToggleW - s.scale(12), Bottom: translateTop + translateRowH},
		translateToggle: settingsRECT{
			Left:   w - pad - translateToggleW,
			Top:    translateToggleTop,
			Right:  w - pad,
			Bottom: translateToggleTop + translateToggleH,
		},
		divider2Y:   divider2Y,
		langLbl:     settingsRECT{Left: pad, Top: langLblTop, Right: w - pad, Bottom: langLblTop + langLblH},
		langNote:    settingsRECT{Left: pad, Top: langNoteTop, Right: w - pad, Bottom: langNoteTop + langNoteH},
		divider3Y:   divider3Y,
		audioTitle:  settingsRECT{Left: pad, Top: audioTitleTop, Right: w - pad, Bottom: audioTitleTop + audioTitleH},
		dictMicRow:  settingsRECT{Left: pad, Top: dictMicRowTop, Right: w - pad, Bottom: dictMicRowTop + audioRowH},
		subAudioRow: settingsRECT{Left: pad, Top: subAudioRowTop, Right: w - pad, Bottom: subAudioRowTop + audioRowH},
		divider4Y:   divider4Y,
		autoLbl:     settingsRECT{Left: leftX, Top: autoTop, Right: autoToggleX - toggleTextGap, Bottom: autoTop + s.scale(20)},
		autoDesc:    settingsRECT{Left: leftX, Top: autoTop + s.scale(20), Right: autoToggleX - toggleTextGap, Bottom: autoTop + s.scale(38)},
		autoToggle:  settingsRECT{Left: autoToggleX, Top: autoToggleTop, Right: autoToggleX + autoToggleW, Bottom: autoToggleTop + autoToggleH},
		ballLbl:     settingsRECT{Left: rightX, Top: autoTop, Right: ballToggleX - toggleTextGap, Bottom: autoTop + s.scale(20)},
		ballDesc:    settingsRECT{Left: rightX, Top: autoTop + s.scale(20), Right: ballToggleX - toggleTextGap, Bottom: autoTop + s.scale(38)},
		ballToggle:  settingsRECT{Left: ballToggleX, Top: autoToggleTop, Right: ballToggleX + autoToggleW, Bottom: autoToggleTop + autoToggleH},
		divider5Y:   divider5Y,
		status:      settingsRECT{Left: pad, Top: statusTop, Right: w - pad, Bottom: statusTop + statusH},
		doneBtn:     settingsRECT{Left: w - pad - doneW, Top: doneTop, Right: w - pad, Bottom: doneTop + doneH},
		escHint:     settingsRECT{Left: pad, Top: doneTop, Right: w - pad - doneW - s.scale(8), Bottom: doneTop + doneH},
	}
}

func settingsContains(r settingsRECT, x, y int32) bool {
	return x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom
}

func settingsPointFromLParam(lParam uintptr) (int32, int32) {
	x := int32(int16(uint16(lParam & 0xffff)))
	y := int32(int16(uint16((lParam >> 16) & 0xffff)))
	return x, y
}

func settingsRGB(r, g, b byte) uintptr {
	return uintptr(r) | uintptr(g)<<8 | uintptr(b)<<16
}

func settingsUTF16Ptr(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		return nil
	}
	return p
}

func settingsFillRectBrush(hdc uintptr, r settingsRECT, brush uintptr) {
	if hdc == 0 || brush == 0 || r.Right <= r.Left || r.Bottom <= r.Top {
		return
	}
	procSettingsFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), brush)
}

func settingsFillEllipseBrush(hdc uintptr, cx, cy, d int32, brush, nullPen uintptr) {
	if hdc == 0 || brush == 0 || d <= 0 {
		return
	}
	r := settingsRECT{Left: cx - d/2, Top: cy - d/2, Right: cx - d/2 + d, Bottom: cy - d/2 + d}
	oldBrush, _, _ := procSettingsSelectObject.Call(hdc, brush)
	var oldPen uintptr
	if nullPen != 0 {
		oldPen, _, _ = procSettingsSelectObject.Call(hdc, nullPen)
	}
	procSettingsEllipse.Call(hdc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom))
	if oldBrush != 0 {
		procSettingsSelectObject.Call(hdc, oldBrush)
	}
	if oldPen != 0 {
		procSettingsSelectObject.Call(hdc, oldPen)
	}
}

func settingsDrawTextUnits(hdc uintptr, text string, r settingsRECT, flags uintptr) settingsRECT {
	if hdc == 0 || text == "" {
		return r
	}
	u := utf16.Encode([]rune(text))
	if len(u) == 0 {
		return r
	}
	procSettingsDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), uintptr(unsafe.Pointer(&r)), flags)
	return r
}

func settingsSystemMetrics(idx int) int {
	r, _, _ := procSettingsGetSystemMetrics.Call(uintptr(idx))
	return int(r)
}

func settingsShowMessage(title, text string, isError bool) {
	flags := uintptr(settingsMBOK | settingsMBIconWarn)
	if isError {
		flags = settingsMBOK | settingsMBIconWarn
	}
	t := settingsUTF16Ptr(text)
	cap := settingsUTF16Ptr(title)
	procSettingsMessageBoxW.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(cap)), flags)
}

// ---- GDI helpers ----

func (s *settingsState) addBrush(color uintptr) uintptr {
	h, _, _ := procSettingsCreateSolidBrush.Call(color)
	if h != 0 {
		s.brushes = append(s.brushes, h)
	}
	return h
}

func (s *settingsState) initPalette() {
	if s.nullPen == 0 {
		s.nullPen, _, _ = procSettingsGetStockObject.Call(settingsNullPenStock)
	}
	s.brBg = s.addBrush(settingsRGB(24, 27, 37))               // #181B25
	s.brSurface = s.addBrush(settingsRGB(32, 36, 52))          // #202434
	s.brSurfaceHover = s.addBrush(settingsRGB(40, 45, 65))     // #282D41
	s.brSurfacePressed = s.addBrush(settingsRGB(46, 52, 75))   // #2E344B
	s.brRecordingBg = s.addBrush(settingsRGB(34, 34, 56))      // #222238
	s.brBorder = s.addBrush(settingsRGB(52, 59, 82))           // #343B52
	s.brDivider = s.addBrush(settingsRGB(42, 48, 66))          // #2A3042
	s.brAccent = s.addBrush(settingsRGB(158, 140, 255))        // #9E8CFF
	s.brAccentHover = s.addBrush(settingsRGB(180, 166, 255))   // #B4A6FF
	s.brAccentPressed = s.addBrush(settingsRGB(134, 116, 230)) // #8674E6
	s.brToggleOff = s.addBrush(settingsRGB(48, 55, 77))        // #30374D
	s.brToggleOffHover = s.addBrush(settingsRGB(60, 68, 94))   // #3C445E
	s.brToggleOffDown = s.addBrush(settingsRGB(70, 78, 108))   // #464E6C
	s.brCloseHover = s.addBrush(settingsRGB(58, 40, 48))       // #3A2830
	s.brKnobOn = s.addBrush(settingsRGB(255, 255, 255))
	s.brKnobOff = s.addBrush(settingsRGB(196, 202, 220)) // #C4CADC
	s.brKnobOnHover = s.addBrush(settingsRGB(255, 255, 255))
	s.brSuccess = s.addBrush(settingsRGB(61, 220, 151)) // #3DDC97
	s.brError = s.addBrush(settingsRGB(255, 107, 107))  // #FF6B6B
	s.brSelected = s.addBrush(settingsRGB(47, 44, 82))  // #2F2C52
	s.brScrollThumb = s.addBrush(settingsRGB(88, 98, 128))
}

func (s *settingsState) deletePens() {
	for _, h := range s.pens {
		procSettingsDeleteObject.Call(h)
	}
	s.pens = nil
	s.penBorder = 0
	s.penAccent = 0
}

func (s *settingsState) createPens() {
	w := s.scale(1)
	if w < 1 {
		w = 1
	}
	borderPen, _, _ := procSettingsCreatePen.Call(0, uintptr(w), settingsRGB(52, 59, 82))
	if borderPen != 0 {
		s.pens = append(s.pens, borderPen)
		s.penBorder = borderPen
	}
	accentPen, _, _ := procSettingsCreatePen.Call(0, uintptr(w), settingsRGB(158, 140, 255))
	if accentPen != 0 {
		s.pens = append(s.pens, accentPen)
		s.penAccent = accentPen
	}
}

func (s *settingsState) createFont(px int32, weight uintptr, face string) uintptr {
	name := settingsUTF16Ptr(face)
	f, _, _ := procSettingsCreateFontW.Call(
		uintptr(-s.scale(px)), 0, 0, 0, weight, 0, 0, 0,
		134, 0, 0, 5, 0, uintptr(unsafe.Pointer(name)),
	)
	if f != 0 {
		s.fonts = append(s.fonts, f)
	}
	return f
}

func (s *settingsState) deleteFonts() {
	for _, h := range s.fonts {
		procSettingsDeleteObject.Call(h)
	}
	s.fonts = nil
	s.fontTitle = 0
	s.fontSection = 0
	s.fontBody = 0
	s.fontBodyBold = 0
	s.fontSmall = 0
	s.fontKey = 0
}

func (s *settingsState) createFonts() {
	s.fontTitle = s.createFont(20, 700, "Microsoft YaHei UI")
	s.fontSection = s.createFont(13, 600, "Microsoft YaHei UI")
	s.fontBody = s.createFont(13, 500, "Microsoft YaHei UI")
	s.fontBodyBold = s.createFont(14, 600, "Microsoft YaHei UI")
	s.fontSmall = s.createFont(12, 400, "Microsoft YaHei UI")
	s.fontKey = s.createFont(16, 600, "Microsoft YaHei UI")
}

func (s *settingsState) recreateFonts() {
	s.deleteFonts()
	s.createFonts()
}

func (s *settingsState) recreatePens() {
	s.deletePens()
	s.createPens()
}

func (s *settingsState) releaseBackBuffer() {
	if s.memDC != 0 {
		if s.memOldBmp != 0 {
			procSettingsSelectObject.Call(s.memDC, s.memOldBmp)
			s.memOldBmp = 0
		}
		if s.memBmp != 0 {
			procSettingsDeleteObject.Call(s.memBmp)
			s.memBmp = 0
		}
		procSettingsDeleteDC.Call(s.memDC)
		s.memDC = 0
	}
	s.memW = 0
	s.memH = 0
}

func (s *settingsState) ensureBackBuffer(hdc uintptr, w, h int32) uintptr {
	if hdc == 0 || w <= 0 || h <= 0 {
		return 0
	}
	if s.memDC == 0 {
		s.memDC, _, _ = procSettingsCreateCompatibleDC.Call(hdc)
		if s.memDC == 0 {
			return 0
		}
	}
	if s.memBmp == 0 || s.memW != w || s.memH != h {
		if s.memBmp != 0 {
			if s.memOldBmp != 0 {
				procSettingsSelectObject.Call(s.memDC, s.memOldBmp)
				s.memOldBmp = 0
			}
			procSettingsDeleteObject.Call(s.memBmp)
			s.memBmp = 0
		}
		bmp, _, _ := procSettingsCreateCompatibleBmp.Call(hdc, uintptr(w), uintptr(h))
		if bmp == 0 {
			return 0
		}
		old, _, _ := procSettingsSelectObject.Call(s.memDC, bmp)
		s.memBmp = bmp
		s.memOldBmp = old
		s.memW = w
		s.memH = h
	}
	return s.memDC
}

func (s *settingsState) cleanup() {
	s.releaseBackBuffer()
	s.deleteFonts()
	s.deletePens()
	for _, h := range s.brushes {
		procSettingsDeleteObject.Call(h)
	}
	s.brushes = nil
	s.nullPen = 0
	s.recording = false
	s.recordingSub = false
	s.pressed = settingsHitNone
	s.captured = false
	s.tracking = false
	s.page = settingsPageMain
	s.hover = settingsHitNone
	s.audioItems = nil
	s.audioCurrentIdx = -1
	s.audioCurrentName = ""
	s.audioSelected = 0
	s.audioScroll = 0
	s.audioDevicesErr = nil
	s.subStatus = ""
	s.subStatusLevel = settingsStatusNeutral
	s.subAudio = subtitleAudioState{}
}

func settingsRoundRect(hdc uintptr, r settingsRECT, radius int32, brush, pen uintptr) {
	if hdc == 0 || r.Right <= r.Left || r.Bottom <= r.Top || brush == 0 {
		return
	}
	oldBrush, _, _ := procSettingsSelectObject.Call(hdc, brush)
	var oldPen uintptr
	if pen != 0 {
		oldPen, _, _ = procSettingsSelectObject.Call(hdc, pen)
	}
	d := uintptr(radius * 2)
	procSettingsRoundRect.Call(
		hdc,
		uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom),
		d, d,
	)
	if oldBrush != 0 {
		procSettingsSelectObject.Call(hdc, oldBrush)
	}
	if oldPen != 0 {
		procSettingsSelectObject.Call(hdc, oldPen)
	}
}

func settingsDrawText(hdc, font, color uintptr, text string, r settingsRECT, flags uintptr) {
	if hdc == 0 || font == 0 || text == "" || r.Right <= r.Left {
		return
	}
	old, _, _ := procSettingsSelectObject.Call(hdc, font)
	procSettingsSetTextColor.Call(hdc, color)
	settingsDrawTextUnits(hdc, text, r, flags)
	if old != 0 {
		procSettingsSelectObject.Call(hdc, old)
	}
}

// ---- Painting ----

func (s *settingsState) invalidate() {
	if s.hwnd != 0 {
		procSettingsInvalidateRect.Call(s.hwnd, 0, 0)
	}
}

func (s *settingsState) paint(hdc uintptr) {
	var rc settingsRECT
	procSettingsGetClientRect.Call(s.hwnd, uintptr(unsafe.Pointer(&rc)))
	w := rc.Right - rc.Left
	h := rc.Bottom - rc.Top
	if w <= 0 || h <= 0 {
		return
	}
	memDC := s.ensureBackBuffer(hdc, w, h)
	if memDC == 0 {
		s.paintContent(hdc, rc)
		return
	}
	s.paintContent(memDC, rc)
	procSettingsBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, settingsSRCCOPY)
}

func (s *settingsState) drawHotkeyButton(hdc uintptr, r settingsRECT, keyText string, rec bool, hitID int, textColor, mutedColor uintptr) {
	btnFill := s.brSurface
	btnPen := s.penBorder
	if rec {
		btnFill = s.brRecordingBg
		btnPen = s.penAccent
	} else if s.pressed == hitID {
		btnFill = s.brSurfacePressed
		btnPen = s.penAccent
	} else if s.hover == hitID {
		btnFill = s.brSurfaceHover
		btnPen = s.penAccent
	}
	settingsRoundRect(hdc, r, s.scale(10), btnFill, btnPen)

	sideW := s.scale(58)
	sideRect := settingsRECT{
		Left:   r.Right - s.scale(12) - sideW,
		Top:    r.Top,
		Right:  r.Right - s.scale(12),
		Bottom: r.Bottom,
	}
	keyRect := settingsRECT{
		Left:   r.Left + s.scale(14),
		Top:    r.Top,
		Right:  sideRect.Left - s.scale(8),
		Bottom: r.Bottom,
	}
	if strings.TrimSpace(keyText) == "" {
		keyText = "未设置"
	}
	keyColor := textColor
	sideText := "点击修改"
	if rec {
		keyText = "请按下新快捷键…"
		keyColor = settingsRGB(180, 166, 255)
		sideText = "Esc 取消"
	}
	settingsDrawText(hdc, s.fontKey, keyColor, keyText, keyRect,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTEndEllipsis|settingsDTNoPrefix)
	settingsDrawText(hdc, s.fontSmall, mutedColor, sideText, sideRect,
		settingsDTRight|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
}

func (s *settingsState) drawToggle(hdc uintptr, r settingsRECT, on bool, hitID int) {
	track := s.brToggleOff
	if on {
		track = s.brAccent
		if s.pressed == hitID {
			track = s.brAccentPressed
		} else if s.hover == hitID {
			track = s.brAccentHover
		}
	} else {
		if s.pressed == hitID {
			track = s.brToggleOffDown
		} else if s.hover == hitID {
			track = s.brToggleOffHover
		}
	}
	toggleRadius := (r.Bottom - r.Top) / 2
	settingsRoundRect(hdc, r, toggleRadius, track, s.nullPen)
	knobD := (r.Bottom - r.Top) - s.scale(6)
	if knobD < 5 {
		knobD = 5
	}
	knobCY := (r.Top + r.Bottom) / 2
	var knobCX int32
	if on {
		knobCX = r.Right - s.scale(3) - knobD/2
	} else {
		knobCX = r.Left + s.scale(3) + knobD/2
	}
	knobBrush := s.brKnobOff
	if on {
		knobBrush = s.brKnobOn
		if s.hover == hitID {
			knobBrush = s.brKnobOnHover
		}
	}
	settingsFillEllipseBrush(hdc, knobCX, knobCY, knobD, knobBrush, s.nullPen)
}

func (s *settingsState) drawStepButton(hdc uintptr, r settingsRECT, glyph string, hitID int, textColor uintptr) {
	fill := s.brSurface
	pen := s.penBorder
	if s.pressed == hitID {
		fill = s.brSurfacePressed
		pen = s.penAccent
	} else if s.hover == hitID {
		fill = s.brSurfaceHover
		pen = s.penAccent
	}
	settingsRoundRect(hdc, r, s.scale(6), fill, pen)
	settingsDrawText(hdc, s.fontBodyBold, textColor, glyph, r,
		settingsDTCenter|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
}

func (s *settingsState) drawStepper(hdc uintptr, st settingsStepperLayout, label, value string, textColor uintptr, minusHit, plusHit int) {
	settingsDrawText(hdc, s.fontBody, textColor, label, st.label,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTEndEllipsis|settingsDTNoPrefix)
	settingsRoundRect(hdc, st.val, s.scale(6), s.brBg, s.penBorder)
	settingsDrawText(hdc, s.fontBodyBold, textColor, value, st.val,
		settingsDTCenter|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
	s.drawStepButton(hdc, st.minus, "-", minusHit, textColor)
	s.drawStepButton(hdc, st.plus, "+", plusHit, textColor)
}

func (s *settingsState) drawCloseButton(hdc uintptr, r settingsRECT, mutedColor uintptr) {
	closeFill := s.brBg
	closeText := mutedColor
	if s.pressed == settingsHitClose {
		closeFill = s.brSurfacePressed
		closeText = settingsRGB(255, 255, 255)
	} else if s.hover == settingsHitClose {
		closeFill = s.brCloseHover
		closeText = settingsRGB(255, 255, 255)
	}
	settingsRoundRect(hdc, r, s.scale(8), closeFill, s.nullPen)
	settingsDrawText(hdc, s.fontBodyBold, closeText, "×", r,
		settingsDTCenter|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
}

func (s *settingsState) drawAudioSelectRow(hdc uintptr, r settingsRECT, label, value string, hitID int, textColor, valueColor, mutedColor uintptr) {
	fill := s.brSurface
	pen := s.penBorder
	if s.pressed == hitID {
		fill = s.brSurfacePressed
		pen = s.penAccent
	} else if s.hover == hitID {
		fill = s.brSurfaceHover
		pen = s.penAccent
	}
	settingsRoundRect(hdc, r, s.scale(10), fill, pen)

	labelW := s.scale(92)
	labelRect := settingsRECT{
		Left:   r.Left + s.scale(14),
		Top:    r.Top,
		Right:  r.Left + s.scale(14) + labelW,
		Bottom: r.Bottom,
	}
	settingsDrawText(hdc, s.fontBody, textColor, label, labelRect,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)

	chevW := s.scale(18)
	valRight := r.Right - s.scale(10) - chevW - s.scale(4)
	valRect := settingsRECT{
		Left:   labelRect.Right + s.scale(8),
		Top:    r.Top,
		Right:  valRight,
		Bottom: r.Bottom,
	}
	if strings.TrimSpace(value) == "" {
		value = "未设置"
	}
	settingsDrawText(hdc, s.fontBodyBold, valueColor, value, valRect,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTEndEllipsis|settingsDTNoPrefix)

	chevColor := mutedColor
	if s.hover == hitID || s.pressed == hitID {
		chevColor = settingsRGB(180, 166, 255)
	}
	chevRect := settingsRECT{
		Left:   valRight + s.scale(2),
		Top:    r.Top,
		Right:  r.Right - s.scale(8),
		Bottom: r.Bottom,
	}
	settingsDrawText(hdc, s.fontBodyBold, chevColor, "›", chevRect,
		settingsDTCenter|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
}

func (s *settingsState) paintContent(hdc uintptr, rc settingsRECT) {
	w := rc.Right - rc.Left
	h := rc.Bottom - rc.Top
	lay := s.layout()

	procSettingsSetBkMode.Call(hdc, settingsTransparent)
	settingsFillRectBrush(hdc, settingsRECT{Left: 0, Top: 0, Right: w, Bottom: h}, s.brBg)

	bw := s.scale(1)
	if bw < 1 {
		bw = 1
	}
	settingsFillRectBrush(hdc, settingsRECT{Left: 0, Top: 0, Right: w, Bottom: bw}, s.brBorder)
	settingsFillRectBrush(hdc, settingsRECT{Left: 0, Top: h - bw, Right: w, Bottom: h}, s.brBorder)
	settingsFillRectBrush(hdc, settingsRECT{Left: 0, Top: 0, Right: bw, Bottom: h}, s.brBorder)
	settingsFillRectBrush(hdc, settingsRECT{Left: w - bw, Top: 0, Right: w, Bottom: h}, s.brBorder)

	accentH := s.scale(3)
	if accentH < 1 {
		accentH = 1
	}
	settingsFillRectBrush(hdc, settingsRECT{Left: 0, Top: 0, Right: w, Bottom: accentH}, s.brAccent)

	if s.page != settingsPageMain {
		s.paintAudioPageContent(hdc, w, h)
		return
	}

	textColor := settingsRGB(238, 240, 247)
	mutedColor := settingsRGB(154, 163, 186)
	sectionColor := settingsRGB(176, 184, 205)

	// Header
	settingsDrawText(hdc, s.fontTitle, textColor, "设置", lay.title,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)

	// Close button
	s.drawCloseButton(hdc, lay.closeBtn, mutedColor)

	// Hotkeys section (dictation + subtitle)
	settingsDrawText(hdc, s.fontSection, sectionColor, "听写快捷键", lay.dictHotkeyLbl,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
	settingsDrawText(hdc, s.fontSection, sectionColor, "字幕快捷键", lay.subHotkeyLbl,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
	s.drawHotkeyButton(hdc, lay.dictHotkeyBtn, hotkeyCfg.Key, s.recording, settingsHitHotkey, textColor, mutedColor)
	s.drawHotkeyButton(hdc, lay.subHotkeyBtn, s.subCfg.Hotkey, s.recordingSub, settingsHitSubHotkey, textColor, mutedColor)

	hintText := "点击快捷键按钮后按下新的组合键，需包含修饰键（如 Ctrl+Shift+Z）"
	hintColor := settingsRGB(140, 149, 174)
	if s.recording || s.recordingSub {
		hintText = "请按住修饰键（Ctrl / Alt / Shift / Win）再按目标按键"
		hintColor = settingsRGB(158, 140, 255)
	}
	settingsDrawText(hdc, s.fontSmall, hintColor, hintText, lay.hint,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTEndEllipsis|settingsDTNoPrefix)

	divH := s.scale(1)
	if divH < 1 {
		divH = 1
	}
	settingsFillRectBrush(hdc, settingsRECT{Left: lay.dictHotkeyBtn.Left, Top: lay.divider1Y, Right: w - s.scale(24), Bottom: lay.divider1Y + divH}, s.brDivider)

	// Subtitle appearance section
	settingsDrawText(hdc, s.fontBodyBold, textColor, "实时字幕", lay.subTitle,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
	s.drawStepper(hdc, lay.fontStep, "字号", fmt.Sprintf("%d px", s.subCfg.FontSize), textColor, settingsHitFontMinus, settingsHitFontPlus)
	s.drawStepper(hdc, lay.linesStep, "行数", fmt.Sprintf("%d 行", s.subCfg.Lines), textColor, settingsHitLinesMinus, settingsHitLinesPlus)
	s.drawStepper(hdc, lay.opacityStep, "不透明度", fmt.Sprintf("%d%%", s.subCfg.Opacity), textColor, settingsHitOpacityMinus, settingsHitOpacityPlus)
	s.drawStepper(hdc, lay.widthStep, "宽度", fmt.Sprintf("%d px", s.subCfg.Width), textColor, settingsHitWidthMinus, settingsHitWidthPlus)

	settingsDrawText(hdc, s.fontBody, textColor, "点击穿透", lay.clickLbl,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
	s.drawToggle(hdc, lay.clickToggle, s.subCfg.ClickThrough, settingsHitClickThrough)
	settingsDrawText(hdc, s.fontBody, textColor, "锁定位置", lay.lockLbl,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
	s.drawToggle(hdc, lay.lockToggle, s.subCfg.Locked, settingsHitLocked)

	settingsDrawText(hdc, s.fontSmall, mutedColor, "字幕位置（拖动字幕窗后自动保存）", lay.posLbl,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTEndEllipsis|settingsDTNoPrefix)
	resetFill := s.brSurface
	resetPen := s.penBorder
	if s.pressed == settingsHitResetPos {
		resetFill = s.brSurfacePressed
		resetPen = s.penAccent
	} else if s.hover == settingsHitResetPos {
		resetFill = s.brSurfaceHover
		resetPen = s.penAccent
	}
	settingsRoundRect(hdc, lay.posResetBtn, s.scale(8), resetFill, resetPen)
	settingsDrawText(hdc, s.fontBody, textColor, "恢复默认位置", lay.posResetBtn,
		settingsDTCenter|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)

	settingsDrawText(hdc, s.fontBody, textColor, "自动翻译为中文", lay.translateLbl,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
	settingsDrawText(hdc, s.fontSmall, mutedColor,
		"英文识别结果经豆包官方翻译接口转为中文（约 0.5~1.5 秒延迟）",
		lay.translateDesc, settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTEndEllipsis|settingsDTNoPrefix)
	s.drawToggle(hdc, lay.translateToggle, s.subCfg.TranslateToChinese, settingsHitTranslateToChinese)

	settingsFillRectBrush(hdc, settingsRECT{Left: lay.dictHotkeyBtn.Left, Top: lay.divider2Y, Right: w - s.scale(24), Bottom: lay.divider2Y + divH}, s.brDivider)

	// Language mode (read-only)
	settingsDrawText(hdc, s.fontBodyBold, textColor, "语言模式", lay.langLbl,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
	settingsDrawText(hdc, s.fontSmall, settingsRGB(176, 184, 205),
		"自动识别中文（含方言口音）/英文/中英混输，无需切换；不支持日语、韩语等\n"+
			"自动翻译为中文默认关闭，开启后调用官方翻译接口（非流式 0.5~1.5 秒延迟）",
		lay.langNote, settingsDTLeft|settingsDTWordBreak|settingsDTNoPrefix)

	settingsFillRectBrush(hdc, settingsRECT{Left: lay.dictHotkeyBtn.Left, Top: lay.divider3Y, Right: w - s.scale(24), Bottom: lay.divider3Y + divH}, s.brDivider)

	// Audio input section
	settingsDrawText(hdc, s.fontBodyBold, textColor, "音频输入", lay.audioTitle,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
	dictMicText := s.dictMicName
	if strings.TrimSpace(dictMicText) == "" {
		dictMicText = "系统默认（自动选择）"
	}
	subInputText := s.subInputName
	if strings.TrimSpace(subInputText) == "" {
		subInputText = "系统声音（默认）"
	}
	audioValueColor := settingsRGB(196, 202, 220)
	s.drawAudioSelectRow(hdc, lay.dictMicRow, "听写麦克风", dictMicText, settingsHitDictMicRow, textColor, audioValueColor, mutedColor)
	s.drawAudioSelectRow(hdc, lay.subAudioRow, "字幕输入", subInputText, settingsHitSubAudioRow, textColor, audioValueColor, mutedColor)

	settingsFillRectBrush(hdc, settingsRECT{Left: lay.dictHotkeyBtn.Left, Top: lay.divider4Y, Right: w - s.scale(24), Bottom: lay.divider4Y + divH}, s.brDivider)

	// Autostart / persistent floating ball section (two-column row)
	settingsDrawText(hdc, s.fontBodyBold, textColor, "开机启动", lay.autoLbl,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
	settingsDrawText(hdc, s.fontSmall, mutedColor, "登录 Windows 时自动启动", lay.autoDesc,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTEndEllipsis|settingsDTNoPrefix)
	s.drawToggle(hdc, lay.autoToggle, s.autoEnabled, settingsHitToggle)
	settingsDrawText(hdc, s.fontBodyBold, textColor, "常驻悬浮球", lay.ballLbl,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
	settingsDrawText(hdc, s.fontSmall, mutedColor, "桌面悬浮球，点按开始听写", lay.ballDesc,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTEndEllipsis|settingsDTNoPrefix)
	s.drawToggle(hdc, lay.ballToggle, s.ballEnabled, settingsHitFloatingBall)

	settingsFillRectBrush(hdc, settingsRECT{Left: lay.dictHotkeyBtn.Left, Top: lay.divider5Y, Right: w - s.scale(24), Bottom: lay.divider5Y + divH}, s.brDivider)

	// Status / feedback line
	statusText := s.status
	statusColor := mutedColor
	switch s.statusLevel {
	case settingsStatusSuccess:
		statusColor = settingsRGB(61, 220, 151)
	case settingsStatusError:
		statusColor = settingsRGB(255, 107, 107)
	}
	if statusText == "" {
		statusText = "更改即时生效，保存在注册表中"
	}
	settingsDrawText(hdc, s.fontBody, statusColor, statusText, lay.status,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTEndEllipsis|settingsDTNoPrefix)

	// Footer
	settingsDrawText(hdc, s.fontSmall, mutedColor, "Esc 关闭", lay.escHint,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
	doneFill := s.brAccent
	if s.pressed == settingsHitDone {
		doneFill = s.brAccentPressed
	} else if s.hover == settingsHitDone {
		doneFill = s.brAccentHover
	}
	settingsRoundRect(hdc, lay.doneBtn, s.scale(10), doneFill, s.nullPen)
	settingsDrawText(hdc, s.fontBodyBold, settingsRGB(255, 255, 255), "完成", lay.doneBtn,
		settingsDTCenter|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
}

// ---- Input handling ----

func (s *settingsState) hitTest(x, y int32) int {
	if s.page != settingsPageMain {
		return s.audioHitTest(x, y)
	}
	lay := s.layout()
	switch {
	case settingsContains(lay.closeBtn, x, y):
		return settingsHitClose
	case settingsContains(lay.dictHotkeyBtn, x, y):
		return settingsHitHotkey
	case settingsContains(lay.subHotkeyBtn, x, y):
		return settingsHitSubHotkey
	case settingsContains(lay.fontStep.minus, x, y):
		return settingsHitFontMinus
	case settingsContains(lay.fontStep.plus, x, y):
		return settingsHitFontPlus
	case settingsContains(lay.linesStep.minus, x, y):
		return settingsHitLinesMinus
	case settingsContains(lay.linesStep.plus, x, y):
		return settingsHitLinesPlus
	case settingsContains(lay.opacityStep.minus, x, y):
		return settingsHitOpacityMinus
	case settingsContains(lay.opacityStep.plus, x, y):
		return settingsHitOpacityPlus
	case settingsContains(lay.widthStep.minus, x, y):
		return settingsHitWidthMinus
	case settingsContains(lay.widthStep.plus, x, y):
		return settingsHitWidthPlus
	case settingsContains(lay.clickToggle, x, y):
		return settingsHitClickThrough
	case settingsContains(lay.lockToggle, x, y):
		return settingsHitLocked
	case settingsContains(lay.posResetBtn, x, y):
		return settingsHitResetPos
	case settingsContains(lay.translateToggle, x, y):
		return settingsHitTranslateToChinese
	case settingsContains(lay.ballToggle, x, y):
		return settingsHitFloatingBall
	case settingsContains(lay.dictMicRow, x, y):
		return settingsHitDictMicRow
	case settingsContains(lay.subAudioRow, x, y):
		return settingsHitSubAudioRow
	case settingsContains(lay.autoToggle, x, y):
		return settingsHitToggle
	case settingsContains(lay.doneBtn, x, y):
		return settingsHitDone
	}
	return settingsHitNone
}

func (s *settingsState) updateSubCfg(change func(*config.SubtitleConfig), success string) {
	cfg := s.subCfg
	change(&cfg)
	cfg = config.NormalizeSubtitleConfig(cfg)
	if cfg == s.subCfg {
		s.invalidate()
		return
	}
	if err := store.SaveSubtitleConfig(cfg); err != nil {
		log.Printf("[SETTINGS] save subtitle config failed: %v", err)
		s.setStatus("保存字幕设置失败", settingsStatusError)
		return
	}
	s.subCfg = cfg
	if s.app != nil {
		s.app.applySubtitleConfigUI(cfg)
	}
	s.setStatus(success, settingsStatusSuccess)
}

func (s *settingsState) handleButton(id int) {
	switch id {
	case settingsHitHotkey:
		if s.recording {
			s.invalidate()
			return
		}
		s.recordingSub = false
		s.recording = true
		s.status = ""
		s.statusLevel = settingsStatusNeutral
		if s.hwnd != 0 {
			procSettingsSetFocus.Call(s.hwnd)
		}
		s.invalidate()
	case settingsHitSubHotkey:
		if s.recordingSub {
			s.invalidate()
			return
		}
		s.recording = false
		s.recordingSub = true
		s.status = ""
		s.statusLevel = settingsStatusNeutral
		if s.hwnd != 0 {
			procSettingsSetFocus.Call(s.hwnd)
		}
		s.invalidate()
	case settingsHitFontMinus:
		s.updateSubCfg(func(c *config.SubtitleConfig) { c.FontSize-- }, "已调整字幕字号")
	case settingsHitFontPlus:
		s.updateSubCfg(func(c *config.SubtitleConfig) { c.FontSize++ }, "已调整字幕字号")
	case settingsHitLinesMinus:
		s.updateSubCfg(func(c *config.SubtitleConfig) { c.Lines-- }, "已调整字幕行数")
	case settingsHitLinesPlus:
		s.updateSubCfg(func(c *config.SubtitleConfig) { c.Lines++ }, "已调整字幕行数")
	case settingsHitOpacityMinus:
		s.updateSubCfg(func(c *config.SubtitleConfig) { c.Opacity -= 5 }, "已调整字幕不透明度")
	case settingsHitOpacityPlus:
		s.updateSubCfg(func(c *config.SubtitleConfig) { c.Opacity += 5 }, "已调整字幕不透明度")
	case settingsHitWidthMinus:
		s.updateSubCfg(func(c *config.SubtitleConfig) { c.Width -= 20 }, "已调整字幕宽度")
	case settingsHitWidthPlus:
		s.updateSubCfg(func(c *config.SubtitleConfig) { c.Width += 20 }, "已调整字幕宽度")
	case settingsHitClickThrough:
		on := !s.subCfg.ClickThrough
		msg := "已关闭字幕点击穿透"
		if on {
			msg = "已开启字幕点击穿透"
		} else if s.subCfg.Locked {
			msg = "已关闭字幕点击穿透（解锁位置后可拖动）"
		}
		s.updateSubCfg(func(c *config.SubtitleConfig) { c.ClickThrough = on }, msg)
	case settingsHitLocked:
		on := !s.subCfg.Locked
		msg := "已锁定字幕窗口位置"
		if !on {
			msg = "已解锁字幕窗口位置"
			if s.subCfg.ClickThrough {
				msg = "已解锁字幕窗口位置（关闭点击穿透后可拖动）"
			}
		}
		s.updateSubCfg(func(c *config.SubtitleConfig) { c.Locked = on }, msg)
	case settingsHitResetPos:
		s.updateSubCfg(func(c *config.SubtitleConfig) {
			c.PosX = 0
			c.PosY = 0
			c.HasCustomPos = false
		}, "已恢复默认位置")
	case settingsHitTranslateToChinese:
		on := !s.subCfg.TranslateToChinese
		msg := "已关闭自动翻译为中文"
		if on {
			msg = "已开启自动翻译为中文"
		}
		s.updateSubCfg(func(c *config.SubtitleConfig) { c.TranslateToChinese = on }, msg)
	case settingsHitToggle:
		s.toggleAutostart()
	case settingsHitFloatingBall:
		s.toggleFloatingBall()
	case settingsHitDictMicRow:
		s.openAudioPage(settingsPageDictMic)
	case settingsHitSubAudioRow:
		s.openAudioPage(settingsPageSubtitleAudio)
	case settingsHitSubAudioSwitch:
		if s.page == settingsPageSubtitleAudio {
			s.toggleSubtitleProcess()
		}
	case settingsHitSubAudioRefresh:
		if s.page == settingsPageSubtitleAudio {
			s.refreshSubtitlePrograms()
		}
	case settingsHitBack:
		if s.page != settingsPageMain {
			s.returnToMainPage("", settingsStatusNeutral)
		}
	case settingsHitClose, settingsHitDone:
		if s.hwnd != 0 {
			procSettingsDestroyWindow.Call(s.hwnd)
		}
	default:
		if s.page != settingsPageMain && id >= settingsHitSubItemBase {
			idx := id - settingsHitSubItemBase
			if idx >= 0 && idx < len(s.audioItems) {
				s.audioSelected = idx
				s.audioApplySelected()
			}
		}
	}
}

func (s *settingsState) setStatus(text string, level int) {
	s.status = text
	s.statusLevel = level
	s.invalidate()
}

func settingsMessageBox(owner uintptr, text string, s *settingsState) {
	title := settingsUTF16Ptr("豆包语音输入")
	body := settingsUTF16Ptr(text)
	procSettingsMessageBoxW.Call(owner, uintptr(unsafe.Pointer(body)), uintptr(unsafe.Pointer(title)), uintptr(settingsMBOK|settingsMBIconWarn))
	if s != nil && activeSettings == s && s.hwnd != 0 {
		procSettingsSetForegroundWindow.Call(s.hwnd)
		procSettingsSetFocus.Call(s.hwnd)
	}
}

func (s *settingsState) toggleFloatingBall() {
	desired := !s.ballEnabled
	if s.app != nil {
		if err := s.app.SetFloatingBallEnabled(desired); err != nil {
			log.Printf("[SETTINGS] save floating ball failed: %v", err)
			s.setStatus("保存悬浮球设置失败", settingsStatusError)
			return
		}
		s.ballCfg = s.app.floatingBallConfig()
		s.ballEnabled = desired
	} else {
		cfg := s.ballCfg
		cfg.Enabled = desired
		if err := saveFloatingBallConfigFn(cfg); err != nil {
			log.Printf("[SETTINGS] save floating ball failed: %v", err)
			s.setStatus("保存悬浮球设置失败", settingsStatusError)
			return
		}
		s.ballCfg = cfg
		s.ballEnabled = desired
	}
	if desired {
		s.setStatus("已开启常驻悬浮球", settingsStatusSuccess)
	} else {
		s.setStatus("已关闭常驻悬浮球", settingsStatusSuccess)
	}
}

func (s *settingsState) toggleAutostart() {
	desired := !s.autoEnabled
	if err := store.SetAutostart(desired); err != nil {
		log.Printf("[SETTINGS] autostart save failed: %v", err)
		s.setStatus("保存开机启动设置失败", settingsStatusError)
		settingsMessageBox(s.hwnd, "无法保存开机启动设置：\n"+err.Error(), s)
		return
	}
	on, err := store.AutostartEnabled()
	if err != nil {
		log.Printf("[SETTINGS] autostart verify failed: %v", err)
		s.setStatus("无法读取开机启动状态", settingsStatusError)
		return
	}
	s.autoEnabled = on
	if on {
		s.setStatus("已开启开机启动", settingsStatusSuccess)
	} else {
		s.setStatus("已关闭开机启动", settingsStatusSuccess)
	}
	log.Printf("[SETTINGS] autostart enabled=%v", on)
}

func settingsVKDown(vk uintptr) bool {
	r, _, _ := procSettingsGetKeyState.Call(vk)
	if uint16(r)&0x8000 != 0 {
		return true
	}
	r2, _, _ := procSettingsGetAsyncKeyState.Call(vk)
	return uint16(r2)&0x8000 != 0
}

func settingsIsModifierVK(vk uintptr) bool {
	switch vk {
	case 0x10, 0x11, 0x12, 0x5B, 0x5C,
		0xA0, 0xA1, 0xA2, 0xA3, 0xA4, 0xA5:
		return true
	}
	return false
}

func settingsCurrentModifiers() uintptr {
	var mod uintptr
	if settingsVKDown(0x11) || settingsVKDown(0xA2) || settingsVKDown(0xA3) {
		mod |= 2 // Ctrl
	}
	if settingsVKDown(0x12) || settingsVKDown(0xA4) || settingsVKDown(0xA5) {
		mod |= settingsModAlt
	}
	if settingsVKDown(0x10) || settingsVKDown(0xA0) || settingsVKDown(0xA1) {
		mod |= 4 // Shift
	}
	if settingsVKDown(0x5B) || settingsVKDown(0x5C) {
		mod |= 8 // Win
	}
	return mod
}

func settingsKeyName(vk uintptr) (string, bool) {
	if (vk >= 'A' && vk <= 'Z') || (vk >= '0' && vk <= '9') {
		return string(rune(vk)), true
	}
	if vk >= 0x70 && vk <= 0x7B {
		return fmt.Sprintf("F%d", int(vk-0x70)+1), true
	}
	switch vk {
	case 0x20:
		return "SPACE", true
	case 0x0D:
		return "ENTER", true
	case 0x09:
		return "TAB", true
	case 0x08:
		return "BACK", true
	case 0x2E:
		return "DEL", true
	case 0x24:
		return "HOME", true
	case 0x23:
		return "END", true
	case 0x21:
		return "PGUP", true
	case 0x22:
		return "PGDN", true
	case 0x25:
		return "LEFT", true
	case 0x26:
		return "UP", true
	case 0x27:
		return "RIGHT", true
	case 0x28:
		return "DOWN", true
	}
	return "", false
}

func settingsFormatHotkey(mod uintptr, key string) string {
	parts := make([]string, 0, 5)
	if mod&2 != 0 {
		parts = append(parts, "Ctrl")
	}
	if mod&settingsModAlt != 0 {
		parts = append(parts, "Alt")
	}
	if mod&4 != 0 {
		parts = append(parts, "Shift")
	}
	if mod&8 != 0 {
		parts = append(parts, "Win")
	}
	parts = append(parts, key)
	return strings.Join(parts, "+")
}

func (s *settingsState) handleKey(vk uintptr, lParam uintptr) {
	if vk == settingsVKEscape {
		s.recording = false
		s.recordingSub = false
		s.setStatus("已取消录制", settingsStatusNeutral)
		return
	}
	// Ignore auto-repeat while a key is held down.
	if lParam&(1<<30) != 0 {
		return
	}
	if settingsIsModifierVK(vk) {
		return
	}
	keyName, ok := settingsKeyName(vk)
	if !ok {
		s.setStatus("不支持该按键，请使用字母、数字、F1-F12 或方向键", settingsStatusError)
		return
	}
	mod := settingsCurrentModifiers()
	if mod == 0 {
		s.setStatus("请至少按住一个修饰键（Ctrl / Alt / Shift / Win）", settingsStatusError)
		return
	}
	name := settingsFormatHotkey(mod, keyName)
	parsedMod, parsedVk, parsedName, err := ParseHotkey(name)
	if err != nil {
		log.Printf("[SETTINGS] bad hotkey %q: %v", name, err)
		s.setStatus("快捷键格式无效，请重试", settingsStatusError)
		return
	}
	log.Printf("[SETTINGS] captured hotkey %s", parsedName)
	if s.recordingSub {
		s.applySubtitleHotkey(parsedName, parsedMod, parsedVk)
	} else if s.recording {
		s.applyHotkey(parsedName, parsedMod, parsedVk)
	}
}

func (s *settingsState) applyHotkey(name string, mod, vk uintptr) {
	a := s.app
	if a == nil || a.hwnd == 0 {
		s.recording = false
		s.setStatus("主窗口未就绪，无法注册快捷键", settingsStatusError)
		settingsMessageBox(s.hwnd, "主窗口未就绪，无法注册快捷键。", s)
		return
	}
	// 避免听写快捷键与字幕快捷键冲突。
	subCfg := a.subtitleConfig()
	if smod, svk, sname, err := ParseHotkey(subCfg.Hotkey); err == nil && smod == mod && svk == vk {
		s.recording = false
		s.setStatus("与实时字幕快捷键 "+sname+" 冲突", settingsStatusError)
		settingsMessageBox(s.hwnd, fmt.Sprintf("快捷键 %s 已用于实时字幕，请选择其他组合。", name), s)
		return
	}
	oldKey, oldMod, oldVk, oldEnabled := hotkeyCfg.Key, hotkeyCfg.Mod, hotkeyCfg.Vk, hotkeyCfg.enabled

	procSettingsUnregisterHotKey.Call(a.hwnd, uintptr(a.hotkeyID))
	r, _, _ := procSettingsRegisterHotKey.Call(a.hwnd, uintptr(a.hotkeyID), mod, vk)
	if r == 0 {
		if oldEnabled {
			if rr, _, _ := procSettingsRegisterHotKey.Call(a.hwnd, uintptr(a.hotkeyID), oldMod, oldVk); rr == 0 {
				log.Printf("[SETTINGS] restore hotkey %s failed", oldKey)
			}
		}
		log.Printf("[SETTINGS] register hotkey %s failed", name)
		s.recording = false
		s.setStatus("注册失败，已恢复原快捷键 "+oldKey, settingsStatusError)
		settingsMessageBox(s.hwnd, fmt.Sprintf("无法注册快捷键 %s（可能已被其他程序占用）。\n已恢复原快捷键 %s。", name, oldKey), s)
		return
	}
	if err := store.SaveHotkey(name); err != nil {
		procSettingsUnregisterHotKey.Call(a.hwnd, uintptr(a.hotkeyID))
		if oldEnabled {
			procSettingsRegisterHotKey.Call(a.hwnd, uintptr(a.hotkeyID), oldMod, oldVk)
		}
		log.Printf("[SETTINGS] save hotkey %s failed: %v", name, err)
		s.recording = false
		s.setStatus("保存失败，已恢复原快捷键 "+oldKey, settingsStatusError)
		settingsMessageBox(s.hwnd, fmt.Sprintf("保存快捷键失败：\n%v\n已恢复原快捷键 %s。", err, oldKey), s)
		return
	}

	hotkeyCfg.Key = name
	hotkeyCfg.Mod = mod
	hotkeyCfg.Vk = vk
	hotkeyCfg.enabled = true
	a.updateTrayIcon()
	log.Printf("[SETTINGS] hotkey changed to %s", name)
	s.recording = false
	s.setStatus("已保存快捷键 "+name, settingsStatusSuccess)
}

func (s *settingsState) applySubtitleHotkey(name string, mod, vk uintptr) {
	a := s.app
	if a == nil || a.hwnd == 0 {
		s.recordingSub = false
		s.setStatus("主窗口未就绪，无法注册快捷键", settingsStatusError)
		settingsMessageBox(s.hwnd, "主窗口未就绪，无法注册快捷键。", s)
		return
	}
	if hotkeyCfg.enabled && hotkeyCfg.Mod == mod && hotkeyCfg.Vk == vk {
		s.recordingSub = false
		s.setStatus("与听写快捷键 "+hotkeyCfg.Key+" 冲突", settingsStatusError)
		settingsMessageBox(s.hwnd, fmt.Sprintf("快捷键 %s 已用于语音听写，请选择其他组合。", name), s)
		return
	}
	oldCfg := s.subCfg
	if strings.TrimSpace(oldCfg.Hotkey) == "" {
		oldCfg = config.DefaultSubtitleConfig()
	}
	oldMod, oldVk, _, oldErr := ParseHotkey(oldCfg.Hotkey)
	if oldErr != nil {
		oldMod, oldVk, _, _ = ParseHotkey(config.DefaultSubtitleHotkey)
	}
	oldKey := oldCfg.Hotkey

	procSettingsUnregisterHotKey.Call(a.hwnd, hotkeyIDSubtitle)
	r, _, _ := procSettingsRegisterHotKey.Call(a.hwnd, hotkeyIDSubtitle, mod, vk)
	if r == 0 {
		if oldErr == nil {
			if rr, _, _ := procSettingsRegisterHotKey.Call(a.hwnd, hotkeyIDSubtitle, oldMod, oldVk); rr == 0 {
				log.Printf("[SETTINGS] restore subtitle hotkey %s failed", oldKey)
			}
		}
		log.Printf("[SETTINGS] register subtitle hotkey %s failed", name)
		s.recordingSub = false
		s.setStatus("注册失败，已恢复原字幕快捷键 "+oldKey, settingsStatusError)
		settingsMessageBox(s.hwnd, fmt.Sprintf("无法注册字幕快捷键 %s（可能已被其他程序占用）。\n已恢复原字幕快捷键 %s。", name, oldKey), s)
		return
	}
	newCfg := oldCfg
	newCfg.Hotkey = name
	newCfg = config.NormalizeSubtitleConfig(newCfg)
	if err := store.SaveSubtitleConfig(newCfg); err != nil {
		procSettingsUnregisterHotKey.Call(a.hwnd, hotkeyIDSubtitle)
		if oldErr == nil {
			procSettingsRegisterHotKey.Call(a.hwnd, hotkeyIDSubtitle, oldMod, oldVk)
		}
		log.Printf("[SETTINGS] save subtitle hotkey %s failed: %v", name, err)
		s.recordingSub = false
		s.setStatus("保存失败，已恢复原字幕快捷键 "+oldKey, settingsStatusError)
		settingsMessageBox(s.hwnd, fmt.Sprintf("保存字幕快捷键失败：\n%v\n已恢复原字幕快捷键 %s。", err, oldKey), s)
		return
	}
	s.subCfg = newCfg
	a.subtitleHotkeyRegistered = true
	a.setSubtitleConfig(newCfg)
	a.updateTrayIcon()
	log.Printf("[SETTINGS] subtitle hotkey changed to %s", name)
	s.recordingSub = false
	s.setStatus("已保存字幕快捷键 "+name, settingsStatusSuccess)
}

// ---- Window plumbing ----

func settingsEnsureClass(instance uintptr) bool {
	if settingsClassRegistered {
		return true
	}
	if settingsWndProcAddr == 0 {
		settingsWndProcAddr = syscall.NewCallback(settingsWndProc)
	}
	arrow, _, _ := procSettingsLoadCursorW.Call(0, uintptr(settingsIDCArrow))
	className := settingsUTF16Ptr(settingsWindowClass)
	wc := settingsWNDCLASSEX{
		Size:       uint32(unsafe.Sizeof(settingsWNDCLASSEX{})),
		Style:      settingsCSVRedraw | settingsCSHRedraw,
		WndProc:    settingsWndProcAddr,
		Instance:   instance,
		Cursor:     arrow,
		Background: 0,
		ClassName:  className,
	}
	atom, _, callErr := procSettingsRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom != 0 {
		settingsClassRegistered = true
		return true
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == settingsClassAlready {
		settingsClassRegistered = true
		return true
	}
	log.Printf("[SETTINGS] RegisterClassExW failed: %v", callErr)
	return false
}

func settingsWorkArea() settingsRECT {
	var work settingsRECT
	var mon uintptr
	var pt settingsPOINT
	if ok, _, _ := procSettingsGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok != 0 {
		packed := uintptr(uint32(pt.X)) | uintptr(uint32(pt.Y))<<32
		mon, _, _ = procSettingsMonitorFromPoint.Call(packed, settingsMonDefault)
	}
	if mon == 0 {
		mon, _, _ = procSettingsMonitorFromWindow.Call(0, settingsMonPrimary)
	}
	if mon != 0 {
		var mi settingsMONITORINFO
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		if ok, _, _ := procSettingsGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
			work = mi.RcWork
		}
	}
	if work.Right <= work.Left || work.Bottom <= work.Top {
		sw := int32(settingsSystemMetrics(0))
		sh := int32(settingsSystemMetrics(1))
		work = settingsRECT{Left: 0, Top: 0, Right: sw, Bottom: sh}
	}
	return work
}

func (s *settingsState) applyWindowShape() {
	if s.hwnd == 0 {
		return
	}
	if procSettingsDwmSetWindowAttribute.Find() == nil {
		var pref int32 = settingsDWMRound
		if hr, _, _ := procSettingsDwmSetWindowAttribute.Call(
			s.hwnd,
			settingsDWMCornerPref,
			uintptr(unsafe.Pointer(&pref)),
			4,
		); int32(hr) == 0 {
			return
		}
	}
	lay := s.layout()
	d := s.scale(14) * 2
	if d < 4 {
		d = 4
	}
	rgn, _, _ := procSettingsCreateRoundRectRgn.Call(
		0, 0,
		uintptr(lay.w+1), uintptr(lay.h+1),
		uintptr(d), uintptr(d),
	)
	if rgn != 0 {
		if r, _, _ := procSettingsSetWindowRgn.Call(s.hwnd, rgn, 1); r == 0 {
			procSettingsDeleteObject.Call(rgn)
		}
	}
}

func newSettingsState(a *App) *settingsState {
	dpi := a.dpi
	if dpi < 96 {
		dpi = 96
	}
	subCfg := config.DefaultSubtitleConfig()
	ballCfg := config.DefaultFloatingBallConfig()
	if a != nil {
		subCfg = a.subtitleConfig()
		ballCfg = a.floatingBallConfig()
	}
	s := &settingsState{
		app:             a,
		dpi:             dpi,
		subCfg:          subCfg,
		ballCfg:         ballCfg,
		ballEnabled:     ballCfg.Enabled,
		page:            settingsPageMain,
		statusLevel:     settingsStatusNeutral,
		audioCurrentIdx: -1,
	}
	s.initPalette()
	s.createFonts()
	s.createPens()
	s.refreshAudioInputs()
	arrow, _, _ := procSettingsLoadCursorW.Call(0, uintptr(settingsIDCArrow))
	s.cursorArrow = arrow
	hand, _, _ := procSettingsLoadCursorW.Call(0, uintptr(settingsIDCHand))
	s.cursorHand = hand
	if on, err := store.AutostartEnabled(); err != nil {
		log.Printf("[SETTINGS] read autostart failed: %v", err)
		s.autoEnabled = false
		s.status = "读取开机启动状态失败"
		s.statusLevel = settingsStatusError
	} else {
		s.autoEnabled = on
	}
	return s
}

func settingsActivateWindow(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	procSettingsShowWindow.Call(hwnd, settingsShow)

	curThread, _, _ := procSettingsGetCurrentThreadId.Call()
	fg, _, _ := procSettingsGetForegroundWindow.Call()
	fgThread := uintptr(0)
	if fg != 0 {
		fgThread, _, _ = procSettingsGetWindowThreadPID.Call(fg, 0)
	}
	attached := false
	if fgThread != 0 && fgThread != curThread {
		if ok, _, _ := procSettingsAttachThreadInput.Call(curThread, fgThread, 1); ok != 0 {
			attached = true
		}
	}
	procSettingsSetForegroundWindow.Call(hwnd)
	procSettingsSetFocus.Call(hwnd)
	if attached {
		procSettingsAttachThreadInput.Call(curThread, fgThread, 0)
	}

	// If the shell still refuses foreground activation, at least surface the
	// dialog above normal windows without leaving it permanently topmost.
	if now, _, _ := procSettingsGetForegroundWindow.Call(); now != hwnd {
		procSettingsSetWindowPos.Call(hwnd, ^uintptr(0), 0, 0, 0, 0,
			uintptr(settingsSWPNoMove|settingsSWPNoSize))
		procSettingsSetWindowPos.Call(hwnd, ^uintptr(1), 0, 0, 0, 0,
			uintptr(settingsSWPNoMove|settingsSWPNoSize|settingsSWPNoAct))
	}
}

func (a *App) showSettingsDialog() {
	if activeSettings != nil {
		settingsActivateWindow(activeSettings.hwnd)
		return
	}

	instance := a.instance
	if instance == 0 {
		instance, _, _ = procSettingsGetModuleHandleW.Call(0)
	}
	if !settingsEnsureClass(instance) {
		settingsShowMessage("豆包语音输入", "无法初始化设置窗口。", true)
		return
	}

	s := newSettingsState(a)
	lay := s.layout()
	work := settingsWorkArea()
	x := work.Left + (work.Right-work.Left-lay.w)/2
	y := work.Top + (work.Bottom-work.Top-lay.h)/2
	if x < work.Left {
		x = work.Left
	}
	if y < work.Top {
		y = work.Top
	}

	cls := settingsUTF16Ptr(settingsWindowClass)
	title := settingsUTF16Ptr("豆包语音输入 - 设置")
	hwnd, _, callErr := procSettingsCreateWindowExW.Call(
		uintptr(settingsWSExToolWin),
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(title)),
		uintptr(settingsWSPopup),
		uintptr(x), uintptr(y), uintptr(lay.w), uintptr(lay.h),
		0, 0, instance, 0,
	)
	if hwnd == 0 {
		s.cleanup()
		log.Printf("[SETTINGS] CreateWindowExW failed: %v", callErr)
		settingsShowMessage("豆包语音输入", "无法打开设置窗口。", true)
		return
	}
	s.hwnd = hwnd
	activeSettings = s
	s.applyWindowShape()
	settingsActivateWindow(hwnd)
	procSettingsInvalidateRect.Call(hwnd, 0, 0)

	// Modal loop on the UI thread while the settings window is open.
	var msg settingsMSG
	for activeSettings != nil {
		ret, _, _ := procSettingsGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		r := int32(ret)
		if r == -1 {
			continue
		}
		if r == 0 {
			if activeSettings != nil && activeSettings.hwnd != 0 {
				procSettingsDestroyWindow.Call(activeSettings.hwnd)
			}
			procSettingsPostQuitMessage.Call(msg.WParam)
			break
		}
		procSettingsTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					log.Printf("[SETTINGS] Panic: %v", rec)
				}
			}()
			procSettingsDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}()
	}
	if activeSettings == s {
		if s.hwnd != 0 {
			procSettingsDestroyWindow.Call(s.hwnd)
		}
		s.cleanup()
		activeSettings = nil
	}
	runtime.KeepAlive(s)
}

func settingsWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	s := activeSettings
	if s == nil || s.hwnd != hwnd {
		ret, _, _ := procSettingsDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}

	switch msg {
	case settingsWMPaint:
		var ps settingsPAINTSTRUCT
		hdc, _, _ := procSettingsBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if hdc != 0 {
			s.paint(hdc)
			procSettingsEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		}
		return 0

	case settingsWMEraseBkgnd:
		return 1

	case settingsWMNCHitTest:
		x, y := settingsPointFromLParam(lParam)
		pt := settingsPOINT{X: x, Y: y}
		procSettingsScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
		if s.page != settingsPageMain {
			alay := s.audioLayout()
			if pt.Y >= 0 && pt.Y < s.scale(58) && !settingsContains(alay.closeBtn, pt.X, pt.Y) && !settingsContains(alay.backBtn, pt.X, pt.Y) {
				return settingsHTCaption
			}
			return settingsHTClient
		}
		lay := s.layout()
		if pt.Y >= 0 && pt.Y < s.scale(58) && !settingsContains(lay.closeBtn, pt.X, pt.Y) {
			return settingsHTCaption
		}
		return settingsHTClient

	case settingsWMMouseMove:
		x, y := settingsPointFromLParam(lParam)
		hit := s.hitTest(x, y)
		if hit != s.hover {
			s.hover = hit
			procSettingsInvalidateRect.Call(hwnd, 0, 0)
		}
		if !s.tracking {
			var tme settingsTrackMouseData
			tme.CbSize = uint32(unsafe.Sizeof(tme))
			tme.DwFlags = settingsTMELeave
			tme.HwndTrack = hwnd
			procSettingsTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			s.tracking = true
		}
		return 0

	case settingsWMMouseLeave:
		s.tracking = false
		if s.hover != 0 {
			s.hover = settingsHitNone
			procSettingsInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0

	case settingsWMSetCursor:
		if uint32(lParam&0xffff) == settingsHTClient {
			var pt settingsPOINT
			procSettingsGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			procSettingsScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
			cur := s.cursorArrow
			if s.hitTest(pt.X, pt.Y) != settingsHitNone {
				cur = s.cursorHand
			}
			if cur != 0 {
				procSettingsSetCursor.Call(cur)
			}
			return 1
		}

	case settingsWMLButtonDown:
		x, y := settingsPointFromLParam(lParam)
		hit := s.hitTest(x, y)
		if hit != settingsHitNone {
			s.pressed = hit
			if !s.captured {
				procSettingsSetCapture.Call(hwnd)
				s.captured = true
			}
			procSettingsInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0

	case settingsWMLButtonUp:
		x, y := settingsPointFromLParam(lParam)
		hit := s.hitTest(x, y)
		p := s.pressed
		s.pressed = settingsHitNone
		if s.captured {
			procSettingsReleaseCapture.Call()
			s.captured = false
		}
		if p != settingsHitNone && hit == p {
			s.handleButton(p)
			return 0
		}
		procSettingsInvalidateRect.Call(hwnd, 0, 0)
		return 0

	case settingsWMCaptureChange:
		s.pressed = settingsHitNone
		s.captured = false
		procSettingsInvalidateRect.Call(hwnd, 0, 0)
		return 0

	case settingsWMMouseWheel:
		if s.page != settingsPageMain {
			delta := int32(int16(uint16((wParam >> 16) & 0xffff)))
			s.handleAudioWheel(delta)
			return 0
		}

	case settingsWMKeyDown, settingsWMSysKeyDown:
		if s.page != settingsPageMain {
			if s.handleAudioPageKey(uintptr(wParam), lParam) {
				return 0
			}
			break
		}
		if s.recording || s.recordingSub {
			s.handleKey(uintptr(wParam), lParam)
			return 0
		}
		if wParam == settingsVKEscape || wParam == settingsVKReturn {
			procSettingsDestroyWindow.Call(hwnd)
			return 0
		}

	case settingsWMChar:
		if s.page != settingsPageMain || s.recording || s.recordingSub {
			return 0
		}

	case settingsWMSysChar:
		if s.page != settingsPageMain || s.recording || s.recordingSub {
			return 0
		}

	case settingsWMClose:
		procSettingsDestroyWindow.Call(hwnd)
		return 0

	case settingsWMDPICHanged:
		dpi := int(wParam & 0xffff)
		if dpi >= 96 {
			s.dpi = dpi
			s.releaseBackBuffer()
			s.recreateFonts()
			s.recreatePens()
			s.applyWindowShape()
			lay := s.layout()
			work := settingsWorkArea()
			x := work.Left + (work.Right-work.Left-lay.w)/2
			y := work.Top + (work.Bottom-work.Top-lay.h)/2
			if x < work.Left {
				x = work.Left
			}
			if y < work.Top {
				y = work.Top
			}
			procSettingsSetWindowPos.Call(
				hwnd, 0,
				uintptr(x), uintptr(y),
				uintptr(lay.w), uintptr(lay.h),
				uintptr(settingsSWPNoZOrder|settingsSWPNoAct),
			)
			procSettingsInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0

	case settingsWMDestroy:
		s.cleanup()
		if activeSettings == s {
			activeSettings = nil
		}
		return 0
	}

	ret, _, _ := procSettingsDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

// ---- Status dialog ----

func (a *App) showStatusDialog() {
	hotkey := strings.TrimSpace(hotkeyCfg.Key)
	if hotkey == "" {
		hotkey = "未设置"
	}

	autostart := "未开启"
	if on, err := store.AutostartEnabled(); err != nil {
		log.Printf("[STATUS] read autostart failed: %v", err)
		autostart = "读取失败"
	} else if on {
		autostart = "已开启"
	}

	deviceID := "未找到"
	tokenState := "未保存"
	creds, ok, err := store.LoadCredentials()
	if err != nil {
		log.Printf("[STATUS] load credentials failed: %v", err)
		deviceID = "读取失败"
	} else if ok && creds != nil {
		if strings.TrimSpace(creds.DeviceID) != "" {
			deviceID = creds.DeviceID
		}
		if creds.Token != "" {
			tokenState = "已保存（已隐藏）"
		}
	}

	subHotkey := a.subtitleHotkeyKey()
	subCfg := a.subtitleConfig()
	inputDevice := "系统默认"
	if devices, err := mic.ListDevices(); err != nil {
		log.Printf("[STATUS] list input devices failed: %v", err)
	} else {
		preferred := mic.PreferredDeviceID()
		for _, d := range devices {
			name := strings.TrimSpace(d.Name)
			if name == "" {
				continue
			}
			if preferred != 0 && preferred != mic.DefaultDeviceID {
				if d.ID == preferred {
					inputDevice = name
					break
				}
			} else if d.IsDefault {
				inputDevice = name + "（系统默认）"
				break
			}
		}
	}
	subInputName := subtitleAudioInputName()
	translateState := "关闭"
	if subCfg.TranslateToChinese {
		translateState = "开启"
	}
	text := fmt.Sprintf(
		"当前快捷键：%s\n字幕快捷键：%s\n麦克风输入：%s\n字幕输入：%s\n开机启动：%s\nDeviceID：%s\nToken：%s\n\n"+
			"实时字幕：字号 %d px / %d 行 / 不透明度 %d%% / 宽度 %d px\n"+
			"语言模式：自动识别中文（含方言口音）/英文/中英混输，无需切换；不支持日语、韩语等\n"+
			"自动翻译：%s\n\n"+
			"调试日志：默认不写文件\n"+
			"设置环境变量 DOUBAOIME_DEBUG=1 后写入：\n"+
			"%%TEMP%%\\doubaoime-debug.log",
		hotkey, subHotkey, inputDevice, subInputName, autostart, deviceID, tokenState,
		subCfg.FontSize, subCfg.Lines, subCfg.Opacity, subCfg.Width, translateState,
	)
	title := settingsUTF16Ptr("豆包语音输入 - 状态")
	body := settingsUTF16Ptr(text)
	flags := uintptr(settingsMBOK | settingsMBInfo | settingsMBSetForgr)
	procSettingsMessageBoxW.Call(0, uintptr(unsafe.Pointer(body)), uintptr(unsafe.Pointer(title)), flags)
}
