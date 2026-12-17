//go:build windows

package tray

import "testing"

func TestSettingsTranslateRowLayoutAndHit(t *testing.T) {
	for _, dpi := range []int{96, 120, 144, 192} {
		s := &settingsState{dpi: dpi, page: settingsPageMain, audioCurrentIdx: -1}
		lay := s.layout()
		if lay.w <= 0 || lay.h <= 0 {
			t.Fatalf("dpi %d invalid size %dx%d", dpi, lay.w, lay.h)
		}
		if lay.translateToggle.Right <= lay.translateToggle.Left ||
			lay.translateToggle.Bottom <= lay.translateToggle.Top ||
			lay.translateDesc.Bottom <= lay.translateDesc.Top {
			t.Fatalf("dpi %d invalid translate layout: %+v", dpi, lay)
		}
		if !(lay.posResetBtn.Bottom <= lay.translateLbl.Top &&
			lay.translateLbl.Bottom <= lay.translateDesc.Top &&
			lay.translateDesc.Bottom <= lay.divider2Y &&
			lay.divider2Y < lay.langLbl.Top &&
			lay.langNote.Bottom <= lay.divider3Y &&
			lay.divider3Y < lay.audioTitle.Top &&
			lay.audioTitle.Bottom <= lay.dictMicRow.Top &&
			lay.dictMicRow.Bottom < lay.subAudioRow.Top &&
			lay.subAudioRow.Bottom <= lay.divider4Y &&
			lay.divider4Y < lay.autoLbl.Top &&
			lay.autoDesc.Bottom <= lay.divider5Y &&
			lay.divider5Y < lay.status.Top &&
			lay.status.Bottom < lay.doneBtn.Top &&
			lay.doneBtn.Bottom < lay.h) {
			t.Fatalf("dpi %d translate layout overlap/order issue: %+v", dpi, lay)
		}
		if lay.translateLbl.Right > lay.translateToggle.Left || lay.translateDesc.Right > lay.translateToggle.Left {
			t.Fatalf("dpi %d translate text overlaps toggle: %+v", dpi, lay)
		}
		if lay.translateToggle.Top < lay.translateLbl.Top || lay.translateToggle.Bottom > lay.translateDesc.Bottom {
			t.Fatalf("dpi %d translate toggle outside row: %+v", dpi, lay)
		}
		tcx := (lay.translateToggle.Left + lay.translateToggle.Right) / 2
		tcy := (lay.translateToggle.Top + lay.translateToggle.Bottom) / 2
		if got := s.hitTest(tcx, tcy); got != settingsHitTranslateToChinese {
			t.Fatalf("dpi %d hitTest translate toggle = %d, want %d", dpi, got, settingsHitTranslateToChinese)
		}
	}
}
