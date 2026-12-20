package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// These tests pin the Responses API client (/v1/responses): what it puts on the
// wire, what it makes of the stream, and the two failure states that produce a
// "the agent said nothing" report — a body cut off before the response closed,
// and a reply stopped at the output cap.

// resCapture records what the client actually sent.
type resCapture struct {
	mu   sync.Mutex
	path string
	body []byte
}

func (c *resCapture) request() (string, map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var decoded map[string]any
	_ = json.Unmarshal(c.body, &decoded)
	return c.path, decoded
}

// resServer serves the given SSE frames on any path and records the request.
func resServer(t *testing.T, frames []string) (*httptest.Server, *resCapture) {
	t.Helper()
	cap := &resCapture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		cap.mu.Lock()
		cap.path = r.URL.Path
		cap.body = raw
		cap.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range frames {
			_, _ = io.WriteString(w, "data: "+f+"\n\n")
		}
	}))
	t.Cleanup(srv.Close)
	return srv, cap
}

// resClient builds a responses-protocol client against base.
func resClient(t *testing.T, base string) Client {
	t.Helper()
	c, err := New(Config{
		Protocol: ProtocolOpenAI, WireAPI: WireAPIResponses,
		BaseURL: base, APIKey: "k", Model: "m1",
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestResponses_StreamsTextAndUsage pins the happy path: the request shape and
// the parsed stream.
func TestResponses_StreamsTextAndUsage(t *testing.T) {
	srv, cap := resServer(t, []string{
		`{"type":"response.created","response":{"id":"resp_1","model":"m1","status":"in_progress"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"message","id":"msg_1","role":"assistant"}}`,
		`{"type":"response.output_text.delta","output_index":0,"delta":"Hel"}`,
		`{"type":"response.output_text.delta","output_index":0,"delta":"lo"}`,
		`{"type":"response.completed","response":{"id":"resp_1","model":"m1-actual","status":"completed","usage":{"input_tokens":11,"output_tokens":7,"input_tokens_details":{"cached_tokens":3},"output_tokens_details":{"reasoning_tokens":2}}}}`,
	})

	c := resClient(t, srv.URL)
	ch, err := c.Stream(context.Background(), Request{
		System:          "be brief",
		Messages:        []Message{TextMessage(RoleUser, "hi")},
		Tools:           []ToolSpec{{Name: "read", Description: "read a file", Parameters: map[string]any{"type": "object"}}},
		MaxOutputTokens: 512,
		ReasoningEffort: EffortHigh,
	})
	if err != nil {
		t.Fatal(err)
	}
	events := collectEvents(t, ch)

	var text strings.Builder
	var usage *Usage
	var terminal EventKind
	for _, ev := range events {
		switch ev.Kind {
		case KindText:
			text.WriteString(ev.Text)
		case KindUsage:
			usage = ev.Usage
		case KindDone, KindError:
			terminal = ev.Kind
		}
	}
	if text.String() != "Hello" {
		t.Fatalf("streamed text = %q", text.String())
	}
	if terminal != KindDone {
		t.Fatalf("expected a done terminal, got %v", terminal)
	}
	if usage == nil {
		t.Fatal("usage must be reported")
	}
	if usage.InputTokens != 11 || usage.OutputTokens != 7 || usage.CacheReadTokens != 3 || usage.ThoughtTokens != 2 {
		t.Fatalf("usage = %+v", usage)
	}
	if usage.PromptTotal != 11 {
		t.Fatalf("input_tokens already includes the cached part, prompt total = %d", usage.PromptTotal)
	}
	if usage.RequestID != "resp_1" || usage.ResponseModelID != "m1-actual" || usage.FinishReason != "completed" {
		t.Fatalf("response identity lost: %+v", usage)
	}

	path, body := cap.request()
	if path != "/v1/responses" {
		t.Fatalf("the wire setting must reach /v1/responses, got %q", path)
	}
	if body["model"] != "m1" || body["stream"] != true {
		t.Fatalf("model/stream missing from the request: %v", body)
	}
	if body["instructions"] != "be brief" {
		t.Fatalf("the system prompt belongs in instructions, got %v", body["instructions"])
	}
	if body["store"] != false {
		t.Fatal("store must be false: this loop rebuilds the conversation and never reuses a server-side response")
	}
	if inc, _ := body["include"].([]any); len(inc) != 1 || inc[0] != "reasoning.encrypted_content" {
		t.Fatalf("include must ask for the encrypted reasoning payload, got %v", body["include"])
	}
	if body["max_output_tokens"] != float64(512) {
		t.Fatalf("max_output_tokens = %v", body["max_output_tokens"])
	}
	if _, ok := body["temperature"]; ok {
		t.Fatal("a reasoning level and a temperature cannot both be sent: reasoning models accept only their own")
	}
	reasoning, _ := body["reasoning"].(map[string]any)
	if reasoning == nil || reasoning["effort"] != "high" || reasoning["summary"] != "auto" {
		t.Fatalf("reasoning = %v", body["reasoning"])
	}
	tools, _ := body["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools must be declared, got %v", body["tools"])
	}
	tool, _ := tools[0].(map[string]any)
	if tool["type"] != "function" || tool["name"] != "read" || tool["description"] != "read a file" {
		t.Fatalf("tool shape = %v", tool)
	}
	input, _ := body["input"].([]any)
	if len(input) != 1 {
		t.Fatalf("input = %v", body["input"])
	}
	msg, _ := input[0].(map[string]any)
	if msg["role"] != "user" || msg["content"] != "hi" {
		t.Fatalf("a text-only user turn is a plain string message, got %v", msg)
	}
}

// TestResponses_StreamsParallelToolCalls pins that interleaved argument deltas
// land on the call they belong to: the event carries the item it is for, not
// "the most recent call".
func TestResponses_StreamsParallelToolCalls(t *testing.T) {
	srv, _ := resServer(t, []string{
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_a","call_id":"call_a","name":"read","arguments":""}}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_b","call_id":"call_b","name":"glob","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_a","delta":"{\"path\":"}`,
		`{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"fc_b","delta":"{\"pattern\":"}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_a","delta":"\"a.txt\"}"}`,
		`{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"fc_b","delta":"\"*.go\"}"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_a","call_id":"call_a","name":"read","arguments":"{\"path\":\"a.txt\"}"}}`,
		`{"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","id":"fc_b","call_id":"call_b","name":"glob","arguments":"{\"pattern\":\"*.go\"}"}}`,
		`{"type":"response.completed","response":{"id":"resp_2","model":"m1","status":"completed","usage":{"input_tokens":5,"output_tokens":4}}}`,
	})

	c := resClient(t, srv.URL)
	ch, err := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	if err != nil {
		t.Fatal(err)
	}
	events := collectEvents(t, ch)

	argsBySlot := map[int]string{}
	names := map[int]string{}
	ids := map[int]string{}
	for _, ev := range events {
		switch ev.Kind {
		case KindToolCallStart:
			names[*ev.ToolCall.Index] = ev.ToolCall.Name
			ids[*ev.ToolCall.Index] = ev.ToolCall.ID
		case KindToolCallDelta:
			argsBySlot[*ev.ToolCall.Index] += ev.ToolCall.Arguments
		}
	}
	if len(names) != 2 {
		t.Fatalf("both calls must be announced once, got %v", names)
	}
	if ids[0] != "call_a" || ids[1] != "call_b" {
		t.Fatalf("the call id (not the item id) pairs the result, got %v", ids)
	}
	if argsBySlot[0] != `{"path":"a.txt"}` || argsBySlot[1] != `{"pattern":"*.go"}` {
		t.Fatalf("interleaved arguments were spliced together: %v", argsBySlot)
	}
	if got := lastEvent(t, events).Kind; got != KindDone {
		t.Fatalf("expected a done terminal, got %v", got)
	}
}

// TestResponses_BatchedFunctionCallAtItemDone pins the gateway that sends no
// argument deltas and delivers the whole call in output_item.done. Without the
// fallback the call exists with an empty argument object.
func TestResponses_BatchedFunctionCallAtItemDone(t *testing.T) {
	srv, _ := resServer(t, []string{
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_a","call_id":"call_a","name":"read","arguments":"{\"path\":\"a.txt\"}"}}`,
		`{"type":"response.completed","response":{"id":"resp_3","model":"m1","status":"completed","usage":{"input_tokens":5,"output_tokens":4}}}`,
	})

	c := resClient(t, srv.URL)
	ch, err := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	if err != nil {
		t.Fatal(err)
	}
	var started bool
	var args string
	for _, ev := range collectEvents(t, ch) {
		switch ev.Kind {
		case KindToolCallStart:
			started = true
		case KindToolCallDelta:
			args += ev.ToolCall.Arguments
		}
	}
	if !started {
		t.Fatal("a function_call item must still open its call card")
	}
	if args != `{"path":"a.txt"}` {
		t.Fatalf("the item's arguments must be forwarded, got %q", args)
	}
}

