//go:build windows

package tray

import (
	"fmt"
	"log"
	"math"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"online_asr_go/internal/core/config"
)

// GDI+ 扁平 API（仅用于矢量抗锯齿文字渲染，全部参数均为整数/指针，避免浮点参数寄存器问题）
var (
	gdiplusDLL                   = syscall.NewLazyDLL("gdiplus.dll")
	procGdiplusStartup           = gdiplusDLL.NewProc("GdiplusStartup")
	procGdipCreateFromHDC        = gdiplusDLL.NewProc("GdipCreateFromHDC")
	procGdipDeleteGraphics       = gdiplusDLL.NewProc("GdipDeleteGraphics")
	procGdipGraphicsClear        = gdiplusDLL.NewProc("GdipGraphicsClear")
	procGdipCreateFontFromDC     = gdiplusDLL.NewProc("GdipCreateFontFromDC")
	procGdipDeleteFont           = gdiplusDLL.NewProc("GdipDeleteFont")
	procGdipCreateStringFormat   = gdiplusDLL.NewProc("GdipCreateStringFormat")
	procGdipDeleteStringFormat   = gdiplusDLL.NewProc("GdipDeleteStringFormat")
	procGdipCreateSolidFill      = gdiplusDLL.NewProc("GdipCreateSolidFill")
	procGdipDeleteBrush          = gdiplusDLL.NewProc("GdipDeleteBrush")
	procGdipSetTextRenderingHint = gdiplusDLL.NewProc("GdipSetTextRenderingHint")
	procGdipDrawString           = gdiplusDLL.NewProc("GdipDrawString")
	procGdipMeasureString        = gdiplusDLL.NewProc("GdipMeasureString")

	gdipOnce  sync.Once
	gdipToken uintptr
	gdipReady bool
)

type gdiplusStartupInput struct {
	GdiplusVersion           uint32
	DebugEventCallback       uintptr
	SuppressBackgroundThread int32
	SuppressExternalCodecs   int32
}

type gdiplusRectF struct {
	X, Y, W, H float32
}

func ensureGdiplus() bool {
	gdipOnce.Do(func() {
		if err := gdiplusDLL.Load(); err != nil {
			log.Printf("[OVERLAY] gdiplus unavailable: %v", err)
			return
		}
		input := gdiplusStartupInput{GdiplusVersion: 1}
		status, _, _ := procGdiplusStartup.Call(
			uintptr(unsafe.Pointer(&gdipToken)),
			uintptr(unsafe.Pointer(&input)),
			0,
		)
		if int32(status) != 0 {
			log.Printf("[OVERLAY] GdiplusStartup failed: %d", int32(status))
			return
		}
		gdipReady = true
	})
	return gdipReady
}

// drawMaskTextGdip 用 GDI+ 矢量轮廓抗锯齿渲染文字到当前 32bpp DIB。
// 调用前 HDC 中需已选择目标字体；失败返回 false 由 GDI DrawTextW 兜底。
func drawMaskTextGdip(hdc uintptr, text string, rw, rh int, single bool) bool {
	if hdc == 0 || rw <= 0 || rh <= 0 || !ensureGdiplus() {
		return false
	}
	u := utf16Units(text)
	if len(u) == 0 {
		return true
	}

	var gfx uintptr
	if st, _, _ := procGdipCreateFromHDC.Call(hdc, uintptr(unsafe.Pointer(&gfx))); int32(st) != 0 || gfx == 0 {
		return false
	}
	defer procGdipDeleteGraphics.Call(gfx)

	// TextRenderingHintAntiAlias = 4（灰度矢量抗锯齿，避免 ClearType 彩边和 GDI 点阵锯齿）
	procGdipSetTextRenderingHint.Call(gfx, 4)
	procGdipGraphicsClear.Call(gfx, 0xFF000000)

	var gpFont uintptr
	if st, _, _ := procGdipCreateFontFromDC.Call(hdc, uintptr(unsafe.Pointer(&gpFont))); int32(st) != 0 || gpFont == 0 {
		return false
	}
	defer procGdipDeleteFont.Call(gpFont)

	var attrs uintptr
	if single {
		attrs = 0x1000 // StringFormatFlagsNoWrap
	}
	var format uintptr
	if st, _, _ := procGdipCreateStringFormat.Call(attrs, 0, uintptr(unsafe.Pointer(&format))); int32(st) != 0 || format == 0 {
		return false
	}
	defer procGdipDeleteStringFormat.Call(format)

	var brush uintptr
	if st, _, _ := procGdipCreateSolidFill.Call(0xFFFFFFFF, uintptr(unsafe.Pointer(&brush))); int32(st) != 0 || brush == 0 {
		return false
	}
	defer procGdipDeleteBrush.Call(brush)

	layout := gdiplusRectF{X: 0, Y: 0, W: float32(rw), H: float32(rh)}
	st, _, _ := procGdipDrawString.Call(
		gfx,
		uintptr(unsafe.Pointer(&u[0])),
		uintptr(len(u)),
		gpFont,
		uintptr(unsafe.Pointer(&layout)),
		format,
		brush,
	)
	return int32(st) == 0
}

// measureMaskTextGdip 用与绘制相同的 GDI+ 字体/StringFormat 测量文字所需尺寸，
// 避免继续沿用 GDI 度量导致 GDI+ 最后一两个字符被布局矩形裁掉。
func measureMaskTextGdip(hdc uintptr, text string, layoutW float32, single bool) (float32, float32, bool) {
	if hdc == 0 || layoutW <= 0 || !ensureGdiplus() {
		return 0, 0, false
	}
	u := utf16Units(text)
	if len(u) == 0 {
		return 0, 0, false
	}
	var gfx uintptr
	if st, _, _ := procGdipCreateFromHDC.Call(hdc, uintptr(unsafe.Pointer(&gfx))); int32(st) != 0 || gfx == 0 {
		return 0, 0, false
	}
	defer procGdipDeleteGraphics.Call(gfx)

	var gpFont uintptr
	if st, _, _ := procGdipCreateFontFromDC.Call(hdc, uintptr(unsafe.Pointer(&gpFont))); int32(st) != 0 || gpFont == 0 {
		return 0, 0, false
	}
	defer procGdipDeleteFont.Call(gpFont)

	var attrs uintptr
	if single {
		attrs = 0x1000 // StringFormatFlagsNoWrap
	}
	var format uintptr
	if st, _, _ := procGdipCreateStringFormat.Call(attrs, 0, uintptr(unsafe.Pointer(&format))); int32(st) != 0 || format == 0 {
		return 0, 0, false
	}
	defer procGdipDeleteStringFormat.Call(format)

	layout := gdiplusRectF{X: 0, Y: 0, W: layoutW, H: 8192}
	var box gdiplusRectF
	var fitted int32
	var lines int32
	st, _, _ := procGdipMeasureString.Call(
		gfx,
		uintptr(unsafe.Pointer(&u[0])),
		uintptr(len(u)),
		gpFont,
		uintptr(unsafe.Pointer(&layout)),
		format,
		uintptr(unsafe.Pointer(&box)),
		uintptr(unsafe.Pointer(&fitted)),
		uintptr(unsafe.Pointer(&lines)),
	)
	if int32(st) != 0 || box.W <= 0 || box.H <= 0 {
		return 0, 0, false
	}
	return box.W, box.H, true
}

