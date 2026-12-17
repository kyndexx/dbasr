//go:build windows

package tray

import (
	"errors"
	"math"
	"testing"
	"time"

	"online_asr_go/internal/core/config"
)

func TestFloatingBallLayoutAcrossDPIs(t *testing.T) {
	for _, dpi := range []int{96, 120, 144, 192} {
		lay := floatingBallLayoutFor(dpi)
		wantSize := int32(float64(floatingBallDiameterLogical)*float64(dpi)/96.0 + 0.5)
		if lay.dpi != dpi || lay.size != wantSize {
			t.Fatalf("dpi %d: layout dpi=%d size=%d, want size %d", dpi, lay.dpi, lay.size, wantSize)
		}
		if lay.radius <= 0 || lay.hitRadius <= 0 || lay.hitRadius > float64(lay.size)/2 {
			t.Fatalf("dpi %d: invalid radii radius=%.2f hit=%.2f size=%d", dpi, lay.radius, lay.hitRadius, lay.size)
		}
		if lay.borderW < 1 {
			t.Fatalf("dpi %d: borderW %.2f < 1", dpi, lay.borderW)
		}
		if got, want := floatingBallDragThreshold(lay), int32(float64(floatingBallDragThresholdLogical)*float64(dpi)/96.0+0.5); got != want {
			t.Fatalf("dpi %d: drag threshold = %d, want %d", dpi, got, want)
		}
	}
	// 非法 DPI 回退到 96。
	if lay := floatingBallLayoutFor(40); lay.dpi != 96 || lay.size != 60 {
		t.Fatalf("low dpi fallback = %+v, want dpi 96 size 60", lay)
	}
}

func TestFloatingBallDefaultPositionBottomRight(t *testing.T) {
	works := []struct {
		name string
		work RECT
	}{
		{"bottom taskbar", RECT{0, 0, 1920, 1040}},
		{"left taskbar", RECT{48, 0, 1920, 1080}},
		{"right taskbar", RECT{0, 0, 1872, 1080}},
		{"top taskbar", RECT{0, 40, 1920, 1080}},
		{"secondary monitor offset", RECT{1920, 0, 3840, 1040}},
		{"secondary negative x", RECT{-1920, 0, 0, 1040}},
		{"small screen", RECT{0, 0, 50, 50}},
	}
	for _, dpi := range []int{96, 120, 144, 192} {
		lay := floatingBallLayoutFor(dpi)
		margin := floatingBallLogicalPx(lay, floatingBallMarginLogical)
		for _, tc := range works {
			x, y := floatingBallDefaultPosition(tc.work, lay, floatingBallMarginLogical)
			wWork := tc.work.Right - tc.work.Left
			hWork := tc.work.Bottom - tc.work.Top
			if wWork >= lay.size && hWork >= lay.size {
				if x+lay.size != tc.work.Right-margin || y+lay.size != tc.work.Bottom-margin {
					t.Fatalf("dpi %d %s: default pos (%d,%d) size %d margin %d, want right/bottom margin %d in %+v",
						dpi, tc.name, x, y, lay.size, margin, margin, tc.work)
				}
			} else if x != tc.work.Left || y != tc.work.Top {
				t.Fatalf("dpi %d %s: small work area should clamp to origin, got (%d,%d)", dpi, tc.name, x, y)
			}
			if x < tc.work.Left || y < tc.work.Top || (wWork >= lay.size && x+lay.size > tc.work.Right) || (hWork >= lay.size && y+lay.size > tc.work.Bottom) {
				t.Fatalf("dpi %d %s: pos (%d,%d) outside work %+v", dpi, tc.name, x, y, tc.work)
			}
		}
	}
}

