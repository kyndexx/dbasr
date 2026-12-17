//go:build windows

package tray

import (
	"log"
	"math"
	"unsafe"
)

// 听写悬浮窗“完成”按钮：独立 owned top-level 分层小窗。
// 主悬浮窗保持 WS_EX_TRANSPARENT 完全穿透；本窗口仅覆盖按钮胶囊区域，负责命中、悬停、按下与绘制。

const (
	overlayFinishButtonClass = "DoubaoIMEOverlayBtn"
	overlayFinishButtonTitle = "完成听写"

	// smallMasks kind 1-5 已被主悬浮窗使用，6-9 保留给“完成”按钮及其后续扩展。
	finishButtonMaskKind = 6
)

type trackMouseEventData struct {
	CbSize      uint32
	DwFlags     uint32
	HwndTrack   uintptr
	DwHoverTime uint32
}

// finishButtonState 仅 UI 线程访问；按钮拥有独立的分层表面缓存，不与主悬浮窗共享 layerDC/layerPix。
type finishButtonState struct {
	hovered   bool
	pressed   bool
	tracking  bool
	capturing bool
	shown     bool
	warned    bool

	x, y, w, h int32
	dc         uintptr
	bmp        uintptr
	oldBmp     uintptr
	bits       unsafe.Pointer
	dcW, dcH   int32
	pix        []byte
}

func (a *App) ensureOverlayFinishButtonWindow() {
	if a.overBtnHwnd != 0 || a.overHwnd == 0 {
		return
	}
	lay := a.overlayLayoutFor(false, true)
	btn := lay.finishBtn
	w := btn.Right - btn.Left
	h := btn.Bottom - btn.Top
	if w <= 0 || h <= 0 {
		return
	}
	ex := uintptr(WS_EX_TOOLWINDOW | WS_EX_TOPMOST | WS_EX_NOACTIVATE | WS_EX_LAYERED)
	cls := utf16Ptr(overlayFinishButtonClass)
	title := utf16Ptr(overlayFinishButtonTitle)
	hwnd, _, _ := procCreateWindowExW.Call(
		ex,
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(title)),
		uintptr(WS_POPUP),
		0, 0, uintptr(w), uintptr(h),
		a.overHwnd, 0, a.instance, 0,
	)
	if hwnd == 0 {
		log.Printf("[OVERLAY] finish button CreateWindowEx failed")
		return
	}
	a.overBtnHwnd = hwnd
}

func (a *App) hideFinishButtonUI() {
	capturing := a.finishBtn.capturing
	a.finishBtn.capturing = false
	a.finishBtn.pressed = false
	a.finishBtn.hovered = false
	a.finishBtn.tracking = false
	if capturing {
		procReleaseCapture.Call()
	}
	if a.overBtnHwnd != 0 {
		procShowWindow.Call(a.overBtnHwnd, SW_HIDE)
	}
	a.finishBtn.shown = false
}

func (a *App) cleanupFinishButtonUI() {
	a.hideFinishButtonUI()
	a.releaseFinishButtonSurface()
	if a.overBtnHwnd != 0 {
		procDestroyWindow.Call(a.overBtnHwnd)
		a.overBtnHwnd = 0
	}
	a.finishBtn = finishButtonState{}
}

func (a *App) releaseFinishButtonSurface() {
	f := &a.finishBtn
	if f.dc != 0 {
		if f.oldBmp != 0 {
			procSelectObject.Call(f.dc, f.oldBmp)
			f.oldBmp = 0
		}
		if f.bmp != 0 {
			procDeleteObject.Call(f.bmp)
			f.bmp = 0
		}
		procDeleteDC.Call(f.dc)
		f.dc = 0
	} else if f.bmp != 0 {
		procDeleteObject.Call(f.bmp)
		f.bmp = 0
	}
	f.bits = nil
	f.dcW = 0
	f.dcH = 0
	f.pix = nil
}

