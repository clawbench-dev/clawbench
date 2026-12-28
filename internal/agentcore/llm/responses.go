package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"clawbench/internal/providerhttp"
)

// responsesClient speaks the OpenAI Responses API (/v1/responses).
//
// It exists because a growing share of OpenAI-compatible endpoints serve ONLY
// that path: a Codex-oriented gateway answers /chat/completions with 404 and
// tells you to use the Responses endpoint (that is what the "wire API" setting
// on a provider is about). The chat-completions client cannot talk to those at
// all, so the provider's choice is honored here as well as in Codex.
//
// The conversation shape differs from chat completions in three ways this file
// has to bridge:
//
//   - the system prompt is a top-level `instructions` string, not a message;
//   - tool calls and their results are INPUT ITEMS (`function_call` /
//     `function_call_output`) rather than assistant-message fields;
//   - reasoning is an item of its own carrying an `encrypted_content` blob that
//     a stateless (store=false) multi-round turn has to send back.
type responsesClient struct {
	cfg  Config
	url  string
	http *http.Client
	// sessionID is resolved once so every request in this conversation carries
	// the same provider routing id.
	sessionID string
}

// responsesPath is where the Responses API lives under a base URL.
const responsesPath = "/v1/responses"

func newResponsesClient(cfg Config) *responsesClient {
	c := &responsesClient{
		cfg:  cfg,
		url:  resolveEndpoint(cfg.BaseURL, responsesPath),
		http: &http.Client{Timeout: 0}, // streaming: no overall deadline, ctx governs
	}
	if providerhttp.IsOpenCode(cfg.BaseURL, cfg.PresetID) {
		c.sessionID = providerhttp.SessionID(cfg.SessionID)
	}
	return c
}

func (c *responsesClient) Model() string        { return c.cfg.Model }
func (c *responsesClient) SupportsVision() bool { return c.cfg.SupportsVision }

// Request types. Only the fields ClawBench sets are declared; unknown fields in
// responses are ignored by encoding/json.

type resRequest struct {
	Model        string    `json:"model"`
	Instructions string    `json:"instructions,omitempty"`
	Input        []any     `json:"input"`
	Tools        []resTool `json:"tools,omitempty"`
	Stream       bool      `json:"stream"`
	// Store is always false: this loop rebuilds the whole conversation on every
	// round, so it never refers to a server-side response, and asking the
	// provider to keep one would persist the user's conversation for no reason.
	Store bool `json:"store"`
	// Include asks for the encrypted reasoning payload. Without it a reasoning
	// model's item comes back with no ciphertext, and a store=false turn cannot
	// send it back on the next round.
	Include         []string      `json:"include,omitempty"`
	MaxOutputTokens int           `json:"max_output_tokens,omitempty"`
	Temperature     *float64      `json:"temperature,omitempty"`
	Reasoning       *resReasoning `json:"reasoning,omitempty"`
	// PromptCacheKey groups requests of one conversation onto the same prompt
	// cache. Sent only to OpenAI's own endpoint, for the same reason the chat
	// client does (see openAIPromptCacheKey).
	PromptCacheKey string `json:"prompt_cache_key,omitempty"`
}

type resReasoning struct {
	Effort string `json:"effort,omitempty"`
	// Summary asks the model to expose a readable summary of its thinking, which
	// is what the UI shows as the reasoning block.
	Summary string `json:"summary,omitempty"`
}

type resTool struct {
	Type        string         `json:"type"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters"`
}

// resInputMessage is a replayed user/system/assistant message. Content is a
// string when there is no image and a part array when there is, the same split
// the chat client makes.
type resInputMessage struct {
	Type    string `json:"type,omitempty"`
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type resContentPart struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	// ImageURL is a plain string here (chat completions wraps it in an object),
	// and a data URL for a local picture — the only form an endpoint can read
	// without a reachable address.
	ImageURL string `json:"image_url,omitempty"`
}

// resFunctionCall replays an assistant tool call made on an earlier round.
type resFunctionCall struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// resFunctionCallOutput carries one tool's result back.
type resFunctionCallOutput struct {
	Type   string `json:"type"`
	CallID string `json:"call_id"`
	// Output is a string, or a part array when the result carries images.
	Output any `json:"output"`
}

