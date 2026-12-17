//go:build windows

package tray

import "unsafe"

// layeredSurface 封装分层面板共用的 32bpp 预乘 alpha 顶层 DIB 表面。
// 仅 UI 线程访问；各窗口拥有独立实例，不跨窗口共享 DC/位图。
type layeredSurface struct {
	dc, bmp, oldBmp uintptr
	bits            unsafe.Pointer
	w, h            int32
	pix             []byte
}

func (s *layeredSurface) ensure(w, h int32) bool {
	if w <= 0 || h <= 0 {
		return false
	}
	if s.dc != 0 && s.bmp != 0 && s.bits != nil && s.w == w && s.h == h {
		return true
	}
	s.release()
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
	s.dc = dc
	s.bmp = bmp
	s.oldBmp = old
	s.bits = bits
	s.w = w
	s.h = h
	s.pix = make([]byte, int(w)*int(h)*4)
	return true
}

func (s *layeredSurface) release() {
	if s.dc != 0 {
		if s.oldBmp != 0 {
			procSelectObject.Call(s.dc, s.oldBmp)
			s.oldBmp = 0
		}
		if s.bmp != 0 {
			procDeleteObject.Call(s.bmp)
			s.bmp = 0
		}
		procDeleteDC.Call(s.dc)
		s.dc = 0
	} else if s.bmp != 0 {
		procDeleteObject.Call(s.bmp)
		s.bmp = 0
	}
	s.bits = nil
	s.w = 0
	s.h = 0
	s.pix = nil
}

// blit 将合成后的像素缓冲复制到 DIB 位图内存。
func (s *layeredSurface) blit() {
	if s.bits == nil || len(s.pix) == 0 {
		return
	}
	dst := unsafe.Slice((*byte)(s.bits), len(s.pix))
	copy(dst, s.pix)
}

// upload 通过 UpdateLayeredWindow 提交表面。attempted=false 表示未取到屏幕 DC（调用方静默返回）；
// ok=false 表示提交失败，err 为 Win32 调用返回的错误，由调用方决定一次性告警文案。
func (s *layeredSurface) upload(hwnd uintptr, x, y int32, alpha byte, slideOffset int32) (attempted, ok bool, err error) {
	if s.dc == 0 {
		return false, false, nil
	}
	hdcScreen, _, _ := procGetDC.Call(0)
	if hdcScreen == 0 {
		return false, false, nil
	}
	size := SIZE{Cx: s.w, Cy: s.h}
	srcPt := POINT{X: 0, Y: 0}
	dstPt := POINT{X: x, Y: y + slideOffset}
	blend := BLENDFUNCTION{
		BlendOp:             AC_SRC_OVER,
		BlendFlags:          0,
		SourceConstantAlpha: alpha,
		AlphaFormat:         AC_SRC_ALPHA,
	}
	r, _, callErr := procUpdateLayeredWindow.Call(
		hwnd,
		hdcScreen,
		uintptr(unsafe.Pointer(&dstPt)),
		uintptr(unsafe.Pointer(&size)),
		s.dc,
		uintptr(unsafe.Pointer(&srcPt)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ULW_ALPHA,
	)
	procReleaseDC.Call(0, hdcScreen)
	if r == 0 {
		return true, false, callErr
	}
	return true, true, nil
}
