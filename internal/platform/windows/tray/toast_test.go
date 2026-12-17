//go:build windows

package tray

import (
	"math"
	"testing"
)

func TestToastLayoutAcrossDPIs(t *testing.T) {
	for _, dpi := range []int{96, 120, 144, 192} {
		lay := toastLayoutFor(dpi)
		u := float64(dpi) / 96.0
		if lay.dpi != dpi {
			t.Fatalf("dpi %d: layout dpi = %d", dpi, lay.dpi)
		}
		wantShadow := toastScale(dpi, toastShadowLogical)
		wantCardW := toastScale(dpi, toastCardWidthLogical)
		wantCardH := toastScale(dpi, toastCardHeightLogical)
		if lay.shadowPad != wantShadow || lay.cardW != wantCardW || lay.cardH != wantCardH {
			t.Fatalf("dpi %d: unexpected card metrics %+v", dpi, lay)
		}
		if lay.winW != lay.cardW+2*lay.shadowPad || lay.winH != lay.cardH+2*lay.shadowPad {
			t.Fatalf("dpi %d: window %dx%d does not include shadow %d", dpi, lay.winW, lay.winH, lay.shadowPad)
		}
		if lay.winW <= 0 || lay.winH <= 0 || lay.textW <= 0 {
			t.Fatalf("dpi %d: invalid layout %+v", dpi, lay)
		}
		if lay.textLeft+lay.textW+lay.padRight != lay.shadowPad+lay.cardW {
			t.Fatalf("dpi %d: text area does not end at card content edge: %+v", dpi, lay)
		}
		// 最长固定文案 17 个中文字符，17px 字号下应能完整容纳。
		if float64(lay.textW) < 17*17*u {
			t.Fatalf("dpi %d: textW=%d too narrow for 17 CJK glyphs at %.2fpx", dpi, lay.textW, 17*u)
		}
		if math.Abs(lay.radius-30*u) > 1e-6 {
			t.Fatalf("dpi %d: radius = %.2f, want %.2f", dpi, lay.radius, 30*u)
		}
		if lay.borderW < 1 {
			t.Fatalf("dpi %d: borderW = %.2f, want >= 1", dpi, lay.borderW)
		}
		if math.Abs(lay.opacity-0.50) > 1e-9 {
			t.Fatalf("dpi %d: opacity = %.2f, want 0.50", dpi, lay.opacity)
		}
	}
}

func TestToastPositionWorkAreaVariants(t *testing.T) {
	works := []struct {
		name string
		work RECT
	}{
		{"bottom taskbar", RECT{0, 0, 1920, 1040}},
		{"left taskbar", RECT{48, 0, 1920, 1080}},
		{"right taskbar", RECT{0, 0, 1872, 1080}},
		{"top taskbar", RECT{0, 40, 1920, 1080}},
		{"secondary monitor offset", RECT{1920, 0, 3840, 1040}},
		{"small screen clamp", RECT{0, 0, 300, 60}},
	}
	for _, dpi := range []int{96, 120, 144, 192} {
		lay := toastLayoutFor(dpi)
		u := lay.unit
		margin := int32(float64(toastMarginLogical)*u + 0.5)
		for _, tc := range works {
			x, y := toastPosition(tc.work, lay, toastMarginLogical)
			wWork := tc.work.Right - tc.work.Left
			hWork := tc.work.Bottom - tc.work.Top
			if x < tc.work.Left || y < tc.work.Top {
				t.Fatalf("dpi %d %s: toast position (%d,%d) above/left of work %+v", dpi, tc.name, x, y, tc.work)
			}
			if wWork >= lay.winW && x+lay.winW > tc.work.Right {
				t.Fatalf("dpi %d %s: toast exceeds work right: x=%d w=%d workRight=%d", dpi, tc.name, x, lay.winW, tc.work.Right)
			}
			if hWork >= lay.winH && y+lay.winH > tc.work.Bottom {
				t.Fatalf("dpi %d %s: toast exceeds work bottom: y=%d h=%d workBottom=%d", dpi, tc.name, y, lay.winH, tc.work.Bottom)
			}
			if wWork >= lay.winW && hWork >= lay.winH {
				cardRight := x + lay.shadowPad + lay.cardW
				cardBottom := y + lay.shadowPad + lay.cardH
				if cardRight != tc.work.Right-margin || cardBottom != tc.work.Bottom-margin {
					t.Fatalf("dpi %d %s: visual card right/bottom = (%d,%d), want (%d,%d)", dpi, tc.name, cardRight, cardBottom, tc.work.Right-margin, tc.work.Bottom-margin)
				}
				// 窗口（含阴影）也必须完全落在工作区内。
				if x+lay.winW > tc.work.Right || y+lay.winH > tc.work.Bottom {
					t.Fatalf("dpi %d %s: window with shadow exceeds work area", dpi, tc.name)
				}
			} else if x != tc.work.Left || y != tc.work.Top {
				t.Fatalf("dpi %d %s: small work area should clamp to origin, got (%d,%d)", dpi, tc.name, x, y)
			}
		}
	}
}