func (a *App) ensureFinishButtonSurface(w, h int32) bool {
	if w <= 0 || h <= 0 {
		return false
	}
	f := &a.finishBtn
	if f.dc != 0 && f.bmp != 0 && f.bits != nil && f.dcW == w && f.dcH == h {
		return true
	}
	a.releaseFinishButtonSurface()

	dc, _, _ := procCreateCompatibleDC.Call(0)
	if dc == 0 {
		return false
	}
	var bmi BITMAPINFO
	bmi.Header.BiSize = uint32(unsafe.Sizeof(BITMAPINFOHEADER{}))
	bmi.Header.BiWidth = w
	bmi.Header.BiHeight = -h
	bmi.Header.BiPlanes = 1
	bmi.Header.BiBitCount = 32
	bmi.Header.BiCompression = BI_RGB
	var bits unsafe.Pointer
	bmp, _, _ := procCreateDIBSection.Call(dc, uintptr(unsafe.Pointer(&bmi)), DIB_RGB_COLORS, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		if bmp != 0 {
			procDeleteObject.Call(bmp)
		}
		procDeleteDC.Call(dc)
		return false
	}
	old, _, _ := procSelectObject.Call(dc, bmp)
	f.dc = dc
	f.bmp = bmp
	f.oldBmp = old
	f.bits = bits
	f.dcW = w
	f.dcH = h
	f.pix = make([]byte, int(w)*int(h)*4)
	return true
}

// syncFinishButtonWindow 在每次主悬浮窗更新/DPI 变化后同步按钮的显隐、位置与置顶顺序。
func (a *App) syncFinishButtonWindow() {
	if a.overHwnd == 0 || a.overBtnHwnd == 0 {
		return
	}
	a.mu.Lock()
	st := a.overlay
	a.mu.Unlock()
	active := a.overVisible && st.Visible && st.Finishable && !st.Subtitle
	if !active {
		a.hideFinishButtonUI()
		return
	}
	lay := a.overlayLayoutFor(false, true)
	btn := lay.finishBtn
	w := btn.Right - btn.Left
	h := btn.Bottom - btn.Top
	if w <= 0 || h <= 0 {
		a.hideFinishButtonUI()
		return
	}
	x := a.overX + btn.Left
	y := a.overY + btn.Top

	f := &a.finishBtn
	geomChanged := !f.shown || f.x != x || f.y != y || f.w != w || f.h != h || f.dc == 0 || f.dcW != w || f.dcH != h
	if geomChanged {
		if !a.ensureFinishButtonSurface(w, h) {
			a.hideFinishButtonUI()
			return
		}
		f.x, f.y, f.w, f.h = x, y, w, h
		a.renderFinishButton()
	}
	// 主悬浮窗每次更新都会 SetWindowPos(HWND_TOPMOST)；这里再次置顶并把按钮显示出来（不激活）。
	procSetWindowPos.Call(
		a.overBtnHwnd, HWND_TOPMOST,
		uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		SWP_NOACTIVATE|SWP_SHOWWINDOW,
	)
	f.shown = true
}

