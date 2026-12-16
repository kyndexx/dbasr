package tray

import (
	"fmt"
	"log"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"online_asr_go/mic"
	"online_asr_go/store"
)

const (
	subAudioDlgWindowClass  = "DoubaoIMESubtitleAudioWindow"
	subAudioDlgTimerID      = 1
	subAudioDlgTimerCloseMs = 420
)

type subAudioItem struct {
	source   string
	deviceID uint32
	label    string
}

// subAudioDlgState 复用 micDlgState 的字体/画刷/布局/滚动/命中测试等通用能力，
// 但列表项与保存逻辑独立为字幕输入源（系统声音或麦克风）。
type subAudioDlgState struct {
	*micDlgState
	entries    []subAudioItem
	currentIdx int
}

var (
	subAudioDlgWndProcAddr     uintptr
	subAudioDlgClassRegistered bool
	activeSubAudioDialog       *subAudioDlgState
)

func subAudioDlgEnsureClass(instance uintptr) bool {
	if subAudioDlgClassRegistered {
		return true
	}
	if subAudioDlgWndProcAddr == 0 {
		subAudioDlgWndProcAddr = syscall.NewCallback(subAudioDlgWndProc)
	}
	arrow, _, _ := procMicDlgLoadCursorW.Call(0, uintptr(micDlgIDCArrow))
	className := micDlgUTF16Ptr(subAudioDlgWindowClass)
	wc := WNDCLASSEX{
		Size:       uint32(unsafe.Sizeof(WNDCLASSEX{})),
		Style:      micDlgCSVRedraw | micDlgCSHRedraw,
		WndProc:    subAudioDlgWndProcAddr,
		Instance:   instance,
		Cursor:     arrow,
		Background: 0,
		ClassName:  className,
	}
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom != 0 {
		subAudioDlgClassRegistered = true
		return true
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == micDlgClassAlready {
		subAudioDlgClassRegistered = true
		return true
	}
	log.Printf("[SUB][AUDIO] RegisterClassExW failed: %v", callErr)
	return false
}

func subtitleMicDisplayName(name string, fallback string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = fallback
	}
	if name == "" {
		return "麦克风"
	}
	lower := strings.ToLower(name)
	if strings.HasPrefix(name, "麦克风") || strings.HasPrefix(lower, "microphone") {
		return name
	}
	return "麦克风：" + name
}

func subtitleAudioInputName() string {
	source, deviceID, err := store.LoadSubtitleAudioSource()
	if err != nil {
		log.Printf("[SUB][AUDIO] load subtitle audio source failed: %v", err)
		return "系统声音（默认）"
	}
	if source != store.AudioSourceMic {
		return "系统声音（默认）"
	}
	if deviceID == 0 || deviceID == mic.DefaultDeviceID {
		return "麦克风：系统默认（自动选择）"
	}
	devices, derr := mic.ListDevices()
	if derr != nil {
		log.Printf("[SUB][AUDIO] list devices failed: %v", derr)
		return fmt.Sprintf("麦克风：设备不可用（ID %d）", deviceID)
	}
	for _, dev := range devices {
		if dev.ID == deviceID {
			return subtitleMicDisplayName(dev.Name, fmt.Sprintf("麦克风 %d", dev.ID+1))
		}
	}
	return fmt.Sprintf("麦克风：设备不可用（ID %d）", deviceID)
}

func newSubAudioDlgState(a *App) *subAudioDlgState {
	dpi := 96
	if a != nil && a.dpi >= 96 {
		dpi = a.dpi
	}
	base := &micDlgState{
		app:         a,
		dpi:         dpi,
		hover:       micDlgHitNone,
		pressed:     micDlgHitNone,
		statusLevel: micDlgStatusNeutral,
	}
	base.initPalette()
	base.createFonts()
	base.createPens()
	arrow, _, _ := procMicDlgLoadCursorW.Call(0, uintptr(micDlgIDCArrow))
	base.cursorArrow = arrow
	hand, _, _ := procMicDlgLoadCursorW.Call(0, uintptr(micDlgIDCHand))
	base.cursorHand = hand

	d := &subAudioDlgState{micDlgState: base, currentIdx: -1}
	d.loadEntries()
	return d
}

