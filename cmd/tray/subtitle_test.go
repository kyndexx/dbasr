package main

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"online_asr_go/asr"
	"online_asr_go/mic"
	"online_asr_go/store"
	"online_asr_go/tray"
)

func TestTailWindow(t *testing.T) {
	tests := []struct {
		name string
		text string
		max  int
		want string
	}{
		{"empty", "", 400, ""},
		{"short ascii", "hello", 10, "hello"},
		{"exact", "hello", 5, "hello"},
		{"truncate ascii", "hello world", 5, "world"},
		{"truncate chinese", "今天我们一起去公园散步", 4, "公园散步"},
		{"mixed runes", "abc中文def", 5, "中文def"},
		{"zero limit", "中文", 0, ""},
		{"negative limit", "中文", -1, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tailWindow(tc.text, tc.max); got != tc.want {
				t.Fatalf("tailWindow(%q, %d) = %q, want %q", tc.text, tc.max, got, tc.want)
			}
		})
	}
}

func TestMergeSegmentText(t *testing.T) {
	tests := []struct {
		name string
		prev string
		next string
		want string
	}{
		{"empty prev", "", "你好", "你好"},
		{"empty next", "你好", "", "你好"},
		{"no overlap", "今天天气", "很好", "今天天气很好"},
		{"suffix prefix overlap", "今天天气很好", "很好，我们去公园", "今天天气很好，我们去公园"},
		{"whole duplicate", "你好世界", "你好世界", "你好世界"},
		{"next is suffix duplicate", "你好世界", "世界", "你好世界"},
		{"prev is prefix of next", "你好", "你好世界", "你好世界"},
		{"single rune overlap", "好的", "的确如此", "好的确如此"},
		{"english overlap", "hello world", "world peace", "hello world peace"},
		{"overlap in middle", "abc", "bcd", "abcd"},
		{
			"normalized replay duplicate with case and spacing differences",
			"We send them to supercomputers around the world.",
			"Them to super computers around the world.",
			"We send them to supercomputers around the world.",
		},
		{
			"normalized replay plus new tail",
			"We send them to supercomputers around the world.",
			"Them to super computers around the world. These.",
			"We send them to supercomputers around the world. These.",
		},
		{
			"normalized partial overlap across punctuation",
			"Hello, World!",
			"world peace",
			"Hello, World! peace",
		},
		{
			"normalized overlap keeps next punctuation when prev has none",
			"Hello World",
			"world.",
			"Hello World.",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := mergeSegmentText(tc.prev, tc.next); got != tc.want {
				t.Fatalf("mergeSegmentText(%q, %q) = %q, want %q", tc.prev, tc.next, got, tc.want)
			}
		})
	}
}

