// Package webhook pushes notifications to one user-supplied HTTP endpoint.
//
// Unlike the three IM channels this channel has no subscriber list: the target
// is the URL itself, so there is nothing to fan out. It still obeys the two
// gates every channel shares — push_mode must select it, and a connected UI
// suppresses the send (unless push_always is on) — so "I am looking at the app"
// behaves the same here as it does for DingTalk/Feishu/WeChat.
//
// The request is a template rather than a fixed shape. Body (and the URL, and
// each header value) may contain {{title}} and {{body}}, which are replaced
// with the notification's text. That way a JSON API, a form endpoint and a
// plain-text topic are all just different templates, with no per-service
// adapter and no assumptions about field names.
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
	"path/filepath"
	"regexp"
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

// sendBudget bounds one whole delivery, retries included. A notification that
// has not landed in half a minute is stale anyway, and every producer calls
// this synchronously, so an unbounded retry schedule would just hold that
// goroutine. Hitting the budget drops the message, like common.FanOut does.
const sendBudget = 30 * time.Second

// clientChecker is set once at startup via RegisterClientChecker, then read-only.
var clientChecker common.ConnectedClientChecker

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

// placeholder matches the values a notification exposes: title, body, SMS
// summary, project name and project path. Anything else in double braces is left untouched: a
// template may legitimately carry {{something}} for a downstream system, and
// mangling it would be worse than leaving it alone.
var placeholder = regexp.MustCompile(`\{\{\s*(title|body|sms_summary|project_name|project_path)\s*\}\}`)

// RegisterClientChecker wires the "a UI is open" probe used for suppression.
func RegisterClientChecker(c common.ConnectedClientChecker) { clientChecker = c }

// IsStarted reports whether the Webhook channel is selected and configured.
func IsStarted() bool {
	return common.PushMode() == "webhook" && model.ConfigInstance.Webhook.URL != ""
}

// PushMessage sends a notification whose wording the caller already rendered.
// Project placeholders stay empty: only the session/task entry points know the
// project, and this shape carries rendered text only.
func PushMessage(title, body string) bool {
	return send(title, body, "", completion{})
}

// PushSessionEvent renders and sends a session terminal event. The three IM
// channels each lay the card out differently; here the body is plain text
// because the receiver's rendering is unknown — the template decides the shape.
func PushSessionEvent(sessionID, status, sessionTitle, responsePreview, projectPath, cardTitle, cardDetail string) bool {
	var title, body string
	switch status {
	case "completed", "cancelled": //nolint:goconst // push event status strings are domain values, not config constants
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
	case "card_pending":
		title = common.T("PushActionRequired")
		body = joinLines(
			common.LabelValuePlain(common.T("PushLabelSession"), sessionTitle),
			common.LabelValuePlain(common.T("PushLabelProject"), projectPath),
			common.CardPendingDetailText(cardTitle, cardDetail),
			common.T("PushOpenAppHint"),
		)
	default:
		return false
	}
	return send(title, body, projectPath, completion{status: status, name: sessionTitle, reply: responsePreview})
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
	return send(title, body, projectPath, completion{status: status, name: taskName, reply: responsePreview})
}

// clientOnline reports whether a UI client is connected, in which case
// notifications are suppressed. push_always turns the suppression off, exactly
// as it does for the three IM channels (common.FanOut).
func clientOnline() bool {
	if common.PushAlways() {
		return false
	}
	return clientChecker != nil && clientChecker.HasConnectedClients()
}

// send gates the notification and delivers it, retrying as configured.
//
// Retry policy: network errors and 5xx are retried; a 4xx is a client-side
// configuration problem (bad URL, rejected token) that will fail identically
// on every attempt, so it stops immediately.
func send(title, body, projectPath string, event completion) bool {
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
	if clientOnline() {
		slog.Info("webhook: push skipped", "reason", "client-online", "title", title)
		return false
	}
	if strings.EqualFold(strings.TrimSpace(cfg.Method), http.MethodGet) && !placeholder.MatchString(cfg.URL) {
		// GET has no body, so a template that only lives in Body would send
		// nothing at all. Say so instead of quietly posting an empty request.
		slog.Warn("webhook: GET request has no placeholders in the URL; the body template is not sent",
			"host", safeHost(cfg.URL), "title", title)
	}

	values := webhookValues(title, body, projectPath)
	attempts := cfg.RetryCount + 1
	ctx, cancel := context.WithTimeout(context.Background(), sendBudget)
	defer cancel()

	// Do this after suppression and only once, even when delivery is retried.
	if event.status == "completed" && usesSMSSummary(cfg) {
		values["sms_summary"] = event.summary(ctx, title, clientOnline)
		if clientOnline() {
			slog.Info("webhook: push skipped", "reason", "client-online", "title", title)
			return false
		}
	}

	var lastErr error
	for attempt := range attempts {
		if attempt > 0 && !retryBackoff(ctx, attempt) {
			break
		}
		err := deliver(ctx, cfg, values)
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
func deliver(parent context.Context, cfg model.WebhookConfig, values map[string]string) error {
	ctx, cancel := context.WithTimeout(parent, time.Duration(cfg.TimeoutSeconds)*time.Second)
	defer cancel()

	req, err := buildRequest(ctx, cfg, values)
	if err != nil {
		return err
	}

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

// buildRequest turns the configured template into one concrete request.
func buildRequest(ctx context.Context, cfg model.WebhookConfig, values map[string]string) (*http.Request, error) {
	method := strings.ToUpper(strings.TrimSpace(cfg.Method))
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodGet:
	default:
		return nil, fmt.Errorf("unsupported method %q (expected POST, GET or PUT)", cfg.Method)
	}

	escape, err := escaper(cfg.Format)
	if err != nil {
		return nil, err
	}

	target := renderURL(cfg.URL, values)

	// GET has no body: the same values must travel in the URL. Sending a body
	// on GET is ignored by many receivers (or rejected).
	var reqBody []byte
	if method != http.MethodGet {
		reqBody = []byte(render(cfg.Body, values, escape))
	}

	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(reqBody))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	if method != http.MethodGet {
		req.Header.Set("Content-Type", contentType(cfg.Format))
	}
	for key, value := range parsePairs(cfg.Headers, "headers") {
		// Flatten AFTER substitution: the template's own text is not escaped by
		// render, and a header value is single-line by definition.
		req.Header.Set(key, singleLine(render(value, values, raw)))
	}
	req.Header.Set("User-Agent", "ClawBench-Webhook")
	return req, nil
}

// escaper returns how a placeholder value must be escaped for the chosen body
// format. An unknown format is a configuration error, not something to guess.
func escaper(format string) (func(string) string, error) {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", model.WebhookFormatJSON:
		return escapeJSON, nil
	case model.WebhookFormatForm:
		return url.QueryEscape, nil
	case model.WebhookFormatText:
		return raw, nil
	default:
		return nil, fmt.Errorf("unsupported format %q (expected json, form or text)", format)
	}
}

