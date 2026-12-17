//go:build windows

package tray

import (
	"fmt"
	"strings"
	"testing"

	"online_asr_go/internal/core/config"
	"online_asr_go/internal/platform/windows/mic"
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

func stubSubtitleAudioHooks(
	t *testing.T,
	supported func() bool,
	load func() (config.SubtitleAudioConfig, error),
	save func(config.SubtitleAudioConfig) error,
	list func() ([]mic.AudioProcessInfo, error),
	resolve func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error),
	devices func() ([]mic.DeviceInfo, error),
) {
	t.Helper()
	oldSupported := subtitleAudioSupportedFn
	oldLoad := subtitleAudioLoadConfigFn
	oldSave := subtitleAudioSaveConfigFn
	oldList := subtitleAudioListProcessesFn
	oldResolve := subtitleAudioResolveProcessFn
	oldDevices := subtitleAudioListDevicesFn
	if supported != nil {
		subtitleAudioSupportedFn = supported
	}
	if load != nil {
		subtitleAudioLoadConfigFn = load
	}
	if save != nil {
		subtitleAudioSaveConfigFn = save
	}
	if list != nil {
		subtitleAudioListProcessesFn = list
	}
	if resolve != nil {
		subtitleAudioResolveProcessFn = resolve
	}
	if devices != nil {
		subtitleAudioListDevicesFn = devices
	}
	t.Cleanup(func() {
		subtitleAudioSupportedFn = oldSupported
		subtitleAudioLoadConfigFn = oldLoad
		subtitleAudioSaveConfigFn = oldSave
		subtitleAudioListProcessesFn = oldList
		subtitleAudioResolveProcessFn = oldResolve
		subtitleAudioListDevicesFn = oldDevices
	})
}

func testUISavedProcessCfg() config.SubtitleAudioConfig {
	return config.SubtitleAudioConfig{
		Source:           config.AudioSourceProcess,
		DeviceID:         mic.DefaultDeviceID,
		ProcessPath:      `C:\Program Files\Google\Chrome\Application\chrome.exe`,
		ProcessPID:       45532,
		ProcessStartTime: 133000000000000000,
	}
}

func testUIChromeProgram() mic.AudioProcessInfo {
	return mic.AudioProcessInfo{
		RootPID:   45532,
		ExePath:   `C:\Program Files\Google\Chrome\Application\chrome.exe`,
		Name:      "chrome.exe",
		Active:    true,
		StartTime: 133000000000000000,
	}
}

func rectCenter(r settingsRECT) (int32, int32) {
	return (r.Left + r.Right) / 2, (r.Top + r.Bottom) / 2
}

