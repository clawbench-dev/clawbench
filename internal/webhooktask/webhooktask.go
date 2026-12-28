// Package webhooktask holds the pure helpers behind the webhook trigger mode of
// scheduled tasks: the request context rendered above the prompt, the token
// used as the task's public address, and the lookup by that token.
//
// It lives outside internal/service on purpose — archguard rule 5 says a file
// in service must touch the session runtime, and nothing here does (see
// docs/plans/2026-12-18-service-decoupling-design.md). The service package
// keeps thin forwarding names so callers read the same as before.
package webhooktask

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"clawbench/internal/i18n"
	"clawbench/internal/model"
	"clawbench/internal/textutil"
)

// BodyMaxRunes bounds the request body before it enters the prompt.
//
// A webhook is a machine-to-machine call: the caller may POST anything (a
// GitHub payload, a build log, a whole JSON document). Without a cap one
// verbose payload would consume the task's entire context window and push the
// instruction out. The limit matches the mail / forge body cap.
const BodyMaxRunes = 4000

// EventContext is what a webhook-triggered run knows about the request that
// caused it. It is rendered as a read-only block above the task's prompt, the
// same shape as the forge EventContext and MailEventContext.
type EventContext struct {
	// ContentType is the request's Content-Type header as received ("" when
	// the caller sent none).
	ContentType string
	// ReceivedAt is the server-side receive time, rendered for the prompt.
	ReceivedAt string
	// Body is the request body, already truncated to BodyMaxRunes.
	Body string
	// URL is empty for webhooks (there is no public link); kept so the
	// execution payload writer has one shape for every trigger kind.
	URL string
}

// RenderEventContext renders the block prepended to the task prompt.
func RenderEventContext(wc EventContext) string {
	var b strings.Builder
	b.WriteString("## " + i18n.BackgroundText("WebhookContextHeader") + "\n")
	writeCtxLine(&b, i18n.BackgroundText("WebhookContextContentType"), wc.ContentType)
	writeCtxLine(&b, i18n.BackgroundText("WebhookContextReceivedAt"), wc.ReceivedAt)
	if body := strings.TrimSpace(wc.Body); body != "" {
		b.WriteString("- " + i18n.BackgroundText("WebhookContextBody") + ":\n")
		for _, line := range strings.Split(body, "\n") {
			b.WriteString("  > " + line + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func writeCtxLine(b *strings.Builder, label, value string) {
	if strings.TrimSpace(value) == "" {
		return
	}
	b.WriteString("- " + label + ": " + value + "\n")
}

// ApplyTemplateVars substitutes the webhook placeholders a task prompt may
// use. Unknown placeholders are left untouched (same convention as the mail
// variables).
func ApplyTemplateVars(prompt string, wc EventContext) string {
	replacer := strings.NewReplacer(
		"{{webhookBody}}", wc.Body,
		"{{webhookContentType}}", wc.ContentType,
		"{{webhookReceivedAt}}", wc.ReceivedAt,
	)
	return replacer.Replace(prompt)
}

// NewBodyContext builds the context for one webhook request: the raw body
// truncated for the prompt plus the request metadata.
func NewBodyContext(contentType string, body []byte, now time.Time) EventContext {
	return EventContext{
		ContentType: contentType,
		ReceivedAt:  now.Format("2006-01-02 15:04:05"),
		Body:        textutil.TruncateRunes(strings.TrimSpace(string(body)), BodyMaxRunes, "\n"+i18n.BackgroundText("WebhookContextTruncated")),
	}
}

// GenerateToken returns a new random webhook token (32 bytes, hex).
//
// The token is the sole credential of the public webhook endpoint, so it must
// be unguessable. 32 bytes of crypto/rand is the same strength the share-link
// tokens use.
func GenerateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate webhook token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// ValidateTask checks the configuration of a webhook-triggered task. The token
// is the only requirement: it is the task's address.
func ValidateTask(task *model.ScheduledTask) error {
	if strings.TrimSpace(task.WebhookToken) == "" {
		return errors.New("webhook trigger requires a token")
	}
	return nil
}