func TestFloatingBallClampPosition(t *testing.T) {
	lay := floatingBallLayoutFor(96)
	work := RECT{Left: -1920, Top: 100, Right: 0, Bottom: 1140}
	cases := []struct {
		name  string
		x, y  int32
		wantX int32
		wantY int32
	}{
		{"left/top clamp", -5000, -500, -1920, 100},
		{"right/bottom clamp", 500, 5000, -lay.size, 1140 - lay.size},
		{"inside unchanged", -500, 300, -500, 300},
		{"oversized work clamps origin", 0, 0, 10, 20},
	}
	for _, tc := range cases {
		if tc.name == "oversized work clamps origin" {
			small := RECT{Left: 10, Top: 20, Right: 30, Bottom: 40}
			gotX, gotY := clampFloatingBallPosition(small, tc.x, tc.y, lay)
			if gotX != tc.wantX || gotY != tc.wantY {
				t.Fatalf("%s: got (%d,%d), want (%d,%d)", tc.name, gotX, gotY, tc.wantX, tc.wantY)
			}
			continue
		}
		gotX, gotY := clampFloatingBallPosition(work, tc.x, tc.y, lay)
		if gotX != tc.wantX || gotY != tc.wantY {
			t.Fatalf("%s: got (%d,%d), want (%d,%d)", tc.name, gotX, gotY, tc.wantX, tc.wantY)
		}
	}
}

func TestFloatingBallCircularHitTest(t *testing.T) {
	for _, dpi := range []int{96, 120, 144, 192} {
		lay := floatingBallLayoutFor(dpi)
		c := lay.size / 2
		if !floatingBallHitTest(c, c, lay) {
			t.Fatalf("dpi %d: center should hit", dpi)
		}
		near := c - int32(math.Floor(lay.hitRadius))
		if !floatingBallHitTest(near, c, lay) || !floatingBallHitTest(c, near, lay) ||
			!floatingBallHitTest(lay.size-1-near, c, lay) || !floatingBallHitTest(c, lay.size-1-near, lay) {
			t.Fatalf("dpi %d: near-edge points (%d,%d) should hit (radius %.2f)", dpi, near, c, lay.hitRadius)
		}
		if floatingBallHitTest(0, 0, lay) || floatingBallHitTest(lay.size-1, 0, lay) ||
			floatingBallHitTest(0, lay.size-1, lay) || floatingBallHitTest(lay.size-1, lay.size-1, lay) {
			t.Fatalf("dpi %d: transparent corners must not hit", dpi)
		}
		outX := int32(math.Floor(float64(lay.size)/2 - lay.hitRadius - 1))
		if outX >= 0 && floatingBallHitTest(outX, c, lay) {
			t.Fatalf("dpi %d: point just outside circle x=%d should not hit", dpi, outX)
		}
		if floatingBallHitTest(-1, c, lay) || floatingBallHitTest(c, lay.size, lay) {
			t.Fatalf("dpi %d: out-of-bounds must not hit", dpi)
		}
	}
}

func TestFloatingBallDragVsClickThreshold(t *testing.T) {
	for _, dpi := range []int{96, 120, 144, 192} {
		lay := floatingBallLayoutFor(dpi)
		th := floatingBallDragThreshold(lay)
		if floatingBallMovementExceeded(0, 0, th) || floatingBallMovementExceeded(th, 0, th) ||
			floatingBallMovementExceeded(0, -th, th) || floatingBallMovementExceeded(th-1, 0, th) {
			t.Fatalf("dpi %d threshold %d: movement within threshold classified as drag", dpi, th)
		}
		if !floatingBallMovementExceeded(th+1, 0, th) || !floatingBallMovementExceeded(0, -(th+1), th) ||
			!floatingBallMovementExceeded(th, th, th) {
			t.Fatalf("dpi %d threshold %d: movement beyond threshold not classified as drag", dpi, th)
		}
	}
}

