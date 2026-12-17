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

	"online_asr_go/internal/platform/windows/mic"
	"online_asr_go/internal/platform/windows/store"
)

const (
	micDlgWindowClass     = "DoubaoIMEMicSettingsWindow"
	micDlgMaxVisibleRows  = 8
	micDlgTimerID         = 1
	micDlgTimerCloseMs    = 420
	micDlgClassAlready    = 1410
	micDlgTimerNone       = 0
	micDlgHitNone         = -3
	micDlgHitClose        = -2
	micDlgHTClient        = 1
	micDlgHTCaption       = 2
	micDlgStatusNeutral   = 0
	micDlgStatusSuccess   = 1
	micDlgStatusError     = 2
	micDlgIDCArrow        = 32512
	micDlgIDCHand         = 32649
	micDlgTMELeave        = 0x0002
	micDlgVKEscape        = 0x1B
	micDlgVKReturn        = 0x0D
	micDlgVKUp            = 0x26
	micDlgVKDown          = 0x28
	micDlgVKHome          = 0x24
	micDlgVKEnd           = 0x23
	micDlgVKPrior         = 0x21
	micDlgVKNext          = 0x22
	micDlgWSPopup         = 0x80000000
	micDlgWSExToolWin     = 0x00000080
	micDlgSWShow          = 5
	micDlgSWPNoSize       = 0x0001
	micDlgSWPNoMove       = 0x0002
	micDlgSWPNoZOrder     = 0x0004
	micDlgSWPNoAct        = 0x0010
	micDlgMonDefault      = 2
	micDlgMonPrimary      = 1
	micDlgNullPenStock    = 8
	micDlgSRCCOPY         = 0x00CC0020
	micDlgTransparent     = 1
	micDlgDTLeft          = 0x00000000
	micDlgDTCenter        = 0x00000001
	micDlgDTRight         = 0x00000002
	micDlgDTVCenter       = 0x00000004
	micDlgDTWordBreak     = 0x00000010
	micDlgDTSingleLine    = 0x00000020
	micDlgDTEndEllipsis   = 0x00008000
	micDlgDTNoPrefix      = 0x00000800
	micDlgPS_SOLID        = 0
	micDlgCSVRedraw       = 1
	micDlgCSHRedraw       = 2
	micDlgCharsetGB2312   = 134
	micDlgFontQuality     = 5
	micDlgWMClose         = 0x0010
	micDlgWMPaint         = 0x000F
	micDlgWMEraseBkgnd    = 0x0014
	micDlgWMSetCursor     = 0x0020
	micDlgWMNCHitTest     = 0x0084
	micDlgWMKeyDown       = 0x0100
	micDlgWMChar          = 0x0102
	micDlgWMSysKeyDown    = 0x0104
	micDlgWMSysChar       = 0x0106
	micDlgWMTimer         = 0x0113
	micDlgWMMouseMove     = 0x0200
	micDlgWMLButtonDown   = 0x0201
	micDlgWMLButtonUp     = 0x0202
	micDlgWMMouseWheel    = 0x020A
	micDlgWMCaptureChange = 0x0215
	micDlgWMMouseLeave    = 0x02A3
	micDlgWMDPICHanged    = 0x02E0
	micDlgWMDestroy       = 0x0002
)

var (
	micDlgUser32   = syscall.NewLazyDLL("user32.dll")
	micDlgGdi32    = syscall.NewLazyDLL("gdi32.dll")
	micDlgKernel32 = syscall.NewLazyDLL("kernel32.dll")

	procMicDlgLoadCursorW        = micDlgUser32.NewProc("LoadCursorW")
	procMicDlgSetCursor          = micDlgUser32.NewProc("SetCursor")
	procMicDlgSetFocus           = micDlgUser32.NewProc("SetFocus")
	procMicDlgScreenToClient     = micDlgUser32.NewProc("ScreenToClient")
	procMicDlgTrackMouseEvent    = micDlgUser32.NewProc("TrackMouseEvent")
	procMicDlgGetWindowThreadPID = micDlgUser32.NewProc("GetWindowThreadProcessId")
	procMicDlgAttachThreadInput  = micDlgUser32.NewProc("AttachThreadInput")
	procMicDlgSetTimer           = micDlgUser32.NewProc("SetTimer")
	procMicDlgKillTimer          = micDlgUser32.NewProc("KillTimer")
	procMicDlgGetCurrentThreadID = micDlgKernel32.NewProc("GetCurrentThreadId")
	procMicDlgRoundRect          = micDlgGdi32.NewProc("RoundRect")
	procMicDlgCreatePen          = micDlgGdi32.NewProc("CreatePen")

	micDlgWndProcAddr     uintptr
	micDlgClassRegistered bool
	activeMicDialog       *micDlgState
)

type micDlgTrackMouseData struct {
	CbSize    uint32
	DwFlags   uint32
	HwndTrack uintptr
	HoverTime uint32
}

type micDlgItem struct {
	id    uint32
	label string
}

type micDlgLayout struct {
	w, h     int32
	pad      int32
	title    RECT
	closeBtn RECT
	curLabel RECT
	curBox   RECT
	listTop  int32
	rowH     int32
	rowGap   int32
	info     RECT
	hint     RECT
}

