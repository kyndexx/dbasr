package subtitle

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// TailWindow 返回 text 末尾最多 maxRunes 个 Unicode 字符。
// 从末尾反向解码，长文本下也只处理尾部窗口大小。
func TailWindow(text string, maxRunes int) string {
	if text == "" || maxRunes <= 0 {
		return ""
	}
	if len(text) <= maxRunes {
		// 字节数不大于 maxRunes 时，字符数必然也不超过 maxRunes。
		return text
	}
	count := 0
	i := len(text)
	for i > 0 && count < maxRunes {
		_, size := utf8.DecodeLastRuneInString(text[:i])
		if size <= 0 {
			size = 1
		}
		i -= size
		count++
	}
	return text[i:]
}

const maxMergeOverlapRunes = 512

// suffixRunes 返回 s 末尾最多 max 个 Unicode 字符，从末尾反向扫描。
func suffixRunes(s string, max int) []rune {
	if max <= 0 || s == "" {
		return nil
	}
	end := len(s)
	rev := make([]rune, 0, max)
	for len(rev) < max && end > 0 {
		r, size := utf8.DecodeLastRuneInString(s[:end])
		if size <= 0 {
			size = 1
		}
		end -= size
		rev = append(rev, r)
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}

// overlapSuffixPrefix 返回 prev 后缀与 next 前缀的最大重叠 rune 数，
// 以及 next 跳过该重叠部分后的字节偏移。
func overlapSuffixPrefix(prev, next string) (n int, nextByte int) {
	if prev == "" || next == "" {
		return 0, 0
	}
	pr := suffixRunes(prev, maxMergeOverlapRunes)
	if len(pr) == 0 {
		return 0, 0
	}
	nr := make([]rune, 0, len(pr))
	offsets := make([]int, 1, len(pr)+1) // offsets[n] 是跳过 n 个 rune 后的字节偏移
	for i := 0; i < len(next) && len(nr) < len(pr); {
		r, size := utf8.DecodeRuneInString(next[i:])
		if size <= 0 {
			size = 1
		}
		nr = append(nr, r)
		i += size
		offsets = append(offsets, i)
	}
	maxOverlap := len(pr)
	if len(nr) < maxOverlap {
		maxOverlap = len(nr)
	}
	for n := maxOverlap; n >= 1; n-- {
		match := true
		start := len(pr) - n
		for i := 0; i < n; i++ {
			if pr[start+i] != nr[i] {
				match = false
				break
			}
		}
		if match {
			return n, offsets[n]
		}
	}
	return 0, 0
}

func subtitleIsTrimPunct(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsPunct(r)
}

type subtitleNormalizedText struct {
	runes  []rune
	starts []int // 字节起始偏移（相对原字符串）
	ends   []int // 字节结束偏移（相对原字符串）
}

func subtitleNormalizeText(s string) subtitleNormalizedText {
	var out subtitleNormalizedText
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if size <= 0 {
			size = 1
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out.runes = append(out.runes, unicode.ToLower(r))
			out.starts = append(out.starts, i)
			out.ends = append(out.ends, i+size)
		}
		i += size
	}
	return out
}

func subtitleNormLCP(a, b []rune) int {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	return i
}

func trimSubtitleLeadingPunct(s string) string {
	return strings.TrimLeftFunc(s, subtitleIsTrimPunct)
}

