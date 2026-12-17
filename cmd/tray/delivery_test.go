package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"online_asr_go/tray"
)

type deliveryRecorder struct {
	events []string

	foregroundHWND  uintptr
	sendResult      tray.InputResult
	sendReason      string
	copyErr         error
	toastAvailable  bool
	toastShowResult bool

	lastResults []string
	sendCalls   int
	sendText    string
	sendTarget  uintptr
	copyCalls   int
	hideCalls   int
	toastCalls  int
	toastReason string
	toastAnchor uintptr
}

func (r *deliveryRecorder) ops() deliveryOps {
	return deliveryOps{
		foreground: func() uintptr { return r.foregroundHWND },
		send: func(text string, target uintptr) (tray.InputResult, string) {
			r.events = append(r.events, "send")
			r.sendCalls++
			r.sendText = text
			r.sendTarget = target
			return r.sendResult, r.sendReason
		},
		copyClipboard: func(text string) error {
			r.events = append(r.events, "copy")
			r.copyCalls++
			return r.copyErr
		},
		setLastResult: func(text string) {
			r.events = append(r.events, "lastResult")
			r.lastResults = append(r.lastResults, text)
		},
		toastAvailable: func() bool { return r.toastAvailable },
		hideOverlay: func() {
			r.events = append(r.events, "hideOverlay")
			r.hideCalls++
		},
		showClipboardToast: func(reason string, anchor uintptr) bool {
			r.events = append(r.events, "showToast")
			r.toastCalls++
			r.toastReason = reason
			r.toastAnchor = anchor
			return r.toastShowResult
		},
	}
}

func (r *deliveryRecorder) eventString() string {
	return strings.Join(r.events, ",")
}

func TestDeliverEmptyAndErrorNoCopyOrToast(t *testing.T) {
	t.Run("no speech", func(t *testing.T) {
		r := &deliveryRecorder{toastAvailable: true, toastShowResult: true}
		plan := deliverDictationResult("", nil, 100, r.ops())
		if plan.outcome != deliveryNoSpeech {
			t.Fatalf("outcome = %v, want noSpeech", plan.outcome)
		}
		if plan.overlayStatus != "未识别到语音" || plan.overlayText != "请靠近麦克风重试" || plan.overlayLevel != tray.OverlayWarning {
			t.Fatalf("unexpected overlay plan: %+v", plan)
		}
		if plan.overlayDelay != 1600*time.Millisecond || plan.skipScheduleHide {
			t.Fatalf("unexpected hide plan: %+v", plan)
		}
		if len(r.events) != 0 || len(r.lastResults) != 0 || r.copyCalls != 0 || r.toastCalls != 0 || r.sendCalls != 0 || r.hideCalls != 0 {
			t.Fatalf("empty result should have no side effects: events=%v last=%v", r.events, r.lastResults)
		}
	})

	t.Run("finish error", func(t *testing.T) {
		r := &deliveryRecorder{toastAvailable: true, toastShowResult: true}
		plan := deliverDictationResult("", errors.New("network"), 100, r.ops())
		if plan.outcome != deliveryError {
			t.Fatalf("outcome = %v, want error", plan.outcome)
		}
		if plan.overlayStatus != "识别失败" || plan.overlayText != "请检查网络后重试" || plan.overlayLevel != tray.OverlayError {
			t.Fatalf("unexpected overlay plan: %+v", plan)
		}
		if len(r.events) != 0 || len(r.lastResults) != 0 || r.copyCalls != 0 || r.toastCalls != 0 {
			t.Fatalf("error without result should have no copy/toast/lastResult: %v", r.events)
		}
	})
}

