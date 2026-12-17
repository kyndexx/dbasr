//go:build windows

package tray

import (
	"fmt"
	"log"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"unsafe"

	"online_asr_go/internal/core/config"
	"online_asr_go/internal/platform/windows/mic"
	"online_asr_go/internal/platform/windows/store"
)

const (
	subAudioDlgWindowClass  = "DoubaoIMESubtitleAudioWindow"
	subAudioDlgTimerID      = 1
	subAudioDlgTimerCloseMs = 420

	subAudioMaxVisibleRows = 7
	subAudioHitSwitch      = -4
	subAudioHitRefresh     = -5
)

// 托盘内字幕输入源 UI 的依赖注入点，便于单测不触碰真实注册表/COM。
var (
	subtitleAudioLoadConfigFn     = store.LoadSubtitleAudioConfig
	subtitleAudioSaveConfigFn     = store.SaveSubtitleAudioConfig
	subtitleAudioSupportedFn      = mic.IsProcessLoopbackSupported
	subtitleAudioListProcessesFn  = mic.ListAudioProcesses
	subtitleAudioResolveProcessFn = mic.ResolveAudioProcess
	subtitleAudioListDevicesFn    = mic.ListDevices
)

type subtitleAudioOption struct {
	source           string
	deviceID         uint32
	processPath      string
	processPID       uint32
	processStartTime uint64
	label            string
	placeholder      bool
	missing          bool
	active           bool
}

// subAudioItem 兼容字幕输入对话框旧命名。
type subAudioItem = subtitleAudioOption

func defaultSubtitleAudioConfigUI() config.SubtitleAudioConfig {
	return config.SubtitleAudioConfig{
		Source:   config.AudioSourceSystem,
		DeviceID: mic.DefaultDeviceID,
	}
}

func sameSubtitleProcessPath(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func subtitleAudioProcessShortName(path string) string {
	p := strings.TrimSpace(path)
	if p == "" {
		return "指定程序"
	}
	base := filepath.Base(filepath.Clean(p))
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "指定程序"
	}
	return base
}

func subtitleAudioProcessLabel(name string, rootPID uint32, active bool, suffix string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "指定程序"
	}
	state := "未播放"
	if active {
		state = "播放中"
	}
	if suffix != "" {
		state = suffix
	}
	if rootPID != 0 {
		return fmt.Sprintf("指定程序：%s · PID %d · %s", name, rootPID, state)
	}
	return fmt.Sprintf("指定程序：%s · %s", name, state)
}

func subtitleProcessOptionMatchRank(cfg config.SubtitleAudioConfig, opt subtitleAudioOption) int {
	if cfg.Source != config.AudioSourceProcess || !sameSubtitleProcessPath(cfg.ProcessPath, opt.processPath) {
		return 0
	}
	rank := 1
	startKnown := cfg.ProcessStartTime != 0
	startMatch := startKnown && opt.processStartTime != 0 && opt.processStartTime == cfg.ProcessStartTime
	startConflict := startKnown && opt.processStartTime != 0 && opt.processStartTime != cfg.ProcessStartTime
	if cfg.ProcessPID != 0 && opt.processPID == cfg.ProcessPID && !startConflict {
		rank = 2
	}
	if startMatch {
		rank = 3
	}
	if startMatch && (cfg.ProcessPID == 0 || opt.processPID == cfg.ProcessPID) {
		rank = 4
	}
	return rank
}

// buildSubtitleAudioProcessOptions 构建指定程序列表（播放中优先），并返回当前
// 保存配置对应的行索引/名称。已保存程序不在列表时插入占位行：
// 正在运行但暂无音频会话 -> “运行中（暂无音频会话）”；找不到 -> “未运行（将回退系统声音）”。
// 占位行保留已保存的 ProcessPath/PID/StartTime，不丢配置。
func buildSubtitleAudioProcessOptions(cfg config.SubtitleAudioConfig, programs []mic.AudioProcessInfo) ([]subtitleAudioOption, int, string) {
	opts := make([]subtitleAudioOption, 0, len(programs)+1)
	for _, p := range programs {
		if p.RootPID == 0 {
			continue
		}
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = subtitleAudioProcessShortName(p.ExePath)
		}
		opts = append(opts, subtitleAudioOption{
			source:           config.AudioSourceProcess,
			deviceID:         mic.DefaultDeviceID,
			processPath:      strings.TrimSpace(p.ExePath),
			processPID:       p.RootPID,
			processStartTime: p.StartTime,
			label:            subtitleAudioProcessLabel(name, p.RootPID, p.Active, ""),
			active:           p.Active,
		})
	}
	sort.SliceStable(opts, func(i, j int) bool {
		if opts[i].active != opts[j].active {
			return opts[i].active
		}
		return strings.ToLower(opts[i].label) < strings.ToLower(opts[j].label)
	})

	bestIdx := -1
	bestRank := 0
	for i := range opts {
		if rank := subtitleProcessOptionMatchRank(cfg, opts[i]); rank > bestRank {
			bestRank = rank
			bestIdx = i
		}
	}
	if bestIdx >= 0 {
		return opts, bestIdx, opts[bestIdx].label
	}

	if cfg.Source == config.AudioSourceProcess && strings.TrimSpace(cfg.ProcessPath) != "" {
		short := subtitleAudioProcessShortName(cfg.ProcessPath)
		resolved, ok, err := subtitleAudioResolveProcessFn(cfg.ProcessPath, cfg.ProcessPID, cfg.ProcessStartTime)
		var item subtitleAudioOption
		if err == nil && ok && resolved.RootPID != 0 {
			name := strings.TrimSpace(resolved.Name)
			if name == "" {
				name = subtitleAudioProcessShortName(resolved.ExePath)
			}
			path := strings.TrimSpace(resolved.ExePath)
			if path == "" {
				path = cfg.ProcessPath
			}
			item = subtitleAudioOption{
				source:           config.AudioSourceProcess,
				deviceID:         mic.DefaultDeviceID,
				processPath:      path,
				processPID:       resolved.RootPID,
				processStartTime: resolved.StartTime,
				label:            subtitleAudioProcessLabel(name, resolved.RootPID, false, "运行中（暂无音频会话）"),
				placeholder:      true,
			}
		} else {
			item = subtitleAudioOption{
				source:           config.AudioSourceProcess,
				deviceID:         mic.DefaultDeviceID,
				processPath:      strings.TrimSpace(cfg.ProcessPath),
				processPID:       cfg.ProcessPID,
				processStartTime: cfg.ProcessStartTime,
				label:            fmt.Sprintf("指定程序：%s · 未运行（将回退系统声音）", short),
				placeholder:      true,
				missing:          true,
			}
		}
		opts = append([]subtitleAudioOption{item}, opts...)
		return opts, 0, item.label
	}
	return opts, -1, ""
}