type micDlgState struct {
	app  *App
	hwnd uintptr
	dpi  int

	fontTitle    uintptr
	fontSection  uintptr
	fontBody     uintptr
	fontBodyBold uintptr
	fontSmall    uintptr
	fonts        []uintptr

	brBg             uintptr
	brSurface        uintptr
	brSurfaceHover   uintptr
	brSurfacePressed uintptr
	brSelected       uintptr
	brBorder         uintptr
	brAccent         uintptr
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

	items      []micDlgItem
	devices    []mic.DeviceInfo
	devicesErr error

	currentID   uint32
	currentName string
	selected    int
	scroll      int
	hover       int
	pressed     int
	tracking    bool
	captured    bool

	status      string
	statusLevel int

	closeTimerOn bool
}

func micDlgScale(dpi int, v int32) int32 {
	if dpi < 96 {
		dpi = 96
	}
	return int32(float64(v)*float64(dpi)/96.0 + 0.5)
}

func (d *micDlgState) scale(v int32) int32 {
	return micDlgScale(d.dpi, v)
}

func micDlgRGB(r, g, b byte) uintptr {
	return uintptr(r) | uintptr(g)<<8 | uintptr(b)<<16
}

func micDlgUTF16Ptr(s string) *uint16 {
	p, err := syscall.UTF16PtrFromString(s)
	if err != nil {
		return nil
	}
	return p
}

func micDlgContains(r RECT, x, y int32) bool {
	return x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom
}

func micDlgPointFromLParam(lParam uintptr) (int32, int32) {
	x := int32(int16(uint16(lParam & 0xffff)))
	y := int32(int16(uint16((lParam >> 16) & 0xffff)))
	return x, y
}

func micDlgFillRectBrush(hdc uintptr, r RECT, brush uintptr) {
	if hdc == 0 || brush == 0 || r.Right <= r.Left || r.Bottom <= r.Top {
		return
	}
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&r)), brush)
}

