package main

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// recordingTranslateClient 记录每次 text_list 请求，并按 handler/默认前缀返回译文。
type recordingTranslateClient struct {
	calls   chan []string
	handler func(ctx context.Context, texts []string) ([]string, error)

	mu   sync.Mutex
	seen [][]string
}

func newRecordingTranslateClient(handler func(context.Context, []string) ([]string, error)) *recordingTranslateClient {
	return &recordingTranslateClient{
		calls:   make(chan []string, 16),
		handler: handler,
	}
}

func (c *recordingTranslateClient) TranslateToChinese(ctx context.Context, texts []string) ([]string, error) {
	cp := append([]string(nil), texts...)
	c.mu.Lock()
	c.seen = append(c.seen, cp)
	c.mu.Unlock()
	if c.calls != nil {
		c.calls <- cp
	}
	if c.handler != nil {
		return c.handler(ctx, cp)
	}
	out := make([]string, len(cp))
	for i, s := range cp {
		out[i] = "译:" + s
	}
	return out, nil
}

func (c *recordingTranslateClient) snapshot() [][]string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([][]string, len(c.seen))
	for i := range c.seen {
		out[i] = append([]string(nil), c.seen[i]...)
	}
	return out
}

func mappingTranslateHandler(m map[string]string) func(context.Context, []string) ([]string, error) {
	return func(_ context.Context, texts []string) ([]string, error) {
		out := make([]string, len(texts))
		for i, s := range texts {
			if v, ok := m[s]; ok {
				out[i] = v
			} else {
				out[i] = "译:" + s
			}
		}
		return out, nil
	}
}

type fakeTranslateReply struct {
	texts []string
	err   error
}

type fakeTranslateRequest struct {
	texts []string
	ctx   context.Context
	reply chan fakeTranslateReply
}

// controlledTranslateClient 把请求交给测试逐个放行/取消，用于验证单 in-flight、
// 旧响应丢弃、取消在途请求等时序行为。
type controlledTranslateClient struct {
	requests chan *fakeTranslateRequest
}

func newControlledTranslateClient() *controlledTranslateClient {
	return &controlledTranslateClient{requests: make(chan *fakeTranslateRequest, 16)}
}

