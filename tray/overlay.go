package tray

import (
	"fmt"
	"log"
	"math"
	"time"
	"unsafe"
)

// 悬浮窗运行时：窗口创建/定位、状态更新、30fps 动画定时器与消息处理。
// 像素合成与文字渲染位于 overlay_render.go。

func (a *App) ensureOverlayWindow() {
	if a.overHwnd != 0 {
		return
	}
	a.recreateFonts()
	lay := a.overlayLayout()
	exStyle := uintptr(WS_EX_TOOLWINDOW | WS_EX_TOPMOST | WS_EX_NOACTIVATE | WS_EX_LAYERED | WS_EX_TRANSPARENT)
	cls := utf16Ptr("DoubaoIMEOverlay")
	hwnd, _, _ := procCreateWindowExW.Call(
		exStyle,
		uintptr(unsafe.Pointer(cls)),
		0,
		uintptr(WS_POPUP),
		0, 0, uintptr(lay.winW), uintptr(lay.winH),
		0, 0, a.instance, 0)
	if hwnd == 0 {
		log.Printf("[OVERLAY] CreateWindowEx failed")
		return
	}
	a.overHwnd = hwnd
	a.overAnchor = ^uintptr(0)
	a.overW = -1
	a.overH = -1
	// 说明：Win10/11 的 SetWindowCompositionAttribute(ACCENT_ENABLE_ACRYLICBLURBEHIND)
	// 与 UpdateLayeredWindow 逐像素透明叠加时会把整个窗口矩形染成不透明底板
	// （破坏圆角与阴影），实测不可用；因此统一使用 overlay_render.go 中
	// 32bpp 预乘 alpha 的软件磨砂玻璃渲染兜底，旧系统亦可正常显示。
}

func (a *App) positionOverlay(anchor uintptr) {
	if a.overHwnd == 0 {
		return
	}
	lay := a.overlayLayout()
	winW := lay.winW
	winH := lay.winH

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

	bottomMargin := a.scale(52)
	x := work.Left + (work.Right-work.Left-winW)/2
	visualBottom := work.Bottom - bottomMargin
	y := visualBottom - (winH - lay.shadowPad)
	minY := work.Top + a.scale(8)
	if y < minY {
		y = minY
	}
	if a.overW == winW && a.overH == winH && a.overX == x && a.overY == y && a.overAnchor == anchor {
		return
	}
	procSetWindowPos.Call(a.overHwnd, HWND_TOPMOST, uintptr(x), uintptr(y), uintptr(winW), uintptr(winH), SWP_NOACTIVATE)
	a.overAnchor = anchor
	a.overX, a.overY, a.overW, a.overH = x, y, winW, winH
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
		a.resetOverlayRuntime()
		return
	}

	wasVisible := a.overVisible
	a.positionOverlay(st.Anchor)
	procShowWindow.Call(a.overHwnd, SW_SHOW)
	procSetWindowPos.Call(a.overHwnd, HWND_TOPMOST, 0, 0, 0, 0, SWP_NOMOVE|SWP_NOSIZE|SWP_NOACTIVATE)
	a.overVisible = true

	prevLevel := a.overLevel
	if !wasVisible {
		prevLevel = OverlayLevel(-1)
		a.recTiming = false
		a.recStart = time.Time{}
		a.recEnd = time.Time{}
		a.lastDurationSec = -1
		a.resetWaveform()
	}
	if st.Level != prevLevel {
		now := time.Now()
		switch st.Level {
		case OverlayRecording:
			a.recTiming = true
			a.recStart = now
			a.recEnd = time.Time{}
			a.lastDurationSec = -1
			a.resetWaveform()
		case OverlayWorking:
			if prevLevel == OverlayRecording && a.recTiming {
				a.recEnd = now
			} else {
				a.recTiming = false
				a.recStart = time.Time{}
				a.recEnd = time.Time{}
			}
		default:
			a.recTiming = false
			a.recStart = time.Time{}
			a.recEnd = time.Time{}
			a.lastDurationSec = -1
		}
		a.overLevel = st.Level
	}

	a.updateOverlayContent(st, !wasVisible)
	a.renderOverlay()
}