func TestProvisionalTailFromStreaming(t *testing.T) {
	committedReplay := "We send them to supercomputers around the world."
	tests := []struct {
		name      string
		committed string
		segment   string
		streaming string
		want      string
	}{
		{"empty streaming", "", "Hello world.", "", ""},
		{"segment only no tail yet", "", "Hello world.", "Hello world.", ""},
		{"EN cumulative prefix strips stable target", "", "Hello world.", "Hello world. Today", "Today"},
		{"EN case punctuation prefix", "", "Hello world.", "hello, WORLD! Today", "Today"},
		{"ZH cumulative prefix strips stable target", "", "大家好。", "大家好。我们", "我们"},
		{"tail-only streaming is displayed", "", "Hello world.", "Today is", "Today is"},
		{"segment suffix prefix overlap", "", "Hello world.", "world. Today", "Today"},
		{
			"full stable prefix with committed and segment",
			"Hello world.",
			"How are you?",
			"Hello world. How are you? Fine",
			"Fine",
		},
		{
			"committed only new session prefix replay",
			"Hello world.",
			"",
			"Hello world. Today",
			"Today",
		},
		{"committed only exact replay hidden", "Hello world.", "", "Hello world.", ""},
		{"lagging streaming prefix swallowed", "Hello world.", "", "Hello", ""},
		{"short tail The not swallowed", "Hello world.", "", "The.", "The."},
		{"short tail A not swallowed", "Hello world.", "", "A.", "A."},
		{"short tail Every not swallowed", "Hello world.", "", "Every.", "Every."},
		{"short tail Every not swallowed by matching segment prefix", "", "Everyone is here.", "Every.", "Every."},
		{"replay suffix hidden Them", committedReplay, "", "Them.", ""},
		{
			"replay suffix hidden with variant spacing",
			committedReplay,
			"",
			"Them to super computers around the world.",
			"",
		},
		{
			"replay suffix plus new sentence tail",
			committedReplay,
			"",
			"Them to supercomputers around the world. These.",
			"These.",
		},
		{
			"new tail after replay not swallowed",
			committedReplay,
			"",
			"These computers.",
			"These computers.",
		},
		{
			"replay recognition variance hidden",
			committedReplay,
			"",
			"Them to supercomputers around the word.",
			"",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := provisionalTailFromStreaming(tc.committed, tc.segment, tc.streaming); got != tc.want {
				t.Fatalf("provisionalTailFromStreaming(%q, %q, %q) = %q, want %q",
					tc.committed, tc.segment, tc.streaming, got, tc.want)
			}
		})
	}
}

func TestSubtitleTextBufferReplaceAndMerge(t *testing.T) {
	var b subtitleTextBuffer

	// 同一会话中间结果整体替换，不是增量追加。
	if got := b.setSegment("你好"); got != "你好" {
		t.Fatalf("first segment = %q", got)
	}
	if got := b.setSegment("你好世界"); got != "你好世界" {
		t.Fatalf("interim replace = %q", got)
	}
	// 服务端标点修正也整体替换。
	if got := b.setSegment("你好，世界。"); got != "你好，世界。" {
		t.Fatalf("interim correction = %q", got)
	}
	if got := b.commitSegment(""); got != "你好，世界。" {
		t.Fatalf("commit = %q", got)
	}
	if b.segment != "" {
		t.Fatalf("segment should be cleared after commit, got %q", b.segment)
	}

	// 新会话重叠回放：前缀与已提交后缀重叠部分去重。
	if got := b.setSegment("世界。我们"); got != "你好，世界。我们" {
		t.Fatalf("overlap display = %q", got)
	}
	if got := b.setSegment("世界。我们出发吧。"); got != "你好，世界。我们出发吧。" {
		t.Fatalf("overlap continuation = %q", got)
	}
	if got := b.commitSegment(""); got != "你好，世界。我们出发吧。" {
		t.Fatalf("second commit = %q", got)
	}

	// 短超时 FinishSession 返回累计修正终稿时覆盖当前段再合并。
	if got := b.setSegment("我们出发吧。天气"); got != "你好，世界。我们出发吧。天气" {
		t.Fatalf("third segment = %q", got)
	}
	// 终稿在重叠边界处修正了标点（。 -> ，），仍应替换而非重复整段。
	if got := b.commitSegment("我们出发吧，天气很好。"); got != "你好，世界。我们出发吧，天气很好。" {
		t.Fatalf("override commit = %q", got)
	}
	if got := b.full(); got != "你好，世界。我们出发吧，天气很好。" {
		t.Fatalf("full after commit = %q", got)
	}

	b.reset()
	if b.full() != "" {
		t.Fatalf("reset failed: %q", b.full())
	}
}

