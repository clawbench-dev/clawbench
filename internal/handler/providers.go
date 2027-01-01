//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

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
	"strconv"
	"strings"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/providerhttp"
	"clawbench/internal/service"
	"clawbench/internal/summarize"
)

// providerResponse is the wire shape of a provider. It deliberately has no key
// field: every ordinary response (list, create, update) is secret-free by
// construction, so no path can leak a key by forgetting a flag.
const (
	jsonKeyModels = "models"
	// jsonKeyReason is the detail key writeLocalizedErrorf callers use to hand a
	// human-readable explanation to the client. Capitalised because it lands
	// verbatim in the error detail object the settings dialog reads.
	jsonKeyReason = "Reason"
	// strRole is the chat-message role key both the OpenAI and the Anthropic
	// probe bodies carry.
	strRole = "role"
)

type providerResponse struct {
	ID              int64           `json:"id"`
	Name            string          `json:"name"`
	Protocol        string          `json:"protocol"`
	BaseURL         string          `json:"baseUrl"`
	AuthMode        string          `json:"authMode"`
	PresetID        string          `json:"presetId,omitempty"`
	Models          []string        `json:"models"`
	DefaultModel    string          `json:"defaultModel,omitempty"`
	ContextWindows  map[string]int  `json:"contextWindows,omitempty"`
	VisionOverrides map[string]bool `json:"visionOverrides,omitempty"`
	WireAPI         string          `json:"wireApi"`
	Deployment      string          `json:"deployment,omitempty"`
	Backend         string          `json:"backend,omitempty"`
	Kind            string          `json:"kind,omitempty"`
	HasKey          bool            `json:"hasKey"`
	AgentCount      int             `json:"agentCount"`
	Agents          []string        `json:"agents,omitempty"`
	CreatedAt       string          `json:"createdAt,omitempty"`
	UpdatedAt       string          `json:"updatedAt,omitempty"`
}

// providerRevealResponse is the one reply that carries the stored key, and only
// for GET /api/providers/{id}?reveal=1 — the explicit "show me what is stored"
// request behind the eye button in the edit dialog.
type providerRevealResponse struct {
	providerResponse
	APIKey string `json:"apiKey"`
}

func toProviderResponse(p *model.Provider, usage map[int64]int, agents []string) providerResponse {
	return providerResponse{
		ID:              p.ID,
		Name:            p.Name,
		Protocol:        p.Protocol,
		BaseURL:         p.BaseURL,
		AuthMode:        p.AuthMode,
		PresetID:        p.PresetID,
		Models:          append([]string{}, p.Models...),
		DefaultModel:    p.DefaultModel,
		ContextWindows:  cloneIntMap(p.ContextWindows),
		VisionOverrides: cloneBoolMap(p.VisionOverrides),
		WireAPI:         p.WireAPI,
		Deployment:      p.Deployment,
		Backend:         p.Backend,
		Kind:            p.Kind,
		HasKey:          p.APIKey != "",
		AgentCount:      usage[p.ID],
		Agents:          agents,
		CreatedAt:       p.CreatedAt,
		UpdatedAt:       p.UpdatedAt,
	}
}

// cloneBoolMap copies a per-model flag map so a response never aliases the
// provider snapshot's own map.
func cloneBoolMap(in map[string]bool) map[string]bool {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]bool, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// cloneIntMap copies a per-model token map so the response never aliases the
// provider snapshot's own map (a caller mutating the JSON could otherwise write
// through to the cached row).
func cloneIntMap(in map[string]int) map[string]int {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]int, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// ServeProviders handles GET (list) and POST (create).
func ServeProviders(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		serveProvidersList(w, r)
	case http.MethodPost:
		serveProviderCreate(w, r)
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func serveProvidersList(w http.ResponseWriter, r *http.Request) {
	providers, err := service.ListProviders()
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	usage, err := service.ProviderUsageCounts()
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	agentNames, err := service.ProviderAgentNamesAll()
	if err != nil {
		// The names are decoration on the list card; a failure must not take
		// the whole provider list down with it.
		agentNames = nil
	}
	out := make([]providerResponse, 0, len(providers))
	for _, p := range providers {
		out = append(out, toProviderResponse(p, usage, agentNames[p.ID]))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"providers": out})
}