func TestSettingsSubtitleAudioProcessLayoutSwitchAndRefresh(t *testing.T) {
	for _, dpi := range []int{96, 120, 144, 192} {
		s := &settingsState{dpi: dpi, page: settingsPageSubtitleAudio, audioCurrentIdx: -1}
		s.subAudio.supported = true
		s.subAudio.processOn = true
		s.audioItems = []settingsAudioOption{{
			source:      config.AudioSourceProcess,
			processPath: `C:\Program Files\Google\Chrome\Application\chrome.exe`,
			processPID:  45532,
			label:       "指定程序：chrome.exe · PID 45532 · 播放中",
		}}
		s.audioSelected = 0
		lay := s.audioLayout()
		if lay.switchRow.Right <= lay.switchRow.Left || lay.switchRow.Bottom <= lay.switchRow.Top {
			t.Fatalf("dpi %d invalid switch row: %+v", dpi, lay.switchRow)
		}
		if !(lay.current.Bottom < lay.switchRow.Top && lay.switchRow.Bottom < lay.listTop) {
			t.Fatalf("dpi %d switch row order issue: current=%+v switch=%+v listTop=%d", dpi, lay.current, lay.switchRow, lay.listTop)
		}
		if x, y := rectCenter(lay.switchBox); !settingsContains(lay.switchRow, x, y) {
			t.Fatalf("dpi %d switchBox not in switchRow", dpi)
		}
		if x, y := rectCenter(lay.refreshBtn); !settingsContains(lay.switchRow, x, y) {
			t.Fatalf("dpi %d refreshBtn not in switchRow", dpi)
		}
		if lay.refreshBtn.Right > lay.switchBox.Left {
			t.Fatalf("dpi %d refresh overlaps switch: %+v %+v", dpi, lay.refreshBtn, lay.switchBox)
		}
		if x, y := rectCenter(lay.switchBox); s.audioHitTest(x, y) != settingsHitSubAudioSwitch {
			t.Fatalf("dpi %d switch hit = %d", dpi, s.audioHitTest(x, y))
		}
		if x, y := rectCenter(lay.switchRow); s.audioHitTest(x, y) != settingsHitSubAudioSwitch {
			t.Fatalf("dpi %d switch row text hit = %d", dpi, s.audioHitTest(x, y))
		}
		if x, y := rectCenter(lay.refreshBtn); s.audioHitTest(x, y) != settingsHitSubAudioRefresh {
			t.Fatalf("dpi %d refresh hit = %d", dpi, s.audioHitTest(x, y))
		}
		row, ok := s.audioRowRect(lay, 0)
		if !ok {
			t.Fatalf("dpi %d row 0 missing", dpi)
		}
		if row.Bottom > lay.info.Top {
			t.Fatalf("dpi %d row 0 overlaps info: row=%+v info=%+v", dpi, row, lay.info)
		}
		if x, y := rectCenter(row); s.audioHitTest(x, y) != settingsHitSubItemBase {
			t.Fatalf("dpi %d row 0 hit = %d", dpi, s.audioHitTest(x, y))
		}
	}

	// 听写麦克风子页不显示指定程序开关，列表起点保持原位置。
	dict := &settingsState{dpi: 96, page: settingsPageDictMic, audioCurrentIdx: -1}
	dlay := dict.audioLayout()
	if dlay.switchRow != (settingsRECT{}) || dlay.listTop != 112 {
		t.Fatalf("dict mic layout changed: switch=%+v listTop=%d", dlay.switchRow, dlay.listTop)
	}

	// 不支持时开关/刷新不可点击。
	unsupported := &settingsState{dpi: 96, page: settingsPageSubtitleAudio}
	ulay := unsupported.audioLayout()
	if x, y := rectCenter(ulay.switchBox); unsupported.audioHitTest(x, y) != settingsHitNone {
		t.Fatalf("unsupported switch hit should be none, got %d", unsupported.audioHitTest(x, y))
	}
}