func (d *subAudioDlgState) loadEntries() {
	entries := make([]subAudioItem, 0, 2)
	entries = append(entries,
		subAudioItem{
			source:   store.AudioSourceSystem,
			deviceID: mic.DefaultDeviceID,
			label:    "系统声音（默认，捕获电脑播放声音）",
		},
		subAudioItem{
			source:   store.AudioSourceMic,
			deviceID: mic.DefaultDeviceID,
			label:    "麦克风：系统默认（自动选择）",
		},
	)

	devices, err := mic.ListDevices()
	if err != nil {
		log.Printf("[SUB][AUDIO] list input devices failed: %v", err)
		d.devicesErr = err
	} else {
		for i, dev := range devices {
			label := subtitleMicDisplayName(dev.Name, fmt.Sprintf("麦克风 %d", i+1))
			if dev.IsDefault {
				label += "（默认）"
			}
			entries = append(entries, subAudioItem{
				source:   store.AudioSourceMic,
				deviceID: dev.ID,
				label:    label,
			})
		}
	}
	d.entries = entries
	d.items = make([]micDlgItem, len(entries))
	for i, it := range entries {
		d.items[i] = micDlgItem{id: uint32(i), label: it.label}
	}

	source, deviceID, err := store.LoadSubtitleAudioSource()
	if err != nil {
		log.Printf("[SUB][AUDIO] load subtitle audio source failed: %v", err)
		d.status = "读取当前字幕输入设置失败"
		d.statusLevel = micDlgStatusError
		source = store.AudioSourceSystem
		deviceID = mic.DefaultDeviceID
	}

	currentIdx := -1
	currentName := ""
	if source == store.AudioSourceMic {
		if deviceID == 0 || deviceID == mic.DefaultDeviceID {
			currentIdx = 1
		} else {
			for i := 2; i < len(entries); i++ {
				if entries[i].source == store.AudioSourceMic && entries[i].deviceID == deviceID {
					currentIdx = i
					break
				}
			}
			if currentIdx < 0 {
				currentName = fmt.Sprintf("麦克风：设备不可用（ID %d）", deviceID)
			}
		}
	} else {
		// 默认（以及任何未知旧值）都回退到系统声音。
		for i := range entries {
			if entries[i].source == store.AudioSourceSystem {
				currentIdx = i
				break
			}
		}
	}
	if currentIdx >= 0 {
		currentName = entries[currentIdx].label
	}
	d.currentIdx = currentIdx
	d.currentName = currentName

	if currentIdx >= 0 {
		d.selected = currentIdx
	} else {
		d.selected = 0
	}
	d.ensureSelectedVisible()
}

