//go:build windows

package tray

import (
	"log"
	"math"
	"time"
	"unsafe"
)

// 独立 Toast 通知窗口：拥有自己的 DPI、字体、文字 mask、分层表面与定时器。
// 不读写主悬浮窗的 a.dpi、共享字体、smallMasks、layerDC/layerPix。

const (
	toastWindowClass = "DoubaoIMEToast"

	timerIDToastHold = 3
	timerIDToastAnim = 4

	toastAnimTimerMs    = 33
	toastEnterMs        = 180
	toastHoldMs         = 2600
	toastExitMs         = 220
	toastSlideLogical   = 6
	toastMarginLogical  = 16
	toastDefaultHoldDur = toastHoldMs * time.Millisecond
)

type toastRequest struct {
	gen    uint64
	text   string
	level  OverlayLevel
	anchor uintptr
	hold   time.Duration
}

// toastQueue 是纯状态机：show 请求覆盖 pending 并递增 generation；
// dismiss 递增 generation 并清空 pending；UI 线程只接受与当前 generation 匹配的 update/dismiss。
type toastQueue struct {
	gen          uint64
	pending      toastRequest
	pendingValid bool
	dismissed    bool
}

func (q *toastQueue) enqueue(req toastRequest) (uint64, toastRequest) {
	q.gen++
	q.dismissed = false
	req.gen = q.gen
	q.pending = req
	q.pendingValid = true
	return q.gen, req
}

func (q *toastQueue) dismiss() uint64 {
	q.gen++
	q.pending = toastRequest{}
	q.pendingValid = false
	q.dismissed = false
	return q.gen
}

func (q *toastQueue) acceptUpdate(gen uint64) (toastRequest, bool) {
	if gen == 0 || !q.pendingValid || q.gen != gen || q.pending.gen != gen {
		return toastRequest{}, false
	}
	req := q.pending
	q.pendingValid = false
	return req, true
}

func (q *toastQueue) acceptDismiss(gen uint64) bool {
	if gen == 0 || q.gen != gen || q.dismissed {
		return false
	}
	q.pendingValid = false
	q.dismissed = true
	return true
}

type toastPhase int

const (
	toastPhaseIdle toastPhase = iota
	toastPhaseIn
	toastPhaseHold
	toastPhaseOut
)

// toastRuntime 仅 UI 线程访问。
type toastRuntime struct {
	dpi  int
	font uintptr

	maskDPI    int
	maskText   string
	maskMaxW   int32
	mask       *textMask
	maskShadow *textMask

	phase      toastPhase
	phaseStart time.Time
	req        toastRequest
	lay        toastLayout
	x, y, w, h int32
	alpha      byte

	holdTimerOn bool
	animTimerOn bool
	warned      bool

	dc     uintptr
	bmp    uintptr
	oldBmp uintptr
	bits   unsafe.Pointer
	dcW    int32
	dcH    int32
	pix    []byte
}

// —— 对外 API（任意 goroutine 可调用） ——

func (a *App) ToastAvailable() bool {
	a.toastMu.Lock()
	ok := a.toastReady && a.hwnd != 0
	a.toastMu.Unlock()
	return ok
}

func (a *App) ShowStartupToast() {
	if !a.enqueueToast(toastStartupText, OverlaySuccess, 0) {
		log.Printf("[TOAST] startup toast unavailable")
	}
}

func (a *App) ShowClipboardToast(reason string, anchor uintptr) bool {
	return a.enqueueToast(clipboardToastText(reason), OverlayWarning, anchor)
}

func (a *App) DismissToast() {
	a.postToastDismiss()
}

func (a *App) enqueueToast(text string, level OverlayLevel, anchor uintptr) bool {
	if text == "" {
		return false
	}
	a.toastMu.Lock()
	if !a.toastReady || a.hwnd == 0 {
		a.toastMu.Unlock()
		return false
	}
	gen, _ := a.toastQ.enqueue(toastRequest{
		text:   text,
		level:  level,
		anchor: anchor,
		hold:   toastDefaultHoldDur,
	})
	hwnd := a.hwnd
	a.toastMu.Unlock()
	procPostMessageW.Call(hwnd, WM_TOAST_UPDATE, uintptr(gen), 0)
	return true
}