func TestDeliverInsertedSuccessNoFallback(t *testing.T) {
	r := &deliveryRecorder{
		foregroundHWND:  100,
		sendResult:      tray.InputInserted,
		toastAvailable:  true,
		toastShowResult: true,
	}
	plan := deliverDictationResult("你好世界", nil, 100, r.ops())
	if plan.outcome != deliveryInserted {
		t.Fatalf("outcome = %v, want inserted", plan.outcome)
	}
	if plan.overlayStatus != "已输入" || plan.overlayText != "你好世界" || plan.overlayLevel != tray.OverlaySuccess {
		t.Fatalf("unexpected success overlay plan: %+v", plan)
	}
	if plan.overlayDelay != 800*time.Millisecond || plan.skipScheduleHide {
		t.Fatalf("unexpected success hide plan: %+v", plan)
	}
	if r.eventString() != "lastResult,send" {
		t.Fatalf("events = %q, want lastResult,send", r.eventString())
	}
	if r.sendText != "你好世界" || r.sendTarget != 100 {
		t.Fatalf("send args = (%q,%d)", r.sendText, r.sendTarget)
	}
	if r.copyCalls != 0 || r.toastCalls != 0 || r.hideCalls != 0 {
		t.Fatalf("inserted must not copy/toast/hide: copy=%d toast=%d hide=%d", r.copyCalls, r.toastCalls, r.hideCalls)
	}
	if len(r.lastResults) != 1 || r.lastResults[0] != "你好世界" {
		t.Fatalf("lastResult = %v", r.lastResults)
	}
}

func TestDeliverTargetZeroCopiesToToast(t *testing.T) {
	r := &deliveryRecorder{
		foregroundHWND:  42,
		sendResult:      tray.InputInserted,
		toastAvailable:  true,
		toastShowResult: true,
	}
	plan := deliverDictationResult("内容", nil, 0, r.ops())
	if plan.outcome != deliveryCopiedToast || !plan.skipScheduleHide {
		t.Fatalf("plan = %+v, want copiedToast with scheduleHide skipped", plan)
	}
	if plan.overlayStatus != "" {
		t.Fatalf("toast path must not also request warning overlay: %+v", plan)
	}
	if r.sendCalls != 0 {
		t.Fatalf("target==0 must not call send, calls=%d", r.sendCalls)
	}
	if r.eventString() != "lastResult,copy,hideOverlay,showToast" {
		t.Fatalf("events = %q", r.eventString())
	}
	if r.toastCalls != 1 || r.toastReason != "" || r.toastAnchor != 42 {
		t.Fatalf("toast args reason=%q anchor=%d calls=%d", r.toastReason, r.toastAnchor, r.toastCalls)
	}
	if len(r.lastResults) != 1 || r.lastResults[0] != "内容" {
		t.Fatalf("lastResult = %v", r.lastResults)
	}
}

func TestDeliverForegroundChangedCopiesToToast(t *testing.T) {
	r := &deliveryRecorder{
		foregroundHWND:  200,
		sendResult:      tray.InputInserted,
		toastAvailable:  true,
		toastShowResult: true,
	}
	plan := deliverDictationResult("切换后的内容", nil, 100, r.ops())
	if plan.outcome != deliveryCopiedToast || !plan.skipScheduleHide || plan.overlayStatus != "" {
		t.Fatalf("plan = %+v, want copiedToast only", plan)
	}
	if r.sendCalls != 0 {
		t.Fatalf("foreground mismatch must skip send, calls=%d", r.sendCalls)
	}
	if r.eventString() != "lastResult,copy,hideOverlay,showToast" {
		t.Fatalf("events = %q, lastResult must precede copy/hide/toast and hide before toast", r.eventString())
	}
	if r.toastReason != tray.InputFailWindowChanged || r.toastAnchor != 200 {
		t.Fatalf("toast reason=%q anchor=%d, want %q/200", r.toastReason, r.toastAnchor, tray.InputFailWindowChanged)
	}
}