// —— Win32 结构（用于分层窗口与像素合成） ——

type SIZE struct{ Cx, Cy int32 }

type BLENDFUNCTION struct {
	BlendOp             byte
	BlendFlags          byte
	SourceConstantAlpha byte
	AlphaFormat         byte
}

type BITMAPINFOHEADER struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type BITMAPINFO struct {
	Header BITMAPINFOHEADER
	Colors [1]uint32
}

// —— 布局与缓存 ——

type overlayLayout struct {
	dpi          int
	unit         float64
	shadowPad    int32
	cardW        int32
	winW         int32
	winH         int32
	compactH     float64
	maxCardH     float64
	padV         int32
	padLeft      int32
	indW         int32
	textLeft     int32
	textRight    int32
	textW        int32
	rightEdge    int32
	rightSlotW   int32
	radius       float64
	borderW      float64
	lineH        int32
	barW         float64
	barGap       float64
	barMaxH      float64
	subtitle     bool
	fontSize     int
	lines        int
	cardWLogical int32
	opacity      float64
	headerH      int32
	headerGap    int32

	finishable    bool
	finishBtn     RECT
	finishBtnGap  int32
	finishCenterY float64
}

type textMask struct {
	w, h int
	a    []byte // 0..255 coverage
}

type cachedMask struct {
	mask   *textMask
	shadow *textMask
}

// 细粒度磨砂颗粒（固定伪随机纹理），让半透明底板更有玻璃磨砂质感并消除色带。
var glassNoise = func() [64 * 64]float64 {
	var t [64 * 64]float64
	seed := uint32(0x9E3779B9)
	for i := range t {
		seed = seed*1664525 + 1013904223
		t[i] = float64((seed>>16)&0xFFFF)/65535.0 - 0.5
	}
	return t
}()

func (a *App) overlayLayoutFor(subtitle, finishable bool) overlayLayout {
	fontSize := config.SubtitleDefaultFontSize
	lines := config.SubtitleDefaultLines
	cardWLogical := int32(config.SubtitleDefaultWidth)
	opacity := float64(config.SubtitleDefaultOpacity) / 100.0
	if subtitle {
		cfg := a.subtitleConfig()
		fontSize = cfg.FontSize
		if fontSize < config.SubtitleMinFontSize || fontSize > config.SubtitleMaxFontSize {
			fontSize = config.SubtitleDefaultFontSize
		}
		lines = cfg.Lines
		if lines < config.SubtitleMinLines || lines > config.SubtitleMaxLines {
			lines = config.SubtitleDefaultLines
		}
		cardWLogical = int32(cfg.Width)
		if cardWLogical < config.SubtitleMinWidth || cardWLogical > config.SubtitleMaxWidth {
			cardWLogical = config.SubtitleDefaultWidth
		}
		opacity = float64(cfg.Opacity) / 100.0
		if opacity < float64(config.SubtitleMinOpacity)/100.0 || opacity > float64(config.SubtitleMaxOpacity)/100.0 {
			opacity = float64(config.SubtitleDefaultOpacity) / 100.0
		}
	} else {
		opacity = 0.5
	}
	finish := finishable && !subtitle
	if a.layoutCacheValid && a.layoutCache.dpi == a.dpi && a.layoutCache.subtitle == subtitle &&
		a.layoutCache.finishable == finish &&
		a.layoutCache.fontSize == fontSize && a.layoutCache.lines == lines &&
		a.layoutCache.cardWLogical == cardWLogical && a.layoutCache.opacity == clamp01(opacity) {
		return a.layoutCache
	}
	u := float64(a.dpi) / 96.0
	if u <= 0 {
		u = 1
	}
	shadowPad := a.scale(14)
	cardW := a.scale(cardWLogical)
	padV := a.scale(16)
	padLeft := a.scale(24)
	padRight := a.scale(20)
	indW := a.scale(27)
	textGap := a.scale(12)
	rightSlotW := a.scale(78)
	rightGap := a.scale(10)
	if subtitle {
		rightSlotW = 0
		rightGap = 0
		padV = a.scale(14)
	}
	if finish {
		rightSlotW = a.scale(64)
		rightGap = a.scale(8)
	}
	rightEdge := shadowPad + cardW - padRight
	textLeft := shadowPad + padLeft + indW + textGap
	textRight := rightEdge - rightSlotW - rightGap
	var lineH int32
	if subtitle {
		lineH = a.measureLineHeightFor(a.hwndSubFont)
		if lineH <= 0 {
			lineH = int32(math.Round(float64(fontSize) * 1.588 * u))
		}
	} else {
		lineH = a.measureLineHeightFor(a.hwndFont)
		if lineH <= 0 {
			lineH = int32(math.Round(27 * u))
		}
	}
	headerH := int32(0)
	headerGap := int32(0)
	var compactH, maxCardH float64
	if subtitle {
		headerH = a.measureLineHeightFor(a.hwndStatusFont)
		if headerH <= 0 {
			headerH = int32(math.Round(15 * u))
		}
		headerGap = a.scale(3)
		base := float64(2*padV + headerH + headerGap)
		compactH = math.Max(60*u, base+float64(lineH))
		maxCardH = base + float64(lineH)*float64(lines)
	} else {
		compactH = math.Max(60*u, float64(lineH)+float64(2*padV))
		maxTextH := float64(lineH) * 2
		maxCardH = maxTextH + float64(2*padV)
	}
	winW := cardW + 2*shadowPad
	winH := int32(math.Ceil(maxCardH)) + 2*shadowPad
	finishBtnGap := int32(0)
	finishCenterY := 0.0
	var finishBtn RECT
	if finish {
		btnW := a.scale(72)
		btnH := a.scale(36)
		finishBtnGap = a.scale(8)
		cardBottom := winH - shadowPad
		finishCenterY = float64(cardBottom) - compactH/2
		btnTop := int32(math.Round(finishCenterY - float64(btnH)/2))
		finishBtn = RECT{
			Left:   rightEdge - btnW,
			Top:    btnTop,
			Right:  rightEdge,
			Bottom: btnTop + btnH,
		}
		textRight = finishBtn.Left - finishBtnGap - rightSlotW - rightGap
	}
	lay := overlayLayout{
		dpi:          a.dpi,
		unit:         u,
		shadowPad:    shadowPad,
		cardW:        cardW,
		winW:         winW,
		winH:         winH,
		compactH:     compactH,
		maxCardH:     maxCardH,
		padV:         padV,
		padLeft:      padLeft,
		indW:         indW,
		textLeft:     textLeft,
		textRight:    textRight,
		textW:        textRight - textLeft,
		rightEdge:    rightEdge,
		rightSlotW:   rightSlotW,
		radius:       30 * u,
		borderW:      math.Max(1, 1.1*u),
		lineH:        lineH,
		barW:         3 * u,
		barGap:       3 * u,
		barMaxH:      22 * u,
		subtitle:     subtitle,
		fontSize:     fontSize,
		lines:        lines,
		cardWLogical: cardWLogical,
		opacity:      clamp01(opacity),
		headerH:      headerH,
		headerGap:    headerGap,

		finishable:    finish,
		finishBtn:     finishBtn,
		finishBtnGap:  finishBtnGap,
		finishCenterY: finishCenterY,
	}
	a.layoutCache = lay
	a.layoutCacheValid = true
	return lay
}

