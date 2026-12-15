package summarize

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"clawbench/internal/providerhttp"
)

// DefaultAnthropicModel is the LAST-RESORT model, used only when neither the
// config nor a bound provider names one. Provider-bound setups resolve the
// provider's own default first (model.HelperModelConfig.SummaryModel), so this
// constant only covers a legacy endpoint block or an uncurated provider. Claude
// 3.5 Haiku, the old value, was retired on 2026-02-19 and made every summary
// fail with 404 not_found_error.
const DefaultAnthropicModel = "claude-haiku-4-5"

// AnthropicSummarizer implements Summarizer using the Anthropic Messages API format.
type AnthropicSummarizer struct {
	BaseURL    string       // Resolved endpoint URL (base URL completed by BuildEndpointURL)
	Key        string       // API key (sent as x-api-key header)
	Model      string       // Model name (default: DefaultAnthropicModel)
	HTTPClient *http.Client // Shared HTTP client with timeout
	gs         summarizePipeline
	// sessionID is resolved once so a multi-pass summary keeps one provider
	// routing id (see providerhttp).
	sessionID string
}

// NewAnthropic creates an AnthropicSummarizer with the given configuration.
// baseURL may be a bare host, a partial base (e.g. "https://api.anthropic.com/v1"),
// or the full endpoint; BuildEndpointURL normalizes all of them. Empty model
// defaults to DefaultAnthropicModel.
func NewAnthropic(baseURL, key, model string) *AnthropicSummarizer {
	if model == "" {
		model = DefaultAnthropicModel
	}
	s := &AnthropicSummarizer{
		BaseURL: BuildEndpointURL(baseURL, AnthropicMessagesPath),
		Key:     key,
		Model:   model,
		HTTPClient: &http.Client{
			Timeout: 120 * time.Second,
		},
	}
	s.gs = NewSummarizePipeline(s.DoSummarizePass)
	if providerhttp.IsOpenCode(s.BaseURL, "") {
		s.sessionID = providerhttp.SessionID("")
	}
	return s
}

