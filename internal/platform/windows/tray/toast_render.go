//go:build windows

package tray

import (
	"fmt"
	"math"
	"strings"
	"unsafe"
)

// Toast 布局、文字 mask 与玻璃卡片合成。
// 仅复用 overlay_render.go 中的无状态像素/字体原语；不读写主悬浮窗的字体、缓存或分层表面。

const (
	toastCardWidthLogical  = 400
	toastCardHeightLogical = 60
	toastShadowLogical     = 14
	toastPadLeftLogical    = 24
	toastPadRightLogical   = 20
	toastIndWidthLogical   = 27
	toastTextGapLogical    = 12
	toastFontSizeLogical   = 17

	toastStartupText          = "初始化完成，已最小化到系统托盘"
	toastClipboardGenericText = "当前内容已复制到剪贴板"
)

type toastLayout struct {
	dpi       int
	unit      float64
	shadowPad int32
	cardW     int32
	cardH     int32
	winW      int32
	winH      int32
	padLeft   int32
	padRight  int32
	indW      int32
	textGap   int32
	textLeft  int32
	textW     int32
	radius    float64
	borderW   float64
	opacity   float64
}

func normalizeToastDPI(dpi int) int {
	if dpi < 96 {
		return 96
	}
	return dpi
}

func toastScale(dpi int, v int32) int32 {
	dpi = normalizeToastDPI(dpi)
	return int32(float64(v)*float64(dpi)/96.0 + 0.5)
}

func toastLayoutFor(dpi int) toastLayout {
	dpi = normalizeToastDPI(dpi)
	u := float64(dpi) / 96.0
	shadowPad := toastScale(dpi, toastShadowLogical)
	cardW := toastScale(dpi, toastCardWidthLogical)
	cardH := toastScale(dpi, toastCardHeightLogical)
	padLeft := toastScale(dpi, toastPadLeftLogical)
	padRight := toastScale(dpi, toastPadRightLogical)
	indW := toastScale(dpi, toastIndWidthLogical)
	textGap := toastScale(dpi, toastTextGapLogical)
	textLeft := shadowPad + padLeft + indW + textGap
	textRight := shadowPad + cardW - padRight
	return toastLayout{
		dpi:       dpi,
		unit:      u,
		shadowPad: shadowPad,
		cardW:     cardW,
		cardH:     cardH,
		winW:      cardW + 2*shadowPad,
		winH:      cardH + 2*shadowPad,
		padLeft:   padLeft,
		padRight:  padRight,
		indW:      indW,
		textGap:   textGap,
		textLeft:  textLeft,
		textW:     textRight - textLeft,
		radius:    30 * u,
		borderW:   math.Max(1, 1.1*u),
		opacity:   0.50,
	}
}

// toastPosition 将 Toast 窗口定位到工作区右下角。
// marginLogical 是视觉卡片边缘到工作区右/下边缘的逻辑距离；窗口含阴影外扩后仍 clamp 在工作区内。
func toastPosition(work RECT, lay toastLayout, marginLogical int32) (int32, int32) {
	if marginLogical < 0 {
		marginLogical = 0
	}
	u := lay.unit
	if u <= 0 {
		u = 1
	}
	margin := int32(float64(marginLogical)*u + 0.5)
	x := work.Right - margin - lay.cardW - lay.shadowPad
	y := work.Bottom - margin - lay.cardH - lay.shadowPad
	x, y = clampPosInWork(work, x, y, lay.winW, lay.winH)
	return x, y
}

func clipboardToastText(reason string) string {
	switch strings.TrimSpace(reason) {
	case InputFailWindowChanged:
		return InputFailWindowChanged + "，" + toastClipboardGenericText
	case InputFailPaste:
		return InputFailPaste + "，" + toastClipboardGenericText
	default:
		return toastClipboardGenericText
	}
}