func (c *controlledTranslateClient) TranslateToChinese(ctx context.Context, texts []string) ([]string, error) {
	req := &fakeTranslateRequest{
		texts: append([]string(nil), texts...),
		ctx:   ctx,
		reply: make(chan fakeTranslateReply, 1),
	}
	c.requests <- req
	select {
	case r := <-req.reply:
		return r.texts, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func waitTranslateCall(t *testing.T, ch <-chan []string) []string {
	t.Helper()
	select {
	case texts := <-ch:
		return texts
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for translate request")
		return nil
	}
}

func waitControlledRequest(t *testing.T, ch <-chan *fakeTranslateRequest) *fakeTranslateRequest {
	t.Helper()
	select {
	case req := <-ch:
		return req
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for controlled translate request")
		return nil
	}
}

func assertNoTranslateCall(t *testing.T, ch <-chan []string, d time.Duration) {
	t.Helper()
	select {
	case texts := <-ch:
		t.Fatalf("unexpected translate request: %v", texts)
	case <-time.After(d):
	}
}

func assertNoControlledRequest(t *testing.T, ch <-chan *fakeTranslateRequest, d time.Duration) {
	t.Helper()
	select {
	case req := <-ch:
		t.Fatalf("unexpected translate request: %v", req.texts)
	case <-time.After(d):
	}
}

func waitTranslateDisplay(t *testing.T, tr *subtitleTranslation, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		got := tr.Display()
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("display = %q, want %q", got, want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func TestSubtitleNeedsChineseTranslation(t *testing.T) {
	tests := []struct {
		name string
		text string
		want bool
	}{
		{"empty", "", false},
		{"whitespace", "  \n\t", false},
		{"pure chinese", "你好，世界。", false},
		{"chinese with digits", "2026年5月1日，你好。", false},
		{"numbers only", "12345 67890", false},
		{"english", "Hello world!", true},
		{"english sentence", "This is a test.", true},
		{"english with digits", "Version 2.0 released.", true},
		{"mixed high chinese ratio", "Hello 你好世界", false},
		{"mixed threshold just below", "Hello world abc 你好", true},
		{"japanese kana", "こんにちは", true},
		{"punctuation only", "!!! ...", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := subtitleNeedsChineseTranslation(tc.text); got != tc.want {
				t.Fatalf("subtitleNeedsChineseTranslation(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

func TestSplitSubtitleSegments(t *testing.T) {
	tests := []struct {
		name      string
		source    string
		wantCores []string
		wantDone  []bool
	}{
		{"english tail", "hello world", []string{"hello world"}, []bool{false}},
		{"two sentences and tail", "Hello world. How are you? Fine", []string{"Hello world.", "How are you?", "Fine"}, []bool{true, true, false}},
		{"newline boundary", "Hello\nWorld", []string{"Hello", "World"}, []bool{true, false}},
		{"decimal not split", "Pi is 3.14 today.", []string{"Pi is 3.14 today."}, []bool{true}},
		{"domain not split", "Visit example.com now.", []string{"Visit example.com now."}, []bool{true}},
		{"closing quote", `He said "Hi." Then`, []string{`He said "Hi."`, "Then"}, []bool{true, false}},
		{"chinese punctuation", "你好。世界！", []string{"你好。", "世界！"}, []bool{true, true}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			segs := splitSubtitleSegments(tc.source)
			var cores []string
			var done []bool
			var rebuilt string
			for _, seg := range segs {
				cores = append(cores, seg.core)
				done = append(done, seg.complete)
				rebuilt += seg.lead + seg.core + seg.tail
			}
			if !reflect.DeepEqual(cores, tc.wantCores) {
				t.Fatalf("cores = %v, want %v", cores, tc.wantCores)
			}
			if !reflect.DeepEqual(done, tc.wantDone) {
				t.Fatalf("complete = %v, want %v", done, tc.wantDone)
			}
			if rebuilt != tc.source {
				t.Fatalf("rebuilt = %q, want original %q", rebuilt, tc.source)
			}
		})
	}
}

func TestFormatSubtitleLines(t *testing.T) {
	tests := []struct {
		name   string
		source string
		want   string
	}{
		{"empty", "", ""},
		{"whitespace only", "   ", ""},
		{"newlines only", "\n\n", ""},
		{"english sentences", "Hello world. How are you? Fine", "Hello world.\nHow are you?\nFine"},
		{"chinese sentences", "你好。世界！", "你好。\n世界！"},
		{"newline boundaries", "Hello world.\n\nHow are you?", "Hello world.\nHow are you?"},
		{"trims outer spaces", "  Hello world.  How are you?  ", "Hello world.\nHow are you?"},
		{"single tail", "hello world", "hello world"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatSubtitleLines(tc.source); got != tc.want {
				t.Fatalf("formatSubtitleLines(%q) = %q, want %q", tc.source, got, tc.want)
			}
		})
	}
}

func TestSubtitleTranslateDisabledSkipsClientCreation(t *testing.T) {
	factoryCalled := false
	tr := newSubtitleTranslationIfEnabled(
		context.Background(),
		false,
		func() subtitleTranslatorClient {
			factoryCalled = true
			return newRecordingTranslateClient(nil)
		},
		nil,
		subtitleTranslateOptions{debounce: 10 * time.Millisecond},
	)
	if tr != nil {
		t.Fatal("translator should be nil when disabled")
	}
	if factoryCalled {
		t.Fatal("translate client factory must not be called when disabled")
	}
}

func TestSubtitleTranslateEnabledCreatesClient(t *testing.T) {
	factoryCalled := false
	client := newRecordingTranslateClient(nil)
	tr := newSubtitleTranslationIfEnabled(
		context.Background(),
		true,
		func() subtitleTranslatorClient {
			factoryCalled = true
			return client
		},
		nil,
		subtitleTranslateOptions{debounce: 10 * time.Millisecond, timeout: time.Second},
	)
	if tr == nil {
		t.Fatal("translator should be created when enabled")
	}
	defer tr.Close()
	if !factoryCalled {
		t.Fatal("translate client factory should be called when enabled")
	}
}

func TestSubtitleTranslateDebouncesUntilStable(t *testing.T) {
	client := newRecordingTranslateClient(nil)
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    150 * time.Millisecond,
		timeout:     time.Second,
		retryBase:   20 * time.Millisecond,
		retryMax:    40 * time.Millisecond,
		maxAttempts: 2,
	})
	defer tr.Close()

	if got := tr.Update("hello"); got != "hello" {
		t.Fatalf("fallback display = %q, want original", got)
	}
	assertNoTranslateCall(t, client.calls, 20*time.Millisecond)
	tr.Update("hello world")
	// 仍在防抖窗口内：不应立即发请求，也不应发送被合并掉的旧文本。
	assertNoTranslateCall(t, client.calls, 20*time.Millisecond)

	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"hello world"}) {
		t.Fatalf("request texts = %v, want [hello world]", texts)
	}
	waitTranslateDisplay(t, tr, "译:hello world")
	assertNoTranslateCall(t, client.calls, 50*time.Millisecond)
}

func TestSubtitleTranslateBatchesCompletedSentencesImmediately(t *testing.T) {
	client := newRecordingTranslateClient(mappingTranslateHandler(map[string]string{
		"Hello world.": "你好世界。",
		"How are you?": "你好吗？",
		"Fine":         "很好",
	}))
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    2 * time.Second,
		timeout:     time.Second,
		retryBase:   20 * time.Millisecond,
		retryMax:    40 * time.Millisecond,
		maxAttempts: 2,
	})
	defer tr.Close()

	tr.Update("Hello world. How are you? Fine")
	select {
	case texts := <-client.calls:
		if !reflect.DeepEqual(texts, []string{"Hello world.", "How are you?"}) {
			t.Fatalf("batch texts = %v, want two completed sentences in order", texts)
		}
	case <-time.After(time.Second):
		t.Fatal("completed sentences should be translated immediately on sentence punctuation")
	}
	// 未完成尾部等待防抖，译文未返回前保留原文 fallback。
	waitTranslateDisplay(t, tr, "你好世界。\n你好吗？\nFine")
	assertNoTranslateCall(t, client.calls, 30*time.Millisecond)
}

func TestSubtitleTranslateTailDebounceAndIncrementalCache(t *testing.T) {
	mapping := map[string]string{
		"Hello world.": "你好世界。",
		"How are you?": "你好吗？",
		"Fine":         "很好",
		"Fine thanks":  "很好，谢谢",
	}
	client := newRecordingTranslateClient(mappingTranslateHandler(mapping))
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    60 * time.Millisecond,
		timeout:     time.Second,
		retryBase:   20 * time.Millisecond,
		retryMax:    40 * time.Millisecond,
		maxAttempts: 3,
	})
	defer tr.Close()

	tr.Update("Hello world. How are you? Fine")
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"Hello world.", "How are you?"}) {
		t.Fatalf("completed batch = %v", texts)
	}
	waitTranslateDisplay(t, tr, "你好世界。\n你好吗？\nFine")
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"Fine"}) {
		t.Fatalf("tail request = %v, want [Fine]", texts)
	}
	waitTranslateDisplay(t, tr, "你好世界。\n你好吗？\n很好")

	// 新增长文本只翻译当前尾部；已完成句子来自缓存，不重复请求。
	tr.Update("Hello world. How are you? Fine thanks")
	if got := tr.Display(); got != "你好世界。\n你好吗？\n很好" {
		t.Fatalf("revised tail should keep previous translation fallback, got %q", got)
	}
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"Fine thanks"}) {
		t.Fatalf("incremental tail request = %v, want [Fine thanks]", texts)
	}
	waitTranslateDisplay(t, tr, "你好世界。\n你好吗？\n很好，谢谢")
	assertNoTranslateCall(t, client.calls, 50*time.Millisecond)
}