type providerCreateRequest struct {
	Name            string          `json:"name"`
	Protocol        string          `json:"protocol"`
	BaseURL         string          `json:"baseUrl"`
	APIKey          string          `json:"apiKey"`
	AuthMode        string          `json:"authMode"`
	PresetID        string          `json:"presetId"`
	Models          []string        `json:"models"`
	DefaultModel    string          `json:"defaultModel"`
	ContextWindows  map[string]int  `json:"contextWindows"`
	VisionOverrides map[string]bool `json:"visionOverrides"`
	WireAPI         string          `json:"wireApi"`
	Deployment      string          `json:"deployment"`
	Backend         string          `json:"backend"`
	Kind            string          `json:"kind"`
}

func serveProviderCreate(w http.ResponseWriter, r *http.Request) {
	var req providerCreateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	created, err := service.CreateProvider(model.Provider{
		Name:            req.Name,
		Protocol:        req.Protocol,
		BaseURL:         req.BaseURL,
		APIKey:          req.APIKey,
		AuthMode:        req.AuthMode,
		PresetID:        req.PresetID,
		Models:          req.Models,
		DefaultModel:    req.DefaultModel,
		ContextWindows:  req.ContextWindows,
		VisionOverrides: req.VisionOverrides,
		WireAPI:         req.WireAPI,
		Deployment:      req.Deployment,
		Backend:         req.Backend,
		Kind:            req.Kind,
	})
	if err != nil {
		writeProviderError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(toProviderResponse(created, map[int64]int{}, nil))
}

// ServeProviderSubRoutes dispatches /api/providers/{id} and the fixed
// sub-resources (/presets, /test). http.ServeMux prefers the longer exact
// pattern, so the fixed routes never reach this handler.
func ServeProviderSubRoutes(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/providers/")
	switch path {
	case "presets":
		serveProviderPresets(w, r)
		return
	case "test":
		serveProviderTest(w, r)
		return
	}
	// /api/providers/{id}/models — the model catalog a provider exposes.
	if idPart, sub, found := strings.Cut(path, "/"); found {
		if sub != jsonKeyModels {
			writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
			return
		}
		id, err := strconv.ParseInt(idPart, 10, 64)
		if err != nil || id <= 0 {
			writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
			return
		}
		serveProviderModels(w, r, id)
		return
	}
	id, err := strconv.ParseInt(path, 10, 64)
	if err != nil || id <= 0 {
		writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}

	switch r.Method {
	case http.MethodGet:
		p, err := service.GetProvider(id)
		if err != nil {
			writeProviderError(w, r, err)
			return
		}
		usage, _ := service.ProviderUsageCounts()
		names, _ := service.ProviderAgentNames(id)
		resp := toProviderResponse(p, usage, names)
		w.Header().Set("Content-Type", "application/json")
		// `reveal=1` is the only path that carries the stored key: the request
		// is authenticated and explicit, and the value never appears in the
		// list or in a write echo.
		if r.URL.Query().Get("reveal") == "1" {
			//nolint:gosec // G117: returning the key is the whole point of reveal=1.
			_ = json.NewEncoder(w).Encode(providerRevealResponse{providerResponse: resp, APIKey: p.APIKey})
			return
		}
		_ = json.NewEncoder(w).Encode(resp)
	case http.MethodPut, http.MethodPatch:
		serveProviderUpdate(w, r, id)
	case http.MethodDelete:
		serveProviderDelete(w, r, id)
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

type providerUpdateRequest struct {
	Name            *string          `json:"name"`
	Protocol        *string          `json:"protocol"`
	BaseURL         *string          `json:"baseUrl"`
	APIKey          *string          `json:"apiKey"`
	AuthMode        *string          `json:"authMode"`
	PresetID        *string          `json:"presetId"`
	Models          *[]string        `json:"models"`
	DefaultModel    *string          `json:"defaultModel"`
	ContextWindows  *map[string]int  `json:"contextWindows"`
	VisionOverrides *map[string]bool `json:"visionOverrides"`
	WireAPI         *string          `json:"wireApi"`
	Deployment      *string          `json:"deployment"`
	Backend         *string          `json:"backend"`
	Kind            *string          `json:"kind"`
	ClearAPIKey     bool             `json:"clearApiKey"`
}

func serveProviderUpdate(w http.ResponseWriter, r *http.Request, id int64) {
	var req providerUpdateRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	updated, err := service.UpdateProvider(id, service.ProviderPatch{
		Name:            req.Name,
		Protocol:        req.Protocol,
		BaseURL:         req.BaseURL,
		APIKey:          req.APIKey,
		AuthMode:        req.AuthMode,
		PresetID:        req.PresetID,
		Models:          req.Models,
		DefaultModel:    req.DefaultModel,
		ContextWindows:  req.ContextWindows,
		VisionOverrides: req.VisionOverrides,
		WireAPI:         req.WireAPI,
		Deployment:      req.Deployment,
		Backend:         req.Backend,
		Kind:            req.Kind,
		ClearAPIKey:     req.ClearAPIKey,
	})
	if err != nil {
		writeProviderError(w, r, err)
		return
	}
	usage, _ := service.ProviderUsageCounts()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(toProviderResponse(updated, usage, nil))
}

func serveProviderDelete(w http.ResponseWriter, r *http.Request, id int64) {
	// `detachAgents=1` is the settings page's "delete anyway": it has already
	// listed the bound agents in a confirmation dialog, so the references are
	// cleared in the same transaction instead of refusing the delete.
	detachAgents := r.URL.Query().Get("detachAgents") == "1"
	if err := service.DeleteProvider(id, detachAgents); err != nil {
		writeProviderError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeProviderError maps the service sentinels to HTTP status + i18n keys.
func writeProviderError(w http.ResponseWriter, r *http.Request, err error) {
	var conflict *service.ProviderProtocolConflictError
	var modelsConflict *service.ProviderModelsConflictError
	switch {
	case errors.Is(err, service.ErrProviderNotFound):
		writeLocalizedErrorf(w, r, http.StatusNotFound, "ProviderNotFound")
	case errors.Is(err, service.ErrProviderNameTaken):
		writeLocalizedErrorf(w, r, http.StatusConflict, "ProviderNameTaken")
	case errors.Is(err, service.ErrProviderInUse):
		writeLocalizedErrorf(w, r, http.StatusConflict, "ProviderInUse")
	case errors.Is(err, service.ErrProviderUsedBySummary):
		writeLocalizedErrorf(w, r, http.StatusConflict, "ProviderUsedBySummary")
	case errors.Is(err, service.ErrProviderInvalid):
		detail := map[string]any{jsonKeyReason: err.Error()}
		// Carry the offending field so the form can replace the raw reason with
		// its own wording ("this protocol cannot express that auth mode"). The
		// settings dialog branches on detail.field, which this response used to
		// never contain — its field-specific message was dead code.
		var fieldErr *service.ProviderFieldError
		if errors.As(err, &fieldErr) && fieldErr.Field != "" {
			detail["field"] = fieldErr.Field
		}
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ProviderInvalid", detail)
	case errors.As(err, &conflict):
		writeLocalizedErrorf(w, r, http.StatusConflict, "ProviderProtocolConflict",
			map[string]any{"Agents": strings.Join(conflict.AgentNames, ", ")})
	case errors.As(err, &modelsConflict):
		writeLocalizedErrorf(w, r, http.StatusConflict, "ProviderModelsRequired",
			map[string]any{"Agents": strings.Join(modelsConflict.AgentNames, ", ")})
	default:
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
	}
}

// ServeProviderPresets is registered separately so the settings page can offer
// a provider catalog without a round trip through /api/config.
func serveProviderPresets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"presets": model.ProviderPresets()})
}

type providerTestRequest struct {
	ID    int64  `json:"id"`
	Model string `json:"model"`
	// Unsaved values from the edit dialog. Empty means "use what is saved", so
	// an endpoint or key can be tested before it is written — the same rule
	// /api/config/test follows. Without them a user has to save a wrong key
	// before finding out it is wrong.
	Protocol string `json:"protocol"`
	BaseURL  string `json:"baseUrl"`
	APIKey   string `json:"apiKey"`
	AuthMode string `json:"authMode"`
	// WireAPI is included because it picks the endpoint: a provider switched to
	// Chat Completions but still saved as Responses would otherwise be probed at
	// the address the user just moved away from.
	WireAPI string `json:"wireApi"`
}

// serveProviderTest is a diagnostic, never a validation gate: the outcome is
// reported without changing any state.
//
//   - Without `model` it performs a best-effort GET {base}/models. A failure
//     here does not mean chat is broken — many gateways do not expose a
//     catalog.
//   - With `model` it sends one minimal chat request, which is the only thing
//     that answers "does this model actually work with this endpoint and key".
//     A gateway can list a model it cannot serve, and a model can be missing
//     from the list while working fine.
func serveProviderTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}
	var req providerTestRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	p, err := service.GetProvider(req.ID)
	if err != nil {
		writeProviderError(w, r, err)
		return
	}
	if req.Protocol != "" && !model.ValidProtocol(strings.ToLower(strings.TrimSpace(req.Protocol))) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ProviderInvalid",
			map[string]any{jsonKeyReason: "unknown protocol " + req.Protocol})
		return
	}
	if req.AuthMode != "" && !model.ValidAuthMode(strings.ToLower(strings.TrimSpace(req.AuthMode))) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ProviderInvalid",
			map[string]any{jsonKeyReason: "unknown auth mode " + req.AuthMode})
		return
	}
	if req.WireAPI != "" && !model.ValidWireAPI(strings.ToLower(strings.TrimSpace(req.WireAPI))) {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "ProviderInvalid",
			map[string]any{jsonKeyReason: "unknown wire api " + req.WireAPI})
		return
	}
	target := *p
	applyProviderTestOverrides(&target, req)
	if target.BaseURL == "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, watchMsgError: "provider has no base URL"})
		return
	}

	if req.Model != "" {
		reply, status, elapsed, probeErr := probeProviderModel(r.Context(), &target, req.Model)
		result := map[string]any{
			"ok":          probeErr == nil,
			jsonModel:     req.Model,
			jsonKeyStatus: status,
			"latencyMs":   elapsed.Milliseconds(),
		}
		if probeErr != nil {
			result[watchMsgError] = probeErr.Error()
		} else {
			result["reply"] = reply
		}
		writeJSON(w, http.StatusOK, result)
		return
	}

	models, windows, status, probeErr := probeProviderModels(r.Context(), &target)
	result := map[string]any{"ok": probeErr == nil, jsonKeyStatus: status}
	if probeErr != nil {
		result[watchMsgError] = probeErr.Error()
	} else {
		result["models"] = models
		if len(windows) > 0 {
			result["modelWindows"] = windows
		}
	}
	writeJSON(w, http.StatusOK, result)
}

