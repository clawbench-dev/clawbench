package service

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"clawbench/internal/i18n"
	"clawbench/internal/store"
	"clawbench/internal/textutil"

	"clawbench/internal/model"
)

// webhookBodyMaxRunes bounds the request body before it enters the prompt.
//
// A webhook is a machine-to-machine call: the caller may POST anything (a
// GitHub payload, a build log, a whole JSON document). Without a cap one
// verbose payload would consume the task's entire context window and push the
// instruction out. The limit matches the mail / forge body cap.
const webhookBodyMaxRunes = 4000

// WebhookEventContext is what a webhook-triggered run knows about the request
// that caused it. It is rendered as a read-only block above the task's prompt,
// the same shape as the forge EventContext and MailEventContext.
type WebhookEventContext struct {
	// ContentType is the request's Content-Type header as received ("" when
	// the caller sent none).
	ContentType string
	// ReceivedAt is the server-side receive time, rendered for the prompt.
	ReceivedAt string
	// Body is the request body, already truncated to webhookBodyMaxRunes.
	Body string
	// URL is empty for webhooks (there is no public link); kept so the
	// execution payload writer has one shape for every trigger kind.
	URL string
}

// RenderWebhookEventContext renders the block prepended to the task prompt.
func RenderWebhookEventContext(wc WebhookEventContext) string {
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

// applyWebhookTemplateVars substitutes the webhook placeholders a task prompt
// may use. Unknown placeholders are left untouched (same convention as the
// mail variables).
func applyWebhookTemplateVars(prompt string, wc WebhookEventContext) string {
	replacer := strings.NewReplacer(
		"{{webhookBody}}", wc.Body,
		"{{webhookContentType}}", wc.ContentType,
		"{{webhookReceivedAt}}", wc.ReceivedAt,
	)
	return replacer.Replace(prompt)
}

// NewWebhookBodyContext builds the context for one webhook request: the raw
// body truncated for the prompt plus the request metadata.
func NewWebhookBodyContext(contentType string, body []byte, now time.Time) WebhookEventContext {
	return WebhookEventContext{
		ContentType: contentType,
		ReceivedAt:  now.Format("2006-01-02 15:04:05"),
		Body:        textutil.TruncateRunes(strings.TrimSpace(string(body)), webhookBodyMaxRunes, "\n"+i18n.BackgroundText("WebhookContextTruncated")),
	}
}

// GenerateWebhookToken returns a new random webhook token (32 bytes, hex).
//
// The token is the sole credential of the public webhook endpoint, so it must
// be unguessable. 32 bytes of crypto/rand is the same strength the share-link
// tokens use.
func GenerateWebhookToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate webhook token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// validateWebhookTask checks the configuration of a webhook-triggered task.
// The token is the only requirement: it is the task's address.
func validateWebhookTask(task *model.ScheduledTask) error {
	if strings.TrimSpace(task.WebhookToken) == "" {
		return errors.New("webhook trigger requires a token")
	}
	return nil
}

// GetTaskByWebhookToken resolves the task a public webhook call addresses.
//
// An unknown or empty token yields an error; callers must answer 404 without
// distinguishing "no such token" from "token belongs to a deleted task" so the
// endpoint cannot be used to probe for valid tokens.
func GetTaskByWebhookToken(token string) (*model.ScheduledTask, error) {
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("webhook token is empty")
	}
	var t model.ScheduledTask
	row := store.ReadDB().QueryRow(
		`SELECT `+taskFullColumns+`
		FROM scheduled_tasks s
		LEFT JOIN projects p ON p.id = s.project_id
		WHERE s.webhook_token = ?`,
		token,
	)
	if err := scanScheduledTask(&t, row.Scan); err != nil {
		return nil, err
	}
	return &t, nil
}

// RegenerateWebhookToken issues a fresh token for a webhook task, invalidating
// the old URL. Returns the new token.
func RegenerateWebhookToken(taskID int64) (string, error) {
	token, err := GenerateWebhookToken()
	if err != nil {
		return "", err
	}
	if _, err := store.WriteExec(
		"UPDATE scheduled_tasks SET webhook_token = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		token, taskID,
	); err != nil {
		return "", err
	}
	return token, nil
}

// TriggerTaskWithWebhookContext starts one webhook-triggered run in the
// background.
//
// Like the mail path it does NOT block: the HTTP caller is waiting for a quick
// answer and a run takes minutes. It returns false when the task is already
// running, so the endpoint can answer "busy" instead of silently dropping the
// call.
func (s *Scheduler) TriggerTaskWithWebhookContext(id int64, wc WebhookEventContext) bool {
	if s.TasksDisabled() {
		slog.Debug("webhook task suppressed: tasks are disabled", slog.Int64("task_id", id))
		return true
	}
	task, err := GetTaskByID(id)
	if err != nil {
		slog.Warn("webhook task not found", slog.Int64("task_id", id), slog.String("err", err.Error()))
		return true
	}
	if _, loaded := s.taskRunning.LoadOrStore(id, struct{}{}); loaded {
		slog.Info("webhook task deferred: already running", slog.Int64("task_id", id))
		return false
	}
	go s.executeTask(task, task.ProjectPath, "webhook", nil, nil, &wc)
	return true
}
