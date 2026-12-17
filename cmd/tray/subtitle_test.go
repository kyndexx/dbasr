//go:build windows

package main

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"online_asr_go/asr"
	"online_asr_go/internal/core/config"
	"online_asr_go/internal/core/subtitle"
	"online_asr_go/internal/platform/windows/mic"
	"online_asr_go/internal/platform/windows/opus"
	"online_asr_go/internal/platform/windows/tray"
)

func TestResetSilenceForSourceSwitchClearsSoftHold(t *testing.T) {
	eng := &Engine{app: tray.NewApp()}
	run := newSubtitleRun(eng)
	t.Cleanup(func() {
		run.cancel()
		run.captureCancel()
		run.stopCancel()
	})
	now := time.Now()
	run.mu.Lock()
	run.silence.Update(0.01, now)
	run.silence.Update(0.01, now.Add(300*time.Millisecond))
	softBefore := run.silence.SoftHeldNow()
	heldBefore := run.silence.HeldNow()
	run.mu.Unlock()
	if !softBefore || heldBefore {
		t.Fatalf("before switch soft=%v held=%v, want soft only", softBefore, heldBefore)
	}
	run.resetSilenceForSourceSwitch()
	run.mu.Lock()
	softAfter := run.silence.SoftHeldNow()
	heldAfter := run.silence.HeldNow()
	inSilence := run.silence.InSilence()
	run.mu.Unlock()
	if softAfter || heldAfter || inSilence {
		t.Fatalf("after source switch soft=%v held=%v inSilence=%v, want all false", softAfter, heldAfter, inSilence)
	}
}

func TestProvisionalSinceTransitions(t *testing.T) {
	eng := &Engine{app: tray.NewApp()}
	run := newSubtitleRun(eng)
	t.Cleanup(func() {
		run.cancel()
		run.captureCancel()
		run.stopCancel()
	})
	cs := &subtitleConnState{}
	since := func() time.Time {
		run.mu.Lock()
		defer run.mu.Unlock()
		return run.provisionalSince
	}
	if !since().IsZero() {
		t.Fatal("initial provisionalSince should be zero")
	}

	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Hello", IsFinal: false, Optimized: false})
	first := since()
	if first.IsZero() {
		t.Fatal("empty -> nonempty provisional should start timer")
	}

	// 非空持续更新不重置起点；相同内容提前返回也不重置。
	old := time.Unix(100, 0)
	run.mu.Lock()
	run.provisionalSince = old
	run.mu.Unlock()
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Hello world", IsFinal: false, Optimized: false})
	if got := since(); !got.Equal(old) {
		t.Fatalf("nonempty -> nonempty reset provisionalSince: got %v want %v", got, old)
	}
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Hello world", IsFinal: false, Optimized: false})
	if got := since(); !got.Equal(old) {
		t.Fatalf("unchanged streaming reset provisionalSince: got %v want %v", got, old)
	}

	// 优化结果带 StreamingTail：重新设置计时起点。
	run.mu.Lock()
	run.provisionalSince = time.Unix(1, 0)
	run.mu.Unlock()
	run.handleResult(cs, asr.ASRResult{
		Type:          asr.RespInterimResult,
		Text:          "Hello world.",
		Optimized:     true,
		StreamingTail: "Tail",
	})
	if got := run.currentProvisional(); got != "Tail" {
		t.Fatalf("provisional from StreamingTail = %q, want Tail", got)
	}
	if got := since(); got.IsZero() || !got.After(time.Unix(1, 0)) {
		t.Fatalf("optimized with tail should set provisionalSince, got %v", got)
	}

	// 优化结果无 StreamingTail：清零。
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Hello world.", Optimized: true})
	if got := since(); !got.IsZero() {
		t.Fatalf("optimized without tail should clear provisionalSince, got %v", got)
	}

	// 流式尾部变空（回退到稳定前缀）：清零。
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Hello world. Next", IsFinal: false, Optimized: false})
	if since().IsZero() {
		t.Fatal("streaming tail should set provisionalSince")
	}
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Hello", IsFinal: false, Optimized: false})
	if got := run.currentProvisional(); got != "" {
		t.Fatalf("provisional after short prefix = %q, want empty", got)
	}
	if got := since(); !got.IsZero() {
		t.Fatalf("provisional becoming empty should clear provisionalSince, got %v", got)
	}

	// commitSegment 清零。
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Hello world. Again", IsFinal: false, Optimized: false})
	if since().IsZero() {
		t.Fatal("streaming tail should set provisionalSince before commit")
	}
	run.commitSegment("Hello world. Final.")
	if got := since(); !got.IsZero() {
		t.Fatalf("commitSegment should clear provisionalSince, got %v", got)
	}

	// clearProvisional（重连）清零。
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Hello world. Final. Tail", IsFinal: false, Optimized: false})
	if since().IsZero() {
		t.Fatal("streaming tail should set provisionalSince before clear")
	}
	run.clearProvisional()
	if got := since(); !got.IsZero() {
		t.Fatalf("clearProvisional should clear provisionalSince, got %v", got)
	}
}

func TestShouldStreamChunk(t *testing.T) {
	eng := &Engine{app: tray.NewApp()}
	run := newSubtitleRun(eng)
	t.Cleanup(func() {
		run.cancel()
		run.captureCancel()
		run.stopCancel()
	})
	base := time.Unix(1000, 0)

	// 无 provisional 永不触发，即使静音与时间都满足。
	run.mu.Lock()
	run.silence.Update(0.01, base)
	run.silence.Update(0.01, base.Add(300*time.Millisecond))
	run.mu.Unlock()
	if rotate, reason := run.shouldStreamChunk(base.Add(10 * time.Second)); rotate || reason != "" {
		t.Fatalf("no provisional rotate=%v reason=%q", rotate, reason)
	}

	// provisional 非空但未记录起点也不触发。
	run.mu.Lock()
	run.provisional = "hello"
	run.mu.Unlock()
	if rotate, reason := run.shouldStreamChunk(base.Add(10 * time.Second)); rotate || reason != "" {
		t.Fatalf("zero provisionalSince rotate=%v reason=%q", rotate, reason)
	}

	// 年龄达 soft(5s) + 250ms 短停顿 -> pause。
	run.mu.Lock()
	run.provisional = "hello"
	run.provisionalSince = base
	run.silence.Update(0.01, base)
	run.silence.Update(0.01, base.Add(300*time.Millisecond))
	run.mu.Unlock()
	if rotate, reason := run.shouldStreamChunk(base.Add(5 * time.Second)); !rotate || reason != "stream-chunk-pause" {
		t.Fatalf("soft age + pause rotate=%v reason=%q", rotate, reason)
	}

	// 退出静音后 soft 无停顿不切；达到 hard(8s) 强制切。
	run.mu.Lock()
	run.silence.Update(0.07, base.Add(5*time.Second))
	run.mu.Unlock()
	if rotate, reason := run.shouldStreamChunk(base.Add(5 * time.Second)); rotate || reason != "" {
		t.Fatalf("soft without pause rotate=%v reason=%q", rotate, reason)
	}
	if rotate, reason := run.shouldStreamChunk(base.Add(8 * time.Second)); !rotate || reason != "stream-chunk-hard" {
		t.Fatalf("hard age rotate=%v reason=%q", rotate, reason)
	}

	// pendingRunes = segmentRunes + provisionalRunes：5 + 175 = 180 触发 hard。
	run.mu.Lock()
	run.text.Segment = strings.Repeat("a", 175)
	run.provisional = "hello"
	run.provisionalSince = base
	run.silence = subtitle.SilenceTracker{}
	run.mu.Unlock()
	if rotate, reason := run.shouldStreamChunk(base.Add(time.Second)); !rotate || reason != "stream-chunk-hard" {
		t.Fatalf("pending hard runes rotate=%v reason=%q", rotate, reason)
	}

	// 5 + 79 = 84 >= 80(soft) + 停顿 -> pause。
	run.mu.Lock()
	run.text.Segment = strings.Repeat("a", 79)
	run.provisional = "hello"
	run.provisionalSince = base
	run.silence.Update(0.01, base)
	run.silence.Update(0.01, base.Add(300*time.Millisecond))
	run.mu.Unlock()
	if rotate, reason := run.shouldStreamChunk(base.Add(time.Second)); !rotate || reason != "stream-chunk-pause" {
		t.Fatalf("pending soft runes + pause rotate=%v reason=%q", rotate, reason)
	}
}