// applyProviderTestOverrides folds the dialog's unsaved fields into the probe
// target. Empty values keep the saved row: the form cannot distinguish "cleared"
// from "untouched", and testing a cleared key is not a case worth supporting.
func applyProviderTestOverrides(p *model.Provider, req providerTestRequest) {
	if v := strings.TrimSpace(req.Protocol); v != "" {
		p.Protocol = strings.ToLower(v)
	}
	if v := strings.TrimSpace(req.BaseURL); v != "" {
		p.BaseURL = v
	}
	if v := strings.TrimSpace(req.APIKey); v != "" {
		p.APIKey = v
	}
	if v := strings.TrimSpace(req.AuthMode); v != "" {
		p.AuthMode = strings.ToLower(v)
	}
	if v := strings.TrimSpace(req.WireAPI); v != "" {
		p.WireAPI = strings.ToLower(v)
	}
}

// applyProviderAuth sets the credential header this provider's protocol and
// auth mode require. Shared by both probes so the header a test sends is
// exactly the one a real call sends — the two used to be written twice, and a
// gateway that only accepts one of the two headers turns that into a test that
// passes while every turn fails.
func applyProviderAuth(req *http.Request, p *model.Provider) {
	switch p.Protocol {
	case model.ProviderProtocolAnthropic:
		if p.AuthMode == model.ProviderAuthBearer {
			if p.APIKey != "" {
				req.Header.Set("Authorization", "Bearer "+p.APIKey)
			}
		} else if p.APIKey != "" {
			req.Header.Set("x-api-key", p.APIKey)
		}
		req.Header.Set("anthropic-version", "2023-06-01")
	case model.ProviderProtocolGemini:
		if p.AuthMode == model.ProviderAuthBearer {
			if p.APIKey != "" {
				req.Header.Set("Authorization", "Bearer "+p.APIKey)
			}
		} else if p.APIKey != "" {
			req.Header.Set("x-goog-api-key", p.APIKey)
		}
	default:
		if p.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+p.APIKey)
		}
	}
}