func TestClipboardToastTextMappings(t *testing.T) {
	cases := []struct {
		reason string
		want   string
	}{
		{"", "当前内容已复制到剪贴板"},
		{"  ", "当前内容已复制到剪贴板"},
		{InputFailWindowChanged, "窗口已切换，当前内容已复制到剪贴板"},
		{InputFailPaste, "无法粘贴，当前内容已复制到剪贴板"},
		{" " + InputFailWindowChanged + " ", "窗口已切换，当前内容已复制到剪贴板"},
		{"其他原因", "当前内容已复制到剪贴板"},
	}
	for _, tc := range cases {
		if got := clipboardToastText(tc.reason); got != tc.want {
			t.Fatalf("clipboardToastText(%q) = %q, want %q", tc.reason, got, tc.want)
		}
	}
}

func toastRegionAvgRGB(pix []byte, winW int, x0, x1, y0, y1 int) (r, g, b float64) {
	n := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			idx := (y*winW + x) * 4
			b += float64(pix[idx])
			g += float64(pix[idx+1])
			r += float64(pix[idx+2])
			n++
		}
	}
	if n == 0 {
		return 0, 0, 0
	}
	return r / float64(n), g / float64(n), b / float64(n)
}

func TestCompositeToastPixelsAndLevelAccent(t *testing.T) {
	lay := toastLayoutFor(96)
	winW, winH := int(lay.winW), int(lay.winH)
	pix := make([]byte, winW*winH*4)

	mask := &textMask{w: 34, h: 18, a: make([]byte, 34*18)}
	for i := range mask.a {
		mask.a[i] = 200
	}
	shadow := makeShadowMask(mask, 1, 1)
	if err := compositeToast(pix, lay, OverlaySuccess, mask, shadow); err != nil {
		t.Fatalf("compositeToast valid surface: %v", err)
	}
	if a := pix[3]; a != 0 {
		t.Fatalf("window top-left corner alpha = %d, want 0", a)
	}
	cornerIdx := ((int(lay.shadowPad)+1)*winW + (int(lay.shadowPad) + 1)) * 4
	if a := pix[cornerIdx+3]; a != 0 {
		t.Fatalf("rounded card corner alpha = %d, want 0", a)
	}
	centerIdx := ((int(lay.shadowPad+lay.cardH/2))*winW + int(lay.shadowPad+lay.cardW/2)) * 4
	if a := pix[centerIdx+3]; a < 80 {
		t.Fatalf("card center alpha = %d, want opaque glass", a)
	}

	// 左侧状态图标区域应按级别呈现对应强调色。
	indCX := float64(lay.shadowPad+lay.padLeft) + float64(lay.indW)/2
	cy := float64(lay.shadowPad) + float64(lay.cardH)/2
	half := int(math.Round(10 * lay.unit))
	x0 := int(math.Round(indCX)) - half
	x1 := int(math.Round(indCX)) + half
	y0 := int(math.Round(cy)) - half
	y1 := int(math.Round(cy)) + half

	okPix := make([]byte, winW*winH*4)
	if err := compositeToast(okPix, lay, OverlaySuccess, nil, nil); err != nil {
		t.Fatalf("composite success: %v", err)
	}
	r, g, b := toastRegionAvgRGB(okPix, winW, x0, x1, y0, y1)
	if !(g > r && g > b) {
		t.Fatalf("success glyph region not green-tinted: R=%.1f G=%.1f B=%.1f", r, g, b)
	}

	errPix := make([]byte, winW*winH*4)
	if err := compositeToast(errPix, lay, OverlayError, nil, nil); err != nil {
		t.Fatalf("composite error: %v", err)
	}
	r, g, b = toastRegionAvgRGB(errPix, winW, x0, x1, y0, y1)
	if !(r > g) {
		t.Fatalf("error glyph region not red-tinted: R=%.1f G=%.1f B=%.1f", r, g, b)
	}

	warnPix := make([]byte, winW*winH*4)
	if err := compositeToast(warnPix, lay, OverlayWarning, nil, nil); err != nil {
		t.Fatalf("composite warning: %v", err)
	}
	r, g, b = toastRegionAvgRGB(warnPix, winW, x0, x1, y0, y1)
	if !(r > b && g > b) {
		t.Fatalf("warning glyph region not amber-tinted: R=%.1f G=%.1f B=%.1f", r, g, b)
	}
}