func TestDeliverSendNotInsertedReasonAndToast(t *testing.T) {
	r := &deliveryRecorder{
		foregroundHWND:  100,
		sendResult:      tray.InputNotInserted,
		sendReason:      tray.InputFailPaste,
		toastAvailable:  true,
		toastShowResult: true,
	}
	plan := deliverDictationResult("粘贴失败内容", nil, 100, r.ops())
	if plan.outcome != deliveryCopiedToast || !plan.skipScheduleHide || plan.overlayStatus != "" {
		t.Fatalf("plan = %+v, want copiedToast only", plan)
	}
	if r.eventString() != "lastResult,send,copy,hideOverlay,showToast" {
		t.Fatalf("events = %q", r.eventString())
	}
	if r.toastReason != tray.InputFailPaste || r.toastAnchor != 100 {
		t.Fatalf("toast reason=%q anchor=%d, want %q/100", r.toastReason, r.toastAnchor, tray.InputFailPaste)
	}
}

func TestDeliverForegroundChangedInsideSendNotInserted(t *testing.T) {
	// 初始前台检查通过，但 SendTextToTarget 内再次校验发现已切换。
	r := &deliveryRecorder{
		foregroundHWND:  100,
		sendResult:      tray.InputNotInserted,
		sendReason:      tray.InputFailWindowChanged,
		toastAvailable:  true,
		toastShowResult: true,
	}
	plan := deliverDictationResult("结果", nil, 100, r.ops())
	if plan.outcome != deliveryCopiedToast {
		t.Fatalf("plan = %+v, want copiedToast", plan)
	}
	if r.sendCalls != 1 || r.toastReason != tray.InputFailWindowChanged || r.toastAnchor != 100 {
		t.Fatalf("send=%d reason=%q anchor=%d", r.sendCalls, r.toastReason, r.toastAnchor)
	}
}

func TestDeliverCopyFailureNoCopiedToast(t *testing.T) {
	cases := []struct {
		name       string
		fg         uintptr
		sendResult tray.InputResult
		sendReason string
		wantDetail string
		wantEvents string
	}{
		{
			name:       "paste failed and clipboard locked",
			fg:         100,
			sendResult: tray.InputNotInserted,
			sendReason: tray.InputFailPaste,
			wantDetail: "请检查目标窗口权限",
			wantEvents: "lastResult,send,copy",
		},
		{
			name:       "foreground changed and clipboard locked",
			fg:         200,
			sendResult: tray.InputInserted,
			wantDetail: "无法写入剪贴板",
			wantEvents: "lastResult,copy",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &deliveryRecorder{
				foregroundHWND:  tc.fg,
				sendResult:      tc.sendResult,
				sendReason:      tc.sendReason,
				copyErr:         errors.New("clipboard locked"),
				toastAvailable:  true,
				toastShowResult: true,
			}
			plan := deliverDictationResult("结果", nil, 100, r.ops())
			if plan.outcome != deliveryCopyFailed {
				t.Fatalf("outcome = %v, want copyFailed", plan.outcome)
			}
			if plan.overlayStatus != "输入失败" || plan.overlayText != tc.wantDetail || plan.overlayLevel != tray.OverlayError {
				t.Fatalf("overlay plan = %+v, want 输入失败/%q/Error", plan, tc.wantDetail)
			}
			if plan.overlayDelay != 1600*time.Millisecond || plan.skipScheduleHide {
				t.Fatalf("copy failure should keep normal overlay delay: %+v", plan)
			}
			if r.eventString() != tc.wantEvents {
				t.Fatalf("events = %q, want %q", r.eventString(), tc.wantEvents)
			}
			if r.toastCalls != 0 || r.hideCalls != 0 {
				t.Fatalf("copy failure must not toast or hide overlay: toast=%d hide=%d", r.toastCalls, r.hideCalls)
			}
			if len(r.lastResults) != 1 || r.lastResults[0] != "结果" {
				t.Fatalf("lastResult should still update on copy failure: %v", r.lastResults)
			}
		})
	}
}

