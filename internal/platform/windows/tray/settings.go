//go:build windows

package tray

import (
	"fmt"
	"log"
	"runtime"
	"strings"
	"syscall"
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

var (
	settingsWndProcAddr     uintptr
	settingsClassRegistered bool
	activeSettings          *settingsState
)

type settingsStepperLayout struct {
	label RECT
	minus RECT
	val   RECT
	plus  RECT
}

type settingsLayout struct {
	w, h            int32
	title           RECT
	closeBtn        RECT
	dictHotkeyLbl   RECT
	dictHotkeyBtn   RECT
	subHotkeyLbl    RECT
	subHotkeyBtn    RECT
	hint            RECT
	divider1Y       int32
	subTitle        RECT
	fontStep        settingsStepperLayout
	linesStep       settingsStepperLayout
	opacityStep     settingsStepperLayout
	widthStep       settingsStepperLayout
	clickLbl        RECT
	clickToggle     RECT
	lockLbl         RECT
	lockToggle      RECT
	posLbl          RECT
	posResetBtn     RECT
	translateLbl    RECT
	translateDesc   RECT
	translateToggle RECT
	divider2Y       int32
	langLbl         RECT
	langNote        RECT
	divider3Y       int32
	audioTitle      RECT
	dictMicRow      RECT
	subAudioRow     RECT
	divider4Y       int32
	autoLbl         RECT
	autoDesc        RECT
	autoToggle      RECT
	ballLbl         RECT
	ballDesc        RECT
	ballToggle      RECT
	divider5Y       int32
	status          RECT
	doneBtn         RECT
	escHint         RECT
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

func (s *settingsState) scale(v int32) int32 {
	return scaleDPI(s.dpi, v)
}

func (s *settingsState) stepperLayout(x, y, colW int32) settingsStepperLayout {
	h := s.scale(30)
	btnW := s.scale(26)
	valW := s.scale(62)
	gap := s.scale(4)
	plus := RECT{Left: x + colW - btnW, Top: y, Right: x + colW, Bottom: y + h}
	val := RECT{Left: plus.Left - gap - valW, Top: y, Right: plus.Left - gap, Bottom: y + h}
	minus := RECT{Left: val.Left - gap - btnW, Top: y, Right: val.Left - gap, Bottom: y + h}
	label := RECT{Left: x, Top: y, Right: minus.Left - s.scale(6), Bottom: y + h}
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
		title:         RECT{Left: pad, Top: titleTop, Right: s.scale(280), Bottom: titleTop + titleH},
		closeBtn:      RECT{Left: w - s.scale(22) - closeSize, Top: closeTop, Right: w - s.scale(22), Bottom: closeTop + closeSize},
		dictHotkeyLbl: RECT{Left: leftX, Top: hkLblTop, Right: leftX + colW, Bottom: hkLblTop + hkLblH},
		dictHotkeyBtn: RECT{Left: leftX, Top: hkTop, Right: leftX + colW, Bottom: hkTop + hkH},
		subHotkeyLbl:  RECT{Left: rightX, Top: hkLblTop, Right: rightX + colW, Bottom: hkLblTop + hkLblH},
		subHotkeyBtn:  RECT{Left: rightX, Top: hkTop, Right: rightX + colW, Bottom: hkTop + hkH},
		hint:          RECT{Left: pad, Top: hintTop, Right: w - pad, Bottom: hintTop + hintH},
		divider1Y:     divider1Y,
		subTitle:      RECT{Left: pad, Top: subTitleTop, Right: w - pad, Bottom: subTitleTop + subTitleH},
		fontStep:      s.stepperLayout(leftX, row1Y, colW),
		linesStep:     s.stepperLayout(rightX, row1Y, colW),
		opacityStep:   s.stepperLayout(leftX, row2Y, colW),
		widthStep:     s.stepperLayout(rightX, row2Y, colW),
		clickLbl:      RECT{Left: leftX, Top: toggleTop, Right: leftX + colW - toggleW - s.scale(8), Bottom: toggleTop + toggleRowH},
		clickToggle:   RECT{Left: leftX + colW - toggleW, Top: toggleY, Right: leftX + colW, Bottom: toggleY + toggleH},
		lockLbl:       RECT{Left: rightX, Top: toggleTop, Right: rightX + colW - toggleW - s.scale(8), Bottom: toggleTop + toggleRowH},
		lockToggle:    RECT{Left: rightX + colW - toggleW, Top: toggleY, Right: rightX + colW, Bottom: toggleY + toggleH},
		posLbl:        RECT{Left: leftX, Top: posTop, Right: w - pad - resetW - s.scale(10), Bottom: posTop + posH},
		posResetBtn:   RECT{Left: w - pad - resetW, Top: posTop, Right: w - pad, Bottom: posTop + posH},
		translateLbl:  RECT{Left: pad, Top: translateTop, Right: w - pad - translateToggleW - s.scale(12), Bottom: translateTop + translateLblH},
		translateDesc: RECT{Left: pad, Top: translateTop + translateLblH, Right: w - pad - translateToggleW - s.scale(12), Bottom: translateTop + translateRowH},
		translateToggle: RECT{
			Left:   w - pad - translateToggleW,
			Top:    translateToggleTop,
			Right:  w - pad,
			Bottom: translateToggleTop + translateToggleH,
		},
		divider2Y:   divider2Y,
		langLbl:     RECT{Left: pad, Top: langLblTop, Right: w - pad, Bottom: langLblTop + langLblH},
		langNote:    RECT{Left: pad, Top: langNoteTop, Right: w - pad, Bottom: langNoteTop + langNoteH},
		divider3Y:   divider3Y,
		audioTitle:  RECT{Left: pad, Top: audioTitleTop, Right: w - pad, Bottom: audioTitleTop + audioTitleH},
		dictMicRow:  RECT{Left: pad, Top: dictMicRowTop, Right: w - pad, Bottom: dictMicRowTop + audioRowH},
		subAudioRow: RECT{Left: pad, Top: subAudioRowTop, Right: w - pad, Bottom: subAudioRowTop + audioRowH},
		divider4Y:   divider4Y,
		autoLbl:     RECT{Left: leftX, Top: autoTop, Right: autoToggleX - toggleTextGap, Bottom: autoTop + s.scale(20)},
		autoDesc:    RECT{Left: leftX, Top: autoTop + s.scale(20), Right: autoToggleX - toggleTextGap, Bottom: autoTop + s.scale(38)},
		autoToggle:  RECT{Left: autoToggleX, Top: autoToggleTop, Right: autoToggleX + autoToggleW, Bottom: autoToggleTop + autoToggleH},
		ballLbl:     RECT{Left: rightX, Top: autoTop, Right: ballToggleX - toggleTextGap, Bottom: autoTop + s.scale(20)},
		ballDesc:    RECT{Left: rightX, Top: autoTop + s.scale(20), Right: ballToggleX - toggleTextGap, Bottom: autoTop + s.scale(38)},
		ballToggle:  RECT{Left: ballToggleX, Top: autoToggleTop, Right: ballToggleX + autoToggleW, Bottom: autoToggleTop + autoToggleH},
		divider5Y:   divider5Y,
		status:      RECT{Left: pad, Top: statusTop, Right: w - pad, Bottom: statusTop + statusH},
		doneBtn:     RECT{Left: w - pad - doneW, Top: doneTop, Right: w - pad, Bottom: doneTop + doneH},
		escHint:     RECT{Left: pad, Top: doneTop, Right: w - pad - doneW - s.scale(8), Bottom: doneTop + doneH},
	}
}

func settingsShowMessage(title, text string, isError bool) {
	flags := uintptr(MB_OK | MB_ICONWARNING)
	if isError {
		flags = MB_OK | MB_ICONWARNING
	}
	t := utf16Ptr(text)
	cap := utf16Ptr(title)
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(cap)), flags)
}