func TestShouldRotateSessionPriorityAndGates(t *testing.T) {
	base := time.Unix(2000, 0)
	newRun := func(t *testing.T) *subtitleRun {
		t.Helper()
		eng := &Engine{app: tray.NewApp()}
		run := newSubtitleRun(eng)
		t.Cleanup(func() {
			run.cancel()
			run.captureCancel()
			run.stopCancel()
		})
		return run
	}

	// 旧 hard-text 轮换优先级高于 stream-chunk-hard。
	run := newRun(t)
	run.mu.Lock()
	run.text.Segment = strings.Repeat("x", 300)
	run.provisional = "hello"
	run.provisionalSince = base.Add(-20 * time.Second)
	run.mu.Unlock()
	cs := &subtitleConnState{connectedSince: base}
	if rotate, reason := run.shouldRotateSession(base, cs); !rotate || reason != "hard-text" {
		t.Fatalf("hard-text priority rotate=%v reason=%q", rotate, reason)
	}

	// 旧 hard-duration 优先级高于 stream-chunk-hard。
	run2 := newRun(t)
	run2.mu.Lock()
	run2.provisional = "hello"
	run2.provisionalSince = base.Add(-20 * time.Second)
	run2.mu.Unlock()
	cs2 := &subtitleConnState{connectedSince: base.Add(-120 * time.Second)}
	if rotate, reason := run2.shouldRotateSession(base, cs2); !rotate || reason != "hard-duration" {
		t.Fatalf("hard-duration priority rotate=%v reason=%q", rotate, reason)
	}

	// 旧策略不触发时，只有流式中间态（稳定段为空、未 gotFinal）也能在 soft + 停顿触发切块。
	run3 := newRun(t)
	cs3 := &subtitleConnState{connectedSince: base}
	run3.handleResult(cs3, asr.ASRResult{Type: asr.RespInterimResult, Text: strings.Repeat("a", 80), IsFinal: false, Optimized: false})
	if cs3.gotFinal {
		t.Fatal("streaming-only provisional must not mark gotFinal")
	}
	if got := run3.currentSegment(); got != "" {
		t.Fatalf("streaming-only provisional changed segment: %q", got)
	}
	run3.mu.Lock()
	run3.provisionalSince = base.Add(-5 * time.Second)
	run3.silence.Update(0.01, base)
	run3.silence.Update(0.01, base.Add(300*time.Millisecond))
	run3.mu.Unlock()
	if rotate, reason := run3.shouldRotateSession(base, cs3); !rotate || reason != "stream-chunk-pause" {
		t.Fatalf("stream chunk rotate=%v reason=%q", rotate, reason)
	}
	// 走现有轮换收尾：FinishSession 终稿提交后 provisionalSince 清零、临时文本进入稳定缓冲。
	run3.commitSegment(run3.finishCommitText("Final optimized chunk."))
	if got := run3.currentSegment(); got != "" {
		t.Fatalf("segment after chunk commit = %q, want empty", got)
	}
	if got := run3.currentProvisional(); got != "" {
		t.Fatalf("provisional after chunk commit = %q, want empty", got)
	}
	run3.mu.Lock()
	committed := run3.text.Committed
	sinceAfter := run3.provisionalSince
	run3.mu.Unlock()
	if committed != "Final optimized chunk." || !sinceAfter.IsZero() {
		t.Fatalf("after chunk commit committed=%q since=%v", committed, sinceAfter)
	}

	// 回放期间禁止切块。
	replaying := *cs3
	replaying.replaying = true
	if rotate, reason := run3.shouldRotateSession(base, &replaying); rotate || reason != "" {
		t.Fatalf("replaying gate rotate=%v reason=%q", rotate, reason)
	}

	// 请求停止后禁止切块。
	stopRun := newRun(t)
	stopRun.mu.Lock()
	stopRun.provisional = "hello"
	stopRun.provisionalSince = base.Add(-5 * time.Second)
	stopRun.mu.Unlock()
	close(stopRun.stopCh)
	if rotate, reason := stopRun.shouldRotateSession(base, &subtitleConnState{connectedSince: base}); rotate || reason != "" {
		t.Fatalf("stop gate rotate=%v reason=%q", rotate, reason)
	}
}

func TestSubtitleHandleResultOnlyUsesOptimizedResults(t *testing.T) {
	eng := &Engine{app: tray.NewApp()}
	run := newSubtitleRun(eng)
	t.Cleanup(func() {
		run.cancel()
		run.captureCancel()
		run.stopCancel()
	})
	cs := &subtitleConnState{}

	// 普通流式中间态：连接仍算收到数据；稳定缓冲不更新，仅更新底部临时尾部。
	if run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Hello", IsFinal: false, Optimized: false}) {
		t.Fatal("plain interim result should not trigger reconnect")
	}
	if !cs.gotResult {
		t.Fatal("streaming interim should still mark gotResult for connection health")
	}
	if got := run.currentSegment(); got != "" {
		t.Fatalf("segment after plain interim = %q, want empty", got)
	}
	if got := run.currentProvisional(); got != "Hello" {
		t.Fatalf("provisional after plain interim = %q, want %q", got, "Hello")
	}
	if cs.gotFinal {
		t.Fatal("plain interim should not mark gotFinal")
	}

	// 服务端优化后的非流式结果：虽然 is_interim=true (Type=Interim)，但必须更新字幕。
	if run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Hello World.", IsFinal: false, Optimized: true}) {
		t.Fatal("optimized result should not trigger reconnect")
	}
	if got := run.currentSegment(); got != "Hello World." {
		t.Fatalf("segment after optimized result = %q, want %q", got, "Hello World.")
	}
	if got := run.currentProvisional(); got != "" {
		t.Fatalf("optimized result should clear provisional tail, got %q", got)
	}
	if !cs.gotFinal {
		t.Fatal("optimized result should mark gotFinal")
	}

	// 优化后紧接着到来的流式中间态不能覆盖稳定文本，只生成临时尾部。
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Hello World. Today is", IsFinal: false, Optimized: false})
	if got := run.currentSegment(); got != "Hello World." {
		t.Fatalf("segment overwritten by plain interim = %q, want %q", got, "Hello World.")
	}
	if got := run.currentProvisional(); got != "Today is" {
		t.Fatalf("provisional after cumulative interim = %q, want %q", got, "Today is")
	}

	// VAD 终稿更新字幕并清空临时尾部；终稿即使未显式标记 Optimized 也按优化结果接受。
	run.handleResult(cs, asr.ASRResult{Type: asr.RespFinalResult, Text: "Hello World. Today is a nice day.", IsFinal: true})
	if got := run.currentSegment(); got != "Hello World. Today is a nice day." {
		t.Fatalf("segment after final = %q", got)
	}
	if got := run.currentProvisional(); got != "" {
		t.Fatalf("final result should clear provisional tail, got %q", got)
	}
	if !cs.gotFinal {
		t.Fatal("final result should mark gotFinal")
	}

	// 空文本忽略。
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "", Optimized: true})
	if got := run.currentSegment(); got != "Hello World. Today is a nice day." {
		t.Fatalf("empty result changed segment: %q", got)
	}
}

