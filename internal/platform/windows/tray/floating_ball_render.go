//go:build windows

package tray

import (
	"fmt"
	"math"
)

// 常驻悬浮球：纯布局/命中/状态与分层像素绘制。
// 仅复用 overlay_render.go 中的无状态像素原语；拥有独立窗口表面与 DPI。

const (
	floatingBallDiameterLogical      = 60
	floatingBallMarginLogical        = 16
	floatingBallDragThresholdLogical = 4
	floatingBallToastGapLogical      = 10
)

type floatingBallVisualState int

const (
	floatingBallVisualIdle floatingBallVisualState = iota
	floatingBallVisualPreparing
	floatingBallVisualRecording
	floatingBallVisualFinishing
	floatingBallVisualBlocked
)

type floatingBallLayout struct {
	dpi       int
	unit      float64
	size      int32
	radius    float64
	borderW   float64
	hitRadius float64
}

func normalizeFloatingBallDPI(dpi int) int {
	if dpi < 96 {
		return 96
	}
	return dpi
}

func floatingBallLogicalPx(lay floatingBallLayout, v int32) int32 {
	u := lay.unit
	if u <= 0 {
		u = 1
	}
	return int32(float64(v)*u + 0.5)
}

func floatingBallLayoutFor(dpi int) floatingBallLayout {
	dpi = normalizeFloatingBallDPI(dpi)
	u := float64(dpi) / 96.0
	size := int32(float64(floatingBallDiameterLogical)*u + 0.5)
	if size < 16 {
		size = 16
	}
	radius := float64(size)/2 - 0.5*u
	if radius < 4 {
		radius = float64(size) / 2
	}
	return floatingBallLayout{
		dpi:       dpi,
		unit:      u,
		size:      size,
		radius:    radius,
		borderW:   math.Max(1, 1.25*u),
		hitRadius: radius,
	}
}

// floatingBallDefaultPosition 将悬浮球窗口放在指定工作区右下角，保留 marginLogical 逻辑边距。
// 工作区已排除任务栏，因此默认位置位于任务栏上方。
func floatingBallDefaultPosition(work RECT, lay floatingBallLayout, marginLogical int32) (int32, int32) {
	if marginLogical < 0 {
		marginLogical = 0
	}
	margin := floatingBallLogicalPx(lay, marginLogical)
	x := work.Right - margin - lay.size
	y := work.Bottom - margin - lay.size
	return clampPosInWork(work, x, y, lay.size, lay.size)
}

// clampFloatingBallPosition 将悬浮球窗口夹紧到工作区，用于拖动结束、启动和显示变化。
func clampFloatingBallPosition(work RECT, x, y int32, lay floatingBallLayout) (int32, int32) {
	return clampPosInWork(work, x, y, lay.size, lay.size)
}

// floatingBallHitTest 在圆形可视区域内命中，透明四角不响应。
func floatingBallHitTest(x, y int32, lay floatingBallLayout) bool {
	if lay.size <= 0 || lay.hitRadius <= 0 {
		return false
	}
	if x < 0 || y < 0 || x >= lay.size || y >= lay.size {
		return false
	}
	cx := float64(lay.size) / 2
	cy := float64(lay.size) / 2
	dx := float64(x) + 0.5 - cx
	dy := float64(y) + 0.5 - cy
	r := lay.hitRadius
	return dx*dx+dy*dy <= r*r+1e-6
}

// floatingBallDragThreshold 返回当前 DPI 下的点击/拖动位移阈值（物理像素）。
func floatingBallDragThreshold(lay floatingBallLayout) int32 {
	t := floatingBallLogicalPx(lay, floatingBallDragThresholdLogical)
	if t < 3 {
		t = 3
	}
	return t
}

// floatingBallMovementExceeded 判断按下后的位移是否超过拖动阈值。
func floatingBallMovementExceeded(dx, dy, threshold int32) bool {
	if threshold < 0 {
		threshold = -threshold
	}
	return int64(dx)*int64(dx)+int64(dy)*int64(dy) > int64(threshold)*int64(threshold)
}

// floatingBallRectsOverlap 判断两个屏幕矩形是否相交（边界相接不算重叠）。
func floatingBallRectsOverlap(a, b RECT) bool {
	return a.Left < b.Right && a.Right > b.Left && a.Top < b.Bottom && a.Bottom > b.Top
}

func toastVisualRect(x, y int32, lay toastLayout) RECT {
	return RECT{
		Left:   x + lay.shadowPad,
		Top:    y + lay.shadowPad,
		Right:  x + lay.shadowPad + lay.cardW,
		Bottom: y + lay.shadowPad + lay.cardH,
	}
}

