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

// finishButtonState 仅 UI 线程访问；按钮拥有独立的分层表面缓存，不与主悬浮窗共享图层表面。
type finishButtonState struct {
	hovered   bool
	pressed   bool
	tracking  bool
	capturing bool
	shown     bool
	warned    bool

	x, y, w, h int32
	surface    layeredSurface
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
	a.finishBtn.surface.release()
	if a.overBtnHwnd != 0 {
		procDestroyWindow.Call(a.overBtnHwnd)
		a.overBtnHwnd = 0
	}
	a.finishBtn = finishButtonState{}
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
	geomChanged := !f.shown || f.x != x || f.y != y || f.w != w || f.h != h || f.surface.dc == 0 || f.surface.w != w || f.surface.h != h
	if geomChanged {
		if !f.surface.ensure(w, h) {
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
	if !f.surface.ensure(f.w, f.h) {
		return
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
	compositeFinishButton(f.surface.pix, int(f.w), int(f.h), u, hovered, pressed, text)
	f.surface.blit()

	attempted, ok, callErr := f.surface.upload(a.overBtnHwnd, f.x, f.y, 255, 0)
	if attempted && !ok && !f.warned {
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
		x, y := pointFromLParam(lParam)
		inside := finishButtonPointInside(x, y, a.finishBtn.w, a.finishBtn.h)
		a.setFinishButtonHover(hwnd, inside, true)
		return 0
	case WM_MOUSELEAVE:
		a.finishBtn.tracking = false
		a.setFinishButtonHover(hwnd, false, false)
		return 0
	case WM_LBUTTONDOWN:
		x, y := pointFromLParam(lParam)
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
		x, y := pointFromLParam(lParam)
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
