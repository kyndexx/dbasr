package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"online_asr_go/asr"
	"online_asr_go/mic"
	"online_asr_go/sami"
	"online_asr_go/store"
	"online_asr_go/tray"
)

const (
	subtitleStatusListening          = "实时字幕 · 聆听中"
	subtitleStatusReconnecting       = "网络波动，正在重连…"
	subtitleStatusStopped            = "已停止"
	subtitleStatusMicError           = "麦克风异常"
	subtitleStatusInitError          = "初始化失败"
	subtitleStatusSystemFallback     = "系统无声音，已切麦克风"
	subtitleStatusProcessNotFound    = "目标程序未运行，已切系统声音"
	subtitleStatusProcessExited      = "目标程序已退出，已切系统声音"
	subtitleStatusProcessFailure     = "指定程序采集失败，已切系统声音"
	subtitleStatusProcessUnsupported = "系统不支持按程序采集，已切系统声音"

	// 悬浮窗正文只渲染最近一小段（最多 10 行字幕 + 换行/滚动缓冲），
	// 完整文本另行同步给托盘“复制全部字幕”。
	subtitleTailRunes = 2000

	// 轮换/重连后回退发送的历史帧数（每帧 20ms，100 帧 = 2 秒），
	// 配合跨段文本前后缀重叠去重，避免切点丢字或重复。
	subtitleReplayFrames        = 100
	subtitleReplayFrameInterval = 5 * time.Millisecond
	subtitleFinishTimeout       = 3000 * time.Millisecond
	subtitleSendStallTimeout    = 6 * time.Second
	subtitleStableConnDuration  = 5 * time.Second

	// 长连续句（无句末停顿/长时间只有流式临时尾部）主动切块阈值：
	// 距上个优化/提交达到 soft 且出现短停顿（或纯静音 flush）即可切；
	// 达到 hard 则不再等待停顿强制切，保证 60s+ 连续语音也能渐进翻译。
	subtitleStreamChunkSoftDuration = 5 * time.Second
	subtitleStreamChunkHardDuration = 8 * time.Second
	subtitleStreamChunkSoftRunes    = 80
	subtitleStreamChunkHardRunes    = 180
	subtitleStreamChunkPauseHold    = 250 * time.Millisecond

	// 显示层软换行上限（仅影响悬浮窗/复制排版，不改变源文本与翻译输入）。
	subtitleDisplayWrapLatinRunes = 72
	subtitleDisplayWrapCJKRunes   = 36
)

// subtitleRetryBackoff 返回字幕模式第 attempt 次重连前的等待时间：
// 200ms -> 500ms -> 1s -> 2s -> 3s 封顶，无限重试。
func subtitleRetryBackoff(attempt int) time.Duration {
	switch {
	case attempt <= 1:
		return 200 * time.Millisecond
	case attempt == 2:
		return 500 * time.Millisecond
	case attempt == 3:
		return time.Second
	case attempt == 4:
		return 2 * time.Second
	default:
		return 3 * time.Second
	}
}