func TestFloatingBallClickActionAndVisualState(t *testing.T) {
	cases := []struct {
		name       string
		snap       floatingBallSnapshot
		wantAction floatingBallAction
		wantState  floatingBallVisualState
	}{
		{
			"idle",
			floatingBallSnapshot{},
			floatingBallActionStart, floatingBallVisualIdle,
		},
		{
			"starting",
			floatingBallSnapshot{Recording: true, OverlayVisible: true, OverlayLevel: OverlayPreparing},
			floatingBallActionNone, floatingBallVisualPreparing,
		},
		{
			"recording ready",
			floatingBallSnapshot{Recording: true, Finishable: true, OverlayVisible: true, OverlayLevel: OverlayRecording},
			floatingBallActionStop, floatingBallVisualRecording,
		},
		{
			"recording but not finishable",
			floatingBallSnapshot{Recording: true, OverlayVisible: true, OverlayLevel: OverlayRecording},
			floatingBallActionNone, floatingBallVisualRecording,
		},
		{
			"stopped gap before working",
			floatingBallSnapshot{OverlayVisible: true, OverlayLevel: OverlayRecording},
			floatingBallActionNone, floatingBallVisualFinishing,
		},
		{
			"finishing",
			floatingBallSnapshot{OverlayVisible: true, OverlayLevel: OverlayWorking},
			floatingBallActionNone, floatingBallVisualFinishing,
		},
		{
			"success overlay visible",
			floatingBallSnapshot{OverlayVisible: true, OverlayLevel: OverlaySuccess},
			floatingBallActionStart, floatingBallVisualIdle,
		},
		{
			"error overlay visible",
			floatingBallSnapshot{OverlayVisible: true, OverlayLevel: OverlayError},
			floatingBallActionStart, floatingBallVisualIdle,
		},
		{
			"subtitle active hidden",
			floatingBallSnapshot{SubtitleActive: true},
			floatingBallActionNone, floatingBallVisualBlocked,
		},
		{
			"subtitle overlay visible",
			floatingBallSnapshot{OverlayVisible: true, OverlaySubtitle: true, OverlayLevel: OverlayRecording},
			floatingBallActionNone, floatingBallVisualBlocked,
		},
		{
			"subtitle stopped hidden overlay",
			floatingBallSnapshot{OverlaySubtitle: true, OverlayVisible: false},
			floatingBallActionStart, floatingBallVisualIdle,
		},
		{
			"recording plus finishable but subtitle flag",
			floatingBallSnapshot{Recording: true, Finishable: true, OverlayVisible: true, OverlaySubtitle: true},
			floatingBallActionNone, floatingBallVisualBlocked,
		},
	}
	for _, tc := range cases {
		if got := floatingBallClickAction(tc.snap); got != tc.wantAction {
			t.Fatalf("%s: action = %v, want %v", tc.name, got, tc.wantAction)
		}
		if got := floatingBallStateFor(tc.snap); got != tc.wantState {
			t.Fatalf("%s: state = %v, want %v", tc.name, got, tc.wantState)
		}
	}
}

