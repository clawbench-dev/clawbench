// Package secrettools exposes the saved credential vault to the model as
// ordinary tools. Nothing is listed in the system prompt: the model discovers
// credential names through secret_list and uses them through secret_http or
// secret_run, the same tool-calling path as every other tool.
package secrettools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"clawbench/internal/agentcore/tools"
	"clawbench/internal/secretredact"
	"clawbench/internal/secretrequest"
	"clawbench/internal/secretstore"
)

// Tool names. They deliberately do not use the MCPNamePrefix: these are
// first-party tools, even when a future MCP server exposes the same operations
// to third-party CLIs.
const (
	ToolList    = "secret_list"
	ToolHTTP    = "secret_http"
	ToolRun     = "secret_run"
	ToolRequest = "secret_request"
)

// Requester blocks until the user answers the credential prompt. Implemented by
// *secretrequest.Broker; an interface so tests can drive outcomes directly.
type Requester interface {
	Request(ctx context.Context, name, description, reason string) (secretrequest.Outcome, error)
}

const (
	defaultHTTPTimeoutSec = 30
	maxHTTPTimeoutSec     = 300
	maxHTTPResponseBytes  = 256 * 1024
)

// httpClient refuses redirects: a substituted secret in the original URL/header
// would otherwise be replayed to whatever host the redirect names.
var httpClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// JSON Schema keywords and type names shared by the tool specs below.
const (
	schemaType        = "type"
	schemaProperties  = "properties"
	schemaDescription = "description"
	schemaRequired    = "required"
	schemaAdditional  = "additionalProperties"
	schemaObject      = "object"
	schemaString      = "string"
	schemaInteger     = "integer"
)

// Tools builds the credential toolset backed by values (decrypted credentials
// for this turn). The redactor scrubs values from every output; callers also
// install the same redactor on the runner so other tools' output is scrubbed.
func Tools(values map[string]string, redactor *secretredact.Registry, requester Requester) []tools.Tool {
	if values == nil {
		values = make(map[string]string)
	}
	if requester == nil {
		requester = secretrequest.Default()
	}
	return []tools.Tool{
		listTool{},
		httpTool{values: values, redactor: redactor},
		runTool{values: values, redactor: redactor},
		requestTool{requester: requester, values: values, redactor: redactor},
	}
}

// placeholderRe matches $NAME and ${NAME}. Name grammar mirrors secretstore's
// environment-variable identifier rules.
var placeholderRe = regexp.MustCompile(`\$\{?([A-Z_][A-Z0-9_]*)\}?`)

