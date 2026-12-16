// Package translate implements the official Doubao IME text translation API client.
package translate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	LangAuto    = 0
	LangChinese = 185
	LangEnglish = 38
)

const (
	defaultEndpoint       = "https://ime.doubao.com/api/v2/tools/translate"
	defaultTimeout        = 5 * time.Second
	defaultMaxRetries     = 2
	defaultRetryBaseDelay = 300 * time.Millisecond

	// MaxTextCodePoints is the official per-request total text limit (Unicode code points).
	MaxTextCodePoints = 10000

	maxResponseBytes = 1 << 20
	userAgent        = "com.bytedance.android.doubaoime/100311008 (Linux; U; Android 9; zh_CN)"
)

const (
	codeRateLimit1 = 900102019
	codeRateLimit2 = 900102021
	codeRateLimit3 = 900102022
)

var defaultHTTPClient = &http.Client{Timeout: defaultTimeout}

// Client is a concurrency-safe client for the Doubao IME translate API.
// Configure it before sharing across goroutines; Translate itself never mutates the client.
type Client struct {
	Endpoint       string
	HTTPClient     *http.Client
	MaxRetries     int           // retries after the initial attempt; total attempts = 1 + MaxRetries
	RetryBaseDelay time.Duration // base delay for exponential backoff (base * 2^attempt); <= 0 disables waiting
}

// NewClient returns a Client with production defaults.
func NewClient() *Client {
	return &Client{
		Endpoint:       defaultEndpoint,
		HTTPClient:     &http.Client{Timeout: defaultTimeout},
		MaxRetries:     defaultMaxRetries,
		RetryBaseDelay: defaultRetryBaseDelay,
	}
}

type translateRequest struct {
	SourceLanguage int      `json:"source_language"`
	TargetLanguage int      `json:"target_language"`
	TextList       []string `json:"text_list"`
}

type translateResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		TranslationList []struct {
			Translation            string `json:"translation"`
			DetectedSourceLanguage int    `json:"detected_source_language"`
		} `json:"translation_list"`
	} `json:"data"`
}

// Translate translates texts into targetLang, preserving input order.
// It rejects empty input, empty items, and inputs exceeding 10000 Unicode code points per item or in total.
func (c *Client) Translate(ctx context.Context, texts []string, targetLang int) ([]string, error) {
	if err := validateTexts(texts); err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("translate: %w", err)
	}

	body, err := encodeRequest(texts, targetLang)
	if err != nil {
		return nil, err
	}

	endpoint := defaultEndpoint
	httpClient := defaultHTTPClient
	maxRetries := 0
	baseDelay := time.Duration(0)
	if c != nil {
		if c.Endpoint != "" {
			endpoint = c.Endpoint
		}
		if c.HTTPClient != nil {
			httpClient = c.HTTPClient
		}
		maxRetries = c.MaxRetries
		if maxRetries < 0 {
			maxRetries = 0
		}
		baseDelay = c.RetryBaseDelay
		if baseDelay < 0 {
			baseDelay = 0
		}
	}

	totalAttempts := maxRetries + 1
	var lastErr error
	for attempt := 0; attempt < totalAttempts; attempt++ {
		translations, retryable, err := translateOnce(ctx, httpClient, endpoint, body, len(texts))
		if err == nil {
			return translations, nil
		}
		lastErr = err
		if !retryable {
			return nil, err
		}
		if attempt == totalAttempts-1 {
			return nil, fmt.Errorf("%w (after %d attempts)", err, totalAttempts)
		}
		if waitErr := waitRetry(ctx, backoffDelay(baseDelay, attempt)); waitErr != nil {
			return nil, fmt.Errorf("translate: retry wait: %w", waitErr)
		}
	}
	return nil, lastErr
}

// TranslateToChinese translates texts into Simplified Chinese.
func (c *Client) TranslateToChinese(ctx context.Context, texts []string) ([]string, error) {
	return c.Translate(ctx, texts, LangChinese)
}