func TestFloatingBallCompositePixels(t *testing.T) {
	for _, dpi := range []int{96, 120, 144, 192} {
		lay := floatingBallLayoutFor(dpi)
		size := int(lay.size)
		pix := make([]byte, size*size*4)
		if err := compositeFloatingBall(pix, lay, floatingBallVisualIdle, false, false, false, 0, 0); err != nil {
			t.Fatalf("dpi %d idle composite: %v", dpi, err)
		}
		if a := pix[3]; a != 0 {
			t.Fatalf("dpi %d: top-left corner alpha = %d, want 0", dpi, a)
		}
		last := ((size-1)*size + size - 1) * 4
		if a := pix[last+3]; a != 0 {
			t.Fatalf("dpi %d: bottom-right corner alpha = %d, want 0", dpi, a)
		}
		center := ((size/2)*size + size/2) * 4
		idleCenterA := pix[center+3]
		if idleCenterA < 200 {
			t.Fatalf("dpi %d: idle mic center alpha = %d, want near opaque", dpi, idleCenterA)
		}
		if err := compositeFloatingBall(pix, lay, floatingBallVisualBlocked, true, true, false, 0, 0); err != nil {
			t.Fatalf("dpi %d blocked composite: %v", dpi, err)
		}
		if blockedA := pix[center+3]; blockedA >= idleCenterA || blockedA == 0 {
			t.Fatalf("dpi %d: blocked center alpha = %d, want dimmed below idle %d", dpi, blockedA, idleCenterA)
		}
		if err := compositeFloatingBall(pix, lay, floatingBallVisualRecording, false, false, false, 0.85, 1.3); err != nil {
			t.Fatalf("dpi %d recording composite: %v", dpi, err)
		}
		recCenterA := pix[center+3]
		if recCenterA < 200 {
			t.Fatalf("dpi %d: recording waveform center alpha = %d, want near opaque", dpi, recCenterA)
		}
		// 录制强调环应为暖色（R 明显高于 B）。
		ringX := size - 2
		ringY := size / 2
		idx := (ringY*size + ringX) * 4
		if int(pix[idx+2]) <= int(pix[idx]) {
			t.Fatalf("dpi %d: recording ring pixel is not warm: B=%d G=%d R=%d", dpi, pix[idx], pix[idx+1], pix[idx+2])
		}
	}
	pix := make([]byte, 10)
	if err := compositeFloatingBall(pix, floatingBallLayoutFor(96), floatingBallVisualIdle, false, false, false, 0, 0); err == nil {
		t.Fatal("composite with wrong surface size should fail")
	}
	// 悬停与按下状态渲染正常且不破坏透明角。
	lay := floatingBallLayoutFor(96)
	pix = make([]byte, int(lay.size)*int(lay.size)*4)
	if err := compositeFloatingBall(pix, lay, floatingBallVisualIdle, true, false, false, 0, 0); err != nil {
		t.Fatalf("hover composite: %v", err)
	}
	if pix[3] != 0 {
		t.Fatal("hover composite leaked alpha into corner")
	}
	if err := compositeFloatingBall(pix, lay, floatingBallVisualIdle, true, true, true, 0, 0); err != nil {
		t.Fatalf("pressed/drag composite: %v", err)
	}
}

func TestToastPositionAvoidsFloatingBall(t *testing.T) {
	works := []struct {
		name string
		work RECT
	}{
		{"bottom taskbar", RECT{0, 0, 1920, 1040}},
		{"left taskbar", RECT{48, 0, 1920, 1080}},
		{"right taskbar", RECT{0, 0, 1872, 1080}},
		{"top taskbar", RECT{0, 40, 1920, 1080}},
		{"secondary monitor offset", RECT{1920, 0, 3840, 1040}},
		{"small laptop", RECT{0, 0, 1366, 728}},
	}
	for _, dpi := range []int{96, 120, 144, 192} {
		ballLay := floatingBallLayoutFor(dpi)
		tLay := toastLayoutFor(dpi)
		gap := int32(float64(floatingBallToastGapLogical)*ballLay.unit + 0.5)
		for _, tc := range works {
			ballX, ballY := floatingBallDefaultPosition(tc.work, ballLay, floatingBallMarginLogical)
			ballRect := RECT{Left: ballX, Top: ballY, Right: ballX + ballLay.size, Bottom: ballY + ballLay.size}
			x, y := toastPositionAvoidingBall(tc.work, tLay, toastMarginLogical, ballRect, true)
			tr := toastVisualRect(x, y, tLay)
			if floatingBallRectsOverlap(tr, ballRect) {
				t.Fatalf("dpi %d %s: toast card %+v overlaps ball %+v at (%d,%d)", dpi, tc.name, tr, ballRect, x, y)
			}
			toastWinRect := RECT{Left: x, Top: y, Right: x + tLay.winW, Bottom: y + tLay.winH}
			if floatingBallRectsOverlap(toastWinRect, ballRect) {
				t.Fatalf("dpi %d %s: toast window (with shadow) %+v overlaps ball %+v at (%d,%d)", dpi, tc.name, toastWinRect, ballRect, x, y)
			}
			if x < tc.work.Left || y < tc.work.Top || x+tLay.winW > tc.work.Right || y+tLay.winH > tc.work.Bottom {
				t.Fatalf("dpi %d %s: shifted toast (%d,%d) %dx%d outside work %+v", dpi, tc.name, x, y, tLay.winW, tLay.winH, tc.work)
			}
			if tc.name == "bottom taskbar" {
				// 默认球在右下角时，Toast 应上移到球上方并保留间距。
				if tr.Bottom > ballRect.Top-gap {
					t.Fatalf("dpi %d %s: toast bottom %d should sit above ball top %d minus gap %d", dpi, tc.name, tr.Bottom, ballRect.Top, gap)
				}
				normalX, normalY := toastPosition(tc.work, tLay, toastMarginLogical)
				if !floatingBallRectsOverlap(toastVisualRect(normalX, normalY, tLay), ballRect) {
					t.Fatalf("dpi %d %s: test setup expected default toast to overlap default ball", dpi, tc.name)
				}
				if gotX, gotY := toastPositionAvoidingBall(tc.work, tLay, toastMarginLogical, ballRect, false); gotX != normalX || gotY != normalY {
					t.Fatalf("dpi %d %s: avoid=false changed position: (%d,%d) vs (%d,%d)", dpi, tc.name, gotX, gotY, normalX, normalY)
				}
			}
		}
		// 悬浮球在其他显示器时不改变 Toast 位置。
		work := RECT{0, 0, 1920, 1040}
		farBall := RECT{1920 + 100, 100, 1920 + 160, 160}
		nx, ny := toastPosition(work, tLay, toastMarginLogical)
		gx, gy := toastPositionAvoidingBall(work, tLay, toastMarginLogical, farBall, true)
		if gx != nx || gy != ny {
			t.Fatalf("dpi %d: far ball should not move toast: got (%d,%d), want (%d,%d)", dpi, gx, gy, nx, ny)
		}
	}
}

