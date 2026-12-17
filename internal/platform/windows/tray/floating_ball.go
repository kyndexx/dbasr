//go:build windows

package tray

import (
	"log"
	"math"
	"syscall"
	"time"
	"unsafe"

	"online_asr_go/internal/core/config"
	"online_asr_go/internal/platform/windows/store"
)

// 常驻悬浮球：独立 top-level 分层窗口（常驻置顶、不抢焦点、可拖动、圆形命中）。
// 与主悬浮窗/完成按钮/Toast 各自拥有独立分层表面与 DPI，状态仅在 UI 线程同步。

const (
	floatingBallWindowClass = "DoubaoIMEFloatingBall"
	timerIDBallAnim         = 5
	floatingBallAnimMs      = 33
)

var (
	saveFloatingBallConfigFn = store.SaveFloatingBallConfig
	loadFloatingBallConfigFn = store.LoadFloatingBallConfig

	floatingBallShcore               = syscall.NewLazyDLL("shcore.dll")
	procFloatingBallGetDpiForMonitor = floatingBallShcore.NewProc("GetDpiForMonitor")
)

type floatingBallSnapshot struct {
	Recording       bool
	Finishable      bool
	OverlayVisible  bool
	OverlaySubtitle bool
	OverlayLevel    OverlayLevel
	SubtitleActive  bool
}

type floatingBallAction int

const (
	floatingBallActionNone floatingBallAction = iota
	floatingBallActionStart
	floatingBallActionStop
)

func floatingBallSubtitleBlocked(s floatingBallSnapshot) bool {
	return s.SubtitleActive || (s.OverlaySubtitle && s.OverlayVisible)
}

// floatingBallClickAction 定义球点击语义：
// 空闲 -> 开始听写；录音且可完成 -> 停止；准备/识别中/字幕占用 -> 忽略。
func floatingBallClickAction(s floatingBallSnapshot) floatingBallAction {
	if s.Recording {
		if s.Finishable && !s.OverlaySubtitle {
			return floatingBallActionStop
		}
		return floatingBallActionNone
	}
	if floatingBallSubtitleBlocked(s) {
		return floatingBallActionNone
	}
	if s.OverlayVisible && !s.OverlaySubtitle {
		switch s.OverlayLevel {
		case OverlayPreparing, OverlayRecording, OverlayWorking:
			return floatingBallActionNone
		}
	}
	return floatingBallActionStart
}

func floatingBallStateFor(s floatingBallSnapshot) floatingBallVisualState {
	if floatingBallSubtitleBlocked(s) {
		return floatingBallVisualBlocked
	}
	if s.Recording {
		if s.OverlayVisible && !s.OverlaySubtitle {
			switch s.OverlayLevel {
			case OverlayPreparing:
				return floatingBallVisualPreparing
			case OverlayRecording:
				return floatingBallVisualRecording
			case OverlayWorking:
				return floatingBallVisualFinishing
			}
		}
		if s.Finishable {
			return floatingBallVisualRecording
		}
		return floatingBallVisualPreparing
	}
	if s.OverlayVisible && !s.OverlaySubtitle {
		switch s.OverlayLevel {
		case OverlayPreparing, OverlayRecording, OverlayWorking:
			return floatingBallVisualFinishing
		}
	}
	return floatingBallVisualIdle
}

func floatingBallNeedsAnim(state floatingBallVisualState) bool {
	switch state {
	case floatingBallVisualPreparing, floatingBallVisualRecording, floatingBallVisualFinishing:
		return true
	}
	return false
}

type floatingBallRuntime struct {
	dpi         int
	x, y, w, h  int32
	shown       bool
	visualState floatingBallVisualState

	hovered   bool
	pressed   bool
	tracking  bool
	capturing bool
	dragging  bool

	dragStartCursor POINT
	dragStartX      int32
	dragStartY      int32

	phase        float64
	levelSmooth  float64
	animTimerOn  bool
	lastAnimTick time.Time
	warned       bool

	dc     uintptr
	bmp    uintptr
	oldBmp uintptr
	bits   unsafe.Pointer
	dcW    int32
	dcH    int32
	pix    []byte
}

// —— 配置 ——