// tailWindow 返回 text 末尾最多 maxRunes 个 Unicode 字符。
// 从末尾反向解码，长文本下也只处理尾部窗口大小。
func tailWindow(text string, maxRunes int) string {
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

// provisionalTailFromStreaming 根据稳定文本（committed/segment）从流式累计
// 文本中提取仅用于显示的临时尾部；绝不修改稳定文本或进入翻译。
func provisionalTailFromStreaming(committed, segment, streaming string) string {
	if streaming == "" {
		return ""
	}
	full := mergeSegmentText(committed, segment)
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

// mergeSegmentText 将新一段文本 next 合并到已有文本 prev 后，检测
// prev 后缀与 next 前缀的重叠并去掉重复部分。按 rune 比较，避免切坏 UTF-8；
// 精确重叠失败时回退到归一化重叠匹配（覆盖大小写/空白/标点差异的回放）。
func mergeSegmentText(prev, next string) string {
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

// subtitleTextBuffer 维护完整字幕文本：
//   - segment 是当前服务端会话 results[0] 的最新累计文本，每次用整体替换；
//   - committed 是已经结束/轮换过的历史段合并结果。
//
// 显示/复制用的完整文本 = mergeSegmentText(committed, segment)，
// 跨段或重连重叠回放时通过前后缀去重避免重复。
type subtitleTextBuffer struct {
	committed string
	segment   string
}

func (b *subtitleTextBuffer) setSegment(text string) string {
	b.segment = text
	return b.full()
}

func (b *subtitleTextBuffer) full() string {
	return mergeSegmentText(b.committed, b.segment)
}

// commitSegment 把当前段合并进 committed 并清空 segment。
// override 非空时用 override 作为本段最终文本（来自短超时 FinishSession）。
// 若当前段此前已与 committed 后缀重叠，override 是对当前段的累计修正，
// 先剥离 committed 中旧的被重叠后缀再合并 override，避免标点修正导致重复。
func (b *subtitleTextBuffer) commitSegment(override string) string {
	seg := b.segment
	if override != "" {
		if seg != "" {
			if k, _ := overlapSuffixPrefix(b.committed, seg); k > 0 {
				base := trimSuffixRunes(b.committed, k)
				b.committed = mergeSegmentText(base, override)
				b.segment = ""
				return b.committed
			}
		}
		seg = override
	}
	if seg != "" {
		b.committed = mergeSegmentText(b.committed, seg)
	}
	b.segment = ""
	return b.committed
}

func (b *subtitleTextBuffer) reset() {
	b.committed = ""
	b.segment = ""
}

func (b *subtitleTextBuffer) segmentRunes() int {
	return utf8.RuneCountInString(b.segment)
}

// pickFinishSegmentText 从短超时 FinishSession 的返回文本中挑选当前段最终文本。
// FinishSession 可能把同一会话的多个累计终稿用换行拼接，取最后一条非空行；
// 如果看起来是累计修正则整体替换，否则按增量合并避免丢字。
func pickFinishSegmentText(current, raw string) string {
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
	return mergeSegmentText(current, latest)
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

// subtitleRotationPolicy 定义实时字幕长时运行的会话轮换阈值。
type subtitleRotationPolicy struct {
	MinInterval     time.Duration
	HardMaxDuration time.Duration
	SoftTextRunes   int
	HardTextRunes   int
}

var defaultSubtitleRotationPolicy = subtitleRotationPolicy{
	MinInterval:     60 * time.Second,
	HardMaxDuration: 120 * time.Second,
	SoftTextRunes:   160,
	HardTextRunes:   300,
}

type subtitleRotationInput struct {
	Elapsed      time.Duration
	SegmentRunes int
	GotFinal     bool
	SilenceHeld  bool
}

type subtitleRotationDecision struct {
	Rotate bool
	Reason string
}

func evaluateSubtitleRotation(in subtitleRotationInput, p subtitleRotationPolicy) subtitleRotationDecision {
	if in.Elapsed >= p.HardMaxDuration {
		return subtitleRotationDecision{Rotate: true, Reason: "hard-duration"}
	}
	if in.SegmentRunes >= p.HardTextRunes {
		return subtitleRotationDecision{Rotate: true, Reason: "hard-text"}
	}
	if in.Elapsed >= p.MinInterval && in.SegmentRunes >= p.SoftTextRunes && (in.GotFinal || in.SilenceHeld) {
		if in.GotFinal {
			return subtitleRotationDecision{Rotate: true, Reason: "soft-text-final"}
		}
		return subtitleRotationDecision{Rotate: true, Reason: "soft-text-silence"}
	}
	return subtitleRotationDecision{}
}

// subtitleStreamChunkPolicy 定义只有流式临时尾部增长、没有服务端优化结果时的
// 主动切块策略。稳定段文本仍由旧 rotation policy 优先处理。
type subtitleStreamChunkPolicy struct {
	SoftDuration time.Duration
	HardDuration time.Duration
	SoftRunes    int
	HardRunes    int
}

var defaultSubtitleStreamChunkPolicy = subtitleStreamChunkPolicy{
	SoftDuration: subtitleStreamChunkSoftDuration,
	HardDuration: subtitleStreamChunkHardDuration,
	SoftRunes:    subtitleStreamChunkSoftRunes,
	HardRunes:    subtitleStreamChunkHardRunes,
}

type subtitleStreamChunkInput struct {
	HasProvisional bool
	ProvisionalAge time.Duration
	PendingRunes   int
	SoftPauseHeld  bool
}

// evaluateSubtitleStreamChunk 判断当前是否应主动轮换以拿到服务端优化终稿：
//   - hard：存在 provisional 且达到硬时间/硬字符阈值（保证 60s+ 连续语音也有进展）；
//   - soft：存在 provisional 且达到软阈值，并检测到 250ms 短停顿（切点更干净）。
//
// 硬阈值优先于软停顿；没有 provisional 一律不切。
func evaluateSubtitleStreamChunk(in subtitleStreamChunkInput, p subtitleStreamChunkPolicy) subtitleRotationDecision {
	if !in.HasProvisional {
		return subtitleRotationDecision{}
	}
	if in.ProvisionalAge >= p.HardDuration || in.PendingRunes >= p.HardRunes {
		return subtitleRotationDecision{Rotate: true, Reason: "stream-chunk-hard"}
	}
	if (in.ProvisionalAge >= p.SoftDuration || in.PendingRunes >= p.SoftRunes) && in.SoftPauseHeld {
		return subtitleRotationDecision{Rotate: true, Reason: "stream-chunk-pause"}
	}
	return subtitleRotationDecision{}
}

const (
	subtitleSilenceEnterLevel = 0.02
	subtitleSilenceExitLevel  = 0.06
	subtitleSilenceHold       = 650 * time.Millisecond
	subtitleSilenceSoftHold   = subtitleStreamChunkPauseHold
)

// silenceTracker 用 pcmLevel 做滞回判断：低于 enter 进入静音，
// 高于 exit 才退出静音；连续静音达到 650ms 算旧版稳定静音点，达到 250ms
// 算流式切块用的短停顿。退出静音或整体重置时两者一起清零。
type silenceTracker struct {
	inSilence bool
	since     time.Time
	held      bool
	softHeld  bool
}

func (s *silenceTracker) update(level float64, now time.Time) {
	if !s.inSilence {
		if level <= subtitleSilenceEnterLevel {
			s.inSilence = true
			s.since = now
			s.held = false
			s.softHeld = false
		}
		return
	}
	if level >= subtitleSilenceExitLevel {
		s.inSilence = false
		s.held = false
		s.softHeld = false
		return
	}
	elapsed := now.Sub(s.since)
	if !s.softHeld && elapsed >= subtitleSilenceSoftHold {
		s.softHeld = true
	}
	if !s.held && elapsed >= subtitleSilenceHold {
		s.held = true
	}
}

func (s *silenceTracker) heldNow() bool {
	return s.inSilence && s.held
}

func (s *silenceTracker) softHeldNow() bool {
	return s.inSilence && s.softHeld
}

// subtitleSoftWrapPunct 判断显示软换行优先切分的标点。
func subtitleSoftWrapPunct(r rune) bool {
	switch r {
	case ',', '，', '、', ';', '；', ':', '：', '—', '–', '…',
		'.', '。', '!', '！', '?', '？':
		return true
	}
	return false
}

// subtitleDisplayWrapLimit 根据行内 CJK 字符占比选择显示行宽上限：
// 中文为主约 36 字，英文/其它约 72 字符。
func subtitleDisplayWrapLimit(line string) int {
	total, cjk := 0, 0
	for _, r := range line {
		if unicode.IsSpace(r) {
			continue
		}
		total++
		if unicode.Is(unicode.Han, r) {
			cjk++
		}
	}
	if total > 0 && cjk*3 >= total {
		return subtitleDisplayWrapCJKRunes
	}
	return subtitleDisplayWrapLatinRunes
}

// wrapSubtitleDisplayLine 把单行超长文本按显示上限软换行：
// 优先在靠后的软标点后切分，其次在空格处切分，最后才按 rune 硬切。
// 只可能省去换行边界处的单个空白字符，绝不删除/替换文字、数字或标点。
func wrapSubtitleDisplayLine(line string) []string {
	if line == "" {
		return []string{""}
	}
	runes := []rune(line)
	limit := subtitleDisplayWrapLimit(line)
	if len(runes) <= limit {
		return []string{line}
	}
	var out []string
	start := 0
	minPunctCut := limit / 3
	if minPunctCut < 1 {
		minPunctCut = 1
	}
	for start < len(runes) {
		if len(runes)-start <= limit {
			out = append(out, string(runes[start:]))
			break
		}
		windowEnd := start + limit
		emitEnd := -1
		nextStart := -1

		// 1) 靠后的软标点优先（避免每行开头很短的碎片）。
		bestPunct := -1
		for i := windowEnd - 1; i >= start; i-- {
			if subtitleSoftWrapPunct(runes[i]) {
				bestPunct = i
				break
			}
		}
		if bestPunct >= start && bestPunct+1-start >= minPunctCut {
			emitEnd = bestPunct + 1
			nextStart = emitEnd
		} else {
			// 2) 空格/词边界。
			bestSpace := -1
			for i := windowEnd - 1; i >= start; i-- {
				if unicode.IsSpace(runes[i]) {
					bestSpace = i
					break
				}
			}
			if bestSpace > start {
				emitEnd = bestSpace
				nextStart = bestSpace + 1
			} else {
				// 3) 硬切（rune 边界，UTF-8 安全）。
				emitEnd = windowEnd
				nextStart = windowEnd
			}
		}
		if emitEnd <= start {
			// 极端情况（行首就是可切字符）保证前进。
			emitEnd = windowEnd
			nextStart = windowEnd
		}
		// 标点切分/硬切后若紧跟单个空白，省去该空白避免下一行行首空格。
		if nextStart < len(runes) && unicode.IsSpace(runes[nextStart]) && nextStart == emitEnd {
			nextStart++
		}
		out = append(out, string(runes[start:emitEnd]))
		start = nextStart
	}
	return out
}

// wrapSubtitleDisplayText 对显示文本逐行软换行（保留原换行语义）。
func wrapSubtitleDisplayText(text string) string {
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, wrapSubtitleDisplayLine(line)...)
	}
	return strings.Join(out, "\n")
}

func subtitleReplayStart(boundary, oldest int64, replayFrames int) int64 {
	start := boundary - int64(replayFrames)
	if start < oldest {
		start = oldest
	}
	return start
}

// subtitleManager 管理字幕运行的启停与互斥；由 Engine.mu 串行化与听写模式的切换。
type subtitleManager struct {
	mu     sync.Mutex
	run    *subtitleRun
	active bool
}

// isBusy 表示字幕正在运行或正在清理旧会话，听写模式需要避让。
func (m *subtitleManager) isBusy() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.run != nil || m.active
}

func (m *subtitleManager) deactivate(r *subtitleRun) {
	m.mu.Lock()
	if m.run == r {
		m.active = false
	}
	m.mu.Unlock()
}

// finishRun 清理运行引用；返回 true 表示此前仍处于 active 状态（异常退出需要复位托盘）。
func (m *subtitleManager) finishRun(r *subtitleRun) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.run != r {
		return false
	}
	wasActive := m.active
	m.run = nil
	m.active = false
	return wasActive
}

