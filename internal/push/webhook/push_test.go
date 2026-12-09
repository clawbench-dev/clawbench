package webhook

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
)

// setupWebhook points ConfigInstance at a test configuration and restores it.
func setupWebhook(t *testing.T, cfg model.WebhookConfig) {
	t.Helper()
	origMode := model.ConfigInstance.PushMode
	origCfg := model.ConfigInstance.Webhook
	model.ConfigInstance.PushMode = "webhook"
	model.ConfigInstance.Webhook = cfg
	t.Cleanup(func() {
		model.ConfigInstance.PushMode = origMode
		model.ConfigInstance.Webhook = origCfg
	})
}

// noBackoff makes retries instant for the duration of a test.
func noBackoff(t *testing.T) {
	t.Helper()
	orig := retryBackoff
	retryBackoff = func(context.Context, int) bool { return true }
	t.Cleanup(func() { retryBackoff = orig })
}

func setClientOnline(t *testing.T, online bool) {
	t.Helper()
	orig := clientChecker
	clientChecker = fakeChecker(online)
	t.Cleanup(func() { clientChecker = orig })
}

type fakeChecker bool

func (f fakeChecker) HasConnectedClients() bool { return bool(f) }

func TestPushMessage_JSONPayload(t *testing.T) {
	var got map[string]string
	var contentType, method, userAgent string
	var headerToken string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		contentType = r.Header.Get("Content-Type")
		userAgent = r.Header.Get("User-Agent")
		headerToken = r.Header.Get("X-Token")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL:            srv.URL,
		Method:         "POST",
		Format:         "json",
		TitleField:     "title",
		BodyField:      "body",
		Headers:        "X-Token: secret\n",
		Fields:         "source: clawbench\nlevel: info",
		TimeoutSeconds: 5,
	})

	if !PushMessage("hello", "world") {
		t.Fatal("expected PushMessage to succeed")
	}
	if method != http.MethodPost {
		t.Errorf("method = %q, want POST", method)
	}
	if contentType != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", contentType)
	}
	if headerToken != "secret" {
		t.Errorf("X-Token = %q, want secret", headerToken)
	}
	if !strings.Contains(userAgent, "ClawBench") {
		t.Errorf("User-Agent = %q, want ClawBench marker", userAgent)
	}
	if got["title"] != "hello" || got["body"] != "world" {
		t.Errorf("payload = %v, want title/body", got)
	}
	if got["source"] != "clawbench" || got["level"] != "info" {
		t.Errorf("constant fields missing from payload: %v", got)
	}
}

func TestPushMessage_FormPayload(t *testing.T) {
	var form url.Values
	var contentType string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType = r.Header.Get("Content-Type")
		_ = r.ParseForm()
		form = r.PostForm
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL: srv.URL, Method: "POST", Format: "form",
		TitleField: "title", BodyField: "body", TimeoutSeconds: 5,
	})

	if !PushMessage("hi", "there") {
		t.Fatal("expected PushMessage to succeed")
	}
	if contentType != "application/x-www-form-urlencoded" {
		t.Errorf("Content-Type = %q", contentType)
	}
	if form.Get("title") != "hi" || form.Get("body") != "there" {
		t.Errorf("form = %v", form)
	}
}

func TestPushMessage_GETPutsFieldsInQuery(t *testing.T) {
	var got url.Values
	var method string
	var hadBody bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		got = r.URL.Query()
		body, _ := io.ReadAll(r.Body)
		hadBody = len(body) > 0
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL: srv.URL + "?keep=1", Method: "GET", Format: "json",
		TitleField: "title", BodyField: "body", TimeoutSeconds: 5,
	})

	if !PushMessage("hi", "there") {
		t.Fatal("expected PushMessage to succeed")
	}
	if method != http.MethodGet {
		t.Errorf("method = %q, want GET", method)
	}
	if hadBody {
		t.Error("GET request must not carry a body")
	}
	if got.Get("title") != "hi" || got.Get("body") != "there" {
		t.Errorf("query = %v", got)
	}
	if got.Get("keep") != "1" {
		t.Errorf("existing query parameter was dropped: %v", got)
	}
}

func TestPushMessage_CustomFieldNames(t *testing.T) {
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL: srv.URL, Method: "POST", Format: "json",
		TitleField: "subject", BodyField: "message", TimeoutSeconds: 5,
	})

	if !PushMessage("hello", "world") {
		t.Fatal("expected PushMessage to succeed")
	}
	if got["subject"] != "hello" || got["message"] != "world" {
		t.Errorf("payload = %v, want subject/message", got)
	}
	if _, ok := got["title"]; ok {
		t.Error("default title field should not be sent when mapped elsewhere")
	}
}

func TestPushMessage_SkippedWhenModeIsNotWebhook(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{URL: srv.URL, Method: "POST", Format: "json", TimeoutSeconds: 5})
	model.ConfigInstance.PushMode = "dingtalk"

	if PushMessage("hello", "world") {
		t.Error("expected false when push_mode is not webhook")
	}
	if called {
		t.Error("request must not be sent")
	}
}