// —— 字体与测量 ——

func (a *App) ensureMeasureDC() uintptr {
	if a.measureDC == 0 {
		a.measureDC, _, _ = procCreateCompatibleDC.Call(0)
	}
	return a.measureDC
}

func (a *App) measureTextRect(font uintptr, text string, width int32, flags uintptr) RECT {
	var r RECT
	if font == 0 || text == "" {
		return r
	}
	dc := a.ensureMeasureDC()
	if dc == 0 {
		return r
	}
	u := utf16Units(text)
	if len(u) == 0 {
		return r
	}
	old, _, _ := procSelectObject.Call(dc, font)
	r = RECT{Left: 0, Top: 0, Right: width, Bottom: 0}
	procDrawTextW.Call(dc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), uintptr(unsafe.Pointer(&r)), flags|DT_CALCRECT|DT_NOPREFIX)
	if old != 0 {
		procSelectObject.Call(dc, old)
	}
	return r
}

func (a *App) measureLineHeightFor(font uintptr) int32 {
	if font == 0 {
		return 0
	}
	r := a.measureTextRect(font, "国Ag", 0, DT_LEFT|DT_SINGLELINE|DT_NOPREFIX)
	return r.Bottom - r.Top
}

func (a *App) measureLineHeight() int32 {
	return a.measureLineHeightFor(a.hwndFont)
}

func createUIFont(height int32, weight, charset uintptr, face *uint16) uintptr {
	f, _, _ := procCreateFontW.Call(
		uintptr(height), 0, 0, 0, weight, 0, 0, 0,
		charset, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)),
	)
	return f
}

func (a *App) deleteFonts() {
	for _, p := range []*uintptr{&a.hwndFont, &a.hwndSubFont, &a.hwndHintFont, &a.hwndStatusFont, &a.hwndTimeFont, &a.hwndBtnFont} {
		if *p != 0 {
			procDeleteObject.Call(*p)
			*p = 0
		}
	}
	a.subFontSize = 0
}

func (a *App) recreateFonts() {
	a.deleteFonts()
	a.clearOverlayCaches()
	face := utf16Ptr("Microsoft YaHei UI")
	a.hwndFont = createUIFont(-a.scale(17), 500, 134, face)
	subSize := a.subtitleConfig().FontSize
	if subSize < config.SubtitleMinFontSize || subSize > config.SubtitleMaxFontSize {
		subSize = config.SubtitleDefaultFontSize
	}
	a.subFontSize = subSize
	a.hwndSubFont = createUIFont(-a.scale(int32(subSize)), 600, 134, face)
	a.hwndHintFont = createUIFont(-a.scale(13), 500, 134, face)
	a.hwndStatusFont = createUIFont(-a.scale(11), 600, 134, face)
	a.hwndBtnFont = createUIFont(-a.scale(13), 600, 134, face)
	mono := utf16Ptr("Segoe UI")
	a.hwndTimeFont = createUIFont(-a.scale(11), 600, 1, mono)
	a.layoutCacheValid = false
}

func (a *App) clearOverlayCaches() {
	a.mainMaskText = ""
	a.mainMaskW = 0
	a.mainMaskDpi = 0
	a.mainMaskSub = false
	a.mainMask = nil
	a.mainShadow = nil
	a.smallMasks = nil
	a.scrollMetricsValid = false
}

// —— 文字 mask 生成与缓存 ——

type overlayFontSpec struct {
	height  int32
	weight  uintptr
	charset uintptr
	face    string
}

func (a *App) fontSpecFor(font uintptr) (overlayFontSpec, bool) {
	switch font {
	case a.hwndFont:
		return overlayFontSpec{height: -a.scale(17), weight: 500, charset: 134, face: "Microsoft YaHei UI"}, true
	case a.hwndSubFont:
		size := a.subFontSize
		if size < config.SubtitleMinFontSize || size > config.SubtitleMaxFontSize {
			size = a.subtitleConfig().FontSize
		}
		if size < config.SubtitleMinFontSize || size > config.SubtitleMaxFontSize {
			size = config.SubtitleDefaultFontSize
		}
		return overlayFontSpec{height: -a.scale(int32(size)), weight: 600, charset: 134, face: "Microsoft YaHei UI"}, true
	case a.hwndHintFont:
		return overlayFontSpec{height: -a.scale(13), weight: 500, charset: 134, face: "Microsoft YaHei UI"}, true
	case a.hwndStatusFont:
		return overlayFontSpec{height: -a.scale(11), weight: 600, charset: 134, face: "Microsoft YaHei UI"}, true
	case a.hwndTimeFont:
		return overlayFontSpec{height: -a.scale(11), weight: 600, charset: 1, face: "Segoe UI"}, true
	case a.hwndBtnFont:
		return overlayFontSpec{height: -a.scale(13), weight: 600, charset: 134, face: "Microsoft YaHei UI"}, true
	}
	return overlayFontSpec{}, false
}