func (a *App) updateOverlayContent(st OverlayState, reset bool) {
	lay := a.overlayLayout()
	body := normalizeOverlayText(st.Text)
	targetH := lay.compactH
	maxScroll := 0.0
	var contentH int32
	if body != "" {
		a.ensureMainMask(body, lay)
		if a.mainMask != nil {
			contentH = int32(a.mainMask.h)
			targetH = float64(contentH) + float64(2*lay.padV)
			if targetH < lay.compactH {
				targetH = lay.compactH
			}
			if targetH > lay.maxCardH {
				targetH = lay.maxCardH
			}
			maxView := lay.maxCardH - float64(2*lay.padV)
			if float64(contentH) > maxView {
				maxScroll = float64(contentH) - maxView
			}
		}
	}
	a.scrollContentH = contentH
	a.cardHTarget = targetH
	if reset || a.cardHCur <= 0 {
		a.cardHCur = targetH
		a.scrollCur = maxScroll
		a.scrollTarget = maxScroll
	} else {
		if a.scrollCur > maxScroll {
			a.scrollCur = maxScroll
		}
		a.scrollTarget = maxScroll
	}

	needAnim := false
	if a.overVisible {
		if a.overLevel == OverlayRecording {
			needAnim = true
		}
		if math.Abs(a.cardHTarget-a.cardHCur) > 0.01 || math.Abs(a.scrollTarget-a.scrollCur) > 0.01 {
			needAnim = true
		}
	}
	if needAnim {
		a.ensureAnimTimer()
	} else {
		a.stopAnimTimer()
	}
}

func (a *App) resetOverlayRuntime() {
	a.stopAnimTimer()
	a.overVisible = false
	a.overLevel = OverlayPreparing
	a.recTiming = false
	a.recStart = time.Time{}
	a.recEnd = time.Time{}
	a.lastDurationSec = -1
	a.scrollCur = 0
	a.scrollTarget = 0
	a.scrollContentH = 0
	a.scrollMetricsValid = false
	a.cardHCur = 0
	a.cardHTarget = 0
	a.levelSmooth = 0
	a.animPhase = 0
	for i := range a.barLevels {
		a.barLevels[i] = 0
	}
	a.clearOverlayCaches()
}

func (a *App) resetWaveform() {
	a.animPhase = 0
	a.levelSmooth = 0
	base := [5]float64{0.18, 0.24, 0.30, 0.24, 0.18}
	for i := range a.barLevels {
		a.barLevels[i] = base[i]
	}
}

func (a *App) ensureAnimTimer() {
	if a.overHwnd == 0 || a.animTimerOn {
		return
	}
	id, _, _ := procSetTimer.Call(a.overHwnd, timerIDAnim, animTimerMs, 0)
	if id != 0 {
		a.animTimerOn = true
		a.lastAnimTick = time.Now()
	}
}

func (a *App) stopAnimTimer() {
	if a.animTimerOn && a.overHwnd != 0 {
		procKillTimer.Call(a.overHwnd, timerIDAnim)
	}
	a.animTimerOn = false
	a.lastAnimTick = time.Time{}
}

