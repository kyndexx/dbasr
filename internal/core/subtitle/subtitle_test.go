package subtitle

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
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
			if got := TailWindow(tc.text, tc.max); got != tc.want {
				t.Fatalf("TailWindow(%q, %d) = %q, want %q", tc.text, tc.max, got, tc.want)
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
			if got := MergeSegmentText(tc.prev, tc.next); got != tc.want {
				t.Fatalf("MergeSegmentText(%q, %q) = %q, want %q", tc.prev, tc.next, got, tc.want)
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
			if got := ProvisionalTailFromStreaming(tc.committed, tc.segment, tc.streaming); got != tc.want {
				t.Fatalf("ProvisionalTailFromStreaming(%q, %q, %q) = %q, want %q",
					tc.committed, tc.segment, tc.streaming, got, tc.want)
			}
		})
	}
}

func TestSubtitleTextBufferReplaceAndMerge(t *testing.T) {
	var b TextBuffer

	// 同一会话中间结果整体替换，不是增量追加。
	if got := b.SetSegment("你好"); got != "你好" {
		t.Fatalf("first segment = %q", got)
	}
	if got := b.SetSegment("你好世界"); got != "你好世界" {
		t.Fatalf("interim replace = %q", got)
	}
	// 服务端标点修正也整体替换。
	if got := b.SetSegment("你好，世界。"); got != "你好，世界。" {
		t.Fatalf("interim correction = %q", got)
	}
	if got := b.CommitSegment(""); got != "你好，世界。" {
		t.Fatalf("commit = %q", got)
	}
	if b.Segment != "" {
		t.Fatalf("segment should be cleared after commit, got %q", b.Segment)
	}

	// 新会话重叠回放：前缀与已提交后缀重叠部分去重。
	if got := b.SetSegment("世界。我们"); got != "你好，世界。我们" {
		t.Fatalf("overlap display = %q", got)
	}
	if got := b.SetSegment("世界。我们出发吧。"); got != "你好，世界。我们出发吧。" {
		t.Fatalf("overlap continuation = %q", got)
	}
	if got := b.CommitSegment(""); got != "你好，世界。我们出发吧。" {
		t.Fatalf("second commit = %q", got)
	}

	// 短超时 FinishSession 返回累计修正终稿时覆盖当前段再合并。
	if got := b.SetSegment("我们出发吧。天气"); got != "你好，世界。我们出发吧。天气" {
		t.Fatalf("third segment = %q", got)
	}
	// 终稿在重叠边界处修正了标点（。 -> ，），仍应替换而非重复整段。
	if got := b.CommitSegment("我们出发吧，天气很好。"); got != "你好，世界。我们出发吧，天气很好。" {
		t.Fatalf("override commit = %q", got)
	}
	if got := b.Full(); got != "你好，世界。我们出发吧，天气很好。" {
		t.Fatalf("full after commit = %q", got)
	}

	b.Reset()
	if b.Full() != "" {
		t.Fatalf("reset failed: %q", b.Full())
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
			if got := PickFinishSegmentText(tc.current, tc.raw); got != tc.want {
				t.Fatalf("PickFinishSegmentText(%q, %q) = %q, want %q", tc.current, tc.raw, got, tc.want)
			}
		})
	}
}