func (a *App) floatingBallConfig() config.FloatingBallConfig {
	a.mu.Lock()
	cfg := a.ballCfg
	a.mu.Unlock()
	return cfg
}

func (a *App) floatingBallConfigAndSnapshot() (config.FloatingBallConfig, floatingBallSnapshot) {
	a.mu.Lock()
	cfg := a.ballCfg
	snap := floatingBallSnapshot{
		Recording:       a.recording,
		Finishable:      a.overlay.Finishable,
		OverlayVisible:  a.overlay.Visible,
		OverlaySubtitle: a.overlay.Subtitle,
		OverlayLevel:    a.overlay.Level,
		SubtitleActive:  a.subtitleActive,
	}
	a.mu.Unlock()
	return cfg, snap
}

func (a *App) floatingBallSnapshot() floatingBallSnapshot {
	_, snap := a.floatingBallConfigAndSnapshot()
	return snap
}

func (a *App) loadFloatingBallConfig() {
	cfg, err := loadFloatingBallConfigFn()
	if err != nil {
		log.Printf("[CONFIG] load floating ball config failed: %v (using defaults)", err)
		cfg = config.DefaultFloatingBallConfig()
	}
	a.mu.Lock()
	a.ballCfg = cfg
	a.mu.Unlock()
	log.Printf("[CONFIG] FloatingBall: enabled=%v customPos=%v pos=(%d,%d)",
		cfg.Enabled, cfg.HasCustomPos, cfg.PosX, cfg.PosY)
}

// applyFloatingBallConfigUI 在 UI 线程应用配置并即时显示/隐藏悬浮球。
func (a *App) applyFloatingBallConfigUI(cfg config.FloatingBallConfig) {
	a.mu.Lock()
	a.ballCfg = cfg
	a.mu.Unlock()
	if a.ballHwnd != 0 {
		a.syncFloatingBallUI()
	}
}

func (a *App) setFloatingBallConfig(cfg config.FloatingBallConfig) error {
	if err := saveFloatingBallConfigFn(cfg); err != nil {
		return err
	}
	a.applyFloatingBallConfigUI(cfg)
	return nil
}

// SetFloatingBallEnabled 持久化开关并立即显示/隐藏悬浮球（保留当前位置配置）。
func (a *App) SetFloatingBallEnabled(enabled bool) error {
	a.mu.Lock()
	cfg := a.ballCfg
	a.mu.Unlock()
	cfg.Enabled = enabled
	return a.setFloatingBallConfig(cfg)
}

func (a *App) saveFloatingBallPosition(x, y int32) {
	a.mu.Lock()
	cfg := a.ballCfg
	cfg.PosX = int(x)
	cfg.PosY = int(y)
	cfg.HasCustomPos = true
	a.ballCfg = cfg
	a.mu.Unlock()
	if err := saveFloatingBallConfigFn(cfg); err != nil {
		log.Printf("[BALL] save position failed: %v", err)
	}
}

// —— UI 线程同步 ——

func (a *App) postFloatingBallSync() {
	if a.hwnd != 0 {
		procPostMessageW.Call(a.hwnd, WM_BALL_UPDATE, 0, 0)
	}
}

// —— 显示器工作区/DPI 辅助 ——

func floatingBallMonitorInfo(mon uintptr, fallbackDPI int) (RECT, int) {
	var work RECT
	dpi := normalizeFloatingBallDPI(fallbackDPI)
	if mon != 0 {
		var mi MONITORINFO
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		if ok, _, _ := procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
			work = mi.RcWork
		}
		if procFloatingBallGetDpiForMonitor.Find() == nil {
			var dx, dy uint32
			r, _, _ := procFloatingBallGetDpiForMonitor.Call(
				mon, 0,
				uintptr(unsafe.Pointer(&dx)),
				uintptr(unsafe.Pointer(&dy)),
			)
			if int32(r) == 0 && dx >= 96 {
				dpi = normalizeFloatingBallDPI(int(dx))
			}
		}
	}
	if work.Right <= work.Left || work.Bottom <= work.Top {
		work = workAreaForAnchor(0)
	}
	return work, dpi
}

func floatingBallPrimaryMonitor(fallbackDPI int) (RECT, int) {
	mon, _, _ := procMonitorFromWindow.Call(0, MONITOR_DEFAULTTOPRIMARY)
	return floatingBallMonitorInfo(mon, fallbackDPI)
}

