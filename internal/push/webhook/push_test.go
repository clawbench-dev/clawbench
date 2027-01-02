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
	model.NormalizeWebhook(&cfg)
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

func TestPushMessage_DefaultJSONTemplate(t *testing.T) {
	var got map[string]string
	var contentType string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType = r.Header.Get("Content-Type")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{URL: srv.URL})

	if !PushMessage("hello", "world") {
		t.Fatal("expected PushMessage to succeed")
	}
	if contentType != "application/json" {
		t.Errorf("Content-Type = %q", contentType)
	}
	if got["title"] != "hello" || got["body"] != "world" {
		t.Errorf("payload = %v, want title/body", got)
	}
}

func TestPushMessage_CustomJSONTemplateEscapesValues(t *testing.T) {
	var raw []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ = io.ReadAll(r.Body)
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL: srv.URL,
		// A nested shape the old field-mapping config could not express.
		Body: `{"text":"{{title}}\n{{body}}","meta":{"source":"clawbench"}}`,
	})

	if !PushMessage(`say "hi"`, "line1\nline2 <tag>") {
		t.Fatal("expected PushMessage to succeed")
	}
	// The body must still be valid JSON with the quotes/newlines escaped.
	var got struct {
		Text string `json:"text"`
		Meta struct {
			Source string `json:"source"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("body is not valid JSON: %v\n%s", err, raw)
	}
	if got.Text != "say \"hi\"\nline1\nline2 <tag>" {
		t.Errorf("text = %q", got.Text)
	}
	if got.Meta.Source != "clawbench" {
		t.Errorf("constant field lost: %+v", got)
	}
	// HTML escaping is off so the preview and the wire agree.
	if strings.Contains(string(raw), `\u003c`) {
		t.Errorf("body HTML-escaped: %s", raw)
	}
}

func TestPushMessage_FormTemplate(t *testing.T) {
	var form url.Values
	var contentType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType = r.Header.Get("Content-Type")
		_ = r.ParseForm()
		form = r.PostForm
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL:    srv.URL,
		Format: model.WebhookFormatForm,
		Body:   "title={{title}}&desp={{body}}",
	})

	if !PushMessage("hi there", "a&b") {
		t.Fatal("expected PushMessage to succeed")
	}
	if contentType != "application/x-www-form-urlencoded" {
		t.Errorf("Content-Type = %q", contentType)
	}
	if form.Get("title") != "hi there" || form.Get("desp") != "a&b" {
		t.Errorf("form = %v", form)
	}
}

func TestPushMessage_TextTemplate(t *testing.T) {
	var body, contentType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType = r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		body = string(b)
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL:    srv.URL,
		Format: model.WebhookFormatText,
		Body:   "{{title}}\n---\n{{body}}",
	})

	if !PushMessage("hi", `raw "quotes" & <tags>`) {
		t.Fatal("expected PushMessage to succeed")
	}
	if contentType != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type = %q", contentType)
	}
	if body != "hi\n---\nraw \"quotes\" & <tags>" {
		t.Errorf("body = %q", body)
	}
}

func TestPushMessage_GETUsesURLPlaceholders(t *testing.T) {
	var got url.Values
	var method string
	var hadBody bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method = r.Method
		got = r.URL.Query()
		b, _ := io.ReadAll(r.Body)
		hadBody = len(b) > 0
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL:    srv.URL + "/push?keep=1&title={{title}}&body={{body}}",
		Method: "GET",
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

func TestPushMessage_URLPlaceholderIsPathEscaped(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL:    srv.URL + "/{{title}}/{{body}}",
		Method: "POST",
	})

	if !PushMessage("a b", "x/y") {
		t.Fatal("expected PushMessage to succeed")
	}
	if path != "/a b/x/y" {
		t.Errorf("decoded path = %q", path)
	}
}

func TestPushMessage_HeaderPlaceholdersAreSingleLine(t *testing.T) {
	var titleHeader, token string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		titleHeader = r.Header.Get("X-Title")
		token = r.Header.Get("X-Token")
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL:     srv.URL,
		Headers: "X-Title: {{title}}\nX-Token: abc",
	})

	if !PushMessage("line1\nline2", "body") {
		t.Fatal("expected PushMessage to succeed")
	}
	if titleHeader != "line1 line2" {
		t.Errorf("X-Title = %q, want newlines flattened", titleHeader)
	}
	if token != "abc" {
		t.Errorf("X-Token = %q", token)
	}
}

func TestPushMessage_TitleContainingPlaceholderIsNotExpandedTwice(t *testing.T) {
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{URL: srv.URL})

	// A single replacement pass must keep "{{body}}" as literal text.
	if !PushMessage("literal {{body}}", "real body") {
		t.Fatal("expected PushMessage to succeed")
	}
	if got["title"] != "literal {{body}}" {
		t.Errorf("title = %q", got["title"])
	}
}

func TestPushMessage_UnknownPlaceholderLeftAlone(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL:    srv.URL,
		Format: model.WebhookFormatText,
		Body:   "{{title}} {{downstream}}",
	})

	if !PushMessage("hi", "there") {
		t.Fatal("expected PushMessage to succeed")
	}
	if body != "hi {{downstream}}" {
		t.Errorf("body = %q", body)
	}
}

func TestPushMessage_SkippedWhenModeIsNotWebhook(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{URL: srv.URL})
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

	setupWebhook(t, model.WebhookConfig{URL: srv.URL})
	setClientOnline(t, true)

	if PushMessage("hello", "world") {
		t.Error("expected false when a client is online")
	}
	if called {
		t.Error("request must not be sent while a UI is connected")
	}
}

func TestPushMessage_PushAlwaysOverridesClientOnline(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{URL: srv.URL})
	setClientOnline(t, true)
	orig := model.ConfigInstance.PushAlways
	model.ConfigInstance.PushAlways = true
	t.Cleanup(func() { model.ConfigInstance.PushAlways = orig })

	if !PushMessage("hello", "world") {
		t.Error("push_always must send even while a client is online")
	}
	if !called {
		t.Error("request must be sent when push_always is on")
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

	setupWebhook(t, model.WebhookConfig{URL: srv.URL, RetryCount: 1})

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

	setupWebhook(t, model.WebhookConfig{URL: srv.URL, RetryCount: 3})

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

	setupWebhook(t, model.WebhookConfig{URL: srv.URL, Method: "DELETE"})

	if PushMessage("hello", "world") {
		t.Error("expected failure for an unsupported method")
	}
	if called {
		t.Error("request must not be sent")
	}
}

func TestPushMessage_UnsupportedFormatFails(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{URL: srv.URL, Format: "xml"})

	if PushMessage("hello", "world") {
		t.Error("expected failure for an unsupported format")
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
		URL:     srv.URL,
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

	setupWebhook(t, model.WebhookConfig{URL: srv.URL})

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

	setupWebhook(t, model.WebhookConfig{URL: srv.URL})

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

	setupWebhook(t, model.WebhookConfig{URL: srv.URL})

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

	err := TestSend(context.Background(), model.WebhookConfig{URL: srv.URL})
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

func TestPushMessage_GETQueryPlaceholderEscapesReservedChars(t *testing.T) {
	var got url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.Query()
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL:    srv.URL + "/push?title={{title}}&body={{body}}",
		Method: "GET",
	})

	// "&", "=", "#" and spaces are common in session titles. Path escaping
	// would leave "&"/"=" alone (splitting the query) and truncate at "#".
	if !PushMessage("a&b=c#d e", "x") {
		t.Fatal("expected PushMessage to succeed")
	}
	if got.Get("title") != "a&b=c#d e" {
		t.Errorf("title = %q, want the full value", got.Get("title"))
	}
	if got.Get("body") != "x" {
		t.Errorf("body = %q", got.Get("body"))
	}
}

func TestPushMessage_HeaderValueDropsControlCharacters(t *testing.T) {
	var header string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header = r.Header.Get("X-Test")
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL:     srv.URL,
		Headers: "X-Test: a\x00b\x1fc",
	})

	if !PushMessage("hello", "world") {
		t.Fatal("expected PushMessage to succeed despite control characters")
	}
	if header != "abc" {
		t.Errorf("X-Test = %q, want control characters removed", header)
	}
}

func TestPushSessionEvent_ProjectPlaceholders(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL:    srv.URL,
		Format: model.WebhookFormatText,
		Body:   "{{project_name}}|{{project_path}}|{{title}}",
	})

	if !PushSessionEvent("s1", "completed", "S", "p", "/home/me/my-app", "", "") {
		t.Fatal("expected PushSessionEvent to succeed")
	}
	if body != "my-app|/home/me/my-app|"+common.T("PushSessionCompleted") {
		t.Errorf("body = %q", body)
	}
}

func TestPushMessage_ProjectPlaceholdersAreEmpty(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL:    srv.URL,
		Format: model.WebhookFormatText,
		Body:   "[{{project_name}}][{{project_path}}]",
	})

	if !PushMessage("hello", "world") {
		t.Fatal("expected PushMessage to succeed")
	}
	// PushMessage carries rendered text only, so project placeholders render
	// empty rather than leaking a previous notification's project.
	if body != "[][]" {
		t.Errorf("body = %q", body)
	}
}

func TestPushTaskEvent_ProjectPlaceholder(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
	}))
	defer srv.Close()

	setupWebhook(t, model.WebhookConfig{
		URL:    srv.URL,
		Format: model.WebhookFormatText,
		Body:   "{{project_name}}",
	})

	if !PushTaskEvent("t1", "completed", "Nightly", "done", "/srv/repos/billing") {
		t.Fatal("expected PushTaskEvent to succeed")
	}
	if body != "billing" {
		t.Errorf("body = %q", body)
	}
}