func TestBuildSubtitleAudioProcessOptions(t *testing.T) {
	oldResolve := subtitleAudioResolveProcessFn
	t.Cleanup(func() { subtitleAudioResolveProcessFn = oldResolve })

	// 保存配置匹配播放中程序：按 Active 优先排序并定位当前行。
	resolveCalls := 0
	subtitleAudioResolveProcessFn = func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error) {
		resolveCalls++
		return mic.AudioProcessInfo{}, false, nil
	}
	cfg := testUISavedProcessCfg()
	programs := []mic.AudioProcessInfo{
		{RootPID: 300, ExePath: `C:\Apps\idle.exe`, Name: "idle.exe", Active: false, StartTime: 5},
		testUIChromeProgram(),
	}
	opts, currentIdx, currentName := buildSubtitleAudioProcessOptions(cfg, programs)
	if len(opts) != 2 || !opts[0].active || opts[0].processPID != 45532 || opts[1].active {
		t.Fatalf("ordering wrong: %+v", opts)
	}
	if currentIdx != 0 || currentName != opts[0].label || !strings.Contains(currentName, "播放中") {
		t.Fatalf("current = %d/%q", currentIdx, currentName)
	}
	if resolveCalls != 0 {
		t.Fatalf("resolve should not run when saved program matched, calls=%d", resolveCalls)
	}

	// 保存配置不在列表但进程运行中（无音频会话）→ 占位行。
	cfgRunning := cfg
	cfgRunning.ProcessPID = 111
	subtitleAudioResolveProcessFn = func(path string, pid uint32, start uint64) (mic.AudioProcessInfo, bool, error) {
		return mic.AudioProcessInfo{RootPID: 46000, ExePath: path, Name: "chrome.exe", StartTime: 777}, true, nil
	}
	opts, currentIdx, currentName = buildSubtitleAudioProcessOptions(cfgRunning, nil)
	if len(opts) != 1 || currentIdx != 0 || !opts[0].placeholder || opts[0].processPID != 46000 ||
		!strings.Contains(currentName, "运行中（暂无音频会话）") {
		t.Fatalf("running placeholder = %+v idx=%d name=%q", opts, currentIdx, currentName)
	}

	// 未运行 → 占位行保留原保存配置。
	subtitleAudioResolveProcessFn = func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error) {
		return mic.AudioProcessInfo{}, false, nil
	}
	opts, currentIdx, currentName = buildSubtitleAudioProcessOptions(cfg, nil)
	if len(opts) != 1 || currentIdx != 0 || !opts[0].placeholder ||
		opts[0].processPath != cfg.ProcessPath || opts[0].processPID != cfg.ProcessPID || opts[0].processStartTime != cfg.ProcessStartTime ||
		!strings.Contains(currentName, "未运行（将回退系统声音）") {
		t.Fatalf("missing placeholder = %+v idx=%d name=%q", opts, currentIdx, currentName)
	}

	// 开关刚打开尚未保存程序：正常列出程序，无占位行。
	resolveCalls = 0
	subtitleAudioResolveProcessFn = func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error) {
		resolveCalls++
		return mic.AudioProcessInfo{}, false, nil
	}
	opts, currentIdx, currentName = buildSubtitleAudioProcessOptions(config.SubtitleAudioConfig{Source: config.AudioSourceSystem, DeviceID: mic.DefaultDeviceID}, programs)
	if len(opts) != 2 || currentIdx != -1 || currentName != "" || resolveCalls != 0 {
		t.Fatalf("no saved process opts=%+v idx=%d name=%q resolve=%d", opts, currentIdx, currentName, resolveCalls)
	}
}

