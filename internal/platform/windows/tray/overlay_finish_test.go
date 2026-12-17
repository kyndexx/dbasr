//go:build windows

package tray

import (
	"math"
	"testing"
	"time"
)

func testOverlayState(a *App) OverlayState {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.overlay
}

func TestOverlayFinishButtonLayoutAcrossDPIs(t *testing.T) {
	for _, dpi := range []int{96, 120, 144, 192} {
		a := NewApp()
		a.dpi = dpi

		base := a.overlayLayoutFor(false, false)
		fin := a.overlayLayoutFor(false, true)
		if base.finishable {
			t.Fatalf("dpi %d base layout unexpectedly finishable", dpi)
		}
		if !fin.finishable {
			t.Fatalf("dpi %d finish layout not marked finishable", dpi)
		}

		wantBtnW := a.scale(72)
		wantBtnH := a.scale(36)
		rect := fin.finishBtn
		if gotW := rect.Right - rect.Left; gotW != wantBtnW {
			t.Fatalf("dpi %d button width = %d, want %d", dpi, gotW, wantBtnW)
		}
		if gotH := rect.Bottom - rect.Top; gotH != wantBtnH {
			t.Fatalf("dpi %d button height = %d, want %d", dpi, gotH, wantBtnH)
		}
		if rect.Right != fin.rightEdge {
			t.Fatalf("dpi %d button right = %d, want rightEdge %d", dpi, rect.Right, fin.rightEdge)
		}
		if rect.Left != fin.rightEdge-wantBtnW {
			t.Fatalf("dpi %d button left = %d, want %d", dpi, rect.Left, fin.rightEdge-wantBtnW)
		}

		cardLeft := fin.shadowPad
		cardRight := fin.shadowPad + fin.cardW
		cardBottom := fin.winH - fin.shadowPad
		if rect.Left < cardLeft || rect.Right > cardRight {
			t.Fatalf("dpi %d button horizontal bounds %+v outside card [%d,%d]", dpi, rect, cardLeft, cardRight)
		}
		bandTop := float64(cardBottom) - fin.compactH
		if float64(rect.Top) < bandTop-0.6 || float64(rect.Bottom) > float64(cardBottom)+0.1 {
			t.Fatalf("dpi %d button vertical bounds %+v outside bottom compact band [%.2f,%.2f]", dpi, rect, bandTop, float64(cardBottom))
		}
		wantCenterY := float64(cardBottom) - fin.compactH/2
		gotCenterY := float64(rect.Top+rect.Bottom) / 2
		if math.Abs(gotCenterY-wantCenterY) > 0.51 {
			t.Fatalf("dpi %d button center y = %.2f, want %.2f", dpi, gotCenterY, wantCenterY)
		}

		wantBtnGap := a.scale(8)
		wantSlotW := a.scale(64)
		wantRightGap := a.scale(8)
		if fin.finishBtnGap != wantBtnGap {
			t.Fatalf("dpi %d button gap = %d, want %d", dpi, fin.finishBtnGap, wantBtnGap)
		}
		if fin.rightSlotW != wantSlotW {
			t.Fatalf("dpi %d right slot = %d, want %d", dpi, fin.rightSlotW, wantSlotW)
		}
		wantTextRight := rect.Left - wantBtnGap - wantSlotW - wantRightGap
		if fin.textRight != wantTextRight {
			t.Fatalf("dpi %d textRight = %d, want %d", dpi, fin.textRight, wantTextRight)
		}
		if fin.textW != fin.textRight-fin.textLeft || fin.textW <= 0 {
			t.Fatalf("dpi %d invalid textW=%d textLeft=%d textRight=%d", dpi, fin.textW, fin.textLeft, fin.textRight)
		}
		if fin.textW < a.scale(250) {
			t.Fatalf("dpi %d textW=%d too narrow", dpi, fin.textW)
		}
		origSlotW := a.scale(78)
		origRightGap := a.scale(10)
		wantShrink := wantBtnW + wantBtnGap + wantSlotW + wantRightGap - origSlotW - origRightGap
		if base.textW-fin.textW != wantShrink {
			t.Fatalf("dpi %d finishable text shrink = %d, want %d (base=%d fin=%d)", dpi, base.textW-fin.textW, wantShrink, base.textW, fin.textW)
		}

		// Finishable=false 布局必须保持原有布局。
		if base.rightSlotW != origSlotW {
			t.Fatalf("dpi %d base rightSlotW = %d, want %d", dpi, base.rightSlotW, origSlotW)
		}
		wantBaseTextRight := base.rightEdge - origSlotW - origRightGap
		if base.textRight != wantBaseTextRight || base.textW != base.textRight-base.textLeft {
			t.Fatalf("dpi %d base text layout changed: right=%d want=%d w=%d", dpi, base.textRight, wantBaseTextRight, base.textW)
		}
		if base.finishBtn != (RECT{}) || base.finishBtnGap != 0 || base.finishCenterY != 0 {
			t.Fatalf("dpi %d base layout carries finish button fields: %+v", dpi, base)
		}

		// 布局缓存 key 必须包含 Finishable；切换后不能返回旧宽度。
		a2 := NewApp()
		a2.dpi = dpi
		l0 := a2.overlayLayoutFor(false, false)
		l1 := a2.overlayLayoutFor(false, true)
		l2 := a2.overlayLayoutFor(false, false)
		if l2.finishable || l2.textW != l0.textW || l2.textRight != l0.textRight {
			t.Fatalf("dpi %d layout cache did not invalidate on finishable change: l0=%+v l1=%+v l2=%+v", dpi, l0, l1, l2)
		}

		// 字幕模式永不启用按钮布局。
		subBase := a2.overlayLayoutFor(true, false)
		subFin := a2.overlayLayoutFor(true, true)
		if subFin.finishable || subFin.finishBtn != (RECT{}) || subFin.textW != subBase.textW {
			t.Fatalf("dpi %d subtitle layout enabled finish button", dpi)
		}
	}
}

