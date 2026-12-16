package main

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"online_asr_go/translate"
)

const (
	subtitleTranslateDebounce    = 900 * time.Millisecond
	subtitleTranslateTimeout     = 6 * time.Second
	subtitleTranslateRetryBase   = time.Second
	subtitleTranslateRetryMax    = 4 * time.Second
	subtitleTranslateMaxAttempts = 4

	// 默认活跃窗口保留最近 5 行（默认显示 4 行 + 1 行进入缓冲）；
	// 运行时按字幕设置行数 + 1 调整，只有窗口内的句子会被调度翻译，
	// 滚出窗口的缓存/失败状态会被清理。
	subtitleTranslateActiveLines = 5

	// 中文字符占非空白字符比例低于该阈值且包含非中文文字时才翻译。
	subtitleChineseRatioThreshold = 0.15
)

// subtitleTranslatorClient 是实时字幕翻译所需的翻译客户端最小接口，
// 生产环境由 translate.Client 实现，测试可注入 fake。
type subtitleTranslatorClient interface {
	TranslateToChinese(ctx context.Context, texts []string) ([]string, error)
}

// subtitleNewTranslateClient 仅在用户开启字幕自动翻译时才会被调用，
// 关闭时不会创建 translate.Client，也不会发起任何网络请求。
var subtitleNewTranslateClient = func() subtitleTranslatorClient {
	return translate.NewClient()
}

type subtitleTranslateOptions struct {
	debounce    time.Duration
	timeout     time.Duration
	retryBase   time.Duration
	retryMax    time.Duration
	maxAttempts int
	// activeLines 为参与翻译调度与缓存清理的最近字幕行数；
	// 0 表示使用默认值（默认显示行数 + 1）。
	activeLines int
}

func defaultSubtitleTranslateOptions() subtitleTranslateOptions {
	return subtitleTranslateOptions{
		debounce:    subtitleTranslateDebounce,
		timeout:     subtitleTranslateTimeout,
		retryBase:   subtitleTranslateRetryBase,
		retryMax:    subtitleTranslateRetryMax,
		maxAttempts: subtitleTranslateMaxAttempts,
		activeLines: subtitleTranslateActiveLines,
	}
}

func normalizeSubtitleTranslateOptions(o subtitleTranslateOptions) subtitleTranslateOptions {
	d := defaultSubtitleTranslateOptions()
	if o.debounce <= 0 {
		o.debounce = d.debounce
	}
	if o.activeLines <= 0 {
		o.activeLines = d.activeLines
	}
	if o.timeout <= 0 {
		o.timeout = d.timeout
	}
	if o.retryBase <= 0 {
		o.retryBase = d.retryBase
	}
	if o.retryMax <= 0 {
		o.retryMax = d.retryMax
	}
	if o.retryBase > o.retryMax {
		o.retryBase = o.retryMax
	}
	if o.maxAttempts <= 0 {
		o.maxAttempts = d.maxAttempts
	}
	return o
}

// subtitleTextSegment 是源字幕按句末标点/换行切分后的片段。
// lead/core/tail 保留原始空白，拼接后与源文本逐字节一致。
type subtitleTextSegment struct {
	lead     string
	core     string
	tail     string
	complete bool
}

func isSubtitleCJK(r rune) bool {
	return unicode.Is(unicode.Han, r)
}

func isSubtitleSentencePunct(r rune) bool {
	switch r {
	case '.', '!', '?', '。', '！', '？', '…':
		return true
	}
	return false
}

func isSubtitleClosingQuote(r rune) bool {
	switch r {
	case '"', '\'', '”', '’', ')', ']', '}', '》', '」', '』', '）', '】':
		return true
	}
	return false
}

func isSubtitleSpace(r rune) bool {
	return unicode.IsSpace(r)
}

