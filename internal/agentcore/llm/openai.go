package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"clawbench/internal/endpointurl"
	"clawbench/internal/providerhttp"
)

// openAIClient speaks the OpenAI chat-completions wire format, which nearly
// every gateway also implements.
type openAIClient struct {
	cfg  Config
	url  string
	http *http.Client
	// sessionID is resolved once so every request in this conversation carries
	// the same provider routing id.
	sessionID string
}

func newOpenAIClient(cfg Config) *openAIClient {
	c := &openAIClient{
		cfg: cfg,
		// The chat-completions path is appended unless the configured URL
		// already names an endpoint. Reusing the summarizer's resolver keeps
		// the two from disagreeing about which URL a base resolves to, which
		// is the bug that once made "test connection" pass while the real call
		// 404'd.
		url:  resolveEndpoint(cfg.BaseURL, "/v1/chat/completions"),
		http: &http.Client{Timeout: 0}, // streaming: no overall deadline, ctx governs
	}
	if providerhttp.IsOpenCode(cfg.BaseURL, cfg.PresetID) {
		c.sessionID = providerhttp.SessionID(cfg.SessionID)
	}
	return c
}

func (c *openAIClient) Model() string        { return c.cfg.Model }
func (c *openAIClient) SupportsVision() bool { return c.cfg.SupportsVision }

// OpenAI wire types. Only the fields ClawBench sets are declared; unknown
// fields in responses are ignored by encoding/json.

type oaRequest struct {
	Model      string        `json:"model"`
	Messages   []oaMessage   `json:"messages"`
	Tools      []oaTool      `json:"tools,omitempty"`
	Stream     bool          `json:"stream"`
	StreamOpts *oaStreamOpts `json:"stream_options,omitempty"`
	// Temperature is omitted when zero. Reasoning models (o-series, GPT-5)
	// reject any explicit temperature, so the reasoning path clears it instead
	// of sending a value the model refuses.
	Temperature float64 `json:"temperature,omitempty"`
	MaxTokens   int     `json:"max_tokens,omitempty"`
	// ReasoningEffort is the standard OpenAI field for o-series / GPT-5 class
	// models. Omitted entirely for "auto" so a plain chat model never receives
	// a parameter it does not know.
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	// PromptCacheKey groups requests of one conversation onto the same prompt
	// cache. It is only sent to OpenAI's own endpoint: other compatible
	// gateways either cache by prefix automatically (DeepSeek) or reject an
	// unknown field, and a 400 there would break every turn.
	PromptCacheKey string `json:"prompt_cache_key,omitempty"`
}

type oaStreamOpts struct {
	IncludeUsage bool `json:"include_usage"`
}

type oaMessage struct {
	Role string `json:"role"`
	// Content is a string OR an array of parts. The field is `any` because
	// encoding/json would otherwise need two struct shapes for one key.
	Content any `json:"content"`
	// ToolCalls rides an assistant message that requested tools.
	ToolCalls []oaToolCall `json:"tool_calls,omitempty"`
	// ToolCallID identifies the call a role="tool" message answers.
	ToolCallID string `json:"tool_call_id,omitempty"`
}

type oaContentPart struct {
	Type     string      `json:"type"`
	Text     string      `json:"text,omitempty"`
	ImageURL *oaImageURL `json:"image_url,omitempty"`
}

type oaImageURL struct {
	URL string `json:"url"`
}

type oaToolCall struct {
	Index    *int       `json:"index,omitempty"`
	ID       string     `json:"id,omitempty"`
	Type     string     `json:"type,omitempty"`
	Function oaFunction `json:"function"`
}

type oaFunction struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type oaTool struct {
	Type     string     `json:"type"`
	Function oaToolFunc `json:"function"`
}

// Content-part type names on the wire. `text` is the only one a request body
// ever repeats (image_url is appended once per image).
const (
	oaPartText     = "text"
	oaPartImageURL = "image_url"
)

// oaCallTypeFunction is the only tool type this API accepts.
const oaCallTypeFunction = "function"