func subtitleMicDisplayName(name string, fallback string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		name = fallback
	}
	if name == "" {
		return "麦克风"
	}
	lower := strings.ToLower(name)
	if strings.HasPrefix(name, "麦克风") || strings.HasPrefix(lower, "microphone") {
		return name
	}
	return "麦克风：" + name
}

func subtitleAudioInputName() string {
	cfg, err := subtitleAudioLoadConfigFn()
	if err != nil {
		log.Printf("[SUB][AUDIO] load subtitle audio config failed: %v", err)
		return "系统声音（默认）"
	}
	if cfg.Source == config.AudioSourceProcess && strings.TrimSpace(cfg.ProcessPath) != "" {
		name := subtitleAudioProcessShortName(cfg.ProcessPath)
		if !subtitleAudioSupportedFn() {
			return "指定程序：" + name + "（系统不支持，回退系统声音）"
		}
		if _, ok, rerr := subtitleAudioResolveProcessFn(cfg.ProcessPath, cfg.ProcessPID, cfg.ProcessStartTime); rerr == nil && !ok {
			return "指定程序：" + name + "（未运行，回退系统声音）"
		}
		return "指定程序：" + name
	}
	if cfg.Source != config.AudioSourceMic {
		return "系统声音（默认）"
	}
	deviceID := cfg.DeviceID
	if deviceID == 0 || deviceID == mic.DefaultDeviceID {
		return "麦克风：系统默认（自动选择）"
	}
	devices, derr := subtitleAudioListDevicesFn()
	if derr != nil {
		log.Printf("[SUB][AUDIO] list devices failed: %v", derr)
		return fmt.Sprintf("麦克风：设备不可用（ID %d）", deviceID)
	}
	for _, dev := range devices {
		if dev.ID == deviceID {
			return subtitleMicDisplayName(dev.Name, fmt.Sprintf("麦克风 %d", dev.ID+1))
		}
	}
	return fmt.Sprintf("麦克风：设备不可用（ID %d）", deviceID)
}

// ---- 字幕输入对话框 ----

type subAudioLayout struct {
	w, h       int32
	pad        int32
	title      RECT
	closeBtn   RECT
	curLabel   RECT
	curBox     RECT
	switchRow  RECT
	switchBox  RECT
	refreshBtn RECT
	listTop    int32
	rowH       int32
	rowGap     int32
	info       RECT
	hint       RECT
}

// subAudioDlgState 复用 micDlgState 的字体/画刷/布局/滚动/命中测试等通用能力，
// 但列表项、指定程序开关与保存逻辑独立为字幕输入源。
type subAudioDlgState struct {
	*micDlgState
	entries     []subtitleAudioOption
	currentIdx  int
	cfg         config.SubtitleAudioConfig
	processOn   bool
	supported   bool
	programs    []mic.AudioProcessInfo
	programsErr error

	brKnob          uintptr
	brTrackOffHover uintptr
	brTrackDisabled uintptr
	brKnobDisabled  uintptr
}

var (
	subAudioDlgWndProcAddr     uintptr
	subAudioDlgClassRegistered bool
	activeSubAudioDialog       *subAudioDlgState
)

