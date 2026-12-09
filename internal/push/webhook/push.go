// Package webhook pushes notifications to one user-supplied HTTP endpoint.
//
// Unlike the three IM channels this channel has no subscriber list: the target
// is the URL itself, so there is nothing to fan out. It still obeys the two
// gates every channel shares — push_mode must select it, and a connected UI
// suppresses the send — so "I am looking at the app" behaves the same here as
// it does for DingTalk/Feishu/WeChat.
package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
)

// previewMaxRunes bounds the response preview carried in a notification. A
// webhook receiver has no documented size limit, so the cap exists to keep one
// chatty turn from posting a multi-megabyte body to someone else's server.
const previewMaxRunes = 4000

// responseSnippetMaxBytes bounds how much of a failing response is quoted in
// the error/log line.
const responseSnippetMaxBytes = 512

// clientChecker is set once at startup via RegisterClientChecker, then read-only.
var clientChecker common.ConnectedClientChecker

// sendBudget bounds one whole delivery, retries included. A notification that
// has not landed in half a minute is stale anyway, and every producer calls
// this synchronously, so an unbounded retry schedule would just hold that
// goroutine. Hitting the budget drops the message, like common.FanOut does.
const sendBudget = 30 * time.Second

// retryBackoff waits before attempt N+1 and reports whether the budget still
// allows another attempt. A variable so tests do not have to sleep.
var retryBackoff = func(ctx context.Context, attempt int) bool {
	timer := time.NewTimer(time.Duration(attempt) * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// RegisterClientChecker wires the "a UI is open" probe used for suppression.
func RegisterClientChecker(c common.ConnectedClientChecker) { clientChecker = c }

// IsStarted reports whether the Webhook channel is selected and configured.
func IsStarted() bool {
	return common.PushMode() == "webhook" && model.ConfigInstance.Webhook.URL != ""
}

// PushMessage sends a notification whose title and body the caller rendered.
func PushMessage(title, body string) bool {
	return send(title, body)
}

// PushSessionEvent renders and sends a session terminal event. The three IM
// channels each lay the card out differently; here the body is plain text
// because the receiver's rendering is unknown.
func PushSessionEvent(sessionID, status, sessionTitle, responsePreview, projectPath, toolName, toolInput string) bool {
	var title, body string
	switch status {
	case "completed", "cancelled":
		if status == "completed" {
			title = common.T("PushSessionCompleted")
		} else {
			title = common.T("PushSessionCancelled")
		}
		body = joinLines(
			common.LabelValuePlain(common.T("PushLabelSession"), sessionTitle),
			common.LabelValuePlain(common.T("PushLabelProject"), projectPath),
			truncatePreview(responsePreview),
		)
	case "permission_pending":
		title = common.T("PushActionRequired")
		body = joinLines(
			common.LabelValuePlain(common.T("PushLabelSession"), sessionTitle),
			common.LabelValuePlain(common.T("PushLabelProject"), projectPath),
			common.PermissionDetailText(toolName, toolInput),
		)
	default:
		return false
	}
	return send(title, body)
}

// PushTaskEvent renders and sends a scheduled-task run event.
func PushTaskEvent(taskID, status, taskName, responsePreview, projectPath string) bool {
	var title string
	switch status {
	case "running":
		title = common.T("PushTaskStarted")
	case "completed":
		title = common.T("PushTaskCompleted")
	case "failed":
		title = common.T("PushTaskFailed")
	case "cancelled":
		title = common.T("PushTaskCancelled")
	default:
		return false
	}
	body := joinLines(
		common.LabelValuePlain(common.T("PushLabelTask"), taskName),
		common.LabelValuePlain(common.T("PushLabelProject"), projectPath),
		truncatePreview(responsePreview),
	)
	return send(title, body)
}

// send gates the notification and delivers it, retrying as configured.
//
// Retry policy: network errors and 5xx are retried; a 4xx is a client-side
// configuration problem (bad URL, rejected token) that will fail identically
// on every attempt, so it stops immediately.
func send(title, body string) bool {
	cfg := model.ConfigInstance.Webhook
	if common.PushMode() != "webhook" {
		slog.Info("webhook: push skipped", "reason", "push-mode", "mode", common.PushMode(), "title", title)
		return false
	}
	if cfg.URL == "" {
		slog.Info("webhook: push skipped", "reason", "no-url", "title", title)
		return false
	}
	if title == "" {
		return false
	}
	if clientChecker != nil && clientChecker.HasConnectedClients() {
		slog.Info("webhook: push skipped", "reason", "client-online", "title", title)
		return false
	}

	payload := buildPayload(cfg, title, body)
	headers := parsePairs(cfg.Headers, "headers")
	attempts := cfg.RetryCount + 1

	// One budget for the whole delivery, retries included. Every producer calls
	// this synchronously (fire-and-forget), so an unbounded schedule would hold
	// that goroutine for timeout×(retries+1) plus backoff — up to a minute with
	// the maximum settings. Hitting the budget just drops the notification, the
	// same way common.FanOut does.
	ctx, cancel := context.WithTimeout(context.Background(), sendBudget)
	defer cancel()

	var lastErr error
	for attempt := range attempts {
		if attempt > 0 && !retryBackoff(ctx, attempt) {
			break
		}
		err := deliver(ctx, cfg, payload, headers)
		if err == nil {
			slog.Info("webhook: sent", "host", safeHost(cfg.URL), "title", title, "attempt", attempt+1)
			return true
		}
		lastErr = err
		if !retryable(err) {
			break
		}
	}
	slog.Warn("webhook: send failed",
		"host", safeHost(cfg.URL), "error", lastErr, "attempts", attempts, "title", title)
	return false
}

// deliver performs one HTTP attempt.
func deliver(parent context.Context, cfg model.WebhookConfig, payload, headers map[string]string) error {
	method := strings.ToUpper(strings.TrimSpace(cfg.Method))
	body, contentType, err := encodeBody(cfg.Format, payload)
	if err != nil {
		return err
	}

	target := cfg.URL
	// GET has no body: the same fields travel as query parameters. Sending a
	// body on GET is ignored by many receivers (or rejected), so this is the
	// only shape that works for the self-hosted services that ask for GET.
	if method == http.MethodGet {
		target, err = appendQuery(target, payload)
		if err != nil {
			return err
		}
		body = nil
	} else if method != http.MethodPost && method != http.MethodPut {
		return fmt.Errorf("unsupported method %q (expected POST, GET or PUT)", cfg.Method)
	}

	ctx, cancel := context.WithTimeout(parent, time.Duration(cfg.TimeoutSeconds)*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	req.Header.Set("User-Agent", "ClawBench-Webhook")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, responseSnippetMaxBytes))
	return &statusError{code: resp.StatusCode, body: strings.TrimSpace(string(snippet))}
}

// statusError is a non-2xx response. 4xx is permanent (configuration), 5xx is
// worth another attempt.
type statusError struct {
	code int
	body string
}

func (e *statusError) Error() string {
	if e.body == "" {
		return fmt.Sprintf("HTTP %d", e.code)
	}
	return fmt.Sprintf("HTTP %d: %s", e.code, e.body)
}

func retryable(err error) bool {
	var se *statusError
	if errors.As(err, &se) {
		return se.code >= 500
	}
	return true // network / timeout errors
}

// encodeBody returns the request body and Content-Type for one payload.
func encodeBody(format string, payload map[string]string) ([]byte, string, error) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "json":
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, "", fmt.Errorf("encode json: %w", err)
		}
		return b, "application/json", nil
	case "form":
		values := url.Values{}
		for key, value := range payload {
			values.Set(key, value)
		}
		return []byte(values.Encode()), "application/x-www-form-urlencoded", nil
	default:
		return nil, "", fmt.Errorf("unsupported format %q (expected json or form)", format)
	}
}

