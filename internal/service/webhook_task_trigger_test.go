package service

import (
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
)

// TestGenerateWebhookToken_UniqueAndHex asserts the token is long, hex and
// different on every call — it is the sole credential of a public endpoint.
func TestGenerateWebhookToken_UniqueAndHex(t *testing.T) {
	a, err := GenerateWebhookToken()
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	b, err := GenerateWebhookToken()
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if len(a) != 64 {
		t.Fatalf("token length = %d, want 64 hex chars (32 bytes)", len(a))
	}
	if a == b {
		t.Fatal("two generated tokens are identical")
	}
	for _, r := range a {
		if !strings.ContainsRune("0123456789abcdef", r) {
			t.Fatalf("token contains non-hex rune %q", r)
		}
	}
}

// TestValidateWebhookTask_RequiresToken asserts a webhook task without a token
// is refused: the token IS the task's address.
func TestValidateWebhookTask_RequiresToken(t *testing.T) {
	if err := validateWebhookTask(&model.ScheduledTask{}); err == nil {
		t.Fatal("empty token must be rejected")
	}
	if err := validateWebhookTask(&model.ScheduledTask{WebhookToken: "abc"}); err != nil {
		t.Fatalf("non-empty token must pass, got %v", err)
	}
}

// TestRenderWebhookEventContext_RendersMetadataAndBody asserts the read-only
// block above the prompt carries the request metadata and indents the body.
func TestRenderWebhookEventContext_RendersMetadataAndBody(t *testing.T) {
	wc := WebhookEventContext{
		ContentType: "application/json",
		ReceivedAt:  "2026-12-26 10:00:00",
		Body:        "{\"a\":1}\nsecond line",
	}
	out := RenderWebhookEventContext(wc)
	for _, want := range []string{"application/json", "2026-12-26 10:00:00", "> {\"a\":1}", "> second line"} {
		if !strings.Contains(out, want) {
			t.Fatalf("rendered context missing %q:\n%s", want, out)
		}
	}
	// Empty fields are omitted rather than rendered as dangling labels.
	if strings.Contains(RenderWebhookEventContext(WebhookEventContext{}), "Content-Type") {
		t.Fatal("empty Content-Type must not render a line")
	}
}

// TestApplyWebhookTemplateVars asserts the prompt placeholders are substituted
// and unknown ones are left alone.
func TestApplyWebhookTemplateVars(t *testing.T) {
	wc := WebhookEventContext{ContentType: "text/plain", ReceivedAt: "t0", Body: "hello"}
	got := applyWebhookTemplateVars("{{webhookBody}} / {{webhookContentType}} / {{webhookReceivedAt}} / {{other}}", wc)
	if got != "hello / text/plain / t0 / {{other}}" {
		t.Fatalf("got %q", got)
	}
}

// TestNewWebhookBodyContext_TruncatesBody asserts a huge body is capped before
// it can flood the prompt.
func TestNewWebhookBodyContext_TruncatesBody(t *testing.T) {
	huge := strings.Repeat("x", webhookBodyMaxRunes+500)
	wc := NewWebhookBodyContext("text/plain", []byte(huge), time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
	if n := len([]rune(wc.Body)); n > webhookBodyMaxRunes+80 {
		t.Fatalf("body rune length = %d, want capped near %d", n, webhookBodyMaxRunes)
	}
	if !strings.Contains(wc.Body, "…") {
		t.Fatal("truncated body must carry a marker")
	}
}

// TestGateScriptInput_WebhookVars asserts the webhook env vars are set only for
// a webhook run and the body travels on stdin.
func TestGateScriptInput_WebhookVars(t *testing.T) {
	task := &model.ScheduledTask{TriggerMode: "webhook", Name: "w", ID: 3}
	wc := &WebhookEventContext{ContentType: "application/json", ReceivedAt: "t0", Body: "payload"}
	in := gateScriptInput(task, nil, nil, wc)
	if in.Env["CLAWBENCH_WEBHOOK_CONTENT_TYPE"] != "application/json" {
		t.Fatalf("missing webhook content type env, got %v", in.Env)
	}
	if in.Env["CLAWBENCH_WEBHOOK_RECEIVED_AT"] != "t0" {
		t.Fatalf("missing webhook received-at env, got %v", in.Env)
	}
	if in.Stdin != "payload" {
		t.Fatalf("stdin = %q, want the request body", in.Stdin)
	}
	if in.Env["CLAWBENCH_TRIGGER"] != "webhook" {
		t.Fatalf("CLAWBENCH_TRIGGER = %q, want webhook", in.Env["CLAWBENCH_TRIGGER"])
	}

	// The same vars must NOT appear for a cron run.
	cron := gateScriptInput(&model.ScheduledTask{TriggerMode: "cron"}, nil, nil, nil)
	if _, ok := cron.Env["CLAWBENCH_WEBHOOK_CONTENT_TYPE"]; ok {
		t.Fatal("webhook env leaked into a cron run")
	}
}