func subAudioDlgEnsureClass(instance uintptr) bool {
	if subAudioDlgClassRegistered {
		return true
	}
	if subAudioDlgWndProcAddr == 0 {
		subAudioDlgWndProcAddr = syscall.NewCallback(subAudioDlgWndProc)
	}
	arrow, _, _ := procMicDlgLoadCursorW.Call(0, uintptr(micDlgIDCArrow))
	className := micDlgUTF16Ptr(subAudioDlgWindowClass)
	wc := WNDCLASSEX{
		Size:       uint32(unsafe.Sizeof(WNDCLASSEX{})),
		Style:      micDlgCSVRedraw | micDlgCSHRedraw,
		WndProc:    subAudioDlgWndProcAddr,
		Instance:   instance,
		Cursor:     arrow,
		Background: 0,
		ClassName:  className,
	}
	atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom != 0 {
		subAudioDlgClassRegistered = true
		return true
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == micDlgClassAlready {
		subAudioDlgClassRegistered = true
		return true
	}
	log.Printf("[SUB][AUDIO] RegisterClassExW failed: %v", callErr)
	return false
}

func newSubAudioDlgState(a *App) *subAudioDlgState {
	dpi := 96
	if a != nil && a.dpi >= 96 {
		dpi = a.dpi
	}
	base := &micDlgState{
		app:         a,
		dpi:         dpi,
		hover:       micDlgHitNone,
		pressed:     micDlgHitNone,
		statusLevel: micDlgStatusNeutral,
	}
	base.initPalette()
	base.createFonts()
	base.createPens()
	arrow, _, _ := procMicDlgLoadCursorW.Call(0, uintptr(micDlgIDCArrow))
	base.cursorArrow = arrow
	hand, _, _ := procMicDlgLoadCursorW.Call(0, uintptr(micDlgIDCHand))
	base.cursorHand = hand

	d := &subAudioDlgState{micDlgState: base, currentIdx: -1}
	d.brKnob = base.addBrush(micDlgRGB(245, 247, 252))
	d.brTrackOffHover = base.addBrush(micDlgRGB(65, 73, 101))
	d.brTrackDisabled = base.addBrush(micDlgRGB(48, 54, 72))
	d.brKnobDisabled = base.addBrush(micDlgRGB(118, 126, 148))
	d.loadConfigAndEntries()
	return d
}

func subAudioVisibleRows(n int) int {
	if n < 1 {
		return 1
	}
	if n > subAudioMaxVisibleRows {
		return subAudioMaxVisibleRows
	}
	return n
}

func (d *subAudioDlgState) loadConfigAndEntries() {
	cfg, err := subtitleAudioLoadConfigFn()
	if err != nil {
		log.Printf("[SUB][AUDIO] load subtitle audio config failed: %v", err)
		cfg = defaultSubtitleAudioConfigUI()
		d.status = "读取当前字幕输入设置失败"
		d.statusLevel = micDlgStatusError
	}
	d.cfg = cfg
	d.supported = subtitleAudioSupportedFn()
	d.processOn = d.supported && cfg.Source == config.AudioSourceProcess
	if d.processOn {
		d.loadPrograms()
	}
	d.rebuildEntries(true)
}

func (d *subAudioDlgState) loadPrograms() {
	programs, err := subtitleAudioListProcessesFn()
	if err != nil {
		log.Printf("[SUB][AUDIO] list audio processes failed: %v", err)
	}
	d.programs = programs
	d.programsErr = err
}

func (d *subAudioDlgState) rebuildEntries(resetSelection bool) {
	var entries []subtitleAudioOption
	currentIdx := -1
	currentName := ""
	if d.processOn && d.supported {
		entries, currentIdx, currentName = buildSubtitleAudioProcessOptions(d.cfg, d.programs)
		d.devicesErr = nil
		if d.cfg.Source != config.AudioSourceProcess {
			currentIdx = -1
			currentName = "尚未选择程序（保存前保持原输入源）"
		}
	} else {
		entries, currentIdx, currentName = d.buildOffModeEntries()
	}
	d.entries = entries
	d.currentIdx = currentIdx
	d.currentName = currentName
	d.items = make([]micDlgItem, len(entries))
	for i, it := range entries {
		d.items[i] = micDlgItem{id: uint32(i), label: it.label}
	}
	if currentIdx >= 0 {
		d.selected = currentIdx
	} else if resetSelection || d.selected < 0 || d.selected >= len(entries) {
		d.selected = 0
	}
	d.scroll = 0
	d.clampScroll()
	d.ensureSelectedVisible()
}

func (d *subAudioDlgState) buildOffModeEntries() ([]subtitleAudioOption, int, string) {
	devices, err := subtitleAudioListDevicesFn()
	if err != nil {
		log.Printf("[SUB][AUDIO] list input devices failed: %v", err)
		d.devicesErr = err
	} else {
		d.devicesErr = nil
	}
	d.devices = devices
	entries := make([]subtitleAudioOption, 0, len(devices)+2)
	entries = append(entries,
		subtitleAudioOption{
			source:   config.AudioSourceSystem,
			deviceID: mic.DefaultDeviceID,
			label:    "系统声音（默认，捕获电脑播放声音）",
		},
		subtitleAudioOption{
			source:   config.AudioSourceMic,
			deviceID: mic.DefaultDeviceID,
			label:    "麦克风：系统默认（自动选择）",
		},
	)
	for i, dev := range devices {
		label := subtitleMicDisplayName(dev.Name, fmt.Sprintf("麦克风 %d", i+1))
		if dev.IsDefault {
			label += "（默认）"
		}
		entries = append(entries, subtitleAudioOption{
			source:   config.AudioSourceMic,
			deviceID: dev.ID,
			label:    label,
		})
	}

	currentIdx := -1
	currentName := ""
	if d.cfg.Source == config.AudioSourceMic {
		if d.cfg.DeviceID == 0 || d.cfg.DeviceID == mic.DefaultDeviceID {
			currentIdx = 1
		} else {
			for i := 2; i < len(entries); i++ {
				if entries[i].source == config.AudioSourceMic && entries[i].deviceID == d.cfg.DeviceID {
					currentIdx = i
					break
				}
			}
			if currentIdx < 0 {
				currentName = fmt.Sprintf("麦克风：设备不可用（ID %d）", d.cfg.DeviceID)
			}
		}
	} else if d.cfg.Source == config.AudioSourceProcess {
		if !d.supported {
			currentName = "指定程序：" + subtitleAudioProcessShortName(d.cfg.ProcessPath) + "（系统不支持，将回退系统声音）"
		} else {
			currentIdx = 0
		}
	} else {
		currentIdx = 0
	}
	if currentIdx >= 0 {
		currentName = entries[currentIdx].label
	}
	return entries, currentIdx, currentName
}

func (d *subAudioDlgState) subLayout() subAudioLayout {
	w := d.scale(460)
	pad := d.scale(24)
	titleTop := d.scale(16)
	titleH := d.scale(34)
	closeSize := d.scale(32)
	closeTop := d.scale(15)
	closeBtn := RECT{Left: w - pad - closeSize, Top: closeTop, Right: w - pad, Bottom: closeTop + closeSize}
	curLabelTop := d.scale(60)
	curLabelH := d.scale(18)
	curBoxTop := d.scale(82)
	curBoxH := d.scale(44)

	switchTop := d.scale(136)
	switchH := d.scale(36)
	switchRow := RECT{Left: pad, Top: switchTop, Right: w - pad, Bottom: switchTop + switchH}
	toggleH := d.scale(24)
	toggleW := d.scale(44)
	toggleTop := switchTop + (switchH-toggleH)/2
	switchBox := RECT{Left: switchRow.Right - d.scale(14) - toggleW, Top: toggleTop, Right: switchRow.Right - d.scale(14), Bottom: toggleTop + toggleH}
	refreshW := d.scale(54)
	refreshGap := d.scale(10)
	refreshBtn := RECT{Left: switchBox.Left - refreshGap - refreshW, Top: toggleTop, Right: switchBox.Left - refreshGap, Bottom: toggleTop + toggleH}

	listTop := switchRow.Bottom + d.scale(10)
	rowH := d.scale(40)
	rowGap := d.scale(6)
	vis := subAudioVisibleRows(len(d.entries))
	listBottom := listTop + int32(vis)*rowH + int32(vis-1)*rowGap
	infoTop := listBottom + d.scale(12)
	infoH := d.scale(44)
	hintTop := infoTop + infoH + d.scale(2)
	hintH := d.scale(18)
	h := hintTop + hintH + d.scale(18)
	return subAudioLayout{
		w:          w,
		h:          h,
		pad:        pad,
		title:      RECT{Left: pad, Top: titleTop, Right: closeBtn.Left - d.scale(8), Bottom: titleTop + titleH},
		closeBtn:   closeBtn,
		curLabel:   RECT{Left: pad, Top: curLabelTop, Right: w - pad, Bottom: curLabelTop + curLabelH},
		curBox:     RECT{Left: pad, Top: curBoxTop, Right: w - pad, Bottom: curBoxTop + curBoxH},
		switchRow:  switchRow,
		switchBox:  switchBox,
		refreshBtn: refreshBtn,
		listTop:    listTop,
		rowH:       rowH,
		rowGap:     rowGap,
		info:       RECT{Left: pad, Top: infoTop, Right: w - pad, Bottom: infoTop + infoH},
		hint:       RECT{Left: pad, Top: hintTop, Right: w - pad, Bottom: hintTop + hintH},
	}
}

func (d *subAudioDlgState) visibleRowCount() int32 {
	return int32(subAudioVisibleRows(len(d.entries)))
}

func (d *subAudioDlgState) maxScroll() int {
	n := len(d.entries)
	vis := int(d.visibleRowCount())
	if n > vis {
		return n - vis
	}
	return 0
}

func (d *subAudioDlgState) clampScroll() {
	if d.scroll < 0 {
		d.scroll = 0
	}
	if max := d.maxScroll(); d.scroll > max {
		d.scroll = max
	}
}

func (d *subAudioDlgState) ensureSelectedVisible() {
	vis := int(d.visibleRowCount())
	if d.selected < d.scroll {
		d.scroll = d.selected
	}
	if d.selected >= d.scroll+vis {
		d.scroll = d.selected - vis + 1
	}
	d.clampScroll()
}

func (d *subAudioDlgState) rowRect(lay subAudioLayout, idx int) (RECT, bool) {
	vis := int(d.visibleRowCount())
	slot := idx - d.scroll
	if slot < 0 || slot >= vis {
		return RECT{}, false
	}
	top := lay.listTop + int32(slot)*(lay.rowH+lay.rowGap)
	return RECT{Left: lay.pad, Top: top, Right: lay.w - lay.pad, Bottom: top + lay.rowH}, true
}

func (d *subAudioDlgState) hitTest(x, y int32) int {
	lay := d.subLayout()
	if micDlgContains(lay.closeBtn, x, y) {
		return micDlgHitClose
	}
	if d.supported {
		if d.processOn && micDlgContains(lay.refreshBtn, x, y) {
			return subAudioHitRefresh
		}
		if micDlgContains(lay.switchRow, x, y) {
			return subAudioHitSwitch
		}
	}
	start := d.scroll
	end := start + int(d.visibleRowCount())
	if end > len(d.entries) {
		end = len(d.entries)
	}
	for i := start; i < end; i++ {
		if r, ok := d.rowRect(lay, i); ok && micDlgContains(r, x, y) {
			return i
		}
	}
	return micDlgHitNone
}

func (d *subAudioDlgState) applyWindowShape() {
	if d.hwnd == 0 {
		return
	}
	if procDwmSetWindowAttribute.Find() == nil {
		var pref int32 = DWMWCP_ROUND
		if hr, _, _ := procDwmSetWindowAttribute.Call(
			d.hwnd,
			uintptr(DWMWA_WINDOW_CORNER_PREFERENCE),
			uintptr(unsafe.Pointer(&pref)),
			4,
		); int32(hr) == 0 {
			return
		}
	}
	lay := d.subLayout()
	diam := d.scale(14) * 2
	if diam < 4 {
		diam = 4
	}
	rgn, _, _ := procCreateRoundRectRgn.Call(
		0, 0,
		uintptr(lay.w+1), uintptr(lay.h+1),
		uintptr(diam), uintptr(diam),
	)
	if rgn != 0 {
		if r, _, _ := procSetWindowRgn.Call(d.hwnd, rgn, 1); r == 0 {
			procDeleteObject.Call(rgn)
		}
	}
}

func (d *subAudioDlgState) drawToggle(hdc uintptr, r RECT, on, enabled bool) {
	track := d.brTrackOffHover
	knob := d.brKnob
	if !enabled {
		track = d.brTrackDisabled
		knob = d.brKnobDisabled
	} else if on {
		track = d.brAccent
		if d.pressed == subAudioHitSwitch {
			track = d.brAccent
		}
	} else {
		track = d.brBorder
		if d.pressed == subAudioHitSwitch || d.hover == subAudioHitSwitch {
			track = d.brTrackOffHover
		}
	}
	radius := (r.Bottom - r.Top) / 2
	micDlgRoundRect(hdc, r, radius, track, d.nullPen)
	knobD := (r.Bottom - r.Top) - d.scale(6)
	if knobD < 5 {
		knobD = 5
	}
	knobCY := (r.Top + r.Bottom) / 2
	var knobCX int32
	if on && enabled {
		knobCX = r.Right - d.scale(3) - knobD/2
	} else {
		knobCX = r.Left + d.scale(3) + knobD/2
	}
	micDlgFillEllipseBrush(hdc, knobCX, knobCY, knobD, knobD, knob, d.nullPen)
}

func (d *subAudioDlgState) drawRefreshButton(hdc uintptr, r RECT, textColor uintptr) {
	fill := d.brSurface
	pen := d.penBorder
	labelColor := textColor
	if d.pressed == subAudioHitRefresh {
		fill = d.brSurfacePressed
		pen = d.penAccent
		labelColor = micDlgRGB(255, 255, 255)
	} else if d.hover == subAudioHitRefresh {
		fill = d.brSurfaceHover
		pen = d.penAccent
	}
	micDlgRoundRect(hdc, r, d.scale(7), fill, pen)
	micDlgDrawText(hdc, d.fontSmall, labelColor, "刷新", r,
		micDlgDTCenter|micDlgDTSingleLine|micDlgDTVCenter|micDlgDTNoPrefix)
}

func (d *subAudioDlgState) infoText() (string, uintptr) {
	mutedColor := micDlgRGB(154, 163, 186)
	if d.status != "" {
		switch d.statusLevel {
		case micDlgStatusSuccess:
			return d.status, micDlgRGB(61, 220, 151)
		case micDlgStatusError:
			return d.status, micDlgRGB(255, 107, 107)
		default:
			return d.status, mutedColor
		}
	}
	if !d.supported {
		return "当前系统不支持按程序采集（需 Windows 11 / Windows 10 2004 及以上），可使用系统声音或麦克风。", mutedColor
	}
	if d.processOn {
		if d.programsErr != nil {
			return "枚举程序失败：" + d.programsErr.Error(), micDlgRGB(255, 107, 107)
		}
		if len(d.entries) == 0 {
			return "未检测到使用音频的程序，请先播放声音后点击“刷新”。", mutedColor
		}
		if d.currentIdx >= 0 && d.currentIdx < len(d.entries) && d.entries[d.currentIdx].placeholder {
			if d.entries[d.currentIdx].missing {
				return "已保存的指定程序未运行；开启字幕后将回退系统声音。", mutedColor
			}
			return "已保存的指定程序暂无音频会话；播放后即可采集。", mutedColor
		}
		return "选择程序后保存到注册表，不写文件；下次开启字幕后生效。", mutedColor
	}
	if d.devicesErr != nil {
		return "枚举麦克风失败：" + d.devicesErr.Error(), micDlgRGB(255, 107, 107)
	}
	return "系统声音或麦克风选择后保存，下次开启字幕后生效；不写入文件。", mutedColor
}

func (d *subAudioDlgState) paint(hdc uintptr) {
	var rc RECT
	procGetClientRect.Call(d.hwnd, uintptr(unsafe.Pointer(&rc)))
	w := rc.Right - rc.Left
	h := rc.Bottom - rc.Top
	if w <= 0 || h <= 0 {
		return
	}
	memDC := d.ensureBackBuffer(hdc, w, h)
	if memDC == 0 {
		d.paintContent(hdc, rc)
		return
	}
	d.paintContent(memDC, rc)
	procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, uintptr(micDlgSRCCOPY))
}