// toastPositionAvoidingBall 计算 Toast 窗口位置；当可见悬浮球与 Toast 卡片将重叠时，
// 优先把 Toast 上移到悬浮球上方，仍冲突时再尝试左侧；悬浮球本身位置保持不变。
func toastPositionAvoidingBall(work RECT, lay toastLayout, marginLogical int32, ball RECT, avoidBall bool) (int32, int32) {
	x, y := toastPosition(work, lay, marginLogical)
	if !avoidBall {
		return x, y
	}
	if !floatingBallRectsOverlap(toastVisualRect(x, y, lay), ball) {
		return x, y
	}
	u := lay.unit
	if u <= 0 {
		u = 1
	}
	gap := int32(float64(floatingBallToastGapLogical)*u + 0.5)

	// 把整个 Toast 窗口（含阴影外扩）底边放到悬浮球顶边上方 gap 处。
	yAbove := ball.Top - gap - lay.winH
	ax, ay := clampPosInWork(work, x, yAbove, lay.winW, lay.winH)
	if !floatingBallRectsOverlap(toastVisualRect(ax, ay, lay), ball) {
		return ax, ay
	}

	// 上方空间不足时尝试放到悬浮球左侧（同样保留窗口级间距）。
	xLeft := ball.Left - gap - lay.winW
	lx, ly := clampPosInWork(work, xLeft, y, lay.winW, lay.winH)
	if !floatingBallRectsOverlap(toastVisualRect(lx, ly, lay), ball) {
		return lx, ly
	}
	return ax, ay
}

// —— 像素绘制 ——

func drawFloatingBallArc(pix []byte, winW, winH int, cx, cy, radius, halfThick, a0, a1, cr, cg, cb, alpha float64) {
	if radius <= 0 || halfThick <= 0 || alpha <= 0 {
		return
	}
	x0 := int(math.Floor(cx - radius - halfThick - 1))
	x1 := int(math.Ceil(cx + radius + halfThick + 2))
	y0 := int(math.Floor(cy - radius - halfThick - 1))
	y1 := int(math.Ceil(cy + radius + halfThick + 2))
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
			dx := px - cx
			dy := py - cy
			ang := math.Atan2(dy, dx)
			if ang < 0 {
				ang += 2 * math.Pi
			}
			if ang < a0 || ang > a1 {
				continue
			}
			dist := math.Hypot(dx, dy)
			cov := smoothstep(0.7, -0.7, math.Abs(dist-radius)-halfThick)
			if cov > 0 {
				overPixel(pix, row+x*4, cr, cg, cb, alpha*cov)
			}
		}
	}
}

func drawFloatingBallMic(pix []byte, winW, winH int, cx, cy, u float64, alpha float64) {
	if alpha <= 0 {
		return
	}
	const r, g, b = 255.0, 247.0, 247.0
	// 麦克风头（胶囊）。
	drawCapsule(pix, winW, winH, cx, cy-3.4*u, 3.9*u, 7.1*u, 0, r, g, b, alpha)
	// U 形支架下半弧与圆头端点。
	standCY := cy - 1.2*u
	standR := 7.8 * u
	drawFloatingBallArc(pix, winW, winH, cx, standCY, standR, 1.15*u, 0, math.Pi, r, g, b, alpha*0.95)
	drawCircle(pix, winW, winH, cx-standR, standCY, 1.15*u, r, g, b, alpha*0.95)
	drawCircle(pix, winW, winH, cx+standR, standCY, 1.15*u, r, g, b, alpha*0.95)
	// 竖杆与底座。
	drawSegment(pix, winW, winH, cx, cy+6.4*u, cx, cy+9.4*u, 1.15*u, r, g, b, alpha*0.95)
	drawSegment(pix, winW, winH, cx-4.4*u, cy+9.7*u, cx+4.4*u, cy+9.7*u, 1.15*u, r, g, b, alpha*0.95)
}

func drawFloatingBallWaveform(pix []byte, winW, winH int, cx, cy, u, level, phase float64, alpha float64) {
	if alpha <= 0 {
		return
	}
	level = clamp01(level)
	weights := [5]float64{0.45, 0.78, 1.0, 0.72, 0.50}
	offsets := [5]float64{-10.0, -5.0, 0.0, 5.0, 10.0}
	const r, g, b = 255.0, 240.0, 240.0
	for i := range offsets {
		osc := 0.72 + 0.28*math.Sin(phase*7.0+float64(i)*1.25)
		hh := (2.6 + (2.0+7.6*level*weights[i])*osc) * u
		if hh < 2.4*u {
			hh = 2.4 * u
		}
		drawCapsule(pix, winW, winH, cx+offsets[i]*u, cy, 1.55*u, hh, 0, r, g, b, alpha)
	}
}