func (d *subAudioDlgState) paint(hdc uintptr) {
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

func (d *subAudioDlgState) paintContent(hdc uintptr, rc RECT) {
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
	micDlgDrawText(hdc, d.fontTitle, textColor, "字幕输入设备", lay.title,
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
	micDlgDrawText(hdc, d.fontSection, sectionColor, "当前字幕输入", lay.curLabel,
		micDlgDTLeft|micDlgDTSingleLine|micDlgDTVCenter|micDlgDTNoPrefix)
	micDlgRoundRect(hdc, lay.curBox, d.scale(10), d.brSurface, d.penBorder)
	curRect := RECT{
		Left:   lay.curBox.Left + d.scale(14),
		Top:    lay.curBox.Top,
		Right:  lay.curBox.Right - d.scale(14),
		Bottom: lay.curBox.Bottom,
	}
	curName := d.currentName
	if curName == "" {
		curName = "系统声音（默认）"
	}
	micDlgDrawText(hdc, d.fontBodyBold, textColor, curName, curRect,
		micDlgDTLeft|micDlgDTSingleLine|micDlgDTVCenter|micDlgDTEndEllipsis|micDlgDTNoPrefix)

	// Source rows
	vis := int(d.visibleRowCount())
	start := d.scroll
	if start < 0 {
		start = 0
	}
	end := start + vis
	if end > len(d.entries) {
		end = len(d.entries)
	}
	for idx := start; idx < end; idx++ {
		r, ok := d.rowRect(lay, idx)
		if !ok {
			continue
		}
		it := d.entries[idx]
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

		if idx == d.currentIdx {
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

func (d *subAudioDlgState) applyItem(idx int) {
	if d.closeTimerOn {
		return
	}
	if idx < 0 || idx >= len(d.entries) {
		return
	}
	item := d.entries[idx]
	if err := store.SaveSubtitleAudioSource(item.source, item.deviceID); err != nil {
		log.Printf("[SUB][AUDIO] save subtitle audio source failed: %v", err)
		d.status = "保存失败：" + err.Error()
		d.statusLevel = micDlgStatusError
		d.invalidate()
		return
	}
	d.currentIdx = idx
	d.currentName = item.label
	d.selected = idx
	d.status = "已保存"
	d.statusLevel = micDlgStatusSuccess
	log.Printf("[SUB][AUDIO] selected source=%s deviceID=%d label=%q", item.source, item.deviceID, item.label)
	d.invalidate()

	if d.hwnd == 0 {
		return
	}
	timerID, _, _ := procMicDlgSetTimer.Call(d.hwnd, subAudioDlgTimerID, subAudioDlgTimerCloseMs, 0)
	if timerID != 0 {
		d.closeTimerOn = true
		return
	}
	procDestroyWindow.Call(d.hwnd)
}

func (d *subAudioDlgState) handleKey(vk uintptr, lParam uintptr) bool {
	repeat := lParam&(1<<30) != 0
	switch vk {
	case micDlgVKEscape:
		if !repeat {
			procDestroyWindow.Call(d.hwnd)
		}
		return true
	case micDlgVKReturn:
		if !repeat && d.selected >= 0 && d.selected < len(d.entries) {
			d.applyItem(d.selected)
		}
		return true
	case micDlgVKUp:
		if len(d.entries) > 0 {
			if d.selected > 0 {
				d.selected--
			} else {
				d.selected = len(d.entries) - 1
			}
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case micDlgVKDown:
		if len(d.entries) > 0 {
			if d.selected < len(d.entries)-1 {
				d.selected++
			} else {
				d.selected = 0
			}
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case micDlgVKHome:
		if len(d.entries) > 0 {
			d.selected = 0
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case micDlgVKEnd:
		if len(d.entries) > 0 {
			d.selected = len(d.entries) - 1
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case micDlgVKPrior:
		if len(d.entries) > 0 {
			d.selected -= int(d.visibleRowCount())
			if d.selected < 0 {
				d.selected = 0
			}
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case micDlgVKNext:
		if len(d.entries) > 0 {
			d.selected += int(d.visibleRowCount())
			if d.selected >= len(d.entries) {
				d.selected = len(d.entries) - 1
			}
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	}
	return false
}

// showSubtitleAudioDialog 打开原生自绘的字幕输入设备选择窗口。
// 系统声音保存为 SourceSystem + DefaultDeviceID；麦克风保存为 SourceMic + id。
func (a *App) showSubtitleAudioDialog() {
	if a == nil {
		return
	}
	if activeSubAudioDialog != nil {
		micDlgActivateWindow(activeSubAudioDialog.hwnd)
		return
	}

	instance := a.instance
	if instance == 0 {
		instance, _, _ = procGetModuleHandleW.Call(0)
	}
	if !subAudioDlgEnsureClass(instance) {
		ShowMessage("豆包语音输入", "无法初始化字幕输入设备窗口。", true)
		return
	}

	d := newSubAudioDlgState(a)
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

	cls := micDlgUTF16Ptr(subAudioDlgWindowClass)
	title := micDlgUTF16Ptr("豆包语音输入 - 字幕输入设备")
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
		log.Printf("[SUB][AUDIO] CreateWindowExW failed: %v", callErr)
		ShowMessage("豆包语音输入", "无法打开字幕输入设备窗口。", true)
		return
	}
	d.hwnd = hwnd
	activeSubAudioDialog = d
	d.applyWindowShape()
	micDlgActivateWindow(hwnd)
	procInvalidateRect.Call(hwnd, 0, 0)

	// Modal loop on the UI thread while the dialog is open.
	var msg MSG
	for activeSubAudioDialog != nil {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		r := int32(ret)
		if r == -1 {
			continue
		}
		if r == 0 {
			if activeSubAudioDialog != nil && activeSubAudioDialog.hwnd != 0 {
				procDestroyWindow.Call(activeSubAudioDialog.hwnd)
			}
			procPostQuitMessage.Call(msg.WParam)
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					log.Printf("[SUB][AUDIO] Panic: %v", rec)
				}
			}()
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}()
	}
	if activeSubAudioDialog == d {
		if d.hwnd != 0 {
			procDestroyWindow.Call(d.hwnd)
		}
		d.cleanup()
		activeSubAudioDialog = nil
	}
	runtime.KeepAlive(d)
}

func subAudioDlgWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	d := activeSubAudioDialog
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
		if wParam == subAudioDlgTimerID {
			if d.closeTimerOn {
				procMicDlgKillTimer.Call(hwnd, subAudioDlgTimerID)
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
		if activeSubAudioDialog == d {
			activeSubAudioDialog = nil
		}
		return 0
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}