func micDlgRoundRect(hdc uintptr, r RECT, radius int32, brush, pen uintptr) {
	if hdc == 0 || r.Right <= r.Left || r.Bottom <= r.Top || brush == 0 {
		return
	}
	oldBrush, _, _ := procSelectObject.Call(hdc, brush)
	var oldPen uintptr
	if pen != 0 {
		oldPen, _, _ = procSelectObject.Call(hdc, pen)
	}
	d := uintptr(radius * 2)
	procMicDlgRoundRect.Call(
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

func micDlgFillEllipseBrush(hdc uintptr, cx, cy, dx, dy int32, brush, nullPen uintptr) {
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

func micDlgDrawTextUnits(hdc uintptr, text string, r RECT, flags uintptr) {
	if hdc == 0 || text == "" {
		return
	}
	u := utf16.Encode([]rune(text))
	if len(u) == 0 {
		return
	}
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), uintptr(unsafe.Pointer(&r)), flags)
}

func micDlgDrawText(hdc, font, color uintptr, text string, r RECT, flags uintptr) {
	if hdc == 0 || font == 0 || text == "" || r.Right <= r.Left {
		return
	}
	old, _, _ := procSelectObject.Call(hdc, font)
	procSetTextColor.Call(hdc, color)
	micDlgDrawTextUnits(hdc, text, r, flags)
	if old != 0 {
		procSelectObject.Call(hdc, old)
	}
}

// ---- GDI resources ----

func (d *micDlgState) addBrush(color uintptr) uintptr {
	h, _, _ := procCreateSolidBrush.Call(color)
	if h != 0 {
		d.brushes = append(d.brushes, h)
	}
	return h
}

func (d *micDlgState) initPalette() {
	if d.nullPen == 0 {
		d.nullPen, _, _ = procGetStockObject.Call(micDlgNullPenStock)
	}
	d.brBg = d.addBrush(micDlgRGB(24, 27, 37))             // #181B25
	d.brSurface = d.addBrush(micDlgRGB(32, 36, 52))        // #202434
	d.brSurfaceHover = d.addBrush(micDlgRGB(40, 45, 65))   // #282D41
	d.brSurfacePressed = d.addBrush(micDlgRGB(46, 52, 75)) // #2E344B
	d.brSelected = d.addBrush(micDlgRGB(47, 44, 82))       // #2F2C52
	d.brBorder = d.addBrush(micDlgRGB(52, 59, 82))         // #343B52
	d.brAccent = d.addBrush(micDlgRGB(158, 140, 255))      // #9E8CFF
}

func (d *micDlgState) addPen(width int32, color uintptr) uintptr {
	w := d.scale(width)
	if w < 1 {
		w = 1
	}
	h, _, _ := procMicDlgCreatePen.Call(uintptr(micDlgPS_SOLID), uintptr(w), color)
	if h != 0 {
		d.pens = append(d.pens, h)
	}
	return h
}

func (d *micDlgState) createPens() {
	d.penBorder = d.addPen(1, micDlgRGB(52, 59, 82))
	d.penAccent = d.addPen(1, micDlgRGB(158, 140, 255))
}

func (d *micDlgState) deletePens() {
	for _, h := range d.pens {
		if h != 0 {
			procDeleteObject.Call(h)
		}
	}
	d.pens = nil
	d.penBorder = 0
	d.penAccent = 0
}

func (d *micDlgState) createFont(px int32, weight uintptr, face string) uintptr {
	name := micDlgUTF16Ptr(face)
	f, _, _ := procCreateFontW.Call(
		uintptr(-d.scale(px)), 0, 0, 0, weight, 0, 0, 0,
		uintptr(micDlgCharsetGB2312), 0, 0, uintptr(micDlgFontQuality), 0,
		uintptr(unsafe.Pointer(name)),
	)
	if f != 0 {
		d.fonts = append(d.fonts, f)
	}
	return f
}

func (d *micDlgState) createFonts() {
	d.fontTitle = d.createFont(20, 700, "Microsoft YaHei UI")
	d.fontSection = d.createFont(12, 600, "Microsoft YaHei UI")
	d.fontBody = d.createFont(14, 500, "Microsoft YaHei UI")
	d.fontBodyBold = d.createFont(14, 600, "Microsoft YaHei UI")
	d.fontSmall = d.createFont(12, 400, "Microsoft YaHei UI")
}

func (d *micDlgState) deleteFonts() {
	for _, h := range d.fonts {
		if h != 0 {
			procDeleteObject.Call(h)
		}
	}
	d.fonts = nil
	d.fontTitle = 0
	d.fontSection = 0
	d.fontBody = 0
	d.fontBodyBold = 0
	d.fontSmall = 0
}

func (d *micDlgState) releaseBackBuffer() {
	if d.memDC != 0 {
		if d.memOldBmp != 0 {
			procSelectObject.Call(d.memDC, d.memOldBmp)
			d.memOldBmp = 0
		}
		if d.memBmp != 0 {
			procDeleteObject.Call(d.memBmp)
			d.memBmp = 0
		}
		procDeleteDC.Call(d.memDC)
		d.memDC = 0
	}
	d.memW = 0
	d.memH = 0
}

func (d *micDlgState) ensureBackBuffer(hdc uintptr, w, h int32) uintptr {
	if hdc == 0 || w <= 0 || h <= 0 {
		return 0
	}
	if d.memDC == 0 {
		d.memDC, _, _ = procCreateCompatibleDC.Call(hdc)
		if d.memDC == 0 {
			return 0
		}
	}
	if d.memBmp == 0 || d.memW != w || d.memH != h {
		if d.memBmp != 0 {
			if d.memOldBmp != 0 {
				procSelectObject.Call(d.memDC, d.memOldBmp)
				d.memOldBmp = 0
			}
			procDeleteObject.Call(d.memBmp)
			d.memBmp = 0
		}
		bmp, _, _ := procCreateCompatibleBmp.Call(hdc, uintptr(w), uintptr(h))
		if bmp == 0 {
			return 0
		}
		old, _, _ := procSelectObject.Call(d.memDC, bmp)
		d.memBmp = bmp
		d.memOldBmp = old
		d.memW = w
		d.memH = h
	}
	return d.memDC
}

func (d *micDlgState) cleanup() {
	if d.closeTimerOn && d.hwnd != 0 {
		procMicDlgKillTimer.Call(d.hwnd, micDlgTimerID)
		d.closeTimerOn = false
	}
	d.releaseBackBuffer()
	d.deleteFonts()
	d.deletePens()
	for _, h := range d.brushes {
		if h != 0 {
			procDeleteObject.Call(h)
		}
	}
	d.brushes = nil
	d.nullPen = 0
	d.pressed = micDlgHitNone
	d.captured = false
	d.tracking = false
}

// ---- Layout / state ----

func (d *micDlgState) visibleRowCount() int32 {
	n := len(d.items)
	if n <= 0 {
		return 1
	}
	if n > micDlgMaxVisibleRows {
		return micDlgMaxVisibleRows
	}
	return int32(n)
}

func (d *micDlgState) maxScroll() int {
	n := len(d.items)
	vis := int(d.visibleRowCount())
	if n > vis {
		return n - vis
	}
	return 0
}

func (d *micDlgState) clampScroll() {
	if d.scroll < 0 {
		d.scroll = 0
	}
	if max := d.maxScroll(); d.scroll > max {
		d.scroll = max
	}
}

func (d *micDlgState) ensureSelectedVisible() {
	vis := int(d.visibleRowCount())
	if d.selected < d.scroll {
		d.scroll = d.selected
	}
	if d.selected >= d.scroll+vis {
		d.scroll = d.selected - vis + 1
	}
	d.clampScroll()
}

func (d *micDlgState) layout() micDlgLayout {
	w := d.scale(460)
	pad := d.scale(24)
	titleTop := d.scale(16)
	titleH := d.scale(34)
	closeSize := d.scale(32)
	closeTop := d.scale(15)
	curLabelTop := d.scale(60)
	curLabelH := d.scale(18)
	curBoxTop := d.scale(82)
	curBoxH := d.scale(44)
	listTop := d.scale(140)
	rowH := d.scale(40)
	rowGap := d.scale(6)
	vis := d.visibleRowCount()
	if vis < 1 {
		vis = 1
	}
	listBottom := listTop + vis*rowH + (vis-1)*rowGap
	infoTop := listBottom + d.scale(12)
	infoH := d.scale(40)
	hintTop := infoTop + infoH + d.scale(2)
	hintH := d.scale(18)
	h := hintTop + hintH + d.scale(18)

	closeBtn := RECT{Left: w - pad - closeSize, Top: closeTop, Right: w - pad, Bottom: closeTop + closeSize}
	return micDlgLayout{
		w:        w,
		h:        h,
		pad:      pad,
		title:    RECT{Left: pad, Top: titleTop, Right: closeBtn.Left - d.scale(8), Bottom: titleTop + titleH},
		closeBtn: closeBtn,
		curLabel: RECT{Left: pad, Top: curLabelTop, Right: w - pad, Bottom: curLabelTop + curLabelH},
		curBox:   RECT{Left: pad, Top: curBoxTop, Right: w - pad, Bottom: curBoxTop + curBoxH},
		listTop:  listTop,
		rowH:     rowH,
		rowGap:   rowGap,
		info:     RECT{Left: pad, Top: infoTop, Right: w - pad, Bottom: infoTop + infoH},
		hint:     RECT{Left: pad, Top: hintTop, Right: w - pad, Bottom: hintTop + hintH},
	}
}

func (d *micDlgState) rowRect(lay micDlgLayout, idx int) (RECT, bool) {
	vis := int(d.visibleRowCount())
	slot := idx - d.scroll
	if slot < 0 || slot >= vis {
		return RECT{}, false
	}
	top := lay.listTop + int32(slot)*(lay.rowH+lay.rowGap)
	return RECT{Left: lay.pad, Top: top, Right: lay.w - lay.pad, Bottom: top + lay.rowH}, true
}

func (d *micDlgState) hitTest(x, y int32) int {
	lay := d.layout()
	if micDlgContains(lay.closeBtn, x, y) {
		return micDlgHitClose
	}
	start := d.scroll
	end := start + int(d.visibleRowCount())
	if end > len(d.items) {
		end = len(d.items)
	}
	for i := start; i < end; i++ {
		if r, ok := d.rowRect(lay, i); ok && micDlgContains(r, x, y) {
			return i
		}
	}
	return micDlgHitNone
}

func (d *micDlgState) invalidate() {
	if d.hwnd != 0 {
		procInvalidateRect.Call(d.hwnd, 0, 0)
	}
}

func micDlgCurrentName(currentID uint32, items []micDlgItem) string {
	for _, it := range items {
		if it.id == currentID {
			return it.label
		}
	}
	return fmt.Sprintf("设备不可用（ID %d）", currentID)
}

func newMicDlgState(a *App) *micDlgState {
	dpi := 96
	if a != nil && a.dpi >= 96 {
		dpi = a.dpi
	}
	d := &micDlgState{
		app:         a,
		dpi:         dpi,
		hover:       micDlgHitNone,
		pressed:     micDlgHitNone,
		statusLevel: micDlgStatusNeutral,
	}
	d.initPalette()
	d.createFonts()
	d.createPens()
	arrow, _, _ := procMicDlgLoadCursorW.Call(0, uintptr(micDlgIDCArrow))
	d.cursorArrow = arrow
	hand, _, _ := procMicDlgLoadCursorW.Call(0, uintptr(micDlgIDCHand))
	d.cursorHand = hand

	devices, err := mic.ListDevices()
	if err != nil {
		log.Printf("[MIC] list input devices failed: %v", err)
		d.devicesErr = err
	} else {
		d.devices = devices
	}

	items := make([]micDlgItem, 0, len(devices)+1)
	items = append(items, micDlgItem{id: mic.DefaultDeviceID, label: "系统默认（自动选择）"})
	for i, dev := range devices {
		label := strings.TrimSpace(dev.Name)
		if label == "" {
			label = fmt.Sprintf("麦克风 %d", i+1)
		}
		if dev.IsDefault {
			label += " · 系统默认设备"
		}
		items = append(items, micDlgItem{id: dev.ID, label: label})
	}
	d.items = items

	currentID := mic.DefaultDeviceID
	if id, ok, err := store.LoadInputDeviceID(); err != nil {
		log.Printf("[MIC] load input device id failed: %v", err)
		d.status = "读取当前麦克风设置失败"
		d.statusLevel = micDlgStatusError
	} else if ok {
		currentID = id
	} else {
		currentID = mic.PreferredDeviceID()
	}
	// 与采集层一致：0 与 DefaultDeviceID 都表示系统默认。
	if currentID == 0 {
		currentID = mic.DefaultDeviceID
	}
	d.currentID = currentID
	d.currentName = micDlgCurrentName(currentID, items)

	for i := range items {
		if items[i].id == currentID {
			d.selected = i
			break
		}
	}
	d.ensureSelectedVisible()
	return d
}

// ---- Painting ----

func (d *micDlgState) paint(hdc uintptr) {
	var rc RECT
	procGetClientRect.Call(d.hwnd, uintptr(unsafe.Pointer(&rc)))
	w := rc.Right - rc.Left
	h := rc.Bottom - rc.Top
	if w <= 0 || h <= 0 {
		return
	}
	memDC := d.ensureBackBuffer(hdc, w, h)
	if memDC == 0 {
		d.paintContent(hdc, rc)
		return
	}
	d.paintContent(memDC, rc)
	procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, uintptr(micDlgSRCCOPY))
}