type provisionalFakeTranslateClient struct {
	mu    sync.Mutex
	calls [][]string
}

func (c *provisionalFakeTranslateClient) TranslateToChinese(_ context.Context, texts []string) ([]string, error) {
	c.mu.Lock()
	c.calls = append(c.calls, append([]string(nil), texts...))
	c.mu.Unlock()
	out := make([]string, len(texts))
	for i, text := range texts {
		out[i] = "译:" + text
	}
	return out, nil
}

func (c *provisionalFakeTranslateClient) snapshot() [][]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([][]string, len(c.calls))
	for i := range c.calls {
		out[i] = append([]string(nil), c.calls[i]...)
	}
	return out
}

func subtitleRunDisplay(r *subtitleRun) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.displayTextLocked()
}

func waitSubtitleRunDisplay(t *testing.T, r *subtitleRun, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		got := subtitleRunDisplay(r)
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("run display = %q, want %q", got, want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestSubtitleRunProvisionalTailDisplayAndTranslationIsolation(t *testing.T) {
	eng := &Engine{app: tray.NewApp()}
	run := newSubtitleRun(eng)
	client := &provisionalFakeTranslateClient{}
	tr := subtitle.NewTranslation(run.stopCtx, client, nil, subtitle.TranslateOptions{
		Debounce:    15 * time.Millisecond,
		Timeout:     time.Second,
		RetryBase:   20 * time.Millisecond,
		RetryMax:    40 * time.Millisecond,
		MaxAttempts: 2,
	})
	run.mu.Lock()
	run.translator = tr
	run.mu.Unlock()
	t.Cleanup(func() {
		tr.Close()
		run.cancel()
		run.captureCancel()
		run.stopCancel()
	})
	cs := &subtitleConnState{}

	// Plain streaming interim only shows a provisional tail; translator is untouched.
	if run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Hello wor", IsFinal: false, Optimized: false}) {
		t.Fatal("streaming interim should not trigger reconnect")
	}
	if cs.gotFinal {
		t.Fatal("streaming interim should not mark gotFinal")
	}
	if got := run.currentSegment(); got != "" {
		t.Fatalf("segment after streaming interim = %q, want empty", got)
	}
	if got := run.currentProvisional(); got != "Hello wor" {
		t.Fatalf("provisional after streaming interim = %q, want %q", got, "Hello wor")
	}
	if got := subtitleRunDisplay(run); got != "Hello wor" {
		t.Fatalf("display after streaming interim = %q, want provisional only", got)
	}
	if calls := client.snapshot(); len(calls) != 0 {
		t.Fatalf("provisional tail must not be sent to translator: %v", calls)
	}

	// Optimized result replaces the stable segment and clears the provisional tail.
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Hello World.", IsFinal: false, Optimized: true})
	if got := run.currentSegment(); got != "Hello World." {
		t.Fatalf("segment after optimized = %q, want %q", got, "Hello World.")
	}
	if got := run.currentProvisional(); got != "" {
		t.Fatalf("provisional after optimized = %q, want empty", got)
	}
	if !cs.gotFinal {
		t.Fatal("optimized result should mark gotFinal")
	}
	waitSubtitleRunDisplay(t, run, "译:Hello World.")

	// Cumulative streaming interim below stable line becomes provisional tail only.
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Hello World. Today is", IsFinal: false, Optimized: false})
	if got := run.currentSegment(); got != "Hello World." {
		t.Fatalf("stable segment changed by streaming interim: %q", got)
	}
	if got := run.currentProvisional(); got != "Today is" {
		t.Fatalf("provisional = %q, want %q", got, "Today is")
	}
	if got := subtitleRunDisplay(run); got != "译:Hello World.\nToday is" {
		t.Fatalf("stable + provisional display = %q", got)
	}
	calls := client.snapshot()
	if len(calls) != 1 || !reflect.DeepEqual(calls[0], []string{"Hello World."}) {
		t.Fatalf("translator calls after provisional = %v, want only stable sentence", calls)
	}

	// Optimized frame with StreamingTail replaces provisional and translates new stable sentence only.
	run.handleResult(cs, asr.ASRResult{
		Type:          asr.RespInterimResult,
		Text:          "Hello World. Around the world.",
		Optimized:     true,
		StreamingTail: "These.",
	})
	if got := run.currentProvisional(); got != "These." {
		t.Fatalf("provisional from StreamingTail = %q, want %q", got, "These.")
	}
	waitSubtitleRunDisplay(t, run, "译:Hello World.\n译:Around the world.\nThese.")
	calls = client.snapshot()
	if len(calls) != 2 {
		t.Fatalf("translator calls = %v, want 2 stable-only requests", calls)
	}
	if !reflect.DeepEqual(calls[1], []string{"Around the world."}) {
		t.Fatalf("second translator request = %v, want only new stable sentence", calls[1])
	}
	for _, batch := range calls {
		for _, text := range batch {
			if text == "These." || text == "Today is" || text == "Hello wor" {
				t.Fatalf("provisional text leaked to translator: %v", calls)
			}
		}
	}
}

func TestSubtitleFinishCommitFallbackAndProvisionalClear(t *testing.T) {
	eng := &Engine{app: tray.NewApp()}
	run := newSubtitleRun(eng)
	t.Cleanup(func() {
		run.cancel()
		run.captureCancel()
		run.stopCancel()
	})
	cs := &subtitleConnState{}

	// Empty finish result falls back to provisional tail when stable segment is empty.
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Today is a", IsFinal: false, Optimized: false})
	if got := run.finishCommitText(""); got != "Today is a" {
		t.Fatalf("finish fallback text = %q, want provisional tail", got)
	}
	run.commitSegment(run.finishCommitText(""))
	if got := run.currentProvisional(); got != "" {
		t.Fatalf("commitSegment should clear provisional, got %q", got)
	}
	run.mu.Lock()
	full := run.text.Full()
	run.mu.Unlock()
	if full != "Today is a" {
		t.Fatalf("committed fallback text = %q, want %q", full, "Today is a")
	}

	// With an existing stable segment, empty finish merges the provisional tail.
	run.handleResult(cs, asr.ASRResult{Type: asr.RespFinalResult, Text: "Hello world.", IsFinal: true, Optimized: true})
	if got := run.currentProvisional(); got != "" {
		t.Fatalf("final result should clear provisional, got %q", got)
	}
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Hello world. Today is", IsFinal: false, Optimized: false})
	if got := run.currentProvisional(); got != "Today is" {
		t.Fatalf("provisional after cumulative interim = %q, want %q", got, "Today is")
	}
	wantMerged := subtitle.MergeSegmentText("Hello world.", "Today is")
	if got := run.finishCommitText(""); got != wantMerged {
		t.Fatalf("finish merge fallback = %q, want %q", got, wantMerged)
	}

	// Non-empty finish result still wins (provisional is not merged over real finish text).
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Next phrase", IsFinal: false, Optimized: false})
	if got := run.finishCommitText("Hello world. Final finish."); got != "Hello world. Final finish." {
		t.Fatalf("finish with real result = %q, want Hello world. Final finish.", got)
	}
	run.commitSegment("Hello world. Final finish.")
	if got := run.currentProvisional(); got != "" {
		t.Fatalf("commitSegment should clear provisional after real finish, got %q", got)
	}
}

func TestSubtitleClearProvisionalOnReconnect(t *testing.T) {
	eng := &Engine{app: tray.NewApp()}
	run := newSubtitleRun(eng)
	t.Cleanup(func() {
		run.cancel()
		run.captureCancel()
		run.stopCancel()
	})
	cs := &subtitleConnState{}
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: "Hello world. Today", IsFinal: false, Optimized: false})
	if got := run.currentProvisional(); got == "" {
		t.Fatal("expected provisional tail before reconnect")
	}
	run.clearProvisional()
	if got := run.currentProvisional(); got != "" {
		t.Fatalf("provisional after reconnect clear = %q, want empty", got)
	}
	if got := subtitleRunDisplay(run); got != "" {
		t.Fatalf("display after reconnect clear = %q, want empty", got)
	}
}