func TestSubtitleTranslateSkipsChineseAndMixedText(t *testing.T) {
	client := newRecordingTranslateClient(nil)
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    15 * time.Millisecond,
		timeout:     time.Second,
		retryBase:   20 * time.Millisecond,
		retryMax:    40 * time.Millisecond,
		maxAttempts: 2,
	})
	defer tr.Close()

	sources := []string{
		"你好，世界。",
		"Hello 你好世界。",
		"2026年5月1日，你好。",
		"12345 67890",
	}
	for _, src := range sources {
		if got := tr.Update(src); got != src {
			t.Fatalf("Update(%q) display = %q, want original", src, got)
		}
		assertNoTranslateCall(t, client.calls, 35*time.Millisecond)
		if got := tr.Display(); got != src {
			t.Fatalf("Display(%q) = %q, want original", src, got)
		}
	}
}

func TestSubtitleTranslateChineseSourceDisplaysOriginal(t *testing.T) {
	mapping := map[string]string{"Hello world.": "你好世界。"}
	client := newRecordingTranslateClient(mappingTranslateHandler(mapping))
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    20 * time.Millisecond,
		timeout:     time.Second,
		retryBase:   20 * time.Millisecond,
		retryMax:    40 * time.Millisecond,
		maxAttempts: 2,
	})
	defer tr.Close()

	tr.Update("Hello world.")
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"Hello world."}) {
		t.Fatalf("request = %v", texts)
	}
	waitTranslateDisplay(t, tr, "你好世界。")

	tr.Update("这是中文。")
	if got := tr.Display(); got != "这是中文。" {
		t.Fatalf("source turned Chinese, display = %q, want original", got)
	}
	assertNoTranslateCall(t, client.calls, 40*time.Millisecond)
}