// subtitleNeedsChineseTranslation 判断文本是否以非中文（英文等）为主：
// 必须存在非中文文字，且中文字符占非空白字符比例低于阈值。
// 纯中文、中英混输、纯数字/标点都不翻译，避免反复翻译或破坏原文。
func subtitleNeedsChineseTranslation(text string) bool {
	nonSpace, cjk := 0, 0
	hasForeignLetter := false
	for _, r := range text {
		if isSubtitleSpace(r) {
			continue
		}
		nonSpace++
		if isSubtitleCJK(r) {
			cjk++
			continue
		}
		if unicode.IsLetter(r) {
			hasForeignLetter = true
		}
	}
	if nonSpace == 0 || !hasForeignLetter {
		return false
	}
	return float64(cjk)/float64(nonSpace) < subtitleChineseRatioThreshold
}

func splitSegmentWhitespace(raw string, complete bool) subtitleTextSegment {
	seg := subtitleTextSegment{complete: complete}
	if raw == "" {
		return seg
	}
	start := 0
	for start < len(raw) {
		r, size := utf8.DecodeRuneInString(raw[start:])
		if size <= 0 {
			size = 1
		}
		if !isSubtitleSpace(r) {
			break
		}
		start += size
	}
	if start == len(raw) {
		seg.lead = raw
		return seg
	}
	end := len(raw)
	for end > start {
		r, size := utf8.DecodeLastRuneInString(raw[:end])
		if size <= 0 {
			size = 1
		}
		if !isSubtitleSpace(r) {
			break
		}
		end -= size
	}
	seg.lead = raw[:start]
	seg.core = raw[start:end]
	seg.tail = raw[end:]
	return seg
}

// splitSubtitleSegments 把累计源文本切成已完成句子和当前未完成尾部。
// 句末标点(.?!。？！… 及闭合引号/括号)和换行都会结束一个句子；
// 小数/域名中的点后紧跟字母数字时不切分，避免把 "3.14" 切成两句。
func splitSubtitleSegments(source string) []subtitleTextSegment {
	if source == "" {
		return nil
	}
	var out []subtitleTextSegment
	start := 0
	i := 0
	for i < len(source) {
		r, size := utf8.DecodeRuneInString(source[i:])
		if size <= 0 {
			size = 1
		}
		next := i + size

		if r == '.' && !isSubtitleDecimalOrDomainDot(source, i, next) {
			// 小数点/缩写/域名判断：仅当下一个 rune 不是空白/结束/闭合符号/句末标点时不算句末。
			if next < len(source) {
				nr, nsize := utf8.DecodeRuneInString(source[next:])
				if nsize <= 0 {
					nsize = 1
				}
				if !isSubtitleSpace(nr) && !isSubtitleClosingQuote(nr) && !isSubtitleSentencePunct(nr) {
					i = next
					continue
				}
			}
			// 落入下方统一的句末标点处理。
		} else if r != '.' && isSubtitleSentencePunct(r) {
			// 其他句末标点（!?。？！…）无条件结束句子。
		} else if r == '\n' || r == '\r' {
			j := next
			for j < len(source) {
				nr, nsize := utf8.DecodeRuneInString(source[j:])
				if nsize <= 0 {
					nsize = 1
				}
				if !isSubtitleSpace(nr) {
					break
				}
				j += nsize
			}
			raw := source[start:j]
			out = append(out, splitSegmentWhitespace(raw, true))
			start = j
			i = j
			continue
		} else {
			i = next
			continue
		}

		j := next
		for j < len(source) {
			nr, nsize := utf8.DecodeRuneInString(source[j:])
			if nsize <= 0 {
				nsize = 1
			}
			if isSubtitleSentencePunct(nr) || isSubtitleClosingQuote(nr) {
				j += nsize
				continue
			}
			break
		}
		for j < len(source) {
			nr, nsize := utf8.DecodeRuneInString(source[j:])
			if nsize <= 0 {
				nsize = 1
			}
			if !isSubtitleSpace(nr) {
				break
			}
			j += nsize
		}
		raw := source[start:j]
		out = append(out, splitSegmentWhitespace(raw, true))
		start = j
		i = j
	}
	if start < len(source) {
		out = append(out, splitSegmentWhitespace(source[start:], false))
	}
	return out
}