// TestResponses_ReasoningSummaryAndSignature pins the thinking block and the
// replayable signature the next round needs.
func TestResponses_ReasoningSummaryAndSignature(t *testing.T) {
	srv, _ := resServer(t, []string{
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1"}}`,
		`{"type":"response.reasoning_summary_text.delta","output_index":0,"item_id":"rs_1","delta":"thinking "}`,
		`{"type":"response.reasoning_summary_text.delta","output_index":0,"item_id":"rs_1","delta":"hard"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_1","encrypted_content":"CIPHER"}}`,
		`{"type":"response.output_text.delta","output_index":1,"delta":"answer"}`,
		`{"type":"response.completed","response":{"id":"resp_4","model":"m1","status":"completed","usage":{"input_tokens":5,"output_tokens":9,"output_tokens_details":{"reasoning_tokens":4}}}}`,
	})

	c := resClient(t, srv.URL)
	ch, err := c.Stream(context.Background(), Request{
		Messages: []Message{TextMessage(RoleUser, "hi")}, ReasoningEffort: EffortMedium,
	})
	if err != nil {
		t.Fatal(err)
	}
	var reasoning, signature, text string
	for _, ev := range collectEvents(t, ch) {
		switch ev.Kind {
		case KindReasoning:
			reasoning += ev.Reasoning
		case KindReasoningSignature:
			signature = ev.Signature
		case KindText:
			text += ev.Text
		}
	}
	if reasoning != "thinking hard" {
		t.Fatalf("reasoning text = %q", reasoning)
	}
	if text != "answer" {
		t.Fatalf("the answer must not be mixed into the reasoning: %q", text)
	}
	var sig resReasoningSignature
	if err := json.Unmarshal([]byte(signature), &sig); err != nil {
		t.Fatalf("signature is not the recorded JSON: %v (%q)", err, signature)
	}
	if sig.ID != "rs_1" || sig.Encrypted != "CIPHER" {
		t.Fatalf("signature = %+v", sig)
	}
}