func drawToastStatusGlyph(pix []byte, winW, winH int, cx, cy, u float64, level OverlayLevel, c colorF) {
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

// compositeToast 将单行 Toast 绘制到预乘 BGRA 缓冲区。
// mask/shadow 可由调用方注入合成 mask，便于纯像素测试。
func compositeToast(pix []byte, lay toastLayout, level OverlayLevel, mask, shadow *textMask) error {
	winW, winH := int(lay.winW), int(lay.winH)
	if winW <= 0 || winH <= 0 || len(pix) != winW*winH*4 {
		return fmt.Errorf("toast composite: invalid surface %dx%d len=%d", winW, winH, len(pix))
	}
	clear(pix)

	cardLeft := float64(lay.shadowPad)
	cardW := float64(lay.cardW)
	cardRight := cardLeft + cardW
	cardTop := float64(lay.shadowPad)
	cardBottom := cardTop + float64(lay.cardH)
	height := float64(lay.cardH)
	cxCard := (cardLeft + cardRight) * 0.5
	cyCard := (cardTop + cardBottom) * 0.5
	halfW := cardW * 0.5
	halfH := height * 0.5
	rad := math.Min(halfH, lay.radius)
	u := lay.unit
	if u <= 0 {
		u = 1
	}

	shadowBlur := 4.5 * u
	shadowOffY := 2.0 * u
	shadowAlpha := 0.22
	accent := levelColorF(level)
	cyMid := cardTop + height*0.5
	indCX := cardLeft + float64(lay.padLeft) + float64(lay.indW)*0.5
	glowR := 26.0 * u

	const edgeAA = 0.75
	opacity := lay.opacity
	if opacity <= 0 {
		opacity = 0.5
	}
	maxBgA := opacity * 1.10
	if maxBgA > 0.98 {
		maxBgA = 0.98
	}
	minBgA := opacity * 0.92
	if minBgA > maxBgA {
		minBgA = maxBgA
	}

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
					bgA := lerp(minBgA, maxBgA, yRel) + noise*0.014
					if bgA > maxBgA {
						bgA = maxBgA
					}
					overPixel(pix, idx, bgR, bgG, bgB, clamp01(bgA)*cov)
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

	drawToastStatusGlyph(pix, winW, winH, indCX, cyMid, u, level, accent)

	if mask != nil {
		dx := int(lay.textLeft)
		dy := int(math.Round(cyMid - float64(mask.h)/2))
		shOff := int(math.Round(1.0 * u))
		if shOff < 1 {
			shOff = 1
		}
		if shadow != nil {
			blendMask(pix, winW, winH, shadow, dx, dy, 6, 8, 14, 0.30)
			blendMask(pix, winW, winH, shadow, dx, dy+shOff, 6, 8, 14, 0.20)
		}
		blendMask(pix, winW, winH, mask, dx, dy, 250, 251, 253, 0.99)
	}
	return nil
}

// —— Toast 独立文字 mask 渲染（2x 超采样 + GDI+，不使用主悬浮窗字体/缓存） ——

func toastMeasureTextRect(hdc, font uintptr, text string, flags uintptr) RECT {
	var r RECT
	if hdc == 0 || font == 0 || text == "" {
		return r
	}
	u := utf16Units(text)
	if len(u) == 0 {
		return r
	}
	old, _, _ := procSelectObject.Call(hdc, font)
	r = RECT{}
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), uintptr(unsafe.Pointer(&r)), flags|DT_CALCRECT|DT_NOPREFIX)
	if old != 0 {
		procSelectObject.Call(hdc, old)
	}
	return r
}

func toastMeasureTextWidth(hdc, font uintptr, text string) int32 {
	r := toastMeasureTextRect(hdc, font, text, DT_LEFT|DT_SINGLELINE|DT_NOPREFIX)
	return r.Right - r.Left
}

func toastMeasureTextRectSelected(hdc uintptr, text string, flags uintptr) RECT {
	var r RECT
	u := utf16Units(text)
	if hdc == 0 || len(u) == 0 {
		return r
	}
	procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), uintptr(unsafe.Pointer(&r)), flags|DT_CALCRECT|DT_NOPREFIX)
	return r
}