func (a *App) tickAnim() {
	if !a.overVisible {
		a.stopAnimTimer()
		return
	}
	now := time.Now()
	dt := now.Sub(a.lastAnimTick).Seconds()
	if a.lastAnimTick.IsZero() || dt <= 0 || dt > 0.25 {
		dt = float64(animTimerMs) / 1000.0
	} else if dt < 0.005 {
		dt = 0.005
	}
	a.lastAnimTick = now
	a.animPhase += dt

	if a.overLevel == OverlayRecording {
		target := a.currentAudioLevel()
		tau := 0.16
		if target > a.levelSmooth {
			tau = 0.035
		}
		k := 1 - math.Exp(-dt/tau)
		a.levelSmooth += (target - a.levelSmooth) * k
		barWeights := [5]float64{0.45, 0.78, 1.0, 0.72, 0.50}
		kb := 1 - math.Exp(-dt/0.055)
		for i := 0; i < 5; i++ {
			osc := 0.70 + 0.30*math.Sin(a.animPhase*6.2+float64(i)*1.37)
			breath := 0.10 + 0.055*math.Sin(a.animPhase*2.1+float64(i)*0.72)
			h := breath + a.levelSmooth*barWeights[i]*0.95*osc
			h = clamp01(h)
			if h < 0.07 {
				h = 0.07
			}
			a.barLevels[i] += (h - a.barLevels[i]) * kb
		}
	}

	if a.cardHCur != a.cardHTarget {
		k := 1 - math.Exp(-dt/0.060)
		a.cardHCur += (a.cardHTarget - a.cardHCur) * k
		if math.Abs(a.cardHTarget-a.cardHCur) < 0.4 {
			a.cardHCur = a.cardHTarget
		}
	}
	if a.scrollCur != a.scrollTarget {
		k := 1 - math.Exp(-dt/0.085)
		a.scrollCur += (a.scrollTarget - a.scrollCur) * k
		if math.Abs(a.scrollTarget-a.scrollCur) < 0.35 {
			a.scrollCur = a.scrollTarget
		}
	}

	a.renderOverlay()

	need := a.overLevel == OverlayRecording ||
		math.Abs(a.cardHTarget-a.cardHCur) > 0.01 ||
		math.Abs(a.scrollTarget-a.scrollCur) > 0.01
	if !need {
		a.stopAnimTimer()
	}
}

func formatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	total := int64(d / time.Second)
	return fmt.Sprintf("%02d:%02d", total/60, total%60)
}

func (a *App) durationSeconds(level OverlayLevel) (int, bool) {
	if !a.recTiming {
		return 0, false
	}
	if level == OverlayRecording {
		sec := int(time.Since(a.recStart) / time.Second)
		if sec < 0 {
			sec = 0
		}
		return sec, true
	}
	if level == OverlayWorking {
		end := a.recEnd
		if end.IsZero() {
			end = time.Now()
		}
		sec := int(end.Sub(a.recStart) / time.Second)
		if sec < 0 {
			sec = 0
		}
		return sec, true
	}
	return 0, false
}

func (a *App) overlayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case WM_PAINT:
		var ps PAINTSTRUCT
		procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case WM_ERASEBKGND:
		return 1
	case WM_NCHITTEST:
		return ^uintptr(0) // HTTRANSPARENT
	case WM_TIMER:
		if wParam == uintptr(timerIDAnim) {
			a.tickAnim()
		}
		return 0
	case WM_DPICHANGED:
		dpi := int(wParam & 0xffff)
		if dpi >= 96 {
			a.dpi = dpi
			a.recreateFonts()
			a.releaseLayerSurface()
			a.overAnchor = ^uintptr(0)
			a.overW = -1
			a.overH = -1
			lay := a.overlayLayout()
			procSetWindowPos.Call(hwnd, 0, 0, 0, uintptr(lay.winW), uintptr(lay.winH), SWP_NOMOVE|SWP_NOZORDER|SWP_NOACTIVATE)
			if a.overVisible {
				a.mu.Lock()
				st := a.overlay
				a.mu.Unlock()
				if st.Visible {
					a.positionOverlay(st.Anchor)
					if a.overLevel == OverlayRecording {
						a.resetWaveform()
					}
					a.updateOverlayContent(st, true)
					a.renderOverlay()
				}
			}
		}
		return 0
	case WM_DESTROY:
		a.stopAnimTimer()
		a.overVisible = false
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func (a *App) cleanupUI() {
	a.stopAnimTimer()
	a.overVisible = false
	if a.overHwnd != 0 {
		procDestroyWindow.Call(a.overHwnd)
		a.overHwnd = 0
	}
	a.releaseLayerSurface()
	a.deleteFonts()
	if a.measureDC != 0 {
		procDeleteDC.Call(a.measureDC)
		a.measureDC = 0
	}
	a.clearOverlayCaches()
}