func TestStopSubtitleUIHidesAndPreservesFullText(t *testing.T) {
	full := strings.Repeat("字幕内容", 600) // 2400 runes，正文应截断到尾部 subtitleTailRunes
	var calls []string
	var gotLevel float64
	var gotFull string
	var gotStatus, gotText string
	var gotOverlayLevel tray.OverlayLevel
	var gotActive bool

	stopSubtitleUI(
		func(v float64) { calls = append(calls, "level"); gotLevel = v },
		func(s string) { calls = append(calls, "full"); gotFull = s },
		func(status, text string, level tray.OverlayLevel) {
			calls = append(calls, "overlay")
			gotStatus, gotText, gotOverlayLevel = status, text, level
		},
		func() { calls = append(calls, "hide") },
		func(active bool) { calls = append(calls, "active"); gotActive = active },
		full, subtitleStatusStopped, tray.OverlayPreparing,
	)

	wantOrder := []string{"level", "full", "overlay", "hide", "active"}
	if !reflect.DeepEqual(calls, wantOrder) {
		t.Fatalf("call order = %v, want %v", calls, wantOrder)
	}
	if gotLevel != 0 {
		t.Fatalf("audio level = %v, want 0", gotLevel)
	}
	if gotFull != full {
		t.Fatalf("full text was not preserved")
	}
	if gotStatus != subtitleStatusStopped || gotOverlayLevel != tray.OverlayPreparing {
		t.Fatalf("overlay status/level = %q/%v", gotStatus, gotOverlayLevel)
	}
	if gotText != subtitle.TailWindow(full, subtitleTailRunes) || len([]rune(gotText)) != subtitleTailRunes {
		t.Fatalf("overlay text tail mismatch: len=%d", len([]rune(gotText)))
	}
	if gotActive {
		t.Fatal("subtitle active should be false after stop")
	}
}

type captureCall struct {
	sampleRate    int
	channels      int
	frameDuration int
	deviceID      uint32
}

func swapSubtitleCaptureFns(
	t *testing.T,
	sysFn func(context.Context, int, int, int, func([]byte) error) error,
	devFn func(context.Context, int, int, int, uint32, func([]byte) error) error,
) {
	t.Helper()
	oldSys, oldDev := subtitleCaptureSystemFn, subtitleCaptureDeviceFn
	subtitleCaptureSystemFn = sysFn
	subtitleCaptureDeviceFn = devFn
	t.Cleanup(func() {
		subtitleCaptureSystemFn = oldSys
		subtitleCaptureDeviceFn = oldDev
	})
}

func swapSubtitleProcessFns(
	t *testing.T,
	processFn func(context.Context, uint32, int, int, int, func([]byte) error) error,
	resolveFn func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error),
	waitFn func(context.Context, uint32) error,
	supportedFn func() bool,
) {
	t.Helper()
	oldProcess := subtitleCaptureProcessFn
	oldResolve := subtitleResolveProcessFn
	oldWait := subtitleWaitProcessExitFn
	oldSupported := subtitleProcessSupportedFn
	subtitleCaptureProcessFn = processFn
	subtitleResolveProcessFn = resolveFn
	subtitleWaitProcessExitFn = waitFn
	subtitleProcessSupportedFn = supportedFn
	t.Cleanup(func() {
		subtitleCaptureProcessFn = oldProcess
		subtitleResolveProcessFn = oldResolve
		subtitleWaitProcessExitFn = oldWait
		subtitleProcessSupportedFn = oldSupported
	})
}

func testProcessAudioCfg() config.SubtitleAudioConfig {
	return config.SubtitleAudioConfig{
		Source:           config.AudioSourceProcess,
		DeviceID:         mic.DefaultDeviceID,
		ProcessPath:      `C:\Program Files\Google\Chrome\Application\chrome.exe`,
		ProcessPID:       45532,
		ProcessStartTime: 133000000000000000,
	}
}

func testProcessTarget() mic.AudioProcessInfo {
	return mic.AudioProcessInfo{
		RootPID:   45532,
		ExePath:   `C:\Program Files\Google\Chrome\Application\chrome.exe`,
		Name:      "chrome.exe",
		Active:    true,
		StartTime: 133000000000000000,
	}
}