func TestEvaluateSubtitleStreamChunk(t *testing.T) {
	p := DefaultStreamChunkPolicy
	tests := []struct {
		name       string
		in         StreamChunkInput
		wantRotate bool
		wantReason string
	}{
		{"no provisional ignores thresholds", StreamChunkInput{HasProvisional: false, ProvisionalAge: 20 * time.Second, PendingRunes: 500, SoftPauseHeld: true}, false, ""},
		{"below soft", StreamChunkInput{HasProvisional: true, ProvisionalAge: 4999 * time.Millisecond, PendingRunes: 79, SoftPauseHeld: true}, false, ""},
		{"soft age without pause", StreamChunkInput{HasProvisional: true, ProvisionalAge: 5 * time.Second, PendingRunes: 10}, false, ""},
		{"soft runes without pause", StreamChunkInput{HasProvisional: true, ProvisionalAge: time.Second, PendingRunes: 80}, false, ""},
		{"soft age with pause", StreamChunkInput{HasProvisional: true, ProvisionalAge: 5 * time.Second, PendingRunes: 10, SoftPauseHeld: true}, true, "stream-chunk-pause"},
		{"soft runes with pause", StreamChunkInput{HasProvisional: true, ProvisionalAge: time.Second, PendingRunes: 80, SoftPauseHeld: true}, true, "stream-chunk-pause"},
		{"soft with pause just under hard", StreamChunkInput{HasProvisional: true, ProvisionalAge: 7999 * time.Millisecond, PendingRunes: 179, SoftPauseHeld: true}, true, "stream-chunk-pause"},
		{"hard duration without pause", StreamChunkInput{HasProvisional: true, ProvisionalAge: 8 * time.Second, PendingRunes: 10}, true, "stream-chunk-hard"},
		{"hard runes without pause", StreamChunkInput{HasProvisional: true, ProvisionalAge: time.Second, PendingRunes: 180}, true, "stream-chunk-hard"},
		{"hard overrides pause reason", StreamChunkInput{HasProvisional: true, ProvisionalAge: 8 * time.Second, PendingRunes: 180, SoftPauseHeld: true}, true, "stream-chunk-hard"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateStreamChunk(tc.in, p)
			if got.Rotate != tc.wantRotate || got.Reason != tc.wantReason {
				t.Fatalf("decision = %+v, want rotate=%v reason=%q", got, tc.wantRotate, tc.wantReason)
			}
		})
	}
}

func TestSilenceTrackerSoftHoldAndReset(t *testing.T) {
	var s SilenceTracker
	t0 := time.Unix(200, 0)

	s.Update(0.01, t0)
	s.Update(0.03, t0.Add(249*time.Millisecond))
	if s.SoftHeldNow() || s.HeldNow() {
		t.Fatal("held too early")
	}
	s.Update(0.03, t0.Add(250*time.Millisecond))
	if !s.SoftHeldNow() || s.HeldNow() {
		t.Fatal("expected soft hold at 250ms without 650ms hold")
	}
	// 滞回区间内保持静音，软/硬静音状态都保留。
	s.Update(0.04, t0.Add(300*time.Millisecond))
	if !s.SoftHeldNow() || s.HeldNow() {
		t.Fatal("hysteresis band should keep soft hold only")
	}
	s.Update(0.03, t0.Add(650*time.Millisecond))
	if !s.SoftHeldNow() || !s.HeldNow() {
		t.Fatal("expected both soft and full hold at 650ms")
	}
	// 高电平退出静音，软硬状态一起重置。
	s.Update(0.07, t0.Add(700*time.Millisecond))
	if s.SoftHeldNow() || s.HeldNow() {
		t.Fatal("expected reset after loud level")
	}
	// 新的安静段重新计时。
	s.Update(0.01, t0.Add(800*time.Millisecond))
	s.Update(0.01, t0.Add(1049*time.Millisecond))
	if s.SoftHeldNow() {
		t.Fatal("soft hold after reset too early")
	}
	s.Update(0.01, t0.Add(1050*time.Millisecond))
	if !s.SoftHeldNow() || s.HeldNow() {
		t.Fatal("expected soft hold after new quiet period")
	}
	// 整体重置（音源切换）同时清掉 softHeld。
	s = SilenceTracker{}
	if s.SoftHeldNow() || s.HeldNow() {
		t.Fatal("zero value tracker should not hold")
	}
}