// formatSubtitleLines 把累计源文本按句子核心切成一行一句的显示文本：
// 去除每句前后的空白、跳过空片段，句间以单个换行符连接，无首尾空白/末尾换行。
func formatSubtitleLines(source string) string {
	if source == "" {
		return ""
	}
	segs := splitSubtitleSegments(source)
	cores := make([]string, 0, len(segs))
	for _, seg := range segs {
		if seg.core != "" {
			cores = append(cores, seg.core)
		}
	}
	return strings.Join(cores, "\n")
}

// isSubtitleDecimalOrDomainDot 判断点号是否夹在两个数字/字母之间（如 3.14、v1.2）。
func isSubtitleDecimalOrDomainDot(source string, dotIdx, afterDot int) bool {
	if dotIdx == 0 || afterDot >= len(source) {
		return false
	}
	prev, psize := utf8.DecodeLastRuneInString(source[:dotIdx])
	if psize <= 0 {
		return false
	}
	next, nsize := utf8.DecodeRuneInString(source[afterDot:])
	if nsize <= 0 {
		return false
	}
	return (unicode.IsDigit(prev) || unicode.IsLetter(prev)) && (unicode.IsDigit(next) || unicode.IsLetter(next))
}

type subtitleTranslateFailure struct {
	attempts int
	next     time.Time
}

type subtitleTranslatePlan struct {
	keys []string
}

// subtitleDisplayLine 记录当前源文本中的一行字幕（一个句子核心）及其显示文本。
// text 可以是译文 fallback，也可以是原文；完整行记录用于“复制全部字幕”。
type subtitleDisplayLine struct {
	source   string
	text     string
	complete bool
}

// subtitleTranslation 在独立 goroutine 中异步调度字幕翻译：
//   - 不阻塞 ASR 主循环，同一时间最多 1 个 in-flight 请求；
//   - 优化结果（UpdateOptimized）中的句子全部视为完整句，立即调度翻译、不做尾部防抖；
//   - 每句只发送自身原文，不附带历史上下文；已缓存句子不重复发送；
//   - 一行一句显示，按行记录保留完整显示历史；
//   - 按源片段精确缓存译文，ASR 修订/尾部增长时复用旧行译文 fallback，不闪回英文；
//   - 只调度/缓存最近 activeLines 行（显示行数 + 1），滚出窗口的句子不再重复翻译；
//   - 失败/空译文保留原文 fallback，按退避安静重试，最多 maxAttempts 次。
type subtitleTranslation struct {
	client   subtitleTranslatorClient
	onUpdate func()

	debounce    time.Duration
	timeout     time.Duration
	retryBase   time.Duration
	retryMax    time.Duration
	maxAttempts int
	activeLines int

	ctx    context.Context
	cancel context.CancelFunc

	mu                sync.Mutex
	source            string
	version           uint64
	updatedAt         time.Time
	lines             []subtitleDisplayLine
	cache             map[string]string
	failures          map[string]subtitleTranslateFailure
	lastDisplay       string
	reqCancel         context.CancelFunc
	reqInternalCancel bool
	wake              chan struct{}
	done              chan struct{}
	closeOnce         sync.Once
}

func newSubtitleTranslation(parent context.Context, client subtitleTranslatorClient, onUpdate func(), opts subtitleTranslateOptions) *subtitleTranslation {
	if parent == nil {
		parent = context.Background()
	}
	opts = normalizeSubtitleTranslateOptions(opts)
	ctx, cancel := context.WithCancel(parent)
	t := &subtitleTranslation{
		client:      client,
		onUpdate:    onUpdate,
		debounce:    opts.debounce,
		timeout:     opts.timeout,
		retryBase:   opts.retryBase,
		retryMax:    opts.retryMax,
		maxAttempts: opts.maxAttempts,
		activeLines: opts.activeLines,
		ctx:         ctx,
		cancel:      cancel,
		cache:       make(map[string]string),
		failures:    make(map[string]subtitleTranslateFailure),
		wake:        make(chan struct{}, 1),
		done:        make(chan struct{}),
	}
	go t.run()
	return t
}