func TestCaptureSubtitleSourceSelection(t *testing.T) {
	cb := func([]byte) error { return nil }

	t.Run("mic source passes saved device id", func(t *testing.T) {
		var sysCalls, devCalls int
		var devCall captureCall
		swapSubtitleCaptureFns(t, func(_ context.Context, sr, ch, fd int, _ func([]byte) error) error {
			sysCalls++
			return nil
		}, func(_ context.Context, sr, ch, fd int, id uint32, _ func([]byte) error) error {
			devCalls++
			devCall = captureCall{sr, ch, fd, id}
			return nil
		})
		cfg := config.SubtitleAudioConfig{Source: config.AudioSourceMic, DeviceID: 42}
		if err := captureSubtitleSource(context.Background(), cfg, cb); err != nil {
			t.Fatalf("captureSubtitleSource: %v", err)
		}
		if sysCalls != 0 || devCalls != 1 {
			t.Fatalf("calls sys=%d dev=%d, want sys=0 dev=1", sysCalls, devCalls)
		}
		if devCall != (captureCall{sampleRate, channels, frameDuration, 42}) {
			t.Fatalf("device call args = %+v", devCall)
		}
	})

	t.Run("default system source", func(t *testing.T) {
		var sysCalls, devCalls int
		var sysCall captureCall
		swapSubtitleCaptureFns(t, func(_ context.Context, sr, ch, fd int, _ func([]byte) error) error {
			sysCalls++
			sysCall = captureCall{sr, ch, fd, 0}
			return nil
		}, func(context.Context, int, int, int, uint32, func([]byte) error) error {
			devCalls++
			return nil
		})
		for _, src := range []string{config.AudioSourceSystem, ""} {
			cfg := config.SubtitleAudioConfig{Source: src, DeviceID: 99}
			if err := captureSubtitleSource(context.Background(), cfg, cb); err != nil {
				t.Fatalf("captureSubtitleSource(%q): %v", src, err)
			}
		}
		if sysCalls != 2 || devCalls != 0 {
			t.Fatalf("calls sys=%d dev=%d, want sys=2 dev=0", sysCalls, devCalls)
		}
		if sysCall != (captureCall{sampleRate, channels, frameDuration, 0}) {
			t.Fatalf("system call args = %+v", sysCall)
		}
	})

	t.Run("system failure falls back to default mic", func(t *testing.T) {
		var devCalls int
		var devID uint32
		var notifiedText string
		var notifyCount, switchCount int
		swapSubtitleCaptureFns(t, func(_ context.Context, sr, ch, fd int, _ func([]byte) error) error {
			return errors.New("no playback device")
		}, func(_ context.Context, sr, ch, fd int, id uint32, _ func([]byte) error) error {
			devCalls++
			devID = id
			return nil
		})
		ctx := context.WithValue(context.Background(), subtitleFallbackNotifyKey{}, func(text string) {
			notifiedText = text
			notifyCount++
		})
		ctx = context.WithValue(ctx, subtitleSourceSwitchKey{}, func() { switchCount++ })
		cfg := config.SubtitleAudioConfig{Source: config.AudioSourceSystem}
		if err := captureSubtitleSource(ctx, cfg, cb); err != nil {
			t.Fatalf("captureSubtitleSource fallback: %v", err)
		}
		if devCalls != 1 || devID != mic.DefaultDeviceID {
			t.Fatalf("fallback mic calls=%d id=%d, want 1/%d", devCalls, devID, mic.DefaultDeviceID)
		}
		if notifyCount != 1 || notifiedText != subtitleStatusSystemFallback {
			t.Fatalf("fallback notify count=%d text=%q", notifyCount, notifiedText)
		}
		if switchCount != 1 {
			t.Fatalf("source switch count=%d, want 1", switchCount)
		}
	})

	t.Run("system failure returns mic error", func(t *testing.T) {
		micErr := errors.New("mic unavailable")
		swapSubtitleCaptureFns(t, func(context.Context, int, int, int, func([]byte) error) error {
			return errors.New("system init failed")
		}, func(context.Context, int, int, int, uint32, func([]byte) error) error {
			return micErr
		})
		cfg := config.SubtitleAudioConfig{Source: config.AudioSourceSystem}
		if err := captureSubtitleSource(context.Background(), cfg, cb); !errors.Is(err, micErr) {
			t.Fatalf("err = %v, want %v", err, micErr)
		}
	})

	t.Run("canceled context does not fallback", func(t *testing.T) {
		var devCalls, notified int
		cancelErr := errors.New("system capture canceled")
		swapSubtitleCaptureFns(t, func(context.Context, int, int, int, func([]byte) error) error {
			return cancelErr
		}, func(context.Context, int, int, int, uint32, func([]byte) error) error {
			devCalls++
			return nil
		})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		ctx = context.WithValue(ctx, subtitleFallbackNotifyKey{}, func(string) { notified++ })
		cfg := config.SubtitleAudioConfig{Source: config.AudioSourceSystem}
		if err := captureSubtitleSource(ctx, cfg, cb); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if devCalls != 0 || notified != 0 {
			t.Fatalf("fallback on canceled ctx: dev=%d notified=%d", devCalls, notified)
		}
	})

	t.Run("context cancellation error does not fallback", func(t *testing.T) {
		for _, sysErr := range []error{context.Canceled, context.DeadlineExceeded} {
			var devCalls int
			swapSubtitleCaptureFns(t, func(context.Context, int, int, int, func([]byte) error) error {
				return sysErr
			}, func(context.Context, int, int, int, uint32, func([]byte) error) error {
				devCalls++
				return nil
			})
			cfg := config.SubtitleAudioConfig{Source: config.AudioSourceSystem}
			if err := captureSubtitleSource(context.Background(), cfg, cb); !errors.Is(err, sysErr) {
				t.Fatalf("err = %v, want %v", err, sysErr)
			}
			if devCalls != 0 {
				t.Fatalf("fallback on %v: dev calls=%d", sysErr, devCalls)
			}
		}
	})
}

