package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"clawbench/internal/model"
)

var longReply = strings.Repeat("已完成卸载与核验：\n- **示例应用** 已卸载，释放约 2 GiB。\n- 共享文件未改动。磁盘剩余 12 GiB。\n- 待办已标记完成。\n", 6)

func mockHelper(t *testing.T, handle http.HandlerFunc) {
	t.Helper()
	prev, providers := model.ConfigInstance.HelperModel, model.ListProviders()
	srv := httptest.NewServer(handle)
	t.Cleanup(func() {
		srv.Close()
		model.ConfigInstance.HelperModel = prev
		model.ReplaceProviders(providers)
	})
	id := int64(44)
	model.ReplaceProviders([]*model.Provider{{ID: id, Name: "test", Protocol: model.ProviderProtocolOpenAI, BaseURL: srv.URL}})
	model.ConfigInstance.HelperModel = model.HelperModelConfig{ProviderID: &id, Model: "test"}
}

func TestSMSCompletionRetriesUseOneSummary(t *testing.T) {
	var calls, posts atomic.Int32
	mockHelper(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 2 || req.Messages[1].Content != smsText(longReply) {
			t.Error("expected only the cleaned reply after the system prompt")
		}
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"示例应用已卸载，释放 2 GiB，剩余 12 GiB。"}}]}`)
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]string
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if payload["body"] != "清理磁盘 · 示例应用已卸载，释放 2 GiB，剩余 12 GiB。" || payload["title"] == "" || payload["body"] != r.URL.Query().Get("s") {
			t.Errorf("payload: %v", payload)
		}
		if posts.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer srv.Close()
	setupWebhook(t, model.WebhookConfig{URL: srv.URL + "?s={{sms_summary}}", Body: `{"title":"{{title}}","body":"{{ sms_summary }}"}`, RetryCount: 1})
	noBackoff(t)
	if !PushSessionEvent("s1", "completed", "清理磁盘", longReply, "/private/path", "", "") || calls.Load() != 1 || posts.Load() != 2 {
		t.Fatalf("calls=%d posts=%d", calls.Load(), posts.Load())
	}
}

func TestSMSOnlyOnRequestedCompletions(t *testing.T) {
	mockHelper(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected AI request") })
	received := make(chan string, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		received <- string(raw)
	}))
	defer srv.Close()
	setupWebhook(t, model.WebhookConfig{URL: srv.URL, Format: "text", Body: "{{body}}"})
	if !PushTaskEvent("1", "completed", "task", longReply, "/proj") || !strings.Contains(<-received, longReply) {
		t.Fatal("default body changed")
	}
	model.ConfigInstance.Webhook.Body = "{{sms_summary}}"
	if !PushTaskEvent("1", "completed", "备份", "**校验通过**。", "/proj") || <-received != "备份 · 校验通过。" {
		t.Fatal("short reply")
	}
	if !PushTaskEvent("1", "failed", "task", longReply, "/proj") || !strings.Contains(<-received, longReply) {
		t.Fatal("failure was shortened")
	}
	if !PushSessionEvent("s", "permission_pending", "session", "", "/proj", "Bash", "run") || !strings.Contains(<-received, "Bash") {
		t.Fatal("approval details lost")
	}
	if !PushMessage("notice", longReply) || <-received != longReply {
		t.Fatal("generic message changed")
	}
	if err := TestSend(context.Background(), model.ConfigInstance.Webhook); err != nil || <-received == "" {
		t.Fatal("test preview", err)
	}
	setClientOnline(t, true)
	if PushSessionEvent("s", "completed", "session", longReply, "/proj", "", "") || len(received) != 0 {
		t.Fatal("online send")
	}
	if usesSMSSummary(model.WebhookConfig{Method: "GET", Body: "{{sms_summary}}"}) || !usesSMSSummary(model.WebhookConfig{Headers: "X-Text: {{ sms_summary }}"}) {
		t.Fatal("template detection")
	}
}

func TestSMSFallback(t *testing.T) {
	event := completion{name: "会话", reply: longReply}
	want := fitSMS("会话 · "+smsText(longReply), smsUnits)
	check := func(ctx context.Context) {
		t.Helper()
		got := event.summary(ctx, "done", nil)
		if got != want || !strings.HasSuffix(got, "…") {
			t.Errorf("fallback = %q", got)
		}
	}
	check(context.Background()) // no model
	mockHelper(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"`+strings.Repeat("超长", smsUnits)+`"}}]}`)
	})
	check(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-ctx.Done()
	check(ctx)
	smsSlot <- struct{}{}
	defer func() { <-smsSlot }()
	check(context.Background())
	if (completion{}).summary(ctx, "done", nil) != "done" || (completion{name: "test"}).summary(ctx, "done", nil) != "test" {
		t.Fatal("empty reply")
	}
}

