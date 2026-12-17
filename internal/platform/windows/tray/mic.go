//go:build windows

package tray

import (
	"fmt"
	"log"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"online_asr_go/internal/platform/windows/mic"
	"online_asr_go/internal/platform/windows/store"
)

const (
	micDlgWindowClass    = "DoubaoIMEMicSettingsWindow"
	micDlgMaxVisibleRows = 8
	micDlgTimerID        = 1
	micDlgTimerCloseMs   = 420
	micDlgHitNone        = -3
	micDlgHitClose       = -2
	micDlgStatusNeutral  = 0
	micDlgStatusSuccess  = 1
	micDlgStatusError    = 2
)

var (
	micDlgWndProcAddr     uintptr
	micDlgClassRegistered bool
	activeMicDialog       *micDlgState
)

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

func (d *micDlgState) scale(v int32) int32 {
	return scaleDPI(d.dpi, v)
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
		d.nullPen, _, _ = procGetStockObject.Call(NULL_PEN)
	}
	d.brBg = d.addBrush(rgb(24, 27, 37))             // #181B25
	d.brSurface = d.addBrush(rgb(32, 36, 52))        // #202434
	d.brSurfaceHover = d.addBrush(rgb(40, 45, 65))   // #282D41
	d.brSurfacePressed = d.addBrush(rgb(46, 52, 75)) // #2E344B
	d.brSelected = d.addBrush(rgb(47, 44, 82))       // #2F2C52
	d.brBorder = d.addBrush(rgb(52, 59, 82))         // #343B52
	d.brAccent = d.addBrush(rgb(158, 140, 255))      // #9E8CFF
}

func (d *micDlgState) addPen(width int32, color uintptr) uintptr {
	w := d.scale(width)
	if w < 1 {
		w = 1
	}
	h, _, _ := procCreatePen.Call(uintptr(PS_SOLID), uintptr(w), color)
	if h != 0 {
		d.pens = append(d.pens, h)
	}
	return h
}