// newSubtitleTranslationIfEnabled 统一开关逻辑：关闭时直接返回 nil，
// 不调用 newClient、不创建 translate.Client、不启动 goroutine。
func newSubtitleTranslationIfEnabled(parent context.Context, enabled bool, newClient func() subtitleTranslatorClient, onUpdate func(), opts subtitleTranslateOptions) *subtitleTranslation {
	if !enabled || newClient == nil {
		return nil
	}
	client := newClient()
	if client == nil {
		return nil
	}
	return newSubtitleTranslation(parent, client, onUpdate, opts)
}

func (t *subtitleTranslation) wakeWorker() {
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (t *subtitleTranslation) update(source string, optimized bool) string {
	t.mu.Lock()
	changed := source != t.source
	if changed {
		t.source = source
		t.version++
		t.updatedAt = time.Now()
		t.syncLinesLocked()
		if optimized {
			// 服务端优化结果已是完整整句（即使末尾没有标点），无需等待防抖。
			for i := range t.lines {
				t.lines[i].complete = true
			}
		}
		t.pruneInactiveLocked()
	}
	display := t.renderLocked()
	t.lastDisplay = display
	t.mu.Unlock()
	if changed {
		t.wakeWorker()
	}
	return display
}

// Update 更新流式/通用源文本（未完成尾部按 debounce 等待稳定），
// 立即返回可显示的文本并唤醒后台 worker 调度新的翻译请求。该方法不做任何网络 I/O。
func (t *subtitleTranslation) Update(source string) string {
	return t.update(source, false)
}

// UpdateOptimized 更新服务端优化后的累计源文本：所有句子视为完整句，
// 立即发送未翻译句子（不带历史上下文）请求翻译，不做尾部防抖。该方法不做任何网络 I/O。
func (t *subtitleTranslation) UpdateOptimized(source string) string {
	return t.update(source, true)
}

// Display 返回当前行记录对应的最新可显示文本（译文优先，未翻译/失败段落退回原文）。
func (t *subtitleTranslation) Display() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.renderLocked()
}

// Stop 取消后台 worker 及在途请求，不等待退出；缓存与当前文本保留供显示/复制。
func (t *subtitleTranslation) Stop() {
	if t.cancel != nil {
		t.cancel()
	}
}

// Close 取消并等待 worker 退出，确保停止/退出时不泄漏 goroutine。
func (t *subtitleTranslation) Close() {
	t.closeOnce.Do(func() {
		if t.cancel != nil {
			t.cancel()
		}
		<-t.done
	})
}

// CancelInFlight 取消当前在途请求（轮换/重连时调用），但保留 worker 与已完成句缓存。
func (t *subtitleTranslation) CancelInFlight() {
	t.mu.Lock()
	cancel := t.reqCancel
	if cancel != nil {
		t.reqInternalCancel = true
	}
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// subtitleNormForMatch 仅保留字母/数字并转小写，用于识别 ASR 修订前后
// 同一句/尾部的轻微标点、空格或大小写变化。
func subtitleNormForMatch(s string) []rune {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, unicode.ToLower(r))
		}
	}
	return out
}

