package delivery

import (
	"errors"
	"strings"
	"testing"
	"time"
)

type deliveryRecorder struct {
	events []string

	foregroundHWND  TargetID
	sendResult      InputResult
	sendReason      string
	copyErr         error
	toastAvailable  bool
	toastShowResult bool

	lastResults []string
	sendCalls   int
	sendText    string
	sendTarget  TargetID
	copyCalls   int
	hideCalls   int
	toastCalls  int
	toastReason string
	toastAnchor TargetID
}

func (r *deliveryRecorder) ops() Ops {
	return Ops{
		Foreground: func() TargetID { return r.foregroundHWND },
		Send: func(text string, target TargetID) (InputResult, string) {
			r.events = append(r.events, "send")
			r.sendCalls++
			r.sendText = text
			r.sendTarget = target
			return r.sendResult, r.sendReason
		},
		CopyClipboard: func(text string) error {
			r.events = append(r.events, "copy")
			r.copyCalls++
			return r.copyErr
		},
		SetLastResult: func(text string) {
			r.events = append(r.events, "lastResult")
			r.lastResults = append(r.lastResults, text)
		},
		ToastAvailable: func() bool { return r.toastAvailable },
		HideOverlay: func() {
			r.events = append(r.events, "hideOverlay")
			r.hideCalls++
		},
		ShowClipboardToast: func(reason string, anchor TargetID) bool {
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
		plan := DeliverDictationResult("", nil, 100, r.ops())
		if plan.Outcome != OutcomeNoSpeech {
			t.Fatalf("outcome = %v, want noSpeech", plan.Outcome)
		}
		if plan.OverlayStatus != "未识别到语音" || plan.OverlayText != "请靠近麦克风重试" || plan.OverlayLevel != OverlayWarning {
			t.Fatalf("unexpected overlay plan: %+v", plan)
		}
		if plan.OverlayDelay != 1600*time.Millisecond || plan.SkipScheduleHide {
			t.Fatalf("unexpected hide plan: %+v", plan)
		}
		if len(r.events) != 0 || len(r.lastResults) != 0 || r.copyCalls != 0 || r.toastCalls != 0 || r.sendCalls != 0 || r.hideCalls != 0 {
			t.Fatalf("empty result should have no side effects: events=%v last=%v", r.events, r.lastResults)
		}
	})

	t.Run("finish error", func(t *testing.T) {
		r := &deliveryRecorder{toastAvailable: true, toastShowResult: true}
		plan := DeliverDictationResult("", errors.New("network"), 100, r.ops())
		if plan.Outcome != OutcomeError {
			t.Fatalf("outcome = %v, want error", plan.Outcome)
		}
		if plan.OverlayStatus != "识别失败" || plan.OverlayText != "请检查网络后重试" || plan.OverlayLevel != OverlayError {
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
		sendResult:      InputInserted,
		toastAvailable:  true,
		toastShowResult: true,
	}
	plan := DeliverDictationResult("你好世界", nil, 100, r.ops())
	if plan.Outcome != OutcomeInserted {
		t.Fatalf("outcome = %v, want inserted", plan.Outcome)
	}
	if plan.OverlayStatus != "已输入" || plan.OverlayText != "你好世界" || plan.OverlayLevel != OverlaySuccess {
		t.Fatalf("unexpected success overlay plan: %+v", plan)
	}
	if plan.OverlayDelay != 800*time.Millisecond || plan.SkipScheduleHide {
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
		sendResult:      InputInserted,
		toastAvailable:  true,
		toastShowResult: true,
	}
	plan := DeliverDictationResult("内容", nil, 0, r.ops())
	if plan.Outcome != OutcomeCopiedToast || !plan.SkipScheduleHide {
		t.Fatalf("plan = %+v, want copiedToast with scheduleHide skipped", plan)
	}
	if plan.OverlayStatus != "" {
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
		sendResult:      InputInserted,
		toastAvailable:  true,
		toastShowResult: true,
	}
	plan := DeliverDictationResult("切换后的内容", nil, 100, r.ops())
	if plan.Outcome != OutcomeCopiedToast || !plan.SkipScheduleHide || plan.OverlayStatus != "" {
		t.Fatalf("plan = %+v, want copiedToast only", plan)
	}
	if r.sendCalls != 0 {
		t.Fatalf("foreground mismatch must skip send, calls=%d", r.sendCalls)
	}
	if r.eventString() != "lastResult,copy,hideOverlay,showToast" {
		t.Fatalf("events = %q, lastResult must precede copy/hide/toast and hide before toast", r.eventString())
	}
	if r.toastReason != InputFailWindowChanged || r.toastAnchor != 200 {
		t.Fatalf("toast reason=%q anchor=%d, want %q/200", r.toastReason, r.toastAnchor, InputFailWindowChanged)
	}
}

func TestDeliverSendNotInsertedReasonAndToast(t *testing.T) {
	r := &deliveryRecorder{
		foregroundHWND:  100,
		sendResult:      InputNotInserted,
		sendReason:      InputFailPaste,
		toastAvailable:  true,
		toastShowResult: true,
	}
	plan := DeliverDictationResult("粘贴失败内容", nil, 100, r.ops())
	if plan.Outcome != OutcomeCopiedToast || !plan.SkipScheduleHide || plan.OverlayStatus != "" {
		t.Fatalf("plan = %+v, want copiedToast only", plan)
	}
	if r.eventString() != "lastResult,send,copy,hideOverlay,showToast" {
		t.Fatalf("events = %q", r.eventString())
	}
	if r.toastReason != InputFailPaste || r.toastAnchor != 100 {
		t.Fatalf("toast reason=%q anchor=%d, want %q/100", r.toastReason, r.toastAnchor, InputFailPaste)
	}
}

func TestDeliverForegroundChangedInsideSendNotInserted(t *testing.T) {
	// 初始前台检查通过，但 SendTextToTarget 内再次校验发现已切换。
	r := &deliveryRecorder{
		foregroundHWND:  100,
		sendResult:      InputNotInserted,
		sendReason:      InputFailWindowChanged,
		toastAvailable:  true,
		toastShowResult: true,
	}
	plan := DeliverDictationResult("结果", nil, 100, r.ops())
	if plan.Outcome != OutcomeCopiedToast {
		t.Fatalf("plan = %+v, want copiedToast", plan)
	}
	if r.sendCalls != 1 || r.toastReason != InputFailWindowChanged || r.toastAnchor != 100 {
		t.Fatalf("send=%d reason=%q anchor=%d", r.sendCalls, r.toastReason, r.toastAnchor)
	}
}

func TestInputResultConstantsFailSafe(t *testing.T) {
	var zero InputResult
	if zero != InputResultUnknown || InputResultUnknown != 0 {
		t.Fatalf("zero InputResult = %v, want InputResultUnknown(0)", zero)
	}
	if InputInserted == InputResultUnknown || InputNotInserted == InputResultUnknown || InputInserted == InputNotInserted {
		t.Fatalf("InputResult constants must be distinct and nonzero for success/failure: unknown=%d inserted=%d notInserted=%d",
			InputResultUnknown, InputInserted, InputNotInserted)
	}
}

func TestDeliverUnknownOrInvalidSendResultFailsSafe(t *testing.T) {
	cases := []struct {
		name       string
		result     InputResult
		sendReason string
	}{
		{"zero default", InputResultUnknown, ""},
		{"zero with window reason", InputResultUnknown, InputFailWindowChanged},
		{"invalid negative", InputResult(-1), InputFailWindowChanged},
		{"invalid high", InputResult(42), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &deliveryRecorder{
				foregroundHWND:  100,
				sendResult:      tc.result,
				sendReason:      tc.sendReason,
				toastAvailable:  true,
				toastShowResult: true,
			}
			plan := DeliverDictationResult("内容", nil, 100, r.ops())
			if plan.Outcome != OutcomeCopiedToast || !plan.SkipScheduleHide || plan.OverlayStatus != "" {
				t.Fatalf("plan = %+v, want copiedToast only", plan)
			}
			if r.eventString() != "lastResult,send,copy,hideOverlay,showToast" {
				t.Fatalf("events = %q, want clipboard fallback", r.eventString())
			}
			if r.toastReason != InputFailPaste {
				t.Fatalf("toast reason = %q, want %q", r.toastReason, InputFailPaste)
			}
		})
	}
}

func TestDeliverExplicitNotInsertedPreservesReason(t *testing.T) {
	r := &deliveryRecorder{
		foregroundHWND:  100,
		sendResult:      InputNotInserted,
		sendReason:      InputFailWindowChanged,
		toastAvailable:  true,
		toastShowResult: true,
	}
	plan := DeliverDictationResult("内容", nil, 100, r.ops())
	if plan.Outcome != OutcomeCopiedToast {
		t.Fatalf("outcome = %v, want copiedToast", plan.Outcome)
	}
	if r.toastReason != InputFailWindowChanged {
		t.Fatalf("toast reason = %q, want %q", r.toastReason, InputFailWindowChanged)
	}
	if r.eventString() != "lastResult,send,copy,hideOverlay,showToast" {
		t.Fatalf("events = %q", r.eventString())
	}
}

func TestDeliverCopyFailureNoCopiedToast(t *testing.T) {
	cases := []struct {
		name       string
		fg         TargetID
		sendResult InputResult
		sendReason string
		wantDetail string
		wantEvents string
	}{
		{
			name:       "paste failed and clipboard locked",
			fg:         100,
			sendResult: InputNotInserted,
			sendReason: InputFailPaste,
			wantDetail: "请检查目标窗口权限",
			wantEvents: "lastResult,send,copy",
		},
		{
			name:       "foreground changed and clipboard locked",
			fg:         200,
			sendResult: InputInserted,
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
			plan := DeliverDictationResult("结果", nil, 100, r.ops())
			if plan.Outcome != OutcomeCopyFailed {
				t.Fatalf("outcome = %v, want copyFailed", plan.Outcome)
			}
			if plan.OverlayStatus != "输入失败" || plan.OverlayText != tc.wantDetail || plan.OverlayLevel != OverlayError {
				t.Fatalf("overlay plan = %+v, want 输入失败/%q/Error", plan, tc.wantDetail)
			}
			if plan.OverlayDelay != 1600*time.Millisecond || plan.SkipScheduleHide {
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
		fg         TargetID
		sendResult InputResult
		sendReason string
		wantStatus string
		wantEvents string
	}{
		{
			name:       "foreground changed",
			fg:         200,
			sendResult: InputInserted,
			wantStatus: "窗口已切换",
			wantEvents: "lastResult,copy",
		},
		{
			name:       "paste failed",
			fg:         100,
			sendResult: InputNotInserted,
			sendReason: InputFailPaste,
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
			plan := DeliverDictationResult("结果", nil, 100, r.ops())
			if plan.Outcome != OutcomeCopiedOverlayWarning {
				t.Fatalf("outcome = %v, want copiedOverlayWarning", plan.Outcome)
			}
			if plan.OverlayStatus != tc.wantStatus || plan.OverlayText != "结果已复制到剪贴板" || plan.OverlayLevel != OverlayWarning {
				t.Fatalf("overlay plan = %+v", plan)
			}
			if plan.OverlayDelay != 1600*time.Millisecond || plan.SkipScheduleHide {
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
		sendResult:      InputInserted,
		toastAvailable:  true,
		toastShowResult: false,
	}
	plan := DeliverDictationResult("结果", nil, 100, r.ops())
	if plan.Outcome != OutcomeCopiedOverlayWarning {
		t.Fatalf("outcome = %v, want overlay warning fallback", plan.Outcome)
	}
	if r.eventString() != "lastResult,copy,hideOverlay,showToast" {
		t.Fatalf("events = %q", r.eventString())
	}
	if plan.OverlayStatus != "窗口已切换" || plan.OverlayText != "结果已复制到剪贴板" || plan.SkipScheduleHide {
		t.Fatalf("fallback plan should re-show warning overlay: %+v", plan)
	}
}

func TestDeliveryPlanHelpers(t *testing.T) {
	if got := PlanForNoResult(errors.New("network")); got != (Plan{
		Outcome:       OutcomeError,
		OverlayStatus: "识别失败",
		OverlayText:   "请检查网络后重试",
		OverlayLevel:  OverlayError,
		OverlayDelay:  DefaultOverlayDelay,
	}) {
		t.Fatalf("PlanForNoResult(error) = %+v", got)
	}
	if got := PlanForNoResult(nil); got != (Plan{
		Outcome:       OutcomeNoSpeech,
		OverlayStatus: "未识别到语音",
		OverlayText:   "请靠近麦克风重试",
		OverlayLevel:  OverlayWarning,
		OverlayDelay:  DefaultOverlayDelay,
	}) {
		t.Fatalf("PlanForNoResult(nil) = %+v", got)
	}

	insertionCases := []struct {
		name       string
		target     TargetID
		foreground TargetID
		wantSend   bool
		wantReason string
	}{
		{"zero target", 0, 100, false, ""},
		{"matched foreground", 100, 100, true, ""},
		{"foreground changed", 100, 200, false, InputFailWindowChanged},
	}
	for _, tc := range insertionCases {
		t.Run("insertion/"+tc.name, func(t *testing.T) {
			send, reason := DecideInsertion(tc.target, tc.foreground)
			if send != tc.wantSend || reason != tc.wantReason {
				t.Fatalf("DecideInsertion(%d,%d) = (%v,%q), want (%v,%q)",
					tc.target, tc.foreground, send, reason, tc.wantSend, tc.wantReason)
			}
		})
	}

	if got := PlanForInserted("hi"); got != (Plan{
		Outcome:       OutcomeInserted,
		OverlayStatus: "已输入",
		OverlayText:   "hi",
		OverlayLevel:  OverlaySuccess,
		OverlayDelay:  InsertedOverlayDelay,
	}) {
		t.Fatalf("PlanForInserted = %+v", got)
	}

	copiedCases := []struct {
		reason         string
		toastAvailable bool
		wantTryToast   bool
		wantStatus     string
	}{
		{InputFailWindowChanged, true, true, ""},
		{InputFailPaste, true, true, ""},
		{"", true, true, ""},
		{InputFailWindowChanged, false, false, "窗口已切换"},
		{InputFailPaste, false, false, "无法粘贴"},
		{"", false, false, "已复制到剪贴板"},
	}
	for _, tc := range copiedCases {
		t.Run("copied/"+tc.reason+"/"+boolName(tc.toastAvailable), func(t *testing.T) {
			plan, tryToast := PlanForClipboardCopied(tc.reason, tc.toastAvailable)
			if tryToast != tc.wantTryToast {
				t.Fatalf("tryToast = %v, want %v", tryToast, tc.wantTryToast)
			}
			if tryToast {
				if plan != (Plan{}) {
					t.Fatalf("plan before toast = %+v, want zero", plan)
				}
				return
			}
			want := Plan{
				Outcome:       OutcomeCopiedOverlayWarning,
				OverlayStatus: tc.wantStatus,
				OverlayText:   "结果已复制到剪贴板",
				OverlayLevel:  OverlayWarning,
				OverlayDelay:  DefaultOverlayDelay,
			}
			if plan != want {
				t.Fatalf("plan = %+v, want %+v", plan, want)
			}
		})
	}

	if got := PlanForToastAttempt(true, InputFailPaste); got != (Plan{Outcome: OutcomeCopiedToast, SkipScheduleHide: true}) {
		t.Fatalf("PlanForToastAttempt(true) = %+v", got)
	}
	if got := PlanForToastAttempt(false, InputFailPaste); got.Outcome != OutcomeCopiedOverlayWarning || got.OverlayStatus != "无法粘贴" {
		t.Fatalf("PlanForToastAttempt(false) = %+v", got)
	}
	if got := PlanForCopyFailed(InputFailPaste); got.OverlayText != "请检查目标窗口权限" || got.OverlayLevel != OverlayError {
		t.Fatalf("PlanForCopyFailed(paste) = %+v", got)
	}
	if got := PlanForCopyFailed(InputFailWindowChanged); got.OverlayText != "无法写入剪贴板" || got.OverlayLevel != OverlayError {
		t.Fatalf("PlanForCopyFailed(window) = %+v", got)
	}
}

func boolName(v bool) string {
	if v {
		return "toast"
	}
	return "no-toast"
}

func TestDeliverLastResultSetBeforeAnyOutcomeForNonEmpty(t *testing.T) {
	scenarios := []struct {
		name string
		rec  *deliveryRecorder
	}{
		{"inserted", &deliveryRecorder{foregroundHWND: 100, sendResult: InputInserted, toastAvailable: true, toastShowResult: true}},
		{"copied toast", &deliveryRecorder{foregroundHWND: 200, sendResult: InputInserted, toastAvailable: true, toastShowResult: true}},
		{"copied overlay", &deliveryRecorder{foregroundHWND: 200, sendResult: InputInserted, toastAvailable: false}},
		{"copy failed", &deliveryRecorder{foregroundHWND: 200, sendResult: InputInserted, copyErr: errors.New("locked"), toastAvailable: true, toastShowResult: true}},
	}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			plan := DeliverDictationResult("最新结果", nil, 100, sc.rec.ops())
			if len(sc.rec.lastResults) != 1 || sc.rec.lastResults[0] != "最新结果" {
				t.Fatalf("lastResult = %v, want exactly once with latest result", sc.rec.lastResults)
			}
			if len(sc.rec.events) == 0 || sc.rec.events[0] != "lastResult" {
				t.Fatalf("events = %v, lastResult must be the first side effect", sc.rec.events)
			}
			if plan.Outcome == OutcomeInserted && sc.rec.copyCalls != 0 {
				t.Fatal("inserted outcome copied to clipboard unexpectedly")
			}
		})
	}
}