func TestCaptureSubtitleProcessSource(t *testing.T) {
	cb := func([]byte) error { return nil }

	t.Run("process resolves and captures root pid", func(t *testing.T) {
		var sysCalls, devCalls int
		var gotPID uint32
		var gotWaitPID uint32
		var resolvedPath string
		swapSubtitleCaptureFns(t, func(_ context.Context, _, _, _ int, _ func([]byte) error) error {
			sysCalls++
			return nil
		}, func(context.Context, int, int, int, uint32, func([]byte) error) error {
			devCalls++
			return nil
		})
		swapSubtitleProcessFns(t, func(ctx context.Context, pid uint32, sr, ch, fd int, _ func([]byte) error) error {
			if sr != sampleRate || ch != channels || fd != frameDuration {
				t.Errorf("process capture args = %d/%d/%d", sr, ch, fd)
			}
			gotPID = pid
			return nil
		}, func(path string, hintPID uint32, hintStart uint64) (mic.AudioProcessInfo, bool, error) {
			resolvedPath = path
			if hintPID != 45532 || hintStart != 133000000000000000 {
				t.Errorf("resolve hints = %d/%d", hintPID, hintStart)
			}
			return testProcessTarget(), true, nil
		}, func(ctx context.Context, pid uint32) error {
			gotWaitPID = pid
			<-ctx.Done()
			return ctx.Err()
		}, func() bool { return true })
		cfg := testProcessAudioCfg()
		if err := captureSubtitleSource(context.Background(), cfg, cb); err != nil {
			t.Fatalf("captureSubtitleSource: %v", err)
		}
		if gotPID != 45532 || gotWaitPID != 45532 || resolvedPath != cfg.ProcessPath {
			t.Fatalf("process pid=%d waitPID=%d path=%q", gotPID, gotWaitPID, resolvedPath)
		}
		if sysCalls != 0 || devCalls != 0 {
			t.Fatalf("unexpected fallback sys=%d dev=%d", sysCalls, devCalls)
		}
	})

	t.Run("unsupported falls back to system with notice", func(t *testing.T) {
		var sysCalls, resolveCalls int
		var notice string
		var switchCalls int
		swapSubtitleCaptureFns(t, func(context.Context, int, int, int, func([]byte) error) error {
			sysCalls++
			return nil
		}, func(context.Context, int, int, int, uint32, func([]byte) error) error {
			t.Fatal("mic should not be called when system succeeds")
			return nil
		})
		swapSubtitleProcessFns(t, func(context.Context, uint32, int, int, int, func([]byte) error) error {
			t.Fatal("process capture should not start when unsupported")
			return nil
		}, func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error) {
			resolveCalls++
			return testProcessTarget(), true, nil
		}, func(ctx context.Context, _ uint32) error {
			<-ctx.Done()
			return ctx.Err()
		}, func() bool { return false })
		ctx := context.WithValue(context.Background(), subtitleFallbackNotifyKey{}, func(text string) { notice = text })
		ctx = context.WithValue(ctx, subtitleSourceSwitchKey{}, func() { switchCalls++ })
		if err := captureSubtitleSource(ctx, testProcessAudioCfg(), cb); err != nil {
			t.Fatalf("captureSubtitleSource: %v", err)
		}
		if sysCalls != 1 || resolveCalls != 0 || notice != subtitleStatusProcessUnsupported || switchCalls != 1 {
			t.Fatalf("sys=%d resolve=%d notice=%q switch=%d", sysCalls, resolveCalls, notice, switchCalls)
		}
	})

	t.Run("not found falls back to system with notice", func(t *testing.T) {
		var sysCalls int
		var notice string
		var resolveErr error
		swapSubtitleCaptureFns(t, func(context.Context, int, int, int, func([]byte) error) error {
			sysCalls++
			return nil
		}, func(context.Context, int, int, int, uint32, func([]byte) error) error {
			t.Fatal("mic should not be called when system succeeds")
			return nil
		})
		swapSubtitleProcessFns(t, func(context.Context, uint32, int, int, int, func([]byte) error) error {
			t.Fatal("process capture should not start when target missing")
			return nil
		}, func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error) {
			resolveErr = errors.New("access denied")
			return mic.AudioProcessInfo{}, false, resolveErr
		}, func(ctx context.Context, _ uint32) error {
			<-ctx.Done()
			return ctx.Err()
		}, func() bool { return true })
		ctx := context.WithValue(context.Background(), subtitleFallbackNotifyKey{}, func(text string) { notice = text })
		if err := captureSubtitleSource(ctx, testProcessAudioCfg(), cb); err != nil {
			t.Fatalf("captureSubtitleSource: %v", err)
		}
		if sysCalls != 1 || notice != subtitleStatusProcessNotFound || resolveErr == nil {
			t.Fatalf("sys=%d notice=%q resolveErr=%v", sysCalls, notice, resolveErr)
		}
	})

	t.Run("activation failure falls back to system with notice", func(t *testing.T) {
		var sysCalls, processCalls, switchCalls int
		var notice string
		swapSubtitleCaptureFns(t, func(context.Context, int, int, int, func([]byte) error) error {
			sysCalls++
			return nil
		}, func(context.Context, int, int, int, uint32, func([]byte) error) error {
			t.Fatal("mic should not be called when system succeeds")
			return nil
		})
		swapSubtitleProcessFns(t, func(ctx context.Context, _ uint32, _, _, _ int, _ func([]byte) error) error {
			processCalls++
			return errors.New("activation failed")
		}, func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error) {
			return testProcessTarget(), true, nil
		}, func(ctx context.Context, _ uint32) error {
			<-ctx.Done()
			return ctx.Err()
		}, func() bool { return true })
		ctx := context.WithValue(context.Background(), subtitleFallbackNotifyKey{}, func(text string) { notice = text })
		ctx = context.WithValue(ctx, subtitleSourceSwitchKey{}, func() { switchCalls++ })
		if err := captureSubtitleSource(ctx, testProcessAudioCfg(), cb); err != nil {
			t.Fatalf("captureSubtitleSource: %v", err)
		}
		if sysCalls != 1 || processCalls != 1 || notice != subtitleStatusProcessFailure || switchCalls != 1 {
			t.Fatalf("sys=%d process=%d notice=%q switch=%d", sysCalls, processCalls, notice, switchCalls)
		}
	})

	t.Run("process exit switches to system and exits watcher", func(t *testing.T) {
		var sysCalls, switchCalls int
		var notice string
		watcherDone := make(chan struct{})
		swapSubtitleCaptureFns(t, func(context.Context, int, int, int, func([]byte) error) error {
			sysCalls++
			return nil
		}, func(context.Context, int, int, int, uint32, func([]byte) error) error {
			t.Fatal("mic should not be called when system succeeds")
			return nil
		})
		swapSubtitleProcessFns(t, func(ctx context.Context, _ uint32, _, _, _ int, _ func([]byte) error) error {
			<-ctx.Done()
			return ctx.Err()
		}, func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error) {
			return testProcessTarget(), true, nil
		}, func(ctx context.Context, _ uint32) error {
			defer close(watcherDone)
			return mic.ErrTargetProcessExited
		}, func() bool { return true })
		ctx := context.WithValue(context.Background(), subtitleFallbackNotifyKey{}, func(text string) { notice = text })
		ctx = context.WithValue(ctx, subtitleSourceSwitchKey{}, func() { switchCalls++ })
		if err := captureSubtitleSource(ctx, testProcessAudioCfg(), cb); err != nil {
			t.Fatalf("captureSubtitleSource: %v", err)
		}
		select {
		case <-watcherDone:
		default:
			t.Fatal("wait watcher did not exit before fallback completed")
		}
		if sysCalls != 1 || notice != subtitleStatusProcessExited || switchCalls != 1 {
			t.Fatalf("sys=%d notice=%q switch=%d", sysCalls, notice, switchCalls)
		}
	})

	t.Run("process and system failure falls back to mic", func(t *testing.T) {
		var devCalls int
		var notices []string
		swapSubtitleCaptureFns(t, func(context.Context, int, int, int, func([]byte) error) error {
			return errors.New("system failed")
		}, func(_ context.Context, _, _, _ int, id uint32, _ func([]byte) error) error {
			devCalls++
			if id != mic.DefaultDeviceID {
				t.Errorf("fallback mic id=%d, want default", id)
			}
			return nil
		})
		swapSubtitleProcessFns(t, func(context.Context, uint32, int, int, int, func([]byte) error) error {
			return errors.New("activation failed")
		}, func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error) {
			return testProcessTarget(), true, nil
		}, func(ctx context.Context, _ uint32) error {
			<-ctx.Done()
			return ctx.Err()
		}, func() bool { return true })
		ctx := context.WithValue(context.Background(), subtitleFallbackNotifyKey{}, func(text string) {
			notices = append(notices, text)
		})
		if err := captureSubtitleSource(ctx, testProcessAudioCfg(), cb); err != nil {
			t.Fatalf("captureSubtitleSource: %v", err)
		}
		if devCalls != 1 || len(notices) != 2 || notices[0] != subtitleStatusProcessFailure || notices[1] != subtitleStatusSystemFallback {
			t.Fatalf("dev=%d notices=%v", devCalls, notices)
		}
	})

	t.Run("context cancel during process capture does not fallback", func(t *testing.T) {
		var sysCalls, devCalls, notices int
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		swapSubtitleCaptureFns(t, func(context.Context, int, int, int, func([]byte) error) error {
			sysCalls++
			return nil
		}, func(context.Context, int, int, int, uint32, func([]byte) error) error {
			devCalls++
			return nil
		})
		swapSubtitleProcessFns(t, func(pctx context.Context, _ uint32, _, _, _ int, _ func([]byte) error) error {
			cancel()
			return context.Canceled
		}, func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error) {
			return testProcessTarget(), true, nil
		}, func(pctx context.Context, _ uint32) error {
			<-pctx.Done()
			return pctx.Err()
		}, func() bool { return true })
		ctx = context.WithValue(ctx, subtitleFallbackNotifyKey{}, func(string) { notices++ })
		if err := captureSubtitleSource(ctx, testProcessAudioCfg(), cb); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if sysCalls != 0 || devCalls != 0 || notices != 0 {
			t.Fatalf("fallback on canceled process: sys=%d dev=%d notices=%d", sysCalls, devCalls, notices)
		}
	})
}

