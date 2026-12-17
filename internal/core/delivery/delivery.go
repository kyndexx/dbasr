// Package delivery contains the platform-neutral dictation result delivery
// decision logic and side-effect plan. Platform implementations inject
// foreground detection, text insertion, clipboard, overlay, and toast
// behavior through Ops so desktop and mobile clients share the same fallback
// semantics.
package delivery

import (
	"errors"
	"time"
)

// TargetID is an opaque platform handle identifying the destination input
// target or the window that anchors a clipboard toast. Windows stores an HWND;
// Android stores a numeric, bridge-owned token mapped to an
// InputConnection/window (never a raw Java object pointer). The bridge owns
// token lifecycle and must validate that a target is still focused and
// editable at send time, returning InputNotInserted with a reason otherwise.
// Zero means no target (clipboard-only delivery).
type TargetID uintptr

// InputResult reports the outcome of a single Send attempt. The zero value is
// deliberately InputResultUnknown so that a missing/uninitialized response can
// never be mistaken for successful text insertion.
type InputResult int

const (
	InputResultUnknown InputResult = iota
	InputInserted
	InputNotInserted
)

const (
	InputFailWindowChanged = "窗口已切换"
	InputFailPaste         = "无法粘贴"
)

// OverlayLevel identifies the overlay tone requested by a delivery plan.
// OverlayNone means no overlay update should be shown.
type OverlayLevel int

const (
	OverlayNone OverlayLevel = iota
	OverlaySuccess
	OverlayWarning
	OverlayError
)

type Outcome int

const (
	OutcomeInserted Outcome = iota
	OutcomeCopiedToast
	OutcomeCopiedOverlayWarning
	OutcomeCopyFailed
	OutcomeError
	OutcomeNoSpeech
)

// Ops injects all platform side effects used by DeliverDictationResult.
// Send implementations must explicitly return InputInserted or
// InputNotInserted; InputResultUnknown or any other value is treated as a
// failed insertion with InputFailPaste fallback.
type Ops struct {
	Foreground         func() TargetID
	Send               func(text string, target TargetID) (InputResult, string)
	CopyClipboard      func(text string) error
	SetLastResult      func(text string)
	ToastAvailable     func() bool
	HideOverlay        func()
	ShowClipboardToast func(reason string, anchor TargetID) bool
}

// Plan is the outcome of DeliverDictationResult along with the overlay/hide
// behavior the platform shell should apply.
type Plan struct {
	Outcome          Outcome
	OverlayStatus    string
	OverlayText      string
	OverlayLevel     OverlayLevel
	OverlayDelay     time.Duration
	SkipScheduleHide bool
}

const (
	// DefaultOverlayDelay is the overlay auto-hide delay for error/warning plans.
	DefaultOverlayDelay = 1600 * time.Millisecond
	// InsertedOverlayDelay is the overlay auto-hide delay after successful input.
	InsertedOverlayDelay = 800 * time.Millisecond
)

// PlanForNoResult returns the plan for empty dictation results (error or
// no-speech warnings).
func PlanForNoResult(finishErr error) Plan {
	if finishErr != nil {
		return Plan{
			Outcome:       OutcomeError,
			OverlayStatus: "识别失败",
			OverlayText:   "请检查网络后重试",
			OverlayLevel:  OverlayError,
			OverlayDelay:  DefaultOverlayDelay,
		}
	}
	return Plan{
		Outcome:       OutcomeNoSpeech,
		OverlayStatus: "未识别到语音",
		OverlayText:   "请靠近麦克风重试",
		OverlayLevel:  OverlayWarning,
		OverlayDelay:  DefaultOverlayDelay,
	}
}

// DecideInsertion decides whether a send attempt should be made and which
// failure reason applies when it is skipped. A zero target means
// clipboard-only delivery with no failure reason.
func DecideInsertion(target, foreground TargetID) (send bool, reason string) {
	if target == 0 {
		return false, ""
	}
	if foreground == target {
		return true, ""
	}
	return false, InputFailWindowChanged
}

// PlanForInserted returns the success plan when text was inserted.
func PlanForInserted(result string) Plan {
	return Plan{
		Outcome:       OutcomeInserted,
		OverlayStatus: "已输入",
		OverlayText:   result,
		OverlayLevel:  OverlaySuccess,
		OverlayDelay:  InsertedOverlayDelay,
	}
}