func TestPickFinishSegmentText(t *testing.T) {
	tests := []struct {
		name    string
		current string
		raw     string
		want    string
	}{
		{"empty raw keeps current", "你好", "", "你好"},
		{"empty current uses raw", "", "你好世界", "你好世界"},
		{"cumulative extends", "你好世界", "你好世界。", "你好世界。"},
		{"cumulative punctuation prefix", "你好世界", "你好，世界。", "你好，世界。"},
		{"multiple cumulative finals", "你好", "你好\n你好世界", "你好世界"},
		{"blank tail lines ignored", "你好", "你好\n\n", "你好"},
		{"incremental fallback merge", "你好世界", "我们走吧", "你好世界我们走吧"},
		{"shorter duplicate keeps current", "你好世界", "世界", "你好世界"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := pickFinishSegmentText(tc.current, tc.raw); got != tc.want {
				t.Fatalf("pickFinishSegmentText(%q, %q) = %q, want %q", tc.current, tc.raw, got, tc.want)
			}
		})
	}
}

func TestEvaluateSubtitleRotation(t *testing.T) {
	p := defaultSubtitleRotationPolicy
	tests := []struct {
		name       string
		in         subtitleRotationInput
		wantRotate bool
	}{
		{"before min interval", subtitleRotationInput{Elapsed: 59 * time.Second, SegmentRunes: 200, GotFinal: true, SilenceHeld: true}, false},
		{"soft text with silence", subtitleRotationInput{Elapsed: 60 * time.Second, SegmentRunes: 200, SilenceHeld: true}, true},
		{"soft text with final", subtitleRotationInput{Elapsed: 60 * time.Second, SegmentRunes: 200, GotFinal: true}, true},
		{"soft text no boundary", subtitleRotationInput{Elapsed: 90 * time.Second, SegmentRunes: 200}, false},
		{"min interval but low text", subtitleRotationInput{Elapsed: 90 * time.Second, SegmentRunes: 100, GotFinal: true, SilenceHeld: true}, false},
		{"hard duration", subtitleRotationInput{Elapsed: 120 * time.Second, SegmentRunes: 10}, true},
		{"hard text", subtitleRotationInput{Elapsed: 60 * time.Second, SegmentRunes: 300}, true},
		{"hard text before min", subtitleRotationInput{Elapsed: 30 * time.Second, SegmentRunes: 300}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := evaluateSubtitleRotation(tc.in, p)
			if got.Rotate != tc.wantRotate {
				t.Fatalf("rotate = %v (%s), want %v", got.Rotate, got.Reason, tc.wantRotate)
			}
		})
	}
}

func TestSilenceTrackerHysteresis(t *testing.T) {
	var s silenceTracker
	t0 := time.Unix(100, 0)

	// 短于 650ms 的安静不算稳定静音点。
	s.update(0.01, t0)
	s.update(0.02, t0.Add(300*time.Millisecond))
	if s.heldNow() {
		t.Fatal("held too early")
	}
	s.update(0.04, t0.Add(500*time.Millisecond)) // 滞回区间内仍保持静音
	s.update(0.03, t0.Add(660*time.Millisecond))
	if !s.heldNow() {
		t.Fatal("expected held after 650ms within hysteresis band")
	}
	// 高电平退出静音并重置计时。
	s.update(0.07, t0.Add(700*time.Millisecond))
	if s.heldNow() {
		t.Fatal("expected reset after loud level")
	}
	s.update(0.01, t0.Add(800*time.Millisecond))
	s.update(0.01, t0.Add(1200*time.Millisecond))
	if s.heldNow() {
		t.Fatal("held after reset too early")
	}
	s.update(0.02, t0.Add(1460*time.Millisecond))
	if !s.heldNow() {
		t.Fatal("expected held after new quiet period")
	}
}

func TestSubtitleRetryBackoff(t *testing.T) {
	want := []time.Duration{
		200 * time.Millisecond,
		200 * time.Millisecond,
		500 * time.Millisecond,
		time.Second,
		2 * time.Second,
		3 * time.Second,
		3 * time.Second,
	}
	for attempt, w := range want {
		if got := subtitleRetryBackoff(attempt); got != w {
			t.Fatalf("attempt %d: got %v want %v", attempt, got, w)
		}
	}
}

