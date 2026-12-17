//go:build windows

package tray

import (
	"strings"
	"testing"
)

func TestTruncateSubtitleTailKeepsRecentSentenceLines(t *testing.T) {
	sentences := make([]string, 12)
	for i := range sentences {
		sentences[i] = "Sentence " + string(rune('A'+i)) + "."
	}
	text := strings.Join(sentences, "\n")

	got := truncateSubtitleTail(text, 4, 457, 17, 96)
	want := strings.Join(sentences[len(sentences)-(4+2):], "\n")
	if got != want {
		t.Fatalf("truncateSubtitleTail(lines=4) = %q, want last 6 sentences %q", got, want)
	}

	got = truncateSubtitleTail(text, 10, 677, 13, 96)
	if got != text {
		t.Fatalf("truncateSubtitleTail(lines=10) should keep all 12 short lines, got %q", got)
	}
}

func TestTruncateSubtitleTailBoundsLongSingleLine(t *testing.T) {
	text := "  " + strings.Repeat("字", 3000)
	got := truncateSubtitleTail(text, 10, 677, 13, 96)
	runes := []rune(got)
	if len(runes) < 160 || len(runes) > 2000 {
		t.Fatalf("truncated rune len = %d, want within [160,2000]", len(runes))
	}
	if strings.HasPrefix(got, " ") || strings.HasPrefix(got, "\n") {
		t.Fatalf("truncated text kept leading whitespace")
	}
	if !strings.HasSuffix(got, "字") {
		t.Fatalf("truncated text lost tail")
	}
}

func TestTruncateSubtitleTailShortAndEmpty(t *testing.T) {
	if got := truncateSubtitleTail("", 4, 457, 17, 96); got != "" {
		t.Fatalf("empty text = %q", got)
	}
	text := "你好。\n世界！"
	if got := truncateSubtitleTail(text, 4, 457, 17, 96); got != text {
		t.Fatalf("short text = %q, want unchanged", got)
	}
}
