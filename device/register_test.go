package device

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func configureRegisterTest(t *testing.T, endpoints []string, attemptTimeout, totalTimeout time.Duration) {
	t.Helper()
	oldEndpoints := registerEndpoints
	oldAttempt := registerAttemptTimeout
	oldTotal := registerTotalTimeout
	registerEndpoints = endpoints
	if attemptTimeout > 0 {
		registerAttemptTimeout = attemptTimeout
	}
	if totalTimeout > 0 {
		registerTotalTimeout = totalTimeout
	}
	t.Cleanup(func() {
		registerEndpoints = oldEndpoints
		registerAttemptTimeout = oldAttempt
		registerTotalTimeout = oldTotal
	})
}

func TestNormalizeCredentialsAndToken(t *testing.T) {
	if got := NormalizeToken(""); got != ASRAppKey {
		t.Fatalf("NormalizeToken(\"\") = %q, want %q", got, ASRAppKey)
	}
	if got := NormalizeToken("wrong-key"); got != ASRAppKey {
		t.Fatalf("NormalizeToken(wrong) = %q, want %q", got, ASRAppKey)
	}
	if got := NormalizeToken(ASRAppKey); got != ASRAppKey {
		t.Fatalf("NormalizeToken(ASRAppKey) = %q", got)
	}

	NormalizeCredentials(nil)
	var nilCreds *DeviceCredentials
	NormalizeCredentials(nilCreds)

	creds := &DeviceCredentials{
		DeviceID:   "dev",
		InstallID:  "inst",
		CDID:       "cdid",
		OpenUDID:   "open",
		ClientUDID: "client",
		Token:      "",
	}
	NormalizeCredentials(creds)
	if creds.Token != ASRAppKey || creds.DeviceID != "dev" || creds.InstallID != "inst" ||
		creds.CDID != "cdid" || creds.OpenUDID != "open" || creds.ClientUDID != "client" {
		t.Fatalf("empty token normalized credentials = %+v", creds)
	}
	creds.Token = "legacy-app-key"
	NormalizeCredentials(creds)
	if creds.Token != ASRAppKey {
		t.Fatalf("wrong token normalized = %q, want %q", creds.Token, ASRAppKey)
	}

	if err := (&DeviceCredentials{}).GetToken(); err == nil {
		t.Fatal("GetToken with empty DeviceID should fail")
	}
	valid := &DeviceCredentials{DeviceID: "dev", Token: "legacy-app-key"}
	if err := valid.GetToken(); err != nil {
		t.Fatalf("GetToken: %v", err)
	}
	if valid.Token != ASRAppKey {
		t.Fatalf("GetToken token = %q, want %q", valid.Token, ASRAppKey)
	}
}

func TestRegisterPrimarySuccess(t *testing.T) {
	var fallbackCalls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if r.URL.Query().Get("aid") != "401734" {
			t.Errorf("aid = %q", r.URL.Query().Get("aid"))
		}
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("invalid request body: %v", err)
		}
		if payload["magic_tag"] != "ss_app_log" {
			t.Errorf("magic_tag = %v", payload["magic_tag"])
		}
		_, _ = io.WriteString(w, `{"device_id":123,"install_id":456}`)
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackCalls.Add(1)
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	defer fallback.Close()

	configureRegisterTest(t, []string{primary.URL, fallback.URL}, 0, 0)
	creds := NewCredentials()
	cdid, openUDID, clientUDID := creds.CDID, creds.OpenUDID, creds.ClientUDID
	if err := creds.Register(); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if creds.DeviceID != "123" || creds.InstallID != "456" {
		t.Fatalf("credentials = %+v", creds)
	}
	if creds.CDID != cdid || creds.OpenUDID != openUDID || creds.ClientUDID != clientUDID {
		t.Fatalf("Register modified identity fields: %+v", creds)
	}
	if fallbackCalls.Load() != 0 {
		t.Fatalf("fallback called %d times", fallbackCalls.Load())
	}
}

func TestRegisterFallbackOnHTTPError(t *testing.T) {
	var primaryCalls, fallbackCalls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryCalls.Add(1)
		http.Error(w, "bad gateway", http.StatusBadGateway)
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackCalls.Add(1)
		_, _ = io.WriteString(w, `{"device_id":0,"install_id":0,"device_id_str":"dev-abc","install_id_str":"inst-xyz"}`)
	}))
	defer fallback.Close()

	configureRegisterTest(t, []string{primary.URL, fallback.URL}, 0, 0)
	creds := NewCredentials()
	if err := creds.Register(); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if creds.DeviceID != "dev-abc" || creds.InstallID != "inst-xyz" {
		t.Fatalf("credentials = %+v", creds)
	}
	if primaryCalls.Load() != 1 || fallbackCalls.Load() != 1 {
		t.Fatalf("calls primary=%d fallback=%d", primaryCalls.Load(), fallbackCalls.Load())
	}
}

func TestRegisterAllEndpointsFail(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "primary down", http.StatusBadGateway)
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"device_id":0,"install_id":0}`)
	}))
	defer fallback.Close()

	configureRegisterTest(t, []string{primary.URL, fallback.URL}, 0, 0)
	creds := NewCredentials()
	err := creds.Register()
	if err == nil {
		t.Fatal("Register succeeded, want error")
	}
	msg := err.Error()
	if !strings.Contains(msg, primary.URL) || !strings.Contains(msg, fallback.URL) {
		t.Fatalf("error missing endpoint URLs: %s", msg)
	}
	if !strings.Contains(msg, "register http=502") || !strings.Contains(msg, "register failed: body=") {
		t.Fatalf("error missing per-endpoint details: %s", msg)
	}
	if creds.DeviceID != "" || creds.InstallID != "" {
		t.Fatalf("credentials modified on failure: %+v", creds)
	}
}

func TestRegisterFallbackAfterTimeout(t *testing.T) {
	var fallbackCalls atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(200 * time.Millisecond):
		}
	}))
	defer primary.Close()
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fallbackCalls.Add(1)
		_, _ = io.WriteString(w, `{"device_id":789,"install_id":1011}`)
	}))
	defer fallback.Close()

	configureRegisterTest(t, []string{primary.URL, fallback.URL}, 80*time.Millisecond, 2*time.Second)
	creds := NewCredentials()
	start := time.Now()
	if err := creds.Register(); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Register took %v, want fast fallback after timeout", elapsed)
	}
	if creds.DeviceID != "789" || creds.InstallID != "1011" {
		t.Fatalf("credentials = %+v", creds)
	}
	if fallbackCalls.Load() != 1 {
		t.Fatalf("fallback calls = %d", fallbackCalls.Load())
	}
}