// toggle 在 Engine.mu 持有时调用。active 时停止，否则启动。
func (m *subtitleManager) toggle(eng *Engine) {
	m.mu.Lock()
	if m.active {
		m.active = false
		run := m.run
		m.mu.Unlock()
		if run != nil {
			run.requestStop(subtitleStatusStopped, tray.OverlayPreparing)
		}
		return
	}
	old := m.run
	if old != nil {
		// 上一轮已停止但仍在短超时收尾：强制中止并等它释放共享 client。
		old.forceAbort()
	}
	m.mu.Unlock()

	if old != nil {
		<-old.done
	}

	m.mu.Lock()
	if m.active || m.run != nil {
		m.mu.Unlock()
		return
	}
	run := newSubtitleRun(eng)
	m.run = run
	m.active = true
	m.mu.Unlock()
	run.start()
}

func (eng *Engine) onSubtitleToggle() {
	eng.mu.Lock()
	if eng.state != stateIdle || eng.sess != nil {
		// 听写进行中忽略字幕开关；听写的托盘 recording 状态保持不变。
		eng.mu.Unlock()
		return
	}
	eng.subtitle.toggle(eng)
	eng.mu.Unlock()
}

type subtitleRun struct {
	eng *Engine

	ctx        context.Context
	cancel     context.CancelFunc
	stopCtx    context.Context
	stopCancel context.CancelFunc

	captureCtx     context.Context
	captureCancel  context.CancelFunc
	captureDone    chan struct{}
	captureStarted atomic.Bool

	hist *frameHistory

	stopCh   chan struct{}
	stopOnce sync.Once
	stopAt   atomic.Int64
	done     chan struct{}

	dropped       atomic.Uint64
	captureFailed atomic.Bool

	mu               sync.Mutex
	text             subtitleTextBuffer
	provisional      string    // 仅显示的流式临时尾部；绝不进入 r.text 或翻译缓存
	provisionalSince time.Time // 当前 provisional 从空变为非空的起点，供主动切块计时
	silence          silenceTracker
	stopping         bool
	status           string
	level            tray.OverlayLevel

	// baseStatus/baseLevel 是当前会话真实状态；notice* 是短时警告（系统/程序回退），
	// 显示时 notice 优先，到期后只恢复到最新的 base 状态，避免被轮换/重连吞掉或恢复出旧警告。
	baseStatus  string
	baseLevel   tray.OverlayLevel
	noticeSeq   uint64
	noticeText  string
	noticeLevel tray.OverlayLevel

	// displayMu 串行化悬浮窗/托盘字幕推送：ASR 更新与翻译异步回调
	// 都从最新状态刷新显示，避免旧译文或旧文本覆盖新字幕。
	displayMu  sync.Mutex
	translator *subtitleTranslation // 仅在开启自动翻译时创建；受 mu 保护
}

func newSubtitleRun(eng *Engine) *subtitleRun {
	ctx, cancel := context.WithCancel(context.Background())
	stopCtx, stopCancel := context.WithCancel(ctx)
	captureCtx, captureCancel := context.WithCancel(context.Background())
	return &subtitleRun{
		eng:           eng,
		ctx:           ctx,
		cancel:        cancel,
		stopCtx:       stopCtx,
		stopCancel:    stopCancel,
		captureCtx:    captureCtx,
		captureCancel: captureCancel,
		captureDone:   make(chan struct{}),
		hist:          newFrameHistory(),
		stopCh:        make(chan struct{}),
		done:          make(chan struct{}),
		status:        subtitleStatusListening,
		level:         tray.OverlayRecording,
		baseStatus:    subtitleStatusListening,
		baseLevel:     tray.OverlayRecording,
	}
}