func TestFloatingBallConfigAndSettingsToggle(t *testing.T) {
	oldSave := saveFloatingBallConfigFn
	defer func() { saveFloatingBallConfigFn = oldSave }()
	var saved []config.FloatingBallConfig
	saveFloatingBallConfigFn = func(cfg config.FloatingBallConfig) error {
		saved = append(saved, cfg)
		return nil
	}

	a := NewApp()
	if err := a.SetFloatingBallEnabled(true); err != nil {
		t.Fatalf("SetFloatingBallEnabled(true): %v", err)
	}
	if cfg := a.floatingBallConfig(); !cfg.Enabled || len(saved) != 1 || !saved[0].Enabled {
		t.Fatalf("enable config=%+v saved=%+v", cfg, saved)
	}
	// 保存位置后保留开关状态。
	a.mu.Lock()
	a.ballCfg.PosX = 100
	a.ballCfg.PosY = 200
	a.ballCfg.HasCustomPos = true
	a.mu.Unlock()
	if err := a.SetFloatingBallEnabled(false); err != nil {
		t.Fatalf("SetFloatingBallEnabled(false): %v", err)
	}
	cfg := a.floatingBallConfig()
	if cfg.Enabled || !cfg.HasCustomPos || cfg.PosX != 100 || cfg.PosY != 200 {
		t.Fatalf("disable lost position config: %+v", cfg)
	}

	// 设置页切换走 App 最新配置，不覆盖已保存位置。
	s := &settingsState{dpi: 96, page: settingsPageMain, audioCurrentIdx: -1, app: a}
	s.toggleFloatingBall()
	if !s.ballEnabled || !a.floatingBallConfig().Enabled || s.statusLevel != settingsStatusSuccess {
		t.Fatalf("settings toggle on failed: enabled=%v appCfg=%+v status=%q/%d", s.ballEnabled, a.floatingBallConfig(), s.status, s.statusLevel)
	}
	s.toggleFloatingBall()
	if s.ballEnabled || a.floatingBallConfig().Enabled || s.statusLevel != settingsStatusSuccess {
		t.Fatalf("settings toggle off failed: enabled=%v appCfg=%+v status=%q/%d", s.ballEnabled, a.floatingBallConfig(), s.status, s.statusLevel)
	}
	if last := saved[len(saved)-1]; last.Enabled || !last.HasCustomPos || last.PosX != 100 || last.PosY != 200 {
		t.Fatalf("settings toggle overwrote saved position: %+v", last)
	}

	// 保存失败时不改变内存状态。
	saveFloatingBallConfigFn = func(config.FloatingBallConfig) error { return errors.New("save failed") }
	before := a.floatingBallConfig()
	if err := a.SetFloatingBallEnabled(true); err == nil {
		t.Fatal("expected save error")
	}
	if after := a.floatingBallConfig(); after != before {
		t.Fatalf("save failure changed config: before=%+v after=%+v", before, after)
	}
	s.toggleFloatingBall()
	if s.ballEnabled || s.statusLevel != settingsStatusError {
		t.Fatalf("failed settings toggle should keep off/error: enabled=%v statusLevel=%d", s.ballEnabled, s.statusLevel)
	}
}