// ---- GDI helpers ----

func (s *settingsState) addBrush(color uintptr) uintptr {
	h, _, _ := procCreateSolidBrush.Call(color)
	if h != 0 {
		s.brushes = append(s.brushes, h)
	}
	return h
}

func (s *settingsState) initPalette() {
	if s.nullPen == 0 {
		s.nullPen, _, _ = procGetStockObject.Call(NULL_PEN)
	}
	s.brBg = s.addBrush(rgb(24, 27, 37))               // #181B25
	s.brSurface = s.addBrush(rgb(32, 36, 52))          // #202434
	s.brSurfaceHover = s.addBrush(rgb(40, 45, 65))     // #282D41
	s.brSurfacePressed = s.addBrush(rgb(46, 52, 75))   // #2E344B
	s.brRecordingBg = s.addBrush(rgb(34, 34, 56))      // #222238
	s.brBorder = s.addBrush(rgb(52, 59, 82))           // #343B52
	s.brDivider = s.addBrush(rgb(42, 48, 66))          // #2A3042
	s.brAccent = s.addBrush(rgb(158, 140, 255))        // #9E8CFF
	s.brAccentHover = s.addBrush(rgb(180, 166, 255))   // #B4A6FF
	s.brAccentPressed = s.addBrush(rgb(134, 116, 230)) // #8674E6
	s.brToggleOff = s.addBrush(rgb(48, 55, 77))        // #30374D
	s.brToggleOffHover = s.addBrush(rgb(60, 68, 94))   // #3C445E
	s.brToggleOffDown = s.addBrush(rgb(70, 78, 108))   // #464E6C
	s.brCloseHover = s.addBrush(rgb(58, 40, 48))       // #3A2830
	s.brKnobOn = s.addBrush(rgb(255, 255, 255))
	s.brKnobOff = s.addBrush(rgb(196, 202, 220)) // #C4CADC
	s.brKnobOnHover = s.addBrush(rgb(255, 255, 255))
	s.brSuccess = s.addBrush(rgb(61, 220, 151)) // #3DDC97
	s.brError = s.addBrush(rgb(255, 107, 107))  // #FF6B6B
	s.brSelected = s.addBrush(rgb(47, 44, 82))  // #2F2C52
	s.brScrollThumb = s.addBrush(rgb(88, 98, 128))
}