// CopiedOverlayStatus returns the overlay status for a clipboard fallback.
func CopiedOverlayStatus(reason string) string {
	switch reason {
	case InputFailWindowChanged:
		return "窗口已切换"
	case InputFailPaste:
		return "无法粘贴"
	default:
		return "已复制到剪贴板"
	}
}

// PlanForCopiedOverlayWarning returns the overlay-warning fallback plan after
// copying to the clipboard when no clipboard toast can be shown.
func PlanForCopiedOverlayWarning(reason string) Plan {
	return Plan{
		Outcome:       OutcomeCopiedOverlayWarning,
		OverlayStatus: CopiedOverlayStatus(reason),
		OverlayText:   "结果已复制到剪贴板",
		OverlayLevel:  OverlayWarning,
		OverlayDelay:  DefaultOverlayDelay,
	}
}

// PlanForCopiedToast returns the plan when the clipboard toast was accepted;
// the caller already hid the overlay, so scheduled hiding is skipped.
func PlanForCopiedToast() Plan {
	return Plan{Outcome: OutcomeCopiedToast, SkipScheduleHide: true}
}

// PlanForClipboardCopied decides the clipboard fallback route after a
// successful copy. When toastAvailable is true the caller should hide the
// overlay, call ShowClipboardToast, and finish with PlanForToastAttempt; when
// false the returned plan is final.
func PlanForClipboardCopied(reason string, toastAvailable bool) (plan Plan, tryToast bool) {
	if toastAvailable {
		return Plan{}, true
	}
	return PlanForCopiedOverlayWarning(reason), false
}

// PlanForToastAttempt returns the final plan after attempting to show the
// clipboard toast.
func PlanForToastAttempt(ok bool, reason string) Plan {
	if ok {
		return PlanForCopiedToast()
	}
	return PlanForCopiedOverlayWarning(reason)
}

// PlanForCopyFailed returns the overlay error plan when clipboard copy failed.
func PlanForCopyFailed(reason string) Plan {
	detail := "无法写入剪贴板"
	if reason == InputFailPaste {
		detail = "请检查目标窗口权限"
	}
	return Plan{
		Outcome:       OutcomeCopyFailed,
		OverlayStatus: "输入失败",
		OverlayText:   detail,
		OverlayLevel:  OverlayError,
		OverlayDelay:  DefaultOverlayDelay,
	}
}

// DeliverDictationResult is the pure decision/effect orchestration entry point
// for completing a dictation session. All side effects go through ops, making
// every failure and fallback path unit-testable. Async adapters should use the
// PlanFor* / DecideInsertion helpers above to keep status strings, levels,
// delays, and fallback order identical.
func DeliverDictationResult(result string, finishErr error, target TargetID, ops Ops) Plan {
	if result == "" {
		return PlanForNoResult(finishErr)
	}

	// 任何非空最终结果都先更新“上次结果”，复制/输入失败后仍可从托盘手动复制。
	if ops.SetLastResult != nil {
		ops.SetLastResult(result)
	}

	fg := TargetID(0)
	if ops.Foreground != nil {
		fg = ops.Foreground()
	}

	reason := ""
	inserted := false
	if send, skipReason := DecideInsertion(target, fg); send {
		if ops.Send != nil {
			res, r := ops.Send(result, target)
			switch res {
			case InputInserted:
				inserted = true
			case InputNotInserted:
				reason = r
			default:
				// Fail-safe: unknown/zero/invalid result must never count as
				// inserted; force clipboard fallback with paste-failure detail.
				reason = InputFailPaste
			}
		} else {
			reason = InputFailPaste
		}
	} else {
		reason = skipReason
	}

	if inserted {
		return PlanForInserted(result)
	}

	copyErr := errors.New("clipboard helper unavailable")
	if ops.CopyClipboard != nil {
		copyErr = ops.CopyClipboard(result)
	}
	if copyErr == nil {
		toastAvailable := ops.ToastAvailable != nil && ops.ToastAvailable()
		plan, tryToast := PlanForClipboardCopied(reason, toastAvailable)
		if tryToast {
			// 先隐藏听写悬浮窗（含完成按钮），再显示 Toast，避免重复提示与窗口叠加。
			if ops.HideOverlay != nil {
				ops.HideOverlay()
			}
			ok := ops.ShowClipboardToast != nil && ops.ShowClipboardToast(reason, fg)
			return PlanForToastAttempt(ok, reason)
		}
		return plan
	}

	return PlanForCopyFailed(reason)
}