func TestSubtitleTranslateChineseSentenceLinesDisplayOnePerLine(t *testing.T) {
	client := newRecordingTranslateClient(nil)
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    15 * time.Millisecond,
		timeout:     time.Second,
		retryBase:   20 * time.Millisecond,
		retryMax:    40 * time.Millisecond,
		maxAttempts: 2,
	})
	defer tr.Close()

	if got := tr.Update("你好。世界！"); got != "你好。\n世界！" {
		t.Fatalf("Update(chinese) = %q, want one sentence per line", got)
	}
	if got := tr.Display(); got != "你好。\n世界！" {
		t.Fatalf("Display(chinese) = %q, want one sentence per line", got)
	}
	assertNoTranslateCall(t, client.calls, 35*time.Millisecond)
}

func TestSubtitleTranslatePrunesScrolledOutSentences(t *testing.T) {
	client := newRecordingTranslateClient(nil)
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    20 * time.Millisecond,
		timeout:     time.Second,
		retryBase:   20 * time.Millisecond,
		retryMax:    40 * time.Millisecond,
		maxAttempts: 3,
	})
	defer tr.Close()

	sentences := []string{"One.", "Two.", "Three.", "Four.", "Five.", "Six."}
	var source string
	var wantLines []string
	for _, sentence := range sentences {
		if source != "" {
			source += " "
		}
		source += sentence
		tr.Update(source)
		if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{sentence}) {
			t.Fatalf("request for %q = %v, want [%s]", sentence, texts, sentence)
		}
		wantLines = append(wantLines, "译:"+sentence)
		waitTranslateDisplay(t, tr, strings.Join(wantLines, "\n"))
	}
	wantDisplay := strings.Join(wantLines, "\n")
	if got := tr.Display(); got != wantDisplay {
		t.Fatalf("full history display = %q, want %q", got, wantDisplay)
	}

	tr.mu.Lock()
	lineCount := len(tr.lines)
	cacheCopy := make(map[string]string, len(tr.cache))
	for k, v := range tr.cache {
		cacheCopy[k] = v
	}
	failuresCopy := make(map[string]subtitleTranslateFailure, len(tr.failures))
	for k, v := range tr.failures {
		failuresCopy[k] = v
	}
	tr.mu.Unlock()

	if lineCount != len(sentences) {
		t.Fatalf("line count = %d, want %d", lineCount, len(sentences))
	}
	wantCache := map[string]string{
		"Two.":   "译:Two.",
		"Three.": "译:Three.",
		"Four.":  "译:Four.",
		"Five.":  "译:Five.",
		"Six.":   "译:Six.",
	}
	if !reflect.DeepEqual(cacheCopy, wantCache) {
		t.Fatalf("cache after scrolling = %v, want only last active lines %v", cacheCopy, wantCache)
	}
	if len(failuresCopy) != 0 {
		t.Fatalf("failures after scrolling = %v, want empty", failuresCopy)
	}

	// 修订已滚出窗口的旧句：沿用旧译文 fallback，不重新调度翻译。
	revised := strings.Replace(source, "One.", "One!", 1)
	tr.Update(revised)
	if got := tr.Display(); got != wantDisplay {
		t.Fatalf("scrolled-out revised sentence display = %q, want preserved %q", got, wantDisplay)
	}
	assertNoTranslateCall(t, client.calls, 60*time.Millisecond)

	// 继续追加新句：只翻译新的活跃行，不会重新翻译滚出窗口的旧句。
	revised += " Seven."
	tr.Update(revised)
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"Seven."}) {
		t.Fatalf("post-scroll request = %v, want only [Seven.]", texts)
	}
	waitTranslateDisplay(t, tr, wantDisplay+"\n译:Seven.")
}

func TestSubtitleTranslatePrunesFailuresForScrolledOutSentences(t *testing.T) {
	client := newRecordingTranslateClient(func(_ context.Context, texts []string) ([]string, error) {
		for _, text := range texts {
			if text == "Bad." {
				return nil, errors.New("bad sentence")
			}
		}
		out := make([]string, len(texts))
		for i, text := range texts {
			out[i] = "译:" + text
		}
		return out, nil
	})
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    10 * time.Millisecond,
		timeout:     time.Second,
		retryBase:   20 * time.Millisecond,
		retryMax:    40 * time.Millisecond,
		maxAttempts: 1,
	})
	defer tr.Close()

	tr.Update("Bad.")
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"Bad."}) {
		t.Fatalf("bad request = %v, want [Bad.]", texts)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		tr.mu.Lock()
		_, failed := tr.failures["Bad."]
		tr.mu.Unlock()
		if failed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("failure state for active bad sentence was not recorded")
		}
		time.Sleep(2 * time.Millisecond)
	}

	var source string
	var wantLines []string
	for _, sentence := range []string{"Good one.", "Good two.", "Good three.", "Good four.", "Good five."} {
		if source != "" {
			source += " "
		}
		source += sentence
		full := "Bad. " + source
		tr.Update(full)
		if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{sentence}) {
			t.Fatalf("request = %v, want [%s]", texts, sentence)
		}
		wantLines = append(wantLines, "译:"+sentence)
		waitTranslateDisplay(t, tr, "Bad.\n"+strings.Join(wantLines, "\n"))
	}

	tr.mu.Lock()
	_, badStillActive := tr.failures["Bad."]
	failuresLen := len(tr.failures)
	cacheLen := len(tr.cache)
	tr.mu.Unlock()
	if badStillActive || failuresLen != 0 {
		t.Fatalf("scrolled-out failure state was not pruned: %v", badStillActive)
	}
	if cacheLen != subtitleTranslateActiveLines {
		t.Fatalf("cache entries = %d, want %d active lines", cacheLen, subtitleTranslateActiveLines)
	}
	assertNoTranslateCall(t, client.calls, 60*time.Millisecond)
}