func TestSubtitleAudioDialogProcessToggleAndRefresh(t *testing.T) {
	savedCfg := testUISavedProcessCfg()
	programs := []mic.AudioProcessInfo{testUIChromeProgram()}
	var saved []config.SubtitleAudioConfig
	var resolveCalls int
	stubSubtitleAudioHooks(t,
		func() bool { return true },
		func() (config.SubtitleAudioConfig, error) { return savedCfg, nil },
		func(cfg config.SubtitleAudioConfig) error {
			saved = append(saved, cfg)
			savedCfg = cfg
			return nil
		},
		func() ([]mic.AudioProcessInfo, error) { return append([]mic.AudioProcessInfo(nil), programs...), nil },
		func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error) {
			resolveCalls++
			return mic.AudioProcessInfo{}, false, nil
		},
		func() ([]mic.DeviceInfo, error) { return nil, nil },
	)

	d := &subAudioDlgState{
		micDlgState: &micDlgState{dpi: 96, hover: micDlgHitNone, pressed: micDlgHitNone, devicesErr: nil},
		currentIdx:  -1,
	}
	d.loadConfigAndEntries()
	if !d.supported || !d.processOn || len(d.entries) != 1 || d.currentIdx != 0 || d.entries[0].source != config.AudioSourceProcess {
		t.Fatalf("initial process dialog state: supported=%v on=%v entries=%+v idx=%d", d.supported, d.processOn, d.entries, d.currentIdx)
	}
	if resolveCalls != 0 {
		t.Fatalf("matched saved program should not call resolve, calls=%d", resolveCalls)
	}

	// 布局在 DPI 下无重叠，开关/刷新/列表命中正确。
	for _, dpi := range []int{96, 120, 144, 192} {
		d.dpi = dpi
		lay := d.subLayout()
		if !(lay.curBox.Bottom < lay.switchRow.Top && lay.switchRow.Bottom < lay.listTop) {
			t.Fatalf("dpi %d dialog layout overlap: curBox=%+v switch=%+v listTop=%d", dpi, lay.curBox, lay.switchRow, lay.listTop)
		}
		if lay.refreshBtn.Right > lay.switchBox.Left || !micDlgContains(lay.switchRow, (lay.switchBox.Left+lay.switchBox.Right)/2, (lay.switchBox.Top+lay.switchBox.Bottom)/2) {
			t.Fatalf("dpi %d switch/refresh geometry: %+v %+v", dpi, lay.switchBox, lay.refreshBtn)
		}
		if got := d.hitTest((lay.switchBox.Left+lay.switchBox.Right)/2, (lay.switchBox.Top+lay.switchBox.Bottom)/2); got != subAudioHitSwitch {
			t.Fatalf("dpi %d switch hit = %d", dpi, got)
		}
		if got := d.hitTest((lay.refreshBtn.Left+lay.refreshBtn.Right)/2, (lay.refreshBtn.Top+lay.refreshBtn.Bottom)/2); got != subAudioHitRefresh {
			t.Fatalf("dpi %d refresh hit = %d", dpi, got)
		}
		row, ok := d.rowRect(lay, 0)
		if !ok || row.Bottom > lay.info.Top {
			t.Fatalf("dpi %d row overlap info: row=%+v info=%+v", dpi, row, lay.info)
		}
		if got := d.hitTest((row.Left+row.Right)/2, (row.Top+row.Bottom)/2); got != 0 {
			t.Fatalf("dpi %d row hit = %d", dpi, got)
		}
	}
	d.dpi = 96

	// 刷新：重新枚举并保留选中的程序。
	programs = []mic.AudioProcessInfo{
		testUIChromeProgram(),
		{RootPID: 500, ExePath: `C:\Apps\player.exe`, Name: "player.exe", Active: false, StartTime: 9},
	}
	d.refreshPrograms()
	if len(d.entries) != 2 || d.statusLevel != micDlgStatusSuccess || !strings.Contains(d.status, "已刷新") {
		t.Fatalf("refresh dialog entries=%d status=%q/%d", len(d.entries), d.status, d.statusLevel)
	}
	if d.entries[d.selected].processPID != 45532 {
		t.Fatalf("refresh did not preserve selected program: selected=%d entry=%+v", d.selected, d.entries[d.selected])
	}
	if len(saved) != 0 {
		t.Fatalf("refresh must not save config: %v", saved)
	}

	// 关闭开关：恢复系统声音并保存。
	d.toggleProcess()
	if d.processOn || len(saved) != 1 || saved[0].Source != config.AudioSourceSystem {
		t.Fatalf("toggle off: on=%v saved=%+v", d.processOn, saved)
	}
	if len(d.entries) < 2 || d.currentIdx != 0 || d.entries[0].source != config.AudioSourceSystem {
		t.Fatalf("toggle off entries=%+v idx=%d", d.entries, d.currentIdx)
	}

	// 重新打开开关：不立即保存，列出程序；选择程序后保存 process。
	d.toggleProcess()
	if !d.processOn || len(saved) != 1 || len(d.entries) != 2 || d.currentIdx != -1 {
		t.Fatalf("toggle on: on=%v saved=%d entries=%+v idx=%d", d.processOn, len(saved), d.entries, d.currentIdx)
	}
	d.applyItem(0)
	if len(saved) != 2 || saved[1].Source != config.AudioSourceProcess || saved[1].ProcessPath != testUIChromeProgram().ExePath || saved[1].ProcessPID != 45532 {
		t.Fatalf("select process saved=%+v", saved)
	}
	if !strings.Contains(d.status, "下次开启字幕后生效") {
		t.Fatalf("select process status=%q", d.status)
	}
}