func (s *settingsState) deletePens() {
	for _, h := range s.pens {
		procDeleteObject.Call(h)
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
	borderPen, _, _ := procCreatePen.Call(0, uintptr(w), rgb(52, 59, 82))
	if borderPen != 0 {
		s.pens = append(s.pens, borderPen)
		s.penBorder = borderPen
	}
	accentPen, _, _ := procCreatePen.Call(0, uintptr(w), rgb(158, 140, 255))
	if accentPen != 0 {
		s.pens = append(s.pens, accentPen)
		s.penAccent = accentPen
	}
}

func (s *settingsState) createFont(px int32, weight uintptr, face string) uintptr {
	name := utf16Ptr(face)
	f, _, _ := procCreateFontW.Call(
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
		procDeleteObject.Call(h)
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
			procSelectObject.Call(s.memDC, s.memOldBmp)
			s.memOldBmp = 0
		}
		if s.memBmp != 0 {
			procDeleteObject.Call(s.memBmp)
			s.memBmp = 0
		}
		procDeleteDC.Call(s.memDC)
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
		s.memDC, _, _ = procCreateCompatibleDC.Call(hdc)
		if s.memDC == 0 {
			return 0
		}
	}
	if s.memBmp == 0 || s.memW != w || s.memH != h {
		if s.memBmp != 0 {
			if s.memOldBmp != 0 {
				procSelectObject.Call(s.memDC, s.memOldBmp)
				s.memOldBmp = 0
			}
			procDeleteObject.Call(s.memBmp)
			s.memBmp = 0
		}
		bmp, _, _ := procCreateCompatibleBmp.Call(hdc, uintptr(w), uintptr(h))
		if bmp == 0 {
			return 0
		}
		old, _, _ := procSelectObject.Call(s.memDC, bmp)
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
		procDeleteObject.Call(h)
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

func (s *settingsState) invalidate() {
	if s.hwnd != 0 {
		procInvalidateRect.Call(s.hwnd, 0, 0)
	}
}

func (s *settingsState) paint(hdc uintptr) {
	var rc RECT
	procGetClientRect.Call(s.hwnd, uintptr(unsafe.Pointer(&rc)))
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
	procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, SRCCOPY)
}

func (s *settingsState) drawHotkeyButton(hdc uintptr, r RECT, keyText string, rec bool, hitID int, textColor, mutedColor uintptr) {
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
	roundRectGDI(hdc, r, s.scale(10), btnFill, btnPen)

	sideW := s.scale(58)
	sideRect := RECT{
		Left:   r.Right - s.scale(12) - sideW,
		Top:    r.Top,
		Right:  r.Right - s.scale(12),
		Bottom: r.Bottom,
	}
	keyRect := RECT{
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
		keyColor = rgb(180, 166, 255)
		sideText = "Esc 取消"
	}
	drawTextGDI(hdc, s.fontKey, keyColor, keyText, keyRect,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS|DT_NOPREFIX)
	drawTextGDI(hdc, s.fontSmall, mutedColor, sideText, sideRect,
		DT_RIGHT|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
}

func (s *settingsState) drawToggle(hdc uintptr, r RECT, on bool, hitID int) {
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
	roundRectGDI(hdc, r, toggleRadius, track, s.nullPen)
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
	fillEllipseBrush(hdc, knobCX, knobCY, knobD, knobD, knobBrush, s.nullPen)
}

func (s *settingsState) drawStepButton(hdc uintptr, r RECT, glyph string, hitID int, textColor uintptr) {
	fill := s.brSurface
	pen := s.penBorder
	if s.pressed == hitID {
		fill = s.brSurfacePressed
		pen = s.penAccent
	} else if s.hover == hitID {
		fill = s.brSurfaceHover
		pen = s.penAccent
	}
	roundRectGDI(hdc, r, s.scale(6), fill, pen)
	drawTextGDI(hdc, s.fontBodyBold, textColor, glyph, r,
		DT_CENTER|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
}

func (s *settingsState) drawStepper(hdc uintptr, st settingsStepperLayout, label, value string, textColor uintptr, minusHit, plusHit int) {
	drawTextGDI(hdc, s.fontBody, textColor, label, st.label,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS|DT_NOPREFIX)
	roundRectGDI(hdc, st.val, s.scale(6), s.brBg, s.penBorder)
	drawTextGDI(hdc, s.fontBodyBold, textColor, value, st.val,
		DT_CENTER|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
	s.drawStepButton(hdc, st.minus, "-", minusHit, textColor)
	s.drawStepButton(hdc, st.plus, "+", plusHit, textColor)
}

func (s *settingsState) drawCloseButton(hdc uintptr, r RECT, mutedColor uintptr) {
	closeFill := s.brBg
	closeText := mutedColor
	if s.pressed == settingsHitClose {
		closeFill = s.brSurfacePressed
		closeText = rgb(255, 255, 255)
	} else if s.hover == settingsHitClose {
		closeFill = s.brCloseHover
		closeText = rgb(255, 255, 255)
	}
	roundRectGDI(hdc, r, s.scale(8), closeFill, s.nullPen)
	drawTextGDI(hdc, s.fontBodyBold, closeText, "×", r,
		DT_CENTER|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
}

func (s *settingsState) drawAudioSelectRow(hdc uintptr, r RECT, label, value string, hitID int, textColor, valueColor, mutedColor uintptr) {
	fill := s.brSurface
	pen := s.penBorder
	if s.pressed == hitID {
		fill = s.brSurfacePressed
		pen = s.penAccent
	} else if s.hover == hitID {
		fill = s.brSurfaceHover
		pen = s.penAccent
	}
	roundRectGDI(hdc, r, s.scale(10), fill, pen)

	labelW := s.scale(92)
	labelRect := RECT{
		Left:   r.Left + s.scale(14),
		Top:    r.Top,
		Right:  r.Left + s.scale(14) + labelW,
		Bottom: r.Bottom,
	}
	drawTextGDI(hdc, s.fontBody, textColor, label, labelRect,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)

	chevW := s.scale(18)
	valRight := r.Right - s.scale(10) - chevW - s.scale(4)
	valRect := RECT{
		Left:   labelRect.Right + s.scale(8),
		Top:    r.Top,
		Right:  valRight,
		Bottom: r.Bottom,
	}
	if strings.TrimSpace(value) == "" {
		value = "未设置"
	}
	drawTextGDI(hdc, s.fontBodyBold, valueColor, value, valRect,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS|DT_NOPREFIX)

	chevColor := mutedColor
	if s.hover == hitID || s.pressed == hitID {
		chevColor = rgb(180, 166, 255)
	}
	chevRect := RECT{
		Left:   valRight + s.scale(2),
		Top:    r.Top,
		Right:  r.Right - s.scale(8),
		Bottom: r.Bottom,
	}
	drawTextGDI(hdc, s.fontBodyBold, chevColor, "›", chevRect,
		DT_CENTER|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
}

func (s *settingsState) paintContent(hdc uintptr, rc RECT) {
	w := rc.Right - rc.Left
	h := rc.Bottom - rc.Top
	lay := s.layout()

	procSetBkMode.Call(hdc, TRANSPARENT)
	fillRectBrush(hdc, RECT{Left: 0, Top: 0, Right: w, Bottom: h}, s.brBg)

	bw := s.scale(1)
	if bw < 1 {
		bw = 1
	}
	fillRectBrush(hdc, RECT{Left: 0, Top: 0, Right: w, Bottom: bw}, s.brBorder)
	fillRectBrush(hdc, RECT{Left: 0, Top: h - bw, Right: w, Bottom: h}, s.brBorder)
	fillRectBrush(hdc, RECT{Left: 0, Top: 0, Right: bw, Bottom: h}, s.brBorder)
	fillRectBrush(hdc, RECT{Left: w - bw, Top: 0, Right: w, Bottom: h}, s.brBorder)

	accentH := s.scale(3)
	if accentH < 1 {
		accentH = 1
	}
	fillRectBrush(hdc, RECT{Left: 0, Top: 0, Right: w, Bottom: accentH}, s.brAccent)

	if s.page != settingsPageMain {
		s.paintAudioPageContent(hdc, w, h)
		return
	}

	textColor := rgb(238, 240, 247)
	mutedColor := rgb(154, 163, 186)
	sectionColor := rgb(176, 184, 205)

	// Header
	drawTextGDI(hdc, s.fontTitle, textColor, "设置", lay.title,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)

	// Close button
	s.drawCloseButton(hdc, lay.closeBtn, mutedColor)

	// Hotkeys section (dictation + subtitle)
	drawTextGDI(hdc, s.fontSection, sectionColor, "听写快捷键", lay.dictHotkeyLbl,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
	drawTextGDI(hdc, s.fontSection, sectionColor, "字幕快捷键", lay.subHotkeyLbl,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
	s.drawHotkeyButton(hdc, lay.dictHotkeyBtn, hotkeyCfg.Key, s.recording, settingsHitHotkey, textColor, mutedColor)
	s.drawHotkeyButton(hdc, lay.subHotkeyBtn, s.subCfg.Hotkey, s.recordingSub, settingsHitSubHotkey, textColor, mutedColor)

	hintText := "点击快捷键按钮后按下新的组合键，需包含修饰键（如 Ctrl+Shift+Z）"
	hintColor := rgb(140, 149, 174)
	if s.recording || s.recordingSub {
		hintText = "请按住修饰键（Ctrl / Alt / Shift / Win）再按目标按键"
		hintColor = rgb(158, 140, 255)
	}
	drawTextGDI(hdc, s.fontSmall, hintColor, hintText, lay.hint,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS|DT_NOPREFIX)

	divH := s.scale(1)
	if divH < 1 {
		divH = 1
	}
	fillRectBrush(hdc, RECT{Left: lay.dictHotkeyBtn.Left, Top: lay.divider1Y, Right: w - s.scale(24), Bottom: lay.divider1Y + divH}, s.brDivider)

	// Subtitle appearance section
	drawTextGDI(hdc, s.fontBodyBold, textColor, "实时字幕", lay.subTitle,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
	s.drawStepper(hdc, lay.fontStep, "字号", fmt.Sprintf("%d px", s.subCfg.FontSize), textColor, settingsHitFontMinus, settingsHitFontPlus)
	s.drawStepper(hdc, lay.linesStep, "行数", fmt.Sprintf("%d 行", s.subCfg.Lines), textColor, settingsHitLinesMinus, settingsHitLinesPlus)
	s.drawStepper(hdc, lay.opacityStep, "不透明度", fmt.Sprintf("%d%%", s.subCfg.Opacity), textColor, settingsHitOpacityMinus, settingsHitOpacityPlus)
	s.drawStepper(hdc, lay.widthStep, "宽度", fmt.Sprintf("%d px", s.subCfg.Width), textColor, settingsHitWidthMinus, settingsHitWidthPlus)

	drawTextGDI(hdc, s.fontBody, textColor, "点击穿透", lay.clickLbl,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
	s.drawToggle(hdc, lay.clickToggle, s.subCfg.ClickThrough, settingsHitClickThrough)
	drawTextGDI(hdc, s.fontBody, textColor, "锁定位置", lay.lockLbl,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
	s.drawToggle(hdc, lay.lockToggle, s.subCfg.Locked, settingsHitLocked)

	drawTextGDI(hdc, s.fontSmall, mutedColor, "字幕位置（拖动字幕窗后自动保存）", lay.posLbl,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS|DT_NOPREFIX)
	resetFill := s.brSurface
	resetPen := s.penBorder
	if s.pressed == settingsHitResetPos {
		resetFill = s.brSurfacePressed
		resetPen = s.penAccent
	} else if s.hover == settingsHitResetPos {
		resetFill = s.brSurfaceHover
		resetPen = s.penAccent
	}
	roundRectGDI(hdc, lay.posResetBtn, s.scale(8), resetFill, resetPen)
	drawTextGDI(hdc, s.fontBody, textColor, "恢复默认位置", lay.posResetBtn,
		DT_CENTER|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)

	drawTextGDI(hdc, s.fontBody, textColor, "自动翻译为中文", lay.translateLbl,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
	drawTextGDI(hdc, s.fontSmall, mutedColor,
		"英文识别结果经豆包官方翻译接口转为中文（约 0.5~1.5 秒延迟）",
		lay.translateDesc, DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS|DT_NOPREFIX)
	s.drawToggle(hdc, lay.translateToggle, s.subCfg.TranslateToChinese, settingsHitTranslateToChinese)

	fillRectBrush(hdc, RECT{Left: lay.dictHotkeyBtn.Left, Top: lay.divider2Y, Right: w - s.scale(24), Bottom: lay.divider2Y + divH}, s.brDivider)

	// Language mode (read-only)
	drawTextGDI(hdc, s.fontBodyBold, textColor, "语言模式", lay.langLbl,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
	drawTextGDI(hdc, s.fontSmall, rgb(176, 184, 205),
		"自动识别中文（含方言口音）/英文/中英混输，无需切换；不支持日语、韩语等\n"+
			"自动翻译为中文默认关闭，开启后调用官方翻译接口（非流式 0.5~1.5 秒延迟）",
		lay.langNote, DT_LEFT|DT_WORDBREAK|DT_NOPREFIX)

	fillRectBrush(hdc, RECT{Left: lay.dictHotkeyBtn.Left, Top: lay.divider3Y, Right: w - s.scale(24), Bottom: lay.divider3Y + divH}, s.brDivider)

	// Audio input section
	drawTextGDI(hdc, s.fontBodyBold, textColor, "音频输入", lay.audioTitle,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
	dictMicText := s.dictMicName
	if strings.TrimSpace(dictMicText) == "" {
		dictMicText = "系统默认（自动选择）"
	}
	subInputText := s.subInputName
	if strings.TrimSpace(subInputText) == "" {
		subInputText = "系统声音（默认）"
	}
	audioValueColor := rgb(196, 202, 220)
	s.drawAudioSelectRow(hdc, lay.dictMicRow, "听写麦克风", dictMicText, settingsHitDictMicRow, textColor, audioValueColor, mutedColor)
	s.drawAudioSelectRow(hdc, lay.subAudioRow, "字幕输入", subInputText, settingsHitSubAudioRow, textColor, audioValueColor, mutedColor)

	fillRectBrush(hdc, RECT{Left: lay.dictHotkeyBtn.Left, Top: lay.divider4Y, Right: w - s.scale(24), Bottom: lay.divider4Y + divH}, s.brDivider)

	// Autostart / persistent floating ball section (two-column row)
	drawTextGDI(hdc, s.fontBodyBold, textColor, "开机启动", lay.autoLbl,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
	drawTextGDI(hdc, s.fontSmall, mutedColor, "登录 Windows 时自动启动", lay.autoDesc,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS|DT_NOPREFIX)
	s.drawToggle(hdc, lay.autoToggle, s.autoEnabled, settingsHitToggle)
	drawTextGDI(hdc, s.fontBodyBold, textColor, "常驻悬浮球", lay.ballLbl,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
	drawTextGDI(hdc, s.fontSmall, mutedColor, "桌面悬浮球，点按开始听写", lay.ballDesc,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS|DT_NOPREFIX)
	s.drawToggle(hdc, lay.ballToggle, s.ballEnabled, settingsHitFloatingBall)

	fillRectBrush(hdc, RECT{Left: lay.dictHotkeyBtn.Left, Top: lay.divider5Y, Right: w - s.scale(24), Bottom: lay.divider5Y + divH}, s.brDivider)

	// Status / feedback line
	statusText := s.status
	statusColor := mutedColor
	switch s.statusLevel {
	case settingsStatusSuccess:
		statusColor = rgb(61, 220, 151)
	case settingsStatusError:
		statusColor = rgb(255, 107, 107)
	}
	if statusText == "" {
		statusText = "更改即时生效，保存在注册表中"
	}
	drawTextGDI(hdc, s.fontBody, statusColor, statusText, lay.status,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS|DT_NOPREFIX)

	// Footer
	drawTextGDI(hdc, s.fontSmall, mutedColor, "Esc 关闭", lay.escHint,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
	doneFill := s.brAccent
	if s.pressed == settingsHitDone {
		doneFill = s.brAccentPressed
	} else if s.hover == settingsHitDone {
		doneFill = s.brAccentHover
	}
	roundRectGDI(hdc, lay.doneBtn, s.scale(10), doneFill, s.nullPen)
	drawTextGDI(hdc, s.fontBodyBold, rgb(255, 255, 255), "完成", lay.doneBtn,
		DT_CENTER|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
}

// ---- Input handling ----

func (s *settingsState) hitTest(x, y int32) int {
	if s.page != settingsPageMain {
		return s.audioHitTest(x, y)
	}
	lay := s.layout()
	switch {
	case rectContains(lay.closeBtn, x, y):
		return settingsHitClose
	case rectContains(lay.dictHotkeyBtn, x, y):
		return settingsHitHotkey
	case rectContains(lay.subHotkeyBtn, x, y):
		return settingsHitSubHotkey
	case rectContains(lay.fontStep.minus, x, y):
		return settingsHitFontMinus
	case rectContains(lay.fontStep.plus, x, y):
		return settingsHitFontPlus
	case rectContains(lay.linesStep.minus, x, y):
		return settingsHitLinesMinus
	case rectContains(lay.linesStep.plus, x, y):
		return settingsHitLinesPlus
	case rectContains(lay.opacityStep.minus, x, y):
		return settingsHitOpacityMinus
	case rectContains(lay.opacityStep.plus, x, y):
		return settingsHitOpacityPlus
	case rectContains(lay.widthStep.minus, x, y):
		return settingsHitWidthMinus
	case rectContains(lay.widthStep.plus, x, y):
		return settingsHitWidthPlus
	case rectContains(lay.clickToggle, x, y):
		return settingsHitClickThrough
	case rectContains(lay.lockToggle, x, y):
		return settingsHitLocked
	case rectContains(lay.posResetBtn, x, y):
		return settingsHitResetPos
	case rectContains(lay.translateToggle, x, y):
		return settingsHitTranslateToChinese
	case rectContains(lay.ballToggle, x, y):
		return settingsHitFloatingBall
	case rectContains(lay.dictMicRow, x, y):
		return settingsHitDictMicRow
	case rectContains(lay.subAudioRow, x, y):
		return settingsHitSubAudioRow
	case rectContains(lay.autoToggle, x, y):
		return settingsHitToggle
	case rectContains(lay.doneBtn, x, y):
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
			procSetFocus.Call(s.hwnd)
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
			procSetFocus.Call(s.hwnd)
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
			procDestroyWindow.Call(s.hwnd)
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
	title := utf16Ptr("豆包语音输入")
	body := utf16Ptr(text)
	procMessageBoxW.Call(owner, uintptr(unsafe.Pointer(body)), uintptr(unsafe.Pointer(title)), uintptr(MB_OK|MB_ICONWARNING))
	if s != nil && activeSettings == s && s.hwnd != 0 {
		procSetForegroundWindow.Call(s.hwnd)
		procSetFocus.Call(s.hwnd)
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

func settingsIsModifierVK(vk uintptr) bool {
	switch vk {
	case 0x10, 0x11, 0x12, 0x5B, 0x5C,
		0xA0, 0xA1, 0xA2, 0xA3, 0xA4, 0xA5:
		return true
	}
	return false
}

func (s *settingsState) handleKey(vk uintptr, lParam uintptr) {
	if vk == VK_ESCAPE {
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
	keyName, ok := hotkeyKeyName(vk)
	if !ok {
		s.setStatus("不支持该按键，请使用字母、数字、F1-F12 或方向键", settingsStatusError)
		return
	}
	mod := hotkeyCurrentModifiers()
	if mod == 0 {
		s.setStatus("请至少按住一个修饰键（Ctrl / Alt / Shift / Win）", settingsStatusError)
		return
	}
	name := hotkeyFormat(mod, keyName)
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

	procUnregisterHotKey.Call(a.hwnd, uintptr(a.hotkeyID))
	r, _, _ := procRegisterHotKey.Call(a.hwnd, uintptr(a.hotkeyID), mod, vk)
	if r == 0 {
		if oldEnabled {
			if rr, _, _ := procRegisterHotKey.Call(a.hwnd, uintptr(a.hotkeyID), oldMod, oldVk); rr == 0 {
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
		procUnregisterHotKey.Call(a.hwnd, uintptr(a.hotkeyID))
		if oldEnabled {
			procRegisterHotKey.Call(a.hwnd, uintptr(a.hotkeyID), oldMod, oldVk)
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

	procUnregisterHotKey.Call(a.hwnd, hotkeyIDSubtitle)
	r, _, _ := procRegisterHotKey.Call(a.hwnd, hotkeyIDSubtitle, mod, vk)
	if r == 0 {
		if oldErr == nil {
			if rr, _, _ := procRegisterHotKey.Call(a.hwnd, hotkeyIDSubtitle, oldMod, oldVk); rr == 0 {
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
		procUnregisterHotKey.Call(a.hwnd, hotkeyIDSubtitle)
		if oldErr == nil {
			procRegisterHotKey.Call(a.hwnd, hotkeyIDSubtitle, oldMod, oldVk)
		}
		log.Printf("[SETTINGS] save subtitle hotkey %s failed: %v", name, err)
		s.recordingSub = false
		s.setStatus("保存失败，已恢复原字幕快捷键 "+oldKey, settingsStatusError)
		settingsMessageBox(s.hwnd, fmt.Sprintf("保存字幕快捷键失败：\n%v\n已恢复原字幕快捷键 %s。", err, oldKey), s)
		return
	}
	s.subCfg = newCfg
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
	arrow, _, _ := procLoadCursorW.Call(0, uintptr(IDC_ARROW))
	className := utf16Ptr(settingsWindowClass)
	wc := WNDCLASSEX{
		Size:       uint32(unsafe.Sizeof(WNDCLASSEX{})),
		Style:      CS_VREDRAW | CS_HREDRAW,
		WndProc:    settingsWndProcAddr,
		Instance:   instance,
		Cursor:     arrow,
		Background: 0,
		ClassName:  className,
	}
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom != 0 {
		settingsClassRegistered = true
		return true
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == ERROR_CLASS_ALREADY_EXISTS {
		settingsClassRegistered = true
		return true
	}
	log.Printf("[SETTINGS] RegisterClassExW failed: %v", callErr)
	return false
}

func (s *settingsState) applyWindowShape() {
	lay := s.layout()
	applyRoundedWindowShape(s.hwnd, lay.w, lay.h, s.dpi)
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
	arrow, _, _ := procLoadCursorW.Call(0, uintptr(IDC_ARROW))
	s.cursorArrow = arrow
	hand, _, _ := procLoadCursorW.Call(0, uintptr(IDC_HAND))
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

func (a *App) showSettingsDialog() {
	if activeSettings != nil {
		activateDialogWindow(activeSettings.hwnd)
		return
	}

	instance := a.instance
	if instance == 0 {
		instance, _, _ = procGetModuleHandleW.Call(0)
	}
	if !settingsEnsureClass(instance) {
		settingsShowMessage("豆包语音输入", "无法初始化设置窗口。", true)
		return
	}

	s := newSettingsState(a)
	lay := s.layout()
	work := workAreaAtCursor()
	x := work.Left + (work.Right-work.Left-lay.w)/2
	y := work.Top + (work.Bottom-work.Top-lay.h)/2
	if x < work.Left {
		x = work.Left
	}
	if y < work.Top {
		y = work.Top
	}

	cls := utf16Ptr(settingsWindowClass)
	title := utf16Ptr("豆包语音输入 - 设置")
	hwnd, _, callErr := procCreateWindowExW.Call(
		uintptr(WS_EX_TOOLWINDOW),
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(title)),
		uintptr(WS_POPUP),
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
	activateDialogWindow(hwnd)
	procInvalidateRect.Call(hwnd, 0, 0)

	// Modal loop on the UI thread while the settings window is open.
	var msg MSG
	for activeSettings != nil {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		r := int32(ret)
		if r == -1 {
			continue
		}
		if r == 0 {
			if activeSettings != nil && activeSettings.hwnd != 0 {
				procDestroyWindow.Call(activeSettings.hwnd)
			}
			procPostQuitMessage.Call(msg.WParam)
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					log.Printf("[SETTINGS] Panic: %v", rec)
				}
			}()
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}()
	}
	if activeSettings == s {
		if s.hwnd != 0 {
			procDestroyWindow.Call(s.hwnd)
		}
		s.cleanup()
		activeSettings = nil
	}
	runtime.KeepAlive(s)
}

func settingsWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	s := activeSettings
	if s == nil || s.hwnd != hwnd {
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}

	switch msg {
	case WM_PAINT:
		var ps PAINTSTRUCT
		hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if hdc != 0 {
			s.paint(hdc)
			procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		}
		return 0

	case WM_ERASEBKGND:
		return 1

	case WM_NCHITTEST:
		x, y := pointFromLParam(lParam)
		pt := POINT{X: x, Y: y}
		procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
		if s.page != settingsPageMain {
			alay := s.audioLayout()
			if pt.Y >= 0 && pt.Y < s.scale(58) && !rectContains(alay.closeBtn, pt.X, pt.Y) && !rectContains(alay.backBtn, pt.X, pt.Y) {
				return HTCAPTION
			}
			return HTCLIENT
		}
		lay := s.layout()
		if pt.Y >= 0 && pt.Y < s.scale(58) && !rectContains(lay.closeBtn, pt.X, pt.Y) {
			return HTCAPTION
		}
		return HTCLIENT

	case WM_MOUSEMOVE:
		x, y := pointFromLParam(lParam)
		hit := s.hitTest(x, y)
		if hit != s.hover {
			s.hover = hit
			procInvalidateRect.Call(hwnd, 0, 0)
		}
		if !s.tracking {
			var tme trackMouseEventData
			tme.CbSize = uint32(unsafe.Sizeof(tme))
			tme.DwFlags = TME_LEAVE
			tme.HwndTrack = hwnd
			procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			s.tracking = true
		}
		return 0

	case WM_MOUSELEAVE:
		s.tracking = false
		if s.hover != 0 {
			s.hover = settingsHitNone
			procInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0

	case WM_SETCURSOR:
		if uint32(lParam&0xffff) == HTCLIENT {
			var pt POINT
			procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
			cur := s.cursorArrow
			if s.hitTest(pt.X, pt.Y) != settingsHitNone {
				cur = s.cursorHand
			}
			if cur != 0 {
				procSetCursor.Call(cur)
			}
			return 1
		}

	case WM_LBUTTONDOWN:
		x, y := pointFromLParam(lParam)
		hit := s.hitTest(x, y)
		if hit != settingsHitNone {
			s.pressed = hit
			if !s.captured {
				procSetCapture.Call(hwnd)
				s.captured = true
			}
			procInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0

	case WM_LBUTTONUP:
		x, y := pointFromLParam(lParam)
		hit := s.hitTest(x, y)
		p := s.pressed
		s.pressed = settingsHitNone
		if s.captured {
			procReleaseCapture.Call()
			s.captured = false
		}
		if p != settingsHitNone && hit == p {
			s.handleButton(p)
			return 0
		}
		procInvalidateRect.Call(hwnd, 0, 0)
		return 0

	case WM_CAPTURECHANGED:
		s.pressed = settingsHitNone
		s.captured = false
		procInvalidateRect.Call(hwnd, 0, 0)
		return 0

	case WM_MOUSEWHEEL:
		if s.page != settingsPageMain {
			delta := int32(int16(uint16((wParam >> 16) & 0xffff)))
			s.handleAudioWheel(delta)
			return 0
		}

	case WM_KEYDOWN, WM_SYSKEYDOWN:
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
		if wParam == VK_ESCAPE || wParam == VK_RETURN {
			procDestroyWindow.Call(hwnd)
			return 0
		}

	case WM_CHAR:
		if s.page != settingsPageMain || s.recording || s.recordingSub {
			return 0
		}

	case WM_SYSCHAR:
		if s.page != settingsPageMain || s.recording || s.recordingSub {
			return 0
		}

	case WM_CLOSE:
		procDestroyWindow.Call(hwnd)
		return 0

	case WM_DPICHANGED:
		dpi := int(wParam & 0xffff)
		if dpi >= 96 {
			s.dpi = dpi
			s.releaseBackBuffer()
			s.recreateFonts()
			s.recreatePens()
			s.applyWindowShape()
			lay := s.layout()
			work := workAreaAtCursor()
			x := work.Left + (work.Right-work.Left-lay.w)/2
			y := work.Top + (work.Bottom-work.Top-lay.h)/2
			if x < work.Left {
				x = work.Left
			}
			if y < work.Top {
				y = work.Top
			}
			procSetWindowPos.Call(
				hwnd, 0,
				uintptr(x), uintptr(y),
				uintptr(lay.w), uintptr(lay.h),
				uintptr(SWP_NOZORDER|SWP_NOACTIVATE),
			)
			procInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0

	case WM_DESTROY:
		s.cleanup()
		if activeSettings == s {
			activeSettings = nil
		}
		return 0
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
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
	title := utf16Ptr("豆包语音输入 - 状态")
	body := utf16Ptr(text)
	flags := uintptr(MB_OK | MB_ICONINFORMATION | MB_SETFOREGROUND)
	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(body)), uintptr(unsafe.Pointer(title)), flags)
}