func subtitleCommonPrefix(a, b []rune) int {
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

// subtitleFuzzyMatchScore 计算两个归一化文本的同源程度：
// 只有互为前缀或共同前缀比例 >= 0.72 才算同一句的修订版本。
func subtitleFuzzyMatchScore(oldNorm, newNorm []rune) (float64, int, bool) {
	if len(oldNorm) < 2 || len(newNorm) < 2 {
		return 0, 0, false
	}
	common := subtitleCommonPrefix(oldNorm, newNorm)
	if common < 2 {
		return 0, 0, false
	}
	minLen := len(oldNorm)
	if len(newNorm) < minLen {
		minLen = len(newNorm)
	}
	ratio := float64(common) / float64(minLen)
	isPrefix := common == minLen
	// 只有明显同源（一方是另一方前缀，或前缀重合度很高）才复用旧译文。
	if !isPrefix && ratio < 0.72 {
		return 0, 0, false
	}
	score := ratio
	if isPrefix {
		score += 1.0
	}
	return score, common, true
}

// syncLinesLocked 把当前源文本切成的句子核心与上一版行记录对齐：
// 精确同源直接复用译文；忽略大小写/空白/标点的模糊同源（前缀或高前缀重合度）
// 在修订/尾部增长时复用旧行译文作为 fallback；新句子以原文作为初始显示；
// 源文本中已移除的句子从行记录中删除。不需要中文翻译的行始终显示原文核心。
func (t *subtitleTranslation) syncLinesLocked() {
	rawSegs := splitSubtitleSegments(t.source)
	segs := make([]subtitleTextSegment, 0, len(rawSegs))
	for _, seg := range rawSegs {
		if seg.core != "" {
			segs = append(segs, seg)
		}
	}
	if len(segs) == 0 {
		t.lines = nil
		return
	}
	used := make([]bool, len(t.lines))
	matched := make([]bool, len(segs))
	newLines := make([]subtitleDisplayLine, len(segs))

	// 第一轮：精确同源优先匹配，避免修订后的相似句子抢走未改动句子的译文。
	for i, seg := range segs {
		newLines[i] = subtitleDisplayLine{source: seg.core, text: seg.core, complete: seg.complete}
		for j, prev := range t.lines {
			if used[j] || prev.source != seg.core {
				continue
			}
			used[j] = true
			matched[i] = true
			if subtitleNeedsChineseTranslation(seg.core) {
				newLines[i].text = prev.text
			}
			break
		}
	}

	// 第二轮：对未精确匹配的待翻译句子做模糊匹配，沿用旧行译文 fallback。
	for i, seg := range segs {
		if matched[i] || !subtitleNeedsChineseTranslation(seg.core) {
			continue
		}
		newNorm := subtitleNormForMatch(seg.core)
		bestJ := -1
		bestScore := -1.0
		bestCommon := -1
		for j, prev := range t.lines {
			if used[j] {
				continue
			}
			oldNorm := subtitleNormForMatch(prev.source)
			score, common, ok := subtitleFuzzyMatchScore(oldNorm, newNorm)
			if !ok {
				continue
			}
			if score > bestScore || (score == bestScore && common > bestCommon) {
				bestScore = score
				bestCommon = common
				bestJ = j
			}
		}
		if bestJ >= 0 {
			used[bestJ] = true
			matched[i] = true
			prev := t.lines[bestJ]
			// 仅当旧行确实有译文（显示文本不同于源）时才沿用，避免把未翻译的
			// 旧英文前缀当成新句子的 fallback。
			if prev.text != prev.source {
				newLines[i].text = prev.text
				// 仅大小写/标点/空格变化时视为同一句：沿用缓存译文，不再重复请求，
				// 避免译文在“你好世界”与“你好，世界”之间来回变化。
				oldNorm := subtitleNormForMatch(prev.source)
				if len(oldNorm) == len(newNorm) && subtitleCommonPrefix(oldNorm, newNorm) == len(oldNorm) {
					t.cache[seg.core] = prev.text
				}
			}
		}
	}
	t.lines = newLines
}

func (t *subtitleTranslation) renderLocked() string {
	if len(t.lines) == 0 {
		return ""
	}
	var b strings.Builder
	for i, line := range t.lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line.text)
	}
	return b.String()
}

func (t *subtitleTranslation) activeLineStartLocked() int {
	if len(t.lines) <= t.activeLines {
		return 0
	}
	return len(t.lines) - t.activeLines
}

func (t *subtitleTranslation) activeLineSourceSetLocked() map[string]bool {
	set := make(map[string]bool)
	start := t.activeLineStartLocked()
	for _, line := range t.lines[start:] {
		if line.source != "" {
			set[line.source] = true
		}
	}
	return set
}