func waitRunStatus(t *testing.T, run *subtitleRun, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		run.mu.Lock()
		got := run.status
		run.mu.Unlock()
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("run status = %q, want %q", got, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestSubtitleNoticeStatusModel(t *testing.T) {
	oldDur := subtitleFallbackNoticeDuration
	subtitleFallbackNoticeDuration = 70 * time.Millisecond
	t.Cleanup(func() { subtitleFallbackNoticeDuration = oldDur })

	newRun := func() *subtitleRun {
		eng := &Engine{app: tray.NewApp()}
		run := newSubtitleRun(eng)
		t.Cleanup(func() {
			run.cancel()
			run.captureCancel()
			run.stopCancel()
		})
		return run
	}

	t.Run("warning survives base status updates", func(t *testing.T) {
		run := newRun()
		run.notifyAudioFallback("警告A")
		run.mu.Lock()
		if run.status != "警告A" || run.level != tray.OverlayWarning {
			run.mu.Unlock()
			t.Fatalf("notice status/level = %q/%v", run.status, run.level)
		}
		run.mu.Unlock()

		// 模拟重连与新会话/优化结果更新 base，警告不应被提前覆盖。
		run.setStatusIfNotStopping(subtitleStatusReconnecting, tray.OverlayRecording)
		run.mu.Lock()
		if run.status != "警告A" || run.baseStatus != subtitleStatusReconnecting {
			run.mu.Unlock()
			t.Fatalf("status/base after reconnect = %q/%q", run.status, run.baseStatus)
		}
		run.mu.Unlock()
		run.setStatusIfNotStopping(subtitleStatusListening, tray.OverlayRecording)
		run.mu.Lock()
		if run.status != "警告A" || run.baseStatus != subtitleStatusListening {
			run.mu.Unlock()
			t.Fatalf("status/base after listening = %q/%q", run.status, run.baseStatus)
		}
		run.mu.Unlock()

		waitRunStatus(t, run, subtitleStatusListening, time.Second)
		run.mu.Lock()
		level := run.level
		run.mu.Unlock()
		if level != tray.OverlayRecording {
			t.Fatalf("restored level = %v, want recording", level)
		}
	})

	t.Run("sequence guard prevents stale restore", func(t *testing.T) {
		old := subtitleFallbackNoticeDuration
		subtitleFallbackNoticeDuration = 220 * time.Millisecond
		defer func() { subtitleFallbackNoticeDuration = old }()
		run := newRun()
		run.notifyAudioFallback("警告一")
		time.Sleep(80 * time.Millisecond)
		run.notifyAudioFallback("警告二")
		// 第一条通知已到期，但第二条尚未到期，不能被第一条计时器清除。
		time.Sleep(160 * time.Millisecond)
		run.mu.Lock()
		got := run.status
		seq := run.noticeSeq
		run.mu.Unlock()
		if got != "警告二" || seq != 2 {
			t.Fatalf("status/seq after first expiry = %q/%d, want 警告二/2", got, seq)
		}
		waitRunStatus(t, run, subtitleStatusListening, time.Second)
	})

	t.Run("stop overrides notice", func(t *testing.T) {
		run := newRun()
		run.notifyAudioFallback("警告")
		run.requestStop(subtitleStatusStopped, tray.OverlayPreparing)
		run.mu.Lock()
		if run.status != subtitleStatusStopped || !run.stopping {
			run.mu.Unlock()
			t.Fatalf("after stop status/stopping = %q/%v", run.status, run.stopping)
		}
		run.mu.Unlock()
		time.Sleep(120 * time.Millisecond)
		run.mu.Lock()
		got := run.status
		run.mu.Unlock()
		if got != subtitleStatusStopped {
			t.Fatalf("status after notice expiry = %q, want stopped", got)
		}
	})
}

func stripSubtitleWrapWhitespace(s string) string {
	var b strings.Builder
	for _, r := range s {
		if !unicode.IsSpace(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func assertSubtitleWrapLines(t *testing.T, wrapped string, maxRunes int) []string {
	t.Helper()
	if !utf8.ValidString(wrapped) {
		t.Fatalf("wrapped text is not valid UTF-8: %q", wrapped)
	}
	lines := strings.Split(wrapped, "\n")
	for i, line := range lines {
		if got := utf8.RuneCountInString(line); got > maxRunes {
			t.Fatalf("line %d has %d runes, want <= %d: %q", i, got, maxRunes, line)
		}
	}
	return lines
}

func TestSubtitleRunDisplaySoftWrapsStableAndProvisional(t *testing.T) {
	eng := &Engine{app: tray.NewApp()}
	run := newSubtitleRun(eng)
	t.Cleanup(func() {
		run.cancel()
		run.captureCancel()
		run.stopCancel()
	})
	cs := &subtitleConnState{}

	stable := strings.TrimSpace(strings.Repeat("this is a long stable sentence without sentence end punctuation ", 2)) + "."
	if utf8.RuneCountInString(stable) <= subtitle.DisplayWrapLatinRunes {
		t.Fatalf("test setup: stable too short (%d)", utf8.RuneCountInString(stable))
	}
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: stable, Optimized: true})
	run.mu.Lock()
	stableSrc := run.text.Full()
	run.mu.Unlock()
	if stableSrc != stable {
		t.Fatalf("stable source changed by display wrap: %q", stableSrc)
	}
	display := subtitleRunDisplay(run)
	lines := assertSubtitleWrapLines(t, display, subtitle.DisplayWrapLatinRunes)
	if len(lines) < 2 {
		t.Fatalf("long stable sentence not wrapped: %q", display)
	}
	if stripSubtitleWrapWhitespace(display) != stripSubtitleWrapWhitespace(stable) {
		t.Fatalf("stable display lost characters")
	}

	tail := strings.TrimSpace(strings.Repeat("and this keeps going with more spoken words ", 4))
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: stable + " " + tail, IsFinal: false, Optimized: false})
	if got := run.currentProvisional(); got != tail {
		t.Fatalf("provisional = %q, want tail", got)
	}
	display = subtitleRunDisplay(run)
	assertSubtitleWrapLines(t, display, subtitle.DisplayWrapLatinRunes)
	if stripSubtitleWrapWhitespace(display) != stripSubtitleWrapWhitespace(stable)+stripSubtitleWrapWhitespace(tail) {
		t.Fatalf("stable+provisional display lost characters: %q", display)
	}
	run.mu.Lock()
	fullSrc := run.text.Full()
	run.mu.Unlock()
	if fullSrc != stable {
		t.Fatalf("display wrap leaked into source buffer: %q", fullSrc)
	}

	// 中文长稳定句 + 长 provisional 按 36 字折行。
	eng2 := &Engine{app: tray.NewApp()}
	run2 := newSubtitleRun(eng2)
	t.Cleanup(func() {
		run2.cancel()
		run2.captureCancel()
		run2.stopCancel()
	})
	cs2 := &subtitleConnState{}
	zhStable := strings.Repeat("今天天气很好", 8) + "。"
	run2.handleResult(cs2, asr.ASRResult{Type: asr.RespInterimResult, Text: zhStable, Optimized: true})
	zhDisplay := subtitleRunDisplay(run2)
	assertSubtitleWrapLines(t, zhDisplay, subtitle.DisplayWrapCJKRunes)
	if stripSubtitleWrapWhitespace(zhDisplay) != stripSubtitleWrapWhitespace(zhStable) {
		t.Fatalf("Chinese stable display lost characters")
	}
	zhTail := strings.Repeat("我们继续说话", 8)
	run2.handleResult(cs2, asr.ASRResult{Type: asr.RespInterimResult, Text: zhStable + zhTail, IsFinal: false, Optimized: false})
	if got := run2.currentProvisional(); got != zhTail {
		t.Fatalf("Chinese provisional = %q, want tail", got)
	}
	zhDisplay = subtitleRunDisplay(run2)
	assertSubtitleWrapLines(t, zhDisplay, subtitle.DisplayWrapCJKRunes)
	if stripSubtitleWrapWhitespace(zhDisplay) != stripSubtitleWrapWhitespace(zhStable)+stripSubtitleWrapWhitespace(zhTail) {
		t.Fatalf("Chinese stable+provisional display lost characters")
	}
}

func TestSubtitleTranslatorInputsStayUnwrappedWithSoftWrap(t *testing.T) {
	eng := &Engine{app: tray.NewApp()}
	run := newSubtitleRun(eng)
	client := &provisionalFakeTranslateClient{}
	tr := subtitle.NewTranslation(run.stopCtx, client, nil, subtitle.TranslateOptions{
		Debounce:    15 * time.Millisecond,
		Timeout:     time.Second,
		RetryBase:   20 * time.Millisecond,
		RetryMax:    40 * time.Millisecond,
		MaxAttempts: 2,
	})
	run.mu.Lock()
	run.translator = tr
	run.mu.Unlock()
	t.Cleanup(func() {
		tr.Close()
		run.cancel()
		run.captureCancel()
		run.stopCancel()
	})
	cs := &subtitleConnState{}

	stable := strings.TrimSpace(strings.Repeat("translator must receive this whole stable sentence without wrapping ", 2)) + "."
	if utf8.RuneCountInString(stable) <= subtitle.DisplayWrapLatinRunes {
		t.Fatalf("test setup: stable too short (%d)", utf8.RuneCountInString(stable))
	}
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: stable, Optimized: true})

	deadline := time.Now().Add(2 * time.Second)
	var calls [][]string
	for {
		calls = client.snapshot()
		if len(calls) >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for stable sentence translation")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !reflect.DeepEqual(calls[0], []string{stable}) {
		t.Fatalf("translator input = %q, want unwrapped stable sentence", calls[0])
	}
	waitDisplayCondition := func(cond func(string) bool, desc string) string {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			got := subtitleRunDisplay(run)
			if cond(got) {
				return got
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for display %s: %q", desc, got)
			}
			time.Sleep(2 * time.Millisecond)
		}
	}
	targetTranslated := "译:" + stable
	display := waitDisplayCondition(func(s string) bool {
		return strings.HasPrefix(s, "译:") || strings.Contains(s, "译:")
	}, "translated")
	assertSubtitleWrapLines(t, display, subtitle.DisplayWrapLatinRunes)
	if stripSubtitleWrapWhitespace(display) != stripSubtitleWrapWhitespace(targetTranslated) {
		t.Fatalf("translated display lost characters: %q", display)
	}
	// translator.Display() 内部保持未折行原文，只有 displayTextLocked 输出折行副本。
	if got := tr.Display(); got != targetTranslated {
		t.Fatalf("translator.Display() = %q, want unwrapped %q", got, targetTranslated)
	}

	// 流式 provisional 长尾不进入翻译，但显示层折行。
	tail := strings.TrimSpace(strings.Repeat("this provisional tail must never reach translator ", 3))
	run.handleResult(cs, asr.ASRResult{Type: asr.RespInterimResult, Text: stable + " " + tail, IsFinal: false, Optimized: false})
	if got := run.currentProvisional(); got != tail {
		t.Fatalf("provisional = %q, want tail", got)
	}
	display = subtitleRunDisplay(run)
	assertSubtitleWrapLines(t, display, subtitle.DisplayWrapLatinRunes)
	wantDisplayNonSpace := stripSubtitleWrapWhitespace(targetTranslated) + stripSubtitleWrapWhitespace(tail)
	if stripSubtitleWrapWhitespace(display) != wantDisplayNonSpace {
		t.Fatalf("stable translated + provisional display mismatch: %q", display)
	}
	time.Sleep(35 * time.Millisecond)
	calls = client.snapshot()
	if len(calls) != 1 {
		t.Fatalf("provisional triggered translation calls: %v", calls)
	}
	for _, batch := range calls {
		for _, text := range batch {
			if strings.Contains(text, "provisional") || strings.Contains(text, "spoken words") {
				t.Fatalf("provisional text leaked to translator: %v", calls)
			}
		}
	}
}