func (d *micDlgState) paintContent(hdc uintptr, rc RECT) {
	w := rc.Right - rc.Left
	h := rc.Bottom - rc.Top
	lay := d.layout()

	procSetBkMode.Call(hdc, uintptr(micDlgTransparent))
	micDlgFillRectBrush(hdc, RECT{Left: 0, Top: 0, Right: w, Bottom: h}, d.brBg)

	bw := d.scale(1)
	if bw < 1 {
		bw = 1
	}
	micDlgFillRectBrush(hdc, RECT{Left: 0, Top: 0, Right: w, Bottom: bw}, d.brBorder)
	micDlgFillRectBrush(hdc, RECT{Left: 0, Top: h - bw, Right: w, Bottom: h}, d.brBorder)
	micDlgFillRectBrush(hdc, RECT{Left: 0, Top: 0, Right: bw, Bottom: h}, d.brBorder)
	micDlgFillRectBrush(hdc, RECT{Left: w - bw, Top: 0, Right: w, Bottom: h}, d.brBorder)

	accentH := d.scale(3)
	if accentH < 1 {
		accentH = 1
	}
	micDlgFillRectBrush(hdc, RECT{Left: 0, Top: 0, Right: w, Bottom: accentH}, d.brAccent)

	textColor := micDlgRGB(238, 240, 247)
	mutedColor := micDlgRGB(154, 163, 186)
	sectionColor := micDlgRGB(176, 184, 205)

	// Header
	micDlgDrawText(hdc, d.fontTitle, textColor, "麦克风输入", lay.title,
		micDlgDTLeft|micDlgDTSingleLine|micDlgDTVCenter|micDlgDTNoPrefix)

	// Close button
	closeFill := d.brBg
	closeText := mutedColor
	if d.pressed == micDlgHitClose {
		closeFill = d.brSurfacePressed
		closeText = micDlgRGB(255, 255, 255)
	} else if d.hover == micDlgHitClose {
		closeFill = d.brSurfaceHover
		closeText = micDlgRGB(255, 255, 255)
	}
	micDlgRoundRect(hdc, lay.closeBtn, d.scale(8), closeFill, d.nullPen)
	micDlgDrawText(hdc, d.fontBodyBold, closeText, "×", lay.closeBtn,
		micDlgDTCenter|micDlgDTSingleLine|micDlgDTVCenter|micDlgDTNoPrefix)

	// Current selection
	micDlgDrawText(hdc, d.fontSection, sectionColor, "当前麦克风", lay.curLabel,
		micDlgDTLeft|micDlgDTSingleLine|micDlgDTVCenter|micDlgDTNoPrefix)
	micDlgRoundRect(hdc, lay.curBox, d.scale(10), d.brSurface, d.penBorder)
	curRect := RECT{
		Left:   lay.curBox.Left + d.scale(14),
		Top:    lay.curBox.Top,
		Right:  lay.curBox.Right - d.scale(14),
		Bottom: lay.curBox.Bottom,
	}
	micDlgDrawText(hdc, d.fontBodyBold, textColor, d.currentName, curRect,
		micDlgDTLeft|micDlgDTSingleLine|micDlgDTVCenter|micDlgDTEndEllipsis|micDlgDTNoPrefix)

	// Device rows
	vis := int(d.visibleRowCount())
	start := d.scroll
	if start < 0 {
		start = 0
	}
	end := start + vis
	if end > len(d.items) {
		end = len(d.items)
	}
	for idx := start; idx < end; idx++ {
		r, ok := d.rowRect(lay, idx)
		if !ok {
			continue
		}
		it := d.items[idx]
		fill := d.brSurface
		pen := d.penBorder
		if d.pressed == idx {
			fill = d.brSurfacePressed
			pen = d.penAccent
		} else if idx == d.selected {
			fill = d.brSelected
			pen = d.penAccent
		} else if d.hover == idx {
			fill = d.brSurfaceHover
		}
		micDlgRoundRect(hdc, r, d.scale(10), fill, pen)

		labelRect := RECT{
			Left:   r.Left + d.scale(14),
			Top:    r.Top,
			Right:  r.Right - d.scale(34),
			Bottom: r.Bottom,
		}
		micDlgDrawText(hdc, d.fontBody, textColor, it.label, labelRect,
			micDlgDTLeft|micDlgDTSingleLine|micDlgDTVCenter|micDlgDTEndEllipsis|micDlgDTNoPrefix)

		if it.id == d.currentID {
			dot := d.scale(8)
			if dot < 4 {
				dot = 4
			}
			cx := r.Right - d.scale(20)
			cy := (r.Top + r.Bottom) / 2
			micDlgFillEllipseBrush(hdc, cx, cy, dot, dot, d.brAccent, d.nullPen)
		}
	}

	// Info / status line
	infoText := ""
	infoColor := mutedColor
	if d.status != "" {
		infoText = d.status
		switch d.statusLevel {
		case micDlgStatusSuccess:
			infoColor = micDlgRGB(61, 220, 151)
		case micDlgStatusError:
			infoColor = micDlgRGB(255, 107, 107)
		}
	} else if d.devicesErr != nil {
		infoText = "枚举麦克风失败：" + d.devicesErr.Error()
		infoColor = micDlgRGB(255, 107, 107)
	} else if len(d.devices) == 0 {
		infoText = "未检测到麦克风输入设备；可选择“系统默认”或检查系统录音权限。"
		infoColor = micDlgRGB(255, 107, 107)
	} else {
		infoText = "选择后立即生效，设置保存在注册表中，不写入文件。"
	}
	micDlgDrawText(hdc, d.fontBody, infoColor, infoText, lay.info,
		micDlgDTLeft|micDlgDTWordBreak|micDlgDTNoPrefix)

	// Footer hint
	hintText := "↑/↓ 选择 · Enter 保存 · Esc 关闭 · 点击选项直接生效"
	if d.maxScroll() > 0 {
		hintText = "滚轮翻页 · " + hintText
	}
	micDlgDrawText(hdc, d.fontSmall, mutedColor, hintText, lay.hint,
		micDlgDTLeft|micDlgDTSingleLine|micDlgDTVCenter|micDlgDTEndEllipsis|micDlgDTNoPrefix)
}

