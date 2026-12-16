package translate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

type capturedRequest struct {
	SourceLanguage int      `json:"source_language"`
	TargetLanguage int      `json:"target_language"`
	TextList       []string `json:"text_list"`
}

func newTestClient(t *testing.T, endpoint string) *Client {
	t.Helper()
	c := NewClient()
	c.Endpoint = endpoint
	c.HTTPClient = &http.Client{Timeout: 2 * time.Second}
	c.MaxRetries = 2
	c.RetryBaseDelay = time.Millisecond
	return c
}

func okResponse(translations ...string) map[string]any {
	list := make([]map[string]any, len(translations))
	for i, tr := range translations {
		list[i] = map[string]any{
			"translation":              tr,
			"detected_source_language": 38,
		}
	}
	return map[string]any{
		"code":   0,
		"data":   map[string]any{"translation_list": list, "extra": map[string]any{"dgr": 0}},
		"log_id": "test-log-id",
		"msg":    "success",
	}
}

func errorResponse(code int, msg string) map[string]any {
	return map[string]any{
		"code":   code,
		"data":   nil,
		"log_id": "test-log-id",
		"msg":    msg,
	}
}

func writeJSONResponse(t *testing.T, w http.ResponseWriter, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		t.Errorf("marshal test response: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if _, err := w.Write(data); err != nil {
		t.Errorf("write test response: %v", err)
	}
}

func decodeCaptured(t *testing.T, r *http.Request) (capturedRequest, []byte) {
	t.Helper()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		t.Errorf("read request body: %v", err)
	}
	var got capturedRequest
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Errorf("decode request body %q: %v", string(raw), err)
	}
	return got, raw
}

func TestNewClientDefaults(t *testing.T) {
	c := NewClient()
	if c == nil {
		t.Fatal("NewClient returned nil")
	}
	if c.Endpoint != "https://ime.doubao.com/api/v2/tools/translate" {
		t.Fatalf("Endpoint = %q", c.Endpoint)
	}
	if c.HTTPClient == nil {
		t.Fatal("HTTPClient is nil")
	}
	if c.HTTPClient.Timeout != 5*time.Second {
		t.Fatalf("HTTPClient.Timeout = %v, want 5s", c.HTTPClient.Timeout)
	}
	if c.MaxRetries != 2 {
		t.Fatalf("MaxRetries = %d, want 2", c.MaxRetries)
	}
	if c.RetryBaseDelay != 300*time.Millisecond {
		t.Fatalf("RetryBaseDelay = %v, want 300ms", c.RetryBaseDelay)
	}
}

func TestTranslateSingleSuccess(t *testing.T) {
	var got capturedRequest
	var rawBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/api/v2/tools/translate" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", ct)
		}
		if r.Header.Get("User-Agent") == "" {
			t.Error("User-Agent is empty")
		}
		got, rawBody = decodeCaptured(t, r)
		writeJSONResponse(t, w, http.StatusOK, okResponse("你好，世界"))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL+"/api/v2/tools/translate")
	translations, err := c.Translate(context.Background(), []string{"Hello, 世界"}, LangChinese)
	if err != nil {
		t.Fatalf("Translate error: %v", err)
	}
	if !reflect.DeepEqual(translations, []string{"你好，世界"}) {
		t.Fatalf("translations = %#v", translations)
	}
	if got.SourceLanguage != LangAuto {
		t.Errorf("source_language = %d, want %d", got.SourceLanguage, LangAuto)
	}
	if got.TargetLanguage != LangChinese {
		t.Errorf("target_language = %d, want %d", got.TargetLanguage, LangChinese)
	}
	if !reflect.DeepEqual(got.TextList, []string{"Hello, 世界"}) {
		t.Errorf("text_list = %#v", got.TextList)
	}
	if !bytes.Contains(rawBody, []byte("世界")) {
		t.Errorf("request body does not contain raw UTF-8 text: %s", rawBody)
	}
}

func TestTranslateBatchPreservesOrder(t *testing.T) {
	texts := []string{"one", "two", "three"}
	wantTarget := LangEnglish
	var got capturedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = decodeCaptured(t, r)
		writeJSONResponse(t, w, http.StatusOK, okResponse("第一", "第二", "第三"))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	translations, err := c.Translate(context.Background(), texts, wantTarget)
	if err != nil {
		t.Fatalf("Translate error: %v", err)
	}
	if !reflect.DeepEqual(translations, []string{"第一", "第二", "第三"}) {
		t.Fatalf("translations = %#v", translations)
	}
	if got.SourceLanguage != LangAuto || got.TargetLanguage != wantTarget {
		t.Errorf("languages = (%d, %d), want (%d, %d)", got.SourceLanguage, got.TargetLanguage, LangAuto, wantTarget)
	}
	if !reflect.DeepEqual(got.TextList, texts) {
		t.Errorf("text_list = %#v, want %#v", got.TextList, texts)
	}
}