func (d *subAudioDlgState) paintContent(hdc uintptr, rc RECT) {
	w := rc.Right - rc.Left
	h := rc.Bottom - rc.Top
	lay := d.subLayout()

	procSetBkMode.Call(hdc, uintptr(micDlgTransparent))
	micDlgFillRectBrush(hdc, RECT{Left: 0, Top: 0, Right: w, Bottom: h}, d.brBg)

	bw := d.scale(1)
	if bw < 1 {
		bw = 1
	}
	micDlgFillRectBrush(hdc, RECT{Left: 0, Top: 0, Right: w, Bottom: bw}, d.brBorder)
	micDlgFillRectBrush(hdc, RECT{Left: 0, Top: h - bw, Right: w, Bottom: h}, d.brBorder)
	micDlgFillRectBrush(hdc, RECT{Left: 0, Top: 0, Right: bw, Bottom: h}, d.brBorder)
	micDlgFillRectBrush(hdc, RECT{Left: w - bw, Top: 0, Right: w, Bottom: h}, d.brBorder)

	accentH := d.scale(3)
	if accentH < 1 {
		accentH = 1
	}
	micDlgFillRectBrush(hdc, RECT{Left: 0, Top: 0, Right: w, Bottom: accentH}, d.brAccent)

	textColor := micDlgRGB(238, 240, 247)
	mutedColor := micDlgRGB(154, 163, 186)
	sectionColor := micDlgRGB(176, 184, 205)

	// Header
	micDlgDrawText(hdc, d.fontTitle, textColor, "字幕输入设备", lay.title,
		micDlgDTLeft|micDlgDTSingleLine|micDlgDTVCenter|micDlgDTNoPrefix)

	// Close button
	closeFill := d.brBg
	closeText := mutedColor
	if d.pressed == micDlgHitClose {
		closeFill = d.brSurfacePressed
		closeText = micDlgRGB(255, 255, 255)
	} else if d.hover == micDlgHitClose {
		closeFill = d.brSurfaceHover
		closeText = micDlgRGB(255, 255, 255)
	}
	micDlgRoundRect(hdc, lay.closeBtn, d.scale(8), closeFill, d.nullPen)
	micDlgDrawText(hdc, d.fontBodyBold, closeText, "×", lay.closeBtn,
		micDlgDTCenter|micDlgDTSingleLine|micDlgDTVCenter|micDlgDTNoPrefix)

	// Current selection
	micDlgDrawText(hdc, d.fontSection, sectionColor, "当前字幕输入", lay.curLabel,
		micDlgDTLeft|micDlgDTSingleLine|micDlgDTVCenter|micDlgDTNoPrefix)
	micDlgRoundRect(hdc, lay.curBox, d.scale(10), d.brSurface, d.penBorder)
	curRect := RECT{
		Left:   lay.curBox.Left + d.scale(14),
		Top:    lay.curBox.Top,
		Right:  lay.curBox.Right - d.scale(14),
		Bottom: lay.curBox.Bottom,
	}
	curName := d.currentName
	if curName == "" {
		curName = "系统声音（默认）"
	}
	micDlgDrawText(hdc, d.fontBodyBold, textColor, curName, curRect,
		micDlgDTLeft|micDlgDTSingleLine|micDlgDTVCenter|micDlgDTEndEllipsis|micDlgDTNoPrefix)

	// 指定程序声音开关行
	micDlgRoundRect(hdc, lay.switchRow, d.scale(10), d.brSurface, d.penBorder)
	labelColor := textColor
	if !d.supported {
		labelColor = mutedColor
	}
	labelRight := lay.switchBox.Left - d.scale(10)
	if d.processOn && d.supported {
		labelRight = lay.refreshBtn.Left - d.scale(8)
	}
	labelRect := RECT{
		Left:   lay.switchRow.Left + d.scale(14),
		Top:    lay.switchRow.Top,
		Right:  labelRight,
		Bottom: lay.switchRow.Bottom,
	}
	micDlgDrawText(hdc, d.fontBody, labelColor, "采集指定程序声音", labelRect,
		micDlgDTLeft|micDlgDTSingleLine|micDlgDTVCenter|micDlgDTEndEllipsis|micDlgDTNoPrefix)
	d.drawToggle(hdc, lay.switchBox, d.processOn && d.supported, d.supported)
	if d.processOn && d.supported {
		d.drawRefreshButton(hdc, lay.refreshBtn, textColor)
	}

	// Source rows
	vis := int(d.visibleRowCount())
	start := d.scroll
	if start < 0 {
		start = 0
	}
	end := start + vis
	if end > len(d.entries) {
		end = len(d.entries)
	}
	for idx := start; idx < end; idx++ {
		r, ok := d.rowRect(lay, idx)
		if !ok {
			continue
		}
		it := d.entries[idx]
		fill := d.brSurface
		pen := d.penBorder
		if d.pressed == idx {
			fill = d.brSurfacePressed
			pen = d.penAccent
		} else if idx == d.selected {
			fill = d.brSelected
			pen = d.penAccent
		} else if d.hover == idx {
			fill = d.brSurfaceHover
		}
		micDlgRoundRect(hdc, r, d.scale(10), fill, pen)

		rowTextColor := textColor
		if it.placeholder {
			rowTextColor = mutedColor
		}
		labelRect := RECT{
			Left:   r.Left + d.scale(14),
			Top:    r.Top,
			Right:  r.Right - d.scale(34),
			Bottom: r.Bottom,
		}
		micDlgDrawText(hdc, d.fontBody, rowTextColor, it.label, labelRect,
			micDlgDTLeft|micDlgDTSingleLine|micDlgDTVCenter|micDlgDTEndEllipsis|micDlgDTNoPrefix)

		if idx == d.currentIdx {
			dot := d.scale(8)
			if dot < 4 {
				dot = 4
			}
			cx := r.Right - d.scale(20)
			cy := (r.Top + r.Bottom) / 2
			micDlgFillEllipseBrush(hdc, cx, cy, dot, dot, d.brAccent, d.nullPen)
		}
	}

	// Info / status line
	infoText, infoColor := d.infoText()
	micDlgDrawText(hdc, d.fontBody, infoColor, infoText, lay.info,
		micDlgDTLeft|micDlgDTWordBreak|micDlgDTNoPrefix)

	// Footer hint
	hintText := "↑/↓ 选择 · Enter 保存 · Esc 关闭 · 点击选项/开关/刷新"
	if d.maxScroll() > 0 {
		hintText = "滚轮翻页 · " + hintText
	}
	micDlgDrawText(hdc, d.fontSmall, mutedColor, hintText, lay.hint,
		micDlgDTLeft|micDlgDTSingleLine|micDlgDTVCenter|micDlgDTEndEllipsis|micDlgDTNoPrefix)
}