func (t *subtitleTranslation) activeTranslatableSourceSetLocked() map[string]bool {
	set := make(map[string]bool)
	start := t.activeLineStartLocked()
	for _, line := range t.lines[start:] {
		if line.source != "" && subtitleNeedsChineseTranslation(line.source) {
			set[line.source] = true
		}
	}
	return set
}

func (t *subtitleTranslation) currentCoreSetLocked() map[string]bool {
	set := make(map[string]bool, len(t.lines))
	for _, line := range t.lines {
		if line.source != "" {
			set[line.source] = true
		}
	}
	return set
}

// pruneInactiveLocked 只保留活跃窗口内行对应的翻译缓存与失败状态；
// 滚出窗口的旧行仍保留行记录里的译文供完整 Display/复制全部使用。
func (t *subtitleTranslation) pruneInactiveLocked() {
	active := t.activeLineSourceSetLocked()
	for key := range t.cache {
		if !active[key] {
			delete(t.cache, key)
		}
	}
	for key := range t.failures {
		if !active[key] {
			delete(t.failures, key)
		}
	}
}

func (t *subtitleTranslation) markFailureLocked(key string, now time.Time) {
	f := t.failures[key]
	f.attempts++
	backoff := t.retryBase
	steps := f.attempts - 1
	if steps > 16 {
		steps = 16
	}
	for i := 0; i < steps; i++ {
		if backoff >= t.retryMax {
			backoff = t.retryMax
			break
		}
		backoff *= 2
	}
	if backoff > t.retryMax || backoff <= 0 {
		backoff = t.retryMax
	}
	f.next = now.Add(backoff)
	t.failures[key] = f
}

// planLocked 计算当前活跃窗口内可立即发送的待翻译片段及下一次需要唤醒的等待时间。
// 返回的 wait < 0 表示当前没有待翻译任务，只需等待新的 Update。
func (t *subtitleTranslation) planLocked(now time.Time) (subtitleTranslatePlan, time.Duration) {
	start := t.activeLineStartLocked()
	var keys []string
	seen := make(map[string]bool)
	wait := time.Duration(-1)
	for _, line := range t.lines[start:] {
		core := line.source
		if core == "" || !subtitleNeedsChineseTranslation(core) {
			continue
		}
		if tr, ok := t.cache[core]; ok && tr != "" {
			continue
		}
		f, failed := t.failures[core]
		if failed && f.attempts >= t.maxAttempts {
			continue
		}
		var eligible time.Time
		if line.complete {
			eligible = t.updatedAt
		} else {
			eligible = t.updatedAt.Add(t.debounce)
		}
		if failed && f.next.After(eligible) {
			eligible = f.next
		}
		if !now.Before(eligible) {
			if !seen[core] {
				seen[core] = true
				keys = append(keys, core)
			}
			continue
		}
		d := eligible.Sub(now)
		if wait < 0 || d < wait {
			wait = d
		}
	}
	if len(keys) > 0 {
		return subtitleTranslatePlan{keys: keys}, 0
	}
	return subtitleTranslatePlan{}, wait
}

func (t *subtitleTranslation) run() {
	defer close(t.done)
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	defer timer.Stop()
	for {
		t.mu.Lock()
		if t.ctx.Err() != nil {
			t.mu.Unlock()
			return
		}
		plan, wait := t.planLocked(time.Now())
		t.mu.Unlock()

		if len(plan.keys) > 0 {
			t.execute(plan)
			continue
		}

		var timerCh <-chan time.Time
		if wait >= 0 {
			if wait < time.Millisecond {
				wait = time.Millisecond
			}
			timer.Reset(wait)
			timerCh = timer.C
		}
		select {
		case <-t.ctx.Done():
			if timerCh != nil && !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return
		case <-t.wake:
			if timerCh != nil && !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timerCh:
		}
	}
}