// renderToastTextMask 以 2x 超采样渲染单行文字（超出 maxW 时末尾省略），返回正文和柔和阴影 mask。
func renderToastTextMask(dpi int, baseFont uintptr, text string, maxW int32) (*textMask, *textMask) {
	if text == "" || maxW <= 0 {
		return nil, nil
	}
	dpi = normalizeToastDPI(dpi)
	face := utf16Ptr("Microsoft YaHei UI")
	base := baseFont
	tempBase := uintptr(0)
	if base == 0 {
		tempBase = createUIFont(-toastScale(dpi, toastFontSizeLogical), 500, 134, face)
		if tempBase == 0 {
			return nil, nil
		}
		defer procDeleteObject.Call(tempBase)
		base = tempBase
	}

	hdc, _, _ := procCreateCompatibleDC.Call(0)
	if hdc == 0 {
		return nil, nil
	}
	defer procDeleteDC.Call(hdc)

	const ss = 2
	renderFont := createUIFont(-toastScale(dpi, toastFontSizeLogical)*ss, 500, 134, face)
	if renderFont == 0 {
		return nil, nil
	}
	defer procDeleteObject.Call(renderFont)
	oldFont, _, _ := procSelectObject.Call(hdc, renderFont)
	if oldFont != 0 {
		defer procSelectObject.Call(hdc, oldFont)
	}

	// 以最终 mask 尺寸（含 2px 余量）判断是否适配 maxW，确保省略号截断后确实不超出文本区域。
	measureFit := func(s string) (mw, mh int, usedGdip bool) {
		if ensureGdiplus() {
			if boxW, boxH, ok := measureMaskTextGdip(hdc, s, 100000, true); ok {
				mw = (int(math.Ceil(float64(boxW))) + ss - 1) / ss
				mh = (int(math.Ceil(float64(boxH))) + ss - 1) / ss
				if mw < 1 {
					mw = 1
				}
				if mh < 1 {
					mh = 1
				}
				mw += 2
				return mw, mh, true
			}
		}
		// GDI+ 不可用时退回基础字体 GDI 度量。
		r := toastMeasureTextRect(hdc, base, s, DT_LEFT|DT_SINGLELINE|DT_NOPREFIX)
		mw = int(r.Right-r.Left) + 2
		mh = int(r.Bottom - r.Top)
		if mw < 1 {
			mw = 1
		}
		if mh < 1 {
			mh = 1
		}
		return mw, mh, false
	}

	fit := text
	mw, mh, usedGdip := measureFit(fit)
	if mw > int(maxW) {
		runes := []rune(text)
		found := false
		for len(runes) > 0 {
			runes = runes[:len(runes)-1]
			cand := string(runes) + "…"
			w, h, gdip := measureFit(cand)
			if w <= int(maxW) {
				fit, mw, mh, usedGdip = cand, w, h, gdip
				found = true
				break
			}
		}
		if !found {
			fit = "…"
			mw, mh, usedGdip = measureFit(fit)
		}
	}
	if mw > 4096 {
		mw = 4096
	}
	if mh > 4096 {
		mh = 4096
	}
	rw, rh := mw*ss, mh*ss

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
		return nil, nil
	}
	oldBmp, _, _ := procSelectObject.Call(hdc, hBmp)
	raw := unsafe.Slice((*byte)(bits), rw*rh*4)
	for i := range raw {
		raw[i] = 0
	}
	drew := usedGdip && drawMaskTextGdip(hdc, fit, rw, rh, true)
	if !drew {
		procSetBkMode.Call(hdc, TRANSPARENT)
		procSetTextColor.Call(hdc, 0x00FFFFFF)
		u := utf16Units(fit)
		if len(u) > 0 {
			tr := RECT{Left: 0, Top: 0, Right: int32(rw), Bottom: int32(rh)}
			procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)), uintptr(unsafe.Pointer(&tr)), DT_LEFT|DT_SINGLELINE|DT_NOPREFIX)
		}
	}
	if oldBmp != 0 {
		procSelectObject.Call(hdc, oldBmp)
	}

	mask := &textMask{w: mw, h: mh, a: make([]byte, mw*mh)}
	for y := 0; y < mh; y++ {
		for x := 0; x < mw; x++ {
			var sum uint32
			for sy := 0; sy < ss; sy++ {
				rowBase := ((y*ss + sy) * rw) * 4
				for sx := 0; sx < ss; sx++ {
					off := rowBase + (x*ss+sx)*4
					b := uint32(raw[off])
					g := uint32(raw[off+1])
					rr := uint32(raw[off+2])
					sum += (rr*77 + g*150 + b*29) >> 8
				}
			}
			mask.a[y*mw+x] = byte(sum / uint32(ss*ss))
		}
	}
	procDeleteObject.Call(hBmp)
	return mask, makeShadowMask(mask, 1, 1)
}