// compositeFloatingBall 将圆形磨砂玻璃悬浮球绘制到预乘 BGRA 缓冲区。
// state/level/phase 由调用方注入，便于纯像素测试与动画驱动。
func compositeFloatingBall(pix []byte, lay floatingBallLayout, state floatingBallVisualState, hovered, pressed, dragging bool, level, phase float64) error {
	winW := int(lay.size)
	winH := int(lay.size)
	if winW <= 0 || winH <= 0 || len(pix) != winW*winH*4 {
		return fmt.Errorf("floating ball composite: invalid surface %dx%d len=%d", winW, winH, len(pix))
	}
	clear(pix)
	u := lay.unit
	if u <= 0 {
		u = 1
	}
	blocked := state == floatingBallVisualBlocked
	iconState := state
	if blocked {
		iconState = floatingBallVisualIdle
	}
	radius := lay.radius
	if radius <= 0 {
		radius = float64(lay.size)/2 - 0.5*u
	}
	cx := float64(winW) / 2
	cy := float64(winH) / 2

	accent := colorF{196, 202, 220}
	active := false
	switch state {
	case floatingBallVisualPreparing:
		accent = levelColorF(OverlayPreparing)
		active = true
	case floatingBallVisualRecording:
		accent = levelColorF(OverlayRecording)
		active = true
	case floatingBallVisualFinishing:
		accent = levelColorF(OverlayWorking)
		active = true
	case floatingBallVisualBlocked:
		accent = colorF{154, 163, 186}
	}
	pulse := 0.5 + 0.5*math.Sin(phase*6.2)
	effectiveHover := (hovered || dragging) && !blocked

	baseAlpha := 0.86
	if effectiveHover {
		baseAlpha = 0.92
	}
	if pressed && !blocked {
		baseAlpha = 0.96
	}
	if blocked {
		baseAlpha = 0.46
	}
	edgeAA := 0.75

	for y := 0; y < winH; y++ {
		py := float64(y) + 0.5
		row := y * winW * 4
		for x := 0; x < winW; x++ {
			px := float64(x) + 0.5
			dx := px - cx
			dy := py - cy
			dist := math.Hypot(dx, dy)
			d := dist - radius
			if d >= edgeAA {
				continue
			}
			cov := smoothstep(edgeAA, -edgeAA, d)
			if cov <= 0 {
				continue
			}
			idx := row + x*4
			yRel := clamp01((py - (cy - radius)) / (2 * radius))
			noise := glassNoise[((y&63)<<6)|(x&63)]

			bgR := lerp(32, 14, yRel) + noise*5
			bgG := lerp(36, 17, yRel) + noise*5
			bgB := lerp(50, 27, yRel) + noise*6
			bgA := lerp(baseAlpha*0.92, baseAlpha*1.04, yRel) + noise*0.014
			if bgA > 0.98 {
				bgA = 0.98
			}
			overPixel(pix, idx, bgR, bgG, bgB, clamp01(bgA)*cov)

			if active {
				overPixel(pix, idx, accent.r, accent.g, accent.b, (0.085+0.055*pulse)*cov)
			} else if effectiveHover {
				overPixel(pix, idx, accent.r, accent.g, accent.b, 0.06*cov)
			}

			if yRel < 0.50 {
				sheen := 1 - yRel/0.50
				overPixel(pix, idx, 255, 255, 255, sheen*sheen*0.16*cov)
			}
			if yRel > 0.84 {
				t := (yRel - 0.84) / 0.16
				overPixel(pix, idx, 255, 255, 255, t*t*0.05*cov)
			}

			// 玻璃边缘高光。
			if d > -(lay.borderW + edgeAA) {
				innerCov := smoothstep(edgeAA, -edgeAA, d+lay.borderW)
				ring := cov - innerCov
				if ring > 0 {
					var ba float64
					if yRel < 0.5 {
						ba = lerp(0.54, 0.18, yRel/0.5)
					} else {
						ba = lerp(0.18, 0.10, (yRel-0.5)/0.5)
					}
					overPixel(pix, idx, 255, 255, 255, clamp01(ring)*ba)
				}
			}

			// 录制/准备/收尾强调色环；空闲悬停/拖动时保留轻量提示环。
			ringW := 0.0
			ringAlpha := 0.0
			if active {
				ringW = 2.8 * u
				ringAlpha = 0.72 + 0.22*pulse
				if iconState == floatingBallVisualRecording {
					ringW = 3.1 * u
				}
				if pressed {
					ringAlpha = 0.96
				}
			} else if effectiveHover || (pressed && !blocked) {
				ringW = 1.5 * u
				ringAlpha = 0.42
				if pressed && !blocked {
					ringAlpha = 0.62
				}
			}
			if ringW > 0 && ringAlpha > 0 && d > -(ringW+edgeAA) {
				innerCov := smoothstep(edgeAA, -edgeAA, d+ringW)
				ring := cov - innerCov
				if ring > 0 {
					overPixel(pix, idx, accent.r, accent.g, accent.b, clamp01(ring*ringAlpha))
				}
			}
		}
	}

	iconAlpha := 0.96
	if blocked {
		iconAlpha = 0.42
	} else if pressed {
		iconAlpha = 1.0
	}
	if iconState == floatingBallVisualRecording {
		drawFloatingBallWaveform(pix, winW, winH, cx, cy, u, level, phase, iconAlpha)
	} else {
		drawFloatingBallMic(pix, winW, winH, cx, cy, u, iconAlpha)
	}
	return nil
}