func TestEvaluateSubtitleRotation(t *testing.T) {
	p := DefaultRotationPolicy
	tests := []struct {
		name       string
		in         RotationInput
		wantRotate bool
	}{
		{"before min interval", RotationInput{Elapsed: 59 * time.Second, SegmentRunes: 200, GotFinal: true, SilenceHeld: true}, false},
		{"soft text with silence", RotationInput{Elapsed: 60 * time.Second, SegmentRunes: 200, SilenceHeld: true}, true},
		{"soft text with final", RotationInput{Elapsed: 60 * time.Second, SegmentRunes: 200, GotFinal: true}, true},
		{"soft text no boundary", RotationInput{Elapsed: 90 * time.Second, SegmentRunes: 200}, false},
		{"min interval but low text", RotationInput{Elapsed: 90 * time.Second, SegmentRunes: 100, GotFinal: true, SilenceHeld: true}, false},
		{"hard duration", RotationInput{Elapsed: 120 * time.Second, SegmentRunes: 10}, true},
		{"hard text", RotationInput{Elapsed: 60 * time.Second, SegmentRunes: 300}, true},
		{"hard text before min", RotationInput{Elapsed: 30 * time.Second, SegmentRunes: 300}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateRotation(tc.in, p)
			if got.Rotate != tc.wantRotate {
				t.Fatalf("rotate = %v (%s), want %v", got.Rotate, got.Reason, tc.wantRotate)
			}
		})
	}
}

func TestSilenceTrackerHysteresis(t *testing.T) {
	var s SilenceTracker
	t0 := time.Unix(100, 0)

	// 短于 650ms 的安静不算稳定静音点。
	s.Update(0.01, t0)
	s.Update(0.02, t0.Add(300*time.Millisecond))
	if s.HeldNow() {
		t.Fatal("held too early")
	}
	s.Update(0.04, t0.Add(500*time.Millisecond)) // 滞回区间内仍保持静音
	s.Update(0.03, t0.Add(660*time.Millisecond))
	if !s.HeldNow() {
		t.Fatal("expected held after 650ms within hysteresis band")
	}
	// 高电平退出静音并重置计时。
	s.Update(0.07, t0.Add(700*time.Millisecond))
	if s.HeldNow() {
		t.Fatal("expected reset after loud level")
	}
	s.Update(0.01, t0.Add(800*time.Millisecond))
	s.Update(0.01, t0.Add(1200*time.Millisecond))
	if s.HeldNow() {
		t.Fatal("held after reset too early")
	}
	s.Update(0.02, t0.Add(1460*time.Millisecond))
	if !s.HeldNow() {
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
		if got := RetryBackoff(attempt); got != w {
			t.Fatalf("attempt %d: got %v want %v", attempt, got, w)
		}
	}
}

func TestSubtitleReplayStart(t *testing.T) {
	if got := ReplayStart(1000, 100, 100); got != 900 {
		t.Fatalf("normal replay start = %d, want 900", got)
	}
	if got := ReplayStart(150, 100, 100); got != 100 {
		t.Fatalf("clamped replay start = %d, want 100", got)
	}
	if got := ReplayStart(20, 5, 100); got != 5 {
		t.Fatalf("clamp below oldest = %d, want 5", got)
	}
}