func TestSubtitleTranslateUpdateOptimizedImmediateWithoutContext(t *testing.T) {
	mapping := map[string]string{
		"hello world":       "你好世界",
		"Hello world.":      "你好，世界。",
		"This is a test.":   "这是一个测试。",
		"Another sentence.": "另一个句子。",
	}
	client := newRecordingTranslateClient(mappingTranslateHandler(mapping))
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    5 * time.Second, // 优化整句应立即翻译，不受防抖时间影响
		timeout:     time.Second,
		retryBase:   20 * time.Millisecond,
		retryMax:    40 * time.Millisecond,
		maxAttempts: 3,
	})
	defer tr.Close()

	// 即使优化结果末尾没有标点，也立即发送翻译；text_list 只包含当前句子。
	if got := tr.UpdateOptimized("hello world"); got != "hello world" {
		t.Fatalf("initial display = %q", got)
	}
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"hello world"}) {
		t.Fatalf("immediate optimized request = %v, want [hello world]", texts)
	}
	waitTranslateDisplay(t, tr, "你好世界")

	// 追加新句：大小写/标点修订的前句复用缓存译文，只发送新句，不带前句上下文。
	tr.UpdateOptimized("Hello world. This is a test.")
	if got := tr.Display(); got != "你好世界\nThis is a test." {
		t.Fatalf("display while new sentence translates = %q", got)
	}
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"This is a test."}) {
		t.Fatalf("second request = %v, want only new sentence [This is a test.]", texts)
	}
	waitTranslateDisplay(t, tr, "你好世界\n这是一个测试。")

	// 再追加一句：缓存命中句子不重发，请求仍只含新增句子自身。
	tr.UpdateOptimized("Hello, world. This is a test. Another sentence.")
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"Another sentence."}) {
		t.Fatalf("third request = %v, want only [Another sentence.]", texts)
	}
	waitTranslateDisplay(t, tr, "你好世界\n这是一个测试。\n另一个句子。")
	assertNoTranslateCall(t, client.calls, 50*time.Millisecond)
}

func TestSubtitleTranslateUpdateOptimizedTenVisibleLines(t *testing.T) {
	client := newRecordingTranslateClient(nil)
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		timeout:     time.Second,
		retryBase:   20 * time.Millisecond,
		retryMax:    40 * time.Millisecond,
		maxAttempts: 3,
		activeLines: 11, // 10 行显示 + 1 行进入缓冲
	})
	defer tr.Close()

	sentences := make([]string, 10)
	for i := range sentences {
		sentences[i] = "Sentence " + string(rune('A'+i)) + "."
	}
	source := strings.Join(sentences, " ")
	tr.UpdateOptimized(source)
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, sentences) {
		t.Fatalf("10-line request = %v, want all 10 visible sentences", texts)
	}
	want := make([]string, len(sentences))
	for i, s := range sentences {
		want[i] = "译:" + s
	}
	waitTranslateDisplay(t, tr, strings.Join(want, "\n"))

	tr.mu.Lock()
	cacheLen := len(tr.cache)
	tr.mu.Unlock()
	if cacheLen != 10 {
		t.Fatalf("active cache entries = %d, want 10", cacheLen)
	}
}