func floatingBallMonitorAtPoint(cx, cy int32, fallbackDPI int) (RECT, int) {
	packed := uintptr(uint32(cx)) | uintptr(uint32(cy))<<32
	mon, _, _ := procMonitorFromPoint.Call(packed, MONITOR_DEFAULTTONEAREST)
	return floatingBallMonitorInfo(mon, fallbackDPI)
}

func (a *App) floatingBallFallbackDPI() int {
	if a.dpi >= 96 {
		return a.dpi
	}
	if dpi := systemDPI(); dpi >= 96 {
		return dpi
	}
	return 96
}

// initialFloatingBallGeometry 返回首次显示/重新启用时的位置与布局：
// 无自定义位置时停靠主屏工作区右下（任务栏上方）16 逻辑像素；自定义位置夹紧到最近显示器工作区。
func (a *App) initialFloatingBallGeometry(cfg config.FloatingBallConfig) (int32, int32, floatingBallLayout) {
	fallback := a.floatingBallFallbackDPI()
	if cfg.HasCustomPos {
		work, dpi := floatingBallMonitorAtPoint(int32(cfg.PosX), int32(cfg.PosY), fallback)
		lay := floatingBallLayoutFor(dpi)
		x, y := clampPosInWork(work, int32(cfg.PosX), int32(cfg.PosY), lay.size, lay.size)
		return x, y, lay
	}
	work, dpi := floatingBallPrimaryMonitor(fallback)
	lay := floatingBallLayoutFor(dpi)
	x, y := floatingBallDefaultPosition(work, lay, floatingBallMarginLogical)
	return x, y, lay
}

// —— 窗口与表面 ——

func (a *App) ensureFloatingBallWindow() {
	if a.ballHwnd != 0 {
		return
	}
	dpi := a.floatingBallFallbackDPI()
	lay := floatingBallLayoutFor(dpi)
	ex := uintptr(WS_EX_TOOLWINDOW | WS_EX_TOPMOST | WS_EX_NOACTIVATE | WS_EX_LAYERED)
	cls := utf16Ptr(floatingBallWindowClass)
	title := utf16Ptr("豆包语音输入悬浮球")
	hwnd, _, _ := procCreateWindowExW.Call(
		ex,
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(title)),
		uintptr(WS_POPUP),
		0, 0, uintptr(lay.size), uintptr(lay.size),
		0, 0, a.instance, 0,
	)
	if hwnd == 0 {
		log.Printf("[BALL] CreateWindowEx failed")
		return
	}
	a.ballHwnd = hwnd
	rt := &a.ball
	rt.dpi = lay.dpi
	rt.w = lay.size
	rt.h = lay.size
}

func (a *App) cleanupFloatingBallUI() {
	a.stopFloatingBallAnimTimer()
	rt := &a.ball
	if rt.capturing {
		rt.capturing = false
		procReleaseCapture.Call()
	}
	rt.capturing = false
	rt.pressed = false
	rt.dragging = false
	rt.hovered = false
	rt.tracking = false
	rt.shown = false
	if a.ballHwnd != 0 {
		procShowWindow.Call(a.ballHwnd, SW_HIDE)
	}
	a.releaseFloatingBallSurface()
	if a.ballHwnd != 0 {
		hwnd := a.ballHwnd
		a.ballHwnd = 0
		procDestroyWindow.Call(hwnd)
	}
	a.ball = floatingBallRuntime{}
}

func (a *App) hideFloatingBallUI() {
	a.stopFloatingBallAnimTimer()
	rt := &a.ball
	if rt.capturing {
		rt.capturing = false
		rt.pressed = false
		rt.dragging = false
		procReleaseCapture.Call()
	}
	rt.capturing = false
	rt.pressed = false
	rt.dragging = false
	rt.hovered = false
	rt.tracking = false
	if a.ballHwnd != 0 && rt.shown {
		procShowWindow.Call(a.ballHwnd, SW_HIDE)
	}
	rt.shown = false
}