func subtitleEndsSentencePunct(s string) bool {
	s = strings.TrimRightFunc(s, unicode.IsSpace)
	if s == "" {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(s)
	switch r {
	case '.', '!', '?', '。', '！', '？', '…':
		return true
	}
	return false
}

// stripNormalizedPrefix 去掉 streaming 开头与 target 相同的归一化前缀，
// 返回剩余原始尾部（去除前导空白/标点）。若 streaming 是明显更短的
// 回放前缀（>=4 个归一化字符），视为仍在稳定文本覆盖范围内返回空尾。
func stripNormalizedPrefix(streaming, target string) (tail string, ok bool) {
	streamNorm := subtitleNormalizeText(streaming)
	targetNorm := subtitleNormalizeText(target)
	lcp := subtitleNormLCP(streamNorm.runes, targetNorm.runes)
	if lcp == len(targetNorm.runes) {
		if len(targetNorm.runes) == 0 {
			return trimSubtitleLeadingPunct(streaming), true
		}
		remainder := streaming[streamNorm.ends[len(targetNorm.runes)-1]:]
		return trimSubtitleLeadingPunct(remainder), true
	}
	if lcp == len(streamNorm.runes) && len(streamNorm.runes) < len(targetNorm.runes) && len(streamNorm.runes) >= 4 {
		// 很短且以句末标点结尾的流式尾部（如 "Every." / "The." / "A."）即使
		// 恰好是稳定文本的归一化前缀，也应作为新尾部显示而不是吞掉。
		if len(streamNorm.runes) <= 5 && subtitleEndsSentencePunct(streaming) {
			return "", false
		}
		return "", true
	}
	return "", false
}

// stripNormalizedSuffixPrefixOverlap 寻找 stable 归一化后缀与 streaming
// 归一化前缀的最大重叠（n >= 2，后缀最多回看 maxMergeOverlapRunes）。
func stripNormalizedSuffixPrefixOverlap(streaming, stable string) (tail string, ok bool) {
	streamNorm := subtitleNormalizeText(streaming)
	stableNorm := subtitleNormalizeText(stable)
	if len(streamNorm.runes) == 0 || len(stableNorm.runes) == 0 {
		return "", false
	}
	start := len(stableNorm.runes) - maxMergeOverlapRunes
	if start < 0 {
		start = 0
	}
	maxN := len(streamNorm.runes)
	if avail := len(stableNorm.runes) - start; avail < maxN {
		maxN = avail
	}
	for n := maxN; n >= 2; n-- {
		stableSuffix := stableNorm.runes[len(stableNorm.runes)-n:]
		match := true
		for i := 0; i < n; i++ {
			if stableSuffix[i] != streamNorm.runes[i] {
				match = false
				break
			}
		}
		if !match {
			continue
		}
		if n == len(streamNorm.runes) {
			return "", true
		}
		remainder := streaming[streamNorm.ends[n-1]:]
		return trimSubtitleLeadingPunct(remainder), true
	}
	return "", false
}

// stripReplayOverlap 识别新会话流式文本对 committed 末尾的回放/识别波动。
func stripReplayOverlap(streaming, committed string) (tail string, ok bool) {
	streamNorm := subtitleNormalizeText(streaming)
	if len(streamNorm.runes) < 2 {
		return "", false
	}
	committedNorm := subtitleNormalizeText(committed)
	if len(committedNorm.runes) == 0 {
		return "", false
	}
	start := len(committedNorm.runes) - maxMergeOverlapRunes
	if start < 0 {
		start = 0
	}
	bestL := 0
	bestO := -1
	for o := start; o < len(committedNorm.runes); o++ {
		l := subtitleNormLCP(committedNorm.runes[o:], streamNorm.runes)
		if l > bestL || (l == bestL && o > bestO) {
			bestL = l
			bestO = o
		}
	}
	if bestO < 0 || bestL <= 0 {
		return "", false
	}
	avail := len(committedNorm.runes) - bestO
	minLen := len(streamNorm.runes)
	if avail < minLen {
		minLen = avail
	}
	if bestL >= 2 && bestL == minLen {
		if len(streamNorm.runes) <= avail {
			return "", true
		}
		remainder := streaming[streamNorm.ends[avail-1]:]
		return trimSubtitleLeadingPunct(remainder), true
	}
	if bestL >= 4 && float64(bestL) >= 0.6*float64(minLen) {
		if len(streamNorm.runes) <= avail {
			return "", true
		}
		remainder := streaming[streamNorm.ends[bestL-1]:]
		return trimSubtitleLeadingPunct(remainder), true
	}
	return "", false
}

// ProvisionalTailFromStreaming 根据稳定文本（committed/segment）从流式累计
// 文本中提取仅用于显示的临时尾部；绝不修改稳定文本或进入翻译。
func ProvisionalTailFromStreaming(committed, segment, streaming string) string {
	if streaming == "" {
		return ""
	}
	full := MergeSegmentText(committed, segment)
	if segment != "" {
		if tail, ok := stripNormalizedPrefix(streaming, segment); ok {
			return tail
		}
		if committed != "" {
			if tail, ok := stripNormalizedPrefix(streaming, full); ok {
				return tail
			}
		}
		if tail, ok := stripNormalizedSuffixPrefixOverlap(streaming, full); ok {
			return tail
		}
		return streaming
	}
	if committed == "" {
		return streaming
	}
	if tail, ok := stripNormalizedPrefix(streaming, committed); ok {
		return tail
	}
	if tail, ok := stripReplayOverlap(streaming, committed); ok {
		return tail
	}
	return streaming
}

func normalizedSuffixPrefixOverlap(prev, next string) (n int, nextByte int, ok bool) {
	if prev == "" || next == "" {
		return 0, 0, false
	}
	prevNorm := subtitleNormalizeText(prev)
	nextNorm := subtitleNormalizeText(next)
	if len(prevNorm.runes) == 0 || len(nextNorm.runes) == 0 {
		return 0, 0, false
	}
	maxN := len(prevNorm.runes)
	if maxN > maxMergeOverlapRunes {
		maxN = maxMergeOverlapRunes
	}
	if len(nextNorm.runes) < maxN {
		maxN = len(nextNorm.runes)
	}
	for n := maxN; n >= 2; n-- {
		prevStart := len(prevNorm.runes) - n
		match := true
		for i := 0; i < n; i++ {
			if prevNorm.runes[prevStart+i] != nextNorm.runes[i] {
				match = false
				break
			}
		}
		if match {
			return n, nextNorm.ends[n-1], true
		}
	}
	return 0, 0, false
}

// mergeSegmentTextNormalized 在精确重叠失败后，用忽略大小写/空白/标点的
// 归一化后缀-前缀重叠合并重连回放文本；避免重复整段，并保留 next 的剩余格式。
func mergeSegmentTextNormalized(prev, next string) string {
	if prev == "" {
		return next
	}
	if next == "" {
		return prev
	}
	if n, off := overlapSuffixPrefix(prev, next); n > 0 {
		return prev + next[off:]
	}
	if n, off, ok := normalizedSuffixPrefixOverlap(prev, next); ok && n >= 2 {
		remainder := next[off:]
		if remainder == "" {
			return prev
		}
		// 若 prev 已以标点结尾，去掉 next 剩余部分开头的重复标点（如 "...world." + ". These."）。
		if last, _ := utf8.DecodeLastRuneInString(prev); unicode.IsPunct(last) {
			remainder = strings.TrimLeftFunc(remainder, unicode.IsPunct)
		}
		if strings.TrimSpace(remainder) == "" {
			return prev
		}
		return prev + remainder
	}
	return prev + next
}

// MergeSegmentText 将新一段文本 next 合并到已有文本 prev 后，检测
// prev 后缀与 next 前缀的重叠并去掉重复部分。按 rune 比较，避免切坏 UTF-8；
// 精确重叠失败时回退到归一化重叠匹配（覆盖大小写/空白/标点差异的回放）。
func MergeSegmentText(prev, next string) string {
	if prev == "" {
		return next
	}
	if next == "" {
		return prev
	}
	if n, off := overlapSuffixPrefix(prev, next); n > 0 {
		return prev + next[off:]
	}
	return mergeSegmentTextNormalized(prev, next)
}

func trimSuffixRunes(s string, n int) string {
	if n <= 0 || s == "" {
		return s
	}
	end := len(s)
	for n > 0 && end > 0 {
		_, size := utf8.DecodeLastRuneInString(s[:end])
		if size <= 0 {
			size = 1
		}
		end -= size
		n--
	}
	return s[:end]
}

// TextBuffer 维护完整字幕文本：
//   - Segment 是当前服务端会话 results[0] 的最新累计文本，每次用整体替换；
//   - Committed 是已经结束/轮换过的历史段合并结果。
//
// 显示/复制用的完整文本 = MergeSegmentText(Committed, Segment)，
// 跨段或重连重叠回放时通过前后缀去重避免重复。
type TextBuffer struct {
	Committed string
	Segment   string
}

// SetSegment 替换当前会话累计文本并返回合并后的完整文本。
func (b *TextBuffer) SetSegment(text string) string {
	b.Segment = text
	return b.Full()
}

// Full 返回 Committed 与 Segment 合并后的完整文本。
func (b *TextBuffer) Full() string {
	return MergeSegmentText(b.Committed, b.Segment)
}

// CommitSegment 把当前段合并进 committed 并清空 segment。
// override 非空时用 override 作为本段最终文本（来自短超时 FinishSession）。
// 若当前段此前已与 committed 后缀重叠，override 是对当前段的累计修正，
// 先剥离 committed 中旧的被重叠后缀再合并 override，避免标点修正导致重复。
func (b *TextBuffer) CommitSegment(override string) string {
	seg := b.Segment
	if override != "" {
		if seg != "" {
			if k, _ := overlapSuffixPrefix(b.Committed, seg); k > 0 {
				base := trimSuffixRunes(b.Committed, k)
				b.Committed = MergeSegmentText(base, override)
				b.Segment = ""
				return b.Committed
			}
		}
		seg = override
	}
	if seg != "" {
		b.Committed = MergeSegmentText(b.Committed, seg)
	}
	b.Segment = ""
	return b.Committed
}

// Reset 清空历史段与当前段文本。
func (b *TextBuffer) Reset() {
	b.Committed = ""
	b.Segment = ""
}

// SegmentRunes 返回当前段文本的 Unicode 字符数。
func (b *TextBuffer) SegmentRunes() int {
	return utf8.RuneCountInString(b.Segment)
}

// PickFinishSegmentText 从短超时 FinishSession 的返回文本中挑选当前段最终文本。
// FinishSession 可能把同一会话的多个累计终稿用换行拼接，取最后一条非空行；
// 如果看起来是累计修正则整体替换，否则按增量合并避免丢字。
func PickFinishSegmentText(current, raw string) string {
	if raw == "" {
		return current
	}
	latest := raw
	if strings.ContainsRune(raw, '\n') {
		lines := strings.Split(raw, "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			if strings.TrimSpace(lines[i]) != "" {
				latest = lines[i]
				break
			}
		}
	}
	if strings.TrimSpace(latest) == "" {
		return current
	}
	if current == "" || latest == current {
		return latest
	}
	if strings.HasPrefix(latest, current) || strings.HasPrefix(current, latest) {
		return latest
	}
	if commonPrefixRunes(current, latest) >= 2 {
		return latest
	}
	return MergeSegmentText(current, latest)
}

func commonPrefixRunes(a, b string) int {
	ar := []rune(a)
	br := []rune(b)
	n := len(ar)
	if len(br) < n {
		n = len(br)
	}
	i := 0
	for i < n && ar[i] == br[i] {
		i++
	}
	return i
}