func TestTailWindowDoesNotSplitUTF8(t *testing.T) {
	text := strings.Repeat("汉", 500) + "tail"
	got := TailWindow(text, 400)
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

func TestWrapSubtitleDisplayText(t *testing.T) {
	for _, short := range []string{"", "Hello world.", "你好世界。", "Line one.\nLine two."} {
		if got := WrapDisplayText(short); got != short {
			t.Fatalf("short text changed: wrap(%q) = %q", short, got)
		}
	}

	// 英文长句：按空格/词边界换行，每行 <=72，字段无丢失。
	engLine := strings.TrimSpace(strings.Repeat("the quick brown fox jumps over the lazy dog ", 6))
	engWrapped := WrapDisplayText(engLine)
	engLines := assertSubtitleWrapLines(t, engWrapped, DisplayWrapLatinRunes)
	if len(engLines) < 2 {
		t.Fatalf("expected English long line to wrap, got %q", engWrapped)
	}
	if !reflect.DeepEqual(strings.Fields(engWrapped), strings.Fields(engLine)) {
		t.Fatalf("English words changed: fields=%v want=%v", strings.Fields(engWrapped), strings.Fields(engLine))
	}
	if stripSubtitleWrapWhitespace(engWrapped) != stripSubtitleWrapWhitespace(engLine) {
		t.Fatalf("English non-space characters changed")
	}

	// 1046+ rune 无句末标点英文长句（无标点纯连续语音典型输出）也应折成多行 ~72。
	engLong := strings.TrimSpace(strings.Repeat("When I walked into the old train station early this morning ", 18))
	if utf8.RuneCountInString(engLong) < 1000 {
		t.Fatalf("test setup: long English line only %d runes", utf8.RuneCountInString(engLong))
	}
	engLongWrapped := WrapDisplayText(engLong)
	engLongLines := assertSubtitleWrapLines(t, engLongWrapped, DisplayWrapLatinRunes)
	if len(engLongLines) < 14 {
		t.Fatalf("long English sentence produced only %d lines", len(engLongLines))
	}
	if !reflect.DeepEqual(strings.Fields(engLongWrapped), strings.Fields(engLong)) {
		t.Fatalf("long English words changed")
	}
	if stripSubtitleWrapWhitespace(engLongWrapped) != stripSubtitleWrapWhitespace(engLong) {
		t.Fatalf("long English non-space characters changed")
	}

	// 英文逗号边界优先（且允许省略边界处单个空格）。
	engComma := strings.Repeat("a", 60) + ", " + strings.Repeat("b", 30)
	engCommaWrapped := WrapDisplayText(engComma)
	commaLines := assertSubtitleWrapLines(t, engCommaWrapped, DisplayWrapLatinRunes)
	if len(commaLines) != 2 || commaLines[0] != strings.Repeat("a", 60)+"," || commaLines[1] != strings.Repeat("b", 30) {
		t.Fatalf("comma wrap = %q, want break after comma", engCommaWrapped)
	}

	// 中文长句：CJK 为主按 ~36 字换行，无标点时按 rune 硬切且不丢字。
	zhLong := strings.Repeat("今天天气很好", 20)
	zhWrapped := WrapDisplayText(zhLong)
	zhLines := assertSubtitleWrapLines(t, zhWrapped, DisplayWrapCJKRunes)
	if len(zhLines) != 4 {
		t.Fatalf("Chinese 120-rune line lines=%d, want 4", len(zhLines))
	}
	if strings.ReplaceAll(zhWrapped, "\n", "") != zhLong {
		t.Fatalf("Chinese wrap lost characters: %q", zhWrapped)
	}
	if utf8.RuneCountInString(zhLines[0]) != DisplayWrapCJKRunes {
		t.Fatalf("first Chinese line runes=%d, want %d", utf8.RuneCountInString(zhLines[0]), DisplayWrapCJKRunes)
	}

	// 中文逗号边界优先。
	zhComma := strings.Repeat("中", 20) + "，" + strings.Repeat("文", 30)
	zhCommaWrapped := WrapDisplayText(zhComma)
	zhCommaLines := assertSubtitleWrapLines(t, zhCommaWrapped, DisplayWrapCJKRunes)
	if len(zhCommaLines) != 2 || zhCommaLines[0] != strings.Repeat("中", 20)+"，" || zhCommaLines[1] != strings.Repeat("文", 30) {
		t.Fatalf("Chinese comma wrap = %q", zhCommaWrapped)
	}
	if strings.ReplaceAll(zhCommaWrapped, "\n", "") != zhComma {
		t.Fatalf("Chinese comma wrap lost characters")
	}

	// 保留原有换行并只折超长行。
	multi := "Short line.\n" + engLine
	multiWrapped := WrapDisplayText(multi)
	multiLines := assertSubtitleWrapLines(t, multiWrapped, DisplayWrapLatinRunes)
	if multiLines[0] != "Short line." {
		t.Fatalf("short first line changed: %q", multiLines[0])
	}
	if stripSubtitleWrapWhitespace(multiWrapped) != stripSubtitleWrapWhitespace(multi) {
		t.Fatalf("multiline wrap non-space characters changed")
	}

	// 中英混合但中文为主仍按 CJK 上限。
	zhMixed := strings.TrimSpace(strings.Repeat("中文内容很多 ", 8) + " mixed words")
	mixedWrapped := WrapDisplayText(zhMixed)
	assertSubtitleWrapLines(t, mixedWrapped, DisplayWrapCJKRunes)
	if !reflect.DeepEqual(strings.Fields(mixedWrapped), strings.Fields(zhMixed)) {
		t.Fatalf("mixed wrap changed words")
	}
}