func TestSubtitleTranslateDiscardsStaleResponseAndKeepsSingleInFlight(t *testing.T) {
	client := newControlledTranslateClient()
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    40 * time.Millisecond,
		timeout:     2 * time.Second,
		retryBase:   100 * time.Millisecond,
		retryMax:    200 * time.Millisecond,
		maxAttempts: 2,
	})
	defer tr.Close()

	tr.Update("First.")
	req1 := waitControlledRequest(t, client.requests)
	if !reflect.DeepEqual(req1.texts, []string{"First."}) {
		t.Fatalf("first request = %v", req1.texts)
	}

	// 源文本已变化，但旧请求未返回：同一时间只保留 1 个 in-flight。
	tr.Update("Second.")
	assertNoControlledRequest(t, client.requests, 30*time.Millisecond)
	if got := tr.Display(); got != "Second." {
		t.Fatalf("fallback display = %q, want Second.", got)
	}

	// 旧请求返回错误译文：源文本已修订，必须丢弃，不能覆盖新字幕。
	req1.reply <- fakeTranslateReply{texts: []string{"第一"}}
	req2 := waitControlledRequest(t, client.requests)
	if !reflect.DeepEqual(req2.texts, []string{"Second."}) {
		t.Fatalf("second request = %v, want [Second.]", req2.texts)
	}
	if got := tr.Display(); got != "Second." {
		t.Fatalf("stale translation leaked into display: %q", got)
	}

	req2.reply <- fakeTranslateReply{texts: []string{"第二"}}
	waitTranslateDisplay(t, tr, "第二")
}

func TestSubtitleTranslateKeepsUnchangedCompletedSentence(t *testing.T) {
	client := newControlledTranslateClient()
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    20 * time.Millisecond,
		timeout:     2 * time.Second,
		retryBase:   100 * time.Millisecond,
		retryMax:    200 * time.Millisecond,
		maxAttempts: 2,
	})
	defer tr.Close()

	tr.Update("Hello.")
	req1 := waitControlledRequest(t, client.requests)
	if !reflect.DeepEqual(req1.texts, []string{"Hello."}) {
		t.Fatalf("request1 = %v", req1.texts)
	}
	tr.Update("Hello. World")
	assertNoControlledRequest(t, client.requests, 20*time.Millisecond)
	req1.reply <- fakeTranslateReply{texts: []string{"你好。"}}
	waitTranslateDisplay(t, tr, "你好。\nWorld")

	req2 := waitControlledRequest(t, client.requests)
	if !reflect.DeepEqual(req2.texts, []string{"World"}) {
		t.Fatalf("tail request = %v, want [World]", req2.texts)
	}
	req2.reply <- fakeTranslateReply{texts: []string{"世界"}}
	waitTranslateDisplay(t, tr, "你好。\n世界")
}

func TestSubtitleTranslatePreservesTranslationWhileTailEvolves(t *testing.T) {
	mapping := map[string]string{
		"Today is a":           "今天是",
		"Today is a nice day.": "今天天气不错。",
		"Hello world.":         "你好世界。",
		"Hello, world.":        "你好，世界。",
	}
	client := newRecordingTranslateClient(mappingTranslateHandler(mapping))
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    25 * time.Millisecond,
		timeout:     time.Second,
		retryBase:   20 * time.Millisecond,
		retryMax:    40 * time.Millisecond,
		maxAttempts: 3,
	})
	defer tr.Close()

	// 尾部先翻译成中文，随后 ASR 继续增长：旧译文必须保留为 fallback，不能闪回英文。
	tr.Update("Today is a")
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"Today is a"}) {
		t.Fatalf("first tail request = %v", texts)
	}
	waitTranslateDisplay(t, tr, "今天是")
	tr.Update("Today is a nice day.")
	if got := tr.Display(); got != "今天是" {
		t.Fatalf("display reverted to English while tail evolved: %q", got)
	}
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"Today is a nice day."}) {
		t.Fatalf("grown tail request = %v", texts)
	}
	waitTranslateDisplay(t, tr, "今天天气不错。")

	// 已完成句子的标点/大小写修订视为同一句：沿用缓存译文，不重复请求也不闪动。
	tr.Update("Hello world.")
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"Hello world."}) {
		t.Fatalf("hello request = %v", texts)
	}
	waitTranslateDisplay(t, tr, "你好世界。")
	tr.Update("Hello, world.")
	if got := tr.Display(); got != "你好世界。" {
		t.Fatalf("translated sentence changed on punctuation revision: %q", got)
	}
	assertNoTranslateCall(t, client.calls, 40*time.Millisecond)
	tr.Update("hello, world.")
	if got := tr.Display(); got != "你好世界。" {
		t.Fatalf("translated sentence changed on case revision: %q", got)
	}
	assertNoTranslateCall(t, client.calls, 40*time.Millisecond)

	// 但源句真正新增内容时仍需重新翻译，并在等待期间保持旧译文 fallback。
	tr.Update("Hello, world. Today")
	tr.Update("Hello, world. Today is great.")
	if got := tr.Display(); got != "你好世界。\nToday is great." {
		t.Fatalf("revised sentence display = %q, want cached first line + new tail", got)
	}
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"Today is great."}) {
		t.Fatalf("new sentence request = %v, want [Today is great.]", texts)
	}
}