// ---- Interaction ----

func (d *subAudioDlgState) applyItem(idx int) {
	if d.closeTimerOn {
		return
	}
	if idx < 0 || idx >= len(d.entries) {
		return
	}
	item := d.entries[idx]
	cfg := config.SubtitleAudioConfig{
		Source:   item.source,
		DeviceID: item.deviceID,
	}
	if item.source == config.AudioSourceProcess {
		cfg.Source = config.AudioSourceProcess
		cfg.DeviceID = mic.DefaultDeviceID
		cfg.ProcessPath = item.processPath
		cfg.ProcessPID = item.processPID
		cfg.ProcessStartTime = item.processStartTime
	}
	if err := subtitleAudioSaveConfigFn(cfg); err != nil {
		log.Printf("[SUB][AUDIO] save subtitle audio config failed: %v", err)
		d.status = "保存失败：" + err.Error()
		d.statusLevel = micDlgStatusError
		d.invalidate()
		return
	}
	d.cfg = cfg
	d.currentIdx = idx
	d.currentName = item.label
	d.selected = idx
	d.status = "已保存（下次开启字幕后生效）"
	d.statusLevel = micDlgStatusSuccess
	log.Printf("[SUB][AUDIO] selected source=%s deviceID=%d processPath=%q processPID=%d label=%q",
		item.source, item.deviceID, item.processPath, item.processPID, item.label)
	d.invalidate()

	if d.hwnd == 0 {
		return
	}
	timerID, _, _ := procMicDlgSetTimer.Call(d.hwnd, subAudioDlgTimerID, subAudioDlgTimerCloseMs, 0)
	if timerID != 0 {
		d.closeTimerOn = true
		return
	}
	procDestroyWindow.Call(d.hwnd)
}