func (d *micDlgState) createPens() {
	d.penBorder = d.addPen(1, rgb(52, 59, 82))
	d.penAccent = d.addPen(1, rgb(158, 140, 255))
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
	name := utf16Ptr(face)
	f, _, _ := procCreateFontW.Call(
		uintptr(-d.scale(px)), 0, 0, 0, weight, 0, 0, 0,
		uintptr(GB2312_CHARSET), 0, 0, uintptr(CLEARTYPE_QUALITY), 0,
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
		procKillTimer.Call(d.hwnd, micDlgTimerID)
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
	if rectContains(lay.closeBtn, x, y) {
		return micDlgHitClose
	}
	start := d.scroll
	end := start + int(d.visibleRowCount())
	if end > len(d.items) {
		end = len(d.items)
	}
	for i := start; i < end; i++ {
		if r, ok := d.rowRect(lay, i); ok && rectContains(r, x, y) {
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
	arrow, _, _ := procLoadCursorW.Call(0, uintptr(IDC_ARROW))
	d.cursorArrow = arrow
	hand, _, _ := procLoadCursorW.Call(0, uintptr(IDC_HAND))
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
	procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, uintptr(SRCCOPY))
}

func (d *micDlgState) paintContent(hdc uintptr, rc RECT) {
	w := rc.Right - rc.Left
	h := rc.Bottom - rc.Top
	lay := d.layout()

	procSetBkMode.Call(hdc, uintptr(TRANSPARENT))
	fillRectBrush(hdc, RECT{Left: 0, Top: 0, Right: w, Bottom: h}, d.brBg)

	bw := d.scale(1)
	if bw < 1 {
		bw = 1
	}
	fillRectBrush(hdc, RECT{Left: 0, Top: 0, Right: w, Bottom: bw}, d.brBorder)
	fillRectBrush(hdc, RECT{Left: 0, Top: h - bw, Right: w, Bottom: h}, d.brBorder)
	fillRectBrush(hdc, RECT{Left: 0, Top: 0, Right: bw, Bottom: h}, d.brBorder)
	fillRectBrush(hdc, RECT{Left: w - bw, Top: 0, Right: w, Bottom: h}, d.brBorder)

	accentH := d.scale(3)
	if accentH < 1 {
		accentH = 1
	}
	fillRectBrush(hdc, RECT{Left: 0, Top: 0, Right: w, Bottom: accentH}, d.brAccent)

	textColor := rgb(238, 240, 247)
	mutedColor := rgb(154, 163, 186)
	sectionColor := rgb(176, 184, 205)

	// Header
	drawTextGDI(hdc, d.fontTitle, textColor, "麦克风输入", lay.title,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)

	// Close button
	closeFill := d.brBg
	closeText := mutedColor
	if d.pressed == micDlgHitClose {
		closeFill = d.brSurfacePressed
		closeText = rgb(255, 255, 255)
	} else if d.hover == micDlgHitClose {
		closeFill = d.brSurfaceHover
		closeText = rgb(255, 255, 255)
	}
	roundRectGDI(hdc, lay.closeBtn, d.scale(8), closeFill, d.nullPen)
	drawTextGDI(hdc, d.fontBodyBold, closeText, "×", lay.closeBtn,
		DT_CENTER|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)

	// Current selection
	drawTextGDI(hdc, d.fontSection, sectionColor, "当前麦克风", lay.curLabel,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX)
	roundRectGDI(hdc, lay.curBox, d.scale(10), d.brSurface, d.penBorder)
	curRect := RECT{
		Left:   lay.curBox.Left + d.scale(14),
		Top:    lay.curBox.Top,
		Right:  lay.curBox.Right - d.scale(14),
		Bottom: lay.curBox.Bottom,
	}
	drawTextGDI(hdc, d.fontBodyBold, textColor, d.currentName, curRect,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS|DT_NOPREFIX)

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
		roundRectGDI(hdc, r, d.scale(10), fill, pen)

		labelRect := RECT{
			Left:   r.Left + d.scale(14),
			Top:    r.Top,
			Right:  r.Right - d.scale(34),
			Bottom: r.Bottom,
		}
		drawTextGDI(hdc, d.fontBody, textColor, it.label, labelRect,
			DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS|DT_NOPREFIX)

		if it.id == d.currentID {
			dot := d.scale(8)
			if dot < 4 {
				dot = 4
			}
			cx := r.Right - d.scale(20)
			cy := (r.Top + r.Bottom) / 2
			fillEllipseBrush(hdc, cx, cy, dot, dot, d.brAccent, d.nullPen)
		}
	}

	// Info / status line
	infoText := ""
	infoColor := mutedColor
	if d.status != "" {
		infoText = d.status
		switch d.statusLevel {
		case micDlgStatusSuccess:
			infoColor = rgb(61, 220, 151)
		case micDlgStatusError:
			infoColor = rgb(255, 107, 107)
		}
	} else if d.devicesErr != nil {
		infoText = "枚举麦克风失败：" + d.devicesErr.Error()
		infoColor = rgb(255, 107, 107)
	} else if len(d.devices) == 0 {
		infoText = "未检测到麦克风输入设备；可选择“系统默认”或检查系统录音权限。"
		infoColor = rgb(255, 107, 107)
	} else {
		infoText = "选择后立即生效，设置保存在注册表中，不写入文件。"
	}
	drawTextGDI(hdc, d.fontBody, infoColor, infoText, lay.info,
		DT_LEFT|DT_WORDBREAK|DT_NOPREFIX)

	// Footer hint
	hintText := "↑/↓ 选择 · Enter 保存 · Esc 关闭 · 点击选项直接生效"
	if d.maxScroll() > 0 {
		hintText = "滚轮翻页 · " + hintText
	}
	drawTextGDI(hdc, d.fontSmall, mutedColor, hintText, lay.hint,
		DT_LEFT|DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS|DT_NOPREFIX)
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
	timerID, _, _ := procSetTimer.Call(d.hwnd, micDlgTimerID, micDlgTimerCloseMs, 0)
	if timerID != 0 {
		d.closeTimerOn = true
		return
	}
	procDestroyWindow.Call(d.hwnd)
}

func (d *micDlgState) handleKey(vk uintptr, lParam uintptr) bool {
	repeat := lParam&(1<<30) != 0
	switch vk {
	case VK_ESCAPE:
		if !repeat {
			procDestroyWindow.Call(d.hwnd)
		}
		return true
	case VK_RETURN:
		if !repeat && d.selected >= 0 && d.selected < len(d.items) {
			d.applyItem(d.selected)
		}
		return true
	case VK_UP:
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
	case VK_DOWN:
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
	case VK_HOME:
		if len(d.items) > 0 {
			d.selected = 0
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case VK_END:
		if len(d.items) > 0 {
			d.selected = len(d.items) - 1
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case VK_PRIOR:
		if len(d.items) > 0 {
			d.selected -= int(d.visibleRowCount())
			if d.selected < 0 {
				d.selected = 0
			}
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case VK_NEXT:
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
	arrow, _, _ := procLoadCursorW.Call(0, uintptr(IDC_ARROW))
	className := utf16Ptr(micDlgWindowClass)
	wc := WNDCLASSEX{
		Size:       uint32(unsafe.Sizeof(WNDCLASSEX{})),
		Style:      CS_VREDRAW | CS_HREDRAW,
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
	if errno, ok := callErr.(syscall.Errno); ok && errno == ERROR_CLASS_ALREADY_EXISTS {
		micDlgClassRegistered = true
		return true
	}
	log.Printf("[MIC] RegisterClassExW failed: %v", callErr)
	return false
}

func (d *micDlgState) applyWindowShape() {
	lay := d.layout()
	applyRoundedWindowShape(d.hwnd, lay.w, lay.h, d.dpi)
}

// showMicSettingsDialog 打开原生自绘的麦克风输入设备选择窗口。
// 选择结果保存在注册表并立即应用到 mic 包；窗口不写任何文件。
func (a *App) showMicSettingsDialog() {
	if a == nil {
		return
	}
	if activeMicDialog != nil {
		activateDialogWindow(activeMicDialog.hwnd)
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
	work := workAreaAtCursor()
	x := work.Left + (work.Right-work.Left-lay.w)/2
	y := work.Top + (work.Bottom-work.Top-lay.h)/2
	if x < work.Left {
		x = work.Left
	}
	if y < work.Top {
		y = work.Top
	}

	cls := utf16Ptr(micDlgWindowClass)
	title := utf16Ptr("豆包语音输入 - 麦克风输入")
	hwnd, _, callErr := procCreateWindowExW.Call(
		uintptr(WS_EX_TOOLWINDOW),
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(title)),
		uintptr(WS_POPUP),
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
	activateDialogWindow(hwnd)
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
	case WM_PAINT:
		var ps PAINTSTRUCT
		hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if hdc != 0 {
			d.paint(hdc)
			procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		}
		return 0

	case WM_ERASEBKGND:
		return 1

	case WM_NCHITTEST:
		x, y := pointFromLParam(lParam)
		pt := POINT{X: x, Y: y}
		procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
		lay := d.layout()
		if pt.Y >= 0 && pt.Y < d.scale(58) && !rectContains(lay.closeBtn, pt.X, pt.Y) {
			return HTCAPTION
		}
		return HTCLIENT

	case WM_SETCURSOR:
		if uint32(lParam&0xffff) == HTCLIENT {
			var pt POINT
			procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
			cur := d.cursorArrow
			if d.hitTest(pt.X, pt.Y) != micDlgHitNone {
				cur = d.cursorHand
			}
			if cur != 0 {
				procSetCursor.Call(cur)
			}
			return 1
		}

	case WM_MOUSEMOVE:
		x, y := pointFromLParam(lParam)
		hit := d.hitTest(x, y)
		if hit != d.hover {
			d.hover = hit
			d.invalidate()
		}
		if !d.tracking {
			var tme trackMouseEventData
			tme.CbSize = uint32(unsafe.Sizeof(tme))
			tme.DwFlags = TME_LEAVE
			tme.HwndTrack = hwnd
			procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			d.tracking = true
		}
		return 0

	case WM_MOUSELEAVE:
		d.tracking = false
		if d.hover != micDlgHitNone {
			d.hover = micDlgHitNone
			d.invalidate()
		}
		return 0

	case WM_LBUTTONDOWN:
		x, y := pointFromLParam(lParam)
		hit := d.hitTest(x, y)
		if hit != micDlgHitNone {
			d.pressed = hit
			if !d.captured {
				procSetCapture.Call(hwnd)
				d.captured = true
			}
			procSetFocus.Call(hwnd)
			d.invalidate()
		}
		return 0

	case WM_LBUTTONUP:
		x, y := pointFromLParam(lParam)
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

	case WM_CAPTURECHANGED:
		d.pressed = micDlgHitNone
		d.captured = false
		d.invalidate()
		return 0

	case WM_MOUSEWHEEL:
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

	case WM_KEYDOWN, WM_SYSKEYDOWN:
		if d.handleKey(uintptr(wParam), lParam) {
			return 0
		}

	case WM_CHAR, WM_SYSCHAR:
		return 0

	case WM_CLOSE:
		procDestroyWindow.Call(hwnd)
		return 0

	case WM_TIMER:
		if wParam == micDlgTimerID {
			if d.closeTimerOn {
				procKillTimer.Call(hwnd, micDlgTimerID)
				d.closeTimerOn = false
			}
			procDestroyWindow.Call(hwnd)
		}
		return 0

	case WM_DPICHANGED:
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
			d.invalidate()
		}
		return 0

	case WM_DESTROY:
		d.cleanup()
		if activeMicDialog == d {
			activeMicDialog = nil
		}
		return 0
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}