// oaToolFunc is the request-side shape of a declared tool.
//
// It is an explicit struct rather than a cast of ToolSpec because ToolSpec
// carries no JSON tags (it is an internal type): casting emitted
// `{"Name":…,"Description":…,"Parameters":…}`. Strict gateways (DeepSeek among
// them) reject that with `tools[0].function: missing field name`, so the keys
// must be spelled out here.
type oaToolFunc struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// oaDelta is one choice's incremental content.
type oaDelta struct {
	Content string `json:"content"`
	// ReasoningContent is the vendor field DeepSeek/GLM/Qwen gateways use for
	// the thinking stream; OpenRouter calls the same thing "reasoning". Both
	// are read so a reasoning level produces a visible thinking block instead
	// of silently doing nothing.
	ReasoningContent string       `json:"reasoning_content"`
	Reasoning        string       `json:"reasoning"`
	ToolCalls        []oaToolCall `json:"tool_calls"`
}

type oaStreamChunk struct {
	// ID and Model identify the response that is being streamed. Both ride
	// every chunk; they are what the message detail modal shows as the request
	// id and the model that actually answered (a gateway may route to a
	// different model than the one requested).
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Delta        oaDelta `json:"delta"`
		FinishReason string  `json:"finish_reason"`
	} `json:"choices"`
	Usage *oaUsage `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

// oaUsage is one streamed chunk's token accounting.
type oaUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	// OpenAI reports the cached part under prompt_tokens_details.cached_tokens.
	PromptTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	// DeepSeek and several gateways report it at the top level instead.
	PromptCacheHitTokens int `json:"prompt_cache_hit_tokens"`
	// DeepSeek also reports the complementary counter directly. When present it
	// is preferred over deriving the miss from the prompt: the two agree on a
	// well-behaved gateway, and the explicit number is what the provider itself
	// billed as uncached.
	PromptCacheMissTokens int `json:"prompt_cache_miss_tokens"`
	CachedTokens          int `json:"cached_tokens"`
	// Reasoning tokens: OpenAI nests them under completion_tokens_details,
	// DeepSeek and Kimi report the same key. They are a SUBSET of
	// completion_tokens, so they are carried as a separate counter and never
	// added to the output total.
	CompletionTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
}

// openAIPromptCacheKey returns the cache key to send, or "" when the endpoint
// must not receive the field.
//
// Only OpenAI's own endpoint is known to accept prompt_cache_key. Other
// compatible gateways either cache by prefix automatically (DeepSeek) or reject
// unknown fields, and a 400 there would break every turn of a working agent.
func openAIPromptCacheKey(baseURL, sessionID string) string {
	if sessionID == "" || !strings.Contains(baseURL, "api.openai.com") {
		return ""
	}
	return sessionID
}

// reasoningTokens reads the provider's thinking-token count. Zero means the
// provider did not report one, which is the honest value for a model that does
// not think or a gateway that drops the field.
func reasoningTokens(u *oaUsage) int {
	if u == nil || u.CompletionTokensDetails == nil {
		return 0
	}
	return u.CompletionTokensDetails.ReasoningTokens
}

// cachedPromptTokens reads the provider's cache-hit count from whichever field
// it uses. Zero is "no cache reported", which is also the honest value for a
// provider that does not cache.
func cachedPromptTokens(u *oaUsage) int {
	if u == nil {
		return 0
	}
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens > 0 {
		return u.PromptTokensDetails.CachedTokens
	}
	if u.PromptCacheHitTokens > 0 {
		return u.PromptCacheHitTokens
	}
	return u.CachedTokens
}

func (c *openAIClient) Stream(ctx context.Context, req Request) (<-chan Event, error) {
	body, err := c.buildBody(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("openai: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if c.cfg.APIKey != "" {
		if authHeaderIsAPIKey(c.cfg.AuthMode) {
			httpReq.Header.Set("x-api-key", c.cfg.APIKey)
		} else {
			httpReq.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
		}
	}
	providerhttp.Apply(httpReq, c.cfg.BaseURL, c.cfg.PresetID, c.sessionID)

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("openai: request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer func() { _ = resp.Body.Close() }()
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, errorBodyLimit))
		return nil, &HTTPError{Status: resp.StatusCode, Body: readErrorBody(detail), RetryAfter: retryAfterFromHeader(resp.Header)}
	}

	ch := make(chan Event, 64)
	go func() {
		defer close(ch)
		defer func() { _ = resp.Body.Close() }()
		c.readStream(ctx, resp.Body, ch)
	}()
	return ch, nil
}

// HTTPError is a non-2xx response. Status is kept separate from the message so
// the caller can decide whether it is retryable (429/5xx) or terminal (401).
type HTTPError struct {
	Status int
	Body   string
	// RetryAfter is the provider's requested delay (Retry-After header, integer
	// seconds). Zero means "none given".
	RetryAfter time.Duration
}

func (e *HTTPError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("endpoint returned status %d", e.Status)
	}
	return fmt.Sprintf("endpoint returned status %d: %s", e.Status, e.Body)
}

// Retryable reports whether retrying the same request could plausibly work.
func (e *HTTPError) Retryable() bool {
	return e.Status == http.StatusTooManyRequests || e.Status >= 500
}

// errorBodyLimit is how many bytes of a non-2xx body are kept for the message.
//
// Twice the old 1024 bytes because the read is cut on a RUNE boundary below, so
// a Chinese body loses at most the character the cut lands on.
const errorBodyLimit = 2048

// readErrorBody turns the first bytes of an error response into the single line
// stored on HTTPError.
//
// The cut is made on a UTF-8 boundary. The old fixed-byte limit sliced the
// provider's Chinese message mid-character, and the replacement character that
// resulted was what the user saw at the end of the warning ("新建任務\ufffd\u003e").
//
// When the provider embeds another gateway's error as a JSON string
// (CodeBuddy's proxy wraps them), that string is unescaped first: the escaped
// form spends its byte budget on backslashes, so the visible message would be
// cut even earlier than the decoded body really ends.
func readErrorBody(raw []byte) string {
	if unwrapped, ok := unwrapNestedErrorJSON(raw); ok {
		raw = unwrapped
	}
	truncated := len(raw) > errorBodyLimit
	if truncated {
		raw = raw[:errorBodyLimit]
	}
	body := strings.ToValidUTF8(string(raw), "")
	if truncated {
		return strings.TrimSpace(body) + "…"
	}
	return strings.TrimSpace(body)
}

// unwrapNestedErrorJSON reports whether raw is {"error":{"message":"<json>"}}
// and returns the decoded inner text.
//
// Anything else — a plain string, a different envelope — reports false, and the
// raw bytes are used unchanged.
func unwrapNestedErrorJSON(raw []byte) ([]byte, bool) {
	var envelope struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Error.Message == "" {
		return nil, false
	}
	var inner map[string]any
	if err := json.Unmarshal([]byte(envelope.Error.Message), &inner); err != nil {
		return nil, false
	}
	return []byte(envelope.Error.Message), true
}

func (c *openAIClient) buildBody(req Request) ([]byte, error) {
	msgs, err := c.buildMessages(req)
	if err != nil {
		return nil, err
	}
	effort := normalizeEffort(req.ReasoningEffort)
	temperature := resolveTemperature(req)
	if effort != "" {
		// Reasoning models only accept their own default temperature; sending
		// ours is a 400. Clearing it here (omitempty) is what lets the level
		// actually take effect instead of failing on a parameter the user never
		// chose.
		temperature = 0
	}
	body := oaRequest{
		Model:    c.cfg.Model,
		Messages: msgs,
		Stream:   true,
		// Usage on a streamed response is omitted unless asked for. Without
		// this the turn has no token accounting at all.
		StreamOpts:      &oaStreamOpts{IncludeUsage: true},
		Temperature:     temperature,
		MaxTokens:       req.MaxOutputTokens,
		ReasoningEffort: effort,
	}
	if key := openAIPromptCacheKey(c.cfg.BaseURL, req.SessionID); key != "" {
		body.PromptCacheKey = key
	}
	for _, t := range req.Tools {
		body.Tools = append(body.Tools, oaTool{
			Type:     oaCallTypeFunction,
			Function: oaToolFunc(t),
		})
	}
	return json.Marshal(body)
}

// buildMessages flattens the part-based conversation into OpenAI's shape.
//
// Two conversions matter:
//
//   - A tool result with images cannot be expressed: role="tool" content is a
//     STRING in the spec, and the array form is a non-standard extension that
//     most gateways reject. So the text goes in the tool message and the images
//     are appended to one user message after the round's last tool message.
//     That is a workaround, but it is the only shape every OpenAI-compatible
//     endpoint accepts.
//   - Tool calls ride the assistant message, so consecutive assistant parts
//     must be merged into ONE message. Emitting one message per part would
//     break the call/result pairing providers validate.
func (c *openAIClient) buildMessages(req Request) ([]oaMessage, error) {
	var out []oaMessage
	if req.System != "" {
		out = append(out, oaMessage{Role: "system", Content: req.System})
	}

	for _, m := range req.Messages {
		switch m.Role {
		case RoleAssistant:
			msg := oaMessage{Role: "assistant"}
			var text strings.Builder
			for _, p := range m.Parts {
				switch {
				case p.ToolCall != nil:
					msg.ToolCalls = append(msg.ToolCalls, oaToolCall{
						ID:   p.ToolCall.ID,
						Type: oaCallTypeFunction,
						Function: oaFunction{
							Name:      p.ToolCall.Name,
							Arguments: p.ToolCall.Arguments,
						},
					})
				case p.Image != nil:
					// An assistant turn never produces images in this loop;
					// silently dropping one would hide a bug in the caller.
					return nil, errors.New("openai: assistant messages cannot carry images")
				default:
					text.WriteString(p.Text)
				}
			}
			// Content must be null (not "") when the message is tool-calls-only,
			// otherwise some gateways reject the request.
			if text.Len() > 0 {
				msg.Content = text.String()
			}
			out = append(out, msg)

		case RoleTool:
			// Every tool message of this round must come before any other
			// role: providers pair them with the assistant turn's calls by
			// position, and a message wedged between two results reads as
			// "tool calls and tool results do not match". So the images are
			// collected first and sent once, after the last result.
			var images []Image
			for _, p := range m.Parts {
				if p.ToolResult == nil {
					continue
				}
				text, resultImages := splitToolResultParts(p.ToolResult.Parts)
				out = append(out, oaMessage{
					Role:       "tool",
					ToolCallID: p.ToolResult.CallID,
					Content:    text,
				})
				images = append(images, resultImages...)
			}
			// Images ride a trailing user message (see the doc comment).
			if len(images) > 0 {
				out = append(out, oaMessage{
					Role:    "user",
					Content: imageParts(images, "The images from the previous tool output:"),
				})
			}

		default: // system / user
			parts, err := c.buildUserParts(m.Parts)
			if err != nil {
				return nil, err
			}
			out = append(out, oaMessage{Role: string(m.Role), Content: parts})
		}
	}
	return out, nil
}

// buildUserParts renders user/system content: a plain string when there are no
// images (the form every endpoint accepts) and a part array when there are.
//
// The text part is only emitted when there IS text. A request whose content is
// one picture carries no words at all — that is what the PDF page transcriber
// sends — and a text item with an empty `text` is rejected outright by the
// gateways this talks to (code 11101, "missing text field in text item at
// index 0"). Omitting the part is the form they accept.
func (c *openAIClient) buildUserParts(parts []Part) (any, error) {
	var text strings.Builder
	var images []Image
	for _, p := range parts {
		switch {
		case p.Image != nil:
			images = append(images, *p.Image)
		case p.ToolResult != nil:
			t, imgs := splitToolResultParts(p.ToolResult.Parts)
			text.WriteString(t)
			images = append(images, imgs...)
		default:
			text.WriteString(p.Text)
		}
	}
	if len(images) == 0 {
		return text.String(), nil
	}
	if !c.SupportsVision() {
		// Refuse rather than send bytes the model will reject with an opaque
		// 400. The caller turns this into a tool error the model can read.
		return nil, ErrVisionUnsupported
	}
	var out []oaContentPart
	if s := text.String(); s != "" {
		out = append(out, oaContentPart{Type: oaPartText, Text: s})
	}
	for _, img := range images {
		out = append(out, oaContentPart{
			Type:     oaPartImageURL,
			ImageURL: &oaImageURL{URL: imageURL(img)},
		})
	}
	return out, nil
}

// imageParts builds a part array for a set of images plus a lead-in line.
func imageParts(images []Image, lead string) []oaContentPart {
	out := make([]oaContentPart, 0, len(images)+1)
	if lead != "" {
		out = append(out, oaContentPart{Type: oaPartText, Text: lead})
	}
	for _, img := range images {
		out = append(out, oaContentPart{
			Type:     oaPartImageURL,
			ImageURL: &oaImageURL{URL: imageURL(img)},
		})
	}
	return out
}

// splitToolResultParts separates a tool result into its text and its images.
func splitToolResultParts(parts []Part) (string, []Image) {
	var text strings.Builder
	var images []Image
	for _, p := range parts {
		if p.Image != nil {
			images = append(images, *p.Image)
			continue
		}
		text.WriteString(p.Text)
	}
	return text.String(), images
}

// imageURL is the address the endpoint should fetch the picture from.
//
// A remote picture is passed through untouched (the endpoint downloads it); a
// local one becomes a data URL, which is the only form an endpoint can read
// without a reachable address.
func imageURL(img Image) string {
	if img.URL != "" {
		return img.URL
	}
	return "data:" + img.MediaType + ";base64," + base64.StdEncoding.EncodeToString(img.Data)
}

// openAIStreamState is one stream's running totals.
type openAIStreamState struct {
	// seenCall records the provider slots already announced, so a start event
	// opens each UI card exactly once. Tool calls stream as fragments keyed by
	// index: the name arrives once and the arguments arrive in pieces.
	seenCall map[int]bool
	usage    *Usage
	// responseID / responseModel are the provider's own identifiers for this
	// response, carried onto the usage event so the message detail modal can
	// show what answered. They arrive on every chunk; the first non-empty value
	// wins so a gateway that omits them on later chunks does not blank them.
	responseID    string
	responseModel string
	// finishReason is the provider's last reported reason ("stop", "length",
	// "tool_calls", ...). Reported so the modal shows why the reply ended
	// instead of only whether it was truncated.
	finishReason string
	// sawContent records that the model produced text; a stream that produced
	// nothing at all is a distinct failure (ErrNoOutput).
	sawContent bool
	// truncated records finish_reason=length: the model was cut off at the
	// output cap, so the reply is a prefix. Some gateways send the reason on a
	// chunk with no other content, which is why it is tracked outside the
	// per-choice body below.
	truncated bool
}

// consumeStreamChunk applies one decoded SSE chunk: provider errors end the
// stream, usage is recorded, and the delta is forwarded. It reports whether the
// caller should keep reading.
func (c *openAIClient) consumeStreamChunk(ctx context.Context, ch chan<- Event, chunk oaStreamChunk, st *openAIStreamState) bool {
	if chunk.Error != nil {
		emitTerminal(ctx, ch, fmt.Errorf("openai: %s", chunk.Error.Message))
		return false
	}
	if chunk.Usage != nil {
		st.usage = &Usage{
			InputTokens:     chunk.Usage.PromptTokens,
			OutputTokens:    chunk.Usage.CompletionTokens,
			CacheReadTokens: cachedPromptTokens(chunk.Usage),
			CacheMissTokens: chunk.Usage.PromptCacheMissTokens,
			ThoughtTokens:   reasoningTokens(chunk.Usage),
			// prompt_tokens already includes the cached tokens, so it IS the
			// prompt size.
			PromptTotal: chunk.Usage.PromptTokens,
		}
	}
	if st.responseID == "" && chunk.ID != "" {
		st.responseID = chunk.ID
	}
	if st.responseModel == "" && chunk.Model != "" {
		st.responseModel = chunk.Model
	}
	return st.consumeDelta(ctx, ch, chunk)
}

// readStream parses the SSE body, emitting events until the stream ends.
func (c *openAIClient) readStream(ctx context.Context, body io.Reader, ch chan<- Event) {
	st := &openAIStreamState{seenCall: make(map[int]bool)}
	scanner := newSSEScanner(body)
	sawDone := false
	for {
		payload, ok := nextSSEPayload(scanner)
		if !ok {
			break
		}
		if payload == "[DONE]" {
			sawDone = true
			break
		}
		chunk, parsed := decodeOAStreamChunk(payload)
		if !parsed {
			// A single unparseable frame is not worth failing the turn over:
			// gateways inject keepalives and vendor-specific frames.
			continue
		}
		// A false result means the stream is finished: an error frame was
		// emitted, or the consumer is gone.
		if !c.consumeStreamChunk(ctx, ch, chunk, st) {
			return
		}
	}

	c.finishStream(ctx, ch, st, sawDone, scanner)
}

// finishStream reports how the stream ended once the body is exhausted: a read
// error, a reply cut off mid-stream, a reply cut off at the output cap, an empty
// answer, or a clean finish.
func (c *openAIClient) finishStream(ctx context.Context, ch chan<- Event, st *openAIStreamState, sawDone bool, scanner *bufio.Scanner) {
	if err := scanner.Err(); err != nil && !errors.Is(err, context.Canceled) {
		// A read error is a dropped connection mid-stream: mark it ErrIncomplete
		// so a caller that may repeat the call (a one-off summary) retries it,
		// the same way a body that ended before [DONE] is treated.
		emitTerminal(ctx, ch, fmt.Errorf("openai: read stream: %w: %w", err, ErrIncomplete))
		return
	}
	if st.usage != nil {
		// The response identity rides the usage event: it is the only event that
		// carries per-round accounting, and these fields describe the response
		// that accounting came from.
		st.usage.ResponseModelID = st.responseModel
		st.usage.RequestID = st.responseID
		st.usage.FinishReason = st.finishReason
		emit(ctx, ch, Event{Kind: KindUsage, Usage: st.usage})
	} else if st.responseModel != "" || st.responseID != "" || st.finishReason != "" {
		// A provider that reported no token counts still identified the
		// response: report that much, or the modal shows nothing at all for a
		// turn whose accounting the gateway omitted.
		emit(ctx, ch, Event{Kind: KindUsage, Usage: &Usage{
			ResponseModelID: st.responseModel,
			RequestID:       st.responseID,
			FinishReason:    st.finishReason,
		}})
	}
	if !sawDone && !st.truncated {
		// The connection closed with no [DONE], no finish_reason=length and no
		// provider error, while text or calls had already arrived. That is a
		// body cut off mid-stream, not a finished reply; reporting it as done
		// stores a half-written answer as if it were complete.
		if st.sawContent || len(st.seenCall) > 0 {
			emitTerminal(ctx, ch, fmt.Errorf("openai: stream ended before [DONE]; %w", ErrIncomplete))
			return
		}
	}
	if st.truncated {
		// Checked before ErrNoOutput: a reply cut off during reasoning has no
		// content at all, and "the answer is incomplete" is the useful fact —
		// "the endpoint produced nothing" would send the caller down a retry
		// path that hits the same cap again.
		emitTruncated(ctx, ch)
		return
	}
	if !st.sawContent && st.usage == nil && len(st.seenCall) == 0 {
		// The endpoint accepted the request and then produced nothing. That is
		// a distinct failure from "the model answered with nothing" and the
		// caller surfaces it differently.
		emitTerminal(ctx, ch, ErrNoOutput)
		return
	}
	emitTerminal(ctx, ch, nil)
}

// consumeDelta applies one chunk's choices, emitting what the UI needs. It
// reports false when an event could not be delivered.
func (st *openAIStreamState) consumeDelta(ctx context.Context, ch chan<- Event, chunk oaStreamChunk) bool {
	for _, choice := range chunk.Choices {
		if choice.FinishReason != "" {
			st.finishReason = choice.FinishReason
		}
		if choice.FinishReason == "length" {
			st.truncated = true
		}
		if !emitEach(ctx, ch, reasoningEvents(choice.Delta)) {
			return false
		}
		if choice.Delta.Content != "" {
			st.sawContent = true
			if !emit(ctx, ch, Event{Kind: KindText, Text: choice.Delta.Content}) {
				return false
			}
		}
		if !st.emitToolCalls(ctx, ch, choice.Delta.ToolCalls) {
			return false
		}
	}
	return true
}

// reasoningEvents renders a chunk's reasoning text.
//
// Two field names exist in the wild for the same thing
// (reasoning_content from DeepSeek-style endpoints, reasoning from the
// OpenRouter family); they are mutually exclusive per chunk.
func reasoningEvents(delta oaDelta) []Event {
	for _, reasoning := range []string{delta.ReasoningContent, delta.Reasoning} {
		if reasoning != "" {
			return []Event{{Kind: KindReasoning, Reasoning: reasoning}}
		}
	}
	return nil
}

// emitToolCalls announces each call on first sight and forwards its argument
// fragments.
func (st *openAIStreamState) emitToolCalls(ctx context.Context, ch chan<- Event, calls []oaToolCall) bool {
	for _, tc := range calls {
		idx := 0
		if tc.Index != nil {
			idx = *tc.Index
		}
		// The provider's slot number rides every event: parallel calls stream
		// interleaved, so the consumer needs to know which call a fragment
		// belongs to rather than assuming "the last one".
		index := idx
		if !st.seenCall[idx] {
			st.seenCall[idx] = true
			if !emit(ctx, ch, Event{Kind: KindToolCallStart, ToolCall: &ToolCall{ID: tc.ID, Name: tc.Function.Name, Index: &index}}) {
				return false
			}
		}
		if tc.Function.Arguments != "" {
			if !emit(ctx, ch, Event{Kind: KindToolCallDelta, ToolCall: &ToolCall{Arguments: tc.Function.Arguments, Index: &index}}) {
				return false
			}
		}
	}
	return true
}

// ErrNoOutput means the endpoint returned a well-formed empty stream.
var ErrNoOutput = errors.New("model produced no output")

// ErrIncomplete means the stream closed mid-reply: content had arrived but no
// terminal marker (no [DONE], no finish_reason) followed it. The partial text
// must not be stored as a finished answer.
//
// It is a sentinel so a caller can retry a call that is safe to repeat — a
// one-off summary request is — without pattern-matching the message.
var ErrIncomplete = errors.New("the reply is incomplete")

// ErrVisionUnsupported means an image was sent to a model that cannot read one.
var ErrVisionUnsupported = errors.New("current model does not accept image input")

// resolveTemperature picks the request temperature, honoring an explicit zero
// only when the caller set Deterministic.
func resolveTemperature(req Request) float64 {
	if req.Temperature == 0 {
		return DefaultTemperature
	}
	return req.Temperature
}

// resolveEndpoint completes a configured base URL with a default path.
//
// It delegates to endpointurl.Resolve so the agent's model client agrees with
// the connectivity test and the summarizers about which URL a base resolves to.
// The local copy used to disagree: it treated a namespace base such as
// MiniMax's "/anthropic" as a complete endpoint and posted to it verbatim,
// which 404'd every turn even though "test connection" passed.
func resolveEndpoint(baseURL, defaultPath string) string {
	return endpointurl.Resolve(baseURL, defaultPath)
}

// authHeaderIsAPIKey reports whether the configured auth mode wants x-api-key.
func authHeaderIsAPIKey(mode string) bool {
	return strings.EqualFold(strings.TrimSpace(mode), AuthAPIKey)
}