func (a *App) renderTextMask(font uintptr, text string, width int32, flags uintptr) *textMask {
	if font == 0 || text == "" {
		return nil
	}
	single := flags&DT_SINGLELINE != 0

	// 2x 超采样渲染文字 mask，再盒式降采样，配合 GDI+ 矢量抗锯齿绘制。
	const ss = 2
	renderFont := font
	scale := 1
	if spec, ok := a.fontSpecFor(font); ok {
		face := utf16Ptr(spec.face)
		if sf := createUIFont(spec.height*ss, spec.weight, spec.charset, face); sf != 0 {
			renderFont = sf
			scale = ss
			defer procDeleteObject.Call(sf)
		}
	}

	hdc, _, _ := procCreateCompatibleDC.Call(0)
	if hdc == 0 {
		return nil
	}
	defer procDeleteDC.Call(hdc)
	oldFont, _, _ := procSelectObject.Call(hdc, renderFont)
	defer func() {
		if oldFont != 0 {
			procSelectObject.Call(hdc, oldFont)
		}
	}()

	// 先用 GDI 度量作为兜底尺寸
	measureW := width
	if single {
		measureW = 0
	}
	r := a.measureTextRect(font, text, measureW, flags)
	mw := int(r.Right - r.Left)
	mh := int(r.Bottom - r.Top)
	if !single && width > 0 {
		mw = int(width)
	}
	if mw <= 0 || mh <= 0 {
		return nil
	}
	if single {
		mw += 2
	}

	usedGdip := false
	if scale > 1 && ensureGdiplus() {
		if single {
			boxW, boxH, ok := measureMaskTextGdip(hdc, text, 100000, true)
			if ok {
				natural := (int(math.Ceil(float64(boxW))) + scale - 1) / scale
				if natural < 1 {
					natural = 1
				}
				mw = natural + 2
				mh = (int(math.Ceil(float64(boxH))) + scale - 1) / scale
				if mh < 1 {
					mh = 1
				}
				usedGdip = true
			}
		} else {
			w2 := int(width) * scale
			if w2 <= 0 {
				w2 = mw * scale
			}
			boxW, boxH, ok := measureMaskTextGdip(hdc, text, float32(w2), false)
			if ok {
				if width > 0 {
					mw = int(width)
				} else {
					mw = (int(math.Ceil(float64(boxW))) + scale - 1) / scale
				}
				mh = (int(math.Ceil(float64(boxH))) + scale - 1) / scale
				if mh < 1 {
					mh = 1
				}
				usedGdip = true
			}
		}
	}
	if mw > 4096 {
		mw = 4096
	}
	if mh > 4096 {
		mh = 4096
	}
	rw, rh := mw*scale, mh*scale

	var bmi BITMAPINFO
	bmi.Header.BiSize = uint32(unsafe.Sizeof(BITMAPINFOHEADER{}))
	bmi.Header.BiWidth = int32(rw)
	bmi.Header.BiHeight = -int32(rh)
	bmi.Header.BiPlanes = 1
	bmi.Header.BiBitCount = 32
	bmi.Header.BiCompression = BI_RGB
	var bits unsafe.Pointer
	hBmp, _, _ := procCreateDIBSection.Call(hdc, uintptr(unsafe.Pointer(&bmi)), DIB_RGB_COLORS, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if hBmp == 0 || bits == nil {
		if hBmp != 0 {
			procDeleteObject.Call(hBmp)
		}
		return nil
	}
	oldBmp, _, _ := procSelectObject.Call(hdc, hBmp)
	raw := unsafe.Slice((*byte)(bits), rw*rh*4)
	for i := range raw {
		raw[i] = 0
	}
	drewGdip := usedGdip && drawMaskTextGdip(hdc, text, rw, rh, single)
	if !drewGdip {
		procSetBkMode.Call(hdc, TRANSPARENT)
		procSetTextColor.Call(hdc, 0x00FFFFFF)
		u := utf16Units(text)
		if len(u) > 0 {
			tr := RECT{Left: 0, Top: 0, Right: int32(rw), Bottom: int32(rh)}
			procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), uintptr(unsafe.Pointer(&tr)), flags)
		}
	}
	if oldBmp != 0 {
		procSelectObject.Call(hdc, oldBmp)
	}
	m := &textMask{w: mw, h: mh, a: make([]byte, mw*mh)}
	if scale == 1 {
		for i := 0; i < mw*mh; i++ {
			b := uint32(raw[i*4])
			g := uint32(raw[i*4+1])
			rr := uint32(raw[i*4+2])
			cov := (rr*77 + g*150 + b*29) >> 8
			if cov > 255 {
				cov = 255
			}
			m.a[i] = byte(cov)
		}
	} else {
		for y := 0; y < mh; y++ {
			for x := 0; x < mw; x++ {
				var sum uint32
				for sy := 0; sy < scale; sy++ {
					rowBase := ((y*scale + sy) * rw) * 4
					for sx := 0; sx < scale; sx++ {
						off := rowBase + (x*scale+sx)*4
						b := uint32(raw[off])
						g := uint32(raw[off+1])
						rr := uint32(raw[off+2])
						sum += (rr*77 + g*150 + b*29) >> 8
					}
				}
				m.a[y*mw+x] = byte(sum / uint32(scale*scale))
			}
		}
	}
	procDeleteObject.Call(hBmp)
	return m
}

func makeShadowMask(m *textMask, dilateR, blurR int) *textMask {
	if m == nil || m.w <= 0 || m.h <= 0 {
		return nil
	}
	w, h := m.w, m.h
	cur := make([]byte, w*h)
	if dilateR > 0 {
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				var mx byte
				for dy := -dilateR; dy <= dilateR; dy++ {
					yy := y + dy
					if yy < 0 || yy >= h {
						continue
					}
					for dx := -dilateR; dx <= dilateR; dx++ {
						xx := x + dx
						if xx < 0 || xx >= w {
							continue
						}
						if v := m.a[yy*w+xx]; v > mx {
							mx = v
						}
					}
				}
				cur[y*w+x] = mx
			}
		}
	} else {
		copy(cur, m.a)
	}
	if blurR > 0 {
		k := 2*blurR + 1
		tmp := make([]byte, w*h)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				sum := 0
				for dx := -blurR; dx <= blurR; dx++ {
					xx := x + dx
					if xx < 0 {
						xx = 0
					} else if xx >= w {
						xx = w - 1
					}
					sum += int(cur[y*w+xx])
				}
				tmp[y*w+x] = byte(sum / k)
			}
		}
		out := make([]byte, w*h)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				sum := 0
				for dy := -blurR; dy <= blurR; dy++ {
					yy := y + dy
					if yy < 0 {
						yy = 0
					} else if yy >= h {
						yy = h - 1
					}
					sum += int(tmp[yy*w+x])
				}
				out[y*w+x] = byte(sum / k)
			}
		}
		cur = out
	}
	return &textMask{w: w, h: h, a: cur}
}

func (a *App) ensureMainMask(text string, lay overlayLayout) {
	w := lay.textW
	if a.mainMask != nil && a.mainMaskText == text && a.mainMaskW == w &&
		a.mainMaskDpi == a.dpi && a.mainMaskSub == lay.subtitle {
		return
	}
	font := a.hwndFont
	if lay.subtitle {
		font = a.hwndSubFont
	}
	a.mainMaskText = text
	a.mainMaskW = w
	a.mainMaskDpi = a.dpi
	a.mainMaskSub = lay.subtitle
	a.mainMask = a.renderTextMask(font, text, w, DT_LEFT|DT_WORDBREAK|DT_NOPREFIX)
	if a.mainMask != nil {
		a.mainShadow = makeShadowMask(a.mainMask, 1, 1)
	} else {
		a.mainShadow = nil
	}
}

func (a *App) fitSingleLine(font uintptr, text string, maxW int32) string {
	if maxW <= 0 || font == 0 || text == "" {
		return text
	}
	r := a.measureTextRect(font, text, 0, DT_LEFT|DT_SINGLELINE|DT_NOPREFIX)
	if r.Right-r.Left <= maxW {
		return text
	}
	runes := []rune(text)
	for len(runes) > 0 {
		runes = runes[:len(runes)-1]
		cand := string(runes) + "…"
		rr := a.measureTextRect(font, cand, 0, DT_LEFT|DT_SINGLELINE|DT_NOPREFIX)
		if rr.Right-rr.Left <= maxW {
			return cand
		}
	}
	return "…"
}