func (a *App) postToastDismiss() {
	a.toastMu.Lock()
	gen := a.toastQ.dismiss()
	hwnd := a.hwnd
	a.toastMu.Unlock()
	if hwnd != 0 {
		procPostMessageW.Call(hwnd, WM_TOAST_DISMISS, uintptr(gen), 0)
	}
}

func (a *App) toastGenCurrent(gen uint64) bool {
	a.toastMu.Lock()
	ok := a.toastQ.gen == gen
	a.toastMu.Unlock()
	return ok
}

// —— UI 线程：消息处理 ——

func (a *App) handleToastUpdate(gen uint64) {
	a.toastMu.Lock()
	req, ok := a.toastQ.acceptUpdate(gen)
	a.toastMu.Unlock()
	if !ok {
		return
	}
	a.showToastNowUI(req)
}

func (a *App) handleToastDismiss(gen uint64) {
	a.toastMu.Lock()
	ok := a.toastQ.acceptDismiss(gen)
	a.toastMu.Unlock()
	if !ok {
		return
	}
	a.hideToastNowUI()
}

// —— UI 线程：窗口与资源 ——

func (a *App) ensureToastWindow() bool {
	if a.toastHwnd != 0 {
		return true
	}
	dpi := a.dpi
	if dpi < 96 {
		dpi = 96
	}
	lay := toastLayoutFor(dpi)
	ex := uintptr(WS_EX_TOOLWINDOW | WS_EX_TOPMOST | WS_EX_NOACTIVATE | WS_EX_LAYERED | WS_EX_TRANSPARENT)
	cls := utf16Ptr(toastWindowClass)
	hwnd, _, _ := procCreateWindowExW.Call(
		ex,
		uintptr(unsafe.Pointer(cls)),
		0,
		uintptr(WS_POPUP),
		0, 0, uintptr(lay.winW), uintptr(lay.winH),
		0, 0, a.instance, 0,
	)
	if hwnd == 0 {
		log.Printf("[TOAST] CreateWindowEx failed")
		return false
	}
	a.toastHwnd = hwnd
	a.toast.dpi = dpi
	a.toastMu.Lock()
	a.toastReady = true
	a.toastMu.Unlock()
	return true
}

func (a *App) cleanupToast() {
	a.toastMu.Lock()
	a.toastReady = false
	a.toastQ.dismiss()
	a.toastMu.Unlock()
	if a.toastHwnd != 0 {
		procDestroyWindow.Call(a.toastHwnd)
	}
	a.releaseToastRuntimeUI()
}

// releaseToastRuntimeUI 幂等释放 Toast 自己的定时器、字体、mask 缓存与分层表面。
func (a *App) releaseToastRuntimeUI() {
	a.stopToastTimers()
	rt := &a.toast
	a.releaseToastSurface()
	if rt.font != 0 {
		procDeleteObject.Call(rt.font)
		rt.font = 0
	}
	rt.maskDPI = 0
	rt.maskText = ""
	rt.maskMaxW = 0
	rt.mask = nil
	rt.maskShadow = nil
	rt.phase = toastPhaseIdle
	rt.phaseStart = time.Time{}
	rt.alpha = 0
	rt.req = toastRequest{}
}

func (a *App) releaseToastSurface() {
	rt := &a.toast
	if rt.dc != 0 {
		if rt.oldBmp != 0 {
			procSelectObject.Call(rt.dc, rt.oldBmp)
			rt.oldBmp = 0
		}
		if rt.bmp != 0 {
			procDeleteObject.Call(rt.bmp)
			rt.bmp = 0
		}
		procDeleteDC.Call(rt.dc)
		rt.dc = 0
	} else if rt.bmp != 0 {
		procDeleteObject.Call(rt.bmp)
		rt.bmp = 0
	}
	rt.bits = nil
	rt.dcW = 0
	rt.dcH = 0
	rt.pix = nil
}