func TestSubtitleTranslateCachesStaleResponseForEvolvingTail(t *testing.T) {
	client := newControlledTranslateClient()
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    20 * time.Millisecond,
		timeout:     2 * time.Second,
		retryBase:   100 * time.Millisecond,
		retryMax:    200 * time.Millisecond,
		maxAttempts: 2,
	})
	defer tr.Close()

	tr.Update("Today is a")
	req1 := waitControlledRequest(t, client.requests)
	if !reflect.DeepEqual(req1.texts, []string{"Today is a"}) {
		t.Fatalf("request1 = %v", req1.texts)
	}
	// 请求期间 ASR 把尾句拉长；旧请求返回后应能作为同源 fallback 使用。
	tr.Update("Today is a nice day.")
	req1.reply <- fakeTranslateReply{texts: []string{"今天是"}}
	req2 := waitControlledRequest(t, client.requests)
	if !reflect.DeepEqual(req2.texts, []string{"Today is a nice day."}) {
		t.Fatalf("request2 = %v", req2.texts)
	}
	if got := tr.Display(); got != "今天是" {
		t.Fatalf("display = %q, want previous translation fallback", got)
	}
	req2.reply <- fakeTranslateReply{texts: []string{"今天天气不错。"}}
	waitTranslateDisplay(t, tr, "今天天气不错。")
}

func TestSubtitleTranslateErrorFallsBackAndRetries(t *testing.T) {
	var calls atomic.Int32
	client := newRecordingTranslateClient(func(_ context.Context, texts []string) ([]string, error) {
		if calls.Add(1) == 1 {
			return nil, errors.New("rate limited")
		}
		return []string{"你好世界"}, nil
	})
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    15 * time.Millisecond,
		timeout:     200 * time.Millisecond,
		retryBase:   30 * time.Millisecond,
		retryMax:    60 * time.Millisecond,
		maxAttempts: 3,
	})
	defer tr.Close()

	if got := tr.Update("hello world"); got != "hello world" {
		t.Fatalf("fallback display = %q, want original", got)
	}
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"hello world"}) {
		t.Fatalf("first request = %v", texts)
	}
	if got := tr.Display(); got != "hello world" {
		t.Fatalf("after failure display = %q, want original fallback", got)
	}
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"hello world"}) {
		t.Fatalf("retry request = %v, want original text", texts)
	}
	waitTranslateDisplay(t, tr, "你好世界")
}

func TestSubtitleTranslateEmptyResultFallsBackAndRetries(t *testing.T) {
	var calls atomic.Int32
	client := newRecordingTranslateClient(func(_ context.Context, texts []string) ([]string, error) {
		if calls.Add(1) == 1 {
			return []string{""}, nil
		}
		return []string{"重试成功"}, nil
	})
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    15 * time.Millisecond,
		timeout:     200 * time.Millisecond,
		retryBase:   25 * time.Millisecond,
		retryMax:    50 * time.Millisecond,
		maxAttempts: 3,
	})
	defer tr.Close()

	tr.Update("hello")
	waitTranslateCall(t, client.calls)
	if got := tr.Display(); got != "hello" {
		t.Fatalf("empty translation display = %q, want original fallback", got)
	}
	waitTranslateCall(t, client.calls)
	waitTranslateDisplay(t, tr, "重试成功")
}

func TestSubtitleTranslateRetriesAreBoundedAndWorkerSurvives(t *testing.T) {
	client := newRecordingTranslateClient(func(context.Context, []string) ([]string, error) {
		return nil, errors.New("still limited")
	})
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    10 * time.Millisecond,
		timeout:     100 * time.Millisecond,
		retryBase:   20 * time.Millisecond,
		retryMax:    40 * time.Millisecond,
		maxAttempts: 2,
	})
	defer tr.Close()

	tr.Update("hello")
	waitTranslateCall(t, client.calls)
	waitTranslateCall(t, client.calls)
	assertNoTranslateCall(t, client.calls, 120*time.Millisecond)
	if got := tr.Display(); got != "hello" {
		t.Fatalf("display after exhausted retries = %q, want original", got)
	}

	// 失败耗尽只影响当前片段，不杀死 worker；新文本仍可正常翻译。
	tr.Update("fresh text")
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"fresh text"}) {
		t.Fatalf("fresh request = %v", texts)
	}
}