func TestCompositeToastRejectsWrongBufferLength(t *testing.T) {
	lay := toastLayoutFor(120)
	pix := make([]byte, int(lay.winW)*int(lay.winH)*4-4)
	if err := compositeToast(pix, lay, OverlaySuccess, nil, nil); err == nil {
		t.Fatal("compositeToast should reject wrong buffer length")
	}
	if err := compositeToast(nil, toastLayoutFor(96), OverlayWarning, nil, nil); err == nil {
		t.Fatal("compositeToast should reject nil buffer")
	}
}

func TestToastQueueGenerationAndReplacement(t *testing.T) {
	// 基本入队/消费，重复消费同一 generation 必须失败。
	var q toastQueue
	gen1, req1 := q.enqueue(toastRequest{text: "A", level: OverlayWarning, anchor: 11})
	if gen1 != 1 || req1.gen != 1 {
		t.Fatalf("first enqueue gen = %d req.gen = %d, want 1", gen1, req1.gen)
	}
	got, ok := q.acceptUpdate(gen1)
	if !ok || got.text != "A" || got.gen != gen1 {
		t.Fatalf("acceptUpdate(gen1) = %+v,%v", got, ok)
	}
	if _, ok := q.acceptUpdate(gen1); ok {
		t.Fatal("consumed update generation must not be accepted twice")
	}

	// 连续 show：pending 覆盖为最新请求，旧 generation 的 update 必须拒绝，不能把旧内容显示出来。
	genA, _ := q.enqueue(toastRequest{text: "A", level: OverlayWarning})
	genB, _ := q.enqueue(toastRequest{text: "B", level: OverlaySuccess})
	if genB <= genA {
		t.Fatalf("generation did not increase: A=%d B=%d", genA, genB)
	}
	if got, ok := q.acceptUpdate(genA); ok {
		t.Fatalf("stale update genA accepted with %+v", got)
	}
	got, ok = q.acceptUpdate(genB)
	if !ok || got.text != "B" || got.level != OverlaySuccess {
		t.Fatalf("latest update not accepted/coalesced: %+v,%v", got, ok)
	}

	// dismiss 后旧 update 不能复活 Toast。
	genC, _ := q.enqueue(toastRequest{text: "C"})
	genDismiss := q.dismiss()
	if genDismiss <= genC {
		t.Fatalf("dismiss generation did not increase: C=%d dismiss=%d", genC, genDismiss)
	}
	if got, ok := q.acceptUpdate(genC); ok {
		t.Fatalf("update queued before dismiss resurrected toast: %+v", got)
	}
	if !q.acceptDismiss(genDismiss) {
		t.Fatal("current dismiss generation should be accepted")
	}
	if q.acceptDismiss(genDismiss) {
		t.Fatal("dismiss generation must not be accepted twice")
	}

	// dismiss 后新的 show 使用新 generation；旧 dismiss 不能误伤新 Toast。
	genOld, _ := q.enqueue(toastRequest{text: "old"})
	genStaleDismiss := q.dismiss()
	genNew, _ := q.enqueue(toastRequest{text: "new"})
	if _, ok := q.acceptUpdate(genOld); ok {
		t.Fatal("stale pre-dismiss update accepted after new show")
	}
	if q.acceptDismiss(genStaleDismiss) {
		t.Fatal("stale dismiss accepted after newer show")
	}
	got, ok = q.acceptUpdate(genNew)
	if !ok || got.text != "new" {
		t.Fatalf("new show after dismiss not accepted: %+v,%v", got, ok)
	}
}