// TestResponses_ReplaysConversation pins the request shape of a later round:
// the reasoning item (with its ciphertext), the assistant text as one message
// item, the tool call and its result as items of their own.
func TestResponses_ReplaysConversation(t *testing.T) {
	srv, cap := resServer(t, []string{
		`{"type":"response.completed","response":{"id":"resp_5","model":"m1","status":"completed","usage":{"input_tokens":5,"output_tokens":4}}}`,
	})
	sig, _ := json.Marshal(resReasoningSignature{ID: "rs_1", Encrypted: "CIPHER"})

	c := resClient(t, srv.URL)
	ch, err := c.Stream(context.Background(), Request{
		Messages: []Message{
			TextMessage(RoleUser, "read a.txt"),
			{Role: RoleAssistant, Parts: []Part{
				{Thinking: &Thinking{Text: "thinking", Signature: string(sig)}},
				{Text: "Let me "},
				{Text: "look."},
				{ToolCall: &ToolCall{ID: "call_a", Name: "read", Arguments: `{"path":"a.txt"}`}},
			}},
			{Role: RoleTool, Parts: []Part{
				{ToolResult: &ToolResult{CallID: "call_a", Parts: []Part{{Text: "file body"}}}},
			}},
			TextMessage(RoleUser, "and now?"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	collectEvents(t, ch)

	_, body := cap.request()
	input, _ := body["input"].([]any)
	if len(input) != 6 {
		t.Fatalf("expected user, reasoning, message, function_call, function_call_output, user; got %d items: %v", len(input), input)
	}

	user, _ := input[0].(map[string]any)
	if user["role"] != "user" || user["content"] != "read a.txt" {
		t.Fatalf("user item = %v", user)
	}

	reasoning, _ := input[1].(map[string]any)
	if reasoning["type"] != "reasoning" || reasoning["id"] != "rs_1" || reasoning["encrypted_content"] != "CIPHER" {
		t.Fatalf("the reasoning item must be replayed with its ciphertext, got %v", reasoning)
	}
	if summary, _ := reasoning["summary"].([]any); len(summary) != 1 {
		t.Fatalf("the summary text rides along with the item, got %v", reasoning["summary"])
	}

	assistant, _ := input[2].(map[string]any)
	if assistant["role"] != "assistant" {
		t.Fatalf("assistant item = %v", assistant)
	}
	content, _ := assistant["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("an assistant turn's text is ONE message item, not one per fragment: %v", content)
	}
	if part, _ := content[0].(map[string]any); part["type"] != "output_text" || part["text"] != "Let me look." {
		t.Fatalf("assistant text part = %v", content[0])
	}

	call, _ := input[3].(map[string]any)
	if call["type"] != "function_call" || call["call_id"] != "call_a" || call["name"] != "read" || call["arguments"] != `{"path":"a.txt"}` {
		t.Fatalf("function_call item = %v", call)
	}

	result, _ := input[4].(map[string]any)
	if result["type"] != "function_call_output" || result["call_id"] != "call_a" || result["output"] != "file body" {
		t.Fatalf("function_call_output item = %v", result)
	}
}

// TestResponses_ReasoningWithoutCiphertextIsNotReplayed pins that a block the
// API could not decrypt is left out rather than sent back and rejected.
func TestResponses_ReasoningWithoutCiphertextIsNotReplayed(t *testing.T) {
	srv, cap := resServer(t, []string{
		`{"type":"response.completed","response":{"id":"resp_6","model":"m1","status":"completed","usage":{"input_tokens":5,"output_tokens":4}}}`,
	})
	sig, _ := json.Marshal(resReasoningSignature{ID: "rs_1"})

	c := resClient(t, srv.URL)
	ch, err := c.Stream(context.Background(), Request{
		Messages: []Message{
			{Role: RoleAssistant, Parts: []Part{
				{Thinking: &Thinking{Text: "thinking", Signature: string(sig)}},
				{Text: "hi"},
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	collectEvents(t, ch)

	_, body := cap.request()
	input, _ := body["input"].([]any)
	for _, item := range input {
		if m, _ := item.(map[string]any); m["type"] == "reasoning" {
			t.Fatalf("a reasoning item without ciphertext must be dropped, got %v", m)
		}
	}
}

// TestResponses_TruncatedAtOutputCap pins that a reply stopped at the cap is
// reported as truncated instead of as the complete answer.
func TestResponses_TruncatedAtOutputCap(t *testing.T) {
	srv, _ := resServer(t, []string{
		`{"type":"response.output_text.delta","output_index":0,"delta":"half an ans"}`,
		`{"type":"response.incomplete","response":{"id":"resp_7","model":"m1","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":5,"output_tokens":64}}}`,
	})

	c := resClient(t, srv.URL)
	ch, err := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	if err != nil {
		t.Fatal(err)
	}
	events := collectEvents(t, ch)
	last := lastEvent(t, events)
	if last.Kind != KindDone || !last.Truncated {
		t.Fatalf("expected a truncated done terminal, got %+v", last)
	}
	var usage *Usage
	for _, ev := range events {
		if ev.Kind == KindUsage {
			usage = ev.Usage
		}
	}
	if usage == nil || usage.FinishReason != "max_output_tokens" {
		t.Fatalf("the reason rides the usage event so the panel can show it, got %+v", usage)
	}
}

// TestResponses_StreamCutBeforeCompletion pins that a body which ends without
// the provider closing the response is an error, not a finished answer.
func TestResponses_StreamCutBeforeCompletion(t *testing.T) {
	srv, _ := resServer(t, []string{
		`{"type":"response.output_text.delta","output_index":0,"delta":"half an ans"}`,
	})

	c, err := New(Config{
		Protocol: ProtocolOpenAI, WireAPI: WireAPIResponses,
		BaseURL: srv.URL, Model: "m", RetryAttempts: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	if err != nil {
		t.Fatal(err)
	}
	last := lastEvent(t, collectEvents(t, ch))
	if last.Kind != KindError {
		t.Fatalf("an interrupted stream must end in an error, got %+v", last)
	}
	if !strings.Contains(last.Err.Error(), "before the response completed") {
		t.Fatalf("the error must say what happened, got %v", last.Err)
	}
}

// TestResponses_EmptyCompletedResponseIsNoOutput pins the other end: a response
// that closed properly but produced nothing.
func TestResponses_EmptyCompletedResponseIsNoOutput(t *testing.T) {
	srv, _ := resServer(t, []string{
		`{"type":"response.completed","response":{"id":"resp_8","model":"m1","status":"completed"}}`,
	})

	c := resClient(t, srv.URL)
	ch, err := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	if err != nil {
		t.Fatal(err)
	}
	last := lastEvent(t, collectEvents(t, ch))
	if last.Kind != KindError || !errors.Is(last.Err, ErrNoOutput) {
		t.Fatalf("expected ErrNoOutput, got %+v", last)
	}
}

// TestResponses_ProviderErrorsAreTerminal pins both error envelopes a gateway
// uses: a failed response object and a bare error event.
func TestResponses_ProviderErrorsAreTerminal(t *testing.T) {
	cases := []struct {
		name  string
		frame string
		want  string
	}{
		{
			name:  "response.failed",
			frame: `{"type":"response.failed","response":{"status":"failed","error":{"message":"quota exhausted","code":"insufficient_quota"}}}`,
			want:  "quota exhausted",
		},
		{
			name:  "error event",
			frame: `{"type":"error","message":"model not found","code":"model_not_found"}`,
			want:  "model not found",
		},
		{
			name:  "nested error event",
			frame: `{"type":"error","error":{"message":"bad request","code":"invalid"}}`,
			want:  "bad request",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := resServer(t, []string{tc.frame})
			c, err := New(Config{
				Protocol: ProtocolOpenAI, WireAPI: WireAPIResponses,
				BaseURL: srv.URL, Model: "m", RetryAttempts: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			ch, err := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
			if err != nil {
				t.Fatal(err)
			}
			last := lastEvent(t, collectEvents(t, ch))
			if last.Kind != KindError || !strings.Contains(last.Err.Error(), tc.want) {
				t.Fatalf("expected an error mentioning %q, got %+v", tc.want, last)
			}
		})
	}
}

// TestResponses_HTTPErrorIsTyped pins that a non-2xx response carries its
// status, so a 404 (the wrong wire API for this gateway) is distinguishable.
func TestResponses_HTTPErrorIsTyped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"message":"Route Not Found"}}`)
	}))
	defer srv.Close()

	c, err := New(Config{
		Protocol: ProtocolOpenAI, WireAPI: WireAPIResponses,
		BaseURL: srv.URL, Model: "m", RetryAttempts: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.Status != http.StatusNotFound {
		t.Fatalf("expected a typed 404, got %v", err)
	}
}

// TestResponses_ImagesBecomeInputImageParts pins that pictures reach the model
// on this protocol too, and that a vision-less model is refused instead of
// being sent bytes it will reject with an opaque 400.
func TestResponses_ImagesBecomeInputImageParts(t *testing.T) {
	srv, cap := resServer(t, []string{
		`{"type":"response.completed","response":{"id":"resp_9","model":"m1","status":"completed","usage":{"input_tokens":5,"output_tokens":4}}}`,
	})
	c, err := New(Config{
		Protocol: ProtocolOpenAI, WireAPI: WireAPIResponses,
		BaseURL: srv.URL, Model: "m", SupportsVision: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := c.Stream(context.Background(), Request{Messages: []Message{{Role: RoleUser, Parts: []Part{
		{Text: "what is this"},
		{Image: &Image{MediaType: "image/png", Data: []byte("png")}},
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	collectEvents(t, ch)

	_, body := cap.request()
	input, _ := body["input"].([]any)
	msg, _ := input[0].(map[string]any)
	parts, _ := msg["content"].([]any)
	if len(parts) != 2 {
		t.Fatalf("expected a text part and an image part, got %v", parts)
	}
	textPart, _ := parts[0].(map[string]any)
	if textPart["type"] != "input_text" || textPart["text"] != "what is this" {
		t.Fatalf("text part = %v", textPart)
	}
	imagePart, _ := parts[1].(map[string]any)
	if imagePart["type"] != "input_image" {
		t.Fatalf("image part = %v", imagePart)
	}
	if url, _ := imagePart["image_url"].(string); !strings.HasPrefix(url, "data:image/png;base64,") {
		t.Fatalf("a local picture becomes a data URL string, got %v", imagePart["image_url"])
	}

	blind, err := New(Config{
		Protocol: ProtocolOpenAI, WireAPI: WireAPIResponses,
		BaseURL: srv.URL, Model: "m",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = blind.Stream(context.Background(), Request{Messages: []Message{{Role: RoleUser, Parts: []Part{
		{Image: &Image{MediaType: "image/png", Data: []byte("png")}},
	}}}})
	if !errors.Is(err, ErrVisionUnsupported) {
		t.Fatalf("expected ErrVisionUnsupported, got %v", err)
	}
}

// TestNew_WireAPIPicksTheEndpoint pins the setting's one effect on the client:
// "responses" reaches /v1/responses, everything else (including empty) keeps
// the chat-completions behaviour every existing agent runs on.
func TestNew_WireAPIPicksTheEndpoint(t *testing.T) {
	cases := []struct {
		wireAPI string
		want    string
	}{
		{wireAPI: WireAPIResponses, want: "/v1/responses"},
		{wireAPI: WireAPIChat, want: "/v1/chat/completions"},
		{wireAPI: "", want: "/v1/chat/completions"},
	}
	for _, tc := range cases {
		t.Run("wire="+tc.wireAPI, func(t *testing.T) {
			srv, cap := resServer(t, []string{`{"type":"response.completed","response":{"status":"completed"}}`})
			c, err := New(Config{
				Protocol: ProtocolOpenAI, WireAPI: tc.wireAPI,
				BaseURL: srv.URL + "/v1", Model: "m",
			})
			if err != nil {
				t.Fatal(err)
			}
			ch, err := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
			if err != nil {
				t.Fatal(err)
			}
			collectEvents(t, ch)
			if path, _ := cap.request(); path != tc.want {
				t.Fatalf("wire api %q reached %q, want %q", tc.wireAPI, path, tc.want)
			}
		})
	}
}

// TestResponses_AnthropicIgnoresWireAPI pins that the setting only ever moves
// an OpenAI-protocol provider: an Anthropic one keeps posting to /v1/messages.
func TestResponses_AnthropicIgnoresWireAPI(t *testing.T) {
	srv, cap := resServer(t, []string{
		`{"type":"message_start","message":{"id":"m","model":"c","usage":{"input_tokens":1,"output_tokens":1}}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
		`{"type":"message_stop"}`,
	})
	c, err := New(Config{
		Protocol: ProtocolAnthropic, WireAPI: WireAPIResponses,
		BaseURL: srv.URL, Model: "c",
	})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	if err != nil {
		t.Fatal(err)
	}
	collectEvents(t, ch)
	if path, _ := cap.request(); path != "/v1/messages" {
		t.Fatalf("an anthropic provider must keep its own endpoint, got %q", path)
	}
}