func (a *App) releaseFloatingBallSurface() {
	rt := &a.ball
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

func (a *App) ensureFloatingBallSurface(w, h int32) bool {
	if w <= 0 || h <= 0 {
		return false
	}
	rt := &a.ball
	if rt.dc != 0 && rt.bmp != 0 && rt.bits != nil && rt.dcW == w && rt.dcH == h {
		return true
	}
	a.releaseFloatingBallSurface()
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

func (a *App) renderFloatingBall() {
	if a.ballHwnd == 0 {
		return
	}
	rt := &a.ball
	lay := floatingBallLayoutFor(rt.dpi)
	w, h := lay.size, lay.size
	rt.w, rt.h = w, h
	if !a.ensureFloatingBallSurface(w, h) {
		return
	}
	need := int(w) * int(h) * 4
	if len(rt.pix) != need {
		rt.pix = make([]byte, need)
	}
	if err := compositeFloatingBall(rt.pix, lay, rt.visualState, rt.hovered, rt.pressed, rt.dragging, rt.levelSmooth, rt.phase); err != nil {
		log.Printf("[BALL] composite failed: %v", err)
		return
	}
	dst := unsafe.Slice((*byte)(rt.bits), need)
	copy(dst, rt.pix)

	hdcScreen, _, _ := procGetDC.Call(0)
	if hdcScreen == 0 {
		return
	}
	defer procReleaseDC.Call(0, hdcScreen)
	size := SIZE{Cx: w, Cy: h}
	srcPt := POINT{X: 0, Y: 0}
	dstPt := POINT{X: rt.x, Y: rt.y}
	blend := BLENDFUNCTION{
		BlendOp:             AC_SRC_OVER,
		BlendFlags:          0,
		SourceConstantAlpha: 255,
		AlphaFormat:         AC_SRC_ALPHA,
	}
	r, _, callErr := procUpdateLayeredWindow.Call(
		a.ballHwnd,
		hdcScreen,
		uintptr(unsafe.Pointer(&dstPt)),
		uintptr(unsafe.Pointer(&size)),
		rt.dc,
		uintptr(unsafe.Pointer(&srcPt)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ULW_ALPHA,
	)
	if r == 0 && !rt.warned {
		rt.warned = true
		log.Printf("[BALL] UpdateLayeredWindow failed: %v", callErr)
	}
}

func (a *App) floatingBallVisibleRect() (RECT, bool) {
	rt := &a.ball
	if a.ballHwnd == 0 || !rt.shown {
		return RECT{}, false
	}
	return RECT{Left: rt.x, Top: rt.y, Right: rt.x + rt.w, Bottom: rt.y + rt.h}, true
}

// syncFloatingBallUI 根据配置与听写/字幕状态同步悬浮球的显隐、位置、视觉状态与动画定时器。
func (a *App) syncFloatingBallUI() {
	if a.ballHwnd == 0 {
		return
	}
	cfg, snap := a.floatingBallConfigAndSnapshot()
	rt := &a.ball
	if !cfg.Enabled {
		wasShown := rt.shown
		if rt.shown || rt.animTimerOn {
			a.hideFloatingBallUI()
		}
		rt.visualState = floatingBallVisualIdle
		if wasShown {
			a.repositionToastForFloatingBallUI()
		}
		return
	}
	state := floatingBallStateFor(snap)
	if !rt.shown {
		x, y, lay := a.initialFloatingBallGeometry(cfg)
		rt.dpi = lay.dpi
		rt.x, rt.y = x, y
		rt.w, rt.h = lay.size, lay.size
		rt.visualState = state
		rt.hovered = false
		rt.pressed = false
		rt.tracking = false
		rt.capturing = false
		rt.dragging = false
		rt.phase = 0
		rt.levelSmooth = 0
		a.releaseFloatingBallSurface()
		a.renderFloatingBall()
		procShowWindow.Call(a.ballHwnd, SW_SHOWNOACTIVATE)
		procSetWindowPos.Call(
			a.ballHwnd, HWND_TOPMOST,
			uintptr(rt.x), uintptr(rt.y), uintptr(rt.w), uintptr(rt.h),
			SWP_NOACTIVATE,
		)
		rt.shown = true
		if floatingBallNeedsAnim(state) {
			a.ensureFloatingBallAnimTimer()
		} else {
			a.stopFloatingBallAnimTimer()
		}
		a.repositionToastForFloatingBallUI()
		return
	}
	if rt.visualState != state {
		rt.visualState = state
		if state != floatingBallVisualRecording {
			rt.levelSmooth = 0
		}
		a.renderFloatingBall()
	}
	if floatingBallNeedsAnim(state) {
		a.ensureFloatingBallAnimTimer()
	} else {
		a.stopFloatingBallAnimTimer()
	}
}

// —— 动画与交互 ——

func (a *App) ensureFloatingBallAnimTimer() {
	rt := &a.ball
	if a.ballHwnd == 0 || rt.animTimerOn {
		return
	}
	if id, _, _ := procSetTimer.Call(a.ballHwnd, timerIDBallAnim, floatingBallAnimMs, 0); id != 0 {
		rt.animTimerOn = true
		rt.lastAnimTick = time.Now()
	}
}

func (a *App) stopFloatingBallAnimTimer() {
	rt := &a.ball
	if rt.animTimerOn && a.ballHwnd != 0 {
		procKillTimer.Call(a.ballHwnd, timerIDBallAnim)
	}
	rt.animTimerOn = false
	rt.lastAnimTick = time.Time{}
}

func (a *App) tickFloatingBall(now time.Time) {
	rt := &a.ball
	if a.ballHwnd == 0 || !rt.shown || !floatingBallNeedsAnim(rt.visualState) {
		a.stopFloatingBallAnimTimer()
		return
	}
	dt := now.Sub(rt.lastAnimTick).Seconds()
	if rt.lastAnimTick.IsZero() || dt <= 0 || dt > 0.25 {
		dt = float64(floatingBallAnimMs) / 1000.0
	}
	rt.lastAnimTick = now
	rt.phase += dt
	if rt.visualState == floatingBallVisualRecording {
		target := a.currentAudioLevel()
		tau := 0.16
		if target > rt.levelSmooth {
			tau = 0.04
		}
		k := 1 - math.Exp(-dt/tau)
		rt.levelSmooth += (target - rt.levelSmooth) * k
	} else {
		k := 1 - math.Exp(-dt/0.10)
		rt.levelSmooth += (0 - rt.levelSmooth) * k
	}
	a.renderFloatingBall()
}

func (a *App) handleFloatingBallClick() {
	snap := a.floatingBallSnapshot()
	switch floatingBallClickAction(snap) {
	case floatingBallActionStart:
		a.startDictationUI(true)
	case floatingBallActionStop:
		a.finishFromButton()
	}
}

func floatingBallClientPoint(lParam uintptr) (int32, int32) {
	x := int32(int16(uint16(lParam & 0xffff)))
	y := int32(int16(uint16((lParam >> 16) & 0xffff)))
	return x, y
}

func (a *App) setFloatingBallCursor(id uintptr) {
	cur, _, _ := procLoadCursorW.Call(0, id)
	if cur != 0 {
		procSetCursor.Call(cur)
	}
}

// finishFloatingBallDrag 在拖动结束时按当前显示器 DPI 重新定尺寸、夹紧工作区并保存位置。
func (a *App) finishFloatingBallDrag() {
	rt := &a.ball
	if a.ballHwnd == 0 {
		rt.dragging = false
		rt.pressed = false
		rt.capturing = false
		return
	}
	cx := rt.x + rt.w/2
	cy := rt.y + rt.h/2
	work, dpi := floatingBallMonitorAtPoint(cx, cy, rt.dpi)
	lay := floatingBallLayoutFor(dpi)
	nx, ny := rt.x, rt.y
	if lay.size != rt.w || lay.size != rt.h {
		nx = cx - lay.size/2
		ny = cy - lay.size/2
	}
	nx, ny = clampPosInWork(work, nx, ny, lay.size, lay.size)
	rt.dpi = lay.dpi
	rt.w, rt.h = lay.size, lay.size
	rt.x, rt.y = nx, ny
	var pt POINT
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	rt.hovered = floatingBallHitTest(pt.X-rt.x, pt.Y-rt.y, lay)
	a.renderFloatingBall()
	procSetWindowPos.Call(
		a.ballHwnd, HWND_TOPMOST,
		uintptr(nx), uintptr(ny), uintptr(lay.size), uintptr(lay.size),
		SWP_NOACTIVATE,
	)
	if nx != rt.dragStartX || ny != rt.dragStartY {
		a.saveFloatingBallPosition(nx, ny)
	}
	a.repositionToastForFloatingBallUI()
	a.setFloatingBallCursor(IDC_HAND)
}

func (a *App) handleFloatingBallDPI(dpi int) {
	if a.ballHwnd == 0 {
		return
	}
	newLay := floatingBallLayoutFor(dpi)
	rt := &a.ball
	if rt.dpi == newLay.dpi && rt.w == newLay.size && rt.h == newLay.size {
		return
	}
	if !rt.shown {
		rt.dpi = newLay.dpi
		rt.w, rt.h = newLay.size, newLay.size
		a.releaseFloatingBallSurface()
		return
	}
	cx := rt.x + rt.w/2
	cy := rt.y + rt.h/2
	nx := cx - newLay.size/2
	ny := cy - newLay.size/2
	if rt.dragging {
		nx, ny = rt.x, rt.y
		var pt POINT
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		rt.dragStartX = nx - (pt.X - rt.dragStartCursor.X)
		rt.dragStartY = ny - (pt.Y - rt.dragStartCursor.Y)
	} else {
		work, _ := floatingBallMonitorAtPoint(cx, cy, newLay.dpi)
		nx, ny = clampPosInWork(work, nx, ny, newLay.size, newLay.size)
	}
	rt.dpi = newLay.dpi
	rt.w, rt.h = newLay.size, newLay.size
	rt.x, rt.y = nx, ny
	a.releaseFloatingBallSurface()
	a.renderFloatingBall()
	procSetWindowPos.Call(
		a.ballHwnd, HWND_TOPMOST,
		uintptr(nx), uintptr(ny), uintptr(newLay.size), uintptr(newLay.size),
		SWP_NOACTIVATE,
	)
}

func (a *App) handleFloatingBallDisplayChange() {
	if a.ballHwnd == 0 || !a.ball.shown {
		return
	}
	rt := &a.ball
	cx := rt.x + rt.w/2
	cy := rt.y + rt.h/2
	work, dpi := floatingBallMonitorAtPoint(cx, cy, rt.dpi)
	lay := floatingBallLayoutFor(dpi)
	nx := cx - lay.size/2
	ny := cy - lay.size/2
	nx, ny = clampPosInWork(work, nx, ny, lay.size, lay.size)
	sizeChanged := lay.size != rt.w || lay.size != rt.h
	rt.dpi = lay.dpi
	rt.w, rt.h = lay.size, lay.size
	rt.x, rt.y = nx, ny
	if sizeChanged {
		a.releaseFloatingBallSurface()
	}
	a.renderFloatingBall()
	procSetWindowPos.Call(
		a.ballHwnd, HWND_TOPMOST,
		uintptr(nx), uintptr(ny), uintptr(lay.size), uintptr(lay.size),
		SWP_NOACTIVATE,
	)
	a.repositionToastForFloatingBallUI()
}

func (a *App) floatingBallWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	rt := &a.ball
	lay := floatingBallLayoutFor(rt.dpi)
	switch msg {
	case WM_MOUSEACTIVATE:
		return MA_NOACTIVATE
	case WM_SETCURSOR:
		if uint32(lParam&0xffff) == HTCLIENT {
			id := uintptr(IDC_HAND)
			if rt.dragging {
				id = IDC_SIZEALL
			}
			a.setFloatingBallCursor(id)
			return 1
		}
	case WM_MOUSEMOVE:
		x, y := floatingBallClientPoint(lParam)
		if rt.capturing {
			var pt POINT
			procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			if !rt.dragging {
				threshold := floatingBallDragThreshold(lay)
				if floatingBallMovementExceeded(pt.X-rt.dragStartCursor.X, pt.Y-rt.dragStartCursor.Y, threshold) {
					rt.dragging = true
					rt.pressed = false
					rt.hovered = false
					a.setFloatingBallCursor(IDC_SIZEALL)
					if rt.shown {
						a.renderFloatingBall()
					}
				}
			}
			if rt.dragging {
				nx := rt.dragStartX + (pt.X - rt.dragStartCursor.X)
				ny := rt.dragStartY + (pt.Y - rt.dragStartCursor.Y)
				procSetWindowPos.Call(
					hwnd, 0,
					uintptr(nx), uintptr(ny), 0, 0,
					SWP_NOSIZE|SWP_NOZORDER|SWP_NOACTIVATE,
				)
				rt.x, rt.y = nx, ny
				return 0
			}
		}
		inside := floatingBallHitTest(x, y, lay)
		if rt.hovered != inside {
			rt.hovered = inside
			if rt.shown {
				a.renderFloatingBall()
			}
		}
		if inside && !rt.tracking {
			tme := trackMouseEventData{
				CbSize:    uint32(unsafe.Sizeof(trackMouseEventData{})),
				DwFlags:   TME_LEAVE,
				HwndTrack: hwnd,
			}
			if r, _, _ := procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme))); r != 0 {
				rt.tracking = true
			}
		}
		return 0
	case WM_MOUSELEAVE:
		rt.tracking = false
		if rt.hovered && !rt.dragging {
			rt.hovered = false
			if rt.shown {
				a.renderFloatingBall()
			}
		}
		return 0
	case WM_LBUTTONDOWN:
		x, y := floatingBallClientPoint(lParam)
		if !floatingBallHitTest(x, y, lay) {
			return 0
		}
		var pt POINT
		procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		rt.hovered = true
		rt.pressed = true
		rt.dragging = false
		rt.capturing = true
		rt.dragStartCursor = pt
		rt.dragStartX = rt.x
		rt.dragStartY = rt.y
		procSetCapture.Call(hwnd)
		if rt.shown {
			a.renderFloatingBall()
		}
		return 0
	case WM_LBUTTONUP:
		x, y := floatingBallClientPoint(lParam)
		inside := floatingBallHitTest(x, y, lay)
		wasPressed := rt.pressed
		wasDragging := rt.dragging
		wasCapturing := rt.capturing
		rt.pressed = false
		rt.dragging = false
		rt.capturing = false
		if wasCapturing {
			procReleaseCapture.Call()
		}
		if wasDragging {
			a.finishFloatingBallDrag()
			return 0
		}
		if wasPressed && inside {
			rt.hovered = true
			a.handleFloatingBallClick()
			if a.ballHwnd != 0 && rt.shown {
				a.renderFloatingBall()
			}
			a.setFloatingBallCursor(IDC_HAND)
			return 0
		}
		rt.hovered = inside
		if a.ballHwnd != 0 && rt.shown {
			a.renderFloatingBall()
		}
		return 0
	case WM_LBUTTONDBLCLK:
		return 0
	case WM_CAPTURECHANGED:
		if rt.capturing || rt.pressed || rt.dragging {
			wasDragging := rt.dragging
			rt.capturing = false
			rt.pressed = false
			rt.dragging = false
			if wasDragging {
				a.finishFloatingBallDrag()
			} else if rt.shown {
				a.renderFloatingBall()
			}
		}
		return 0
	case WM_CANCELMODE:
		wasCapturing := rt.capturing
		wasDragging := rt.dragging
		rt.capturing = false
		rt.pressed = false
		rt.dragging = false
		if wasCapturing {
			procReleaseCapture.Call()
		}
		if wasDragging {
			a.finishFloatingBallDrag()
		} else if rt.shown {
			a.renderFloatingBall()
		}
		return 0
	case WM_TIMER:
		if wParam == uintptr(timerIDBallAnim) {
			a.tickFloatingBall(time.Now())
		}
		return 0
	case WM_DPICHANGED:
		a.handleFloatingBallDPI(int(wParam & 0xffff))
		return 0
	case WM_DISPLAYCHANGE:
		a.handleFloatingBallDisplayChange()
		return 0
	case WM_PAINT:
		var ps PAINTSTRUCT
		procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case WM_ERASEBKGND:
		return 1
	case WM_DESTROY:
		a.stopFloatingBallAnimTimer()
		rt.capturing = false
		rt.pressed = false
		rt.dragging = false
		rt.hovered = false
		rt.tracking = false
		rt.shown = false
		a.releaseFloatingBallSurface()
		if a.ballHwnd == hwnd {
			a.ballHwnd = 0
		}
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}
