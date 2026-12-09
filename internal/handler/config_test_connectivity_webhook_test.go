package handler

import (
	"context"
	"errors"
	"testing"

	"clawbench/internal/model"
)

// setupWebhookTest clears the live config and restores it, so resolveStringValue
// falls back to the form values rather than a value left over from another test.
func setupWebhookTest(t *testing.T) {
	t.Helper()
	orig := model.ConfigInstance.Webhook
	model.ConfigInstance.Webhook = model.WebhookConfig{}
	t.Cleanup(func() { model.ConfigInstance.Webhook = orig })
}

func TestTestWebhook_MissingURL(t *testing.T) {
	setupWebhookTest(t)
	result := testWebhook(context.Background(), map[string]any{"webhook.url": ""})
	if result.Success {
		t.Fatal("expected failure when URL is empty")
	}
	if result.Message != "Webhook URL is required" {
		t.Errorf("message = %q", result.Message)
	}
}

func TestTestWebhook_NotWired(t *testing.T) {
	setupWebhookTest(t)
	orig := webhookTester
	webhookTester = nil
	t.Cleanup(func() { webhookTester = orig })

	result := testWebhook(context.Background(), map[string]any{"webhook.url": "https://example.com/hook"})
	if result.Success {
		t.Fatal("expected failure when no tester is injected")
	}
}

func TestTestWebhook_PassesFormValues(t *testing.T) {
	setupWebhookTest(t)
	orig := webhookTester
	t.Cleanup(func() { webhookTester = orig })

	var got WebhookTestConfig
	webhookTester = func(_ context.Context, cfg WebhookTestConfig) error {
		got = cfg
		return nil
	}

	result := testWebhook(context.Background(), map[string]any{
		"webhook.url":             "https://example.com/hook",
		"webhook.method":          "PUT",
		"webhook.format":          "form",
		"webhook.title_field":     "subject",
		"webhook.body_field":      "message",
		"webhook.headers":         "X-Token: abc",
		"webhook.fields":          "source: clawbench",
		"webhook.timeout_seconds": float64(7),
	})
	if !result.Success {
		t.Fatalf("expected success, got %q", result.Message)
	}
	if got.URL != "https://example.com/hook" || got.Method != "PUT" || got.Format != "form" {
		t.Errorf("cfg = %+v", got)
	}
	if got.TitleField != "subject" || got.BodyField != "message" {
		t.Errorf("field mapping = %q/%q", got.TitleField, got.BodyField)
	}
	if got.Headers != "X-Token: abc" || got.Fields != "source: clawbench" {
		t.Errorf("headers/fields = %q/%q", got.Headers, got.Fields)
	}
	if got.TimeoutSeconds != 7 {
		t.Errorf("TimeoutSeconds = %d, want 7", got.TimeoutSeconds)
	}
}

func TestTestWebhook_ReportsTesterError(t *testing.T) {
	setupWebhookTest(t)
	orig := webhookTester
	t.Cleanup(func() { webhookTester = orig })

	webhookTester = func(context.Context, WebhookTestConfig) error {
		return errors.New("HTTP 401: unauthorized")
	}

	result := testWebhook(context.Background(), map[string]any{"webhook.url": "https://example.com/hook"})
	if result.Success {
		t.Fatal("expected failure")
	}
	if result.Message != "Webhook request failed: HTTP 401: unauthorized" {
		t.Errorf("message = %q", result.Message)
	}
}