func TestTranslateToChinese(t *testing.T) {
	var got capturedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, _ = decodeCaptured(t, r)
		writeJSONResponse(t, w, http.StatusOK, okResponse("中文"))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	translations, err := c.TranslateToChinese(context.Background(), []string{"Chinese"})
	if err != nil {
		t.Fatalf("TranslateToChinese error: %v", err)
	}
	if !reflect.DeepEqual(translations, []string{"中文"}) {
		t.Fatalf("translations = %#v", translations)
	}
	if got.TargetLanguage != LangChinese || got.SourceLanguage != LangAuto {
		t.Errorf("languages = (%d, %d), want (%d, %d)", got.SourceLanguage, got.TargetLanguage, LangAuto, LangChinese)
	}
}

func TestRetryOnHTTP429ThenSuccess(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			writeJSONResponse(t, w, http.StatusTooManyRequests, errorResponse(codeRateLimit2, "rate limit"))
			return
		}
		writeJSONResponse(t, w, http.StatusOK, okResponse("你好"))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	translations, err := c.TranslateToChinese(context.Background(), []string{"Hello"})
	if err != nil {
		t.Fatalf("TranslateToChinese error: %v", err)
	}
	if !reflect.DeepEqual(translations, []string{"你好"}) {
		t.Fatalf("translations = %#v", translations)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls = %d, want 2", got)
	}
}

func TestRetryOnRateLimitCodesAndRejection(t *testing.T) {
	tests := []struct {
		name string
		code int
		msg  string
	}{
		{"code_900102019", 900102019, "too many requests"},
		{"code_900102021", 900102021, "rate limit"},
		{"code_900102022", 900102022, "limit exceeded"},
		{"msg_rejection", 0, "rejection"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					writeJSONResponse(t, w, http.StatusOK, errorResponse(tc.code, tc.msg))
					return
				}
				writeJSONResponse(t, w, http.StatusOK, okResponse("成功"))
			}))
			defer srv.Close()

			c := newTestClient(t, srv.URL)
			translations, err := c.TranslateToChinese(context.Background(), []string{"ok"})
			if err != nil {
				t.Fatalf("TranslateToChinese error: %v", err)
			}
			if !reflect.DeepEqual(translations, []string{"成功"}) {
				t.Fatalf("translations = %#v", translations)
			}
			if got := calls.Load(); got != 2 {
				t.Fatalf("calls = %d, want 2", got)
			}
		})
	}
}

func TestRetryOnEmptyTranslationThenSuccess(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			writeJSONResponse(t, w, http.StatusOK, okResponse(""))
			return
		}
		writeJSONResponse(t, w, http.StatusOK, okResponse("你好"))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	translations, err := c.TranslateToChinese(context.Background(), []string{"Hello"})
	if err != nil {
		t.Fatalf("TranslateToChinese error: %v", err)
	}
	if !reflect.DeepEqual(translations, []string{"你好"}) {
		t.Fatalf("translations = %#v", translations)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls = %d, want 2", got)
	}
}

func TestTranslateValidation(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSONResponse(t, w, http.StatusOK, okResponse("unexpected"))
	}))
	defer srv.Close()

	tests := []struct {
		name  string
		texts []string
	}{
		{"nil_list", nil},
		{"empty_list", []string{}},
		{"empty_text", []string{"hello", ""}},
		{"whitespace_text", []string{"   "}},
		{"single_too_long", []string{strings.Repeat("密", MaxTextCodePoints+1)}},
		{"total_too_long", []string{strings.Repeat("密", 6000), strings.Repeat("a", 4001)}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(t, srv.URL)
			_, err := c.Translate(context.Background(), tc.texts, LangChinese)
			if err == nil {
				t.Fatal("expected validation error, got nil")
			}
			if strings.Contains(err.Error(), strings.Repeat("密", 20)) {
				t.Fatalf("error leaks input text: %v", err)
			}
		})
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("server calls = %d, want 0 for validation errors", got)
	}
}

