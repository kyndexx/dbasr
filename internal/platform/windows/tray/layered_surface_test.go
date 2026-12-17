//go:build windows

package tray

import (
	"testing"
	"unsafe"
)

func TestLayeredSurfaceEnsureBlitResizeRelease(t *testing.T) {
	var s layeredSurface
	if !s.ensure(32, 16) {
		t.Skip("GDI layered surface unavailable in this environment")
	}
	dc, bmp, bits := s.dc, s.bmp, s.bits
	if dc == 0 || bmp == 0 || bits == nil || s.w != 32 || s.h != 16 {
		t.Fatalf("unexpected initial surface state: %+v", s)
	}
	if len(s.pix) != 32*16*4 {
		t.Fatalf("pix len = %d, want %d", len(s.pix), 32*16*4)
	}

	// 相同尺寸重复 ensure 必须幂等，不重建 DC/位图/像素缓冲。
	s.pix[0] = 0xAB
	s.blit()
	if !s.ensure(32, 16) {
		t.Fatal("ensure same size returned false")
	}
	if s.dc != dc || s.bmp != bmp || s.bits != bits {
		t.Fatal("ensure same size recreated surface")
	}
	if len(s.pix) == 0 || s.pix[0] != 0xAB {
		t.Fatal("ensure same size lost pixel buffer contents")
	}
	if got := unsafe.Slice((*byte)(s.bits), 1)[0]; got != 0xAB {
		t.Fatalf("blit did not copy pix[0] to bitmap memory: %#x", got)
	}

	// 尺寸变化必须释放旧表面并重建为精确尺寸。
	if !s.ensure(64, 24) {
		t.Fatal("ensure resize returned false")
	}
	if s.dc == dc || s.bmp == bmp {
		t.Fatal("resize reused old DC/bitmap handles")
	}
	if s.w != 64 || s.h != 24 || len(s.pix) != 64*24*4 {
		t.Fatalf("resized surface = %dx%d len=%d", s.w, s.h, len(s.pix))
	}

	// release 幂等并清空全部状态。
	s.release()
	if s.dc != 0 || s.bmp != 0 || s.oldBmp != 0 || s.bits != nil || s.w != 0 || s.h != 0 || s.pix != nil {
		t.Fatalf("release left state behind: %+v", s)
	}
	s.release()
	if s.dc != 0 || s.bmp != 0 || s.pix != nil {
		t.Fatalf("second release changed state: %+v", s)
	}

	// 非正尺寸拒绝且不创建资源。
	for _, dim := range [][2]int32{{0, 10}, {10, 0}, {-3, 10}, {10, -3}} {
		if s.ensure(dim[0], dim[1]) {
			t.Fatalf("ensure(%d,%d) should fail", dim[0], dim[1])
		}
		if s.dc != 0 || s.bmp != 0 || s.bits != nil || s.pix != nil {
			t.Fatalf("failed ensure(%d,%d) left resources: %+v", dim[0], dim[1], s)
		}
	}

	// 空表面 upload 不尝试提交，也不访问未初始化 DC。
	if attempted, ok, err := s.upload(0, 0, 0, 255, 0); attempted || ok || err != nil {
		t.Fatalf("upload on released surface = (%v,%v,%v)", attempted, ok, err)
	}
}