func (a *App) ensureToastSurface(w, h int32) bool {
	if w <= 0 || h <= 0 {
		return false
	}
	rt := &a.toast
	if rt.dc != 0 && rt.bmp != 0 && rt.bits != nil && rt.dcW == w && rt.dcH == h {
		return true
	}
	a.releaseToastSurface()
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
	rt.dc = dc
	rt.bmp = bmp
	rt.oldBmp = old
	rt.bits = bits
	rt.dcW = w
	rt.dcH = h
	rt.pix = make([]byte, int(w)*int(h)*4)
	return true
}

func (a *App) clearToastMask() {
	rt := &a.toast
	rt.maskDPI = 0
	rt.maskText = ""
	rt.maskMaxW = 0
	rt.mask = nil
	rt.maskShadow = nil
}

func (a *App) ensureToastFont() bool {
	rt := &a.toast
	if rt.dpi < 96 {
		rt.dpi = 96
	}
	if rt.font != 0 {
		return true
	}
	face := utf16Ptr("Microsoft YaHei UI")
	rt.font = createUIFont(-toastScale(rt.dpi, toastFontSizeLogical), 500, 134, face)
	return rt.font != 0
}

func (a *App) toastSetDPI(dpi int) {
	dpi = normalizeToastDPI(dpi)
	rt := &a.toast
	if rt.font != 0 && rt.dpi == dpi {
		return
	}
	if rt.font != 0 {
		procDeleteObject.Call(rt.font)
		rt.font = 0
	}
	a.clearToastMask()
	a.releaseToastSurface()
	rt.dpi = dpi
	if !a.ensureToastFont() {
		log.Printf("[TOAST] create font failed (dpi=%d)", dpi)
	}
}

func (a *App) toastMaskFor(text string, lay toastLayout) (*textMask, *textMask) {
	rt := &a.toast
	if rt.mask != nil && rt.maskDPI == rt.dpi && rt.maskText == text && rt.maskMaxW == lay.textW {
		return rt.mask, rt.maskShadow
	}
	if !a.ensureToastFont() {
		return nil, nil
	}
	rt.maskDPI = rt.dpi
	rt.maskText = text
	rt.maskMaxW = lay.textW
	rt.mask, rt.maskShadow = renderToastTextMask(rt.dpi, rt.font, text, lay.textW)
	return rt.mask, rt.maskShadow
}

func (a *App) renderToastPixels() bool {
	rt := &a.toast
	if a.toastHwnd == 0 {
		return false
	}
	lay := rt.lay
	if !a.ensureToastSurface(lay.winW, lay.winH) {
		return false
	}
	need := int(lay.winW) * int(lay.winH) * 4
	if len(rt.pix) != need {
		rt.pix = make([]byte, need)
	}
	mask, shadow := a.toastMaskFor(rt.req.text, lay)
	if err := compositeToast(rt.pix, lay, rt.req.level, mask, shadow); err != nil {
		log.Printf("[TOAST] composite failed: %v", err)
		return false
	}
	dst := unsafe.Slice((*byte)(rt.bits), need)
	copy(dst, rt.pix)
	return true
}