func TestFinishButtonPaletteAndComposite(t *testing.T) {
	f0, b0, t0 := finishButtonPalette(false, false)
	f1, b1, t1 := finishButtonPalette(true, false)
	f2, b2, t2 := finishButtonPalette(false, true)
	if !(f0 < f1 && f1 < f2) {
		t.Fatalf("fill alpha should increase normal<hover<pressed: %.2f %.2f %.2f", f0, f1, f2)
	}
	if !(b0 < b1 && b1 <= b2) || !(t0 < t1 && t1 <= t2) {
		t.Fatalf("border/text alpha ordering unexpected: border %.2f %.2f %.2f text %.2f %.2f %.2f", b0, b1, b2, t0, t1, t2)
	}

	pix := make([]byte, 72*36*4)
	compositeFinishButton(pix, 72, 36, 1, false, false, nil)
	if a := pix[3]; a != 0 {
		t.Fatalf("top-left rounded corner alpha = %d, want 0", a)
	}
	center := (18*72 + 36) * 4
	if a := pix[center+3]; a == 0 {
		t.Fatal("button center alpha is zero")
	}
	if pix[center+2] <= pix[center] {
		t.Fatalf("center is not accent-red tinted: B=%d G=%d R=%d", pix[center], pix[center+1], pix[center+2])
	}
}

func TestOverlayFinishableStateTransitions(t *testing.T) {
	a := NewApp()
	a.ShowOverlayAt("正在准备…", "请稍候…", OverlayPreparing, 0)
	if a.overlay.Finishable {
		t.Fatal("ShowOverlayAt should start non-finishable")
	}
	a.SetOverlayFinishable(true)
	if !testOverlayState(a).Finishable {
		t.Fatal("SetOverlayFinishable(true) did not stick on visible dictation overlay")
	}
	a.SetOverlayText("你好")
	if !testOverlayState(a).Finishable {
		t.Fatal("SetOverlayText should preserve Finishable")
	}
	a.SetOverlayStatus("网络波动，正在重连…", OverlayRecording)
	if !testOverlayState(a).Finishable {
		t.Fatal("reconnect SetOverlayStatus should preserve Finishable")
	}
	a.SetOverlayStatus("麦克风异常", OverlayError)
	if !testOverlayState(a).Finishable {
		t.Fatal("mic error SetOverlayStatus should preserve Finishable while recording")
	}

	a.UpdateOverlay("识别中…", "正在处理语音…", OverlayWorking)
	if testOverlayState(a).Finishable {
		t.Fatal("UpdateOverlay should clear Finishable")
	}
	a.UpdateOverlay("录音中", "请开始说话…", OverlayRecording)
	a.SetOverlayFinishable(true)
	a.UpdateOverlay("录音中", "新状态", OverlayRecording)
	if testOverlayState(a).Finishable {
		t.Fatal("UpdateOverlay to recording should still clear Finishable until markReady re-enables it")
	}

	a.UpdateOverlay("录音中", "请开始说话…", OverlayRecording)
	a.SetOverlayFinishable(true)
	a.HideOverlay()
	st := testOverlayState(a)
	if st.Visible || st.Finishable {
		t.Fatalf("HideOverlay should hide and clear Finishable: %+v", st)
	}
	a.SetOverlayFinishable(true)
	if testOverlayState(a).Finishable {
		t.Fatal("hidden overlay must not accept Finishable")
	}

	a.ShowOverlayAt("录音中", "请开始说话…", OverlayRecording, 0)
	a.SetOverlayFinishable(true)
	a.mu.Lock()
	a.recording = true
	a.mu.Unlock()
	a.ResetRecording()
	if a.currentRecording() || testOverlayState(a).Finishable {
		t.Fatalf("ResetRecording should clear recording and Finishable: rec=%v overlay=%+v", a.currentRecording(), testOverlayState(a))
	}

	a.ShowSubtitleOverlay("实时字幕", "你好。", OverlayRecording)
	if st := testOverlayState(a); st.Finishable || !st.Subtitle {
		t.Fatalf("subtitle overlay must not be finishable: %+v", st)
	}
	a.SetOverlayFinishable(true)
	if testOverlayState(a).Finishable {
		t.Fatal("subtitle overlay must reject Finishable")
	}
}

