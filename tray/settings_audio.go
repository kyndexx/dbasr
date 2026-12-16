package tray

import (
	"fmt"
	"log"
	"strings"

	"online_asr_go/mic"
	"online_asr_go/store"
)

const (
	settingsPageMain = iota
	settingsPageDictMic
	settingsPageSubtitleAudio
)

const settingsAudioMaxRows = 10

type settingsAudioOption struct {
	source   string
	deviceID uint32
	label    string
}

type settingsAudioLayout struct {
	w, h     int32
	pad      int32
	backBtn  settingsRECT
	title    settingsRECT
	closeBtn settingsRECT
	heading  settingsRECT
	current  settingsRECT
	listTop  int32
	rowH     int32
	rowGap   int32
	info     settingsRECT
	hint     settingsRECT
}

func dictationMicDisplayName() string {
	preferred := mic.PreferredDeviceID()
	if preferred == 0 || preferred == mic.DefaultDeviceID {
		return "系统默认（自动选择）"
	}
	devices, err := mic.ListDevices()
	if err != nil {
		log.Printf("[SETTINGS] list input devices failed: %v", err)
		return "系统默认（自动选择）"
	}
	for i, dev := range devices {
		if dev.ID == preferred {
			name := strings.TrimSpace(dev.Name)
			if name == "" {
				name = fmt.Sprintf("麦克风 %d", i+1)
			}
			return name
		}
	}
	return "系统默认（自动选择）"
}

func (s *settingsState) refreshAudioInputs() {
	s.dictMicName = dictationMicDisplayName()
	s.subInputName = subtitleAudioInputName()
}

func (s *settingsState) audioLayout() settingsAudioLayout {
	main := s.layout()
	w, h := main.w, main.h
	pad := s.scale(24)
	closeSize := s.scale(32)
	closeTop := s.scale(12)
	closeBtn := settingsRECT{
		Left:   w - s.scale(22) - closeSize,
		Top:    closeTop,
		Right:  w - s.scale(22),
		Bottom: closeTop + closeSize,
	}
	backW := s.scale(70)
	backH := s.scale(32)
	backTop := s.scale(12)
	backBtn := settingsRECT{Left: pad, Top: backTop, Right: pad + backW, Bottom: backTop + backH}
	title := settingsRECT{
		Left:   backBtn.Right + s.scale(10),
		Top:    s.scale(14),
		Right:  closeBtn.Left - s.scale(8),
		Bottom: s.scale(44),
	}
	heading := settingsRECT{Left: pad, Top: s.scale(60), Right: w - pad, Bottom: s.scale(80)}
	current := settingsRECT{Left: pad, Top: s.scale(82), Right: w - pad, Bottom: s.scale(102)}
	rowH := s.scale(40)
	rowGap := s.scale(6)
	listTop := s.scale(112)
	hintH := s.scale(18)
	hintBottom := h - s.scale(16)
	hint := settingsRECT{Left: pad, Top: hintBottom - hintH, Right: w - pad, Bottom: hintBottom}
	infoH := s.scale(40)
	infoBottom := hint.Top - s.scale(8)
	info := settingsRECT{Left: pad, Top: infoBottom - infoH, Right: w - pad, Bottom: infoBottom}
	return settingsAudioLayout{
		w:        w,
		h:        h,
		pad:      pad,
		backBtn:  backBtn,
		title:    title,
		closeBtn: closeBtn,
		heading:  heading,
		current:  current,
		listTop:  listTop,
		rowH:     rowH,
		rowGap:   rowGap,
		info:     info,
		hint:     hint,
	}
}

func settingsAudioVisibleRows(n int) int {
	if n < 1 {
		return 1
	}
	if n > settingsAudioMaxRows {
		return settingsAudioMaxRows
	}
	return n
}

func settingsAudioMaxScroll(n int) int {
	if n > settingsAudioMaxRows {
		return n - settingsAudioMaxRows
	}
	return 0
}

func (s *settingsState) clampAudioScroll() {
	if s.audioScroll < 0 {
		s.audioScroll = 0
	}
	if max := settingsAudioMaxScroll(len(s.audioItems)); s.audioScroll > max {
		s.audioScroll = max
	}
}