func contentType(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case model.WebhookFormatForm:
		return "application/x-www-form-urlencoded"
	case model.WebhookFormatText:
		return "text/plain; charset=utf-8"
	default:
		return "application/json"
	}
}

// render substitutes the placeholders in one pass. A single pass matters: a
// value that itself contains "{{body}}" must not be expanded again.
func render(tmpl string, values map[string]string, escape func(string) string) string {
	return placeholder.ReplaceAllStringFunc(tmpl, func(m string) string {
		name := strings.TrimSpace(strings.Trim(m, "{}"))
		return escape(values[name])
	})
}

// webhookValues collects everything a template can reference. The project name
// is the last path segment: this package must not depend on the store, and the
// directory name is what the user recognizes the project by anyway.
func webhookValues(title, body, projectPath string) map[string]string {
	values := map[string]string{
		"title":        title,
		"body":         body,
		"sms_summary":  body, // Keep approvals, failures and other events intact.
		"project_name": "",
		"project_path": projectPath,
	}
	if projectPath != "" {
		values["project_name"] = filepath.Base(projectPath)
	}
	return values
}

// escapeJSON makes a value safe inside a JSON string literal (the quotes around
// the placeholder in the template are the user's).
//
// HTML escaping is off so the result matches the settings page's preview, which
// uses JSON.stringify: with the default encoder "<" would become "\u003c" on the
// wire and stay "<" in the preview.
func escapeJSON(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return s
	}
	out := strings.TrimSuffix(buf.String(), "\n")
	if len(out) < 2 {
		return s
	}
	return out[1 : len(out)-1]
}

func raw(s string) string { return s }

// singleLine flattens a value for use inside a header and removes the control
// characters net/http refuses to write. A body with a NUL byte would otherwise
// fail the whole request with a message that names no cause.
func singleLine(s string) string {
	flat := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, flat)
}

// renderURL substitutes placeholders in the URL with the escaping that fits
// where they land: a path segment needs PathEscape, a query value needs
// QueryEscape (PathEscape leaves &, = and # untouched, which would split the
// query and truncate it at the fragment).
func renderURL(tmpl string, values map[string]string) string {
	if i := strings.IndexByte(tmpl, '?'); i >= 0 {
		return render(tmpl[:i], values, url.PathEscape) +
			render(tmpl[i:], values, url.QueryEscape)
	}
	return render(tmpl, values, url.PathEscape)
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

// parsePairs turns "Key: Value" lines into a map. Blank lines are skipped; a
// line without a colon cannot be represented, so it is logged (by line number,
// never by content — a header line usually carries a token) and dropped.
func parsePairs(rawText, source string) map[string]string {
	out := make(map[string]string)
	for i, line := range strings.Split(rawText, "\n") {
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

// safeHost is what goes into logs: scheme and host only, because the URL may
// carry a token in its path or query.
func safeHost(rawURL string) string {
	u, err := url.Parse(rawURL)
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
// It runs through the same template assembly as a real notification so a
// successful test means the real path works too.
func TestSend(ctx context.Context, cfg model.WebhookConfig) error {
	model.NormalizeWebhook(&cfg)
	if cfg.URL == "" {
		return errors.New("webhook URL is required")
	}
	// A probe reports the first failure; waiting out a retry budget would just
	// make the settings page spin.
	cfg.RetryCount = 0
	return deliver(ctx, cfg, map[string]string{
		"title":        common.T("PushWebhookTestTitle"),
		"body":         common.T("PushWebhookTestBody"),
		"sms_summary":  common.T("PushWebhookTestBody"),
		"project_name": "my-app",
		"project_path": "/home/me/my-app",
	})
}