func (t *subtitleTranslation) execute(plan subtitleTranslatePlan) {
	reqCtx, cancel := context.WithTimeout(t.ctx, t.timeout)
	t.mu.Lock()
	if t.ctx.Err() != nil {
		t.mu.Unlock()
		cancel()
		return
	}
	t.reqCancel = cancel
	t.reqInternalCancel = false
	t.mu.Unlock()

	results, err := t.client.TranslateToChinese(reqCtx, plan.keys)

	t.mu.Lock()
	internalCanceled := t.reqInternalCancel
	t.reqCancel = nil
	t.reqInternalCancel = false
	t.mu.Unlock()
	cancel()

	if t.ctx.Err() != nil {
		return
	}

	now := time.Now()
	emit := false
	t.mu.Lock()
	if t.ctx.Err() != nil {
		t.mu.Unlock()
		return
	}
	active := t.activeTranslatableSourceSetLocked()
	if err != nil {
		// 轮换/重连触发的主动取消不算失败、不消耗重试次数，立即按最新目标重新调度。
		if !internalCanceled {
			for _, key := range plan.keys {
				if active[key] {
					t.markFailureLocked(key, now)
				}
			}
			t.pruneInactiveLocked()
		}
		t.mu.Unlock()
		return
	}
	if len(results) != len(plan.keys) {
		for _, key := range plan.keys {
			if active[key] {
				t.markFailureLocked(key, now)
			}
		}
		t.pruneInactiveLocked()
		t.mu.Unlock()
		return
	}

	translations := make([]string, len(plan.keys))
	for i, key := range plan.keys {
		tr := strings.TrimSpace(results[i])
		translations[i] = tr
		if tr == "" {
			if active[key] {
				t.markFailureLocked(key, now)
			}
			continue
		}
		// 即使源文本刚刚修订、该 key 已不在当前文本中，也保留译文作为
		// 相似新片段的 fallback；随后 prune 会清理不再属于活跃窗口的条目。
		t.cache[key] = tr
		delete(t.failures, key)
	}

	currentSources := t.currentCoreSetLocked()
	for i, key := range plan.keys {
		tr := translations[i]
		if tr == "" {
			continue
		}
		// 精确匹配当前行：应用译文。
		for li := range t.lines {
			if t.lines[li].source == key && subtitleNeedsChineseTranslation(t.lines[li].source) {
				t.lines[li].text = tr
			}
		}
	}

	// 处理在途期间源句被修订的旧响应（key 已不在当前行中）：
	// 仅当目标行还没有自己源文本的精确缓存译文时，把旧译文作为模糊同源行的
	// fallback，避免等待新译文期间闪回英文；不相关的旧响应不会泄漏到显示中。
	type staleTrans struct {
		norm []rune
		text string
	}
	var stale []staleTrans
	for i, key := range plan.keys {
		tr := translations[i]
		if tr == "" || currentSources[key] {
			continue
		}
		norm := subtitleNormForMatch(key)
		if len(norm) < 2 {
			continue
		}
		stale = append(stale, staleTrans{norm: norm, text: tr})
	}
	if len(stale) > 0 {
		for li := range t.lines {
			line := &t.lines[li]
			if !subtitleNeedsChineseTranslation(line.source) {
				continue
			}
			if cached, ok := t.cache[line.source]; ok && cached != "" {
				continue
			}
			lineNorm := subtitleNormForMatch(line.source)
			bestScore := 0.0
			bestText := ""
			for _, st := range stale {
				score, _, ok := subtitleFuzzyMatchScore(st.norm, lineNorm)
				if !ok {
					continue
				}
				if bestText == "" || score > bestScore {
					bestScore = score
					bestText = st.text
				}
			}
			if bestText != "" {
				line.text = bestText
			}
		}
	}

	t.pruneInactiveLocked()
	display := t.renderLocked()
	if display != t.lastDisplay {
		t.lastDisplay = display
		emit = true
	}
	t.mu.Unlock()

	if emit && t.onUpdate != nil && t.ctx.Err() == nil {
		t.onUpdate()
	}
}