func TestSubtitleTranslateCloseCancelsInFlightRequest(t *testing.T) {
	client := newControlledTranslateClient()
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce: 10 * time.Millisecond,
		timeout:  5 * time.Second,
	})
	tr.Update("hello")
	req := waitControlledRequest(t, client.requests)

	closed := make(chan struct{})
	go func() {
		tr.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("Close did not wait for worker exit promptly")
	}
	if req.ctx.Err() == nil {
		t.Fatal("in-flight request context was not canceled on Close")
	}

	tr.Update("again")
	assertNoControlledRequest(t, client.requests, 40*time.Millisecond)
}

func TestSubtitleTranslationStopsOnParentContextCancel(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	client := newControlledTranslateClient()
	tr := newSubtitleTranslation(parent, client, nil, subtitleTranslateOptions{
		debounce: 10 * time.Millisecond,
		timeout:  5 * time.Second,
	})
	tr.Update("hello")
	req := waitControlledRequest(t, client.requests)

	cancel()
	select {
	case <-req.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("request context not canceled on parent cancel")
	}
	closed := make(chan struct{})
	go func() {
		tr.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("worker did not exit after parent context cancel")
	}
	tr.Update("after cancel")
	assertNoControlledRequest(t, client.requests, 40*time.Millisecond)
}

func TestSubtitleTranslateReusesCompletedSentencesAcrossRotation(t *testing.T) {
	mapping := map[string]string{
		"Hello world.": "你好世界。",
		"How are":      "你好吗",
		"How are you?": "你好吗？",
		"More":         "更多",
	}
	client := newRecordingTranslateClient(mappingTranslateHandler(mapping))
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    25 * time.Millisecond,
		timeout:     time.Second,
		retryBase:   20 * time.Millisecond,
		retryMax:    40 * time.Millisecond,
		maxAttempts: 3,
	})
	defer tr.Close()

	tr.Update("Hello world. How are")
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"Hello world."}) {
		t.Fatalf("completed sentence request = %v", texts)
	}
	waitTranslateDisplay(t, tr, "你好世界。\nHow are")
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"How are"}) {
		t.Fatalf("tail request = %v", texts)
	}
	waitTranslateDisplay(t, tr, "你好世界。\n你好吗")

	// 模拟轮换/提交合并后的完整源文本：已完成句复用缓存，只翻译新完整句。
	tr.Update("Hello world. How are you? ")
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"How are you?"}) {
		t.Fatalf("post-rotation request = %v, want only new sentence", texts)
	}
	waitTranslateDisplay(t, tr, "你好世界。\n你好吗？")

	// 模拟重连后续接新尾部：只翻译尾部，不重复已完成句。
	tr.Update("Hello world. How are you? More")
	if texts := waitTranslateCall(t, client.calls); !reflect.DeepEqual(texts, []string{"More"}) {
		t.Fatalf("continuation tail request = %v, want only tail", texts)
	}
	waitTranslateDisplay(t, tr, "你好世界。\n你好吗？\n更多")

	wantCalls := [][]string{
		{"Hello world."},
		{"How are"},
		{"How are you?"},
		{"More"},
	}
	if got := client.snapshot(); !reflect.DeepEqual(got, wantCalls) {
		t.Fatalf("all calls = %v, want %v", got, wantCalls)
	}
	assertNoTranslateCall(t, client.calls, 40*time.Millisecond)
}

func TestSubtitleTranslateCancelInFlightPreservesCacheAndRetries(t *testing.T) {
	client := newControlledTranslateClient()
	tr := newSubtitleTranslation(context.Background(), client, nil, subtitleTranslateOptions{
		debounce:    20 * time.Millisecond,
		timeout:     2 * time.Second,
		retryBase:   2 * time.Second, // 若错误计为失败会明显延迟重试
		retryMax:    2 * time.Second,
		maxAttempts: 2,
	})
	defer tr.Close()

	tr.Update("Done.")
	req1 := waitControlledRequest(t, client.requests)
	req1.reply <- fakeTranslateReply{texts: []string{"完成。"}}
	waitTranslateDisplay(t, tr, "完成。")

	tr.Update("Done. Next")
	req2 := waitControlledRequest(t, client.requests)
	if !reflect.DeepEqual(req2.texts, []string{"Next"}) {
		t.Fatalf("tail request = %v", req2.texts)
	}
	tr.CancelInFlight()
	select {
	case <-req2.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("CancelInFlight did not cancel request")
	}

	// 主动取消不算失败，立即用最新目标重新请求且不重复翻译已完成句。
	req3 := waitControlledRequest(t, client.requests)
	if !reflect.DeepEqual(req3.texts, []string{"Next"}) {
		t.Fatalf("retry after cancel = %v, want [Next]", req3.texts)
	}
	req3.reply <- fakeTranslateReply{texts: []string{"下一个"}}
	waitTranslateDisplay(t, tr, "完成。\n下一个")
}