// initTranslation 在字幕开始时读取一次配置；关闭时完全不创建客户端。
func (r *subtitleRun) initTranslation() {
	cfg, err := store.LoadSubtitleConfig()
	if err != nil {
		log.Printf("[SUB][TRANS] load config failed: %v", err)
		return
	}
	opts := defaultSubtitleTranslateOptions()
	if cfg.Lines >= store.SubtitleMinLines && cfg.Lines <= store.SubtitleMaxLines {
		// 翻译活跃窗口 = 当前显示行数 + 1 行进入缓冲，避免 10 行模式下可见旧行不翻译。
		opts.activeLines = cfg.Lines + 1
	}
	tr := newSubtitleTranslationIfEnabled(
		r.stopCtx,
		cfg.TranslateToChinese,
		subtitleNewTranslateClient,
		r.onTranslationUpdate,
		opts,
	)
	if tr == nil {
		return
	}
	r.mu.Lock()
	r.translator = tr
	r.mu.Unlock()
	log.Printf("[SUB][TRANS] enabled translate-to-chinese")
}

func (r *subtitleRun) start() {
	r.initTranslation()
	app := r.eng.app
	app.SetSubtitleFullText("")
	app.ShowSubtitleOverlay(subtitleStatusListening, "", tray.OverlayRecording)
	app.SetSubtitleActive(true)
	go r.run()
}

func (r *subtitleRun) onTranslationUpdate() {
	r.refreshDisplay()
}

func (r *subtitleRun) cancelTranslationInFlight() {
	r.mu.Lock()
	tr := r.translator
	r.mu.Unlock()
	if tr != nil {
		tr.CancelInFlight()
	}
}

func (r *subtitleRun) stopRequested() bool {
	select {
	case <-r.stopCh:
		return true
	default:
		return false
	}
}

func (r *subtitleRun) forceAbort() {
	r.cancel()
	r.captureCancel()
}

// requestStop 立即更新界面为停止状态并通知采集/重连/会话循环退出。
// 若当前仍连接，会话循环会短超时 FinishSession 收尾后退出；若在重连则直接取消。
func (r *subtitleRun) requestStop(status string, level tray.OverlayLevel) {
	r.stopOnce.Do(func() {
		r.stopAt.Store(time.Now().UnixNano())
		r.mu.Lock()
		r.stopping = true
		r.noticeSeq++
		r.noticeText = ""
		r.noticeLevel = 0
		r.baseStatus = status
		r.baseLevel = level
		r.status = status
		r.level = level
		// 停止时保留当前最优显示文本（已翻译部分 + 未翻译 fallback + 临时尾部）供复制/显示。
		full := r.displayTextLocked()
		translator := r.translator
		r.mu.Unlock()
		if translator != nil {
			translator.Stop()
		}

		r.captureCancel()
		close(r.stopCh)
		r.stopCancel()

		app := r.eng.app
		stopSubtitleUI(
			app.SetOverlayAudioLevel,
			app.SetSubtitleFullText,
			app.UpdateSubtitleOverlay,
			app.HideSubtitleOverlay,
			app.SetSubtitleActive,
			full, status, level,
		)
	})
}

// stopSubtitleUI 统一停止时的 UI 收尾顺序：电平归零、保留完整字幕、
// 更新状态正文后隐藏悬浮窗并复位托盘状态。
func stopSubtitleUI(
	setLevel func(float64),
	setFullText func(string),
	updateOverlay func(string, string, tray.OverlayLevel),
	hideOverlay func(),
	setActive func(bool),
	full, status string, level tray.OverlayLevel,
) {
	setLevel(0)
	setFullText(full)
	updateOverlay(status, tailWindow(full, subtitleTailRunes), level)
	hideOverlay()
	setActive(false)
}

func (r *subtitleRun) setStatusIfNotStopping(status string, level tray.OverlayLevel) {
	r.mu.Lock()
	if r.stopping {
		r.mu.Unlock()
		return
	}
	r.baseStatus = status
	r.baseLevel = level
	effStatus, effLevel := status, level
	if r.noticeText != "" {
		effStatus, effLevel = r.noticeText, r.noticeLevel
	}
	if r.status == effStatus && r.level == effLevel {
		r.mu.Unlock()
		return
	}
	r.status = effStatus
	r.level = effLevel
	r.mu.Unlock()
	r.eng.app.SetSubtitleStatus(effStatus, effLevel)
}

var subtitleFallbackNoticeDuration = 2500 * time.Millisecond

// notifyAudioFallback 显示短时警告（回退到系统声音/麦克风等），不改变 base 状态。
// 轮换、重连或新的优化结果更新 base 时不会提前覆盖该警告；到期仅清除序号匹配的通知。
func (r *subtitleRun) notifyAudioFallback(text string) {
	if text == "" {
		text = subtitleStatusSystemFallback
	}
	r.mu.Lock()
	if r.stopping {
		r.mu.Unlock()
		return
	}
	r.noticeSeq++
	seq := r.noticeSeq
	r.noticeText = text
	r.noticeLevel = tray.OverlayWarning
	r.status = text
	r.level = tray.OverlayWarning
	r.mu.Unlock()
	r.eng.app.SetSubtitleStatus(text, tray.OverlayWarning)

	go func() {
		d := subtitleFallbackNoticeDuration
		if d <= 0 {
			d = 2500 * time.Millisecond
		}
		if !sleepCtx(r.stopCtx, d) {
			return
		}
		r.mu.Lock()
		if r.stopping || r.noticeSeq != seq || r.noticeText == "" {
			r.mu.Unlock()
			return
		}
		r.noticeText = ""
		r.noticeLevel = 0
		restoreStatus, restoreLevel := r.baseStatus, r.baseLevel
		if restoreStatus == "" {
			restoreStatus = subtitleStatusListening
			restoreLevel = tray.OverlayRecording
		}
		r.status = restoreStatus
		r.level = restoreLevel
		r.mu.Unlock()
		r.eng.app.SetSubtitleStatus(restoreStatus, restoreLevel)
	}()
}

func (r *subtitleRun) notifySystemAudioFallback() {
	r.notifyAudioFallback(subtitleStatusSystemFallback)
}

func (r *subtitleRun) resetSilenceForSourceSwitch() {
	r.mu.Lock()
	r.silence = silenceTracker{}
	r.mu.Unlock()
}

func (r *subtitleRun) pushDisplay(full string) {
	app := r.eng.app
	app.SetSubtitleFullText(full)
	app.SetSubtitleText(tailWindow(full, subtitleTailRunes))
}