func TestSubtitleAudioDialogSavedPlaceholderAndUnsupported(t *testing.T) {
	// 未运行占位行。
	stubSubtitleAudioHooks(t,
		func() bool { return true },
		func() (config.SubtitleAudioConfig, error) { return testUISavedProcessCfg(), nil },
		nil,
		func() ([]mic.AudioProcessInfo, error) { return nil, nil },
		func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error) {
			return mic.AudioProcessInfo{}, false, nil
		},
		func() ([]mic.DeviceInfo, error) { return nil, nil },
	)
	d := &subAudioDlgState{micDlgState: &micDlgState{dpi: 96, hover: micDlgHitNone, pressed: micDlgHitNone}, currentIdx: -1}
	d.loadConfigAndEntries()
	if !d.processOn || len(d.entries) != 1 || !d.entries[0].placeholder || !strings.Contains(d.entries[0].label, "未运行（将回退系统声音）") {
		t.Fatalf("missing placeholder dialog: %+v", d.entries)
	}
	info, _ := d.infoText()
	if !strings.Contains(info, "回退系统声音") && !strings.Contains(d.status, "回退") {
		t.Fatalf("placeholder info/status missing fallback note: info=%q status=%q", info, d.status)
	}

	// 不支持系统：开关禁用，没有程序列表，保留系统/麦克风。
	stubSubtitleAudioHooks(t,
		func() bool { return false },
		func() (config.SubtitleAudioConfig, error) { return testUISavedProcessCfg(), nil },
		func(config.SubtitleAudioConfig) error {
			t.Fatal("unsupported toggle/selection must not save")
			return nil
		},
		func() ([]mic.AudioProcessInfo, error) {
			t.Fatal("unsupported should not enumerate programs")
			return nil, nil
		},
		nil,
		func() ([]mic.DeviceInfo, error) { return nil, nil },
	)
	u := &subAudioDlgState{micDlgState: &micDlgState{dpi: 96, hover: micDlgHitNone, pressed: micDlgHitNone}, currentIdx: -1}
	u.loadConfigAndEntries()
	if u.supported || u.processOn || len(u.entries) != 2 || u.entries[0].source != config.AudioSourceSystem {
		t.Fatalf("unsupported dialog state: supported=%v on=%v entries=%+v", u.supported, u.processOn, u.entries)
	}
	if !strings.Contains(u.currentName, "系统不支持") {
		t.Fatalf("unsupported currentName = %q", u.currentName)
	}
	lay := u.subLayout()
	if got := u.hitTest((lay.switchBox.Left+lay.switchBox.Right)/2, (lay.switchBox.Top+lay.switchBox.Bottom)/2); got != micDlgHitNone {
		t.Fatalf("disabled switch hit = %d, want none", got)
	}
	info, _ = u.infoText()
	if !strings.Contains(info, "不支持按程序采集") {
		t.Fatalf("unsupported info = %q", info)
	}
}