func TestPushMessage_SkippedWhenClientOnline(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{URL: srv.URL, Method: "POST", Format: "json", TimeoutSeconds: 5})
	setClientOnline(t, true)

	if PushMessage("hello", "world") {
		t.Error("expected false when a client is online")
	}
	if called {
		t.Error("request must not be sent while a UI is connected")
	}
}

func TestPushMessage_RetriesOn5xx(t *testing.T) {
	noBackoff(t)
	var mu sync.Mutex
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		attempts++
		n := attempts
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL: srv.URL, Method: "POST", Format: "json", TimeoutSeconds: 5, RetryCount: 1,
	})

	if !PushMessage("hello", "world") {
		t.Fatal("expected the retry to succeed")
	}
	if attempts != 2 {
		t.Errorf("attempts = %d, want 2", attempts)
	}
}

func TestPushMessage_DoesNotRetryOn4xx(t *testing.T) {
	noBackoff(t)
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL: srv.URL, Method: "POST", Format: "json", TimeoutSeconds: 5, RetryCount: 3,
	})

	if PushMessage("hello", "world") {
		t.Error("expected failure on 400")
	}
	if attempts != 1 {
		t.Errorf("attempts = %d, want 1 (4xx is not retryable)", attempts)
	}
}

func TestPushMessage_UnsupportedMethodFails(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{URL: srv.URL, Method: "DELETE", Format: "json", TimeoutSeconds: 5})

	if PushMessage("hello", "world") {
		t.Error("expected failure for an unsupported method")
	}
	if called {
		t.Error("request must not be sent")
	}
}

func TestPushMessage_MalformedHeaderLineIsSkipped(t *testing.T) {
	var token string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token = r.Header.Get("X-Token")
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL: srv.URL, Method: "POST", Format: "json", TimeoutSeconds: 5,
		Headers: "this line has no colon\nX-Token: ok",
	})

	if !PushMessage("hello", "world") {
		t.Fatal("expected the valid header to still be sent")
	}
	if token != "ok" {
		t.Errorf("X-Token = %q, want ok", token)
	}
}

func TestPushSessionEvent_Completed(t *testing.T) {
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL: srv.URL, Method: "POST", Format: "json",
		TitleField: "title", BodyField: "body", TimeoutSeconds: 5,
	})

	if !PushSessionEvent("s1", "completed", "My Session", "the answer", "/proj", "Bash", "") {
		t.Fatal("expected PushSessionEvent to succeed")
	}
	if got["title"] != common.T("PushSessionCompleted") {
		t.Errorf("title = %q", got["title"])
	}
	for _, want := range []string{"My Session", "/proj", "the answer"} {
		if !strings.Contains(got["body"], want) {
			t.Errorf("body %q does not contain %q", got["body"], want)
		}
	}
}

func TestPushSessionEvent_UnknownStatusIgnored(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{URL: srv.URL, Method: "POST", Format: "json", TimeoutSeconds: 5})

	if PushSessionEvent("s1", "running", "S", "p", "/proj", "", "") {
		t.Error("expected false for a non-terminal status")
	}
	if called {
		t.Error("request must not be sent")
	}
}

func TestPushTaskEvent_Completed(t *testing.T) {
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL: srv.URL, Method: "POST", Format: "json",
		TitleField: "title", BodyField: "body", TimeoutSeconds: 5,
	})

	if !PushTaskEvent("t1", "completed", "Nightly", "done", "/proj") {
		t.Fatal("expected PushTaskEvent to succeed")
	}
	if got["title"] != common.T("PushTaskCompleted") {
		t.Errorf("title = %q", got["title"])
	}
	for _, want := range []string{"Nightly", "/proj", "done"} {
		if !strings.Contains(got["body"], want) {
			t.Errorf("body %q does not contain %q", got["body"], want)
		}
	}
}

func TestTestSend_UsesFormValuesAndIgnoresGates(t *testing.T) {
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
	}))
	defer srv.Close()

	// Deliberately leave push_mode at "native" and a client online: the probe
	// must still send, because it is testing unsaved form values.
	origMode := model.ConfigInstance.PushMode
	origCfg := model.ConfigInstance.Webhook
	model.ConfigInstance.PushMode = "native"
	model.ConfigInstance.Webhook = model.WebhookConfig{}
	t.Cleanup(func() {
		model.ConfigInstance.PushMode = origMode
		model.ConfigInstance.Webhook = origCfg
	})
	setClientOnline(t, true)

	err := TestSend(context.Background(), model.WebhookConfig{
		URL: srv.URL, Method: "POST", Format: "json",
		TitleField: "title", BodyField: "body", TimeoutSeconds: 5,
	})
	if err != nil {
		t.Fatalf("TestSend: %v", err)
	}
	if got["title"] != common.T("PushWebhookTestTitle") {
		t.Errorf("title = %q", got["title"])
	}
	if got["body"] != common.T("PushWebhookTestBody") {
		t.Errorf("body = %q", got["body"])
	}
}

func TestTestSend_RequiresURL(t *testing.T) {
	if err := TestSend(context.Background(), model.WebhookConfig{}); err == nil {
		t.Error("expected an error when URL is empty")
	}
}