func TestSMSCompletionThresholdIncludesName(t *testing.T) {
	var calls atomic.Int32
	summary := strings.Repeat("校验通过。", 43)
	mockHelper(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"`+summary+`"}}]}`)
	})
	event := completion{name: "备份"}
	for _, size := range []int{200, 201, 210, 250} {
		event.reply = strings.Repeat("字", size-5) // name plus separator take five units
		if got := event.summary(context.Background(), "done", nil); got != "备份 · "+event.reply || calls.Load() != 0 {
			t.Fatalf("%d units should pass through, got %q, calls=%d", size, got, calls.Load())
		}
	}
	event.reply = strings.Repeat("字", 246)
	if got := event.summary(context.Background(), "done", nil); got != "备份 · "+summary || calls.Load() != 1 {
		t.Fatalf("251 units should request one summary, got %q, calls=%d", got, calls.Load())
	}
}

func TestSMSBudget(t *testing.T) {
	for _, s := range []string{
		strings.Repeat("📩", 125), strings.Repeat("文", 250), strings.Repeat("📩", 126),
		strings.Repeat("字", 249) + "📩", strings.Repeat("字", 248) + "📩x",
	} {
		got := fitSMS(s, smsUnits)
		if !utf8.ValidString(got) || len(utf16.Encode([]rune(got))) > smsUnits || (got == s) != (len(utf16.Encode([]rune(s))) <= smsUnits) {
			t.Errorf("fitSMS(%q)=%q", s, got)
		}
	}
}

// A slow provider must not prevent delivery, even without an explicit deadline
// from the caller. Shrink the helper timeout so the test does not sit through
// the real one; wait for request cancellation rather than sleeping in a server.
func TestSMSHelperDeadline(t *testing.T) {
	origTimeout := smsTimeout
	smsTimeout = 50 * time.Millisecond
	t.Cleanup(func() { smsTimeout = origTimeout })
	hit := make(chan struct{}, 1)
	mockHelper(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		hit <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			t.Error("helper request was not cancelled")
		}
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("summary") != fitSMS("备份 · "+smsText(longReply), smsUnits) {
			t.Error("expected the local excerpt")
		}
	}))
	defer srv.Close()
	setupWebhook(t, model.WebhookConfig{URL: srv.URL + "?summary={{sms_summary}}", Method: "GET"})
	if !PushTaskEvent("t1", "completed", "备份", longReply, "/tmp") || len(hit) != 1 {
		t.Error("timeout did not fall back to a GET notification")
	}
}

// Opening the UI while the helper request is in flight must skip delivery and
// say why, nothing is posted.
func TestSMSSecondGateLogsSkip(t *testing.T) {
	mockHelper(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"摘要"}}]}`)
	})
	var checks atomic.Int32
	gate := func() bool { return checks.Add(1) >= 2 }
	clientChecker = checkFunc(gate)
	t.Cleanup(func() { clientChecker = nil })
	var buf bytes.Buffer
	origLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(origLogger) })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected delivery") }))
	defer srv.Close()
	setupWebhook(t, model.WebhookConfig{URL: srv.URL, Format: "text", Body: "{{sms_summary}}"})
	if PushTaskEvent("t1", "completed", "备份", longReply, "/tmp") {
		t.Fatal("expected the delivery to be skipped")
	}
	if checks.Load() < 3 {
		t.Fatalf("online gate checked %d times, want first gate + pre-request recheck + post check", checks.Load())
	}
	if !strings.Contains(buf.String(), "webhook: push skipped") || !strings.Contains(buf.String(), "reason=client-online") {
		t.Fatalf("missing skip log: %s", buf.String())
	}
}

// The UI comes online after the first gate but before the helper request is
// sent: the pre-request recheck must skip the model and post nothing.
func TestSMSOnlineBeforeHelperRequestSkipsModel(t *testing.T) {
	var calls, checks atomic.Int32
	gate := func() bool { return checks.Add(1) > 1 }
	mockHelper(t, func(http.ResponseWriter, *http.Request) { calls.Add(1) })
	if got := askSMS(context.Background(), longReply, gate); got != "" || calls.Load() != 0 {
		t.Fatalf("summary=%q calls=%d", got, calls.Load())
	}
	if checks.Load() != 2 {
		t.Fatalf("online gate checked %d times, want first gate + pre-request recheck", checks.Load())
	}
}

// The short name in the summary is bounded to 10 UTF-16 units, not runes.
func TestSMSNameLimitedToTenUTF16Units(t *testing.T) {
	event := completion{name: strings.Repeat("😀", 8), reply: "完成"}
	got := event.summary(context.Background(), "done", nil)
	name, _, ok := strings.Cut(got, " · ")
	if !ok || len(utf16.Encode([]rune(name))) > 10 || !strings.HasSuffix(name, "…") {
		t.Fatalf("summary = %q", got)
	}
	if event.name != strings.Repeat("😀", 8) {
		t.Fatal("event must not be mutated")
	}
}

type checkFunc func() bool

func (f checkFunc) HasConnectedClients() bool { return f() }