// resInputReasoning is a replayed reasoning item. The API only accepts one on a
// stateless turn when it carries the provider's own id and ciphertext.
type resInputReasoning struct {
	Type             string           `json:"type"`
	ID               string           `json:"id"`
	EncryptedContent string           `json:"encrypted_content"`
	Summary          []resSummaryText `json:"summary,omitempty"`
}

type resSummaryText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// resReasoningSignature is how the reasoning item's identity travels through
// llm.Thinking.Signature: the id and the provider's opaque ciphertext, as JSON.
//
// Signature is already defined as the provider's opaque proof that it produced
// this block, and Anthropic puts its signature there; this is the Responses
// equivalent. Storing the two parts as JSON rather than concatenating keeps
// them separable — the ciphertext is base64 with no delimiter that can be
// trusted.
type resReasoningSignature struct {
	ID        string `json:"id"`
	Encrypted string `json:"encrypted_content"`
}

// Stream event types.

type resResponse struct {
	ID     string `json:"id"`
	Model  string `json:"model"`
	Status string `json:"status"`
	// IncompleteDetails.Reason is "max_output_tokens" when the reply was cut at
	// the output cap, and something else (content_filter, ...) otherwise.
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Usage *resUsage `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Code    string `json:"code"`
	} `json:"error"`
}

type resUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	// input_tokens already includes the cached part (OpenAI's convention).
	InputTokensDetails *struct {
		CachedTokens     int `json:"cached_tokens"`
		CacheWriteTokens int `json:"cache_write_tokens"`
	} `json:"input_tokens_details"`
	// reasoning_tokens is a SUBSET of output_tokens, never added to it.
	OutputTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

type resItem struct {
	Type string `json:"type"`
	// ID is the item's own id (msg_…, fc_…, rs_…). CallID is the handle a
	// function_call pairs with its output; only the latter is meaningful for
	// tool pairing.
	ID               string `json:"id"`
	CallID           string `json:"call_id"`
	Name             string `json:"name"`
	Arguments        string `json:"arguments"`
	Role             string `json:"role"`
	EncryptedContent string `json:"encrypted_content"`
	Content          []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

type resEvent struct {
	Type        string       `json:"type"`
	Response    *resResponse `json:"response"`
	Item        *resItem     `json:"item"`
	ItemID      string       `json:"item_id"`
	OutputIndex *int         `json:"output_index"`
	Delta       string       `json:"delta"`
	// The "error" event carries these two at the top level; some gateways nest
	// them under "error" instead.
	Message string `json:"message"`
	Code    string `json:"code"`
	Error   *struct {
		Message string `json:"message"`
		Code    string `json:"code"`
	} `json:"error"`
}

func (c *responsesClient) Stream(ctx context.Context, req Request) (<-chan Event, error) {
	body, err := c.buildBody(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("responses: build request: %w", err)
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
		return nil, fmt.Errorf("responses: request: %w", err)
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

func (c *responsesClient) buildBody(req Request) ([]byte, error) {
	input, err := c.buildInput(req)
	if err != nil {
		return nil, err
	}
	body := resRequest{
		Model:           c.cfg.Model,
		Instructions:    req.System,
		Input:           input,
		Stream:          true,
		Store:           false,
		Include:         []string{"reasoning.encrypted_content"},
		MaxOutputTokens: req.MaxOutputTokens,
	}
	if effort := normalizeEffort(req.ReasoningEffort); effort != "" {
		// Reasoning models accept only their own temperature, so an explicit
		// level and a temperature cannot both be sent.
		body.Reasoning = &resReasoning{Effort: effort, Summary: "auto"}
	} else {
		temperature := resolveTemperature(req)
		body.Temperature = &temperature
	}
	if key := openAIPromptCacheKey(c.cfg.BaseURL, req.SessionID); key != "" {
		body.PromptCacheKey = key
	}
	for _, t := range req.Tools {
		body.Tools = append(body.Tools, resTool{
			Type:        oaCallTypeFunction,
			Name:        t.Name,
			Description: t.Description,
			Parameters:  t.Parameters,
		})
	}
	return json.Marshal(body)
}

// buildInput flattens the part-based conversation into input items.
func (c *responsesClient) buildInput(req Request) ([]any, error) {
	var items []any
	for _, m := range req.Messages {
		switch m.Role {
		case RoleAssistant:
			next, err := assistantItems(m)
			if err != nil {
				return nil, err
			}
			items = append(items, next...)

		case RoleTool:
			// One output item per result, in the order the results were
			// recorded: the API pairs each with its own call_id rather than by
			// position, so no merging is needed.
			for _, p := range m.Parts {
				if p.ToolResult == nil {
					continue
				}
				output, err := c.toolOutput(p.ToolResult)
				if err != nil {
					return nil, err
				}
				items = append(items, resFunctionCallOutput{
					Type:   "function_call_output",
					CallID: p.ToolResult.CallID,
					Output: output,
				})
			}

		default: // system / user
			content, err := c.messageContent(m.Parts)
			if err != nil {
				return nil, err
			}
			items = append(items, resInputMessage{Role: string(m.Role), Content: content})
		}
	}
	return items, nil
}

// assistantItems renders one assistant turn: its reasoning item (when it came
// with a replayable signature), one message item for the text, then the tool
// calls it requested.
//
// The text is gathered into a SINGLE message item. Emitting one item per part
// would send the model its own reply split at token boundaries (the same
// fragmentation the chat client avoids by merging consecutive parts).
func assistantItems(m Message) ([]any, error) {
	var out []any
	var text string
	var calls []any
	for _, p := range m.Parts {
		switch {
		case p.Thinking != nil:
			if item, ok := replayableReasoning(p.Thinking); ok {
				out = append(out, item)
			}
		case p.ToolCall != nil:
			calls = append(calls, resFunctionCall{
				Type:      "function_call",
				CallID:    p.ToolCall.ID,
				Name:      p.ToolCall.Name,
				Arguments: p.ToolCall.Arguments,
			})
		case p.Image != nil:
			// An assistant turn never produces images in this loop; silently
			// dropping one would hide a bug in the caller.
			return nil, errors.New("responses: assistant messages cannot carry images")
		default:
			text += p.Text
		}
	}
	if text != "" {
		out = append(out, resInputMessage{
			Type:    "message",
			Role:    string(RoleAssistant),
			Content: []resContentPart{{Type: "output_text", Text: text}},
		})
	}
	return append(out, calls...), nil
}

// replayableReasoning rebuilds a reasoning input item from the signature the
// stream recorded.
//
// A reasoning block without the provider's id and ciphertext is NOT replayed:
// the API rejects a reasoning item it cannot decrypt, and a provider that does
// not issue ciphertext (or a conversation replayed from chat_history, which
// carries no signature) simply goes without one.
func replayableReasoning(t *Thinking) (any, bool) {
	if t == nil || t.Signature == "" {
		return nil, false
	}
	var sig resReasoningSignature
	if err := json.Unmarshal([]byte(t.Signature), &sig); err != nil || sig.ID == "" || sig.Encrypted == "" {
		return nil, false
	}
	item := resInputReasoning{
		Type:             "reasoning",
		ID:               sig.ID,
		EncryptedContent: sig.Encrypted,
	}
	if t.Text != "" {
		item.Summary = []resSummaryText{{Type: "summary_text", Text: t.Text}}
	}
	return item, true
}

// messageContent renders a message's parts: a plain string when there are no
// images (the form every endpoint accepts) and a part array when there are.
//
// The text part is only emitted when there IS text: an image-only message is
// what the PDF page transcriber sends, and providers reject an empty text item.
func (c *responsesClient) messageContent(parts []Part) (any, error) {
	var text string
	var images []Image
	for _, p := range parts {
		switch {
		case p.Image != nil:
			images = append(images, *p.Image)
		case p.ToolResult != nil:
			t, imgs := splitToolResultParts(p.ToolResult.Parts)
			text += t
			images = append(images, imgs...)
		default:
			text += p.Text
		}
	}
	if len(images) == 0 {
		return text, nil
	}
	if !c.SupportsVision() {
		// Refuse rather than send bytes the model will reject with an opaque
		// 400. The caller turns this into a tool error the model can read.
		return nil, ErrVisionUnsupported
	}
	return imageContentParts(text, images), nil
}

// toolOutput renders one tool result's payload: text alone is a string, images
// make it a part array.
func (c *responsesClient) toolOutput(res *ToolResult) (any, error) {
	text, images := splitToolResultParts(res.Parts)
	if len(images) == 0 {
		return text, nil
	}
	if !c.SupportsVision() {
		return nil, ErrVisionUnsupported
	}
	return imageContentParts(text, images), nil
}

// imageContentParts builds the part array for some text plus images.
func imageContentParts(text string, images []Image) []resContentPart {
	out := make([]resContentPart, 0, len(images)+1)
	if text != "" {
		out = append(out, resContentPart{Type: "input_text", Text: text})
	}
	for _, img := range images {
		out = append(out, resContentPart{Type: "input_image", ImageURL: imageURL(img)})
	}
	return out
}

// responsesStreamState is one stream's running totals.
type responsesStreamState struct {
	// seenCall records the item slots already announced, so a start event opens
	// each UI card exactly once. Keyed by the provider's output_index.
	seenCall map[int]bool
	// itemIndex remembers which slot an output item id belongs to: argument
	// deltas name the item, and the index may be the only thing the event omits.
	itemIndex map[string]int
	// argsChars counts the argument characters forwarded per slot. A gateway
	// that delivers the whole function_call item at output_item.done (and no
	// deltas) has sent nothing yet; this is how that is told apart from a call
	// whose deltas already streamed.
	argsChars map[int]int
	// usage is the response's own accounting, present on the closing event.
	usage         *Usage
	responseID    string
	responseModel string
	finishReason  string
	// sawContent records that the model produced text; a stream that produced
	// nothing at all is a distinct failure (ErrNoOutput).
	sawContent bool
	// sawReasoning records that a thinking block streamed, so a stream cut off
	// during reasoning is not mistaken for an empty one.
	sawReasoning bool
	// truncated records an output-cap stop: the model was cut off, so the reply
	// is a prefix.
	truncated bool
	// completed records that the provider closed the response itself, which is
	// how a body that ended mid-stream is told apart from a finished reply.
	completed bool
}

// readStream parses the SSE body, emitting events until the stream ends.
func (c *responsesClient) readStream(ctx context.Context, body io.Reader, ch chan<- Event) {
	st := &responsesStreamState{
		seenCall:  make(map[int]bool),
		itemIndex: make(map[string]int),
		argsChars: make(map[int]int),
	}
	scanner := newSSEScanner(body)
	for {
		payload, ok := nextSSEPayload(scanner)
		if !ok {
			break
		}
		ev, parsed := decodeResEvent(payload)
		if !parsed {
			// A single unparseable frame is not worth failing the turn over:
			// gateways inject keepalives and vendor-specific frames.
			continue
		}
		if !c.consumeEvent(ctx, ch, ev, st) {
			return
		}
	}
	c.finishStream(ctx, ch, st, scanner)
}

// decodeResEvent parses one SSE frame.
func decodeResEvent(payload string) (resEvent, bool) {
	var ev resEvent
	if err := json.Unmarshal([]byte(payload), &ev); err != nil {
		return resEvent{}, false
	}
	if ev.Type == "" {
		// A frame with no type cannot be placed, so it is dropped like any
		// other unknown frame.
		return resEvent{}, false
	}
	return ev, true
}

// consumeEvent applies one decoded event. It reports whether the caller should
// keep reading.
func (c *responsesClient) consumeEvent(ctx context.Context, ch chan<- Event, ev resEvent, st *responsesStreamState) bool { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	switch ev.Type {
	case "response.created", "response.in_progress":
		c.noteIdentity(ev.Response, st)

	case "response.output_item.added":
		if ev.Item == nil {
			return true
		}
		switch ev.Item.Type {
		case "function_call":
			return st.startCall(ctx, ch, ev.Item, ev.OutputIndex)
		case "reasoning":
			// Nothing is shown yet: the summary streams as its own deltas and
			// the replay signature only arrives when the item closes.
		}

	case "response.output_text.delta":
		if ev.Delta == "" {
			return true
		}
		st.sawContent = true
		return emit(ctx, ch, Event{Kind: KindText, Text: ev.Delta})

	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		// Two names for the same thing: the readable summary of the model's
		// thinking, and (on gateways that expose it) the raw reasoning text.
		if ev.Delta == "" {
			return true
		}
		st.sawReasoning = true
		return emit(ctx, ch, Event{Kind: KindReasoning, Reasoning: ev.Delta})

	case "response.function_call_arguments.delta":
		if ev.Delta == "" {
			return true
		}
		idx, ok := st.callIndex(ev.ItemID, ev.OutputIndex)
		if !ok {
			// A fragment for a call whose start was never seen. Forwarding it
			// would splice arguments into an unrelated call.
			return true
		}
		st.argsChars[idx] += len(ev.Delta)
		return emit(ctx, ch, Event{Kind: KindToolCallDelta, ToolCall: &ToolCall{Arguments: ev.Delta, Index: &idx}})

	case "response.output_item.done":
		if ev.Item == nil {
			return true
		}
		return st.finishItem(ctx, ch, ev.Item, ev.OutputIndex)

	case "response.completed", "response.incomplete":
		st.completed = true
		c.noteIdentity(ev.Response, st)
		if ev.Response != nil {
			st.recordUsage(ev.Response.Usage)
			st.finishReason = responseFinishReason(ev.Response)
			st.truncated = incompleteAtOutputCap(ev.Response)
		}

	case "response.failed":
		msg := "the response failed"
		if ev.Response != nil && ev.Response.Error != nil && ev.Response.Error.Message != "" {
			msg = ev.Response.Error.Message
		}
		emitTerminal(ctx, ch, fmt.Errorf("responses: %s", msg))
		return false

	case "error":
		msg := ev.Message
		if msg == "" && ev.Error != nil {
			msg = ev.Error.Message
		}
		if msg == "" {
			msg = "the endpoint reported an error"
		}
		emitTerminal(ctx, ch, fmt.Errorf("responses: %s", msg))
		return false
	}
	return true
}

// noteIdentity copies the response's own identifiers (the request id and the
// model that actually answered) onto the stream state. The LAST event that
// names them wins: response.created echoes the requested model, while the
// closing response object is the authoritative record of what answered.
func (c *responsesClient) noteIdentity(resp *resResponse, st *responsesStreamState) {
	if resp == nil {
		return
	}
	if resp.ID != "" {
		st.responseID = resp.ID
	}
	if resp.Model != "" {
		st.responseModel = resp.Model
	}
}

// recordUsage maps the response's token accounting onto Usage.
func (st *responsesStreamState) recordUsage(u *resUsage) {
	if u == nil {
		return
	}
	usage := &Usage{
		InputTokens:  u.InputTokens,
		OutputTokens: u.OutputTokens,
		// input_tokens already includes the cached tokens, so it IS the prompt
		// size (the same convention as chat completions).
		PromptTotal: u.InputTokens,
	}
	if u.InputTokensDetails != nil {
		usage.CacheReadTokens = u.InputTokensDetails.CachedTokens
		usage.CacheWriteTokens = u.InputTokensDetails.CacheWriteTokens
	}
	if u.OutputTokensDetails != nil {
		usage.ThoughtTokens = u.OutputTokensDetails.ReasoningTokens
	}
	st.usage = usage
}

// responseFinishReason is what the metadata panel shows as "finish reason".
//
// Chat completions reports "stop"/"length"/"tool_calls"; this API reports a
// response status plus, when it stopped early, the reason. The reason is the
// more useful of the two ("max_output_tokens" says exactly what happened), so
// it wins when present.
func responseFinishReason(resp *resResponse) string {
	if resp == nil {
		return ""
	}
	if resp.IncompleteDetails != nil && resp.IncompleteDetails.Reason != "" {
		return resp.IncompleteDetails.Reason
	}
	return resp.Status
}

// incompleteAtOutputCap reports whether the reply stopped at the output cap.
func incompleteAtOutputCap(resp *resResponse) bool {
	if resp == nil {
		return false
	}
	if resp.IncompleteDetails != nil {
		return resp.IncompleteDetails.Reason == "max_output_tokens"
	}
	return false
}

// startCall announces a function_call item, opening its UI card once.
func (st *responsesStreamState) startCall(ctx context.Context, ch chan<- Event, item *resItem, outputIndex *int) bool {
	idx := outputSlot(outputIndex)
	if st.seenCall[idx] {
		return true
	}
	st.seenCall[idx] = true
	if item.ID != "" {
		st.itemIndex[item.ID] = idx
	}
	slot := idx
	return emit(ctx, ch, Event{Kind: KindToolCallStart, ToolCall: &ToolCall{
		// The call id is the handle the result pairs with; the item id (fc_…)
		// is not, so it is used only when no call id was supplied.
		ID:    firstNonEmpty(item.CallID, item.ID),
		Name:  item.Name,
		Index: &slot,
	}})
}

// callIndex resolves which slot an argument fragment belongs to: the event's
// own output_index when it has one, otherwise the slot opened for that item id.
func (st *responsesStreamState) callIndex(itemID string, outputIndex *int) (int, bool) {
	if outputIndex != nil {
		idx := *outputIndex
		if st.seenCall[idx] {
			return idx, true
		}
		return idx, false
	}
	if idx, ok := st.itemIndex[itemID]; ok {
		return idx, true
	}
	return 0, false
}

// outputSlot reads an event's output_index, defaulting to 0 the way the chat
// client defaults a missing tool-call index.
func outputSlot(outputIndex *int) int {
	if outputIndex == nil {
		return 0
	}
	return *outputIndex
}

// finishItem handles the closing event for one output item.
func (st *responsesStreamState) finishItem(ctx context.Context, ch chan<- Event, item *resItem, outputIndex *int) bool {
	switch item.Type {
	case "function_call":
		idx := outputSlot(outputIndex)
		if !st.seenCall[idx] {
			// The gateway never announced the call. Announce it now rather than
			// dropping a decision the model made.
			if !st.startCall(ctx, ch, item, outputIndex) {
				return false
			}
			// A start event has no index pointer from the caller here; make sure
			// the item id is still recorded for later lookups.
			if item.ID != "" {
				st.itemIndex[item.ID] = idx
			}
		}
		if st.argsChars[idx] == 0 && item.Arguments != "" {
			// No deltas arrived: this item carries the arguments in one piece.
			st.argsChars[idx] += len(item.Arguments)
			slot := idx
			return emit(ctx, ch, Event{Kind: KindToolCallDelta, ToolCall: &ToolCall{Arguments: item.Arguments, Index: &slot}})
		}

	case "message":
		if st.sawContent {
			return true
		}
		// No text deltas arrived: take the finished message's text so a gateway
		// that batches its output still produces an answer.
		var text string
		for _, c := range item.Content {
			text += c.Text
		}
		if text == "" {
			return true
		}
		st.sawContent = true
		return emit(ctx, ch, Event{Kind: KindText, Text: text})

	case "reasoning":
		// The encrypted payload is what makes this block replayable on the next
		// round of a store=false turn. Without it the block is display-only and
		// the signature stays empty.
		if item.ID == "" || item.EncryptedContent == "" {
			return true
		}
		sig, err := json.Marshal(resReasoningSignature{ID: item.ID, Encrypted: item.EncryptedContent})
		if err != nil {
			return true
		}
		return emit(ctx, ch, Event{Kind: KindReasoningSignature, Signature: string(sig)})
	}
	return true
}

// finishStream reports how the stream ended once the body is exhausted.
func (c *responsesClient) finishStream(ctx context.Context, ch chan<- Event, st *responsesStreamState, scanner *bufio.Scanner) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	if err := scanner.Err(); err != nil && !errors.Is(err, context.Canceled) {
		// A read error is a dropped connection mid-stream: mark it ErrIncomplete
		// so a caller that may repeat the call retries it (see openai.go).
		emitTerminal(ctx, ch, fmt.Errorf("responses: read stream: %w: %w", err, ErrIncomplete))
		return
	}
	if st.usage != nil {
		st.usage.ResponseModelID = st.responseModel
		st.usage.RequestID = st.responseID
		st.usage.FinishReason = st.finishReason
		emit(ctx, ch, Event{Kind: KindUsage, Usage: st.usage})
	} else if st.responseModel != "" || st.responseID != "" || st.finishReason != "" {
		emit(ctx, ch, Event{Kind: KindUsage, Usage: &Usage{
			ResponseModelID: st.responseModel,
			RequestID:       st.responseID,
			FinishReason:    st.finishReason,
		}})
	}
	if !st.completed && !st.truncated {
		// The connection closed without the provider closing the response: that
		// is a body cut off mid-stream, not a finished reply. Reporting it as
		// done would store a half-written answer as if it were complete.
		if st.sawContent || st.sawReasoning || len(st.seenCall) > 0 {
			emitTerminal(ctx, ch, fmt.Errorf("responses: stream ended before the response completed; %w", ErrIncomplete))
			return
		}
	}
	if st.truncated {
		// Checked before ErrNoOutput: a reply cut off during reasoning has no
		// content at all, and "the answer is incomplete" is the useful fact.
		emitTruncated(ctx, ch)
		return
	}
	if !st.sawContent && !st.sawReasoning && st.usage == nil && len(st.seenCall) == 0 {
		emitTerminal(ctx, ch, ErrNoOutput)
		return
	}
	emitTerminal(ctx, ch, nil)
}

// firstNonEmpty returns the first non-empty string.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