func (s *settingsState) ensureAudioSelectedVisible() {
	n := len(s.audioItems)
	if n == 0 {
		s.audioSelected = 0
		s.audioScroll = 0
		return
	}
	if s.audioSelected < 0 {
		s.audioSelected = 0
	}
	if s.audioSelected >= n {
		s.audioSelected = n - 1
	}
	vis := settingsAudioVisibleRows(n)
	if s.audioSelected < s.audioScroll {
		s.audioScroll = s.audioSelected
	}
	if s.audioSelected >= s.audioScroll+vis {
		s.audioScroll = s.audioSelected - vis + 1
	}
	s.clampAudioScroll()
}

func (s *settingsState) audioRowRect(lay settingsAudioLayout, idx int) (settingsRECT, bool) {
	vis := settingsAudioVisibleRows(len(s.audioItems))
	slot := idx - s.audioScroll
	if slot < 0 || slot >= vis {
		return settingsRECT{}, false
	}
	top := lay.listTop + int32(slot)*(lay.rowH+lay.rowGap)
	return settingsRECT{
		Left:   lay.pad,
		Top:    top,
		Right:  lay.w - lay.pad,
		Bottom: top + lay.rowH,
	}, true
}

func (s *settingsState) audioHitTest(x, y int32) int {
	lay := s.audioLayout()
	if settingsContains(lay.closeBtn, x, y) {
		return settingsHitClose
	}
	if settingsContains(lay.backBtn, x, y) {
		return settingsHitBack
	}
	n := len(s.audioItems)
	vis := settingsAudioVisibleRows(n)
	start := s.audioScroll
	if start < 0 {
		start = 0
	}
	end := start + vis
	if end > n {
		end = n
	}
	for i := start; i < end; i++ {
		if r, ok := s.audioRowRect(lay, i); ok && settingsContains(r, x, y) {
			return settingsHitSubItemBase + i
		}
	}
	return settingsHitNone
}

func (s *settingsState) openAudioPage(page int) {
	if page != settingsPageDictMic && page != settingsPageSubtitleAudio {
		return
	}
	s.recording = false
	s.recordingSub = false
	s.page = page
	s.hover = settingsHitNone
	s.pressed = settingsHitNone
	s.subStatus = ""
	s.subStatusLevel = settingsStatusNeutral
	s.audioSelected = 0
	s.audioScroll = 0
	if page == settingsPageDictMic {
		s.loadDictMicEntries()
	} else {
		s.loadSubtitleAudioEntries()
	}
	s.ensureAudioSelectedVisible()
	if s.hwnd != 0 {
		procSettingsSetFocus.Call(s.hwnd)
	}
	s.invalidate()
}

func (s *settingsState) returnToMainPage(status string, level int) {
	s.page = settingsPageMain
	s.hover = settingsHitNone
	s.pressed = settingsHitNone
	s.subStatus = ""
	s.subStatusLevel = settingsStatusNeutral
	s.audioItems = nil
	s.audioCurrentIdx = -1
	s.audioCurrentName = ""
	s.audioSelected = 0
	s.audioScroll = 0
	s.audioDevicesErr = nil
	if status != "" {
		s.status = status
		s.statusLevel = level
	}
	s.invalidate()
}

func (s *settingsState) loadDictMicEntries() {
	devices, err := mic.ListDevices()
	s.audioDevicesErr = err
	if err != nil {
		log.Printf("[SETTINGS] list input devices failed: %v", err)
		devices = nil
	}
	items := make([]settingsAudioOption, 0, len(devices)+1)
	items = append(items, settingsAudioOption{
		deviceID: mic.DefaultDeviceID,
		label:    "系统默认（自动选择）",
	})
	for i, dev := range devices {
		label := strings.TrimSpace(dev.Name)
		if label == "" {
			label = fmt.Sprintf("麦克风 %d", i+1)
		}
		if dev.IsDefault {
			label += " · 系统默认设备"
		}
		items = append(items, settingsAudioOption{
			deviceID: dev.ID,
			label:    label,
		})
	}
	s.audioItems = items

	currentID := mic.PreferredDeviceID()
	if currentID == 0 {
		currentID = mic.DefaultDeviceID
	}
	currentIdx := -1
	for i := range items {
		if items[i].deviceID == currentID {
			currentIdx = i
			break
		}
	}
	s.audioCurrentIdx = currentIdx
	if currentIdx >= 0 {
		s.audioCurrentName = items[currentIdx].label
		s.audioSelected = currentIdx
	} else {
		s.audioCurrentName = fmt.Sprintf("设备不可用（ID %d）", currentID)
		s.audioSelected = 0
	}
	s.audioScroll = 0
}