// displayTextLocked 组合稳定行（已翻译优先）与仅显示的流式临时尾部，并仅对显示副本做
// 长句软换行（翻译输入/缓存键/源文本不受影响）。调用方需持有 r.mu。
func (r *subtitleRun) displayTextLocked() string {
	var stable string
	if r.translator != nil {
		stable = r.translator.Display()
	} else {
		stable = formatSubtitleLines(r.text.full())
	}
	provisional := formatSubtitleLines(r.provisional)
	var display string
	switch {
	case stable == "":
		display = provisional
	case provisional == "":
		display = stable
	default:
		display = stable + "\n" + provisional
	}
	return wrapSubtitleDisplayText(display)
}

// refreshDisplay 从最新源文本/译文缓存/临时尾部刷新悬浮窗与“复制全部字幕”。
func (r *subtitleRun) refreshDisplay() {
	r.displayMu.Lock()
	defer r.displayMu.Unlock()
	r.mu.Lock()
	full := r.displayTextLocked()
	r.mu.Unlock()
	r.pushDisplay(full)
}

// applyStreamingResult 仅更新临时显示尾部，不修改稳定源缓冲/翻译/gotFinal。
// provisional 从空变非空时记录起始时间；非空持续更新保持起点；变空则清零。
func (r *subtitleRun) applyStreamingResult(text string) {
	r.mu.Lock()
	provisional := provisionalTailFromStreaming(r.text.committed, r.text.segment, text)
	if provisional == r.provisional {
		r.mu.Unlock()
		return
	}
	now := time.Now()
	if provisional == "" {
		r.provisionalSince = time.Time{}
	} else if r.provisional == "" {
		r.provisionalSince = now
	}
	r.provisional = provisional
	r.mu.Unlock()
	r.refreshDisplay()
}

// applyOptimizedSegmentResult 仅接收服务端优化后的整句结果（非流式优化结果或终稿），
// 用整体替换源缓冲并刷新分行显示/翻译；StreamingTail 作为仅显示的临时尾部。
func (r *subtitleRun) applyOptimizedSegmentResult(text, streamingTail string) {
	r.mu.Lock()
	full := r.text.setSegment(text)
	r.provisional = strings.TrimSpace(streamingTail)
	if r.provisional != "" {
		r.provisionalSince = time.Now()
	} else {
		r.provisionalSince = time.Time{}
	}
	if r.translator != nil {
		r.translator.UpdateOptimized(full)
	}
	r.mu.Unlock()
	r.refreshDisplay()
	r.setStatusIfNotStopping(subtitleStatusListening, tray.OverlayRecording)
}

// commitSegment 将当前会话文本合并进完整字幕，返回更新后的完整文本。
// override 为空时使用当前段文本；提交后清除仅显示的流式临时尾部。
func (r *subtitleRun) commitSegment(override string) string {
	r.mu.Lock()
	r.provisional = ""
	r.provisionalSince = time.Time{}
	full := r.text.commitSegment(override)
	if r.translator != nil {
		r.translator.UpdateOptimized(full)
	}
	r.mu.Unlock()
	r.refreshDisplay()
	return full
}

func (r *subtitleRun) clearProvisional() {
	r.mu.Lock()
	r.provisional = ""
	r.provisionalSince = time.Time{}
	r.mu.Unlock()
}

func (r *subtitleRun) currentSegment() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.text.segment
}

func (r *subtitleRun) currentProvisional() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.provisional
}

// finishCommitText 计算 FinishSession/轮换收尾要提交的当前段文本：
// FinishSession 失败/返回空时用临时流式尾部兜底，避免丢弃已显示内容。
func (r *subtitleRun) finishCommitText(res string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	current := r.text.segment
	latest := pickFinishSegmentText(current, res)
	if strings.TrimSpace(res) == "" {
		if prov := strings.TrimSpace(r.provisional); prov != "" {
			latest = mergeSegmentText(current, prov)
		}
	}
	return latest
}

func (r *subtitleRun) shouldRotate(now time.Time, sessionStart time.Time, gotFinal bool) (bool, string) {
	r.mu.Lock()
	segRunes := r.text.segmentRunes()
	silenceHeld := r.silence.heldNow()
	r.mu.Unlock()
	decision := evaluateSubtitleRotation(subtitleRotationInput{
		Elapsed:      now.Sub(sessionStart),
		SegmentRunes: segRunes,
		GotFinal:     gotFinal,
		SilenceHeld:  silenceHeld,
	}, defaultSubtitleRotationPolicy)
	return decision.Rotate, decision.Reason
}

// shouldStreamChunk 判断是否因长时间只有流式临时尾部而主动切块：
// pendingRunes = 当前稳定段 rune 数 + provisional rune 数；provisional 为空或
// 尚未记录起点时不触发。
func (r *subtitleRun) shouldStreamChunk(now time.Time) (bool, string) {
	r.mu.Lock()
	hasProvisional := r.provisional != ""
	since := r.provisionalSince
	pendingRunes := r.text.segmentRunes() + utf8.RuneCountInString(r.provisional)
	softPauseHeld := r.silence.softHeldNow()
	r.mu.Unlock()
	if !hasProvisional || since.IsZero() {
		return false, ""
	}
	age := now.Sub(since)
	if age < 0 {
		age = 0
	}
	decision := evaluateSubtitleStreamChunk(subtitleStreamChunkInput{
		HasProvisional: hasProvisional,
		ProvisionalAge: age,
		PendingRunes:   pendingRunes,
		SoftPauseHeld:  softPauseHeld,
	}, defaultSubtitleStreamChunkPolicy)
	return decision.Rotate, decision.Reason
}

// shouldRotateSession 统一会话轮换判定：停止/回放期间不切；旧 60/120s 轮换策略
// 优先，其次才是流式临时尾部主动切块。
func (r *subtitleRun) shouldRotateSession(now time.Time, cs *subtitleConnState) (bool, string) {
	if cs.replaying || r.stopRequested() {
		return false, ""
	}
	if rotate, reason := r.shouldRotate(now, cs.connectedSince, cs.gotFinal); rotate {
		return true, reason
	}
	return r.shouldStreamChunk(now)
}

func (r *subtitleRun) run() {
	defer r.finalize()
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("[SUB][PANIC] %v", rec)
			r.eng.app.SetOverlayAudioLevel(0)
			r.eng.app.SetSubtitleActive(false)
		}
	}()
	r.loop()
}

