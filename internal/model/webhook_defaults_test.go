package model

import "testing"

func TestNormalizeWebhook_Defaults(t *testing.T) {
	var cfg WebhookConfig
	NormalizeWebhook(&cfg)

	if cfg.Method != "POST" {
		t.Errorf("Method = %q, want POST", cfg.Method)
	}
	if cfg.Format != "json" {
		t.Errorf("Format = %q, want json", cfg.Format)
	}
	if cfg.TitleField != "title" || cfg.BodyField != "body" {
		t.Errorf("field names = %q/%q, want title/body", cfg.TitleField, cfg.BodyField)
	}
	if cfg.TimeoutSeconds != 10 {
		t.Errorf("TimeoutSeconds = %d, want 10", cfg.TimeoutSeconds)
	}
	if cfg.RetryCount != 0 {
		t.Errorf("RetryCount = %d, want 0", cfg.RetryCount)
	}
}

func TestNormalizeWebhook_CanonicalizesMethodAndFormat(t *testing.T) {
	cfg := WebhookConfig{Method: " put ", Format: " FORM "}
	NormalizeWebhook(&cfg)

	if cfg.Method != "PUT" {
		t.Errorf("Method = %q, want PUT", cfg.Method)
	}
	if cfg.Format != "form" {
		t.Errorf("Format = %q, want form", cfg.Format)
	}
}

func TestNormalizeWebhook_DoesNotCorrectUnknownValues(t *testing.T) {
	// An unknown method is a configuration error the sender reports. Silently
	// rewriting it would hide the mistake.
	cfg := WebhookConfig{Method: "DELETE", Format: "xml"}
	NormalizeWebhook(&cfg)

	if cfg.Method != "DELETE" {
		t.Errorf("Method = %q, want DELETE (unchanged)", cfg.Method)
	}
	if cfg.Format != "xml" {
		t.Errorf("Format = %q, want xml (unchanged)", cfg.Format)
	}
}

func TestNormalizeWebhook_ClampsTimeoutAndRetries(t *testing.T) {
	cfg := WebhookConfig{TimeoutSeconds: 600, RetryCount: 99}
	NormalizeWebhook(&cfg)

	if cfg.TimeoutSeconds != 60 {
		t.Errorf("TimeoutSeconds = %d, want 60", cfg.TimeoutSeconds)
	}
	if cfg.RetryCount != 3 {
		t.Errorf("RetryCount = %d, want 3", cfg.RetryCount)
	}

	cfg = WebhookConfig{TimeoutSeconds: -5, RetryCount: -1}
	NormalizeWebhook(&cfg)

	if cfg.TimeoutSeconds != 10 {
		t.Errorf("TimeoutSeconds = %d, want 10", cfg.TimeoutSeconds)
	}
	if cfg.RetryCount != 0 {
		t.Errorf("RetryCount = %d, want 0", cfg.RetryCount)
	}
}

func TestNormalizeWebhook_TrimsURL(t *testing.T) {
	cfg := WebhookConfig{URL: "  https://example.com/hook  "}
	NormalizeWebhook(&cfg)

	if cfg.URL != "https://example.com/hook" {
		t.Errorf("URL = %q", cfg.URL)
	}
}