// providerProbePrompt is deliberately trivial: the probe measures whether the
// model answers at all, not how well it reasons, and a longer prompt would only
// add latency and cost to every click.
const providerProbePrompt = "Reply with the single word: ok"

// providerResponsesPath is the OpenAI Responses API endpoint. Kept here next to
// the probe that uses it: the agent core/client resolver has its own copy in
// its own package.
const providerResponsesPath = "/v1/responses"

// providerChatProbeTimeout bounds one model test. Generous compared with the
// catalog probe because this one waits for a generated token, and a reasoning
// model can take several seconds before its first output.
const providerChatProbeTimeout = 30 * time.Second

// probeProviderModel sends one minimal chat request and reports what came back.
// It speaks the provider's own wire protocol, so a model that only exists in
// the catalog (or a key that only works for /models) is caught here.
func probeProviderModel(ctx context.Context, p *model.Provider, modelID string) (string, int, time.Duration, error) {
	req, err := buildProviderProbeRequest(ctx, p, modelID)
	if err != nil {
		return "", 0, 0, err
	}
	client := &http.Client{Timeout: providerChatProbeTimeout}
	start := time.Now()
	resp, err := client.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		return "", 0, elapsed, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", resp.StatusCode, elapsed, providerProbeError(resp.StatusCode, body)
	}
	reply, err := providerProbeReply(body)
	if err != nil {
		return "", resp.StatusCode, elapsed, err
	}
	return clipProbeText(reply, 120), resp.StatusCode, elapsed, nil
}