// buildPayload assembles the fields sent for one notification. Constant fields
// are laid down first so the title/body mapping always wins — a user who names
// a constant field "title" meant to override the default name, not the content.
func buildPayload(cfg model.WebhookConfig, title, body string) map[string]string {
	payload := parsePairs(cfg.Fields, "fields")
	payload[cfg.TitleField] = title
	payload[cfg.BodyField] = body
	return payload
}

// parsePairs turns "Key: Value" lines into a map. Blank lines are skipped; a
// line without a colon cannot be represented, so it is logged (by line number,
// never by content — a header line usually carries a token) and dropped.
func parsePairs(raw, source string) map[string]string {
	out := make(map[string]string)
	for i, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			slog.Warn("webhook: ignoring malformed line", "source", source, "line", i+1)
			continue
		}
		out[key] = strings.TrimSpace(value)
	}
	return out
}

// appendQuery adds the payload to a URL's query string, preserving any query
// the user already put in the URL (some services key on it).
func appendQuery(raw string, payload map[string]string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("parse url: %w", err)
	}
	q := u.Query()
	for key, value := range payload {
		q.Set(key, value)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// safeHost is what goes into logs: scheme and host only, because the URL may
// carry a token in its path or query.
func safeHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func joinLines(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "\n\n")
}

func truncatePreview(text string) string {
	if text == "" || utf8.RuneCountInString(text) <= previewMaxRunes {
		return text
	}
	return string([]rune(text)[:previewMaxRunes]) + "…"
}

// TestSend delivers one probe notification with the given configuration,
// bypassing the push-mode and client-online gates: the settings page calls it
// before the values are saved, and the user is necessarily looking at the UI.
//
// It runs through the same payload assembly as a real notification so a
// successful test means the real path works too.
func TestSend(ctx context.Context, cfg model.WebhookConfig) error {
	model.NormalizeWebhook(&cfg)
	if cfg.URL == "" {
		return errors.New("webhook URL is required")
	}
	// A probe reports the first failure; waiting out a retry budget would just
	// make the settings page spin.
	cfg.RetryCount = 0
	payload := buildPayload(cfg, common.T("PushWebhookTestTitle"), common.T("PushWebhookTestBody"))
	return deliver(ctx, cfg, payload, parsePairs(cfg.Headers, "headers"))
}