func TestTranslateLimitBoundariesUseCodePoints(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, _ := decodeCaptured(t, r)
		switch len(req.TextList) {
		case 1:
			if n := utf8.RuneCountInString(req.TextList[0]); n != MaxTextCodePoints {
				t.Errorf("rune count = %d, want %d", n, MaxTextCodePoints)
			}
			writeJSONResponse(t, w, http.StatusOK, okResponse("ok"))
		case 2:
			writeJSONResponse(t, w, http.StatusOK, okResponse("甲", "乙"))
		default:
			t.Errorf("unexpected text count %d", len(req.TextList))
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)

	single := strings.Repeat("中", MaxTextCodePoints) // 30000 UTF-8 bytes, 10000 code points
	got, err := c.TranslateToChinese(context.Background(), []string{single})
	if err != nil {
		t.Fatalf("single boundary Translate error: %v", err)
	}
	if !reflect.DeepEqual(got, []string{"ok"}) {
		t.Fatalf("single boundary translations = %#v", got)
	}

	batch := []string{strings.Repeat("中", 5000), strings.Repeat("a", 5000)}
	got, err = c.TranslateToChinese(context.Background(), batch)
	if err != nil {
		t.Fatalf("batch boundary Translate error: %v", err)
	}
	if !reflect.DeepEqual(got, []string{"甲", "乙"}) {
		t.Fatalf("batch boundary translations = %#v", got)
	}
}

func TestNonRetryableAPICodes(t *testing.T) {
	tests := []struct {
		name string
		code int
		msg  string
	}{
		{"invalid_param", 900102005, "invalid param"},
		{"unsupported_language", 900102020, "unsupported language"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				writeJSONResponse(t, w, http.StatusOK, errorResponse(tc.code, tc.msg))
			}))
			defer srv.Close()

			c := newTestClient(t, srv.URL)
			c.MaxRetries = 3
			_, err := c.Translate(context.Background(), []string{"sensitive-input-marker"}, LangChinese)
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			msg := err.Error()
			for _, want := range []string{fmt.Sprintf("%d", tc.code), tc.msg, "200"} {
				if !strings.Contains(msg, want) {
					t.Errorf("error %q missing %q", msg, want)
				}
			}
			if strings.Contains(msg, "sensitive-input-marker") {
				t.Errorf("error leaks input text: %q", msg)
			}
			if got := calls.Load(); got != 1 {
				t.Fatalf("calls = %d, want 1 (no retries)", got)
			}
		})
	}
}

func TestHTTP400WithAPIErrorIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSONResponse(t, w, http.StatusBadRequest, errorResponse(900102005, "invalid param"))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, err := c.TranslateToChinese(context.Background(), []string{"hello"})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	for _, want := range []string{"400", "900102005", "invalid param"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
}

func TestTranslationListMismatch(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSONResponse(t, w, http.StatusOK, okResponse("only one"))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, err := c.Translate(context.Background(), []string{"one", "two"}, LangChinese)
	if err == nil {
		t.Fatal("expected mismatch error, got nil")
	}
	if !strings.Contains(err.Error(), "translation_list") {
		t.Errorf("error = %q, want mention of translation_list", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
}

func TestInvalidJSONResponseIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`not-json-secret{`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	c.MaxRetries = 3
	_, err := c.TranslateToChinese(context.Background(), []string{"hello"})
	if err == nil {
		t.Fatal("expected decode error, got nil")
	}
	if !strings.Contains(err.Error(), "decode response") {
		t.Errorf("error = %q, want decode error", err)
	}
	if strings.Contains(err.Error(), "not-json-secret") {
		t.Errorf("error leaks response body: %q", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
}

func TestRetryExhaustion(t *testing.T) {
	tests := []struct {
		name     string
		handler  func(t *testing.T, w http.ResponseWriter, r *http.Request)
		wantText string
	}{
		{
			name: "http_429",
			handler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				writeJSONResponse(t, w, http.StatusTooManyRequests, errorResponse(codeRateLimit1, "rate limit"))
			},
			wantText: "429",
		},
		{
			name: "rate_limit_code",
			handler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				writeJSONResponse(t, w, http.StatusOK, errorResponse(codeRateLimit3, "too many requests"))
			},
			wantText: "900102022",
		},
		{
			name: "empty_translation",
			handler: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				writeJSONResponse(t, w, http.StatusOK, okResponse(""))
			},
			wantText: "empty translation",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				tc.handler(t, w, r)
			}))
			defer srv.Close()

			c := newTestClient(t, srv.URL)
			c.MaxRetries = 2
			_, err := c.TranslateToChinese(context.Background(), []string{"hello"})
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			if !strings.Contains(err.Error(), tc.wantText) {
				t.Errorf("error = %q, want %q", err, tc.wantText)
			}
			if !strings.Contains(err.Error(), "after 3 attempts") {
				t.Errorf("error = %q, want attempt count", err)
			}
			if got := calls.Load(); got != 3 {
				t.Fatalf("calls = %d, want 3 (1 initial + 2 retries)", got)
			}
		})
	}
}