// substitute replaces credential placeholders with their values. Unknown names
// are reported instead of left in place, so a typo is visible to the model
// rather than sent to the server literally.
func substitute(s string, values map[string]string) (string, error) {
	var missing []string
	seen := make(map[string]bool)
	out := placeholderRe.ReplaceAllStringFunc(s, func(match string) string {
		name := placeholderRe.FindStringSubmatch(match)[1]
		val, ok := values[name]
		if !ok {
			if !seen[name] {
				seen[name] = true
				missing = append(missing, name)
			}
			return match
		}
		return val
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("unknown credential(s): %s", strings.Join(missing, ", "))
	}
	return out, nil
}

func redact(reg *secretredact.Registry, s string) string {
	if reg == nil {
		return s
	}
	return reg.Redact(s)
}

// ── secret_list ──

type listTool struct{}

func (listTool) Name() string { return ToolList }

func (listTool) Snippet() string { return "List saved credentials (names and purposes only)" }

func (listTool) Guidelines() []string { return nil }

func (listTool) Spec() tools.Spec {
	return tools.Spec{
		Name: ToolList,
		Description: "List the saved credentials: their names and what each one is for. " +
			"The actual secret values are never returned. Reference a credential as $NAME.",
		Parameters: map[string]any{
			schemaType:       schemaObject,
			schemaProperties: map[string]any{},
		},
	}
}

func (listTool) Run(_ tools.Env, _ json.RawMessage) tools.Result {
	text, err := ListText()
	if err != nil {
		return tools.Result{Text: err.Error(), IsError: true}
	}
	return tools.Result{Text: text}
}

// ListText renders the saved credential names and purposes as plain text. It
// never reads or decrypts values.
func ListText() (string, error) {
	list, err := secretstore.List()
	if err != nil {
		return "", fmt.Errorf("could not list credentials: %w", err)
	}
	if len(list) == 0 {
		return "No credentials are saved.", nil
	}
	var b strings.Builder
	for _, m := range list {
		b.WriteString("- ")
		b.WriteString(m.Name)
		if m.Description != "" {
			b.WriteString(": ")
			b.WriteString(m.Description)
		}
		b.WriteString("\n")
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// ── secret_http ──

type httpTool struct {
	values   map[string]string
	redactor *secretredact.Registry
}

func (httpTool) Name() string { return ToolHTTP }

func (httpTool) Snippet() string {
	return "Make an HTTP request with $NAME credential placeholders filled in server-side"
}

func (httpTool) Guidelines() []string { return nil }

func (httpTool) Spec() tools.Spec {
	return tools.Spec{
		Name: ToolHTTP,
		Description: "Send an HTTP request. The url, header values and body may contain $NAME placeholders; " +
			"they are replaced with the saved credential value before sending. The response body is scrubbed " +
			"of credential values before it is returned to you.",
		Parameters: map[string]any{
			schemaType: schemaObject,
			schemaProperties: map[string]any{
				"method": map[string]any{
					schemaType:        schemaString,
					schemaDescription: "HTTP method (GET, POST, PUT, DELETE, ...). Defaults to GET.",
				},
				"url": map[string]any{
					schemaType:        schemaString,
					schemaDescription: "Request URL. May contain $NAME placeholders.",
				},
				"headers": map[string]any{
					"type":            "object",
					schemaDescription: "Optional request headers. Header values may contain $NAME placeholders.",
					schemaAdditional:  map[string]any{schemaType: schemaString},
				},
				"body": map[string]any{
					schemaType:        schemaString,
					schemaDescription: "Optional request body. May contain $NAME placeholders.",
				},
				"timeout": map[string]any{
					schemaType:        schemaInteger,
					schemaDescription: fmt.Sprintf("Timeout in seconds. Default %d.", defaultHTTPTimeoutSec),
				},
			},
			schemaRequired: []string{"url"},
		},
	}
}

type httpArgs struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
	Timeout int               `json:"timeout"`
}

func (t httpTool) Run(env tools.Env, raw json.RawMessage) tools.Result {
	var args httpArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return tools.Result{Text: fmt.Sprintf("invalid arguments: %v", err), IsError: true}
	}
	if strings.TrimSpace(args.URL) == "" {
		return tools.Result{Text: "url is required", IsError: true}
	}
	method := strings.ToUpper(strings.TrimSpace(args.Method))
	if method == "" {
		method = http.MethodGet
	}

	req, cancel, err := t.buildRequest(env, method, args)
	if err != nil {
		return tools.Result{Text: redact(t.redactor, err.Error()), IsError: true}
	}
	defer cancel()

	resp, err := httpClient.Do(req)
	if err != nil {
		return tools.Result{Text: redact(t.redactor, fmt.Sprintf("request failed: %v", err)), IsError: true}
	}
	defer func() { _ = resp.Body.Close() }()

	text, err := formatResponse(resp)
	if err != nil {
		return tools.Result{Text: redact(t.redactor, err.Error()), IsError: true}
	}
	return tools.Result{
		Text:    redact(t.redactor, text),
		Display: method + " " + args.URL,
	}
}

// buildRequest substitutes credential placeholders into the URL, headers and
// body and returns a request bound to the call's deadline. The caller cancels
// via the returned func.
func (t httpTool) buildRequest(env tools.Env, method string, args httpArgs) (*http.Request, context.CancelFunc, error) {
	target, err := substitute(args.URL, t.values)
	if err != nil {
		return nil, nil, err
	}
	body, err := substitute(args.Body, t.values)
	if err != nil {
		return nil, nil, err
	}
	headers := make(map[string]string, len(args.Headers))
	for k, v := range args.Headers {
		sub, serr := substitute(v, t.values)
		if serr != nil {
			return nil, nil, serr
		}
		headers[k] = sub
	}
	if verr := validateTargetURL(target); verr != nil {
		return nil, nil, verr
	}

	base := env.Ctx
	if base == nil {
		base = context.Background()
	}
	timeout := args.Timeout
	if timeout <= 0 {
		timeout = defaultHTTPTimeoutSec
	}
	if timeout > maxHTTPTimeoutSec {
		timeout = maxHTTPTimeoutSec
	}
	ctx, cancel := context.WithTimeout(base, time.Duration(timeout)*time.Second)

	req, err := http.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	if err != nil {
		cancel()
		return nil, nil, fmt.Errorf("could not build request: %w", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req, cancel, nil
}

// validateTargetURL rejects non-HTTP schemes and link-local metadata endpoints.
// Loopback/private targets stay allowed (calling a local service is a normal
// use case); link-local is where cloud instance credentials live.
func validateTargetURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported url scheme %q (use http or https)", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("url has no host")
	}
	if strings.EqualFold(host, "metadata.google.internal") {
		return fmt.Errorf("link-local metadata addresses are not allowed")
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast()) {
		return fmt.Errorf("link-local addresses are not allowed")
	}
	return nil
}

// formatResponse renders the status line and a capped response body.
func formatResponse(resp *http.Response) (string, error) {
	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPResponseBytes+1))
	if err != nil {
		return "", fmt.Errorf("could not read response: %w", err)
	}
	truncated := len(rawBody) > maxHTTPResponseBytes
	if truncated {
		rawBody = rawBody[:maxHTTPResponseBytes]
	}
	var out strings.Builder
	fmt.Fprintf(&out, "HTTP %s\n", resp.Status)
	if loc := resp.Header.Get("Location"); loc != "" {
		fmt.Fprintf(&out, "Location: %s\n", loc)
	}
	if len(rawBody) == 0 {
		out.WriteString("(empty response body)")
	} else {
		out.Write(rawBody)
	}
	if truncated {
		fmt.Fprintf(&out, "\n[... response truncated at %d bytes ...]", maxHTTPResponseBytes)
	}
	return out.String(), nil
}