func (r *subtitleRun) finalize() {
	defer close(r.done)
	if r.cancel != nil {
		r.cancel()
	}
	if r.captureCancel != nil {
		r.captureCancel()
	}
	r.mu.Lock()
	translator := r.translator
	r.mu.Unlock()
	if translator != nil {
		translator.Stop()
	}
	if r.captureStarted.Load() {
		<-r.captureDone
	}
	if translator != nil {
		// 等待后台翻译 goroutine 退出，防止停止/强制中止/退出时泄漏。
		translator.Close()
	}
	app := r.eng.app
	app.SetOverlayAudioLevel(0)
	app.HideSubtitleOverlay()
	r.eng.client.Reset()
	wasActive := r.eng.subtitle.finishRun(r)
	if wasActive {
		app.SetSubtitleActive(false)
	}
	r.eng.prewarm()
}

type subtitleFallbackNotifyKey struct{}
type subtitleSourceSwitchKey struct{}

var (
	subtitleCaptureSystemFn    = mic.CaptureSystemRecord
	subtitleCaptureDeviceFn    = mic.CaptureRecordDevice
	subtitleCaptureProcessFn   = mic.CaptureProcessRecord
	subtitleResolveProcessFn   = mic.ResolveAudioProcess
	subtitleWaitProcessExitFn  = mic.WaitProcessExit
	subtitleProcessSupportedFn = mic.IsProcessLoopbackSupported
	subtitleLoadAudioConfigFn  = store.LoadSubtitleAudioConfig
)

func notifySubtitleFallback(ctx context.Context, text string) {
	if notify, ok := ctx.Value(subtitleFallbackNotifyKey{}).(func(string)); ok && notify != nil {
		notify(text)
	}
}

func notifySubtitleSourceSwitch(ctx context.Context) {
	if fn, ok := ctx.Value(subtitleSourceSwitchKey{}).(func()); ok && fn != nil {
		fn()
	}
}

// captureSubtitleSystemWithMicFallback 采集系统声音；失败且非 context 取消时
// 显示警告并回退到默认麦克风继续采集。
func captureSubtitleSystemWithMicFallback(ctx context.Context, cb func([]byte) error) error {
	err := subtitleCaptureSystemFn(ctx, sampleRate, channels, frameDuration, cb)
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	log.Printf("[SUB][AUDIO] system capture failed: %v, fallback mic", err)
	notifySubtitleFallback(ctx, subtitleStatusSystemFallback)
	notifySubtitleSourceSwitch(ctx)
	return subtitleCaptureDeviceFn(ctx, sampleRate, channels, frameDuration, mic.DefaultDeviceID, cb)
}

// captureSubtitleProcessSource 采集保存的指定程序根进程树；启动前先校验支持与
// 进程解析，失败回退系统声音（系统声音失败再走现有麦克风回退）。运行期间通过
// WaitProcessExit 监控目标退出，退出后取消本次进程采集并无缝切换系统回环；
// 这些都发生在同一采集 goroutine 内，不重启 encode/history，也不置 captureFailed。
func captureSubtitleProcessSource(ctx context.Context, cfg store.SubtitleAudioConfig, cb func([]byte) error) error {
	if !subtitleProcessSupportedFn() {
		log.Printf("[SUB][AUDIO] process loopback unsupported, path=%q fallback=system reason=unsupported", cfg.ProcessPath)
		notifySubtitleFallback(ctx, subtitleStatusProcessUnsupported)
		notifySubtitleSourceSwitch(ctx)
		return captureSubtitleSystemWithMicFallback(ctx, cb)
	}
	target, ok, err := subtitleResolveProcessFn(cfg.ProcessPath, cfg.ProcessPID, cfg.ProcessStartTime)
	if err != nil {
		log.Printf("[SUB][AUDIO] resolve target process failed path=%q pid=%d: %v", cfg.ProcessPath, cfg.ProcessPID, err)
		ok = false
	}
	if !ok || target.RootPID == 0 {
		log.Printf("[SUB][AUDIO] target process not found path=%q pid=%d, fallback=system reason=not-found", cfg.ProcessPath, cfg.ProcessPID)
		notifySubtitleFallback(ctx, subtitleStatusProcessNotFound)
		notifySubtitleSourceSwitch(ctx)
		return captureSubtitleSystemWithMicFallback(ctx, cb)
	}
	log.Printf("[SUB][AUDIO] source=process path=%q resolvedPID=%d name=%q active=%v", cfg.ProcessPath, target.RootPID, target.Name, target.Active)

	pctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var exited atomic.Bool
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		werr := subtitleWaitProcessExitFn(pctx, target.RootPID)
		if errors.Is(werr, mic.ErrTargetProcessExited) {
			exited.Store(true)
			cancel()
			return
		}
		if werr != nil && pctx.Err() == nil {
			log.Printf("[SUB][AUDIO] wait target process exit pid=%d failed: %v", target.RootPID, werr)
		}
	}()

	capErr := subtitleCaptureProcessFn(pctx, target.RootPID, sampleRate, channels, frameDuration, cb)
	cancel()
	<-watcherDone

	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if exited.Load() || errors.Is(capErr, mic.ErrTargetProcessExited) {
		log.Printf("[SUB][AUDIO] target process exited pid=%d, fallback=system", target.RootPID)
		notifySubtitleFallback(ctx, subtitleStatusProcessExited)
		notifySubtitleSourceSwitch(ctx)
		return captureSubtitleSystemWithMicFallback(ctx, cb)
	}
	if capErr == nil {
		return nil
	}
	if errors.Is(capErr, context.Canceled) || errors.Is(capErr, context.DeadlineExceeded) {
		return capErr
	}
	log.Printf("[SUB][AUDIO] process capture failed pid=%d: %v, fallback=system reason=capture-error", target.RootPID, capErr)
	notifySubtitleFallback(ctx, subtitleStatusProcessFailure)
	notifySubtitleSourceSwitch(ctx)
	return captureSubtitleSystemWithMicFallback(ctx, cb)
}

// captureSubtitleSource 根据字幕输入源配置选择麦克风、指定程序或系统声音（默认）。
// 系统声音采集失败且非 context 取消时，自动回退到默认麦克风继续采集；
// 指定程序不可用/未运行/退出/采集失败时回退系统声音，再失败才走麦克风回退。
func captureSubtitleSource(ctx context.Context, cfg store.SubtitleAudioConfig, cb func([]byte) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch cfg.Source {
	case store.AudioSourceMic:
		return subtitleCaptureDeviceFn(ctx, sampleRate, channels, frameDuration, cfg.DeviceID, cb)
	case store.AudioSourceProcess:
		return captureSubtitleProcessSource(ctx, cfg, cb)
	default:
		return captureSubtitleSystemWithMicFallback(ctx, cb)
	}
}