func (a *App) getSmallMask(kind int, font uintptr, text string, shadow bool, maxW int32) *cachedMask {
	if text == "" || font == 0 {
		return nil
	}
	if maxW > 0 {
		text = a.fitSingleLine(font, text, maxW)
	}
	key := fmt.Sprintf("%d|%d|%s", kind, maxW, text)
	if a.smallMasks == nil {
		a.smallMasks = make(map[string]*cachedMask)
	}
	if c, ok := a.smallMasks[key]; ok {
		return c
	}
	if len(a.smallMasks) >= 96 {
		a.smallMasks = make(map[string]*cachedMask)
	}
	m := a.renderTextMask(font, text, 0, DT_LEFT|DT_SINGLELINE|DT_NOPREFIX)
	c := &cachedMask{mask: m}
	if m != nil && shadow {
		c.shadow = makeShadowMask(m, 1, 1)
	}
	a.smallMasks[key] = c
	return c
}

// —— 信息层级：过滤占位文案，只突出识别正文 ——

func normalizeOverlayText(text string) string {
	t := strings.TrimSpace(text)
	switch t {
	case "", "请稍候…", "请稍候...", "请稍候",
		"请开始说话…", "请开始说话...", "请开始说话",
		"正在处理语音…", "正在处理语音...", "正在处理语音":
		return ""
	}
	return t
}

func hintTextFor(st OverlayState, body string) string {
	if body != "" {
		return ""
	}
	status := strings.TrimSpace(st.Status)
	switch st.Level {
	case OverlayPreparing:
		if status != "" {
			return status
		}
		return "正在准备…"
	case OverlayRecording:
		if status != "" && status != "录音中" && status != "正在录音" {
			return status
		}
		return "正在聆听…"
	case OverlayWorking:
		if status != "" {
			return status
		}
		return "识别中…"
	case OverlaySuccess:
		if status != "" {
			return status
		}
		return "已输入"
	case OverlayWarning:
		if status != "" {
			return status
		}
		return "请注意"
	case OverlayError:
		if status != "" {
			return status
		}
		return "出错了"
	default:
		if status != "" {
			return status
		}
		return "正在聆听…"
	}
}

func chipTextFor(st OverlayState, body string) string {
	if body == "" {
		return ""
	}
	s := strings.TrimSpace(st.Status)
	if s == "" {
		return ""
	}
	switch s {
	case "录音中", "正在录音":
		return ""
	case "识别中…", "识别中":
		// 默认识别中状态由左侧蓝色状态点和计时表达，不额外占位
		if st.Level == OverlayWorking {
			return ""
		}
	}
	if strings.Contains(s, "重连") {
		return "重连中…"
	}
	return s
}

// —— 颜色与像素混合 ——

type colorF struct{ r, g, b float64 }