func TestSettingsSubtitleAudioProcessActions(t *testing.T) {
	savedCfg := testUISavedProcessCfg()
	programs := []mic.AudioProcessInfo{testUIChromeProgram()}
	var saved []config.SubtitleAudioConfig
	listCalls := 0
	stubSubtitleAudioHooks(t,
		func() bool { return true },
		func() (config.SubtitleAudioConfig, error) { return savedCfg, nil },
		func(cfg config.SubtitleAudioConfig) error {
			saved = append(saved, cfg)
			savedCfg = cfg
			return nil
		},
		func() ([]mic.AudioProcessInfo, error) {
			listCalls++
			return append([]mic.AudioProcessInfo(nil), programs...), nil
		},
		func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error) {
			return mic.AudioProcessInfo{}, false, nil
		},
		func() ([]mic.DeviceInfo, error) { return nil, nil },
	)

	s := &settingsState{dpi: 96, page: settingsPageSubtitleAudio, audioCurrentIdx: -1}
	s.loadSubtitleAudioEntries()
	if !s.subAudio.supported || !s.subAudio.processOn || len(s.audioItems) != 1 || s.audioCurrentIdx != 0 || s.audioCurrentIdx >= len(s.audioItems) {
		t.Fatalf("initial settings process state: %+v idx=%d items=%+v", s.subAudio, s.audioCurrentIdx, s.audioItems)
	}
	if got := s.hitTest((s.audioLayout().refreshBtn.Left+s.audioLayout().refreshBtn.Right)/2, (s.audioLayout().refreshBtn.Top+s.audioLayout().refreshBtn.Bottom)/2); got != settingsHitSubAudioRefresh {
		t.Fatalf("settings refresh hit = %d", got)
	}

	// 刷新：preserve selected; no save.
	programs = []mic.AudioProcessInfo{
		testUIChromeProgram(),
		{RootPID: 500, ExePath: `C:\Apps\player.exe`, Name: "player.exe", Active: false, StartTime: 9},
	}
	s.refreshSubtitlePrograms()
	if len(s.audioItems) != 2 || s.subStatusLevel != settingsStatusSuccess || !strings.Contains(s.subStatus, "已刷新") || len(saved) != 0 {
		t.Fatalf("settings refresh items=%d status=%q/%d saved=%v", len(s.audioItems), s.subStatus, s.subStatusLevel, saved)
	}
	if s.audioItems[s.audioSelected].processPID != 45532 {
		t.Fatalf("settings refresh lost selection: %+v", s.audioItems[s.audioSelected])
	}

	// 关闭开关 -> 保存系统声音，留在本页展示系统/麦克风。
	s.toggleSubtitleProcess()
	if s.subAudio.processOn || len(saved) != 1 || saved[0].Source != config.AudioSourceSystem {
		t.Fatalf("settings toggle off on=%v saved=%+v", s.subAudio.processOn, saved)
	}
	if len(s.audioItems) < 2 || s.audioItems[0].source != config.AudioSourceSystem {
		t.Fatalf("settings toggle off items=%+v", s.audioItems)
	}
	if !strings.Contains(s.subStatus, "恢复系统声音") {
		t.Fatalf("settings toggle off status=%q", s.subStatus)
	}

	// 再打开开关 -> 不保存；选择程序 -> 保存 process 并返回主页。
	s.toggleSubtitleProcess()
	if !s.subAudio.processOn || len(saved) != 1 || len(s.audioItems) != 2 {
		t.Fatalf("settings toggle on on=%v saved=%d items=%d", s.subAudio.processOn, len(saved), len(s.audioItems))
	}
	s.audioApplySelected() // selected 0 = active chrome
	if len(saved) != 2 || saved[1].Source != config.AudioSourceProcess || saved[1].ProcessPID != 45532 {
		t.Fatalf("settings select process saved=%+v", saved)
	}
	if s.page != settingsPageMain || !strings.Contains(s.status, "已保存字幕输入源") {
		t.Fatalf("settings after select page=%d status=%q", s.page, s.status)
	}
	if listCalls < 1 {
		t.Fatal("list processes should have been called")
	}
}

func TestSubtitleAudioInputNameProcessSummary(t *testing.T) {
	cfg := testUISavedProcessCfg()
	stubSubtitleAudioHooks(t,
		func() bool { return true },
		func() (config.SubtitleAudioConfig, error) { return cfg, nil },
		nil,
		nil,
		func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error) {
			return testUIChromeProgram(), true, nil
		},
		nil,
	)
	if got := subtitleAudioInputName(); got != "指定程序：chrome.exe" {
		t.Fatalf("running process summary = %q", got)
	}
	stubSubtitleAudioHooks(t, nil, nil, nil, nil, func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error) {
		return mic.AudioProcessInfo{}, false, nil
	}, nil)
	if got := subtitleAudioInputName(); !strings.Contains(got, "指定程序：chrome.exe") || !strings.Contains(got, "未运行") {
		t.Fatalf("missing process summary = %q", got)
	}
	stubSubtitleAudioHooks(t, func() bool { return false }, nil, nil, nil, nil, nil)
	if got := subtitleAudioInputName(); !strings.Contains(got, "指定程序：chrome.exe") || !strings.Contains(got, "系统不支持") {
		t.Fatalf("unsupported process summary = %q", got)
	}
}