// ── secret_run ──

type runTool struct {
	values   map[string]string
	redactor *secretredact.Registry
}

func (runTool) Name() string { return ToolRun }

func (runTool) Snippet() string {
	return "Run a shell command with saved credentials available as $NAME environment variables"
}

func (runTool) Guidelines() []string { return nil }

func (runTool) Spec() tools.Spec {
	return tools.Spec{
		Name: ToolRun,
		Description: "Run a shell command in the working directory with all saved credentials injected as " +
			"environment variables (reference them as $NAME). Credential values in the output are replaced " +
			"with [已隐藏:NAME] before the output is returned to you. Runs with /bin/sh -c.",
		Parameters: map[string]any{
			schemaType: schemaObject,
			schemaProperties: map[string]any{
				"command": map[string]any{
					schemaType:        schemaString,
					schemaDescription: "Shell command to run. Saved credentials are available as environment variables.",
				},
				schemaDescription: map[string]any{
					schemaType:        schemaString,
					schemaDescription: "One short sentence describing what this command does, in the user's language.",
				},
				"timeout": map[string]any{
					schemaType:        schemaInteger,
					schemaDescription: "Timeout in seconds. Omit for the configured default.",
				},
			},
			schemaRequired: []string{"command", "description"},
		},
	}
}

func (t runTool) Run(env tools.Env, raw json.RawMessage) tools.Result {
	// Re-validate names right before injection: secretstore rejects reserved
	// names on save, and this second check keeps a bad row from ever reaching a
	// child environment.
	filtered := make(map[string]string, len(t.values))
	for name, val := range t.values {
		if err := secretstore.ValidateName(name); err != nil {
			continue
		}
		filtered[name] = val
	}
	res := tools.BashTool{Secrets: filtered}.Run(env, raw)
	res.Text = redact(t.redactor, res.Text)
	return res
}