func buildProviderProbeRequest(ctx context.Context, p *model.Provider, modelID string) (*http.Request, error) {
	var (
		endpoint string
		payload  map[string]any
	)
	switch p.Protocol {
	case model.ProviderProtocolAnthropic:
		endpoint = summarize.BuildEndpointURL(p.BaseURL, summarize.AnthropicMessagesPath)
		// max_tokens is mandatory for the Messages API.
		payload = map[string]any{
			jsonModel:    modelID,
			"max_tokens": 16,
			strMessages:  []map[string]string{{strRole: strUser, strContent: providerProbePrompt}},
		}
	case model.ProviderProtocolGemini:
		endpoint = geminiGenerateURL(p.BaseURL, modelID)
		payload = map[string]any{
			"contents":         []map[string]any{{"parts": []map[string]string{{liveNoteTextKey: providerProbePrompt}}}},
			"generationConfig": map[string]any{"maxOutputTokens": 16},
		}
	default:
		if p.WireAPI == model.ProviderWireResponses {
			// A provider set to the Responses API is probed there. Several
			// Codex-oriented gateways serve ONLY /v1/responses (they answer
			// /chat/completions with 404), so testing them on chat reported a
			// dead provider while every real turn worked.
			//
			// stream is not optional: some gateways reject a non-streamed
			// Responses request outright ("stream_required").
			endpoint = summarize.BuildEndpointURL(p.BaseURL, providerResponsesPath)
			payload = map[string]any{
				jsonModel: modelID,
				"input":   providerProbePrompt,
				"stream":  true,
				"store":   false,
			}
			break
		}
		endpoint = summarize.BuildEndpointURL(p.BaseURL, summarize.OpenAIChatCompletionsPath)
		// No max_tokens: the o-series and gpt-5 models reject it outright
		// ("Unsupported parameter"), which would fail a perfectly working
		// model. The prompt is short enough to bound the answer.
		payload = map[string]any{
			jsonModel:   modelID,
			strMessages: []map[string]string{{strRole: strUser, strContent: providerProbePrompt}},
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	applyProviderAuth(req, p)
	// The probe must send the same extra headers a real turn sends, or a
	// working provider fails its own test (OpenCode Go: 400 MissingSessionID).
	providerhttp.Apply(req, p.BaseURL, p.PresetID, "")
	return req, nil
}

// geminiGenerateURL resolves the generateContent endpoint for one model.
// Gemini's path carries the model, so summarize.BuildEndpointURL (which appends
// a fixed path) cannot be used here.
func geminiGenerateURL(baseURL, modelID string) string {
	base := strings.TrimRight(baseURL, "/")
	if base == "" {
		return ""
	}
	id := url.PathEscape(strings.TrimPrefix(modelID, "models/"))
	// A URL that already names a model is rewritten rather than used verbatim:
	// the probe must exercise the model that was clicked, not the one baked
	// into the endpoint.
	if idx := strings.LastIndex(base, "/models/"); idx >= 0 {
		return base[:idx] + "/models/" + id + ":generateContent"
	}
	parsed, err := url.Parse(base)
	if err == nil {
		switch path := strings.TrimRight(parsed.Path, "/"); {
		case path == "" || path == "/":
			return base + "/v1beta/models/" + id + ":generateContent"
		case isGeminiVersionPath(path):
			return base + "/models/" + id + ":generateContent"
		}
	}
	// A gateway mounted under its own namespace still expects the versioned
	// path after it, exactly as BuildEndpointURL does for the other protocols.
	return base + "/v1beta/models/" + id + ":generateContent"
}

func isGeminiVersionPath(path string) bool {
	switch path[strings.LastIndex(path, "/")+1:] {
	case "v1", "v1beta", "v1alpha":
		return true
	}
	return false
}

// providerReplyText pulls the assistant text out of any of the three response
// shapes, plus a Responses object that ignored stream=true. An empty answer is
// not an error — a model capped at a few tokens can legitimately return
// nothing — so callers must not treat "" as a failure.
func providerReplyText(body []byte) string {
	var payload struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		// A Responses object: output[].content[].text (type "output_text").
		Output []struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	var out strings.Builder
	for _, c := range payload.Choices {
		out.WriteString(c.Message.Content)
	}
	for _, c := range payload.Content {
		out.WriteString(c.Text)
	}
	for _, c := range payload.Candidates {
		for _, part := range c.Content.Parts {
			out.WriteString(part.Text)
		}
	}
	for _, item := range payload.Output {
		for _, c := range item.Content {
			out.WriteString(c.Text)
		}
	}
	return strings.TrimSpace(out.String())
}

// providerProbeReply pulls the model's answer out of a probe response, whichever
// shape the endpoint answered in.
//
// Most endpoints answer with one JSON object (chat completions, Anthropic,
// Gemini, or a Responses endpoint that ignored stream=true). A Responses
// endpoint may instead answer with an SSE stream — several Codex-oriented
// gateways accept ONLY streaming and reject a non-streamed request — and the
// answer then arrives as output_text deltas. An error inside the stream is
// reported as an error: the HTTP status was 200, so nothing else would surface
// the reason.
func providerProbeReply(body []byte) (string, error) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return "", nil
	}
	if trimmed[0] == '{' {
		if text := providerReplyText(trimmed); text != "" {
			return text, nil
		}
		if msg := providerErrorMessage(trimmed); msg != "" {
			return "", fmt.Errorf("HTTP 200: %s", clipProbeText(msg, 300))
		}
		return "", nil
	}
	var text strings.Builder
	failure := ""
	// sawDelta records that the answer already arrived as deltas. A gateway that
	// sends both (deltas AND the finished output on the closing object) would
	// otherwise have its answer repeated.
	sawDelta := false
	for _, line := range strings.Split(string(body), "\n") {
		payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
		if !ok {
			continue
		}
		payload = strings.TrimSpace(payload)
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var frame struct {
			Type     string          `json:"type"`
			Delta    string          `json:"delta"`
			Response json.RawMessage `json:"response"`
		}
		if json.Unmarshal([]byte(payload), &frame) != nil {
			continue
		}
		switch frame.Type {
		case "response.output_text.delta":
			sawDelta = true
			text.WriteString(frame.Delta)
		case "response.completed", "response.incomplete":
			// A gateway that sends no deltas carries the whole answer on the
			// closing object.
			if !sawDelta && len(frame.Response) > 0 {
				text.WriteString(providerReplyText(frame.Response))
			}
		case "error", "response.failed":
			if msg := providerErrorMessage([]byte(payload)); msg != "" {
				failure = msg
			}
		}
	}
	if s := strings.TrimSpace(text.String()); s != "" {
		return s, nil
	}
	if failure != "" {
		return "", fmt.Errorf("HTTP 200: %s", clipProbeText(failure, 300))
	}
	return "", nil
}

