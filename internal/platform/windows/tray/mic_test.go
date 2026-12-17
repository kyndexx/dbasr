//go:build windows

package tray

import (
	"testing"

	"online_asr_go/internal/platform/windows/mic"
)

func TestMicDialogLayoutAndHitTest(t *testing.T) {
	d := &micDlgState{
		dpi:         96,
		hover:       micDlgHitNone,
		pressed:     micDlgHitNone,
		currentID:   mic.DefaultDeviceID,
		statusLevel: micDlgStatusNeutral,
		items: []micDlgItem{
			{id: mic.DefaultDeviceID, label: "系统默认（自动选择）"},
			{id: 1, label: "Microphone"},
			{id: 2, label: "USB Mic"},
		},
	}
	lay := d.layout()
	if lay.w <= 0 || lay.h <= 0 {
		t.Fatalf("invalid layout size %dx%d", lay.w, lay.h)
	}
	if !(lay.closeBtn.Left >= lay.title.Right && lay.closeBtn.Right <= lay.w) {
		t.Fatalf("close button overlaps title or window: close=%+v title=%+v w=%d", lay.closeBtn, lay.title, lay.w)
	}
	if !(lay.listTop > lay.curBox.Bottom) || !(lay.info.Top > lay.listTop) || !(lay.hint.Top >= lay.info.Bottom) || !(lay.hint.Bottom < lay.h) {
		t.Fatalf("layout sections out of order: %+v", lay)
	}

	r, ok := d.rowRect(lay, 1)
	if !ok {
		t.Fatal("rowRect(1) not visible")
	}
	if r.Top < lay.listTop || r.Bottom > lay.info.Top {
		t.Fatalf("row out of list bounds: %+v listTop=%d infoTop=%d", r, lay.listTop, lay.info.Top)
	}
	if got := d.hitTest(r.Left+2, r.Top+2); got != 1 {
		t.Fatalf("hitTest(row 1) = %d, want 1", got)
	}
	if got := d.hitTest(lay.closeBtn.Left+2, lay.closeBtn.Top+2); got != micDlgHitClose {
		t.Fatalf("hitTest(close) = %d, want %d", got, micDlgHitClose)
	}
	if got := d.hitTest(lay.curBox.Left+2, lay.curBox.Top+2); got != micDlgHitNone {
		t.Fatalf("hitTest(current box) = %d, want %d", got, micDlgHitNone)
	}

	if got := micDlgCurrentName(2, d.items); got != "USB Mic" {
		t.Fatalf("micDlgCurrentName(2) = %q", got)
	}
	if got := micDlgCurrentName(99, d.items); got != "设备不可用（ID 99）" {
		t.Fatalf("micDlgCurrentName(99) = %q", got)
	}
}

func TestMicDialogScrollSelection(t *testing.T) {
	d := &micDlgState{dpi: 96, hover: micDlgHitNone, pressed: micDlgHitNone}
	for i := 0; i < 12; i++ {
		d.items = append(d.items, micDlgItem{id: uint32(i), label: "mic"})
	}
	if got := d.visibleRowCount(); got != micDlgMaxVisibleRows {
		t.Fatalf("visibleRowCount() = %d, want %d", got, micDlgMaxVisibleRows)
	}
	if got := d.maxScroll(); got != 12-micDlgMaxVisibleRows {
		t.Fatalf("maxScroll() = %d, want %d", got, 12-micDlgMaxVisibleRows)
	}
	d.selected = 11
	d.ensureSelectedVisible()
	if d.scroll != d.maxScroll() {
		t.Fatalf("scroll = %d after selecting last item, want %d", d.scroll, d.maxScroll())
	}
	lay := d.layout()
	if _, ok := d.rowRect(lay, 11); !ok {
		t.Fatal("selected last item should be visible")
	}
	if _, ok := d.rowRect(lay, 0); ok {
		t.Fatal("first item should be scrolled out of view")
	}
	d.selected = 0
	d.ensureSelectedVisible()
	if d.scroll != 0 {
		t.Fatalf("scroll = %d after selecting first item, want 0", d.scroll)
	}
}