func waitCallback(t *testing.T, ch <-chan struct{}, name string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for %s callback", name)
	}
}

func TestFinishFromButtonStopOnlyAndGuards(t *testing.T) {
	a := NewApp()
	started := make(chan struct{}, 8)
	stopped := make(chan struct{}, 8)
	a.OnStart(func(uintptr) { started <- struct{}{} })
	a.OnStop(func() { stopped <- struct{}{} })

	// 未在录音：即使可完成标记为 true 也不能触发停止。
	a.ShowOverlayAt("录音中", "请开始说话…", OverlayRecording, 0)
	a.SetOverlayFinishable(true)
	if a.finishFromButton() {
		t.Fatal("finishFromButton should be rejected when not recording")
	}
	select {
	case <-stopped:
		t.Fatal("onStop called without recording")
	default:
	}

	// 热键开始；录音尚未 ready 时按钮守卫必须失败。
	a.handleToggle()
	waitCallback(t, started, "onStart")
	if !a.currentRecording() {
		t.Fatal("recording should be true after handleToggle start")
	}
	a.SetOverlayFinishable(false)
	if a.finishFromButton() {
		t.Fatal("finishFromButton should be rejected while not finishable")
	}
	if !a.currentRecording() {
		t.Fatal("rejected finishFromButton must not clear recording")
	}

	// 进入 stateRecording 后可完成；只触发一次 onStop，永不触发 onStart。
	a.SetOverlayFinishable(true)
	if !a.finishFromButton() {
		t.Fatal("finishFromButton should succeed when recording and finishable")
	}
	waitCallback(t, stopped, "onStop")
	if a.currentRecording() {
		t.Fatal("recording should be false after finishFromButton")
	}
	if testOverlayState(a).Finishable {
		t.Fatal("Finishable should be cleared after finishFromButton")
	}
	if a.finishFromButton() {
		t.Fatal("repeat finishFromButton should be rejected")
	}
	select {
	case <-stopped:
		t.Fatal("duplicate onStop callback fired")
	default:
	}
	select {
	case <-started:
		t.Fatal("finishFromButton must never trigger onStart")
	default:
	}

	// 停止后 Alt+H / handleToggle 仍可正常开始下一次录音。
	a.handleToggle()
	waitCallback(t, started, "second onStart")
	if !a.currentRecording() {
		t.Fatal("handleToggle should start again after finish")
	}
	select {
	case <-stopped:
		t.Fatal("start branch unexpectedly fired onStop")
	default:
	}
	a.ResetRecording()
}

func TestHandleToggleStopClearsFinishable(t *testing.T) {
	a := NewApp()
	started := make(chan struct{}, 8)
	stopped := make(chan struct{}, 8)
	a.OnStart(func(uintptr) { started <- struct{}{} })
	a.OnStop(func() { stopped <- struct{}{} })

	// 启动阶段（Finishable=false）热键取消仍走 onStop。
	a.ShowOverlayAt("正在准备…", "请稍候…", OverlayPreparing, 0)
	a.handleToggle()
	waitCallback(t, started, "onStart")
	a.handleToggle()
	waitCallback(t, stopped, "onStop cancel")
	if a.currentRecording() {
		t.Fatal("cancel during starting should clear recording")
	}

	// 录音中热键停止也应清 Finishable 并恢复托盘态。
	a.ShowOverlayAt("录音中", "请开始说话…", OverlayRecording, 0)
	a.handleToggle()
	waitCallback(t, started, "onStart recording")
	a.SetOverlayFinishable(true)
	a.handleToggle()
	waitCallback(t, stopped, "onStop recording")
	if a.currentRecording() || testOverlayState(a).Finishable {
		t.Fatalf("hotkey stop should clear recording/Finishable: rec=%v overlay=%+v", a.currentRecording(), testOverlayState(a))
	}
	if a.finishFromButton() {
		t.Fatal("finishFromButton should fail after hotkey stop")
	}
}