func (a *App) renderFinishButton() {
	f := &a.finishBtn
	if a.overBtnHwnd == 0 || f.w <= 0 || f.h <= 0 {
		return
	}
	if !a.ensureFinishButtonSurface(f.w, f.h) {
		return
	}
	need := int(f.w) * int(f.h) * 4
	if len(f.pix) != need {
		f.pix = make([]byte, need)
	}
	var text *textMask
	if a.hwndBtnFont != 0 {
		if cm := a.getSmallMask(finishButtonMaskKind, a.hwndBtnFont, "完成", false, 0); cm != nil {
			text = cm.mask
		}
	}
	pressed := f.pressed && f.hovered
	hovered := f.hovered && !pressed
	u := float64(a.dpi) / 96.0
	if u <= 0 {
		u = 1
	}
	compositeFinishButton(f.pix, int(f.w), int(f.h), u, hovered, pressed, text)
	dst := unsafe.Slice((*byte)(f.bits), need)
	copy(dst, f.pix)

	hdcScreen, _, _ := procGetDC.Call(0)
	if hdcScreen == 0 {
		return
	}
	size := SIZE{Cx: f.w, Cy: f.h}
	srcPt := POINT{X: 0, Y: 0}
	dstPt := POINT{X: f.x, Y: f.y}
	blend := BLENDFUNCTION{
		BlendOp:             AC_SRC_OVER,
		BlendFlags:          0,
		SourceConstantAlpha: 255,
		AlphaFormat:         AC_SRC_ALPHA,
	}
	r, _, callErr := procUpdateLayeredWindow.Call(
		a.overBtnHwnd,
		hdcScreen,
		uintptr(unsafe.Pointer(&dstPt)),
		uintptr(unsafe.Pointer(&size)),
		f.dc,
		uintptr(unsafe.Pointer(&srcPt)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ULW_ALPHA,
	)
	procReleaseDC.Call(0, hdcScreen)
	if r == 0 && !f.warned {
		f.warned = true
		log.Printf("[OVERLAY] finish button UpdateLayeredWindow failed: %v", callErr)
	}
}

func finishButtonPalette(hovered, pressed bool) (fillA, borderA, textA float64) {
	switch {
	case pressed:
		return 0.48, 1.0, 1.0
	case hovered:
		return 0.36, 0.85, 1.0
	default:
		return 0.24, 0.65, 0.96
	}
}

// compositeFinishButton 绘制“完成”胶囊按钮：录音强调色半透明玻璃填充、边框、对勾与 13px/600 文字。
func compositeFinishButton(pix []byte, w, h int, u float64, hovered, pressed bool, text *textMask) {
	if w <= 0 || h <= 0 || len(pix) != w*h*4 {
		return
	}
	if u <= 0 {
		u = 1
	}
	clear(pix)
	fillA, borderA, textA := finishButtonPalette(hovered, pressed)
	const ar, ag, ab = 255.0, 138.0, 138.0

	cx := float64(w) / 2
	cy := float64(h) / 2
	halfW := float64(w) / 2
	halfH := float64(h) / 2
	rad := math.Min(halfH, 18*u)
	bw := math.Max(1, 1.1*u)

	for y := 0; y < h; y++ {
		py := float64(y) + 0.5
		row := y * w * 4
		for x := 0; x < w; x++ {
			px := float64(x) + 0.5
			d := roundRectSDF(px, py, cx, cy, halfW, halfH, rad)
			if d >= 0.7 {
				continue
			}
			cov := smoothstep(0.7, -0.7, d)
			if cov <= 0 {
				continue
			}
			idx := row + x*4
			noise := glassNoise[((y&63)<<6)|(x&63)]
			overPixel(pix, idx, ar, ag, ab, clamp01(fillA+noise*0.02)*cov)
			if py < cy {
				sheen := (1 - py/cy) * 0.05
				overPixel(pix, idx, 255, 255, 255, sheen*cov)
			}
			if d > -(bw + 0.7) {
				innerCov := smoothstep(0.7, -0.7, d+bw)
				if ring := cov - innerCov; ring > 0 {
					overPixel(pix, idx, ar, ag, ab, borderA*ring)
				}
			}
		}
	}

	iconW := 12 * u
	gap := 4 * u
	tw := 0.0
	if text != nil && text.w > 2 {
		tw = float64(text.w - 2)
	}
	groupW := iconW + gap + tw
	left := (float64(w) - groupW) / 2
	if left < 2*u {
		left = 2 * u
	}
	iconCX := left + iconW/2
	const tr, tg, tb = 255.0, 247.0, 247.0
	drawSegment(pix, w, h, iconCX-4.2*u, cy+0.2*u, iconCX-1.2*u, cy+3.2*u, 1.45*u, tr, tg, tb, textA)
	drawSegment(pix, w, h, iconCX-1.2*u, cy+3.2*u, iconCX+4.4*u, cy-3.2*u, 1.45*u, tr, tg, tb, textA)
	if text != nil {
		dx := int(math.Round(left + iconW + gap))
		dy := int(math.Round(cy - float64(text.h)/2))
		blendMask(pix, w, h, text, dx, dy, tr, tg, tb, textA)
	}
}

func finishButtonClientPoint(lParam uintptr) (int32, int32) {
	x := int32(int16(uint16(lParam & 0xffff)))
	y := int32(int16(uint16((lParam >> 16) & 0xffff)))
	return x, y
}

func finishButtonPointInside(x, y, w, h int32) bool {
	return w > 0 && h > 0 && x >= 0 && y >= 0 && x < w && y < h
}

func (a *App) setFinishButtonHover(hwnd uintptr, inside, track bool) {
	changed := a.finishBtn.hovered != inside
	a.finishBtn.hovered = inside
	if track && !a.finishBtn.tracking {
		tme := trackMouseEventData{
			CbSize:    uint32(unsafe.Sizeof(trackMouseEventData{})),
			DwFlags:   TME_LEAVE,
			HwndTrack: hwnd,
		}
		if r, _, _ := procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme))); r != 0 {
			a.finishBtn.tracking = true
		}
	}
	if changed && a.finishBtn.shown {
		a.renderFinishButton()
	}
}