func TestCaptureLoopProcessExitFallbackDoesNotFail(t *testing.T) {
	oldLoad := subtitleLoadAudioConfigFn
	subtitleLoadAudioConfigFn = func() (config.SubtitleAudioConfig, error) {
		return testProcessAudioCfg(), nil
	}
	t.Cleanup(func() { subtitleLoadAudioConfigFn = oldLoad })

	var sysCalled = make(chan struct{})
	var sysOnce sync.Once
	swapSubtitleCaptureFns(t, func(ctx context.Context, sr, ch, fd int, cb func([]byte) error) error {
		sysOnce.Do(func() { close(sysCalled) })
		frame := make([]byte, sr*fd/1000*ch*2)
		_ = cb(frame)
		<-ctx.Done()
		return ctx.Err()
	}, func(context.Context, int, int, int, uint32, func([]byte) error) error {
		t.Error("mic fallback should not be used")
		return nil
	})
	swapSubtitleProcessFns(t, func(ctx context.Context, pid uint32, _, _, _ int, _ func([]byte) error) error {
		<-ctx.Done()
		return ctx.Err()
	}, func(string, uint32, uint64) (mic.AudioProcessInfo, bool, error) {
		return testProcessTarget(), true, nil
	}, func(ctx context.Context, pid uint32) error {
		return mic.ErrTargetProcessExited
	}, func() bool { return true })

	enc, err := opus.NewOpusEncoder(sampleRate, channels, frameDuration)
	if err != nil {
		t.Skipf("opus encoder unavailable in test environment: %v", err)
	}
	eng := &Engine{app: tray.NewApp()}
	run := newSubtitleRun(eng)
	t.Cleanup(func() {
		run.cancel()
		run.captureCancel()
		run.stopCancel()
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		run.captureLoop(enc)
	}()
	select {
	case <-sysCalled:
	case <-time.After(3 * time.Second):
		t.Fatal("system fallback was not started after target process exit")
	}
	run.mu.Lock()
	hasNotice := run.noticeText == subtitleStatusProcessExited
	run.mu.Unlock()
	if !hasNotice {
		t.Fatalf("expected process-exited notice after fallback")
	}
	if run.captureFailed.Load() {
		t.Fatal("process fallback must not set captureFailed")
	}
	run.captureCancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("captureLoop did not stop after cancel")
	}
	if run.captureFailed.Load() {
		t.Fatal("captureFailed set after process fallback/cancel")
	}
}