func TestDeliverToastUnavailableFallsBackToOverlayWarning(t *testing.T) {
	cases := []struct {
		name       string
		fg         uintptr
		sendResult tray.InputResult
		sendReason string
		wantStatus string
		wantEvents string
	}{
		{
			name:       "foreground changed",
			fg:         200,
			sendResult: tray.InputInserted,
			wantStatus: "窗口已切换",
			wantEvents: "lastResult,copy",
		},
		{
			name:       "paste failed",
			fg:         100,
			sendResult: tray.InputNotInserted,
			sendReason: tray.InputFailPaste,
			wantStatus: "无法粘贴",
			wantEvents: "lastResult,send,copy",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &deliveryRecorder{
				foregroundHWND:  tc.fg,
				sendResult:      tc.sendResult,
				sendReason:      tc.sendReason,
				toastAvailable:  false,
				toastShowResult: true,
			}
			plan := deliverDictationResult("结果", nil, 100, r.ops())
			if plan.outcome != deliveryCopiedOverlayWarning {
				t.Fatalf("outcome = %v, want copiedOverlayWarning", plan.outcome)
			}
			if plan.overlayStatus != tc.wantStatus || plan.overlayText != "结果已复制到剪贴板" || plan.overlayLevel != tray.OverlayWarning {
				t.Fatalf("overlay plan = %+v", plan)
			}
			if plan.overlayDelay != 1600*time.Millisecond || plan.skipScheduleHide {
				t.Fatalf("overlay fallback should use normal warning delay: %+v", plan)
			}
			if r.eventString() != tc.wantEvents {
				t.Fatalf("events = %q, want %q", r.eventString(), tc.wantEvents)
			}
			if r.hideCalls != 0 || r.toastCalls != 0 {
				t.Fatalf("unavailable toast must not hide overlay or call toast: hide=%d toast=%d", r.hideCalls, r.toastCalls)
			}
		})
	}
}

func TestDeliverToastShowFailureRestoresWarningOverlay(t *testing.T) {
	r := &deliveryRecorder{
		foregroundHWND:  200,
		sendResult:      tray.InputInserted,
		toastAvailable:  true,
		toastShowResult: false,
	}
	plan := deliverDictationResult("结果", nil, 100, r.ops())
	if plan.outcome != deliveryCopiedOverlayWarning {
		t.Fatalf("outcome = %v, want overlay warning fallback", plan.outcome)
	}
	if r.eventString() != "lastResult,copy,hideOverlay,showToast" {
		t.Fatalf("events = %q", r.eventString())
	}
	if plan.overlayStatus != "窗口已切换" || plan.overlayText != "结果已复制到剪贴板" || plan.skipScheduleHide {
		t.Fatalf("fallback plan should re-show warning overlay: %+v", plan)
	}
}

func TestDeliverLastResultSetBeforeAnyOutcomeForNonEmpty(t *testing.T) {
	scenarios := []struct {
		name string
		rec  *deliveryRecorder
	}{
		{"inserted", &deliveryRecorder{foregroundHWND: 100, sendResult: tray.InputInserted, toastAvailable: true, toastShowResult: true}},
		{"copied toast", &deliveryRecorder{foregroundHWND: 200, sendResult: tray.InputInserted, toastAvailable: true, toastShowResult: true}},
		{"copied overlay", &deliveryRecorder{foregroundHWND: 200, sendResult: tray.InputInserted, toastAvailable: false}},
		{"copy failed", &deliveryRecorder{foregroundHWND: 200, sendResult: tray.InputInserted, copyErr: errors.New("locked"), toastAvailable: true, toastShowResult: true}},
	}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			plan := deliverDictationResult("最新结果", nil, 100, sc.rec.ops())
			if len(sc.rec.lastResults) != 1 || sc.rec.lastResults[0] != "最新结果" {
				t.Fatalf("lastResult = %v, want exactly once with latest result", sc.rec.lastResults)
			}
			if len(sc.rec.events) == 0 || sc.rec.events[0] != "lastResult" {
				t.Fatalf("events = %v, lastResult must be the first side effect", sc.rec.events)
			}
			if plan.outcome == deliveryInserted && sc.rec.copyCalls != 0 {
				t.Fatal("inserted outcome copied to clipboard unexpectedly")
			}
		})
	}
}