func (r *subtitleRun) captureLoop(enc *asr.OpusEncoder) {
	defer func() {
		enc.Close()
		close(r.captureDone)
		r.eng.app.SetOverlayAudioLevel(0)
	}()

	cfg, srcErr := subtitleLoadAudioConfigFn()
	if srcErr != nil {
		log.Printf("[SUB][AUDIO] load subtitle audio config failed: %v, default system", srcErr)
		cfg = store.SubtitleAudioConfig{Source: store.AudioSourceSystem, DeviceID: mic.DefaultDeviceID}
	}
	switch cfg.Source {
	case store.AudioSourceMic:
		log.Printf("[SUB][AUDIO] source=mic device=%d", cfg.DeviceID)
	case store.AudioSourceProcess:
		log.Printf("[SUB][AUDIO] source=process path=%q pid=%d start=%d", cfg.ProcessPath, cfg.ProcessPID, cfg.ProcessStartTime)
	default:
		log.Printf("[SUB][AUDIO] source=system")
	}

	startMs := time.Now().UnixMilli()
	var frameIdx int64
	var level float64
	fallbackCtx := context.WithValue(r.captureCtx, subtitleFallbackNotifyKey{}, r.notifyAudioFallback)
	fallbackCtx = context.WithValue(fallbackCtx, subtitleSourceSwitchKey{}, r.resetSilenceForSourceSwitch)
	err := captureSubtitleSource(fallbackCtx, cfg, func(pcm []byte) error {
		select {
		case <-r.captureCtx.Done():
			return context.Canceled
		default:
		}
		raw := pcmLevel(pcm)
		if raw > level {
			level = level*0.35 + raw*0.65
		} else {
			level = level*0.8 + raw*0.2
		}
		r.eng.app.SetOverlayAudioLevel(level)

		now := time.Now()
		r.mu.Lock()
		r.silence.update(raw, now)
		r.mu.Unlock()

		opusData, encErr := enc.Encode(pcm)
		if encErr != nil {
			return nil
		}
		ts := startMs + frameIdx*int64(frameDuration)
		frameIdx++
		if r.hist.add(opusData, ts) {
			r.dropped.Add(1)
		}
		return nil
	})
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		log.Printf("[SUB][AUDIO] capture error: %v", err)
		if r.stopRequested() || r.ctx.Err() != nil {
			return
		}
		r.captureFailed.Store(true)
		r.eng.subtitle.deactivate(r)
		r.requestStop(subtitleStatusMicError, tray.OverlayError)
	}
	log.Printf("[SUB][MIC] capture stopped frames=%d dropped=%d", frameIdx, r.dropped.Load())
}

func (r *subtitleRun) finishSession() (string, error) {
	ctx, cancel := context.WithTimeout(r.ctx, subtitleFinishTimeout)
	defer cancel()
	start := time.Now()
	res, err := r.eng.client.FinishSession(ctx)
	log.Printf("[SUB][FINISH] done in %dms err=%v", time.Since(start).Milliseconds(), err)
	return res, err
}

func (r *subtitleRun) loop() {
	if r.ctx.Err() != nil || r.stopRequested() {
		return
	}
	enc, err := asr.NewOpusEncoder(sampleRate, channels, frameDuration)
	if err != nil {
		log.Printf("[SUB] encoder init failed: %v", err)
		r.mu.Lock()
		r.stopping = true
		r.noticeSeq++
		r.noticeText = ""
		r.noticeLevel = 0
		r.baseStatus = subtitleStatusInitError
		r.baseLevel = tray.OverlayError
		r.status = subtitleStatusInitError
		r.level = tray.OverlayError
		r.mu.Unlock()
		r.eng.subtitle.deactivate(r)
		r.eng.app.SetOverlayAudioLevel(0)
		r.eng.app.UpdateSubtitleOverlay(subtitleStatusInitError, "音频编码不可用", tray.OverlayError)
		r.eng.app.SetSubtitleActive(false)
		return
	}
	r.captureStarted.Store(true)
	go r.captureLoop(enc)

	attempt := 0
	nextStart := int64(-1)
	for {
		if r.ctx.Err() != nil || r.stopRequested() {
			return
		}

		// 建连：字幕模式网络失败无限重试，采集与历史缓存不中断。
		for {
			if r.ctx.Err() != nil || r.stopRequested() {
				return
			}
			err := r.eng.client.StartSession(r.stopCtx)
			if err == nil {
				break
			}
			if r.ctx.Err() != nil || r.stopRequested() || r.stopCtx.Err() != nil {
				return
			}
			log.Printf("[SUB][CONN] StartSession failed: %v", err)
			r.setStatusIfNotStopping(subtitleStatusReconnecting, tray.OverlayRecording)
			attempt++
			backoff := subtitleRetryBackoff(attempt)
			log.Printf("[SUB][RETRY] attempt %d wait %dms: %v", attempt, backoff.Milliseconds(), err)
			r.eng.client.Reset()
			r.eng.prewarm()
			if !sleepCtx(r.stopCtx, backoff) {
				return
			}
		}

		if r.stopRequested() || r.ctx.Err() != nil {
			return
		}
		if r.captureFailed.Load() {
			r.eng.subtitle.deactivate(r)
			r.requestStop(subtitleStatusMicError, tray.OverlayError)
			return
		}

		oldest, next := r.hist.bounds()
		cursor := nextStart
		if cursor < 0 {
			cursor = oldest
		}
		if cursor < oldest {
			cursor = oldest
		}
		nextStart = -1
		cs := &subtitleConnState{
			cursor:         cursor,
			firstOnConn:    true,
			connectedSince: time.Now(),
			replayUntil:    next,
			replaying:      cursor < next,
		}
		r.setStatusIfNotStopping(subtitleStatusListening, tray.OverlayRecording)
		log.Printf("[SUB][CONN] Session ready, pendingFrames=%d", next-cursor)

		switch r.runConnected(cs) {
		case subtitleExitFinish:
			res, ferr := r.finishSession()
			if ferr != nil {
				log.Printf("[SUB][FINISH] error: %v", ferr)
			}
			latest := r.finishCommitText(res)
			r.commitSegment(latest)
			return

		case subtitleExitRotate:
			// 轮换时取消在途旧请求，但保留已完成句译文缓存供新段续接。
			r.cancelTranslationInFlight()
			boundary := cs.cursor
			res, ferr := r.finishSession()
			if ferr != nil {
				log.Printf("[SUB][ROTATE] finish error: %v", ferr)
			}
			latest := r.finishCommitText(res)
			r.commitSegment(latest)
			oldest := r.hist.oldest()
			startAt := subtitleReplayStart(boundary, oldest, subtitleReplayFrames)
			nextStart = startAt
			attempt = 0
			log.Printf("[SUB][ROTATE] committed, nextStart=%d replay=%d", startAt, boundary-startAt)
			r.eng.prewarm()
			continue

		case subtitleExitReconnect:
			if cs.gotResult || time.Since(cs.connectedSince) >= subtitleStableConnDuration {
				attempt = 0
			}
			// 重连取消在途翻译请求；源文本缓冲与已完成句译文缓存保留。
			r.cancelTranslationInFlight()
			boundary := cs.cursor
			r.clearProvisional()
			r.commitSegment("")
			oldest := r.hist.oldest()
			nextStart = subtitleReplayStart(boundary, oldest, subtitleReplayFrames)
			if r.stopRequested() || r.ctx.Err() != nil {
				return
			}
			r.setStatusIfNotStopping(subtitleStatusReconnecting, tray.OverlayRecording)
			attempt++
			backoff := subtitleRetryBackoff(attempt)
			log.Printf("[SUB][RETRY] reconnect attempt %d wait %dms: %v", attempt, backoff.Milliseconds(), cs.lastErr)
			r.eng.client.Reset()
			r.eng.prewarm()
			if !sleepCtx(r.stopCtx, backoff) {
				return
			}

		case subtitleExitAbort:
			return
		}
	}
}

