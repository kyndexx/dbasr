package subtitle

import (
	"strings"
	"unicode"
)

// 显示层软换行上限（仅影响悬浮窗/复制排版，不改变源文本与翻译输入）。
const (
	DisplayWrapLatinRunes = 72
	DisplayWrapCJKRunes   = 36
)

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
		return DisplayWrapCJKRunes
	}
	return DisplayWrapLatinRunes
}

// WrapDisplayLine 把单行超长文本按显示上限软换行：
// 优先在靠后的软标点后切分，其次在空格处切分，最后才按 rune 硬切。
// 只可能省去换行边界处的单个空白字符，绝不删除/替换文字、数字或标点。
func WrapDisplayLine(line string) []string {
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

// WrapDisplayText 对显示文本逐行软换行（保留原换行语义）。
func WrapDisplayText(text string) string {
	if text == "" {
		return ""
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, WrapDisplayLine(line)...)
	}
	return strings.Join(out, "\n")
}