func TestFloatingBallSettingsLayoutAndHit(t *testing.T) {
	for _, dpi := range []int{96, 120, 144, 192} {
		s := &settingsState{dpi: dpi, page: settingsPageMain, audioCurrentIdx: -1}
		lay := s.layout()
		if lay.w != settingsScale(dpi, 520) || lay.h != settingsScale(dpi, 710) {
			t.Fatalf("dpi %d: settings size changed to %dx%d", dpi, lay.w, lay.h)
		}
		if lay.ballLbl.Right <= lay.ballLbl.Left || lay.ballDesc.Right <= lay.ballDesc.Left ||
			lay.ballToggle.Right <= lay.ballToggle.Left || lay.ballToggle.Bottom <= lay.ballToggle.Top {
			t.Fatalf("dpi %d: invalid floating ball settings rects: %+v", dpi, lay)
		}
		if lay.ballLbl.Right > lay.ballToggle.Left || lay.ballDesc.Right > lay.ballToggle.Left {
			t.Fatalf("dpi %d: floating ball text overlaps toggle: %+v", dpi, lay)
		}
		if !(lay.autoDesc.Bottom <= lay.divider5Y &&
			lay.ballDesc.Bottom <= lay.divider5Y &&
			lay.divider5Y < lay.status.Top &&
			lay.status.Bottom < lay.doneBtn.Top &&
			lay.doneBtn.Bottom < lay.h) {
			t.Fatalf("dpi %d: bottom row overlaps divider/status/footer: %+v", dpi, lay)
		}
		if lay.autoToggle.Right > lay.ballToggle.Left || lay.autoLbl.Right > lay.autoToggle.Left {
			t.Fatalf("dpi %d: autostart/ball columns overlap: auto=%+v ball=%+v", dpi, lay.autoToggle, lay.ballToggle)
		}
		if lay.ballToggle.Top < lay.ballLbl.Top || lay.ballToggle.Bottom > lay.ballDesc.Bottom {
			t.Fatalf("dpi %d: ball toggle outside row: toggle=%+v label=%+v desc=%+v", dpi, lay.ballToggle, lay.ballLbl, lay.ballDesc)
		}
		bcx := (lay.ballToggle.Left + lay.ballToggle.Right) / 2
		bcy := (lay.ballToggle.Top + lay.ballToggle.Bottom) / 2
		if got := s.hitTest(bcx, bcy); got != settingsHitFloatingBall {
			t.Fatalf("dpi %d: hitTest ball toggle = %d, want %d", dpi, got, settingsHitFloatingBall)
		}
		acx := (lay.autoToggle.Left + lay.autoToggle.Right) / 2
		acy := (lay.autoToggle.Top + lay.autoToggle.Bottom) / 2
		if got := s.hitTest(acx, acy); got != settingsHitToggle {
			t.Fatalf("dpi %d: hitTest autostart toggle = %d, want %d", dpi, got, settingsHitToggle)
		}
	}
}