type failOnceTransport struct {
	base  http.RoundTripper
	calls atomic.Int32
}

func (f *failOnceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if f.calls.Add(1) == 1 {
		return nil, errors.New("temporary network failure")
	}
	return f.base.RoundTrip(req)
}

func TestRetryOnTransientNetworkError(t *testing.T) {
	var serverCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serverCalls.Add(1)
		writeJSONResponse(t, w, http.StatusOK, okResponse("你好"))
	}))
	defer srv.Close()

	transport := &failOnceTransport{base: http.DefaultTransport}
	c := newTestClient(t, srv.URL)
	c.HTTPClient = &http.Client{Transport: transport, Timeout: 2 * time.Second}
	translations, err := c.TranslateToChinese(context.Background(), []string{"hello"})
	if err != nil {
		t.Fatalf("TranslateToChinese error: %v", err)
	}
	if !reflect.DeepEqual(translations, []string{"你好"}) {
		t.Fatalf("translations = %#v", translations)
	}
	if got := transport.calls.Load(); got != 2 {
		t.Fatalf("transport calls = %d, want 2", got)
	}
	if got := serverCalls.Load(); got != 1 {
		t.Fatalf("server calls = %d, want 1", got)
	}
}

func TestContextCanceledBeforeRequest(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSONResponse(t, w, http.StatusOK, okResponse("你好"))
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	c := newTestClient(t, srv.URL)
	_, err := c.TranslateToChinese(ctx, []string{"hello"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("calls = %d, want 0", got)
	}
}

func TestContextCanceledDuringRequest(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)

	ctx, cancel := context.WithCancel(context.Background())
	c := newTestClient(t, srv.URL)
	done := make(chan error, 1)
	go func() {
		_, err := c.TranslateToChinese(ctx, []string{"hello"})
		done <- err
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not reach server")
	}
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("TranslateToChinese did not return after cancel")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
}

func TestContextTimeoutDuringRequest(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	c := newTestClient(t, srv.URL)
	start := time.Now()
	_, err := c.TranslateToChinese(ctx, []string{"hello"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("TranslateToChinese took %v, want prompt return", elapsed)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
}

func TestContextCanceledDuringRetryBackoff(t *testing.T) {
	responded := make(chan struct{}, 1)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSONResponse(t, w, http.StatusTooManyRequests, errorResponse(codeRateLimit1, "rate limit"))
		select {
		case responded <- struct{}{}:
		default:
		}
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	c.MaxRetries = 5
	c.RetryBaseDelay = 2 * time.Second

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := c.TranslateToChinese(ctx, []string{"hello"})
		done <- err
	}()

	select {
	case <-responded:
	case <-time.After(2 * time.Second):
		t.Fatal("first request did not reach server")
	}
	time.Sleep(50 * time.Millisecond)
	cancelStart := time.Now()
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("TranslateToChinese did not abort retry backoff on cancel")
	}
	if elapsed := time.Since(cancelStart); elapsed > time.Second {
		t.Fatalf("cancel took %v, want prompt return", elapsed)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
}

func TestClientConcurrentUse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req, _ := decodeCaptured(t, r)
		if len(req.TextList) != 1 {
			t.Errorf("text_list len = %d, want 1", len(req.TextList))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		writeJSONResponse(t, w, http.StatusOK, okResponse("译:"+req.TextList[0]))
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	const workers = 16
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			text := fmt.Sprintf("text-%d", i)
			got, err := c.TranslateToChinese(context.Background(), []string{text})
			if err != nil {
				errCh <- fmt.Errorf("worker %d: %w", i, err)
				return
			}
			want := []string{"译:" + text}
			if !reflect.DeepEqual(got, want) {
				errCh <- fmt.Errorf("worker %d: got %#v, want %#v", i, got, want)
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
}
