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
// Android stores an input-connection/window token. Zero means no target.
type TargetID uintptr

type InputResult int

const (
	InputInserted InputResult = iota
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

// DeliverDictationResult is the pure decision/effect orchestration entry point
// for completing a dictation session. All side effects go through ops, making
// every failure and fallback path unit-testable.
func DeliverDictationResult(result string, finishErr error, target TargetID, ops Ops) Plan {
	const defaultOverlayDelay = 1600 * time.Millisecond
	if result == "" {
		if finishErr != nil {
			return Plan{
				Outcome:       OutcomeError,
				OverlayStatus: "识别失败",
				OverlayText:   "请检查网络后重试",
				OverlayLevel:  OverlayError,
				OverlayDelay:  defaultOverlayDelay,
			}
		}
		return Plan{
			Outcome:       OutcomeNoSpeech,
			OverlayStatus: "未识别到语音",
			OverlayText:   "请靠近麦克风重试",
			OverlayLevel:  OverlayWarning,
			OverlayDelay:  defaultOverlayDelay,
		}
	}

	// 任何非空最终结果都先更新“上次结果”，复制/输入失败后仍可从托盘手动复制。
	if ops.SetLastResult != nil {
		ops.SetLastResult(result)
	}

	fg := TargetID(0)
	if ops.Foreground != nil {
		fg = ops.Foreground()
	}

	inserted := false
	reason := ""
	if target != 0 && fg == target {
		if ops.Send != nil {
			res, r := ops.Send(result, target)
			if res == InputInserted {
				inserted = true
			} else {
				reason = r
			}
		} else {
			reason = InputFailPaste
		}
	} else if target != 0 {
		reason = InputFailWindowChanged
	}

	if inserted {
		return Plan{
			Outcome:       OutcomeInserted,
			OverlayStatus: "已输入",
			OverlayText:   result,
			OverlayLevel:  OverlaySuccess,
			OverlayDelay:  800 * time.Millisecond,
		}
	}

	copyErr := errors.New("clipboard helper unavailable")
	if ops.CopyClipboard != nil {
		copyErr = ops.CopyClipboard(result)
	}
	if copyErr == nil {
		if ops.ToastAvailable != nil && ops.ToastAvailable() {
			// 先隐藏听写悬浮窗（含完成按钮），再显示 Toast，避免重复提示与窗口叠加。
			if ops.HideOverlay != nil {
				ops.HideOverlay()
			}
			if ops.ShowClipboardToast != nil && ops.ShowClipboardToast(reason, fg) {
				return Plan{Outcome: OutcomeCopiedToast, SkipScheduleHide: true}
			}
			// Toast 入队失败：回退到悬浮窗警告（UpdateOverlay 会重新显示悬浮窗）。
		}
		status := "已复制到剪贴板"
		switch reason {
		case InputFailWindowChanged:
			status = "窗口已切换"
		case InputFailPaste:
			status = "无法粘贴"
		}
		return Plan{
			Outcome:       OutcomeCopiedOverlayWarning,
			OverlayStatus: status,
			OverlayText:   "结果已复制到剪贴板",
			OverlayLevel:  OverlayWarning,
			OverlayDelay:  defaultOverlayDelay,
		}
	}

	detail := "无法写入剪贴板"
	if reason == InputFailPaste {
		detail = "请检查目标窗口权限"
	}
	return Plan{
		Outcome:       OutcomeCopyFailed,
		OverlayStatus: "输入失败",
		OverlayText:   detail,
		OverlayLevel:  OverlayError,
		OverlayDelay:  defaultOverlayDelay,
	}
}