func (s *settingsState) loadSubtitleAudioEntries() {
	devices, err := mic.ListDevices()
	s.audioDevicesErr = err
	if err != nil {
		log.Printf("[SETTINGS] list input devices failed: %v", err)
		devices = nil
	}
	items := make([]settingsAudioOption, 0, len(devices)+2)
	items = append(items,
		settingsAudioOption{
			source:   store.AudioSourceSystem,
			deviceID: mic.DefaultDeviceID,
			label:    "系统声音（默认，捕获电脑播放声音）",
		},
		settingsAudioOption{
			source:   store.AudioSourceMic,
			deviceID: mic.DefaultDeviceID,
			label:    "麦克风：系统默认（自动选择）",
		},
	)
	for i, dev := range devices {
		label := subtitleMicDisplayName(dev.Name, fmt.Sprintf("麦克风 %d", i+1))
		if dev.IsDefault {
			label += " · 系统默认设备"
		}
		items = append(items, settingsAudioOption{
			source:   store.AudioSourceMic,
			deviceID: dev.ID,
			label:    label,
		})
	}
	s.audioItems = items

	source, deviceID, loadErr := store.LoadSubtitleAudioSource()
	if loadErr != nil {
		log.Printf("[SETTINGS] load subtitle audio source failed: %v", loadErr)
		s.subStatus = "读取当前字幕输入设置失败"
		s.subStatusLevel = settingsStatusError
		source = store.AudioSourceSystem
		deviceID = mic.DefaultDeviceID
	}
	currentIdx := -1
	if source == store.AudioSourceMic {
		if deviceID == 0 || deviceID == mic.DefaultDeviceID {
			currentIdx = 1
		} else {
			for i := 2; i < len(items); i++ {
				if items[i].source == store.AudioSourceMic && items[i].deviceID == deviceID {
					currentIdx = i
					break
				}
			}
			if currentIdx < 0 {
				s.audioCurrentName = fmt.Sprintf("麦克风：设备不可用（ID %d）", deviceID)
			}
		}
	} else {
		currentIdx = 0
	}
	s.audioCurrentIdx = currentIdx
	if currentIdx >= 0 {
		s.audioCurrentName = items[currentIdx].label
		s.audioSelected = currentIdx
	} else {
		s.audioSelected = 0
	}
	s.audioScroll = 0
}

func (s *settingsState) audioMoveSelection(vk uintptr) {
	n := len(s.audioItems)
	if n == 0 {
		return
	}
	switch vk {
	case settingsVKNavUp:
		if s.audioSelected > 0 {
			s.audioSelected--
		} else {
			s.audioSelected = n - 1
		}
	case settingsVKNavDown:
		if s.audioSelected < n-1 {
			s.audioSelected++
		} else {
			s.audioSelected = 0
		}
	case settingsVKNavHome:
		s.audioSelected = 0
	case settingsVKNavEnd:
		s.audioSelected = n - 1
	case settingsVKNavPrior:
		s.audioSelected -= settingsAudioVisibleRows(n)
		if s.audioSelected < 0 {
			s.audioSelected = 0
		}
	case settingsVKNavNext:
		s.audioSelected += settingsAudioVisibleRows(n)
		if s.audioSelected >= n {
			s.audioSelected = n - 1
		}
	default:
		return
	}
	s.ensureAudioSelectedVisible()
	s.invalidate()
}

func (s *settingsState) handleAudioPageKey(vk uintptr, lParam uintptr) bool {
	repeat := lParam&(1<<30) != 0
	switch vk {
	case settingsVKEscape:
		if !repeat {
			s.returnToMainPage("", settingsStatusNeutral)
		}
		return true
	case settingsVKReturn:
		if !repeat {
			s.audioApplySelected()
		}
		return true
	case settingsVKNavUp, settingsVKNavDown, settingsVKNavHome, settingsVKNavEnd, settingsVKNavPrior, settingsVKNavNext:
		s.audioMoveSelection(vk)
		return true
	}
	return false
}