func (d *subAudioDlgState) toggleProcess() {
	if !d.supported {
		d.status = "当前系统不支持按程序采集"
		d.statusLevel = micDlgStatusError
		d.invalidate()
		return
	}
	if d.processOn {
		cfg := config.SubtitleAudioConfig{Source: config.AudioSourceSystem, DeviceID: mic.DefaultDeviceID}
		if err := subtitleAudioSaveConfigFn(cfg); err != nil {
			log.Printf("[SUB][AUDIO] save subtitle audio config failed: %v", err)
			d.status = "保存失败：" + err.Error()
			d.statusLevel = micDlgStatusError
			d.invalidate()
			return
		}
		d.cfg = cfg
		d.processOn = false
		d.programs = nil
		d.programsErr = nil
		d.rebuildEntries(true)
		d.status = "已关闭，恢复系统声音（下次开启字幕后生效）"
		d.statusLevel = micDlgStatusSuccess
		log.Printf("[SUB][AUDIO] process capture disabled, restored source=system")
		d.invalidate()
		return
	}
	d.processOn = true
	d.loadPrograms()
	d.rebuildEntries(true)
	if d.programsErr != nil {
		d.status = "枚举程序失败：" + d.programsErr.Error()
		d.statusLevel = micDlgStatusError
	} else if len(d.entries) == 0 {
		d.status = "未检测到使用音频的程序，请先播放声音后点击“刷新”"
		d.statusLevel = micDlgStatusNeutral
	} else {
		d.status = "请选择要采集的程序（选择后保存，下次开启字幕后生效）"
		d.statusLevel = micDlgStatusNeutral
	}
	log.Printf("[SUB][AUDIO] process capture enabled, programs=%d", len(d.programs))
	d.invalidate()
}