type subtitleConnState struct {
	cursor         int64
	firstOnConn    bool
	connectedSince time.Time
	gotResult      bool
	gotFinal       bool
	replayUntil    int64
	replaying      bool
	lastErr        error
}

type subtitleExit int

const (
	subtitleExitFinish subtitleExit = iota
	subtitleExitRotate
	subtitleExitReconnect
	subtitleExitAbort
)

func (r *subtitleRun) handleResult(cs *subtitleConnState, res asr.ASRResult) bool {
	switch res.Type {
	case asr.RespInterimResult, asr.RespFinalResult:
		if res.Text == "" {
			return false
		}
		cs.gotResult = true
		// 实时字幕稳定行只由服务端优化后的整句（extra.nonstream_result 或终稿）驱动；
		// 普通流式中间态仅生成底部临时尾部，绝不进入稳定缓冲/翻译或标记 gotFinal。
		if !res.Optimized && res.Type != asr.RespFinalResult {
			r.applyStreamingResult(res.Text)
			return false
		}
		cs.gotFinal = true
		r.applyOptimizedSegmentResult(res.Text, res.StreamingTail)
	case asr.RespError:
		log.Printf("[SUB][ERR] %s", res.Error)
		cs.lastErr = errors.New(res.Error)
		return true
	}
	return false
}

func (r *subtitleRun) handlePendingResult(cs *subtitleConnState) bool {
	if res, ok := tryClientResult(r.eng.client); ok {
		return r.handleResult(cs, res)
	}
	return false
}

func (r *subtitleRun) runConnected(cs *subtitleConnState) subtitleExit {
	var blockedSince time.Time
	for {
		if r.ctx.Err() != nil {
			return subtitleExitAbort
		}

		for {
			oldest, next := r.hist.bounds()
			if cs.cursor < oldest {
				cs.cursor = oldest
			}
			if cs.cursor >= next {
				break
			}
			f, ok := r.hist.get(cs.cursor)
			if !ok {
				cs.cursor = r.hist.oldest()
				continue
			}
			state := sami.FrameStateMiddle
			if cs.firstOnConn {
				state = sami.FrameStateFirst
				cs.firstOnConn = false
			}
			if err := r.eng.client.SendOpusFrame(f.data, state, f.ts); err != nil {
				if errors.Is(err, asr.ErrSendQueueFull) {
					if blockedSince.IsZero() {
						blockedSince = time.Now()
					}
					if time.Since(blockedSince) > subtitleSendStallTimeout {
						cs.lastErr = fmt.Errorf("send queue stalled: %w", err)
						return subtitleExitReconnect
					}
					if r.handlePendingResult(cs) {
						return subtitleExitReconnect
					}
					if r.stopRequested() {
						return subtitleExitFinish
					}
					if r.ctx.Err() != nil {
						return subtitleExitAbort
					}
					if !sleepCtx(r.ctx, 2*time.Millisecond) {
						return subtitleExitAbort
					}
					continue
				}
				if r.ctx.Err() == nil {
					log.Printf("[SUB][SEND] error: %v", err)
				}
				cs.lastErr = err
				return subtitleExitReconnect
			}
			blockedSince = time.Time{}
			cs.cursor++

			if r.handlePendingResult(cs) {
				return subtitleExitReconnect
			}
			if cs.replaying {
				if cs.cursor >= cs.replayUntil {
					cs.replaying = false
				} else if !sleepCtx(r.ctx, subtitleReplayFrameInterval) {
					return subtitleExitAbort
				}
			}
		}

		if r.stopRequested() {
			if r.captureFinished() && cs.cursor >= r.hist.next() {
				return subtitleExitFinish
			}
		} else if !cs.replaying {
			if rotate, reason := r.shouldRotateSession(time.Now(), cs); rotate {
				log.Printf("[SUB][ROTATE] trigger=%s", reason)
				return subtitleExitRotate
			}
		}

		var captureCh <-chan struct{}
		if !r.captureFinished() {
			captureCh = r.captureDone
		}
		var stopCh <-chan struct{}
		if !r.stopRequested() {
			stopCh = r.stopCh
		}
		select {
		case <-r.ctx.Done():
			return subtitleExitAbort
		case <-stopCh:
		case <-captureCh:
		case <-r.hist.notify:
		case res, ok := <-r.eng.client.Results():
			if !ok {
				cs.lastErr = errors.New("results channel closed")
				return subtitleExitReconnect
			}
			if r.handleResult(cs, res) {
				return subtitleExitReconnect
			}
		}
	}
}

func (r *subtitleRun) captureFinished() bool {
	select {
	case <-r.captureDone:
		return true
	default:
		return false
	}
}

func (r *subtitleRun) stopTime() time.Time {
	if ns := r.stopAt.Load(); ns != 0 {
		return time.Unix(0, ns)
	}
	return time.Now()
}