func TestSubtitleReplayStart(t *testing.T) {
	if got := subtitleReplayStart(1000, 100, 100); got != 900 {
		t.Fatalf("normal replay start = %d, want 900", got)
	}
	if got := subtitleReplayStart(150, 100, 100); got != 100 {
		t.Fatalf("clamped replay start = %d, want 100", got)
	}
	if got := subtitleReplayStart(20, 5, 100); got != 5 {
		t.Fatalf("clamp below oldest = %d, want 5", got)
	}
}

func TestTailWindowDoesNotSplitUTF8(t *testing.T) {
	text := strings.Repeat("汉", 500) + "tail"
	got := tailWindow(text, 400)
	if len([]rune(got)) != 400 {
		t.Fatalf("rune len = %d, want 400", len([]rune(got)))
	}
	if !strings.HasSuffix(got, "tail") {
		t.Fatalf("tail missing: %q", got)
	}
	if !strings.HasPrefix(got, "汉") {
		t.Fatalf("unexpected prefix")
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
	tr := newSubtitleTranslation(run.stopCtx, client, nil, subtitleTranslateOptions{
		debounce:    15 * time.Millisecond,
		timeout:     time.Second,
		retryBase:   20 * time.Millisecond,
		retryMax:    40 * time.Millisecond,
		maxAttempts: 2,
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
	full := run.text.full()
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
	wantMerged := mergeSegmentText("Hello world.", "Today is")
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
	if gotText != tailWindow(full, subtitleTailRunes) || len([]rune(gotText)) != subtitleTailRunes {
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
		if err := captureSubtitleSource(context.Background(), store.AudioSourceMic, 42, cb); err != nil {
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
		for _, src := range []string{store.AudioSourceSystem, ""} {
			if err := captureSubtitleSource(context.Background(), src, 99, cb); err != nil {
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
		var notified int
		swapSubtitleCaptureFns(t, func(_ context.Context, sr, ch, fd int, _ func([]byte) error) error {
			return errors.New("no playback device")
		}, func(_ context.Context, sr, ch, fd int, id uint32, _ func([]byte) error) error {
			devCalls++
			devID = id
			return nil
		})
		ctx := context.WithValue(context.Background(), subtitleFallbackNotifyKey{}, func() { notified++ })
		if err := captureSubtitleSource(ctx, store.AudioSourceSystem, 0, cb); err != nil {
			t.Fatalf("captureSubtitleSource fallback: %v", err)
		}
		if devCalls != 1 || devID != mic.DefaultDeviceID {
			t.Fatalf("fallback mic calls=%d id=%d, want 1/%d", devCalls, devID, mic.DefaultDeviceID)
		}
		if notified != 1 {
			t.Fatalf("fallback notify count=%d, want 1", notified)
		}
	})

	t.Run("system failure returns mic error", func(t *testing.T) {
		micErr := errors.New("mic unavailable")
		swapSubtitleCaptureFns(t, func(context.Context, int, int, int, func([]byte) error) error {
			return errors.New("system init failed")
		}, func(context.Context, int, int, int, uint32, func([]byte) error) error {
			return micErr
		})
		if err := captureSubtitleSource(context.Background(), store.AudioSourceSystem, 0, cb); !errors.Is(err, micErr) {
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
		ctx = context.WithValue(ctx, subtitleFallbackNotifyKey{}, func() { notified++ })
		if err := captureSubtitleSource(ctx, store.AudioSourceSystem, 0, cb); !errors.Is(err, context.Canceled) {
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
			if err := captureSubtitleSource(context.Background(), store.AudioSourceSystem, 0, cb); !errors.Is(err, sysErr) {
				t.Fatalf("err = %v, want %v", err, sysErr)
			}
			if devCalls != 0 {
				t.Fatalf("fallback on %v: dev calls=%d", sysErr, devCalls)
			}
		}
	})
}