func levelColorF(level OverlayLevel) colorF {
	switch level {
	case OverlayPreparing:
		return colorF{169, 155, 255} // #A99BFF
	case OverlayRecording:
		return colorF{255, 138, 138} // #FF8A8A
	case OverlayWorking:
		return colorF{123, 184, 255} // #7BB8FF
	case OverlaySuccess:
		return colorF{91, 227, 166} // #5BE3A6
	case OverlayWarning:
		return colorF{255, 192, 90} // #FFC05A
	case OverlayError:
		return colorF{255, 107, 133} // #FF6B85
	default:
		return colorF{169, 155, 255}
	}
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func lerp(a, b, t float64) float64 {
	return a + (b-a)*t
}

func smoothstep(e0, e1, x float64) float64 {
	if e0 == e1 {
		if x < e0 {
			return 0
		}
		return 1
	}
	t := clamp01((x - e0) / (e1 - e0))
	return t * t * (3 - 2*t)
}

// overPixel 将直通色 (r,g,b) 以 alpha 叠加到预乘 BGRA 缓冲 p 的 idx 处。
func overPixel(p []byte, idx int, r, g, b, alpha float64) {
	if alpha <= 0 {
		return
	}
	if alpha > 1 {
		alpha = 1
	}
	inv := 1 - alpha
	p[idx] = byte(float64(p[idx])*inv + b*alpha + 0.5)
	p[idx+1] = byte(float64(p[idx+1])*inv + g*alpha + 0.5)
	p[idx+2] = byte(float64(p[idx+2])*inv + r*alpha + 0.5)
	p[idx+3] = byte(float64(p[idx+3])*inv + 255*alpha + 0.5)
}

func roundRectSDF(px, py, cx, cy, halfW, halfH, rad float64) float64 {
	if rad > halfW {
		rad = halfW
	}
	if rad > halfH {
		rad = halfH
	}
	qx := math.Abs(px-cx) - (halfW - rad)
	qy := math.Abs(py-cy) - (halfH - rad)
	ox := math.Max(qx, 0)
	oy := math.Max(qy, 0)
	return math.Hypot(ox, oy) + math.Min(math.Max(qx, qy), 0) - rad
}

func drawCapsule(pix []byte, winW, winH int, cx, cy, hw, hh, expand, cr, cg, cb, alpha float64) {
	if alpha <= 0 || hw <= 0 || hh <= 0 {
		return
	}
	rad := math.Min(hw, hh)
	x0 := int(math.Floor(cx - hw - expand - 1))
	x1 := int(math.Ceil(cx + hw + expand + 2))
	y0 := int(math.Floor(cy - hh - expand - 1))
	y1 := int(math.Ceil(cy + hh + expand + 2))
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > winW {
		x1 = winW
	}
	if y1 > winH {
		y1 = winH
	}
	for y := y0; y < y1; y++ {
		py := float64(y) + 0.5
		row := y * winW * 4
		for x := x0; x < x1; x++ {
			px := float64(x) + 0.5
			d := roundRectSDF(px, py, cx, cy, hw, hh, rad) - expand
			if d >= 0.7 {
				continue
			}
			cov := smoothstep(0.7, -0.7, d)
			if cov > 0 {
				overPixel(pix, row+x*4, cr, cg, cb, alpha*cov)
			}
		}
	}
}

func drawCircle(pix []byte, winW, winH int, cx, cy, radius, cr, cg, cb, alpha float64) {
	if radius <= 0 || alpha <= 0 {
		return
	}
	x0 := int(math.Floor(cx - radius - 1))
	x1 := int(math.Ceil(cx + radius + 2))
	y0 := int(math.Floor(cy - radius - 1))
	y1 := int(math.Ceil(cy + radius + 2))
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > winW {
		x1 = winW
	}
	if y1 > winH {
		y1 = winH
	}
	for y := y0; y < y1; y++ {
		py := float64(y) + 0.5
		row := y * winW * 4
		for x := x0; x < x1; x++ {
			px := float64(x) + 0.5
			dist := math.Hypot(px-cx, py-cy)
			cov := smoothstep(0.7, -0.7, dist-radius)
			if cov > 0 {
				overPixel(pix, row+x*4, cr, cg, cb, alpha*cov)
			}
		}
	}
}

func drawSegment(pix []byte, winW, winH int, x1, y1, x2, y2, halfThick, cr, cg, cb, alpha float64) {
	if halfThick <= 0 || alpha <= 0 {
		return
	}
	minX := math.Min(x1, x2) - halfThick - 1
	maxX := math.Max(x1, x2) + halfThick + 1
	minY := math.Min(y1, y2) - halfThick - 1
	maxY := math.Max(y1, y2) + halfThick + 1
	x0 := int(math.Floor(minX))
	xe := int(math.Ceil(maxX))
	y0 := int(math.Floor(minY))
	ye := int(math.Ceil(maxY))
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if xe > winW {
		xe = winW
	}
	if ye > winH {
		ye = winH
	}
	vx := x2 - x1
	vy := y2 - y1
	l2 := vx*vx + vy*vy
	for y := y0; y < ye; y++ {
		py := float64(y) + 0.5
		row := y * winW * 4
		for x := x0; x < xe; x++ {
			px := float64(x) + 0.5
			t := 0.0
			if l2 > 1e-6 {
				t = clamp01(((px-x1)*vx + (py-y1)*vy) / l2)
			}
			dx := px - (x1 + t*vx)
			dy := py - (y1 + t*vy)
			dist := math.Hypot(dx, dy)
			cov := smoothstep(0.7, -0.7, dist-halfThick)
			if cov > 0 {
				overPixel(pix, row+x*4, cr, cg, cb, alpha*cov)
			}
		}
	}
}

func (a *App) drawStatusGlyph(pix []byte, winW, winH int, cx, cy, u float64, level OverlayLevel, c colorF) {
	drawCircle(pix, winW, winH, cx, cy, 8.6*u, c.r, c.g, c.b, 0.13)
	switch level {
	case OverlaySuccess:
		drawSegment(pix, winW, winH, cx-4.4*u, cy+0.2*u, cx-1.3*u, cy+3.3*u, 1.25*u, c.r, c.g, c.b, 0.96)
		drawSegment(pix, winW, winH, cx-1.3*u, cy+3.3*u, cx+4.9*u, cy-3.7*u, 1.25*u, c.r, c.g, c.b, 0.96)
	case OverlayWarning:
		drawCapsule(pix, winW, winH, cx, cy-1.5*u, 1.0*u, 2.9*u, 0, c.r, c.g, c.b, 0.96)
		drawCircle(pix, winW, winH, cx, cy+4.3*u, 1.25*u, c.r, c.g, c.b, 0.96)
	case OverlayError:
		drawSegment(pix, winW, winH, cx-3.5*u, cy-3.5*u, cx+3.5*u, cy+3.5*u, 1.15*u, c.r, c.g, c.b, 0.96)
		drawSegment(pix, winW, winH, cx+3.5*u, cy-3.5*u, cx-3.5*u, cy+3.5*u, 1.15*u, c.r, c.g, c.b, 0.96)
	default:
		drawCircle(pix, winW, winH, cx, cy, 4.3*u, c.r, c.g, c.b, 0.96)
	}
}

// —— 文字合成 ——

func blendMask(pix []byte, winW, winH int, m *textMask, dx, dy int, cr, cg, cb, alpha float64) {
	if m == nil || alpha <= 0 {
		return
	}
	for my := 0; my < m.h; my++ {
		y := dy + my
		if y < 0 || y >= winH {
			continue
		}
		row := my * m.w
		for mx := 0; mx < m.w; mx++ {
			cov := m.a[row+mx]
			if cov == 0 {
				continue
			}
			x := dx + mx
			if x < 0 || x >= winW {
				continue
			}
			overPixel(pix, (y*winW+x)*4, cr, cg, cb, alpha*float64(cov)/255.0)
		}
	}
}

func blendMainText(pix []byte, winW, winH int, m *textMask, dx, viewTop, viewBottom, offset int, fadePx float64, topFade, bottomFade bool, cr, cg, cb, alpha float64) {
	if m == nil || alpha <= 0 {
		return
	}
	viewH := viewBottom - viewTop
	if viewH <= 0 {
		return
	}
	for y := viewTop; y < viewBottom; y++ {
		sy := offset + (y - viewTop)
		if sy < 0 || sy >= m.h {
			continue
		}
		fade := 1.0
		if topFade && fadePx > 0 {
			t := float64(y-viewTop) + 0.5
			if t < fadePx {
				fade *= smoothstep(0, fadePx, t)
			}
		}
		if bottomFade && fadePx > 0 {
			t := float64(viewBottom-1-y) + 0.5
			if t < fadePx {
				fade *= smoothstep(0, fadePx, t)
			}
		}
		if fade <= 0.002 {
			continue
		}
		srcRow := sy * m.w
		for x := 0; x < m.w; x++ {
			dxx := dx + x
			if dxx < 0 || dxx >= winW {
				continue
			}
			cov := m.a[srcRow+x]
			if cov == 0 {
				continue
			}
			overPixel(pix, (y*winW+dxx)*4, cr, cg, cb, alpha*fade*float64(cov)/255.0)
		}
	}
}

// —— 整体合成 ——

func (a *App) compositeOverlay(pix []byte, lay overlayLayout, st OverlayState) {
	winW, winH := int(lay.winW), int(lay.winH)
	if len(pix) != winW*winH*4 {
		return
	}
	clear(pix)

	height := a.cardHCur
	if height <= 0 || math.IsNaN(height) {
		height = a.cardHTarget
	}
	if height < lay.compactH {
		height = lay.compactH
	}
	if height > lay.maxCardH {
		height = lay.maxCardH
	}

	cardLeft := float64(lay.shadowPad)
	cardW := float64(lay.cardW)
	cardRight := cardLeft + cardW
	cardBottom := float64(lay.winH - lay.shadowPad)
	cardTop := cardBottom - height
	cxCard := (cardLeft + cardRight) * 0.5
	cyCard := (cardTop + cardBottom) * 0.5
	halfW := cardW * 0.5
	halfH := height * 0.5
	rad := math.Min(halfH, lay.radius)
	u := lay.unit

	shadowBlur := 4.5 * u
	shadowOffY := 2.0 * u
	shadowAlpha := 0.22

	accent := levelColorF(st.Level)
	cyMid := cardTop + height*0.5
	indCX := cardLeft + float64(lay.padLeft) + float64(lay.indW)*0.5
	glowR := 26.0 * u

	const edgeAA = 0.75

	// 1) 轻薄外阴影 + 半透明磨砂玻璃底板 + 顶部高光 + 轻边框
	for y := 0; y < winH; y++ {
		py := float64(y) + 0.5
		row := y * winW * 4
		for x := 0; x < winW; x++ {
			px := float64(x) + 0.5
			d := roundRectSDF(px, py, cxCard, cyCard, halfW, halfH, rad)
			idx := row + x*4
			if d > 0 && d < shadowBlur*2.4 {
				ds := roundRectSDF(px, py-shadowOffY, cxCard, cyCard, halfW, halfH, rad)
				if ds < shadowBlur*1.7 {
					cov := 1 - smoothstep(-shadowBlur*0.3, shadowBlur*1.7, ds)
					if cov > 0 {
						overPixel(pix, idx, 0, 0, 0, cov*shadowAlpha)
					}
				}
			}
			if d < edgeAA {
				cov := smoothstep(edgeAA, -edgeAA, d)
				if cov > 0 {
					yRel := clamp01((py - cardTop) / height)
					noise := glassNoise[((y&63)<<6)|(x&63)]
					bgR := lerp(28, 12, yRel) + noise*5
					bgG := lerp(32, 15, yRel) + noise*5
					bgB := lerp(45, 24, yRel) + noise*6
					op := lay.opacity
					if op <= 0 {
						op = 0.5
					}
					maxBgA := op * 1.10
					if maxBgA > 0.98 {
						maxBgA = 0.98
					}
					minBgA := op * 0.92
					if minBgA > maxBgA {
						minBgA = maxBgA
					}
					bgA := lerp(minBgA, maxBgA, yRel) + noise*0.014
					if bgA > maxBgA {
						bgA = maxBgA
					}
					overPixel(pix, idx, bgR, bgG, bgB, clamp01(bgA)*cov)
					// 左侧状态色柔和晕染
					gx := px - indCX
					gy := py - cyMid
					if gx*gx+gy*gy < glowR*glowR*4 {
						glow := math.Exp(-(gx*gx + gy*gy) / (2 * glowR * glowR))
						overPixel(pix, idx, accent.r, accent.g, accent.b, glow*0.10*cov)
					}
					if yRel < 0.52 {
						sheen := 1 - yRel/0.52
						sheen = sheen * sheen * 0.14
						overPixel(pix, idx, 255, 255, 255, sheen*cov)
					}
					if yRel > 0.86 {
						t := (yRel - 0.86) / 0.14
						overPixel(pix, idx, 255, 255, 255, t*t*0.035*cov)
					}
					if d > -(lay.borderW + edgeAA) {
						innerCov := smoothstep(edgeAA, -edgeAA, d+lay.borderW)
						ring := cov - innerCov
						if ring > 0 {
							var ba float64
							if yRel < 0.5 {
								ba = lerp(0.52, 0.16, yRel/0.5)
							} else {
								ba = lerp(0.16, 0.09, (yRel-0.5)/0.5)
							}
							overPixel(pix, idx, 255, 255, 255, clamp01(ring)*ba)
						}
					}
				}
			}
		}
	}

	// 2) 左侧极简状态：录音时为 5 根 RMS 波形柱，其余为柔和状态点/图标
	if st.Level == OverlayRecording {
		step := lay.barW + lay.barGap
		startX := indCX - 2*step
		for i := 0; i < 5; i++ {
			lvl := clamp01(a.barLevels[i])
			bh := (0.10 + 0.90*lvl) * lay.barMaxH
			if bh < lay.barW {
				bh = lay.barW
			}
			bx := startX + float64(i)*step
			drawCapsule(pix, winW, winH, bx, cyMid, lay.barW*0.5, bh*0.5, 1.8*u, accent.r, accent.g, accent.b, 0.16)
			drawCapsule(pix, winW, winH, bx, cyMid, lay.barW*0.5, bh*0.5, 0, accent.r, accent.g, accent.b, 0.96)
		}
	} else if st.Subtitle {
		// 字幕模式其余状态保持极简状态点，避免过多图标干扰正文。
		a.drawStatusGlyph(pix, winW, winH, indCX, cyMid, u, OverlayPreparing, accent)
	} else {
		a.drawStatusGlyph(pix, winW, winH, indCX, cyMid, u, st.Level, accent)
	}

	if st.Subtitle {
		a.compositeSubtitleText(pix, winW, winH, lay, st, cardTop, cardBottom, accent)
		return
	}

	// 3) 正文 / 提示 / 计时 / 状态小字
	body := normalizeOverlayText(st.Text)
	hint := hintTextFor(st, body)
	sec, hasTimer := a.durationSeconds(st.Level)
	hasTimer = hasTimer && (st.Level == OverlayRecording || st.Level == OverlayWorking)
	chip := chipTextFor(st, body)
	if chip != "" {
		// 自定义状态（如重连/异常）优先占用右侧小字位置，避免与计时重叠
		hasTimer = false
	}
	timerText := ""
	if hasTimer {
		timerText = formatDuration(time.Duration(sec) * time.Second)
	}

	textLeft := int(lay.textLeft)
	viewTop := int(math.Round(cardTop)) + int(lay.padV)
	viewBottom := int(math.Round(cardBottom)) - int(lay.padV)

	if body != "" && a.hwndFont != 0 {
		a.ensureMainMask(body, lay)
		if a.mainMask != nil {
			m := a.mainMask
			viewH := viewBottom - viewTop
			if viewH > 0 {
				offset := int(math.Round(a.scrollCur))
				if offset < 0 {
					offset = 0
				}
				maxScroll := 0
				if m.h > viewH {
					maxScroll = m.h - viewH
				}
				if offset > maxScroll {
					offset = maxScroll
				}
				fadePx := math.Min(12*u, float64(viewH)/4)
				topFade := offset > 0
				bottomFade := offset+viewH < m.h-1
				if a.mainShadow != nil {
					shOff := int(math.Round(1.0 * u))
					if shOff < 1 {
						shOff = 1
					}
					blendMainText(pix, winW, winH, a.mainShadow, textLeft, viewTop, viewBottom, offset, fadePx, topFade, bottomFade, 6, 8, 14, 0.30)
					blendMainText(pix, winW, winH, a.mainShadow, textLeft, viewTop, viewBottom, offset-shOff, fadePx, topFade, bottomFade, 6, 8, 14, 0.20)
				}
				blendMainText(pix, winW, winH, m, textLeft, viewTop, viewBottom, offset, fadePx, topFade, bottomFade, 250, 251, 253, 0.99)
			}
		}
	}

	if body == "" && hint != "" && a.hwndHintFont != 0 {
		cm := a.getSmallMask(1, a.hwndHintFont, hint, true, 0)
		if cm != nil && cm.mask != nil {
			dx := int(lay.textLeft)
			dy := int(math.Round(cyMid - float64(cm.mask.h)/2))
			if cm.shadow != nil {
				shOff := int(math.Round(1.0 * u))
				if shOff < 1 {
					shOff = 1
				}
				blendMask(pix, winW, winH, cm.shadow, dx, dy, 6, 8, 14, 0.26)
				blendMask(pix, winW, winH, cm.shadow, dx, dy+shOff, 6, 8, 14, 0.20)
			}
			blendMask(pix, winW, winH, cm.mask, dx, dy, 240, 244, 251, 0.88)
		}
	}

	rightBoundary := lay.rightEdge
	rightMidY := cyMid
	if lay.finishable {
		rightBoundary = lay.finishBtn.Left - lay.finishBtnGap
		rightMidY = lay.finishCenterY
	}

	if timerText != "" && a.hwndTimeFont != 0 {
		cm := a.getSmallMask(2, a.hwndTimeFont, timerText, false, 0)
		if cm != nil && cm.mask != nil {
			natural := cm.mask.w - 2
			dx := int(rightBoundary) - natural
			dy := int(math.Round(rightMidY - float64(cm.mask.h)/2))
			blendMask(pix, winW, winH, cm.mask, dx, dy, 222, 228, 238, 0.64)
		}
	}

	if chip != "" && a.hwndStatusFont != 0 {
		cm := a.getSmallMask(3, a.hwndStatusFont, chip, false, lay.rightSlotW)
		if cm != nil && cm.mask != nil {
			natural := cm.mask.w - 2
			dx := int(rightBoundary) - natural
			dy := int(math.Round(rightMidY - float64(cm.mask.h)/2))
			blendMask(pix, winW, winH, cm.mask, dx, dy, accent.r, accent.g, accent.b, 0.92)
		}
	}
}

func (a *App) compositeSubtitleText(pix []byte, winW, winH int, lay overlayLayout, st OverlayState, cardTop, cardBottom float64, accent colorF) {
	u := lay.unit
	cardTopI := int(math.Round(cardTop))
	cardBottomI := int(math.Round(cardBottom))
	headerTop := cardTopI + int(lay.padV)
	headerMid := float64(headerTop) + float64(lay.headerH)/2
	textLeft := int(lay.textLeft)

	// 顶部状态小字：只做极简提示，不抢正文层级。
	statusText := strings.TrimSpace(st.Status)
	if statusText == "" {
		statusText = "实时字幕"
	}
	if a.hwndStatusFont != 0 && lay.textW > 0 {
		cm := a.getSmallMask(4, a.hwndStatusFont, statusText, false, lay.textW)
		if cm != nil && cm.mask != nil {
			dx := textLeft
			dy := int(math.Round(headerMid - float64(cm.mask.h)/2))
			blendMask(pix, winW, winH, cm.mask, dx, dy, accent.r, accent.g, accent.b, 0.88)
		}
	}

	bodyTop := headerTop + int(lay.headerH+lay.headerGap)
	bodyBottom := cardBottomI - int(lay.padV)
	viewH := bodyBottom - bodyTop
	if viewH <= 0 {
		return
	}
	font := a.hwndSubFont
	if font == 0 {
		return
	}
	body := subtitleDisplayText(st, lay)
	if body != "" {
		a.ensureMainMask(body, lay)
		if a.mainMask != nil {
			m := a.mainMask
			offset := int(math.Round(a.scrollCur))
			if offset < 0 {
				offset = 0
			}
			maxScroll := 0
			if m.h > viewH {
				maxScroll = m.h - viewH
			}
			if offset > maxScroll {
				offset = maxScroll
			}
			fadePx := math.Min(12*u, float64(viewH)/4)
			topFade := offset > 0
			bottomFade := offset+viewH < m.h-1
			if a.mainShadow != nil {
				shOff := int(math.Round(1.0 * u))
				if shOff < 1 {
					shOff = 1
				}
				blendMainText(pix, winW, winH, a.mainShadow, textLeft, bodyTop, bodyBottom, offset, fadePx, topFade, bottomFade, 6, 8, 14, 0.30)
				blendMainText(pix, winW, winH, a.mainShadow, textLeft, bodyTop, bodyBottom, offset-shOff, fadePx, topFade, bottomFade, 6, 8, 14, 0.20)
			}
			blendMainText(pix, winW, winH, m, textLeft, bodyTop, bodyBottom, offset, fadePx, topFade, bottomFade, 250, 251, 253, 0.99)
		}
		return
	}

	placeholder := subtitlePlaceholder
	if strings.Contains(st.Status, "停止") {
		placeholder = subtitleStoppedPlaceholder
	}
	cm := a.getSmallMask(5, font, placeholder, true, lay.textW)
	if cm == nil || cm.mask == nil {
		return
	}
	dx := textLeft
	dy := bodyTop + (viewH-cm.mask.h)/2
	if dy < bodyTop {
		dy = bodyTop
	}
	if cm.shadow != nil {
		shOff := int(math.Round(1.0 * u))
		if shOff < 1 {
			shOff = 1
		}
		blendMask(pix, winW, winH, cm.shadow, dx, dy, 6, 8, 14, 0.26)
		blendMask(pix, winW, winH, cm.shadow, dx, dy+shOff, 6, 8, 14, 0.20)
	}
	blendMask(pix, winW, winH, cm.mask, dx, dy, 240, 244, 251, 0.78)
}

// —— 分层窗口表面与提交 ——

func (a *App) ensureLayerSurface(w, h int32) bool {
	if a.layerDC != 0 && a.layerBmp != 0 && a.layerBits != nil && a.layerDCW == w && a.layerDCH == h {
		return true
	}
	a.releaseLayerSurface()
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
	a.layerDC = dc
	a.layerBmp = bmp
	a.layerOldBmp = old
	a.layerBits = bits
	a.layerDCW = w
	a.layerDCH = h
	a.layerPix = make([]byte, int(w)*int(h)*4)
	return true
}

func (a *App) releaseLayerSurface() {
	if a.layerDC != 0 {
		if a.layerOldBmp != 0 {
			procSelectObject.Call(a.layerDC, a.layerOldBmp)
			a.layerOldBmp = 0
		}
		if a.layerBmp != 0 {
			procDeleteObject.Call(a.layerBmp)
			a.layerBmp = 0
		}
		procDeleteDC.Call(a.layerDC)
		a.layerDC = 0
	} else if a.layerBmp != 0 {
		procDeleteObject.Call(a.layerBmp)
		a.layerBmp = 0
	}
	a.layerBits = nil
	a.layerDCW = 0
	a.layerDCH = 0
	a.layerPix = nil
}

func (a *App) renderOverlay() {
	if a.overHwnd == 0 || !a.overVisible {
		return
	}
	a.mu.Lock()
	st := a.overlay
	a.mu.Unlock()
	if !st.Visible {
		return
	}
	lay := a.overlayLayoutFor(st.Subtitle, st.Finishable)
	if !a.ensureLayerSurface(lay.winW, lay.winH) {
		return
	}
	need := int(lay.winW) * int(lay.winH) * 4
	if len(a.layerPix) != need {
		a.layerPix = make([]byte, need)
	}
	a.compositeOverlay(a.layerPix, lay, st)
	dst := unsafe.Slice((*byte)(a.layerBits), need)
	copy(dst, a.layerPix)

	hdcScreen, _, _ := procGetDC.Call(0)
	if hdcScreen == 0 {
		return
	}
	size := SIZE{Cx: lay.winW, Cy: lay.winH}
	srcPt := POINT{X: 0, Y: 0}
	dstPt := POINT{X: a.overX, Y: a.overY}
	blend := BLENDFUNCTION{
		BlendOp:             AC_SRC_OVER,
		BlendFlags:          0,
		SourceConstantAlpha: 255,
		AlphaFormat:         AC_SRC_ALPHA,
	}
	r, _, callErr := procUpdateLayeredWindow.Call(
		a.overHwnd,
		hdcScreen,
		uintptr(unsafe.Pointer(&dstPt)),
		uintptr(unsafe.Pointer(&size)),
		a.layerDC,
		uintptr(unsafe.Pointer(&srcPt)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ULW_ALPHA,
	)
	procReleaseDC.Call(0, hdcScreen)
	if r == 0 && !a.updateWarned {
		a.updateWarned = true
		log.Printf("[OVERLAY] UpdateLayeredWindow failed: %v", callErr)
	}
}