func TestFloatingBallStartStopGuards(t *testing.T) {
	a := NewApp()
	started := make(chan uintptr, 8)
	stopped := make(chan struct{}, 8)
	a.OnStart(func(target uintptr) { started <- target })
	a.OnStop(func() { stopped <- struct{}{} })

	waitStart := func(name string) {
		t.Helper()
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for %s", name)
		}
	}
	expectNoStop := func(name string) {
		t.Helper()
		select {
		case <-stopped:
			t.Fatalf("%s: unexpected onStop", name)
		default:
		}
	}

	// 空闲点击启动，目标在 UI 线程同步抓取后传给回调。
	a.handleFloatingBallClick()
	waitStart("ball start")
	if !a.currentRecording() {
		t.Fatal("ball click should set recording")
	}

	// 准备/未 Finishable 时点击球忽略，不取消也不重复启动。
	a.ShowOverlayAt("正在准备…", "请稍候…", OverlayPreparing, 0)
	a.handleFloatingBallClick()
	expectNoStop("starting click")
	if !a.currentRecording() {
		t.Fatal("starting click must not cancel recording")
	}
	select {
	case <-started:
		t.Fatal("starting click must not start duplicate session")
	default:
	}

	// 进入可完成状态后点击球只停止一次。
	a.UpdateOverlay("录音中", "请开始说话…", OverlayRecording)
	a.SetOverlayFinishable(true)
	a.handleFloatingBallClick()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for ball stop")
	}
	if a.currentRecording() || testOverlayState(a).Finishable {
		t.Fatalf("ball stop should clear recording/finishable: rec=%v overlay=%+v", a.currentRecording(), testOverlayState(a))
	}
	// 停止后的收尾窗口（recording=false，overlay 仍为录音/识别中）再次点击忽略。
	a.handleFloatingBallClick()
	a.UpdateOverlay("识别中…", "正在处理语音…", OverlayWorking)
	a.handleFloatingBallClick()
	expectNoStop("finishing click")
	select {
	case <-started:
		t.Fatal("finishing click must not start new session")
	default:
	}

	// 成功提示期间引擎已空闲，球点击可开始下一次听写。
	a.UpdateOverlay("已输入", "你好", OverlaySuccess)
	a.handleFloatingBallClick()
	waitStart("second start after success")
	if !a.currentRecording() {
		t.Fatal("second start should be recording")
	}
	a.ResetRecording()
	a.UpdateOverlay("已输入", "你好", OverlaySuccess)
	a.ResetRecording()

	// 字幕占用（active 或可见字幕窗）时球点击忽略。
	a.SetSubtitleActive(true)
	a.handleFloatingBallClick()
	if a.currentRecording() {
		t.Fatal("ball click must be ignored while subtitle active")
	}
	select {
	case <-started:
		t.Fatal("subtitle active must not start dictation")
	default:
	}
	a.SetSubtitleActive(false)
	a.ShowSubtitleOverlay("实时字幕", "你好。", OverlayRecording)
	a.handleFloatingBallClick()
	if a.currentRecording() {
		t.Fatal("ball click must be ignored while subtitle overlay visible")
	}
	// 字幕停止后 overlay.Subtitle 仍为 true 但 Visible=false，不应永久阻塞。
	a.HideSubtitleOverlay()
	a.handleFloatingBallClick()
	waitStart("start after subtitle hidden")
	if !a.currentRecording() {
		t.Fatal("ball should start after subtitle stopped/hidden")
	}
	a.ResetRecording()
}

func TestFloatingBallStateForRecordingGap(t *testing.T) {
	// 刚点击停止时 recording=false，overlay 尚未切到 Working，应显示 Finishing 而非 Idle。
	snap := floatingBallSnapshot{OverlayVisible: true, OverlayLevel: OverlayRecording, Finishable: false}
	if got := floatingBallStateFor(snap); got != floatingBallVisualFinishing {
		t.Fatalf("stop gap state = %v, want finishing", got)
	}
	// 准备阶段开始后 overlay Preparing 出现前也应显示 Preparing。
	snap = floatingBallSnapshot{Recording: true}
	if got := floatingBallStateFor(snap); got != floatingBallVisualPreparing {
		t.Fatalf("preparing pre-overlay state = %v, want preparing", got)
	}
	// 数值 sanity：确保 phase 动画不影响边界。
	lay := floatingBallLayoutFor(144)
	pix := make([]byte, int(lay.size)*int(lay.size)*4)
	if err := compositeFloatingBall(pix, lay, floatingBallVisualPreparing, false, false, false, 0, math.Pi/2); err != nil {
		t.Fatalf("preparing composite: %v", err)
	}
}