func (d *subAudioDlgState) refreshPrograms() {
	if !d.supported || !d.processOn {
		return
	}
	oldIdx := d.selected
	oldPath := ""
	oldPID := uint32(0)
	if oldIdx >= 0 && oldIdx < len(d.entries) && d.entries[oldIdx].source == config.AudioSourceProcess && !d.entries[oldIdx].placeholder {
		oldPath = d.entries[oldIdx].processPath
		oldPID = d.entries[oldIdx].processPID
	}
	d.loadPrograms()
	d.rebuildEntries(false)
	if oldPath != "" {
		for i := range d.entries {
			if d.entries[i].source == config.AudioSourceProcess && d.entries[i].processPID == oldPID && sameSubtitleProcessPath(d.entries[i].processPath, oldPath) {
				d.selected = i
				d.ensureSelectedVisible()
				break
			}
		}
	}
	if d.programsErr != nil {
		d.status = "枚举程序失败：" + d.programsErr.Error()
		d.statusLevel = micDlgStatusError
	} else if len(d.entries) == 0 {
		d.status = "未检测到使用音频的程序"
		d.statusLevel = micDlgStatusNeutral
	} else {
		d.status = "已刷新程序列表"
		d.statusLevel = micDlgStatusSuccess
	}
	log.Printf("[SUB][AUDIO] refreshed audio programs count=%d err=%v", len(d.programs), d.programsErr)
	d.invalidate()
}

