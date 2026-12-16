package tray

import (
	"fmt"
	"testing"
)

func TestSettingsMainLayoutAndAudioRows(t *testing.T) {
	for _, dpi := range []int{96, 120, 144, 192} {
		s := &settingsState{dpi: dpi, page: settingsPageMain, audioCurrentIdx: -1}
		lay := s.layout()
		if lay.w <= 0 || lay.h <= 0 {
			t.Fatalf("dpi %d invalid size %dx%d", dpi, lay.w, lay.h)
		}
		if !(lay.title.Bottom <= lay.dictHotkeyLbl.Top &&
			lay.hint.Bottom <= lay.divider1Y &&
			lay.divider1Y < lay.subTitle.Top &&
			lay.posResetBtn.Bottom <= lay.divider2Y &&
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
			t.Fatalf("dpi %d main layout overlap/order issue: %+v", dpi, lay)
		}
		if !settingsContains(lay.dictMicRow, (lay.dictMicRow.Left+lay.dictMicRow.Right)/2, (lay.dictMicRow.Top+lay.dictMicRow.Bottom)/2) {
			t.Fatalf("dpi %d dict mic row center not inside row", dpi)
		}
		if got := s.hitTest((lay.dictMicRow.Left+lay.dictMicRow.Right)/2, (lay.dictMicRow.Top+lay.dictMicRow.Bottom)/2); got != settingsHitDictMicRow {
			t.Fatalf("dpi %d hitTest dict mic row = %d, want %d", dpi, got, settingsHitDictMicRow)
		}
		if got := s.hitTest((lay.subAudioRow.Left+lay.subAudioRow.Right)/2, (lay.subAudioRow.Top+lay.subAudioRow.Bottom)/2); got != settingsHitSubAudioRow {
			t.Fatalf("dpi %d hitTest subtitle audio row = %d, want %d", dpi, got, settingsHitSubAudioRow)
		}
	}
}

func TestSettingsAudioSubpageLayoutAndNavigation(t *testing.T) {
	for _, dpi := range []int{96, 144} {
		s := &settingsState{dpi: dpi, page: settingsPageSubtitleAudio, audioCurrentIdx: 0}
		for i := 0; i < 15; i++ {
			s.audioItems = append(s.audioItems, settingsAudioOption{label: fmt.Sprintf("option %d", i)})
		}
		lay := s.audioLayout()
		if !(lay.title.Left > lay.backBtn.Right &&
			lay.backBtn.Bottom < lay.heading.Top &&
			lay.current.Bottom < lay.listTop &&
			lay.hint.Bottom < lay.h) {
			t.Fatalf("dpi %d subpage layout issue: %+v", dpi, lay)
		}
		s.audioSelected = 13
		s.ensureAudioSelectedVisible()
		if s.audioScroll != 4 {
			t.Fatalf("dpi %d scroll = %d, want 4", dpi, s.audioScroll)
		}
		last, ok := s.audioRowRect(lay, 13)
		if !ok || last.Bottom > lay.info.Top {
			t.Fatalf("dpi %d last visible row = %+v ok=%v infoTop=%d", dpi, last, ok, lay.info.Top)
		}
		if _, ok := s.audioRowRect(lay, 3); ok {
			t.Fatalf("dpi %d row 3 should be scrolled out of view", dpi)
		}
		if got := s.hitTest(last.Left+2, last.Top+2); got != settingsHitSubItemBase+13 {
			t.Fatalf("dpi %d hitTest subpage row = %d, want %d", dpi, got, settingsHitSubItemBase+13)
		}
		if got := s.hitTest((lay.backBtn.Left+lay.backBtn.Right)/2, (lay.backBtn.Top+lay.backBtn.Bottom)/2); got != settingsHitBack {
			t.Fatalf("dpi %d hitTest back = %d, want %d", dpi, got, settingsHitBack)
		}
		if got := s.hitTest((lay.closeBtn.Left+lay.closeBtn.Right)/2, (lay.closeBtn.Top+lay.closeBtn.Bottom)/2); got != settingsHitClose {
			t.Fatalf("dpi %d hitTest close = %d, want %d", dpi, got, settingsHitClose)
		}

		s.handleAudioPageKey(settingsVKNavHome, 0)
		if s.audioSelected != 0 || s.audioScroll != 0 {
			t.Fatalf("dpi %d Home selected=%d scroll=%d", dpi, s.audioSelected, s.audioScroll)
		}
		s.handleAudioPageKey(settingsVKNavNext, 0)
		if s.audioSelected != 10 {
			t.Fatalf("dpi %d PageDown selected=%d, want 10", dpi, s.audioSelected)
		}
		s.handleAudioPageKey(settingsVKNavPrior, 0)
		if s.audioSelected != 0 {
			t.Fatalf("dpi %d PageUp selected=%d, want 0", dpi, s.audioSelected)
		}
		s.handleAudioPageKey(settingsVKNavEnd, 0)
		if s.audioSelected != 14 || s.audioScroll != 5 {
			t.Fatalf("dpi %d End selected=%d scroll=%d, want 14/5", dpi, s.audioSelected, s.audioScroll)
		}
		s.handleAudioWheel(-120)
		if s.audioScroll != 5 {
			t.Fatalf("dpi %d wheel down at max scroll = %d, want 5", dpi, s.audioScroll)
		}
		s.handleAudioWheel(120)
		if s.audioScroll != 4 {
			t.Fatalf("dpi %d wheel up scroll = %d, want 4", dpi, s.audioScroll)
		}
		s.handleAudioPageKey(settingsVKEscape, 0)
		if s.page != settingsPageMain || len(s.audioItems) != 0 {
			t.Fatalf("dpi %d Esc page=%d items=%d, want main/empty", dpi, s.page, len(s.audioItems))
		}
	}
}