func validateTexts(texts []string) error {
	if len(texts) == 0 {
		return errors.New("translate: texts must not be empty")
	}
	total := 0
	for i, text := range texts {
		if strings.TrimSpace(text) == "" {
			return fmt.Errorf("translate: text[%d] must not be empty", i)
		}
		n := utf8.RuneCountInString(text)
		if n > MaxTextCodePoints {
			return fmt.Errorf("translate: text[%d] has %d code points, exceeds limit %d", i, n, MaxTextCodePoints)
		}
		total += n
		if total > MaxTextCodePoints {
			return fmt.Errorf("translate: total text length %d code points exceeds limit %d", total, MaxTextCodePoints)
		}
	}
	return nil
}

func encodeRequest(texts []string, targetLang int) ([]byte, error) {
	payload := translateRequest{
		SourceLanguage: LangAuto,
		TargetLanguage: targetLang,
		TextList:       texts,
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(payload); err != nil {
		return nil, fmt.Errorf("translate: encode request: %w", err)
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func translateOnce(ctx context.Context, httpClient *http.Client, endpoint string, body []byte, want int) ([]string, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, false, fmt.Errorf("translate: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)

	resp, err := httpClient.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, false, fmt.Errorf("translate: request canceled: %w", ctxErr)
		}
		return nil, true, fmt.Errorf("translate: network error: %w", err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, false, fmt.Errorf("translate: read response: %w", ctxErr)
		}
		return nil, true, fmt.Errorf("translate: read response: %w", err)
	}

	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, true, httpStatusError(resp.StatusCode, respBody)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false, httpStatusError(resp.StatusCode, respBody)
	}

	var parsed translateResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, false, fmt.Errorf("translate: decode response: http_status=%d: %w", resp.StatusCode, err)
	}
	if isRejection(parsed.Msg) {
		return nil, true, apiError(resp.StatusCode, parsed.Code, parsed.Msg)
	}
	if parsed.Code != 0 {
		return nil, isRateLimitCode(parsed.Code), apiError(resp.StatusCode, parsed.Code, parsed.Msg)
	}

	list := parsed.Data.TranslationList
	if len(list) != want {
		return nil, false, fmt.Errorf("translate: response translation_list length %d does not match requested count %d (http_status=%d code=%d msg=%q)",
			len(list), want, resp.StatusCode, parsed.Code, truncateMsg(parsed.Msg))
	}
	translations := make([]string, len(list))
	for i, item := range list {
		if strings.TrimSpace(item.Translation) == "" {
			return nil, true, fmt.Errorf("translate: empty translation at index %d (http_status=%d code=%d msg=%q)",
				i, resp.StatusCode, parsed.Code, truncateMsg(parsed.Msg))
		}
		translations[i] = item.Translation
	}
	return translations, false, nil
}

func httpStatusError(status int, body []byte) error {
	var parsed translateResponse
	if err := json.Unmarshal(body, &parsed); err == nil && (parsed.Code != 0 || parsed.Msg != "") {
		return fmt.Errorf("translate: http status %d: code=%d msg=%q", status, parsed.Code, truncateMsg(parsed.Msg))
	}
	return fmt.Errorf("translate: http status %d", status)
}

func apiError(status, code int, msg string) error {
	return fmt.Errorf("translate: api error: http_status=%d code=%d msg=%q", status, code, truncateMsg(msg))
}

func isRateLimitCode(code int) bool {
	return code == codeRateLimit1 || code == codeRateLimit2 || code == codeRateLimit3
}

func isRejection(msg string) bool {
	return strings.EqualFold(strings.TrimSpace(msg), "rejection")
}

func truncateMsg(s string) string {
	const maxMsgRunes = 200
	runes := []rune(s)
	if len(runes) <= maxMsgRunes {
		return s
	}
	return string(runes[:maxMsgRunes]) + "..."
}

func backoffDelay(base time.Duration, attempt int) time.Duration {
	if base <= 0 {
		return 0
	}
	const maxDelay = 30 * time.Second
	delay := base
	for i := 0; i < attempt; i++ {
		if delay >= maxDelay/2 {
			return maxDelay
		}
		delay *= 2
	}
	if delay > maxDelay {
		return maxDelay
	}
	return delay
}

func waitRetry(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