func (s *settingsState) handleAudioWheel(delta int32) {
	if s.page == settingsPageMain {
		return
	}
	if settingsAudioMaxScroll(len(s.audioItems)) <= 0 {
		return
	}
	if delta > 0 {
		s.audioScroll--
	} else if delta < 0 {
		s.audioScroll++
	}
	s.clampAudioScroll()
	s.invalidate()
}

func (s *settingsState) audioApplySelected() {
	if s.audioSelected < 0 || s.audioSelected >= len(s.audioItems) {
		return
	}
	switch s.page {
	case settingsPageDictMic:
		s.applyDictMicOption(s.audioSelected)
	case settingsPageSubtitleAudio:
		s.applySubtitleAudioOption(s.audioSelected)
	}
}

func (s *settingsState) applyDictMicOption(idx int) {
	if idx < 0 || idx >= len(s.audioItems) {
		return
	}
	item := s.audioItems[idx]
	if err := store.SaveInputDeviceID(item.deviceID); err != nil {
		log.Printf("[SETTINGS] save input device %d failed: %v", item.deviceID, err)
		s.subStatus = "保存失败：" + err.Error()
		s.subStatusLevel = settingsStatusError
		s.invalidate()
		return
	}
	mic.SetPreferredDeviceID(item.deviceID)
	log.Printf("[SETTINGS] input device selected id=%d name=%q", item.deviceID, item.label)
	s.refreshAudioInputs()
	s.returnToMainPage("已保存听写麦克风："+item.label, settingsStatusSuccess)
}

func (s *settingsState) applySubtitleAudioOption(idx int) {
	if idx < 0 || idx >= len(s.audioItems) {
		return
	}
	item := s.audioItems[idx]
	if err := store.SaveSubtitleAudioSource(item.source, item.deviceID); err != nil {
		log.Printf("[SETTINGS] save subtitle audio source failed: %v", err)
		s.subStatus = "保存失败：" + err.Error()
		s.subStatusLevel = settingsStatusError
		s.invalidate()
		return
	}
	log.Printf("[SETTINGS] subtitle audio selected source=%s deviceID=%d label=%q", item.source, item.deviceID, item.label)
	s.refreshAudioInputs()
	s.returnToMainPage("已保存字幕输入源："+s.subInputName, settingsStatusSuccess)
}

func (s *settingsState) audioInfo() (string, uintptr) {
	mutedColor := settingsRGB(154, 163, 186)
	successColor := settingsRGB(61, 220, 151)
	errorColor := settingsRGB(255, 107, 107)
	if s.subStatus != "" {
		switch s.subStatusLevel {
		case settingsStatusSuccess:
			return s.subStatus, successColor
		case settingsStatusError:
			return s.subStatus, errorColor
		default:
			return s.subStatus, mutedColor
		}
	}
	if s.audioDevicesErr != nil {
		return "枚举麦克风失败：" + s.audioDevicesErr.Error(), errorColor
	}
	if s.page == settingsPageDictMic && len(s.audioItems) <= 1 {
		return "未检测到麦克风输入设备；可选择“系统默认（自动选择）”或检查系统录音权限。", errorColor
	}
	return "选择后立即生效，设置保存在注册表中，不写入文件。", mutedColor
}

