package service

import (
	"time"

	"clawbench/internal/model"
	"clawbench/internal/webhooktask"
)

// Webhook trigger helpers, exposed to the handler and plugin layers.
//
// The implementation lives in internal/webhooktask: archguard rule 5 says a
// file in internal/service must touch the session runtime, and these are pure
// helpers (request context, token) that never do (see
// docs/plans/2026-12-18-service-decoupling-design.md). The names below keep the
// historic service.Xxx spelling so callers read the same as before.

// WebhookEventContext is what a webhook-triggered run knows about the request
// that caused it.
type WebhookEventContext = webhooktask.EventContext

// RenderWebhookEventContext renders the block prepended to the task prompt.
func RenderWebhookEventContext(wc WebhookEventContext) string {
	return webhooktask.RenderEventContext(wc)
}

// applyWebhookTemplateVars substitutes the webhook placeholders a task prompt
// may use.
func applyWebhookTemplateVars(prompt string, wc WebhookEventContext) string {
	return webhooktask.ApplyTemplateVars(prompt, wc)
}

// NewWebhookBodyContext builds the context for one webhook request: the raw
// body truncated for the prompt plus the request metadata.
func NewWebhookBodyContext(contentType string, body []byte, now time.Time) WebhookEventContext {
	return webhooktask.NewBodyContext(contentType, body, now)
}

// GenerateWebhookToken returns a new random webhook token (32 bytes, hex).
func GenerateWebhookToken() (string, error) {
	return webhooktask.GenerateToken()
}

// validateWebhookTask checks the configuration of a webhook-triggered task.
func validateWebhookTask(task *model.ScheduledTask) error {
	return webhooktask.ValidateTask(task)
}