// anthropicRequest is the request body for the Anthropic Messages API.
type anthropicRequest struct {
	Model       string             `json:"model"`
	System      string             `json:"system"`
	Messages    []anthropicMessage `json:"messages"`
	MaxTokens   int                `json:"max_tokens"`
	Temperature float64            `json:"temperature"`
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// anthropicResponse is the response body for the Anthropic Messages API.
type anthropicResponse struct {
	Content    []anthropicContentBlock `json:"content"`
	StopReason string                  `json:"stop_reason"`
}

type anthropicContentBlock struct {
	Type         string                 `json:"type"`
	Text         string                 `json:"text,omitempty"`
	Thinking     string                 `json:"thinking,omitempty"`
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

// anthropicCacheControl marks a content block as a prompt-cache breakpoint.
type anthropicCacheControl struct {
	Type string `json:"type"`
}

// anthropicRecommendRequest is the request body for the recommendation pass,
// where the user turn carries multiple content blocks so the stable prefix can
// be marked with cache_control.
type anthropicRecommendRequest struct {
	Model       string                      `json:"model"`
	System      string                      `json:"system"`
	Messages    []anthropicRecommendMessage `json:"messages"`
	MaxTokens   int                         `json:"max_tokens"`
	Temperature float64                     `json:"temperature"`
	// Thinking is off for this pass: a reasoning model spends max_tokens on
	// thinking first and answers with nothing. See reasoningBudget.
	Thinking *anthropicThinking `json:"thinking,omitempty"`
	// Stream asks for SSE deltas. Only the app-facing one-shot question path
	// sets it.
	Stream bool `json:"stream,omitempty"`
}

type anthropicThinking struct {
	Type string `json:"type"` // "disabled"
}

// anthropicRecommendTemperature is 0.3 unless thinking is disabled: Anthropic
// rejects temperature other than 1 whenever the thinking block is present, even
// a disabled one.
const anthropicRecommendTemperature = 1

type anthropicRecommendMessage struct {
	Role    string                  `json:"role"`
	Content []anthropicContentBlock `json:"content"`
}

// minCacheableRunes is the minimum size of the stable prefix before prompt
// caching is enabled. Providers enforce their own minimum cacheable sizes; a
// tiny prefix below this threshold would only waste a cache write, so we skip
// cache_control for small stable contexts.
const minCacheableRunes = 1024

// DoRecommendPass performs the recommendation call using the Anthropic Messages
// API. The stable prefix (project context + quick commands) is sent as the first
// user content block marked with cache_control: ephemeral so it is cached across
// turns; the rolling conversation tail follows uncached. Returns an error if the
// recommendation request or response fails.
func (s *AnthropicSummarizer) DoRecommendPass(ctx context.Context, systemPrompt, stable, rolling string) (string, error) {
	return s.DoAskPass(ctx, systemPrompt, stable, rolling, 0)
}

// DoAskPass performs a one-shot question call with an explicit output cap. It is
// the shared implementation behind DoRecommendPass (maxTokens = 0: the model's own budget)
// and AskAboutContext (the /btw path, which passes a larger cap). Anthropic's
// max_tokens is a required field, so an explicit value is always sent.
func (s *AnthropicSummarizer) DoAskPass(ctx context.Context, systemPrompt, stable, rolling string, maxTokens int) (string, error) {
	text, _, err := s.DoAskPassDetailed(ctx, systemPrompt, stable, rolling, maxTokens)
	return text, err
}

// buildAskRequest is the single request shape behind both the buffered and the
// streaming one-shot question. Keeping them on one builder is what stops the
// two paths from drifting on temperature / thinking / cache breakpoints.
func (s *AnthropicSummarizer) buildAskRequest(systemPrompt, stable, rolling string, maxTokens int) anthropicRecommendRequest {
	maxTokens, _ = reasoningBudget(s.Model, maxTokens)
	content := make([]anthropicContentBlock, 0, 2)
	if len([]rune(stable)) >= minCacheableRunes {
		content = append(content, anthropicContentBlock{
			Type:         blockTypeText,
			Text:         stable,
			CacheControl: &anthropicCacheControl{Type: "ephemeral"},
		})
	} else if stable != "" {
		content = append(content, anthropicContentBlock{Type: blockTypeText, Text: stable})
	}
	content = append(content, anthropicContentBlock{Type: blockTypeText, Text: rolling})

	return anthropicRecommendRequest{
		Model:  s.Model,
		System: systemPrompt,
		Messages: []anthropicRecommendMessage{
			{Role: roleUser, Content: content},
		},
		MaxTokens:   maxTokens,
		Temperature: anthropicRecommendTemperature,
		Thinking:    &anthropicThinking{Type: "disabled"},
	}
}

// DoAskPassDetailed is DoAskPass plus whether the reply was cut off at
// max_tokens. A caller that needs lossless output turns that into an error
// instead of keeping the first half.
func (s *AnthropicSummarizer) DoAskPassDetailed(ctx context.Context, systemPrompt, stable, rolling string, maxTokens int) (string, bool, error) {
	reqBody := s.buildAskRequest(systemPrompt, stable, rolling, maxTokens)

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return "", false, fmt.Errorf("anthropic recommend request marshal: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.BaseURL, bytes.NewReader(jsonBody))
	if err != nil {
		return "", false, fmt.Errorf("anthropic recommend request create: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	if s.Key != "" {
		req.Header.Set("x-api-key", s.Key)
	}
	providerhttp.Apply(req, s.BaseURL, "", s.sessionID)

	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return "", false, fmt.Errorf("anthropic recommend request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", false, fmt.Errorf("anthropic API returned status %d: %s", resp.StatusCode, string(body))
	}

	var chatResp anthropicResponse
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return "", false, fmt.Errorf("anthropic response decode: %w", err)
	}

	var resultBuilder, thinkingBuilder strings.Builder
	for _, block := range chatResp.Content {
		switch block.Type {
		case blockTypeText:
			resultBuilder.WriteString(block.Text)
		case blockTypeThinking:
			thinkingBuilder.WriteString(block.Thinking)
		}
	}
	result := strings.TrimSpace(resultBuilder.String())
	if result == "" {
		return "", false, fmt.Errorf("anthropic returned empty recommendation output%s",
			reasoningOnlyHint(chatResp.StopReason, thinkingBuilder.String()))
	}
	return result, isTruncated(chatResp.StopReason), nil
}

// DoAskPassStream is DoAskPassDetailed with incremental delivery.
//
// Same request body plus `stream:true`, so temperature / max_tokens / thinking
// stay byte-for-byte what the buffered path sends. A gateway that ignores
// `stream:true` and returns one JSON body is accepted: the whole answer is
// emitted as a single delta.
func (s *AnthropicSummarizer) DoAskPassStream(ctx context.Context, systemPrompt, stable, rolling string, maxTokens int, onDelta func(string) error) (string, bool, string, error) {
	reqBody := s.buildAskRequest(systemPrompt, stable, rolling, maxTokens)
	reqBody.Stream = true

	resp, err := s.postAskStream(ctx, reqBody)
	if err != nil {
		return "", false, "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if !isEventStream(resp.Header.Get("Content-Type")) {
		return serveWholeAnthropicReply(resp, onDelta)
	}
	return collectAnthropicStream(resp, onDelta)
}

// postAskStream sends a streaming ask request and returns the response, whose
// body the caller closes. Status is checked here so neither reply shape has to
// repeat it.
func (s *AnthropicSummarizer) postAskStream(ctx context.Context, reqBody anthropicRecommendRequest) (*http.Response, error) {
	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("anthropic ask stream request marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.BaseURL, bytes.NewReader(jsonBody))
	if err != nil {
		return nil, fmt.Errorf("anthropic ask stream request create: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("anthropic-version", "2023-06-01")
	if s.Key != "" {
		req.Header.Set("x-api-key", s.Key)
	}
	providerhttp.Apply(req, s.BaseURL, "", s.sessionID)

	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("anthropic ask stream request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("anthropic API returned status %d: %s", resp.StatusCode, string(body))
	}
	return resp, nil
}

// serveWholeAnthropicReply handles a gateway that ignored `stream:true` and
// answered with one JSON body: the whole answer is delivered as a single delta.
//
// The thinking blocks are only kept to explain an EMPTY result: a model that
// spent the whole budget thinking produces no answer text.
func serveWholeAnthropicReply(resp *http.Response, onDelta func(string) error) (string, bool, string, error) {
	var chatResp anthropicResponse
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return "", false, "", fmt.Errorf("anthropic response decode: %w", err)
	}
	var resultBuilder, thinkingBuilder strings.Builder
	for _, block := range chatResp.Content {
		switch block.Type {
		case blockTypeText:
			resultBuilder.WriteString(block.Text)
		case blockTypeThinking:
			thinkingBuilder.WriteString(block.Thinking)
		}
	}
	result := strings.TrimSpace(resultBuilder.String())
	if result == "" {
		return "", false, "", fmt.Errorf("anthropic returned empty recommendation output%s",
			reasoningOnlyHint(chatResp.StopReason, thinkingBuilder.String()))
	}
	if onDelta != nil {
		if dErr := onDelta(result); dErr != nil {
			return "", false, "", dErr
		}
	}
	return result, isTruncated(chatResp.StopReason), chatResp.StopReason, nil
}

// collectAnthropicStream drains an SSE reply, forwarding each text delta.
func collectAnthropicStream(resp *http.Response, onDelta func(string) error) (string, bool, string, error) {
	var text strings.Builder
	stopReason := ""
	err := scanSSE(resp.Body, func(data []byte) error {
		var ev anthropicStreamEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			return fmt.Errorf("anthropic stream decode: %w", err)
		}
		switch ev.Type {
		case "content_block_delta":
			if ev.Delta.Type != "text_delta" || ev.Delta.Text == "" {
				return nil
			}
			text.WriteString(ev.Delta.Text)
			if onDelta != nil {
				if dErr := onDelta(ev.Delta.Text); dErr != nil {
					return dErr
				}
			}
		case "message_delta":
			if ev.Delta.StopReason != "" {
				stopReason = ev.Delta.StopReason
			}
		case "error":
			if ev.Error.Message != "" {
				return fmt.Errorf("anthropic stream error: %s", ev.Error.Message)
			}
			return fmt.Errorf("anthropic stream error")
		}
		return nil
	})
	if err != nil {
		return "", false, "", err
	}
	result := strings.TrimSpace(text.String())
	if result == "" {
		return "", false, "", fmt.Errorf("anthropic returned empty recommendation output%s",
			reasoningOnlyHint(stopReason, ""))
	}
	return result, isTruncated(stopReason), stopReason, nil
}

// anthropicStreamEvent is one `data:` frame of a streamed Messages reply.
type anthropicStreamEvent struct {
	Type  string `json:"type"`
	Delta struct {
		Type       string `json:"type"`
		Text       string `json:"text"`
		StopReason string `json:"stop_reason"`
	} `json:"delta"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// Summarize condenses text for voice output using the Anthropic Messages API.
func (s *AnthropicSummarizer) Summarize(ctx context.Context, text string, language string) (string, error) {
	return s.gs.Summarize(ctx, text, language)
}

// DoSummarizePass performs a single summarization pass using the Anthropic Messages API.
// Exported so that initTaskSummarizer can reuse it with a custom pipeline.
func (s *AnthropicSummarizer) DoSummarizePass(ctx context.Context, text, systemPrompt string, pass int) (string, error) {
	reqBody := anthropicRequest{
		Model:  s.Model,
		System: systemPrompt,
		Messages: []anthropicMessage{
			{Role: roleUser, Content: text},
		},
		MaxTokens:   summarizePassBudget(s.Model),
		Temperature: 0.3,
	}

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("anthropic request marshal (pass %d): %w", pass, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.BaseURL, bytes.NewReader(jsonBody))
	if err != nil {
		return "", fmt.Errorf("anthropic request create (pass %d): %w", pass, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	if s.Key != "" {
		req.Header.Set("x-api-key", s.Key)
	}
	providerhttp.Apply(req, s.BaseURL, "", s.sessionID)

	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("anthropic request (pass %d): %w", pass, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("anthropic API returned status %d (pass %d): %s", resp.StatusCode, pass, string(body))
	}

	var chatResp anthropicResponse
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return "", fmt.Errorf("anthropic response decode (pass %d): %w", pass, err)
	}

	// Extract text from content blocks
	var resultBuilder, thinkingBuilder strings.Builder
	for _, block := range chatResp.Content {
		switch block.Type {
		case blockTypeText:
			resultBuilder.WriteString(block.Text)
		case blockTypeThinking:
			thinkingBuilder.WriteString(block.Thinking)
		}
	}
	result := strings.TrimSpace(resultBuilder.String())
	if result == "" {
		return "", fmt.Errorf("anthropic (pass %d) returned empty output%s",
			pass, reasoningOnlyHint(chatResp.StopReason, thinkingBuilder.String()))
	}

	slog.Info(
		"tts summarize pass completed",
		slog.Int("pass", pass),
		slog.String("backend", "anthropic"),
		slog.String("model", s.Model),
		slog.Int("result_len", len([]rune(result))),
	)

	return result, nil
}
