//go:build windows

package tray

import (
	"log"
	"strings"
	"unicode/utf8"
	"unsafe"

	"online_asr_go/internal/core/config"
	"online_asr_go/internal/platform/windows/store"
)

const (
	subtitlePlaceholder        = "实时字幕 · 等待语音…"
	subtitleStoppedPlaceholder = "实时字幕 · 已停止"
)

// ---- 实时字幕对外 API（由字幕引擎在任意 goroutine 调用） ----

func (a *App) OnSubtitleToggle(fn func()) {
	a.mu.Lock()
	a.onSubtitleToggle = fn
	a.mu.Unlock()
}

func (a *App) SetSubtitleActive(active bool) {
	a.mu.Lock()
	changed := a.subtitleActive != active
	a.subtitleActive = active
	a.mu.Unlock()
	if changed && a.hwnd != 0 {
		procPostMessageW.Call(a.hwnd, WM_TRAY_UPDATE, 0, 0)
	}
}

func (a *App) ShowSubtitleOverlay(status, text string, level OverlayLevel) {
	a.mu.Lock()
	statusChanged := a.subStatus != status || a.subLevel != level
	a.subStatus = status
	a.subText = text
	a.subLevel = level
	a.subtitleHidden = false
	a.overlay = OverlayState{
		Status:   status,
		Text:     text,
		Level:    level,
		Anchor:   0,
		Visible:  true,
		Subtitle: true,
	}
	post := a.postOverlayUpdateLocked()
	notifyTray := statusChanged && a.subtitleActive
	a.mu.Unlock()
	if post {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
	// 字幕窗出现时关闭启动/剪贴板 Toast，避免遮挡或重复提示。
	a.postToastDismiss()
	if notifyTray && a.hwnd != 0 {
		procPostMessageW.Call(a.hwnd, WM_TRAY_UPDATE, 0, 0)
	}
}

func (a *App) UpdateSubtitleOverlay(status, text string, level OverlayLevel) {
	a.mu.Lock()
	statusChanged := a.subStatus != status || a.subLevel != level
	a.subStatus = status
	a.subText = text
	a.subLevel = level
	var post bool
	if !a.subtitleHidden {
		a.overlay.Status = status
		a.overlay.Text = text
		a.overlay.Level = level
		a.overlay.Anchor = 0
		a.overlay.Subtitle = true
		a.overlay.Visible = true
		post = a.postOverlayUpdateLocked()
	}
	notifyTray := statusChanged && a.subtitleActive
	a.mu.Unlock()
	if post {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
	if notifyTray && a.hwnd != 0 {
		procPostMessageW.Call(a.hwnd, WM_TRAY_UPDATE, 0, 0)
	}
}

func (a *App) SetSubtitleText(text string) {
	a.mu.Lock()
	a.subText = text
	var post bool
	if !a.subtitleHidden {
		a.overlay.Text = text
		a.overlay.Anchor = 0
		a.overlay.Subtitle = true
		a.overlay.Visible = true
		post = a.postOverlayUpdateLocked()
	}
	a.mu.Unlock()
	if post {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
}

func (a *App) SetSubtitleStatus(status string, level OverlayLevel) {
	a.mu.Lock()
	statusChanged := a.subStatus != status || a.subLevel != level
	a.subStatus = status
	a.subLevel = level
	var post bool
	if !a.subtitleHidden && a.overlay.Subtitle {
		a.overlay.Status = status
		a.overlay.Level = level
		if a.overlay.Visible {
			post = a.postOverlayUpdateLocked()
		}
	}
	notifyTray := statusChanged && a.subtitleActive
	a.mu.Unlock()
	if post {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
	if notifyTray && a.hwnd != 0 {
		procPostMessageW.Call(a.hwnd, WM_TRAY_UPDATE, 0, 0)
	}
}

func (a *App) SetSubtitleFullText(text string) {
	a.mu.Lock()
	a.subtitleFullText = text
	a.mu.Unlock()
}

// ---- 托盘/热键触发 ----

func (a *App) handleSubtitleToggle() {
	a.mu.Lock()
	fn := a.onSubtitleToggle
	a.mu.Unlock()
	if fn == nil {
		log.Printf("[TRAY] subtitle toggle requested but no handler")
		return
	}
	go fn()
}

// HideSubtitleOverlay 可靠隐藏字幕悬浮窗并停止动画/渲染定时器。
// 只隐藏显示状态，保留 subtitleFullText、subText/subStatus 等历史内容，
// 后续仍可从托盘“显示字幕窗口”恢复或“复制全部字幕”。
func (a *App) HideSubtitleOverlay() {
	a.mu.Lock()
	a.subtitleHidden = true
	var post bool
	if a.overlay.Subtitle && a.overlay.Visible {
		a.overlay.Visible = false
		post = a.postOverlayUpdateLocked()
	}
	a.mu.Unlock()
	if post {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
}

func (a *App) hideSubtitleWindow() {
	a.HideSubtitleOverlay()
}

func (a *App) showSubtitleWindow() {
	a.mu.Lock()
	a.subtitleHidden = false
	if !a.overlay.Subtitle || !a.overlay.Visible {
		status := a.subStatus
		if strings.TrimSpace(status) == "" {
			status = "实时字幕"
			if a.subtitleActive {
				status = "实时字幕 · 聆听中"
			}
		}
		a.overlay = OverlayState{
			Status:   status,
			Text:     a.subText,
			Level:    a.subLevel,
			Anchor:   0,
			Visible:  true,
			Subtitle: true,
		}
	} else {
		a.overlay.Visible = true
		a.overlay.Subtitle = true
	}
	post := a.postOverlayUpdateLocked()
	a.mu.Unlock()
	if post {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
}

func (a *App) clearSubtitle() {
	a.mu.Lock()
	a.subtitleFullText = ""
	a.subText = ""
	var post bool
	if a.overlay.Subtitle {
		a.overlay.Text = ""
		if a.overlay.Visible {
			post = a.postOverlayUpdateLocked()
		}
	}
	a.mu.Unlock()
	if post {
		procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
	}
}

// ---- 配置读写/热键 ----

func (a *App) subtitleConfig() config.SubtitleConfig {
	a.mu.Lock()
	cfg := a.subtitleCfg
	a.mu.Unlock()
	return config.NormalizeSubtitleConfig(cfg)
}

func (a *App) setSubtitleConfig(cfg config.SubtitleConfig) {
	cfg = config.NormalizeSubtitleConfig(cfg)
	a.mu.Lock()
	a.subtitleCfg = cfg
	a.mu.Unlock()
}

func (a *App) subtitleHotkeyKey() string {
	cfg := a.subtitleConfig()
	key := strings.TrimSpace(cfg.Hotkey)
	if key == "" {
		key = config.DefaultSubtitleHotkey
	}
	return key
}

func (a *App) loadSubtitleConfig() {
	cfg, err := store.LoadSubtitleConfig()
	if err != nil {
		log.Printf("[CONFIG] load subtitle config failed: %v (using defaults)", err)
		cfg = config.DefaultSubtitleConfig()
	}
	cfg = config.NormalizeSubtitleConfig(cfg)
	if _, _, _, err := ParseHotkey(cfg.Hotkey); err != nil {
		log.Printf("[CONFIG] bad subtitle hotkey %q: %v (using %s)", cfg.Hotkey, err, config.DefaultSubtitleHotkey)
		cfg.Hotkey = config.DefaultSubtitleHotkey
	}
	a.setSubtitleConfig(cfg)
	log.Printf("[CONFIG] Subtitle: hotkey=%s size=%d lines=%d opacity=%d width=%d clickThrough=%v locked=%v customPos=%v",
		cfg.Hotkey, cfg.FontSize, cfg.Lines, cfg.Opacity, cfg.Width, cfg.ClickThrough, cfg.Locked, cfg.HasCustomPos)
}

func (a *App) registerSubtitleHotkeyWithFallback(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	cfg := a.subtitleConfig()
	type candidate struct {
		mod, vk uintptr
		name    string
	}
	var candidates []candidate
	addCandidate := func(name string, mod, vk uintptr) {
		if hotkeyCfg.enabled && mod == hotkeyCfg.Mod && vk == hotkeyCfg.Vk {
			return
		}
		for _, c := range candidates {
			if c.mod == mod && c.vk == vk {
				return
			}
		}
		candidates = append(candidates, candidate{mod: mod, vk: vk, name: name})
	}
	if mod, vk, name, err := ParseHotkey(cfg.Hotkey); err == nil {
		addCandidate(name, mod, vk)
	}
	fallbacks := []struct {
		mod, vk uintptr
		name    string
	}{
		{2 | MOD_ALT, 0x48, "Ctrl+Alt+H"},
		{2 | MOD_ALT, 0x4A, "Ctrl+Alt+J"},
		{2 | 4, 0x48, "Ctrl+Shift+H"},
		{2 | 4, 0x4A, "Ctrl+Shift+J"},
	}
	for _, fb := range fallbacks {
		addCandidate(fb.name, fb.mod, fb.vk)
	}

	for i, c := range candidates {
		r, _, _ := procRegisterHotKey.Call(hwnd, hotkeyIDSubtitle, c.mod, c.vk)
		if r != 0 {
			cfg.Hotkey = c.name
			cfg = config.NormalizeSubtitleConfig(cfg)
			a.setSubtitleConfig(cfg)
			a.subtitleHotkeyRegistered = true
			if i > 0 {
				log.Printf("[HOTKEY] subtitle configured hotkey unavailable, using fallback %s", c.name)
			} else {
				log.Printf("[HOTKEY] subtitle %s ready", c.name)
			}
			return
		}
	}
	a.subtitleHotkeyRegistered = false
	log.Printf("[ERROR] Could not register subtitle hotkey!")
}

// applySubtitleConfigUI 在 UI 线程应用字幕配置：更新内存、重建字体与布局并即时刷新悬浮窗/托盘。
func (a *App) applySubtitleConfigUI(cfg config.SubtitleConfig) {
	cfg = config.NormalizeSubtitleConfig(cfg)
	a.mu.Lock()
	a.subtitleCfg = cfg
	refresh := a.overlay.Subtitle && a.overlay.Visible
	postOverlay := false
	if refresh {
		postOverlay = a.postOverlayUpdateLocked()
	}
	a.mu.Unlock()

	a.layoutCacheValid = false
	a.recreateFonts()
	if a.hwnd != 0 {
		if postOverlay {
			procPostMessageW.Call(a.hwnd, WM_UPDATE_OVERLAY, 0, 0)
		}
		procPostMessageW.Call(a.hwnd, WM_TRAY_UPDATE, 0, 0)
	}
}

// ---- 字幕文本尾窗截断与位置 ----

// subtitleDisplayText 返回用于渲染的字幕正文：过滤占位文案，并对字幕长文本只保留有界尾部，
// 避免累计字幕导致 2x 超采样文字 mask 过大。
func subtitleDisplayText(st OverlayState, lay overlayLayout) string {
	body := normalizeOverlayText(st.Text)
	if !st.Subtitle || body == "" {
		return body
	}
	return truncateSubtitleTail(body, lay.lines, lay.textW, lay.fontSize, lay.dpi)
}

func truncateSubtitleTail(text string, lines int, textW int32, fontSize, dpi int) string {
	if text == "" {
		return ""
	}
	if lines < 1 {
		lines = 1
	}
	// 字幕正文按句分行：先保留最近 lines+2 个换行行（可见行 + 滚动/折行缓冲），
	// 避免按字符数估算在半角英文等文本下误删可见行。
	if strings.Contains(text, "\n") {
		parts := strings.Split(text, "\n")
		if keep := lines + 2; len(parts) > keep {
			parts = parts[len(parts)-keep:]
			text = strings.Join(parts, "\n")
		}
	}
	u := float64(dpi) / 96.0
	if u <= 0 {
		u = 1
	}
	fontPx := float64(fontSize) * u
	if fontPx < 8 {
		fontPx = 8
	}
	charsPerLine := int(float64(textW) / fontPx)
	if charsPerLine < 6 {
		charsPerLine = 6
	}
	// 单行过长/无换行时仍按尾部字符上限截断，防止文字 mask 过大；
	// 按 2 倍余量兼容半角英文宽度，最多保留 2000 字符。
	limit := charsPerLine * (lines + 2) * 2
	if limit < 160 {
		limit = 160
	}
	if limit > 2000 {
		limit = 2000
	}
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return strings.TrimLeft(string(runes[len(runes)-limit:]), " \t\r\n")
}

func (a *App) subtitleDragAllowed() bool {
	cfg := a.subtitleConfig()
	return !cfg.ClickThrough && !cfg.Locked
}

func (a *App) saveSubtitlePosition(x, y int32) {
	a.mu.Lock()
	cfg := a.subtitleCfg
	cfg.PosX = int(x)
	cfg.PosY = int(y)
	cfg.HasCustomPos = true
	a.subtitleCfg = config.NormalizeSubtitleConfig(cfg)
	cfg = a.subtitleCfg
	a.mu.Unlock()
	if err := store.SaveSubtitleConfig(cfg); err != nil {
		log.Printf("[SUBTITLE] save position failed: %v", err)
	}
}

func (a *App) clampSubtitlePos(x, y, winW, winH int32) (int32, int32) {
	var work RECT
	cx := x + winW/2
	cy := y + winH/2
	packed := uintptr(uint32(cx)) | uintptr(uint32(cy))<<32
	mon, _, _ := procMonitorFromPoint.Call(packed, MONITOR_DEFAULTTONEAREST)
	if mon != 0 {
		var mi MONITORINFO
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		if ok, _, _ := procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
			work = mi.RcWork
		}
	}
	if work.Right <= work.Left || work.Bottom <= work.Top {
		vx := int32(getSystemMetrics(76))
		vy := int32(getSystemMetrics(77))
		vw := int32(getSystemMetrics(78))
		vh := int32(getSystemMetrics(79))
		if vw > 0 && vh > 0 {
			work = RECT{Left: vx, Top: vy, Right: vx + vw, Bottom: vy + vh}
		} else {
			work = workAreaForAnchor(0)
		}
	}
	return clampPosInWork(work, x, y, winW, winH)
}

func clampPosInWork(work RECT, x, y, winW, winH int32) (int32, int32) {
	if winW > work.Right-work.Left {
		x = work.Left
	} else {
		if x < work.Left {
			x = work.Left
		}
		if maxX := work.Right - winW; x > maxX {
			x = maxX
		}
	}
	if winH > work.Bottom-work.Top {
		y = work.Top
	} else {
		if y < work.Top {
			y = work.Top
		}
		if maxY := work.Bottom - winH; y > maxY {
			y = maxY
		}
	}
	return x, y
}