func (s *settingsState) paintAudioPageContent(hdc uintptr, w, h int32) {
	lay := s.audioLayout()
	textColor := settingsRGB(238, 240, 247)
	mutedColor := settingsRGB(154, 163, 186)
	sectionColor := settingsRGB(176, 184, 205)
	accentText := settingsRGB(180, 166, 255)

	// Back button
	backFill := s.brSurface
	backPen := s.penBorder
	backText := textColor
	if s.pressed == settingsHitBack {
		backFill = s.brSurfacePressed
		backPen = s.penAccent
		backText = accentText
	} else if s.hover == settingsHitBack {
		backFill = s.brSurfaceHover
		backPen = s.penAccent
		backText = accentText
	}
	settingsRoundRect(hdc, lay.backBtn, s.scale(8), backFill, backPen)
	settingsDrawText(hdc, s.fontBody, backText, "‹ 返回", lay.backBtn,
		settingsDTCenter|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)

	title := "听写麦克风"
	heading := "选择听写麦克风"
	if s.page == settingsPageSubtitleAudio {
		title = "字幕输入"
		heading = "选择字幕输入源"
	}
	settingsDrawText(hdc, s.fontTitle, textColor, title, lay.title,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTEndEllipsis|settingsDTNoPrefix)
	s.drawCloseButton(hdc, lay.closeBtn, mutedColor)

	settingsDrawText(hdc, s.fontBodyBold, sectionColor, heading, lay.heading,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTNoPrefix)
	curName := s.audioCurrentName
	if curName == "" {
		if s.page == settingsPageDictMic {
			curName = "系统默认（自动选择）"
		} else {
			curName = "系统声音（默认）"
		}
	}
	settingsDrawText(hdc, s.fontSmall, mutedColor, "当前："+curName, lay.current,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTEndEllipsis|settingsDTNoPrefix)

	// Option rows
	n := len(s.audioItems)
	vis := settingsAudioVisibleRows(n)
	start := s.audioScroll
	if start < 0 {
		start = 0
	}
	end := start + vis
	if end > n {
		end = n
	}
	for idx := start; idx < end; idx++ {
		r, ok := s.audioRowRect(lay, idx)
		if !ok {
			continue
		}
		hitID := settingsHitSubItemBase + idx
		fill := s.brSurface
		pen := s.penBorder
		if s.pressed == hitID {
			fill = s.brSurfacePressed
			pen = s.penAccent
		} else if idx == s.audioSelected {
			fill = s.brSelected
			pen = s.penAccent
		} else if s.hover == hitID {
			fill = s.brSurfaceHover
			pen = s.penAccent
		}
		settingsRoundRect(hdc, r, s.scale(10), fill, pen)

		it := s.audioItems[idx]
		labelRect := settingsRECT{
			Left:   r.Left + s.scale(14),
			Top:    r.Top,
			Right:  r.Right - s.scale(34),
			Bottom: r.Bottom,
		}
		settingsDrawText(hdc, s.fontBody, textColor, it.label, labelRect,
			settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTEndEllipsis|settingsDTNoPrefix)
		if idx == s.audioCurrentIdx {
			dot := s.scale(8)
			if dot < 4 {
				dot = 4
			}
			cx := r.Right - s.scale(20)
			cy := (r.Top + r.Bottom) / 2
			settingsFillEllipseBrush(hdc, cx, cy, dot, s.brAccent, s.nullPen)
		}
	}

	// Scrollbar
	if maxScroll := settingsAudioMaxScroll(n); maxScroll > 0 {
		trackW := s.scale(4)
		if trackW < 3 {
			trackW = 3
		}
		trackX := w - lay.pad + s.scale(6)
		trackTop := lay.listTop
		totalH := int32(settingsAudioMaxRows)*lay.rowH + int32(settingsAudioMaxRows-1)*lay.rowGap
		track := settingsRECT{Left: trackX, Top: trackTop, Right: trackX + trackW, Bottom: trackTop + totalH}
		trackRadius := trackW / 2
		settingsRoundRect(hdc, track, trackRadius, s.brDivider, s.nullPen)
		thumbH := totalH * int32(vis) / int32(n)
		minH := s.scale(24)
		if thumbH < minH {
			thumbH = minH
		}
		if thumbH > totalH {
			thumbH = totalH
		}
		travel := totalH - thumbH
		scroll := s.audioScroll
		if scroll < 0 {
			scroll = 0
		}
		if scroll > maxScroll {
			scroll = maxScroll
		}
		thumbTop := trackTop
		if travel > 0 {
			thumbTop += travel * int32(scroll) / int32(maxScroll)
		}
		thumb := settingsRECT{Left: trackX, Top: thumbTop, Right: trackX + trackW, Bottom: thumbTop + thumbH}
		settingsRoundRect(hdc, thumb, trackRadius, s.brScrollThumb, s.nullPen)
	}

	// Info / status line
	infoText, infoColor := s.audioInfo()
	settingsDrawText(hdc, s.fontBody, infoColor, infoText, lay.info,
		settingsDTLeft|settingsDTWordBreak|settingsDTNoPrefix)

	// Footer hint
	hintText := "↑↓ 选择 · Enter 保存 · Esc 返回 · 点击选项直接保存"
	if settingsAudioMaxScroll(n) > 0 {
		hintText = "滚轮/PageUp/PageDown 翻页 · " + hintText
	}
	settingsDrawText(hdc, s.fontSmall, mutedColor, hintText, lay.hint,
		settingsDTLeft|settingsDTSingleLine|settingsDTVCenter|settingsDTEndEllipsis|settingsDTNoPrefix)
}