func TestToastUnavailableBeforeWindow(t *testing.T) {
	a := NewApp()
	if a.ToastAvailable() {
		t.Fatal("ToastAvailable should be false before window creation")
	}
	if a.ShowClipboardToast(InputFailPaste, 0) {
		t.Fatal("ShowClipboardToast should return false when toast window unavailable")
	}
	a.ShowStartupToast() // 不得 panic
	a.DismissToast()
}

func TestRenderToastTextMaskOwnRenderer(t *testing.T) {
	lay := toastLayoutFor(96)
	mask, shadow := renderToastTextMask(96, 0, toastStartupText, lay.textW)
	if mask == nil || shadow == nil {
		t.Skip("GDI/GDI+ text mask rendering unavailable in this environment")
	}
	if mask.w <= 0 || mask.h <= 0 || len(mask.a) != mask.w*mask.h {
		t.Fatalf("invalid startup mask: %+v", mask)
	}
	var nonZero int
	for _, v := range mask.a {
		if v != 0 {
			nonZero++
		}
	}
	if nonZero == 0 {
		t.Fatal("startup mask has no ink coverage")
	}
	if mask.h > int(lay.cardH) {
		t.Fatalf("startup mask height %d exceeds toast card height %d", mask.h, lay.cardH)
	}

	// 固定文案在支持的 DPI 下都应完整落在文本区域内。
	for _, dpi := range []int{96, 120, 144, 192} {
		l := toastLayoutFor(dpi)
		for _, text := range []string{toastStartupText, clipboardToastText(InputFailWindowChanged), clipboardToastText(InputFailPaste)} {
			m, _ := renderToastTextMask(dpi, 0, text, l.textW)
			if m == nil {
				t.Skipf("text mask renderer unavailable at dpi %d", dpi)
			}
			if m.w > int(l.textW) {
				t.Fatalf("dpi %d mask for %q width %d exceeds text area %d", dpi, text, m.w, l.textW)
			}
		}
	}

	// 超长文本必须按最大宽度省略，而不是生成超出卡片宽度的 mask。
	longMask, _ := renderToastTextMask(144, 0, "窗口已切换，当前内容已复制到剪贴板，这是一段故意加长用于验证省略号截断的测试文案", toastLayoutFor(144).textW)
	if longMask != nil {
		if longMask.w > int(toastLayoutFor(144).textW) {
			t.Fatalf("truncated mask width %d exceeds text area %d", longMask.w, toastLayoutFor(144).textW)
		}
	}
}