func (a *App) overlayFinishButtonWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case WM_MOUSEACTIVATE:
		return MA_NOACTIVATE
	case WM_SETCURSOR:
		if cur, _, _ := procLoadCursorW.Call(0, IDC_HAND); cur != 0 {
			procSetCursor.Call(cur)
			return 1
		}
	case WM_MOUSEMOVE:
		x, y := finishButtonClientPoint(lParam)
		inside := finishButtonPointInside(x, y, a.finishBtn.w, a.finishBtn.h)
		a.setFinishButtonHover(hwnd, inside, true)
		return 0
	case WM_MOUSELEAVE:
		a.finishBtn.tracking = false
		a.setFinishButtonHover(hwnd, false, false)
		return 0
	case WM_LBUTTONDOWN:
		x, y := finishButtonClientPoint(lParam)
		if !finishButtonPointInside(x, y, a.finishBtn.w, a.finishBtn.h) {
			return 0
		}
		a.finishBtn.hovered = true
		a.finishBtn.pressed = true
		a.finishBtn.capturing = true
		procSetCapture.Call(hwnd)
		if a.finishBtn.shown {
			a.renderFinishButton()
		}
		return 0
	case WM_LBUTTONUP:
		x, y := finishButtonClientPoint(lParam)
		inside := finishButtonPointInside(x, y, a.finishBtn.w, a.finishBtn.h)
		wasPressed := a.finishBtn.pressed
		a.finishBtn.pressed = false
		if a.finishBtn.capturing {
			a.finishBtn.capturing = false
			procReleaseCapture.Call()
		}
		if wasPressed && inside {
			a.finishFromButton()
			return 0
		}
		if a.finishBtn.hovered != inside {
			a.finishBtn.hovered = inside
		}
		if a.finishBtn.shown {
			a.renderFinishButton()
		}
		return 0
	case WM_CAPTURECHANGED:
		wasPressed := a.finishBtn.pressed
		a.finishBtn.capturing = false
		a.finishBtn.pressed = false
		if wasPressed && a.finishBtn.shown {
			a.renderFinishButton()
		}
		return 0
	case WM_CANCELMODE:
		wasPressed := a.finishBtn.pressed
		capturing := a.finishBtn.capturing
		a.finishBtn.capturing = false
		a.finishBtn.pressed = false
		if capturing {
			procReleaseCapture.Call()
		}
		if wasPressed && a.finishBtn.shown {
			a.renderFinishButton()
		}
		return 0
	case WM_LBUTTONDBLCLK:
		return 0
	case WM_DPICHANGED:
		a.applyOverlayDPI(int(wParam & 0xffff))
		return 0
	case WM_PAINT:
		var ps PAINTSTRUCT
		procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case WM_ERASEBKGND:
		return 1
	case WM_DESTROY:
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}