func (a *App) applyToastLayered(slideOffset int32, alpha byte) {
	rt := &a.toast
	if a.toastHwnd == 0 || rt.dc == 0 {
		return
	}
	hdcScreen, _, _ := procGetDC.Call(0)
	if hdcScreen == 0 {
		return
	}
	size := SIZE{Cx: rt.w, Cy: rt.h}
	srcPt := POINT{X: 0, Y: 0}
	dstPt := POINT{X: rt.x, Y: rt.y + slideOffset}
	blend := BLENDFUNCTION{
		BlendOp:             AC_SRC_OVER,
		BlendFlags:          0,
		SourceConstantAlpha: alpha,
		AlphaFormat:         AC_SRC_ALPHA,
	}
	r, _, callErr := procUpdateLayeredWindow.Call(
		a.toastHwnd,
		hdcScreen,
		uintptr(unsafe.Pointer(&dstPt)),
		uintptr(unsafe.Pointer(&size)),
		rt.dc,
		uintptr(unsafe.Pointer(&srcPt)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ULW_ALPHA,
	)
	procReleaseDC.Call(0, hdcScreen)
	if r == 0 && !rt.warned {
		rt.warned = true
		log.Printf("[TOAST] UpdateLayeredWindow failed: %v", callErr)
	}
	rt.alpha = alpha
}

// —— UI 线程：显示/隐藏/动画/DPI ——

func (a *App) toastDPIForAnchor(anchor uintptr) int {
	if anchor != 0 {
		if err := procGetDpiForWindow.Find(); err == nil {
			if dpi, _, _ := procGetDpiForWindow.Call(anchor); dpi >= 96 {
				return int(dpi)
			}
		}
	}
	if anchor == 0 {
		if dpi := systemDPI(); dpi >= 96 {
			return dpi
		}
	}
	if a.dpi >= 96 {
		return a.dpi
	}
	if dpi := systemDPI(); dpi >= 96 {
		return dpi
	}
	return 96
}

func (a *App) showToastNowUI(req toastRequest) {
	if req.hold <= 0 {
		req.hold = toastDefaultHoldDur
	}
	// 渲染前最后确认 generation：若期间已有 dismiss/新 overlay，直接放弃。
	if !a.toastGenCurrent(req.gen) {
		return
	}
	if a.toastHwnd == 0 {
		if !a.ensureToastWindow() {
			return
		}
	}
	dpi := a.toastDPIForAnchor(req.anchor)
	a.toastSetDPI(dpi)
	lay := toastLayoutFor(dpi)
	work := workAreaForAnchor(req.anchor)
	ballRect, avoidBall := a.floatingBallVisibleRect()
	x, y := toastPositionAvoidingBall(work, lay, toastMarginLogical, ballRect, avoidBall)

	rt := &a.toast
	same := rt.phase == toastPhaseHold &&
		rt.req.text == req.text && rt.req.level == req.level && rt.req.anchor == req.anchor &&
		rt.x == x && rt.y == y && rt.w == lay.winW && rt.h == lay.winH
	if same {
		rt.req = req
		procSetWindowPos.Call(a.toastHwnd, HWND_TOPMOST, 0, 0, 0, 0, SWP_NOMOVE|SWP_NOSIZE|SWP_NOACTIVATE)
		a.startToastHoldTimer(req.hold)
		return
	}

	wasVisible := rt.phase != toastPhaseIdle
	a.stopToastTimers()
	rt.req = req
	rt.lay = lay
	rt.x, rt.y, rt.w, rt.h = x, y, lay.winW, lay.winH
	if !a.renderToastPixels() {
		rt.phase = toastPhaseIdle
		rt.phaseStart = time.Time{}
		rt.alpha = 0
		if a.toastHwnd != 0 {
			procShowWindow.Call(a.toastHwnd, SW_HIDE)
		}
		return
	}
	if !a.toastGenCurrent(req.gen) {
		rt.phase = toastPhaseIdle
		rt.alpha = 0
		procShowWindow.Call(a.toastHwnd, SW_HIDE)
		return
	}
	rt.phase = toastPhaseIn
	rt.phaseStart = time.Now()
	rt.alpha = 0
	if !wasVisible {
		procShowWindow.Call(a.toastHwnd, SW_SHOWNOACTIVATE)
	}
	slide := int32(math.Round(float64(toastSlideLogical) * lay.unit))
	a.applyToastLayered(slide, 0)
	procSetWindowPos.Call(a.toastHwnd, HWND_TOPMOST, 0, 0, 0, 0, SWP_NOMOVE|SWP_NOSIZE|SWP_NOACTIVATE)
	a.startToastAnimTimer()
}

func (a *App) hideToastNowUI() {
	a.stopToastTimers()
	rt := &a.toast
	if a.toastHwnd != 0 {
		procShowWindow.Call(a.toastHwnd, SW_HIDE)
	}
	rt.phase = toastPhaseIdle
	rt.phaseStart = time.Time{}
	rt.alpha = 0
}

func (a *App) startToastAnimTimer() {
	rt := &a.toast
	if rt.animTimerOn || a.toastHwnd == 0 {
		return
	}
	if id, _, _ := procSetTimer.Call(a.toastHwnd, uintptr(timerIDToastAnim), uintptr(toastAnimTimerMs), 0); id != 0 {
		rt.animTimerOn = true
	}
}

func (a *App) startToastHoldTimer(d time.Duration) {
	rt := &a.toast
	if rt.holdTimerOn && a.toastHwnd != 0 {
		procKillTimer.Call(a.toastHwnd, timerIDToastHold)
		rt.holdTimerOn = false
	}
	ms := d.Milliseconds()
	if ms < 100 {
		ms = toastHoldMs
	}
	if a.toastHwnd == 0 {
		return
	}
	if id, _, _ := procSetTimer.Call(a.toastHwnd, uintptr(timerIDToastHold), uintptr(ms), 0); id != 0 {
		rt.holdTimerOn = true
	}
}

func (a *App) stopToastTimers() {
	rt := &a.toast
	if a.toastHwnd != 0 {
		if rt.holdTimerOn {
			procKillTimer.Call(a.toastHwnd, timerIDToastHold)
		}
		if rt.animTimerOn {
			procKillTimer.Call(a.toastHwnd, timerIDToastAnim)
		}
	}
	rt.holdTimerOn = false
	rt.animTimerOn = false
}

func (a *App) onToastHoldTimer() {
	rt := &a.toast
	if rt.holdTimerOn && a.toastHwnd != 0 {
		procKillTimer.Call(a.toastHwnd, timerIDToastHold)
	}
	rt.holdTimerOn = false
	if rt.phase != toastPhaseHold {
		return
	}
	rt.phase = toastPhaseOut
	rt.phaseStart = time.Now()
	a.startToastAnimTimer()
}

func (a *App) tickToast(now time.Time) {
	rt := &a.toast
	switch rt.phase {
	case toastPhaseIn:
		p := clamp01(now.Sub(rt.phaseStart).Seconds() / (float64(toastEnterMs) / 1000.0))
		eased := smoothstep(0, 1, p)
		alpha := byte(math.Round(eased * 255))
		if p > 0 && alpha < 1 {
			alpha = 1
		}
		slide := int32(math.Round((1 - eased) * float64(toastSlideLogical) * rt.lay.unit))
		if p >= 1 {
			alpha = 255
			slide = 0
		}
		a.applyToastLayered(slide, alpha)
		if p >= 1 {
			if rt.animTimerOn && a.toastHwnd != 0 {
				procKillTimer.Call(a.toastHwnd, timerIDToastAnim)
			}
			rt.animTimerOn = false
			rt.phase = toastPhaseHold
			rt.phaseStart = now
			a.startToastHoldTimer(rt.req.hold)
		}
	case toastPhaseHold:
		// 停留阶段由 hold 定时器驱动，不运行动画定时器。
		if rt.animTimerOn && a.toastHwnd != 0 {
			procKillTimer.Call(a.toastHwnd, timerIDToastAnim)
		}
		rt.animTimerOn = false
	case toastPhaseOut:
		p := clamp01(now.Sub(rt.phaseStart).Seconds() / (float64(toastExitMs) / 1000.0))
		eased := smoothstep(0, 1, p)
		alpha := byte(math.Round((1 - eased) * 255))
		if p >= 1 {
			a.finishToastHideUI()
			return
		}
		a.applyToastLayered(0, alpha)
	default:
		if rt.animTimerOn && a.toastHwnd != 0 {
			procKillTimer.Call(a.toastHwnd, timerIDToastAnim)
		}
		rt.animTimerOn = false
	}
}

func (a *App) finishToastHideUI() {
	a.stopToastTimers()
	rt := &a.toast
	if a.toastHwnd != 0 {
		procShowWindow.Call(a.toastHwnd, SW_HIDE)
	}
	rt.phase = toastPhaseIdle
	rt.phaseStart = time.Time{}
	rt.alpha = 0
}

func (a *App) handleToastDPI(dpi int) {
	if dpi < 96 {
		return
	}
	rt := &a.toast
	if rt.phase == toastPhaseIdle {
		a.toastSetDPI(dpi)
		return
	}
	if dpi == rt.dpi {
		return
	}
	a.toastSetDPI(dpi)
	lay := toastLayoutFor(dpi)
	work := workAreaForAnchor(rt.req.anchor)
	ballRect, avoidBall := a.floatingBallVisibleRect()
	x, y := toastPositionAvoidingBall(work, lay, toastMarginLogical, ballRect, avoidBall)
	rt.lay = lay
	rt.x, rt.y, rt.w, rt.h = x, y, lay.winW, lay.winH
	if !a.renderToastPixels() {
		return
	}
	slide := int32(0)
	if rt.phase == toastPhaseIn {
		p := clamp01(time.Since(rt.phaseStart).Seconds() / (float64(toastEnterMs) / 1000.0))
		slide = int32(math.Round((1 - smoothstep(0, 1, p)) * float64(toastSlideLogical) * lay.unit))
	}
	a.applyToastLayered(slide, rt.alpha)
	procSetWindowPos.Call(a.toastHwnd, HWND_TOPMOST, 0, 0, 0, 0, SWP_NOMOVE|SWP_NOSIZE|SWP_NOACTIVATE)
}

// repositionToastForFloatingBallUI 在悬浮球显隐或拖动结束时重新避让正在显示的 Toast。
// 仅 UI 线程调用；Toast 未显示时直接返回。
func (a *App) repositionToastForFloatingBallUI() {
	rt := &a.toast
	if rt.phase == toastPhaseIdle || a.toastHwnd == 0 {
		return
	}
	work := workAreaForAnchor(rt.req.anchor)
	ballRect, avoidBall := a.floatingBallVisibleRect()
	x, y := toastPositionAvoidingBall(work, rt.lay, toastMarginLogical, ballRect, avoidBall)
	if x == rt.x && y == rt.y {
		return
	}
	rt.x, rt.y = x, y
	slide := int32(0)
	if rt.phase == toastPhaseIn {
		p := clamp01(time.Since(rt.phaseStart).Seconds() / (float64(toastEnterMs) / 1000.0))
		slide = int32(math.Round((1 - smoothstep(0, 1, p)) * float64(toastSlideLogical) * rt.lay.unit))
	}
	a.applyToastLayered(slide, rt.alpha)
	procSetWindowPos.Call(a.toastHwnd, HWND_TOPMOST, 0, 0, 0, 0, SWP_NOMOVE|SWP_NOSIZE|SWP_NOACTIVATE)
}

func (a *App) toastWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case WM_NCHITTEST:
		return ^uintptr(0) // HTTRANSPARENT
	case WM_MOUSEACTIVATE:
		return MA_NOACTIVATE
	case WM_ERASEBKGND:
		return 1
	case WM_PAINT:
		var ps PAINTSTRUCT
		procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case WM_TIMER:
		switch wParam {
		case uintptr(timerIDToastHold):
			a.onToastHoldTimer()
		case uintptr(timerIDToastAnim):
			a.tickToast(time.Now())
		}
		return 0
	case WM_DPICHANGED:
		a.handleToastDPI(int(wParam & 0xffff))
		return 0
	case WM_DESTROY:
		a.stopToastTimers()
		a.toastMu.Lock()
		a.toastReady = false
		a.toastMu.Unlock()
		a.releaseToastSurface()
		rt := &a.toast
		if rt.font != 0 {
			procDeleteObject.Call(rt.font)
			rt.font = 0
		}
		a.clearToastMask()
		rt.phase = toastPhaseIdle
		rt.phaseStart = time.Time{}
		rt.alpha = 0
		rt.req = toastRequest{}
		a.toastHwnd = 0
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}