// ---- Interaction ----

func (d *micDlgState) applyItem(idx int) {
	if d.closeTimerOn {
		return
	}
	if idx < 0 || idx >= len(d.items) {
		return
	}
	item := d.items[idx]
	if err := store.SaveInputDeviceID(item.id); err != nil {
		log.Printf("[MIC] save input device %d failed: %v", item.id, err)
		d.status = "保存失败：" + err.Error()
		d.statusLevel = micDlgStatusError
		d.invalidate()
		return
	}
	mic.SetPreferredDeviceID(item.id)
	d.currentID = item.id
	d.currentName = item.label
	d.status = "已保存"
	d.statusLevel = micDlgStatusSuccess
	log.Printf("[MIC] input device selected id=%d name=%q", item.id, item.label)
	d.invalidate()

	if d.hwnd == 0 {
		return
	}
	timerID, _, _ := procMicDlgSetTimer.Call(d.hwnd, micDlgTimerID, micDlgTimerCloseMs, 0)
	if timerID != 0 {
		d.closeTimerOn = true
		return
	}
	procDestroyWindow.Call(d.hwnd)
}

func (d *micDlgState) handleKey(vk uintptr, lParam uintptr) bool {
	repeat := lParam&(1<<30) != 0
	switch vk {
	case micDlgVKEscape:
		if !repeat {
			procDestroyWindow.Call(d.hwnd)
		}
		return true
	case micDlgVKReturn:
		if !repeat && d.selected >= 0 && d.selected < len(d.items) {
			d.applyItem(d.selected)
		}
		return true
	case micDlgVKUp:
		if len(d.items) > 0 {
			if d.selected > 0 {
				d.selected--
			} else {
				d.selected = len(d.items) - 1
			}
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case micDlgVKDown:
		if len(d.items) > 0 {
			if d.selected < len(d.items)-1 {
				d.selected++
			} else {
				d.selected = 0
			}
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case micDlgVKHome:
		if len(d.items) > 0 {
			d.selected = 0
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case micDlgVKEnd:
		if len(d.items) > 0 {
			d.selected = len(d.items) - 1
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case micDlgVKPrior:
		if len(d.items) > 0 {
			d.selected -= int(d.visibleRowCount())
			if d.selected < 0 {
				d.selected = 0
			}
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case micDlgVKNext:
		if len(d.items) > 0 {
			d.selected += int(d.visibleRowCount())
			if d.selected >= len(d.items) {
				d.selected = len(d.items) - 1
			}
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	}
	return false
}

// ---- Window plumbing ----

func micDlgEnsureClass(instance uintptr) bool {
	if micDlgClassRegistered {
		return true
	}
	if micDlgWndProcAddr == 0 {
		micDlgWndProcAddr = syscall.NewCallback(micDlgWndProc)
	}
	arrow, _, _ := procMicDlgLoadCursorW.Call(0, uintptr(micDlgIDCArrow))
	className := micDlgUTF16Ptr(micDlgWindowClass)
	wc := WNDCLASSEX{
		Size:       uint32(unsafe.Sizeof(WNDCLASSEX{})),
		Style:      micDlgCSVRedraw | micDlgCSHRedraw,
		WndProc:    micDlgWndProcAddr,
		Instance:   instance,
		Cursor:     arrow,
		Background: 0,
		ClassName:  className,
	}
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom != 0 {
		micDlgClassRegistered = true
		return true
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == micDlgClassAlready {
		micDlgClassRegistered = true
		return true
	}
	log.Printf("[MIC] RegisterClassExW failed: %v", callErr)
	return false
}

func micDlgWorkArea() RECT {
	var work RECT
	var mon uintptr
	var pt POINT
	if ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok != 0 {
		packed := uintptr(uint32(pt.X)) | uintptr(uint32(pt.Y))<<32
		mon, _, _ = procMonitorFromPoint.Call(packed, uintptr(micDlgMonDefault))
	}
	if mon == 0 {
		mon, _, _ = procMonitorFromWindow.Call(0, uintptr(micDlgMonPrimary))
	}
	if mon != 0 {
		var mi MONITORINFO
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		if ok, _, _ := procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
			work = mi.RcWork
		}
	}
	if work.Right <= work.Left || work.Bottom <= work.Top {
		sw := int32(getSystemMetrics(0))
		sh := int32(getSystemMetrics(1))
		work = RECT{Left: 0, Top: 0, Right: sw, Bottom: sh}
	}
	return work
}

func micDlgActivateWindow(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	procShowWindow.Call(hwnd, uintptr(micDlgSWShow))

	curThread, _, _ := procMicDlgGetCurrentThreadID.Call()
	fg, _, _ := procGetForegroundWindow.Call()
	fgThread := uintptr(0)
	if fg != 0 {
		fgThread, _, _ = procMicDlgGetWindowThreadPID.Call(fg, 0)
	}
	attached := false
	if fgThread != 0 && fgThread != curThread {
		if ok, _, _ := procMicDlgAttachThreadInput.Call(curThread, fgThread, 1); ok != 0 {
			attached = true
		}
	}
	procSetForegroundWindow.Call(hwnd)
	procMicDlgSetFocus.Call(hwnd)
	if attached {
		procMicDlgAttachThreadInput.Call(curThread, fgThread, 0)
	}
	if now, _, _ := procGetForegroundWindow.Call(); now != hwnd {
		procSetWindowPos.Call(hwnd, ^uintptr(0), 0, 0, 0, 0,
			uintptr(micDlgSWPNoMove|micDlgSWPNoSize))
		procSetWindowPos.Call(hwnd, ^uintptr(1), 0, 0, 0, 0,
			uintptr(micDlgSWPNoMove|micDlgSWPNoSize|micDlgSWPNoAct))
	}
}

func (d *micDlgState) applyWindowShape() {
	if d.hwnd == 0 {
		return
	}
	if procDwmSetWindowAttribute.Find() == nil {
		var pref int32 = DWMWCP_ROUND
		if hr, _, _ := procDwmSetWindowAttribute.Call(
			d.hwnd,
			uintptr(DWMWA_WINDOW_CORNER_PREFERENCE),
			uintptr(unsafe.Pointer(&pref)),
			4,
		); int32(hr) == 0 {
			return
		}
	}
	lay := d.layout()
	diam := d.scale(14) * 2
	if diam < 4 {
		diam = 4
	}
	rgn, _, _ := procCreateRoundRectRgn.Call(
		0, 0,
		uintptr(lay.w+1), uintptr(lay.h+1),
		uintptr(diam), uintptr(diam),
	)
	if rgn != 0 {
		if r, _, _ := procSetWindowRgn.Call(d.hwnd, rgn, 1); r == 0 {
			procDeleteObject.Call(rgn)
		}
	}
}

// showMicSettingsDialog 打开原生自绘的麦克风输入设备选择窗口。
// 选择结果保存在注册表并立即应用到 mic 包；窗口不写任何文件。
func (a *App) showMicSettingsDialog() {
	if a == nil {
		return
	}
	if activeMicDialog != nil {
		micDlgActivateWindow(activeMicDialog.hwnd)
		return
	}

	instance := a.instance
	if instance == 0 {
		instance, _, _ = procGetModuleHandleW.Call(0)
	}
	if !micDlgEnsureClass(instance) {
		ShowMessage("豆包语音输入", "无法初始化麦克风设置窗口。", true)
		return
	}

	d := newMicDlgState(a)
	lay := d.layout()
	work := micDlgWorkArea()
	x := work.Left + (work.Right-work.Left-lay.w)/2
	y := work.Top + (work.Bottom-work.Top-lay.h)/2
	if x < work.Left {
		x = work.Left
	}
	if y < work.Top {
		y = work.Top
	}

	cls := micDlgUTF16Ptr(micDlgWindowClass)
	title := micDlgUTF16Ptr("豆包语音输入 - 麦克风输入")
	hwnd, _, callErr := procCreateWindowExW.Call(
		uintptr(micDlgWSExToolWin),
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(title)),
		uintptr(micDlgWSPopup),
		uintptr(x), uintptr(y), uintptr(lay.w), uintptr(lay.h),
		0, 0, instance, 0,
	)
	if hwnd == 0 {
		d.cleanup()
		log.Printf("[MIC] CreateWindowExW failed: %v", callErr)
		ShowMessage("豆包语音输入", "无法打开麦克风设置窗口。", true)
		return
	}
	d.hwnd = hwnd
	activeMicDialog = d
	d.applyWindowShape()
	micDlgActivateWindow(hwnd)
	procInvalidateRect.Call(hwnd, 0, 0)

	// Modal loop on the UI thread while the dialog is open.
	var msg MSG
	for activeMicDialog != nil {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		r := int32(ret)
		if r == -1 {
			continue
		}
		if r == 0 {
			if activeMicDialog != nil && activeMicDialog.hwnd != 0 {
				procDestroyWindow.Call(activeMicDialog.hwnd)
			}
			procPostQuitMessage.Call(msg.WParam)
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					log.Printf("[MIC] Panic: %v", rec)
				}
			}()
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}()
	}
	if activeMicDialog == d {
		if d.hwnd != 0 {
			procDestroyWindow.Call(d.hwnd)
		}
		d.cleanup()
		activeMicDialog = nil
	}
	runtime.KeepAlive(d)
}

func micDlgWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	d := activeMicDialog
	if d == nil || d.hwnd != hwnd {
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}

	switch msg {
	case micDlgWMPaint:
		var ps PAINTSTRUCT
		hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if hdc != 0 {
			d.paint(hdc)
			procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		}
		return 0

	case micDlgWMEraseBkgnd:
		return 1

	case micDlgWMNCHitTest:
		x, y := micDlgPointFromLParam(lParam)
		pt := POINT{X: x, Y: y}
		procMicDlgScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
		lay := d.layout()
		if pt.Y >= 0 && pt.Y < d.scale(58) && !micDlgContains(lay.closeBtn, pt.X, pt.Y) {
			return micDlgHTCaption
		}
		return micDlgHTClient

	case micDlgWMSetCursor:
		if uint32(lParam&0xffff) == micDlgHTClient {
			var pt POINT
			procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			procMicDlgScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
			cur := d.cursorArrow
			if d.hitTest(pt.X, pt.Y) != micDlgHitNone {
				cur = d.cursorHand
			}
			if cur != 0 {
				procMicDlgSetCursor.Call(cur)
			}
			return 1
		}

	case micDlgWMMouseMove:
		x, y := micDlgPointFromLParam(lParam)
		hit := d.hitTest(x, y)
		if hit != d.hover {
			d.hover = hit
			d.invalidate()
		}
		if !d.tracking {
			var tme micDlgTrackMouseData
			tme.CbSize = uint32(unsafe.Sizeof(tme))
			tme.DwFlags = micDlgTMELeave
			tme.HwndTrack = hwnd
			procMicDlgTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			d.tracking = true
		}
		return 0

	case micDlgWMMouseLeave:
		d.tracking = false
		if d.hover != micDlgHitNone {
			d.hover = micDlgHitNone
			d.invalidate()
		}
		return 0

	case micDlgWMLButtonDown:
		x, y := micDlgPointFromLParam(lParam)
		hit := d.hitTest(x, y)
		if hit != micDlgHitNone {
			d.pressed = hit
			if !d.captured {
				procSetCapture.Call(hwnd)
				d.captured = true
			}
			procMicDlgSetFocus.Call(hwnd)
			d.invalidate()
		}
		return 0

	case micDlgWMLButtonUp:
		x, y := micDlgPointFromLParam(lParam)
		hit := d.hitTest(x, y)
		p := d.pressed
		d.pressed = micDlgHitNone
		if d.captured {
			procReleaseCapture.Call()
			d.captured = false
		}
		if p != micDlgHitNone && hit == p {
			if p == micDlgHitClose {
				procDestroyWindow.Call(hwnd)
			} else if p >= 0 {
				d.selected = p
				d.applyItem(p)
			}
			return 0
		}
		d.invalidate()
		return 0

	case micDlgWMCaptureChange:
		d.pressed = micDlgHitNone
		d.captured = false
		d.invalidate()
		return 0

	case micDlgWMMouseWheel:
		if d.maxScroll() > 0 {
			delta := int32(int16(uint16((wParam >> 16) & 0xffff)))
			if delta > 0 {
				d.scroll--
			} else if delta < 0 {
				d.scroll++
			}
			d.clampScroll()
			d.invalidate()
		}
		return 0

	case micDlgWMKeyDown, micDlgWMSysKeyDown:
		if d.handleKey(uintptr(wParam), lParam) {
			return 0
		}

	case micDlgWMChar, micDlgWMSysChar:
		return 0

	case micDlgWMClose:
		procDestroyWindow.Call(hwnd)
		return 0

	case micDlgWMTimer:
		if wParam == micDlgTimerID {
			if d.closeTimerOn {
				procMicDlgKillTimer.Call(hwnd, micDlgTimerID)
				d.closeTimerOn = false
			}
			procDestroyWindow.Call(hwnd)
		}
		return 0

	case micDlgWMDPICHanged:
		dpi := int(wParam & 0xffff)
		if dpi >= 96 {
			d.dpi = dpi
			d.releaseBackBuffer()
			d.deleteFonts()
			d.createFonts()
			d.deletePens()
			d.createPens()
			d.applyWindowShape()
			lay := d.layout()
			work := micDlgWorkArea()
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
				uintptr(micDlgSWPNoZOrder|micDlgSWPNoAct),
			)
			d.invalidate()
		}
		return 0

	case micDlgWMDestroy:
		d.cleanup()
		if activeMicDialog == d {
			activeMicDialog = nil
		}
		return 0
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}