func (d *subAudioDlgState) handleKey(vk uintptr, lParam uintptr) bool {
	repeat := lParam&(1<<30) != 0
	switch vk {
	case micDlgVKEscape:
		if !repeat {
			procDestroyWindow.Call(d.hwnd)
		}
		return true
	case micDlgVKReturn:
		if !repeat && d.selected >= 0 && d.selected < len(d.entries) {
			d.applyItem(d.selected)
		}
		return true
	case micDlgVKUp:
		if len(d.entries) > 0 {
			if d.selected > 0 {
				d.selected--
			} else {
				d.selected = len(d.entries) - 1
			}
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case micDlgVKDown:
		if len(d.entries) > 0 {
			if d.selected < len(d.entries)-1 {
				d.selected++
			} else {
				d.selected = 0
			}
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case micDlgVKHome:
		if len(d.entries) > 0 {
			d.selected = 0
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case micDlgVKEnd:
		if len(d.entries) > 0 {
			d.selected = len(d.entries) - 1
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case micDlgVKPrior:
		if len(d.entries) > 0 {
			d.selected -= int(d.visibleRowCount())
			if d.selected < 0 {
				d.selected = 0
			}
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	case micDlgVKNext:
		if len(d.entries) > 0 {
			d.selected += int(d.visibleRowCount())
			if d.selected >= len(d.entries) {
				d.selected = len(d.entries) - 1
			}
			d.ensureSelectedVisible()
			d.invalidate()
		}
		return true
	}
	return false
}

// showSubtitleAudioDialog 打开原生自绘的字幕输入设备选择窗口。
func (a *App) showSubtitleAudioDialog() {
	if a == nil {
		return
	}
	if activeSubAudioDialog != nil {
		micDlgActivateWindow(activeSubAudioDialog.hwnd)
		return
	}

	instance := a.instance
	if instance == 0 {
		instance, _, _ = procGetModuleHandleW.Call(0)
	}
	if !subAudioDlgEnsureClass(instance) {
		ShowMessage("豆包语音输入", "无法初始化字幕输入设备窗口。", true)
		return
	}

	d := newSubAudioDlgState(a)
	lay := d.subLayout()
	work := micDlgWorkArea()
	x := work.Left + (work.Right-work.Left-lay.w)/2
	y := work.Top + (work.Bottom-work.Top-lay.h)/2
	if x < work.Left {
		x = work.Left
	}
	if y < work.Top {
		y = work.Top
	}

	cls := micDlgUTF16Ptr(subAudioDlgWindowClass)
	title := micDlgUTF16Ptr("豆包语音输入 - 字幕输入设备")
	hwnd, _, callErr := procCreateWindowExW.Call(
		uintptr(micDlgWSExToolWin),
		uintptr(unsafe.Pointer(cls)),
		uintptr(unsafe.Pointer(title)),
		uintptr(micDlgWSPopup),
		uintptr(x), uintptr(y), uintptr(lay.w), uintptr(lay.h),
		0, 0, instance, 0,
	)
	if hwnd == 0 {
		d.cleanup()
		log.Printf("[SUB][AUDIO] CreateWindowExW failed: %v", callErr)
		ShowMessage("豆包语音输入", "无法打开字幕输入设备窗口。", true)
		return
	}
	d.hwnd = hwnd
	activeSubAudioDialog = d
	d.applyWindowShape()
	micDlgActivateWindow(hwnd)
	procInvalidateRect.Call(hwnd, 0, 0)

	// Modal loop on the UI thread while the dialog is open.
	var msg MSG
	for activeSubAudioDialog != nil {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		r := int32(ret)
		if r == -1 {
			continue
		}
		if r == 0 {
			if activeSubAudioDialog != nil && activeSubAudioDialog.hwnd != 0 {
				procDestroyWindow.Call(activeSubAudioDialog.hwnd)
			}
			procPostQuitMessage.Call(msg.WParam)
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					log.Printf("[SUB][AUDIO] Panic: %v", rec)
				}
			}()
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}()
	}
	if activeSubAudioDialog == d {
		if d.hwnd != 0 {
			procDestroyWindow.Call(d.hwnd)
		}
		d.cleanup()
		activeSubAudioDialog = nil
	}
	runtime.KeepAlive(d)
}

func subAudioDlgWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	d := activeSubAudioDialog
	if d == nil || d.hwnd != hwnd {
		ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return ret
	}

	switch msg {
	case micDlgWMPaint:
		var ps PAINTSTRUCT
		hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		if hdc != 0 {
			d.paint(hdc)
			procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		}
		return 0

	case micDlgWMEraseBkgnd:
		return 1

	case micDlgWMNCHitTest:
		x, y := micDlgPointFromLParam(lParam)
		pt := POINT{X: x, Y: y}
		procMicDlgScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
		lay := d.subLayout()
		if pt.Y >= 0 && pt.Y < d.scale(58) && !micDlgContains(lay.closeBtn, pt.X, pt.Y) {
			return micDlgHTCaption
		}
		return micDlgHTClient

	case micDlgWMSetCursor:
		if uint32(lParam&0xffff) == micDlgHTClient {
			var pt POINT
			procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			procMicDlgScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
			cur := d.cursorArrow
			if d.hitTest(pt.X, pt.Y) != micDlgHitNone {
				cur = d.cursorHand
			}
			if cur != 0 {
				procMicDlgSetCursor.Call(cur)
			}
			return 1
		}

	case micDlgWMMouseMove:
		x, y := micDlgPointFromLParam(lParam)
		hit := d.hitTest(x, y)
		if hit != d.hover {
			d.hover = hit
			d.invalidate()
		}
		if !d.tracking {
			var tme micDlgTrackMouseData
			tme.CbSize = uint32(unsafe.Sizeof(tme))
			tme.DwFlags = micDlgTMELeave
			tme.HwndTrack = hwnd
			procMicDlgTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			d.tracking = true
		}
		return 0

	case micDlgWMMouseLeave:
		d.tracking = false
		if d.hover != micDlgHitNone {
			d.hover = micDlgHitNone
			d.invalidate()
		}
		return 0

	case micDlgWMLButtonDown:
		x, y := micDlgPointFromLParam(lParam)
		hit := d.hitTest(x, y)
		if hit != micDlgHitNone {
			d.pressed = hit
			if !d.captured {
				procSetCapture.Call(hwnd)
				d.captured = true
			}
			procMicDlgSetFocus.Call(hwnd)
			d.invalidate()
		}
		return 0

	case micDlgWMLButtonUp:
		x, y := micDlgPointFromLParam(lParam)
		hit := d.hitTest(x, y)
		p := d.pressed
		d.pressed = micDlgHitNone
		if d.captured {
			procReleaseCapture.Call()
			d.captured = false
		}
		if p != micDlgHitNone && hit == p {
			switch {
			case p == micDlgHitClose:
				procDestroyWindow.Call(hwnd)
			case p == subAudioHitSwitch:
				d.toggleProcess()
			case p == subAudioHitRefresh:
				d.refreshPrograms()
			case p >= 0:
				d.selected = p
				d.applyItem(p)
			}
			return 0
		}
		d.invalidate()
		return 0

	case micDlgWMCaptureChange:
		d.pressed = micDlgHitNone
		d.captured = false
		d.invalidate()
		return 0

	case micDlgWMMouseWheel:
		if d.maxScroll() > 0 {
			delta := int32(int16(uint16((wParam >> 16) & 0xffff)))
			if delta > 0 {
				d.scroll--
			} else if delta < 0 {
				d.scroll++
			}
			d.clampScroll()
			d.invalidate()
		}
		return 0

	case micDlgWMKeyDown, micDlgWMSysKeyDown:
		if d.handleKey(uintptr(wParam), lParam) {
			return 0
		}

	case micDlgWMChar, micDlgWMSysChar:
		return 0

	case micDlgWMClose:
		procDestroyWindow.Call(hwnd)
		return 0

	case micDlgWMTimer:
		if wParam == subAudioDlgTimerID {
			if d.closeTimerOn {
				procMicDlgKillTimer.Call(hwnd, subAudioDlgTimerID)
				d.closeTimerOn = false
			}
			procDestroyWindow.Call(hwnd)
		}
		return 0

	case micDlgWMDPICHanged:
		dpi := int(wParam & 0xffff)
		if dpi >= 96 {
			d.dpi = dpi
			d.releaseBackBuffer()
			d.deleteFonts()
			d.createFonts()
			d.deletePens()
			d.createPens()
			d.applyWindowShape()
			lay := d.subLayout()
			work := micDlgWorkArea()
			x := work.Left + (work.Right-work.Left-lay.w)/2
			y := work.Top + (work.Bottom-work.Top-lay.h)/2
			if x < work.Left {
				x = work.Left
			}
			if y < work.Top {
				y = work.Top
			}
			procSetWindowPos.Call(
				hwnd, 0,
				uintptr(x), uintptr(y),
				uintptr(lay.w), uintptr(lay.h),
				uintptr(micDlgSWPNoZOrder|micDlgSWPNoAct),
			)
			d.invalidate()
		}
		return 0

	case micDlgWMDestroy:
		d.cleanup()
		if activeSubAudioDialog == d {
			activeSubAudioDialog = nil
		}
		return 0
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}