// providerProbeError turns a non-2xx body into a one-line cause. The vendor's
// own sentence is used when there is one; otherwise the raw body, so an HTML
// error page is still visible.
func providerProbeError(status int, body []byte) error {
	msg := providerErrorMessage(body)
	if msg == "" {
		msg = strings.TrimSpace(string(body))
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	return fmt.Errorf("HTTP %d: %s", status, clipProbeText(msg, 300))
}

// providerErrorMessage reads the vendor's own error sentence out of a response
// body. The envelope differs by vendor ({"error":{"message":…}} for
// OpenAI/Anthropic/Gemini, {"error":"…"} and {"message":…} for gateways, and
// {"response":{"error":{"message":…}}} for a failed Responses object), so every
// shape is tried. An empty result means no message could be found — inventing
// one would hide the reason the user is trying to read.
func providerErrorMessage(body []byte) string {
	var payload struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		// A failed Responses object carries its error one level down.
		Response *struct {
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"response"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return ""
	}
	if len(payload.Error) > 0 {
		var asObject struct {
			Message string `json:"message"`
		}
		var asString string
		switch {
		case json.Unmarshal(payload.Error, &asObject) == nil && asObject.Message != "":
			return asObject.Message
		case json.Unmarshal(payload.Error, &asString) == nil && asString != "":
			return asString
		}
	}
	if payload.Response != nil && payload.Response.Error != nil && payload.Response.Error.Message != "" {
		return payload.Response.Error.Message
	}
	return payload.Message
}

// clipProbeText collapses whitespace and truncates, so an HTML error page or a
// verbose vendor message cannot push the rest of the dialog off screen.
func clipProbeText(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}

// probeProviderModels returns the model ids a provider advertises, plus the
// context windows the endpoint REPORTS for them (id → tokens; nil when the
// endpoint reports none). The windows come from the same /models response —
// OpenRouter-style `context_length`, Gemini `inputTokenLimit`, vLLM
// `max_model_len` — and are the most trustworthy window there is, because they
// describe the endpoint actually being called.
func probeProviderModels(ctx context.Context, p *model.Provider) ([]string, map[string]int, int, error) {
	base := strings.TrimRight(p.BaseURL, "/")
	candidates := []string{base + "/models"}
	if !strings.HasSuffix(base, "/v1") {
		candidates = append(candidates, base+"/v1/models")
	}

	client := &http.Client{Timeout: 10 * time.Second}
	var lastErr error
	lastStatus := 0
	for _, url := range candidates {
		//nolint:gosec // G704: the URL is the user-configured provider endpoint
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
		if err != nil {
			return nil, nil, 0, err
		}
		applyProviderAuth(req, p)

		//nolint:gosec // G704: the URL is the user-configured provider endpoint
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		lastStatus = resp.StatusCode
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			models, windows := parseProviderModels(body)
			return models, windows, resp.StatusCode, nil
		}
		// Same envelope-parsing and truncation as the chat probe: a gateway
		// answering with an HTML error page used to put up to 1 MiB of markup
		// into the settings dialog.
		lastErr = providerProbeError(resp.StatusCode, body)
	}
	return nil, nil, lastStatus, lastErr
}