// ── secret_request ──

type requestTool struct {
	requester Requester
	values    map[string]string
	redactor  *secretredact.Registry
}

func (requestTool) Name() string { return ToolRequest }

func (requestTool) Snippet() string {
	return "Ask the user to enter a missing credential (the value is never shown to you)"
}

func (requestTool) Guidelines() []string { return nil }

func (requestTool) Spec() tools.Spec {
	return tools.Spec{
		Name: ToolRequest,
		Description: "Ask the user to provide a credential that is not saved yet (an API key, token or password). " +
			"A masked input card appears in the UI; the user's value is stored directly and never returned to you. " +
			"You only receive whether it was saved. Use this instead of asking the user to paste secrets into chat.",
		Parameters: map[string]any{
			schemaType: schemaObject,
			schemaProperties: map[string]any{
				"name": map[string]any{
					schemaType:        schemaString,
					schemaDescription: "Credential name (uppercase letters, digits and underscores), e.g. OPENAI_API_KEY.",
				},
				schemaDescription: map[string]any{
					schemaType:        schemaString,
					schemaDescription: "What the credential is for, shown to the AI afterwards.",
				},
				"reason": map[string]any{
					schemaType:        schemaString,
					schemaDescription: "Why you need it right now, shown to the user on the input card.",
				},
			},
			schemaRequired: []string{"name", "description", "reason"},
		},
	}
}

type requestArgs struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Reason      string `json:"reason"`
}

func (t requestTool) Run(env tools.Env, raw json.RawMessage) tools.Result {
	var args requestArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return tools.Result{Text: fmt.Sprintf("invalid arguments: %v", err), IsError: true}
	}
	name := strings.TrimSpace(args.Name)
	description := strings.TrimSpace(args.Description)
	reason := strings.TrimSpace(args.Reason)
	if name == "" || reason == "" {
		return tools.Result{Text: "name and reason are required", IsError: true}
	}
	ctx := env.Ctx
	if ctx == nil {
		ctx = context.Background()
	}

	outcome, err := t.requester.Request(ctx, name, description, reason)
	if err != nil {
		return secretRequestFailure(name, err)
	}
	if outcome == secretrequest.OutcomeSaved {
		t.registerSaved(name)
		return tools.Result{Text: fmt.Sprintf("The user saved credential %s. You can now use it as $%s.", name, name)}
	}
	if outcome == secretrequest.OutcomeDeclined {
		return tools.Result{Text: fmt.Sprintf("The user declined to provide credential %s.", name), IsError: true}
	}
	return tools.Result{Text: fmt.Sprintf("Could not ask the user for credential %s.", name), IsError: true}
}

func secretRequestFailure(name string, err error) tools.Result {
	switch {
	case errors.Is(err, secretrequest.ErrAlreadyExists):
		return tools.Result{Text: fmt.Sprintf("Credential %s already exists; you can use it as $%s.", name, name)}
	case errors.Is(err, secretrequest.ErrNoClient):
		return tools.Result{Text: fmt.Sprintf("Cannot ask the user for credential %s: %v.", name, err), IsError: true}
	case errors.Is(err, secretrequest.ErrTimeout):
		return tools.Result{Text: fmt.Sprintf("Timed out waiting for the user to provide credential %s.", name), IsError: true}
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return tools.Result{Text: fmt.Sprintf("The request for credential %s was cancelled.", name), IsError: true}
	default:
		return tools.Result{Text: err.Error(), IsError: true}
	}
}

// registerSaved makes a credential the user just entered usable in the rest of
// THIS turn: the tool map and redaction registry were snapshotted before the
// user answered.
func (t requestTool) registerSaved(name string) {
	vals, err := secretstore.Resolve([]string{name})
	if err != nil {
		return
	}
	for k, v := range vals {
		t.values[k] = v
		if t.redactor != nil {
			t.redactor.Register(k, v)
		}
	}
}
