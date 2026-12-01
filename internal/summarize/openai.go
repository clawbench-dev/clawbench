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

// OpenAISummarizer implements Summarizer using the OpenAI Chat Completions API format.
// It is compatible with any OpenAI-compatible endpoint (OpenAI, DeepSeek, Groq,
// OpenRouter, Ollama's /v1/chat/completions, etc.).
type OpenAISummarizer struct {
	BaseURL    string       // Resolved endpoint URL (base URL completed by BuildEndpointURL)
	Key        string       // API key (sent as Authorization: Bearer <key>)
	Model      string       // Model name (default: "gpt-4o-mini")
	HTTPClient *http.Client // Shared HTTP client with timeout
	gs         summarizePipeline
	// sessionID is resolved once so a multi-pass summary keeps one provider
	// routing id (see providerhttp).
	sessionID string
}

// NewOpenAI creates an OpenAISummarizer with the given configuration.
// baseURL may be a bare host, a partial base (e.g. "https://api.openai.com/v1"),
// or the full endpoint; BuildEndpointURL normalizes all of them. Empty model
// defaults to "gpt-4o-mini".
func NewOpenAI(baseURL, key, model string) *OpenAISummarizer {
	if model == "" {
		model = "gpt-4o-mini"
	}
	s := &OpenAISummarizer{
		BaseURL: BuildEndpointURL(baseURL, OpenAIChatCompletionsPath),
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

// openaiChatRequest is the request body for OpenAI Chat Completions API.
type openaiChatRequest struct {
	Model       string              `json:"model"`
	Messages    []openaiChatMessage `json:"messages"`
	Temperature float64             `json:"temperature"`
	MaxTokens   int                 `json:"max_tokens"`
	// ReasoningEffort turns a reasoning model's thinking down. Only the
	// recommendation/title passes set it (see disableReasoning): they ask for one
	// short line, so a reasoning model spends the whole max_tokens thinking and
	// finishes with no content at all.
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	// Stream asks the endpoint for SSE deltas instead of one JSON body. Only the
	// app-facing one-shot question path sets it; everything else keeps the
	// original non-streaming shape byte for byte.
	Stream bool `json:"stream,omitempty"`
}

type openaiChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	// Reasoning and ReasoningContent are read-only response fields (omitempty
	// keeps them out of the request body): reasoning models return their
	// thinking in "reasoning" (OpenRouter) or "reasoning_content" (DeepSeek,
	// GLM, Qwen, Gemini's OpenAI-compatible layer).
	Reasoning        string `json:"reasoning,omitempty"`
	ReasoningContent string `json:"reasoning_content,omitempty"`
}

// thinking returns whichever reasoning field the gateway filled in.
func (m openaiChatMessage) thinking() string {
	if m.ReasoningContent != "" {
		return m.ReasoningContent
	}
	return m.Reasoning
}

// DoRecommendPass performs the recommendation call using an OpenAI-compatible
// Chat Completions endpoint. The stable prefix (project context + quick
// commands) is sent as its own user message before the rolling conversation
// tail, so providers with automatic prefix caching (OpenAI, DeepSeek, etc.) can
// reuse the stable prefix across turns without reprocessing the whole window.
func (s *OpenAISummarizer) DoRecommendPass(ctx context.Context, systemPrompt, stable, rolling string) (string, error) {
	return s.DoAskPass(ctx, systemPrompt, stable, rolling, 0)
}

// DoAskPass performs a one-shot question call with an explicit output cap. It is
// the shared implementation behind DoRecommendPass (maxTokens = 0: the model's own budget)
// and AskAboutContext (the /btw path, which passes a larger cap).
func (s *OpenAISummarizer) DoAskPass(ctx context.Context, systemPrompt, stable, rolling string, maxTokens int) (string, error) {
	text, _, err := s.DoAskPassDetailed(ctx, systemPrompt, stable, rolling, maxTokens)
	return text, err
}

// buildAskRequest is the single request shape behind both the buffered and the
// streaming one-shot question. Keeping them on one builder is what stops the
// two paths from drifting on temperature / reasoning / message order.
func (s *OpenAISummarizer) buildAskRequest(systemPrompt, stable, rolling string, maxTokens int) openaiChatRequest {
	maxTokens, effort := reasoningBudget(s.Model, maxTokens)
	messages := make([]openaiChatMessage, 0, 3)
	messages = append(messages, openaiChatMessage{Role: "system", Content: systemPrompt})
	if stable != "" {
		messages = append(messages, openaiChatMessage{Role: roleUser, Content: stable})
	}
	messages = append(messages, openaiChatMessage{Role: roleUser, Content: rolling})
	return openaiChatRequest{
		Model:           s.Model,
		Messages:        messages,
		Temperature:     0.3,
		MaxTokens:       maxTokens,
		ReasoningEffort: effort,
	}
}

// DoAskPassDetailed is DoAskPass plus whether the reply was cut off at
// max_tokens. A caller that needs lossless output turns that into an error
// instead of keeping the first half.
func (s *OpenAISummarizer) DoAskPassDetailed(ctx context.Context, systemPrompt, stable, rolling string, maxTokens int) (string, bool, error) {
	reqBody := s.buildAskRequest(systemPrompt, stable, rolling, maxTokens)

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return "", false, fmt.Errorf("openai recommend request marshal: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.BaseURL, bytes.NewReader(jsonBody))
	if err != nil {
		return "", false, fmt.Errorf("openai recommend request create: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.Key)
	providerhttp.Apply(req, s.BaseURL, "", s.sessionID)

	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return "", false, fmt.Errorf("openai recommend request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", false, fmt.Errorf("openai API returned status %d: %s", resp.StatusCode, string(body))
	}

	var chatResp openaiChatResponse
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return "", false, fmt.Errorf("openai response decode: %w", err)
	}

	if len(chatResp.Choices) == 0 {
		return "", false, fmt.Errorf("openai returned no choices")
	}

	choice := chatResp.Choices[0]
	result := strings.TrimSpace(choice.Message.Content)
	if result == "" {
		return "", false, fmt.Errorf("openai returned empty recommendation output%s", reasoningOnlyHint(choice.FinishReason, choice.Message.thinking()))
	}
	return result, isTruncated(choice.FinishReason), nil
}

// DoAskPassStream is DoAskPassDetailed with incremental delivery.
//
// It sends the same request body plus `stream:true`, so the answer is produced
// under exactly the same temperature / token budget / reasoning setting as the
// buffered call. A gateway that ignores `stream:true` and returns one JSON body
// is accepted: the whole answer is emitted as a single delta.
func (s *OpenAISummarizer) DoAskPassStream(ctx context.Context, systemPrompt, stable, rolling string, maxTokens int, onDelta func(string) error) (string, bool, string, error) {
	reqBody := s.buildAskRequest(systemPrompt, stable, rolling, maxTokens)
	reqBody.Stream = true

	resp, err := s.postAskStream(ctx, reqBody)
	if err != nil {
		return "", false, "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if !isEventStream(resp.Header.Get("Content-Type")) {
		return serveWholeOpenAIReply(resp, onDelta)
	}
	return collectOpenAIStream(resp, onDelta)
}

// postAskStream sends a streaming ask request and returns the response, whose
// body the caller closes. Status is checked here so neither reply shape has to
// repeat it.
func (s *OpenAISummarizer) postAskStream(ctx context.Context, reqBody openaiChatRequest) (*http.Response, error) {
	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("openai ask stream request marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.BaseURL, bytes.NewReader(jsonBody))
	if err != nil {
		return nil, fmt.Errorf("openai ask stream request create: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+s.Key)
	providerhttp.Apply(req, s.BaseURL, "", s.sessionID)

	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("openai ask stream request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("openai API returned status %d: %s", resp.StatusCode, string(body))
	}
	return resp, nil
}

// serveWholeOpenAIReply handles a gateway that ignored `stream:true` and answered
// with one JSON body: the whole answer is delivered as a single delta.
func serveWholeOpenAIReply(resp *http.Response, onDelta func(string) error) (string, bool, string, error) {
	var chatResp openaiChatResponse
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return "", false, "", fmt.Errorf("openai response decode: %w", err)
	}
	if len(chatResp.Choices) == 0 {
		return "", false, "", fmt.Errorf("openai returned no choices")
	}
	choice := chatResp.Choices[0]
	result := strings.TrimSpace(choice.Message.Content)
	if result == "" {
		return "", false, "", fmt.Errorf("openai returned empty recommendation output%s",
			reasoningOnlyHint(choice.FinishReason, choice.Message.thinking()))
	}
	if onDelta != nil {
		if dErr := onDelta(result); dErr != nil {
			return "", false, "", dErr
		}
	}
	return result, isTruncated(choice.FinishReason), choice.FinishReason, nil
}

// collectOpenAIStream drains an SSE reply, forwarding each content delta.
//
// The reasoning text is only accumulated to explain an EMPTY result (see
// reasoningOnlyHint): a model that spent the whole budget thinking produces no
// answer, and the caller deserves to know that rather than seeing "empty".
func collectOpenAIStream(resp *http.Response, onDelta func(string) error) (string, bool, string, error) {
	var text, reasoning strings.Builder
	finishReason := ""
	err := scanSSE(resp.Body, func(data []byte) error {
		if string(data) == "[DONE]" {
			return nil
		}
		var chunk openaiStreamChunk
		if err := json.Unmarshal(data, &chunk); err != nil {
			return fmt.Errorf("openai stream decode: %w", err)
		}
		for _, choice := range chunk.Choices {
			if choice.Delta.Content != "" {
				text.WriteString(choice.Delta.Content)
				if onDelta != nil {
					if dErr := onDelta(choice.Delta.Content); dErr != nil {
						return dErr
					}
				}
			}
			reasoning.WriteString(choice.Delta.ReasoningContent)
			reasoning.WriteString(choice.Delta.Reasoning)
			if choice.FinishReason != "" {
				finishReason = choice.FinishReason
			}
		}
		return nil
	})
	if err != nil {
		return "", false, "", err
	}
	result := strings.TrimSpace(text.String())
	if result == "" {
		return "", false, "", fmt.Errorf("openai returned empty recommendation output%s",
			reasoningOnlyHint(finishReason, reasoning.String()))
	}
	return result, isTruncated(finishReason), finishReason, nil
}

// openaiStreamChunk is one `data:` frame of a streamed Chat Completions reply.
type openaiStreamChunk struct {
	Choices []struct {
		Delta        openaiChatMessage `json:"delta"`
		FinishReason string            `json:"finish_reason"`
	} `json:"choices"`
}

// openaiChatResponse is the response body for OpenAI Chat Completions API.
type openaiChatResponse struct {
	Choices []openaiChoice `json:"choices"`
}

type openaiChoice struct {
	Message      openaiChatMessage `json:"message"`
	FinishReason string            `json:"finish_reason"`
}

// Summarize condenses text for voice output using the OpenAI Chat Completions API.
func (s *OpenAISummarizer) Summarize(ctx context.Context, text string, language string) (string, error) {
	return s.gs.Summarize(ctx, text, language)
}

// DoSummarizePass performs a single summarization pass using the OpenAI Chat Completions API.
// Exported so that initTaskSummarizer can reuse it with a custom pipeline.
func (s *OpenAISummarizer) DoSummarizePass(ctx context.Context, text, systemPrompt string, pass int) (string, error) {
	reqBody := openaiChatRequest{
		Model: s.Model,
		Messages: []openaiChatMessage{
			{Role: "system", Content: systemPrompt},
			{Role: roleUser, Content: text},
		},
		Temperature: 0.3,
		MaxTokens:   summarizePassBudget(s.Model),
	}

	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("openai request marshal (pass %d): %w", pass, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.BaseURL, bytes.NewReader(jsonBody))
	if err != nil {
		return "", fmt.Errorf("openai request create (pass %d): %w", pass, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if s.Key != "" {
		req.Header.Set("Authorization", "Bearer "+s.Key)
	}
	providerhttp.Apply(req, s.BaseURL, "", s.sessionID)

	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("openai request (pass %d): %w", pass, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("openai API returned status %d (pass %d): %s", resp.StatusCode, pass, string(body))
	}

	var chatResp openaiChatResponse
	if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
		return "", fmt.Errorf("openai response decode (pass %d): %w", pass, err)
	}

	if len(chatResp.Choices) == 0 {
		return "", fmt.Errorf("openai (pass %d) returned no choices", pass)
	}

	choice := chatResp.Choices[0]
	result := strings.TrimSpace(choice.Message.Content)
	if result == "" {
		return "", fmt.Errorf("openai (pass %d) returned empty output%s", pass, reasoningOnlyHint(choice.FinishReason, choice.Message.thinking()))
	}

	slog.Info(
		"tts summarize pass completed",
		slog.Int("pass", pass),
		slog.String("backend", "openai"),
		slog.String("model", s.Model),
		slog.Int("result_len", len([]rune(result))),
	)

	return result, nil
}