// parseProviderModelIDs is parseProviderModels reduced to the ids.
func parseProviderModelIDs(body []byte) []string {
	models, _ := parseProviderModels(body)
	return models
}

// parseProviderModels accepts both OpenAI ({"data":[{"id":…}]}) and Gemini
// ({"models":[{"name":…}]}) shapes, and tolerates anything else by returning
// an empty list (the probe still counts as reachable).
//
// It also reads the context window each model declares, when the endpoint
// declares one. The field name differs per provider family; all of the ones a
// gateway actually sends are checked. A response without a window field leaves
// the map empty — "this endpoint does not report windows", never a guess.
//
// Every window field is decoded leniently (a number, a numeric string or a JSON
// float all count, anything else is ignored): a strict int field would make one
// odd entry fail the WHOLE decode, and the caller would see an empty model list
// from an endpoint that just answered fine.
func parseProviderModels(body []byte) ([]string, map[string]int) {
	type modelEntry struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		TopProvider *struct {
			ContextLength json.RawMessage `json:"context_length"`
		} `json:"top_provider"`
		ContextLength    json.RawMessage `json:"context_length"`
		ContextWindow    json.RawMessage `json:"context_window"`
		MaxModelLen      json.RawMessage `json:"max_model_len"`
		MaxContextLen    json.RawMessage `json:"max_context_length"`
		MaxInputTokens   json.RawMessage `json:"max_input_tokens"`
		InputTokenLimit  json.RawMessage `json:"inputTokenLimit"`
		InputTokenLimit2 json.RawMessage `json:"input_token_limit"`
	}
	var payload struct {
		Data   []modelEntry `json:"data"`
		Models []modelEntry `json:"models"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, nil
	}
	ids := make([]string, 0, len(payload.Data)+len(payload.Models))
	windows := make(map[string]int)
	// OpenRouter's own field first, then the provider-level fallback, then the
	// other families' names.
	windowOf := func(m modelEntry) int {
		for _, raw := range []json.RawMessage{
			m.ContextLength, m.ContextWindow, m.MaxModelLen, m.MaxContextLen,
			m.MaxInputTokens, m.InputTokenLimit, m.InputTokenLimit2,
		} {
			if n := windowFromJSON(raw); n > 0 {
				return n
			}
		}
		if m.TopProvider != nil {
			return windowFromJSON(m.TopProvider.ContextLength)
		}
		return 0
	}
	add := func(m modelEntry) {
		id := m.ID
		if id == "" {
			id = m.Name
		}
		if id == "" {
			return
		}
		ids = append(ids, id)
		if w := windowOf(m); w > 0 && w <= model.MaxReportedContextWindow {
			windows[id] = w
		}
	}
	for _, m := range payload.Data {
		add(m)
	}
	for _, m := range payload.Models {
		add(m)
	}
	if len(windows) == 0 {
		windows = nil
	}
	return ids, windows
}

// windowFromJSON reads one reported window leniently.
//
// Endpoints disagree on the JSON type: most send a number, some quote it
// ("128000"), a few send a float (1e6). A value that is none of those is
// ignored (0 = "not reported") rather than failing the whole model-list decode.
func windowFromJSON(raw json.RawMessage) int {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return 0
	}
	if strings.HasPrefix(s, `"`) {
		var str string
		if err := json.Unmarshal(raw, &str); err != nil {
			return 0
		}
		n, err := strconv.Atoi(strings.TrimSpace(str))
		if err != nil {
			return 0
		}
		return n
	}
	var n int
	if err := json.Unmarshal(raw, &n); err == nil {
		return n
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		return int(f)
	}
	return 0
}

// serveProviderModels returns the model ids a saved provider advertises. It is
// the data source for the model pickers, so a gateway that does not publish
// /models yields an empty list plus the reason — the caller falls back to a
// free-text input rather than blocking configuration.
//
// The advertised list is returned even when the provider already has a curated
// subset (`curated`), because the two answer different questions: the probe
// says what the endpoint serves, the curated list says what the user saved.
// Returning only the curated set made the picker collapse to the current
// selection the second time it was opened — there was no way left to add a
// model the user had not already picked.
func serveProviderModels(w http.ResponseWriter, r *http.Request, id int64) {
	if r.Method != http.MethodGet {
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}
	p, err := service.GetProvider(id)
	if err != nil {
		writeProviderError(w, r, err)
		return
	}
	curated := p.Models
	if curated == nil {
		curated = []string{}
	}
	result := map[string]any{jsonKeyModels: []string{}, "curated": curated, "source": "", jsonKeyStatus: http.StatusOK}
	if p.BaseURL == "" {
		// Nothing to probe, but the saved ids are still listed by the picker.
		result["prices"] = model.PricesForIDs(curated)
		result["catalogWindows"] = model.CatalogWindowsForProvider(p, curated)
		result["catalogVision"] = model.CatalogVisionForIDs(p.Protocol, curated)
		writeJSON(w, http.StatusOK, result)
		return
	}
	models, windows, status, probeErr := probeProviderModels(r.Context(), p)
	if len(windows) > 0 {
		// The endpoint reported context windows in its model list: remember
		// them so compaction and the usage chip use the endpoint's own number
		// instead of the third-party catalog. A failed probe or an endpoint
		// that reports nothing leaves the stored windows untouched.
		// SetProviderModelWindows is a no-op when nothing changed, so opening
		// the picker repeatedly does not write a row each time.
		if err := service.SetProviderModelWindows(p.ID, windows); err != nil {
			slog.Warn("provider: store reported model windows failed", "provider", p.ID, "err", err)
		} else {
			result["modelWindows"] = windows
		}
	}
	source := "live"
	if len(models) == 0 {
		// The endpoint does not publish a catalog (many Anthropic-compatible
		// gateways do not). Fall back to the authoritative snapshot so the
		// picker still has something to offer; the caller sees which it got.
		if cp := model.CatalogProviderForPreset(p.PresetID); cp != nil {
			for _, m := range cp.Models {
				models = append(models, m.ID)
			}
			if len(models) > 0 {
				source = "catalog"
			}
		}
	}
	if models == nil {
		models = []string{}
	}
	result[jsonKeyModels] = models
	result[jsonKeyStatus] = status
	result["source"] = source
	// Prices for the same ids, keyed by id (issue #643). The picker lists the
	// advertised set UNION the curated one (a saved id the probe no longer
	// returns stays visible), so both are priced. Only exact-id matches apply
	// here — there are no display names — and ids the catalog does not know are
	// absent from the map, which the row renders as no tag.
	result["prices"] = model.PricesForIDs(append(append([]string{}, models...), curated...))
	// Catalog default windows for the same ids: this provider's own catalog
	// entry when it has one, else the consensus across every provider
	// publishing the id. The picker shows them as the placeholder when the user
	// configured nothing and the endpoint reported nothing — the same chain
	// ModelTokenWindowForProvider uses for this endpoint.
	result["catalogWindows"] = model.CatalogWindowsForProvider(p, append(append([]string{}, models...), curated...))
	// What the catalog says about each id's image support — the default the
	// picker shows on the vision checkbox when the user has configured nothing.
	// The user's own visionOverrides outrank it on every path that decides.
	result["catalogVision"] = model.CatalogVisionForIDs(p.Protocol, append(append([]string{}, models...), curated...))
	if probeErr != nil && len(models) == 0 {
		result[watchMsgError] = probeErr.Error()
	}
	writeJSON(w, http.StatusOK, result)
}
